package controller

import (
	"context"
	"errors"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

// recoverySource is the name of the external cluster a recovering Cluster reads its data from.
const recoverySource = "origin"

// clusterStart says how a Cluster that is about to be made starts: from nothing, the zero value, or
// by recovering the data of an instance from the backup store. restores is how many restores the
// data has been through once it is up.
type clusterStart struct {
	bootstrap *cnpg.BootstrapConfiguration
	external  []cnpg.ExternalCluster
	restores  int64
}

// startOf decides how the Cluster of an instance starts, for a Cluster that does not exist yet,
// and acts on a restore that was asked for: the Cluster that holds the old data is deleted, and
// the instance waits for it, its servers and its volumes to be gone before the new one is made.
// An instance that has a Cluster, and no restore to act on, starts nothing.
func (r *SQLInstanceReconciler) startOf(ctx context.Context, instance *v1alpha1.SQLInstance) (start clusterStart, waitingFor string, err error) {
	cluster := &cnpg.Cluster{}
	err = r.APIReader.Get(ctx, client.ObjectKey{Namespace: instance.Namespace, Name: instance.Spec.BackendName}, cluster)
	switch {
	case err != nil && !apierrors.IsNotFound(err):
		return clusterStart{}, "", err
	case err == nil:
		waitingFor, err = r.replaceForRestore(ctx, instance, cluster)
		return clusterStart{}, waitingFor, err
	}
	return r.startNew(ctx, instance)
}

// replaceForRestore deletes the Cluster of an instance that was asked to restore a backup, once
// the backup is known to be there to recover from. It says what the instance waits for: the
// Cluster to go, or nothing for a Cluster that is as new as the restore.
func (r *SQLInstanceReconciler) replaceForRestore(ctx context.Context, instance *v1alpha1.SQLInstance, cluster *cnpg.Cluster) (string, error) {
	restore := instance.Spec.Restore
	if !restoreAsked(instance) || restore.Sequence <= sequenceOf(cluster) {
		return "", nil
	}
	const waitingFor = "the database cluster that holds the former data to be removed"
	if !cluster.DeletionTimestamp.IsZero() {
		return waitingFor, nil
	}
	if _, err := r.restoreStart(ctx, instance); err != nil {
		return "", refuseRestore(instance, err)
	}
	if err := r.stampBackups(ctx, instance, cluster); err != nil {
		return "", err
	}
	return waitingFor, client.IgnoreNotFound(r.Client.Delete(ctx, cluster))
}

// restoreAsked tells whether an instance was asked to restore a backup that the controller has
// neither completed nor refused.
func restoreAsked(instance *v1alpha1.SQLInstance) bool {
	restore, refusal := instance.Spec.Restore, instance.Status.RefusedRestore
	return restore != nil && restore.Sequence > instance.Status.RestoredSequence && (refusal == nil || restore.Sequence > refusal.Sequence)
}

// refuseRestore records that a restore cannot be acted on, for an instance whose Cluster still
// holds its data, and returns nothing: the instance carries on with that data, and the operation
// of the restore reports why it did not happen. An error that is not a refusal is returned, for
// the restore to be tried again.
func refuseRestore(instance *v1alpha1.SQLInstance, err error) error {
	var failure backendFailure
	if !errors.As(err, &failure) {
		return err
	}
	instance.Status.RefusedRestore = &v1alpha1.SQLRestoreRefusal{Sequence: instance.Spec.Restore.Sequence, Message: err.Error()}
	return nil
}

// startNew decides how a Cluster that does not exist starts, and waits for the leftovers of the
// Cluster before it to be gone: a new Cluster would take the volumes of the old one for its own.
func (r *SQLInstanceReconciler) startNew(ctx context.Context, instance *v1alpha1.SQLInstance) (clusterStart, string, error) {
	leftover, err := r.hasVolumes(ctx, instance)
	if err != nil || leftover {
		return clusterStart{}, "the volumes of the former database cluster to be removed", err
	}
	switch {
	case restoreAsked(instance):
		start, err := r.restoreStart(ctx, instance)
		return start, "", err
	case instance.Spec.Clone != nil:
		start, waitingFor, err := r.cloneStart(ctx, instance)
		if !instance.Status.CloneMade {
			err = r.discardUnstartableClone(ctx, instance, err)
		}
		return start, waitingFor, err
	}
	return clusterStart{}, "", nil
}

// discardUnstartableClone deletes the instance of a clone whose data cannot be recovered, so that
// no clone is left to hold its name and count toward the quota, and returns the error that says
// why, for the instance to report while it goes. Any other error is returned as it is: a call
// that failed is tried again. It is for a clone that was never made: one that was has data of its own.
func (r *SQLInstanceReconciler) discardUnstartableClone(ctx context.Context, instance *v1alpha1.SQLInstance, err error) error {
	var failure backendFailure
	if !errors.As(err, &failure) {
		return err
	}
	if deleteErr := r.Client.Delete(ctx, instance); client.IgnoreNotFound(deleteErr) != nil {
		return deleteErr
	}
	// The instance is reported on as it goes: its version is the one the deletion made.
	if getErr := r.APIReader.Get(ctx, client.ObjectKeyFromObject(instance), instance); client.IgnoreNotFound(getErr) != nil {
		return getErr
	}
	return err
}

// hasVolumes tells whether the data volumes of the servers of an instance still exist.
func (r *SQLInstanceReconciler) hasVolumes(ctx context.Context, instance *v1alpha1.SQLInstance) (bool, error) {
	claims := &corev1.PersistentVolumeClaimList{}
	err := r.APIReader.List(ctx, claims, client.InNamespace(instance.Namespace),
		client.MatchingLabels{cnpg.ClusterLabel: instance.Spec.BackendName})
	return len(claims.Items) > 0, err
}

// recovery builds the start of a Cluster that recovers from a server of the backup store of an
// instance of the namespace: with the backup it names, or up to the target.
func recovery(source *v1alpha1.SQLInstance, server string, target cnpg.RecoveryTarget, restores int64) clusterStart {
	return clusterStart{
		bootstrap: &cnpg.BootstrapConfiguration{Recovery: &cnpg.BootstrapRecovery{
			Source: recoverySource, RecoveryTarget: &target, Database: sql.AdminRole, Owner: sql.AdminRole,
		}},
		external: []cnpg.ExternalCluster{{Name: recoverySource, Plugin: &cnpg.PluginConfiguration{
			Name: cnpg.BarmanPluginName, Enabled: new(true), IsWALArchiver: new(false),
			Parameters: map[string]string{cnpg.BarmanObjectNameParameter: source.Spec.BackendName, cnpg.BarmanServerNameParameter: server},
		}}},
		restores: restores,
	}
}

// sourceOf finds the instance that a restore or a clone reads the backups of. It is the instance
// of the same project that was meant, not another that has its name now.
func (r *SQLInstanceReconciler) sourceOf(ctx context.Context, instance *v1alpha1.SQLInstance, name, uid string) (*v1alpha1.SQLInstance, error) {
	source := &v1alpha1.SQLInstance{}
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: instance.Namespace, Name: name}, source)
	if apierrors.IsNotFound(err) || (err == nil && (string(source.UID) != uid || !source.DeletionTimestamp.IsZero())) {
		return nil, failf("the instance %s, whose backups the data comes from, is gone", name)
	}
	return source, err
}

// restoreStart reads the backup run an instance was asked to restore, and builds the start of its
// new Cluster, which counts one restore more. A backup of another instance brings that instance's
// users along.
func (r *SQLInstanceReconciler) restoreStart(ctx context.Context, instance *v1alpha1.SQLInstance) (clusterStart, error) {
	restore := instance.Spec.Restore
	source, err := r.sourceOf(ctx, instance, restore.SourceInstance, restore.SourceUID)
	if err != nil {
		return clusterStart{}, err
	}
	runID, _ := strconv.ParseInt(restore.BackupRunID, 10, 64)
	backup, err := r.completedBackup(ctx, source, runID)
	if err != nil {
		return clusterStart{}, err
	}
	server, err := r.serverOfBackup(ctx, source, backup)
	if err != nil {
		return clusterStart{}, err
	}
	objects, err := r.objectStoreOf(ctx, source)
	if err != nil {
		return clusterStart{}, err
	}
	if outsideWindow(objects, server, backup) {
		return clusterStart{}, failf("the backup run %d is older than the oldest backup kept, which allows recovery from %s, so it cannot be recovered from",
			runID, objects.Status.ServerRecoveryWindow[server].FirstRecoverabilityPoint.UTC().Format(time.RFC3339))
	}
	// The data of another instance holds its roles: its users become the instance's, and the names
	// it deleted stay deleted, as for a clone.
	if source.UID != instance.UID {
		if err := r.inheritUsers(ctx, instance, source); err != nil {
			return clusterStart{}, err
		}
	}
	target := cnpg.RecoveryTarget{BackupID: backup.Status.BackupID, TargetImmediate: new(true)}
	return recovery(source, server, target, restore.Sequence), nil
}

// completedBackup finds the successful backup run of an instance a restore reads.
func (r *SQLInstanceReconciler) completedBackup(ctx context.Context, source *v1alpha1.SQLInstance, runID int64) (*cnpg.Backup, error) {
	backups := &cnpg.BackupList{}
	if err := r.APIReader.List(ctx, backups, client.InNamespace(source.Namespace)); err != nil {
		return nil, err
	}
	for i := range backups.Items {
		backup := &backups.Items[i]
		if backup.Spec.Cluster.Name != source.Spec.BackendName || store.BackupRunIDOf(backup) != runID {
			continue
		}
		if backup.Status.Phase != cnpg.BackupPhaseCompleted || backup.Status.BackupID == "" {
			return nil, failf("the backup run %d did not complete, so it cannot be recovered from", runID)
		}
		return backup, nil
	}
	return nil, failf("the backup run %d no longer exists", runID)
}

// serverOfBackup tells which server of the backup store took a backup: the one recorded on it,
// else the one the Cluster that took it has now, which is then recorded.
func (r *SQLInstanceReconciler) serverOfBackup(ctx context.Context, source *v1alpha1.SQLInstance, backup *cnpg.Backup) (string, error) {
	if server := backup.Annotations[serverNameAnnotation]; server != "" {
		return server, nil
	}
	cluster := &cnpg.Cluster{}
	if err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: source.Namespace, Name: source.Spec.BackendName}, cluster); err != nil {
		if apierrors.IsNotFound(err) {
			return "", failf("the server that took the backup %s is not known any more", backup.Name)
		}
		return "", err
	}
	server := serverNameOf(string(source.UID), cluster)
	before := backup.DeepCopy()
	if backup.Annotations == nil {
		backup.Annotations = map[string]string{}
	}
	backup.Annotations[serverNameAnnotation] = server
	return server, r.Client.Patch(ctx, backup, client.MergeFrom(before))
}

// cloneStart builds the start of the Cluster of a clone: up to the time asked for, or from a
// backup of the source that the clone takes first. A clone inherits the users of its source until
// its Cluster is made, and not again: the users its owner deleted since stay deleted.
func (r *SQLInstanceReconciler) cloneStart(ctx context.Context, instance *v1alpha1.SQLInstance) (clusterStart, string, error) {
	clone := instance.Spec.Clone
	source, err := r.sourceOf(ctx, instance, clone.SourceInstance, clone.SourceUID)
	if err != nil {
		return clusterStart{}, "", err
	}
	if !instance.Status.CloneMade {
		if err := r.inheritUsers(ctx, instance, source); err != nil {
			return clusterStart{}, "", err
		}
	}
	cluster := &cnpg.Cluster{}
	if err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: source.Namespace, Name: source.Spec.BackendName}, cluster); err != nil {
		if apierrors.IsNotFound(err) {
			return clusterStart{}, "", failf("the database cluster of the instance %s, which is cloned, does not exist", source.Name)
		}
		return clusterStart{}, "", err
	}
	server := serverNameOf(string(source.UID), cluster)
	if clone.PointInTime != nil {
		if err := r.checkRecoveryWindow(ctx, source, server, sequenceOf(cluster) > 0, clone.PointInTime.Time); err != nil {
			return clusterStart{}, "", err
		}
		target := cnpg.RecoveryTarget{TargetTime: clone.PointInTime.UTC().Format(time.RFC3339)}
		return recovery(source, server, target, 0), "", nil
	}
	backup, err := r.seedBackup(ctx, instance, source, server)
	if err != nil {
		return clusterStart{}, "", err
	}
	switch backup.Status.Phase {
	case cnpg.BackupPhaseCompleted:
		target := cnpg.RecoveryTarget{BackupID: backup.Status.BackupID, TargetImmediate: new(true)}
		return recovery(source, server, target, 0), "", nil
	case cnpg.BackupPhaseFailed:
		return clusterStart{}, "", failf("the backup of the instance %s to clone failed: %s", source.Name, backup.Status.Error)
	}
	return clusterStart{}, "the first backup of the instance " + source.Name + " to complete", nil
}

// seedBackup makes, or finds, the backup the clone of an instance starts from. It belongs to
// the clone, so that it is not one of the runs of the source.
func (r *SQLInstanceReconciler) seedBackup(ctx context.Context, instance, source *v1alpha1.SQLInstance, server string) (*cnpg.Backup, error) {
	backup := &cnpg.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: instance.Namespace, Name: instance.Spec.BackendName + "-seed"}}
	var ownershipErr error
	err := ensureFrom(ctx, r.APIReader, r.Client, instance, backup, func() {
		backup.Annotations[serverNameAnnotation] = server
		backup.Spec.Cluster = cnpg.LocalObjectReference{Name: source.Spec.BackendName}
		backup.Spec.Method = cnpg.BackupMethodPlugin
		backup.Spec.PluginConfiguration = &cnpg.BackupPluginConfiguration{Name: cnpg.BarmanPluginName}
		ownershipErr = controllerutil.SetControllerReference(instance, backup, r.Client.Scheme())
	})
	return backup, firstError(err, ownershipErr)
}

// objectStoreOf reads the ObjectStore the backups of an instance are kept in, which holds what the
// plugin reports of them.
func (r *SQLInstanceReconciler) objectStoreOf(ctx context.Context, source *v1alpha1.SQLInstance) (*cnpg.ObjectStore, error) {
	objects := &cnpg.ObjectStore{}
	if err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: source.Namespace, Name: source.Spec.BackendName}, objects); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, failf("the instance %s has no backup store to recover from", source.Name)
		}
		return nil, err
	}
	return objects, nil
}

// outsideWindow tells whether a backup was finished before the oldest backup the store keeps of
// a server: the retention of the store has pruned it, and a recovery from it can only fail. A
// window the plugin does not report holds nothing against a backup.
func outsideWindow(objects *cnpg.ObjectStore, server string, backup *cnpg.Backup) bool {
	first, stopped := objects.Status.ServerRecoveryWindow[server].FirstRecoverabilityPoint, backup.Status.StoppedAt
	return first != nil && stopped != nil && stopped.Before(first)
}

// checkRecoveryWindow refuses a point in time that is older than the oldest backup the store
// keeps of a server, when the plugin reports it. The server of a restored instance starts a new
// history, which holds nothing before its first backup: until the plugin reports one, no time can
// be recovered. Any other time the plugin has no window for is let through: the recovery itself
// fails on it.
func (r *SQLInstanceReconciler) checkRecoveryWindow(ctx context.Context, source *v1alpha1.SQLInstance, server string, restored bool, at time.Time) error {
	objects, err := r.objectStoreOf(ctx, source)
	if err != nil {
		return err
	}
	first := objects.Status.ServerRecoveryWindow[server].FirstRecoverabilityPoint
	switch {
	case first != nil && at.Before(first.Time):
		return failf("the point in time %s is older than the oldest backup kept, which allows recovery from %s",
			at.UTC().Format(time.RFC3339), first.UTC().Format(time.RFC3339))
	case first == nil && restored:
		return failf("the instance %s was restored and holds no backup of its restored data yet: no point in time can be recovered before one completes",
			source.Name)
	}
	return nil
}
