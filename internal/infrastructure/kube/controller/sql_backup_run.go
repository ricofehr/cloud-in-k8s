package controller

import (
	"context"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

// SQLBackupRunReconciler gives each on-demand backup run a CloudNativePG Backup of the Cluster of
// its instance, and reports on the run what the Backup reports. The runs the schedule makes are
// the Backups it creates, which the API reads where they are.
type SQLBackupRunReconciler struct {
	Client client.Client
	// APIReader reads the Cluster and the Backup from the cluster itself, which the reconcilers
	// keep no cache of.
	APIReader client.Reader
	// SQL is the Cloud SQL configuration: whether the installation has a backup store.
	SQL sql.Config
	// RightsGrace is how long after its creation a run that is refused its Backup waits for the
	// rights of the controller in its project namespace to be in force.
	RightsGrace time.Duration
}

// SetupWithManager registers the reconciler.
func (r *SQLBackupRunReconciler) SetupWithManager(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).For(&v1alpha1.SQLBackupRun{}).Complete(r)
}

// Reconcile drives one backup run towards its desired state.
func (r *SQLBackupRunReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	run := &v1alpha1.SQLBackupRun{}
	if err := r.Client.Get(ctx, request.NamespacedName, run); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !run.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, run)
	}
	if controllerutil.AddFinalizer(run, computeFinalizer) {
		if err := r.Client.Update(ctx, run); err != nil {
			return ctrl.Result{}, err
		}
	}
	waitingFor, err := r.provision(ctx, run)
	retryAfter, err := settle(run, waitingFor, err)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, run); err != nil {
		return ctrl.Result{}, err
	}
	if retryAfter == 0 {
		retryAfter = sqlResync
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// backupNameOf names the Backup made for a run.
func backupNameOf(backend string, run *v1alpha1.SQLBackupRun) string {
	return backend + "-" + run.Spec.BackupID
}

// provision makes the Backup of a run, and says what is still to be done before it is taken.
func (r *SQLBackupRunReconciler) provision(ctx context.Context, run *v1alpha1.SQLBackupRun) (string, error) {
	instance, err := r.instanceOf(ctx, run)
	if err != nil {
		return "", err
	}
	if !instance.Spec.Settings.BackupConfiguration.Enabled || !r.SQL.BackupStore.Configured() {
		return "", failf("the instance %s has no backups: they are turned off", instance.Name)
	}
	cluster := &cnpg.Cluster{}
	if err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: instance.Spec.BackendName}, cluster); err != nil {
		return "the database cluster of the instance", client.IgnoreNotFound(err)
	}
	if !clusterArchives(cluster) {
		return "the database cluster to archive to the backup store", nil
	}
	backup := &cnpg.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: run.Namespace, Name: backupNameOf(instance.Spec.BackendName, run)}}
	var ownershipErr error
	err = ensureFrom(ctx, r.APIReader, r.Client, run, backup, func() {
		backup.Labels[store.BackupRunIDLabel] = run.Spec.BackupID
		backup.Annotations[serverNameAnnotation] = serverNameOf(string(instance.UID), cluster)
		backup.Spec.Cluster = cnpg.LocalObjectReference{Name: cluster.Name}
		backup.Spec.Method = cnpg.BackupMethodPlugin
		backup.Spec.PluginConfiguration = &cnpg.BackupPluginConfiguration{Name: cnpg.BarmanPluginName}
		ownershipErr = controllerutil.SetControllerReference(run, backup, r.Client.Scheme())
	})
	if err = firstError(err, ownershipErr); err != nil {
		return refusedInNewNamespace(err, run.CreationTimestamp.Time, r.RightsGrace)
	}
	return r.report(run, backup)
}

// instanceOf finds the instance a run was made for: the incarnation that owns it, not another
// that has its name now.
func (r *SQLBackupRunReconciler) instanceOf(ctx context.Context, run *v1alpha1.SQLBackupRun) (*v1alpha1.SQLInstance, error) {
	instance := &v1alpha1.SQLInstance{}
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: run.Spec.Instance}, instance)
	if client.IgnoreNotFound(err) != nil {
		return nil, err
	}
	if err != nil || !instance.DeletionTimestamp.IsZero() || !ownedBy(run, instance) {
		return nil, failf("the instance %s of the backup is gone", run.Spec.Instance)
	}
	return instance, nil
}

// clusterArchives tells whether a Cluster has the Barman Cloud plugin as its archiver, which is
// what makes a backup of it one that can be recovered from.
func clusterArchives(cluster *cnpg.Cluster) bool {
	for _, plugin := range cluster.Spec.Plugins {
		if plugin.Name == cnpg.BarmanPluginName && plugin.IsWALArchiver != nil && *plugin.IsWALArchiver {
			return true
		}
	}
	return false
}

// report records on a run what its Backup reports, and says what is left to wait for. A Backup
// that failed is the run's failure.
func (r *SQLBackupRunReconciler) report(run *v1alpha1.SQLBackupRun, backup *cnpg.Backup) (string, error) {
	run.Status.Phase = store.BackupRunStatus(backup.Status.Phase)
	run.Status.StartTime, run.Status.EndTime = backup.Status.StartedAt, backup.Status.StoppedAt
	run.Status.Error = backup.Status.Error
	switch run.Status.Phase {
	case sql.BackupFailed:
		return "", failf("the backup failed: %s", backup.Status.Error)
	case sql.BackupSuccessful:
		return "", nil
	}
	return "the backup to be taken", nil
}

// finalize deletes the Backup of a run, then lets the run go. The backup in the store goes with
// it, when the plugin deletes what its Backup stands for, or is left to the retention of the
// store.
func (r *SQLBackupRunReconciler) finalize(ctx context.Context, run *v1alpha1.SQLBackupRun) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(run, computeFinalizer) {
		return ctrl.Result{}, nil
	}
	gone, err := removeOwnedFrom(ctx, r.APIReader, r.Client, run, &cnpg.BackupList{}, nil, client.InNamespace(run.Namespace))
	if err != nil && !namespaceBeingDeleted(ctx, r.Client, run.Namespace, err) {
		return ctrl.Result{}, err
	}
	if err == nil && !gone {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	controllerutil.RemoveFinalizer(run, computeFinalizer)
	return ctrl.Result{}, r.Client.Update(ctx, run)
}
