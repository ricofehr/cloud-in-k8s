package controller

import (
	"context"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

const (
	// restoreSequenceAnnotation records on a Cluster how many restores its data has been through,
	// which is what its server name in the backup store counts.
	restoreSequenceAnnotation = "cloudk8s.dev/restore-sequence"
	// serverNameAnnotation records on a Backup the name of the server of the backup store that
	// took it, which a recovery from it must read.
	serverNameAnnotation = "cloudk8s.dev/server-name"

	// scheduleOwnsBackups makes the backups of a schedule go with it.
	scheduleOwnsBackups = "self"

	httpsPort = 443
	httpPort  = 80
)

// backupsOn tells whether an instance is backed up: it asks for backups and the installation has
// a store to put them in.
func (r *SQLInstanceReconciler) backupsOn(instance *v1alpha1.SQLInstance) bool {
	return r.SQL.BackupStore.Configured() && instance.Spec.Settings.BackupConfiguration.Enabled
}

// credentialsName names the copy of the credentials of the backup store an instance's servers
// read.
func credentialsName(backend string) string { return backend + "-backup" }

func backupConfigurationOf(instance *v1alpha1.SQLInstance) sql.BackupConfiguration {
	return store.SQLInstanceFromObject(instance).Settings.BackupConfiguration
}

// sequenceOf is how many restores the data of a Cluster has been through.
func sequenceOf(cluster *cnpg.Cluster) int64 {
	sequence, _ := strconv.ParseInt(cluster.Annotations[restoreSequenceAnnotation], 10, 64)
	return sequence
}

// serverNameOf is the name the servers of a Cluster write their backups and archived log under.
func serverNameOf(instanceUID string, cluster *cnpg.Cluster) string {
	return sql.ServerName(instanceUID, sequenceOf(cluster))
}

// archiverOf is the plugin entry of the Cluster of an instance that is backed up: the Barman
// Cloud plugin, as the archiver of the write-ahead log, which a base backup cannot be restored
// without. It is written in full, the defaults of the plugin's CRD included, so that the entry
// the API server stores is the one the platform wants.
func archiverOf(backend, server string) cnpg.PluginConfiguration {
	return cnpg.PluginConfiguration{
		Name: cnpg.BarmanPluginName, Enabled: new(true), IsWALArchiver: new(true),
		Parameters: map[string]string{cnpg.BarmanObjectNameParameter: backend, cnpg.BarmanServerNameParameter: server},
	}
}

// withPlugin returns the plugins of a Cluster with the Barman Cloud plugin entry set to wanted, or
// removed when it is nil. Entries of other plugins are left alone.
func withPlugin(plugins []cnpg.PluginConfiguration, wanted *cnpg.PluginConfiguration) []cnpg.PluginConfiguration {
	kept := slices.DeleteFunc(slices.Clone(plugins), func(plugin cnpg.PluginConfiguration) bool { return plugin.Name == cnpg.BarmanPluginName })
	if wanted != nil {
		kept = append(kept, *wanted)
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// ensureBackups keeps in place what backs an instance up: the copy of the credentials of the
// store, its ObjectStore and the schedule. An instance that turns its backups off keeps its
// ObjectStore, which recoveries read, and has its schedule suspended.
func (r *SQLInstanceReconciler) ensureBackups(ctx context.Context, instance *v1alpha1.SQLInstance) (waitingFor string, err error) {
	if !r.SQL.BackupStore.Configured() {
		return "", nil
	}
	if !r.backupsOn(instance) {
		return "", r.suspendSchedule(ctx, instance)
	}
	number, waitingFor, err := r.projectNumber(ctx, instance)
	if err != nil || waitingFor != "" {
		return waitingFor, err
	}
	if err := r.ensureCredentials(ctx, instance); err != nil {
		return "", err
	}
	if err := r.ensureObjectStore(ctx, instance, number); err != nil {
		return "", err
	}
	if err := r.ensureSchedule(ctx, instance, false); err != nil {
		return "", err
	}
	if err := r.pruneExpiredRuns(ctx, instance); err != nil {
		return "", err
	}
	return "", r.ensureRestoredBase(ctx, instance)
}

// pruneExpiredRuns deletes the backup runs of an instance whose backups the retention of the store
// has pruned. The Backup objects outlive the files they stand for, so they would still be listed
// as runs that can be restored, and a restore of one would replace the data of its target with
// nothing. An on-demand run goes through its custom resource, which deletes its Backup. Nothing is
// pruned while a restore waits to be acted on, which reads the run it names.
func (r *SQLInstanceReconciler) pruneExpiredRuns(ctx context.Context, instance *v1alpha1.SQLInstance) error {
	if restoreAsked(instance) {
		return nil
	}
	objects, err := r.objectStoreOf(ctx, instance)
	if err != nil {
		return err
	}
	backups := &cnpg.BackupList{}
	if err := r.APIReader.List(ctx, backups, client.InNamespace(instance.Namespace)); err != nil {
		return err
	}
	for i := range backups.Items {
		backup := &backups.Items[i]
		if backup.Spec.Cluster.Name != instance.Spec.BackendName || !backup.DeletionTimestamp.IsZero() ||
			!outsideWindow(objects, backup.Annotations[serverNameAnnotation], backup) {
			continue
		}
		if err := r.deleteRun(ctx, backup); err != nil {
			return err
		}
	}
	return nil
}

// deleteRun deletes the run a Backup stands for: the Backup the schedule made is the run itself,
// an on-demand run is the custom resource that owns it. A Backup the platform made for its
// instance, to start a clone or a restored server from, is no run and is left alone.
func (r *SQLInstanceReconciler) deleteRun(ctx context.Context, backup *cnpg.Backup) error {
	if backup.Labels[ownerUIDLabel] == "" {
		return client.IgnoreNotFound(r.Client.Delete(ctx, backup))
	}
	if owner := metav1.GetControllerOf(backup); owner != nil && owner.Kind == ownerKind(&v1alpha1.SQLBackupRun{}) {
		run := &v1alpha1.SQLBackupRun{ObjectMeta: metav1.ObjectMeta{Namespace: backup.Namespace, Name: owner.Name}}
		return client.IgnoreNotFound(r.Client.Delete(ctx, run))
	}
	return nil
}

// ensureRestoredBase takes a backup of an instance as soon as a restore of it has completed. The
// restored servers write under a server name of their own, under which the store holds no backup
// yet: without this one, no point in time after the restore could be recovered until the next
// daily backup. The backup belongs to the instance and to no run, so it is listed as neither an
// on-demand nor an automated run.
func (r *SQLInstanceReconciler) ensureRestoredBase(ctx context.Context, instance *v1alpha1.SQLInstance) error {
	restores := instance.Status.RestoredSequence
	if restores == 0 {
		return nil
	}
	backup := &cnpg.Backup{ObjectMeta: metav1.ObjectMeta{
		Namespace: instance.Namespace, Name: instance.Spec.BackendName + "-base-" + strconv.FormatInt(restores, 10),
	}}
	var ownershipErr error
	err := ensureFrom(ctx, r.APIReader, r.Client, instance, backup, func() {
		backup.Annotations[serverNameAnnotation] = sql.ServerName(string(instance.UID), restores)
		backup.Spec.Cluster = cnpg.LocalObjectReference{Name: instance.Spec.BackendName}
		backup.Spec.Method = cnpg.BackupMethodPlugin
		backup.Spec.PluginConfiguration = &cnpg.BackupPluginConfiguration{Name: cnpg.BarmanPluginName}
		ownershipErr = controllerutil.SetControllerReference(instance, backup, r.Client.Scheme())
	})
	return firstError(err, ownershipErr)
}

// projectNumber reads the number of the project of an instance, which names its place in the
// backup store.
func (r *SQLInstanceReconciler) projectNumber(ctx context.Context, instance *v1alpha1.SQLInstance) (number, waitingFor string, err error) {
	id, found := v1alpha1.ProjectOfNamespace(instance.Namespace)
	if !found {
		return "", "", failf("the namespace %s is not the namespace of a project", instance.Namespace)
	}
	project := &v1alpha1.Project{}
	if err := r.Client.Get(ctx, client.ObjectKey{Name: id}, project); err != nil {
		if apierrors.IsNotFound(err) {
			return "", "the project of the instance", nil
		}
		return "", "", err
	}
	if project.Status.ProjectNumber == 0 {
		return "", "the number of the project", nil
	}
	return strconv.FormatInt(project.Status.ProjectNumber, 10), "", nil
}

// ensureCredentials copies the credentials of the backup store into the namespace of the instance,
// where its servers read them. The region is added to the copy: the plugin reads it from a Secret.
func (r *SQLInstanceReconciler) ensureCredentials(ctx context.Context, instance *v1alpha1.SQLInstance) error {
	source := &corev1.Secret{}
	key := client.ObjectKey{Namespace: r.PlatformNamespace, Name: r.SQL.BackupStore.CredentialsSecret}
	if err := r.APIReader.Get(ctx, key, source); err != nil {
		if apierrors.IsNotFound(err) {
			return failf("the Secret %s of the credentials of the backup store does not exist in the namespace %s of the platform", key.Name, key.Namespace)
		}
		return err
	}
	for _, name := range []string{sql.AccessKeyIDKey, sql.SecretAccessKeyKey} {
		if len(source.Data[name]) == 0 {
			return failf("the Secret %s of the credentials of the backup store has no %s", key.Name, name)
		}
	}
	credentials := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: instance.Namespace, Name: credentialsName(instance.Spec.BackendName)}}
	var ownershipErr error
	err := ensureFrom(ctx, r.APIReader, r.Client, instance, credentials, func() {
		credentials.Data = map[string][]byte{
			sql.AccessKeyIDKey:     source.Data[sql.AccessKeyIDKey],
			sql.SecretAccessKeyKey: source.Data[sql.SecretAccessKeyKey],
			sql.RegionKey:          []byte(r.SQL.BackupStore.Region),
		}
		ownershipErr = controllerutil.SetControllerReference(instance, credentials, r.Client.Scheme())
	})
	return firstError(err, ownershipErr)
}

// ensureObjectStore keeps the ObjectStore of an instance in place: its own path in the bucket of
// the store, and the retention of its backups as a recovery window in days.
func (r *SQLInstanceReconciler) ensureObjectStore(ctx context.Context, instance *v1alpha1.SQLInstance, projectNumber string) error {
	objects := &cnpg.ObjectStore{ObjectMeta: metav1.ObjectMeta{Namespace: instance.Namespace, Name: instance.Spec.BackendName}}
	secret := credentialsName(instance.Spec.BackendName)
	selector := func(key string) *cnpg.SecretKeySelector { return &cnpg.SecretKeySelector{Name: secret, Key: key} }
	var ownershipErr error
	err := ensureFrom(ctx, r.APIReader, r.Client, instance, objects, func() {
		objects.Spec.Configuration.DestinationPath = r.SQL.BackupStore.DestinationPath(projectNumber, string(instance.UID))
		objects.Spec.Configuration.EndpointURL = r.SQL.BackupStore.Endpoint
		objects.Spec.Configuration.S3Credentials = &cnpg.S3Credentials{
			AccessKeyID: selector(sql.AccessKeyIDKey), SecretAccessKey: selector(sql.SecretAccessKeyKey), Region: selector(sql.RegionKey),
		}
		objects.Spec.RetentionPolicy = backupConfigurationOf(instance).RetentionPolicy()
		ownershipErr = controllerutil.SetControllerReference(instance, objects, r.Client.Scheme())
	})
	return firstError(err, ownershipErr)
}

// ensureSchedule keeps the daily backup of an instance in place, at minute 0 of the hour its
// backup window starts in.
func (r *SQLInstanceReconciler) ensureSchedule(ctx context.Context, instance *v1alpha1.SQLInstance, suspend bool) error {
	schedule := &cnpg.ScheduledBackup{ObjectMeta: metav1.ObjectMeta{Namespace: instance.Namespace, Name: instance.Spec.BackendName}}
	var ownershipErr error
	err := ensureFrom(ctx, r.APIReader, r.Client, instance, schedule, func() {
		schedule.Spec.Schedule = backupConfigurationOf(instance).Schedule()
		schedule.Spec.Cluster = cnpg.LocalObjectReference{Name: instance.Spec.BackendName}
		schedule.Spec.Suspend = new(suspend)
		schedule.Spec.BackupOwnerReference = scheduleOwnsBackups
		schedule.Spec.Method = cnpg.BackupMethodPlugin
		schedule.Spec.PluginConfiguration = &cnpg.BackupPluginConfiguration{Name: cnpg.BarmanPluginName}
		ownershipErr = controllerutil.SetControllerReference(instance, schedule, r.Client.Scheme())
	})
	return firstError(err, ownershipErr)
}

// suspendSchedule stops the daily backup of an instance that turned its backups off, if it ever
// had one. The backups it made stay listed.
func (r *SQLInstanceReconciler) suspendSchedule(ctx context.Context, instance *v1alpha1.SQLInstance) error {
	schedule := &cnpg.ScheduledBackup{}
	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: instance.Namespace, Name: instance.Spec.BackendName}, schedule)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if schedule.Spec.Suspend != nil && *schedule.Spec.Suspend {
		return nil
	}
	return r.ensureSchedule(ctx, instance, true)
}

// stampBackups records on the Backups of the Cluster of an instance the name of the server that
// took them, the one the Cluster has now, so that a recovery from one reads the right place in
// the store even after the data has been restored and the server name has changed.
func (r *SQLInstanceReconciler) stampBackups(ctx context.Context, instance *v1alpha1.SQLInstance, cluster *cnpg.Cluster) error {
	backups := &cnpg.BackupList{}
	if err := r.APIReader.List(ctx, backups, client.InNamespace(instance.Namespace)); err != nil {
		return err
	}
	server := serverNameOf(string(instance.UID), cluster)
	for i := range backups.Items {
		backup := &backups.Items[i]
		if backup.Spec.Cluster.Name != cluster.Name || backup.Annotations[serverNameAnnotation] != "" || !backup.DeletionTimestamp.IsZero() {
			continue
		}
		before := backup.DeepCopy()
		if backup.Annotations == nil {
			backup.Annotations = map[string]string{}
		}
		backup.Annotations[serverNameAnnotation] = server
		if err := r.Client.Patch(ctx, backup, client.MergeFrom(before)); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

// storeEgress is the rule of the policy of an instance that lets its servers reach the backup
// store: the port of its endpoint, towards the ranges the installation names, else towards the
// address of the endpoint when that is a literal one and towards every address when it is a name,
// since a policy cannot name a host.
func (r *SQLInstanceReconciler) storeEgress() (rule networkingv1.NetworkPolicyEgressRule, needed bool) {
	backupStore := r.SQL.BackupStore
	if !backupStore.Configured() {
		return rule, false
	}
	host, port := "", int32(httpsPort)
	if endpoint, err := url.Parse(backupStore.Endpoint); err == nil && backupStore.Endpoint != "" {
		host = endpoint.Hostname()
		if endpoint.Scheme == "http" {
			port = httpPort
		}
		if text := endpoint.Port(); text != "" {
			if parsed, err := strconv.ParseInt(text, 10, 32); err == nil {
				port = int32(parsed)
			}
		}
	}
	return networkingv1.NetworkPolicyEgressRule{To: storePeers(backupStore.EgressCIDRs, host), Ports: []networkingv1.NetworkPolicyPort{tcp(port)}}, true
}

// storePeers are the destinations of the rule towards the backup store.
func storePeers(cidrs []string, host string) []networkingv1.NetworkPolicyPeer {
	if len(cidrs) == 0 {
		cidrs = []string{everywhere}
		if address, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
			cidrs = []string{netip.PrefixFrom(address, address.BitLen()).String()}
		}
	}
	peers := make([]networkingv1.NetworkPolicyPeer, 0, len(cidrs))
	for _, cidr := range cidrs {
		peers = append(peers, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: cidr}})
	}
	return peers
}

// removeBackups deletes the schedule of an instance and every backup of its Cluster, those a
// caller asked for and those it made for a clone of it included: the instance goes, and its
// backups with it. It reports whether none is left.
func (r *SQLInstanceReconciler) removeBackups(ctx context.Context, instance *v1alpha1.SQLInstance) (bool, error) {
	inNamespace := client.InNamespace(instance.Namespace)
	schedulesGone, err := removeOwnedFrom(ctx, r.APIReader, r.Client, instance, &cnpg.ScheduledBackupList{}, nil, inNamespace)
	if err != nil || !schedulesGone {
		return false, err
	}
	backups := &cnpg.BackupList{}
	if err := r.APIReader.List(ctx, backups, inNamespace); err != nil {
		return false, err
	}
	gone := true
	for i := range backups.Items {
		backup := &backups.Items[i]
		if backup.Spec.Cluster.Name != instance.Spec.BackendName && !ownedBy(backup, instance) {
			continue
		}
		gone = false
		if backup.DeletionTimestamp.IsZero() {
			if err := r.Client.Delete(ctx, backup); client.IgnoreNotFound(err) != nil {
				return false, err
			}
		}
	}
	return gone, nil
}

// removeStore deletes the ObjectStore of an instance, with the copy of the credentials of the
// store it reads. It reports whether both are gone.
func (r *SQLInstanceReconciler) removeStore(ctx context.Context, instance *v1alpha1.SQLInstance) (bool, error) {
	if !r.SQL.BackupStore.Configured() {
		return true, nil
	}
	inNamespace := client.InNamespace(instance.Namespace)
	objectsGone, err := removeOwnedFrom(ctx, r.APIReader, r.Client, instance, &cnpg.ObjectStoreList{}, nil, inNamespace)
	if err != nil || !objectsGone {
		return false, err
	}
	credentials := &corev1.Secret{}
	key := client.ObjectKey{Namespace: instance.Namespace, Name: credentialsName(instance.Spec.BackendName)}
	if err := r.APIReader.Get(ctx, key, credentials); err != nil {
		return true, client.IgnoreNotFound(err)
	}
	if credentials.Labels[ownerUIDLabel] != string(instance.UID) {
		return true, nil
	}
	if credentials.DeletionTimestamp.IsZero() {
		if err := r.Client.Delete(ctx, credentials); client.IgnoreNotFound(err) != nil {
			return false, err
		}
	}
	return false, nil
}

// archiverFor is the plugin entry that archives the write-ahead log of the Cluster of an
// instance, nil when the instance is not backed up.
func (r *SQLInstanceReconciler) archiverFor(instance *v1alpha1.SQLInstance, cluster *cnpg.Cluster) *cnpg.PluginConfiguration {
	if !r.backupsOn(instance) {
		return nil
	}
	entry := archiverOf(instance.Spec.BackendName, serverNameOf(string(instance.UID), cluster))
	return &entry
}
