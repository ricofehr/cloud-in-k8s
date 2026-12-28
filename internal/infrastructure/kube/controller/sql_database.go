package controller

import (
	"context"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// cleanTemplate is the template databases are created from: PostgreSQL creates a database with
// a collation of its own only from template0, and Google's spelling of a collation is not the one
// the servers were initialised with.
const cleanTemplate = "template0"

// SQLDatabaseReconciler gives each SQLDatabase a CloudNativePG Database in the Cluster of its
// instance, owned by cloudsqlsuperuser.
type SQLDatabaseReconciler struct {
	Client client.Client
	// APIReader reads the Cluster and the Database from the cluster itself, which the
	// reconcilers keep no cache of.
	APIReader client.Reader
	// RightsGrace is how long after its creation a database that is refused its first object
	// waits for the rights of the controller in its project namespace to be in force.
	RightsGrace time.Duration
}

// SetupWithManager registers the reconciler.
func (r *SQLDatabaseReconciler) SetupWithManager(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).For(&v1alpha1.SQLDatabase{}).Complete(r)
}

// Reconcile drives one database towards its desired state.
func (r *SQLDatabaseReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	database := &v1alpha1.SQLDatabase{}
	if err := r.Client.Get(ctx, request.NamespacedName, database); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !database.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, database)
	}
	if controllerutil.AddFinalizer(database, computeFinalizer) {
		if err := r.Client.Update(ctx, database); err != nil {
			return ctrl.Result{}, err
		}
	}
	waitingFor, err := r.provision(ctx, database)
	retryAfter, err := settle(database, waitingFor, err)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, database); err != nil {
		return ctrl.Result{}, err
	}
	if retryAfter == 0 {
		retryAfter = sqlResync
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// provision makes the Database object of a database and says what is still to be done before
// CloudNativePG reports it created.
func (r *SQLDatabaseReconciler) provision(ctx context.Context, database *v1alpha1.SQLDatabase) (string, error) {
	cluster, err := clusterOf(ctx, r.Client, r.APIReader, database, database.Spec.Instance)
	if err != nil {
		return "", err
	}
	if cluster == nil {
		return "the database cluster of the instance", nil
	}
	// The Cluster must run before it is asked for a database: CloudNativePG reports a Database it
	// cannot apply as failed.
	if waitingFor := clusterWait(cluster, false); waitingFor != "" {
		return waitingFor, nil
	}
	object := &cnpg.Database{ObjectMeta: metav1.ObjectMeta{Namespace: database.Namespace, Name: databaseObjectName(cluster.Name, database.Spec.Name)}}
	var ownershipErr error
	err = ensureFrom(ctx, r.APIReader, r.Client, database, object, func() {
		object.Spec = cnpg.DatabaseSpec{
			ClusterRef: cnpg.LocalObjectReference{Name: cluster.Name}, Ensure: cnpg.EnsurePresent,
			Name: database.Spec.Name, Owner: sql.SuperuserRole, Template: cleanTemplate, Encoding: database.Spec.Charset,
			LocaleCollate: database.Spec.Collation, LocaleCType: database.Spec.Collation, ReclaimPolicy: cnpg.ReclaimRetain,
		}
		ownershipErr = controllerutil.SetControllerReference(database, object, r.Client.Scheme())
	})
	if err = firstError(err, ownershipErr); err != nil {
		return refusedInNewNamespace(err, database.CreationTimestamp.Time, r.RightsGrace)
	}
	if err := databaseFailure(object); err != nil {
		return "", err
	}
	return databaseWait(object), nil
}

// databaseFailure is the reason CloudNativePG gives when it cannot apply a Database, if it does.
func databaseFailure(object *cnpg.Database) error {
	status := object.Status
	if status.ObservedGeneration == object.Generation && status.Applied != nil && !*status.Applied && status.Message != "" {
		return failf("the database cluster cannot apply the database: %s", status.Message)
	}
	return nil
}

// databaseWait says whether CloudNativePG still has to apply a Database: it reports the
// generation it acted on, and whether it applied it.
func databaseWait(object *cnpg.Database) string {
	status := object.Status
	if status.ObservedGeneration != object.Generation || status.Applied == nil || !*status.Applied {
		return "the database cluster to apply the database"
	}
	return ""
}

// finalize drops the database, then deletes its object. When the instance or its Cluster is
// gone or going, there is nothing to drop the database from, and the object only goes away.
func (r *SQLDatabaseReconciler) finalize(ctx context.Context, database *v1alpha1.SQLDatabase) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(database, computeFinalizer) {
		return ctrl.Result{}, nil
	}
	waiting, err := r.drop(ctx, database)
	if err != nil && !namespaceBeingDeleted(ctx, r.Client, database.Namespace, err) {
		return ctrl.Result{}, err
	}
	if err == nil && waiting {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	controllerutil.RemoveFinalizer(database, computeFinalizer)
	return ctrl.Result{}, r.Client.Update(ctx, database)
}

// drop works towards the removal of a database and reports whether it still waits for it.
func (r *SQLDatabaseReconciler) drop(ctx context.Context, database *v1alpha1.SQLDatabase) (waiting bool, err error) {
	cluster, err := clusterOf(ctx, r.Client, r.APIReader, database, database.Spec.Instance)
	if err != nil {
		return false, err
	}
	if cluster == nil {
		gone, err := removeOwnedFrom(ctx, r.APIReader, r.Client, database, &cnpg.DatabaseList{}, nil, client.InNamespace(database.Namespace))
		return !gone, err
	}
	object := &cnpg.Database{}
	key := client.ObjectKey{Namespace: database.Namespace, Name: databaseObjectName(cluster.Name, database.Spec.Name)}
	if err := r.APIReader.Get(ctx, key, object); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if object.Labels[ownerUIDLabel] != string(database.UID) {
		return false, nil
	}
	if object.Spec.Ensure != cnpg.EnsureAbsent {
		before := object.DeepCopy()
		object.Spec.Ensure = cnpg.EnsureAbsent
		return true, r.Client.Patch(ctx, object, client.MergeFrom(before))
	}
	if databaseWait(object) != "" {
		return true, nil
	}
	return true, client.IgnoreNotFound(r.Client.Delete(ctx, object))
}

// refusedInNewNamespace is what a reconciler waits for, or fails with, when the cluster refused
// it a write: within the grace after the resource was created it is the rights of the platform
// in its project namespace, which the API server learns of a moment after they are bound.
func refusedInNewNamespace(err error, created time.Time, grace time.Duration) (string, error) {
	if apierrors.IsForbidden(err) && time.Since(created) < grace {
		return "the rights of the platform in the namespace of the project", nil
	}
	return "", err
}

// liveInstanceOf finds the instance a user or a database belongs to. It is nil when there is
// none, when the instance of that name is another incarnation than the one that owns the object,
// and when the instance is being deleted: what the object holds goes with the instance, and
// nothing is made in it any more.
func liveInstanceOf(ctx context.Context, kubeClient client.Client, dependent client.Object, instanceName string) (*v1alpha1.SQLInstance, error) {
	instance := &v1alpha1.SQLInstance{}
	if err := kubeClient.Get(ctx, client.ObjectKey{Namespace: dependent.GetNamespace(), Name: instanceName}, instance); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if instance.UID != instanceUIDOf(dependent) || !instance.DeletionTimestamp.IsZero() {
		return nil, nil
	}
	return instance, nil
}

// instanceUIDOf returns the UID of the instance that owns an object.
func instanceUIDOf(object client.Object) types.UID {
	for _, owner := range object.GetOwnerReferences() {
		if owner.Kind == instanceOwnerKind {
			return owner.UID
		}
	}
	return ""
}

// clusterOf finds the Cluster run for the instance of a user or a database. It is nil when there
// is none, and when the instance is gone, being deleted, or not the one that owns the object, or
// its Cluster is being deleted: nothing is made in it any more, and what was made goes with it.
func clusterOf(ctx context.Context, kubeClient client.Client, reader client.Reader, dependent client.Object, instanceName string) (*cnpg.Cluster, error) {
	instance, err := liveInstanceOf(ctx, kubeClient, dependent, instanceName)
	if err != nil || instance == nil {
		return nil, err
	}
	cluster := &cnpg.Cluster{}
	if err := reader.Get(ctx, client.ObjectKey{Namespace: instance.Namespace, Name: instance.Spec.BackendName}, cluster); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if !cluster.DeletionTimestamp.IsZero() {
		return nil, nil
	}
	return cluster, nil
}
