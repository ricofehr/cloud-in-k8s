package controller

import (
	"context"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// sqlResync is how long a reconciler waits before looking again at what CloudNativePG runs for
// a resource that is in force. No watch reports it: the controller holds rights on the kinds of
// CloudNativePG, on Secrets and on NetworkPolicies only in project namespaces, which rules out
// the cluster-wide list the informer of a watch needs.
const sqlResync = 30 * time.Second

// instanceOwnerKind is the owner kind the objects made for an instance are marked with.
const instanceOwnerKind = "SQLInstance"

// SQLInstanceReconciler gives each SQLInstance a CloudNativePG Cluster in its project namespace,
// run under a NetworkPolicy that contains its servers. It is the only writer of the managed roles
// of the Cluster: those of the users of the instance.
type SQLInstanceReconciler struct {
	Client client.Client
	// APIReader reads the objects of the instance from the cluster itself: none of their kinds is
	// cached, since the controller may list them in project namespaces only.
	APIReader client.Reader
	Topology  compute.Topology
	SQL       sql.Config
	// RightsGrace is how long after its creation an instance that is refused its first object
	// waits for the rights of the controller in its project namespace to be in force.
	RightsGrace time.Duration
	// SelfImage is the image the front proxy of an instance runs: the platform's own, whose
	// sql-proxy command it is. SelfImagePullPolicy is its pull policy, the cluster's default
	// when empty.
	SelfImage           string
	SelfImagePullPolicy corev1.PullPolicy
	// PlatformNamespace is where the credentials of the backup store are, which the instances
	// that are backed up are given a copy of.
	PlatformNamespace string
}

// SetupWithManager registers the reconciler. An instance follows its users, whose roles it holds.
// With a network backend it also follows its private block, the reservation of its public address
// and the subnetworks of its private network, which the routes of its proxy follow in turn. The proxy and what CloudNativePG runs
// are not watched: see sqlResync.
func (r *SQLInstanceReconciler) SetupWithManager(manager ctrl.Manager) error {
	builder := ctrl.NewControllerManagedBy(manager).
		For(&v1alpha1.SQLInstance{}).
		Watches(&v1alpha1.SQLUser{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []reconcile.Request {
			user := object.(*v1alpha1.SQLUser)
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: user.Namespace, Name: user.Spec.Instance}}}
		}))
	if r.Topology.NetworkBackend {
		builder = builder.
			Watches(&v1alpha1.ProducerSubnetwork{}, handler.EnqueueRequestsFromMapFunc(ownerRequest(instanceOwnerKind))).
			Watches(&v1alpha1.ComputeSubnetwork{}, handler.EnqueueRequestsFromMapFunc(r.instancesOfNetwork)).
			Watches(&kubeovn.Vip{}, handler.EnqueueRequestsFromMapFunc(ownerRequest(instanceOwnerKind)))
	}
	return builder.Complete(r)
}

// Reconcile drives one instance towards its desired state.
func (r *SQLInstanceReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	instance := &v1alpha1.SQLInstance{}
	if err := r.Client.Get(ctx, request.NamespacedName, instance); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !instance.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, instance)
	}
	if controllerutil.AddFinalizer(instance, computeFinalizer) {
		if err := r.Client.Update(ctx, instance); err != nil {
			return ctrl.Result{}, err
		}
	}
	waitingFor, usersPending, err := r.provision(ctx, instance)
	retryAfter, err := settle(instance, waitingFor, err)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, instance); err != nil {
		return ctrl.Result{}, err
	}
	switch {
	case retryAfter != 0:
	case usersPending:
		retryAfter = backendRecheck
	default:
		retryAfter = sqlResync
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// provision brings the policy and the Cluster of an instance to their desired state and reads
// back what the Cluster reports. It says what the instance still waits for, and whether a user
// of the instance is not yet a role of the Cluster.
func (r *SQLInstanceReconciler) provision(ctx context.Context, instance *v1alpha1.SQLInstance) (waitingFor string, usersPending bool, err error) {
	settings := instance.Spec.Settings
	tier, err := r.SQL.Catalog.Tier(settings.Tier)
	if err != nil {
		return "", false, failf("tier %q is no longer offered by the installation", settings.Tier)
	}
	image := r.SQL.Images[instance.Spec.DatabaseVersion]
	if image == "" {
		return "", false, failf("database version %q is no longer offered by the installation", instance.Spec.DatabaseVersion)
	}
	// How the Cluster starts is settled before anything is made, so that an instance that cannot
	// recover its data makes nothing.
	start, waitingFor, err := r.startOf(ctx, instance)
	if err != nil || waitingFor != "" {
		return waitingFor, false, err
	}
	if waitingFor, err = r.ensureBackups(ctx, instance); err != nil {
		waitingFor, err = r.refused(instance, err)
		return waitingFor, false, err
	}
	if waitingFor != "" {
		return waitingFor, false, nil
	}
	// The policy comes first, so that no server of the instance ever runs uncontained.
	if err := r.ensurePolicy(ctx, instance); err != nil {
		waitingFor, err = r.refused(instance, err)
		return waitingFor, false, err
	}
	roles, usersPending, err := r.rolesOf(ctx, instance)
	if err != nil {
		waitingFor, err = r.refused(instance, err)
		return waitingFor, false, err
	}
	hibernating := sql.ActivationPolicy(settings.ActivationPolicy) == sql.Never
	frontEndWait, err := r.ensureFrontEnd(ctx, instance, hibernating)
	if err != nil {
		waitingFor, err = r.refused(instance, err)
		return waitingFor, usersPending, err
	}
	cluster := &cnpg.Cluster{ObjectMeta: metav1.ObjectMeta{Namespace: instance.Namespace, Name: instance.Spec.BackendName}}
	var ownershipErr error
	written, err := ensureChanged(ctx, r.APIReader, r.Client, instance, cluster, func() {
		r.shapeCluster(cluster, instance, tier, image, roles, start)
		ownershipErr = controllerutil.SetControllerReference(instance, cluster, r.Client.Scheme())
	})
	if err = firstError(err, ownershipErr); err != nil {
		waitingFor, err = r.refused(instance, err)
		return waitingFor, usersPending, err
	}
	if err := r.stampBackups(ctx, instance, cluster); err != nil {
		waitingFor, err = r.refused(instance, err)
		return waitingFor, usersPending, err
	}
	instance.Status.CloneMade = instance.Status.CloneMade || instance.Spec.Clone != nil
	if written {
		// CloudNativePG reports no generation: what it says before it has noticed the change is
		// what it said about the previous one.
		return "the database cluster to take its settings", usersPending, nil
	}
	waitingFor, err = r.observe(ctx, instance, cluster, hibernating)
	if err != nil || waitingFor != "" {
		return waitingFor, usersPending, err
	}
	if frontEndWait != "" {
		return frontEndWait, usersPending, nil
	}
	r.markRunnable(instance, cluster)
	return "", usersPending, nil
}

// refused turns the refusal of a call into what the instance waits for, when it is the refusal
// of a project namespace that was just given to the platform: the API server learns of the
// binding of the rights of the controller there a moment after it stored it. Past that moment a
// refusal has another cause, which the instance reports.
func (r *SQLInstanceReconciler) refused(instance *v1alpha1.SQLInstance, err error) (waitingFor string, failure error) {
	if apierrors.IsForbidden(err) && time.Since(instance.CreationTimestamp.Time) < r.RightsGrace {
		return "the rights of the platform in the namespace of the project", nil
	}
	return "", err
}

// ensurePolicy keeps the NetworkPolicy of the servers of the instance in place.
func (r *SQLInstanceReconciler) ensurePolicy(ctx context.Context, instance *v1alpha1.SQLInstance) error {
	policy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: instance.Namespace, Name: policyName(instance.Spec.BackendName)}}
	var ownershipErr error
	err := ensureFrom(ctx, r.APIReader, r.Client, instance, policy, func() {
		r.shapePolicy(policy, instance.Spec.BackendName)
		ownershipErr = controllerutil.SetControllerReference(instance, policy, r.Client.Scheme())
	})
	return firstError(err, ownershipErr)
}

// rolesOf composes the managed roles of the Cluster: cloudsqlsuperuser, one per user, and an absent
// one for each name of a user deleted. A user whose password Secret does not exist yet is left
// out, so that the Cluster is never told of a role it could not give a password; the instance
// looks again soon.
func (r *SQLInstanceReconciler) rolesOf(ctx context.Context, instance *v1alpha1.SQLInstance) (roles []cnpg.RoleConfiguration, pending bool, err error) {
	users := &v1alpha1.SQLUserList{}
	if err := r.Client.List(ctx, users, client.InNamespace(instance.Namespace)); err != nil {
		return nil, false, err
	}
	own := slices.DeleteFunc(users.Items, func(user v1alpha1.SQLUser) bool { return !ownedBy(&user, instance) })
	slices.SortFunc(own, func(a, b v1alpha1.SQLUser) int { return strings.Compare(a.Spec.Name, b.Spec.Name) })
	roles = []cnpg.RoleConfiguration{superuserRole(), adminRole()}
	for i := range own {
		role := userRole(instance.Spec.BackendName, &own[i])
		if role.PasswordSecret != nil && own[i].DeletionTimestamp.IsZero() {
			err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: instance.Namespace, Name: role.PasswordSecret.Name}, &corev1.Secret{})
			if apierrors.IsNotFound(err) {
				pending = true
				continue
			}
			if err != nil {
				return nil, false, err
			}
		}
		roles = append(roles, role)
	}
	return append(roles, deletedUserRoles(instance, own)...), pending, nil
}

// ownedBy tells whether an instance owns an object, by the owner reference its UID is in.
func ownedBy(object client.Object, instance *v1alpha1.SQLInstance) bool {
	return slices.ContainsFunc(object.GetOwnerReferences(), func(owner metav1.OwnerReference) bool { return owner.UID == instance.UID })
}

// observe reads what the Cluster reports, and records on the instance the certificate
// authority of its server. It says what the Cluster still has to do.
func (r *SQLInstanceReconciler) observe(ctx context.Context, instance *v1alpha1.SQLInstance, cluster *cnpg.Cluster, hibernating bool) (string, error) {
	if waitingFor := clusterWait(cluster, hibernating); waitingFor != "" {
		return waitingFor, nil
	}
	if !hibernating {
		if waitingFor, err := r.serversWait(ctx, instance, cluster); err != nil || waitingFor != "" {
			return waitingFor, err
		}
	}
	return r.recordServerCA(ctx, instance, cluster)
}

// markRunnable reports an instance whose servers and proxy serve as it asks, and the restores its
// data has been through.
func (r *SQLInstanceReconciler) markRunnable(instance *v1alpha1.SQLInstance, cluster *cnpg.Cluster) {
	instance.Status.State = sql.StateRunnable
	instance.Status.RestoredSequence = sequenceOf(cluster)
	region, _ := r.Topology.Region(instance.Spec.Region)
	instance.Status.GCEZone, instance.Status.SecondaryGCEZone = zonesOf(region, sql.Availability(instance.Spec.Settings.AvailabilityType))
}

// recordServerCA reads the certificate authority of the Cluster into the status of the instance.
func (r *SQLInstanceReconciler) recordServerCA(ctx context.Context, instance *v1alpha1.SQLInstance, cluster *cnpg.Cluster) (string, error) {
	name := cluster.Status.Certificates.ServerCASecret
	if name == "" {
		name = cnpg.ServerCASecret(cluster.Name)
	}
	secret := &corev1.Secret{}
	if err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: cluster.Namespace, Name: name}, secret); err != nil {
		if apierrors.IsNotFound(err) {
			return "the certificate authority of the database cluster", nil
		}
		return "", err
	}
	authority, err := serverCAOf(secret)
	if err != nil {
		return "", failf("%s", err.Error())
	}
	instance.Status.ServerCACert = authority
	return "", nil
}

// finalize removes the Cluster and the policy of an instance, and lets the instance go once
// they are gone.
func (r *SQLInstanceReconciler) finalize(ctx context.Context, instance *v1alpha1.SQLInstance) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(instance, computeFinalizer) {
		return ctrl.Result{}, nil
	}
	gone, err := r.removeBackend(ctx, instance)
	if err != nil && !r.leftToCluster(ctx, instance.Namespace, err) {
		return ctrl.Result{}, err
	}
	if err == nil && !gone {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	controllerutil.RemoveFinalizer(instance, computeFinalizer)
	return ctrl.Result{}, r.Client.Update(ctx, instance)
}

// removeBackend deletes the proxy of the instance, then its public address and its private block,
// then its backups, then its Cluster, then what it archived to, then its policy, and reports
// whether all are gone. The addresses go once the proxy that holds them is gone, the policy stays
// until the servers are, which it keeps contained, and the ObjectStore stays until the Cluster
// that archives to it is.
func (r *SQLInstanceReconciler) removeBackend(ctx context.Context, instance *v1alpha1.SQLInstance) (bool, error) {
	inNamespace := client.InNamespace(instance.Namespace)
	proxiesGone, err := removeOwnedFrom(ctx, r.APIReader, r.Client, instance, &appsv1.DeploymentList{}, nil, inNamespace)
	if err != nil || !proxiesGone {
		return false, err
	}
	if r.Topology.NetworkBackend {
		addressesGone, err := removeOwned(ctx, r.Client, instance, &kubeovn.VipList{}, nil)
		if err != nil || !addressesGone {
			return false, err
		}
		blocksGone, err := removeOwnedFrom(ctx, r.APIReader, r.Client, instance, &v1alpha1.ProducerSubnetworkList{}, nil, inNamespace)
		if err != nil || !blocksGone {
			return false, err
		}
	}
	backupsGone, err := r.removeBackups(ctx, instance)
	if err != nil || !backupsGone {
		return false, err
	}
	clustersGone, err := removeOwnedFrom(ctx, r.APIReader, r.Client, instance, &cnpg.ClusterList{}, nil, inNamespace)
	if err != nil || !clustersGone {
		return false, err
	}
	storeGone, err := r.removeStore(ctx, instance)
	if err != nil || !storeGone {
		return false, err
	}
	return removeOwnedFrom(ctx, r.APIReader, r.Client, instance, &networkingv1.NetworkPolicyList{}, nil, inNamespace)
}

// leftToCluster tells whether a refusal is that of a project namespace that is being deleted: the
// rights of the controller there are bound in the namespace and go with it, before an instance
// is finalized. What is left in the namespace is deleted with it.
func (r *SQLInstanceReconciler) leftToCluster(ctx context.Context, namespace string, err error) bool {
	return namespaceBeingDeleted(ctx, r.Client, namespace, err)
}

// namespaceBeingDeleted tells whether an error is a refusal in a namespace that is going away.
func namespaceBeingDeleted(ctx context.Context, reader client.Reader, name string, err error) bool {
	if !apierrors.IsForbidden(err) {
		return false
	}
	namespace := &corev1.Namespace{}
	return reader.Get(ctx, client.ObjectKey{Name: name}, namespace) == nil && !namespace.DeletionTimestamp.IsZero()
}
