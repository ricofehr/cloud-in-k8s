package kubetest

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
)

const (
	// BackupBucket, BackupRegion and BackupCredentials are the backup store the test configuration
	// names, and BackupEndpoint is where it is.
	BackupBucket      = "sql-backups"
	BackupRegion      = "eu-test-1"
	BackupCredentials = "backup-credentials"
	BackupEndpoint    = "https://s3.example.test:9000"
	// BackupEgressCIDR is the only range the servers of an instance may reach the test store at.
	BackupEgressCIDR = "198.51.100.0/24"

	// BackupAccessKey is the access key the credentials Secret of the test store holds.
	BackupAccessKey = "access-key-id"
	// backupDuration is how long a simulated backup is said to have taken.
	backupDuration = 3 * time.Second
	// BackupFailure is the error a simulated backup that fails reports.
	BackupFailure = "simulated: the object store refused the upload"
)

// SQLBackupConfig is SQLConfig for an installation that has a backup store: backups are offered.
func SQLBackupConfig() sql.Config {
	config := SQLConfig()
	config.Catalog.Backups = true
	config.BackupStore = sql.BackupStore{
		Endpoint: BackupEndpoint, Bucket: BackupBucket, Region: BackupRegion, CredentialsSecret: BackupCredentials,
		EgressCIDRs: []string{BackupEgressCIDR},
	}
	return config
}

// CreateBackupCredentials makes the Secret of the credentials of the test backup store in the
// platform namespace, where the controller reads it.
func (e *Env) CreateBackupCredentials(ctx context.Context) error {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: PlatformNamespace, Name: BackupCredentials},
		StringData: map[string]string{sql.AccessKeyIDKey: BackupAccessKey, sql.SecretAccessKeyKey: "secret-access-key"},
	}
	return e.Client.Create(ctx, secret)
}

// simulateBackups plays the part of CloudNativePG, and of the Barman Cloud plugin, for the
// backups: each Backup of a cluster that has the plugin completes once it is seen, with the id of
// the backup it made, unless backups are paused or made to fail.
func (e *Env) simulateBackups(ctx context.Context) {
	if e.backupsPaused.Load() {
		return
	}
	backups := &cnpg.BackupList{}
	_ = e.Client.List(ctx, backups)
	for i := range backups.Items {
		backup := &backups.Items[i]
		if backup.DeletionTimestamp.IsZero() && backup.Status.Phase == "" {
			e.completeBackup(ctx, backup)
		}
	}
}

func (e *Env) completeBackup(ctx context.Context, backup *cnpg.Backup) {
	started := metav1.NewTime(backup.CreationTimestamp.Add(0))
	stopped := metav1.NewTime(started.Add(backupDuration))
	status := cnpg.BackupStatus{Method: cnpg.BackupMethodPlugin, StartedAt: &started, StoppedAt: &stopped}
	cluster := &cnpg.Cluster{}
	err := e.Client.Get(ctx, client.ObjectKey{Namespace: backup.Namespace, Name: backup.Spec.Cluster.Name}, cluster)
	switch {
	case apierrors.IsNotFound(err):
		status.Phase, status.Error = cnpg.BackupPhaseFailed, "simulated: the cluster does not exist"
	case err != nil:
		return
	case e.backupsFail.Load() || !archivesWithPlugin(cluster):
		status.Phase, status.Error = cnpg.BackupPhaseFailed, BackupFailure
	default:
		status.Phase, status.BackupID = cnpg.BackupPhaseCompleted, "backup-"+backup.Name
	}
	backup.Status = status
	_ = e.Client.Status().Update(ctx, backup)
}

// archivesWithPlugin tells whether a cluster names the Barman Cloud plugin, which a backup by
// plugin needs.
func archivesWithPlugin(cluster *cnpg.Cluster) bool {
	for _, plugin := range cluster.Spec.Plugins {
		if plugin.Name == cnpg.BarmanPluginName && (plugin.Enabled == nil || *plugin.Enabled) {
			return true
		}
	}
	return false
}

// ScheduleBackup plays the part of a ScheduledBackup whose time has come: it makes the Backup
// the schedule would, owned by the schedule as it asks.
func (e *Env) ScheduleBackup(ctx context.Context, namespace, schedule string) (*cnpg.Backup, error) {
	scheduled := &cnpg.ScheduledBackup{}
	if err := e.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: schedule}, scheduled); err != nil {
		return nil, err
	}
	backup := &cnpg.Backup{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, GenerateName: schedule + "-"},
		Spec: cnpg.BackupSpec{
			Cluster: scheduled.Spec.Cluster, Method: scheduled.Spec.Method, PluginConfiguration: scheduled.Spec.PluginConfiguration,
		},
	}
	if scheduled.Spec.BackupOwnerReference == "self" {
		if err := controllerutil.SetControllerReference(scheduled, backup, e.Scheme); err != nil {
			return nil, err
		}
	}
	return backup, e.Client.Create(ctx, backup)
}

// SetRecoveryWindow plays the part of the Barman Cloud plugin reporting how far back a server of
// an ObjectStore can recover.
func (e *Env) SetRecoveryWindow(ctx context.Context, namespace, objectStore, server string, firstPoint time.Time) error {
	store := &cnpg.ObjectStore{}
	if err := e.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: objectStore}, store); err != nil {
		return err
	}
	first := metav1.NewTime(firstPoint)
	store.Status.ServerRecoveryWindow = map[string]cnpg.RecoveryWindow{server: {FirstRecoverabilityPoint: &first}}
	return e.Client.Status().Update(ctx, store)
}

// collectClusterOrphans plays the part of the garbage collector, which the test API server lacks: the
// pods and the volumes of a cluster that is gone go with it.
func (e *Env) collectClusterOrphans(ctx context.Context) {
	pods := &corev1.PodList{}
	if e.Client.List(ctx, pods, client.HasLabels{cnpg.ClusterLabel}) == nil {
		for i := range pods.Items {
			if pod := &pods.Items[i]; e.ownerGone(ctx, pod) {
				_ = e.Client.Delete(ctx, pod)
			}
		}
	}
	claims := &corev1.PersistentVolumeClaimList{}
	if e.Client.List(ctx, claims, client.HasLabels{cnpg.ClusterLabel}) == nil {
		for i := range claims.Items {
			if claim := &claims.Items[i]; e.ownerGone(ctx, claim) {
				e.removeClaim(ctx, claim)
			}
		}
	}
}

// ownerGone tells whether the Cluster an object was made for no longer exists, or is another
// Cluster of the same name.
func (e *Env) ownerGone(ctx context.Context, object client.Object) bool {
	owner := metav1.GetControllerOf(object)
	if owner == nil || owner.Kind != "Cluster" {
		return false
	}
	cluster := &cnpg.Cluster{}
	err := e.Client.Get(ctx, client.ObjectKey{Namespace: object.GetNamespace(), Name: owner.Name}, cluster)
	return apierrors.IsNotFound(err) || (err == nil && cluster.UID != owner.UID)
}
