package controller_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/controller"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

const (
	backupProject   = "bk-project"
	backupNamespace = "cloud-" + backupProject
)

// startSQLBackups starts a test API server with CloudNativePG and the Barman Cloud plugin
// installed, a simulated CloudNativePG, the SQL reconcilers and an installation that has a backup
// store, with a project whose namespace the instances are made in.
func startSQLBackups(t *testing.T) (backend, string) {
	t.Helper()
	env := kubetest.Start(t, kubetest.WithSQLBackend(), kubetest.WithBackupPlugin())
	env.StartCNPGSimulator(t)
	if err := env.CreateBackupCredentials(ctx); err != nil {
		t.Fatal(err)
	}
	env.StartControllersFor(t, kubetest.Topology(false), kubetest.SQLBackupConfig())
	project := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: backupProject}, Spec: v1alpha1.ProjectSpec{Creator: creator, CreatorUniqueID: creatorUniqueID}}
	if err := env.Client.Create(ctx, project); err != nil {
		t.Fatal(err)
	}
	number := readyProject(t, env, backupProject).Status.ProjectNumber
	return backend{t: t, env: env}, strconv.FormatInt(number, 10)
}

// backedUpInstance creates an instance of the backed-up project, which takes its backups at 03:00
// and keeps 7 of them.
func (b backend) backedUpInstance(name, id string, mutate func(*v1alpha1.SQLInstanceSpec)) *v1alpha1.SQLInstance {
	b.t.Helper()
	instance := &v1alpha1.SQLInstance{
		ObjectMeta: metav1.ObjectMeta{Namespace: backupNamespace, Name: name},
		Spec: v1alpha1.SQLInstanceSpec{
			ID: id, Region: kubetest.Region, DatabaseVersion: "POSTGRES_17", BackendName: "db-" + id,
			Settings: v1alpha1.SQLSettings{
				Tier: "db-f1-micro", AvailabilityType: string(sql.Zonal), ActivationPolicy: string(sql.Always),
				DataDiskSizeGB: 10, SettingsVersion: 1,
				BackupConfiguration: v1alpha1.SQLBackupConfiguration{
					Enabled: true, StartTime: "03:00", PointInTimeRecoveryEnabled: true, RetainedBackups: 7,
				},
			},
		},
	}
	if mutate != nil {
		mutate(&instance.Spec)
	}
	if err := b.env.Client.Create(ctx, instance); err != nil {
		b.t.Fatal(err)
	}
	return instance
}

// inProject reads an object of the project namespace of the backup tests.
func (b backend) inProject(object client.Object, name string) bool {
	object.SetNamespace(backupNamespace)
	object.SetName(name)
	return b.get(object)
}

func (b backend) clusterOfBackedUp(instance *v1alpha1.SQLInstance) *cnpg.Cluster {
	b.t.Helper()
	cluster := &cnpg.Cluster{}
	if !b.inProject(cluster, instance.Spec.BackendName) {
		b.t.Fatalf("cluster %s does not exist", instance.Spec.BackendName)
	}
	return cluster
}

// backupRun asks for an on-demand run of an instance, as the API does, and returns it.
func (b backend) backupRun(instance *v1alpha1.SQLInstance, id int64) *v1alpha1.SQLBackupRun {
	b.t.Helper()
	text := strconv.FormatInt(id, 10)
	run := &v1alpha1.SQLBackupRun{
		ObjectMeta: metav1.ObjectMeta{Namespace: backupNamespace, Name: instance.Name + "." + text, OwnerReferences: ownerOf(instance)},
		Spec:       v1alpha1.SQLBackupRunSpec{Instance: instance.Name, BackupID: text, Type: sql.BackupOnDemand},
	}
	if err := b.env.Client.Create(ctx, run); err != nil {
		b.t.Fatal(err)
	}
	return run
}

func TestSQLBackups(t *testing.T) {
	shared, number := startSQLBackups(t)
	for name, run := range map[string]func(*testing.T, backend, string){
		"ObjectStoreAndSchedule":   sqlBackupsObjectStoreAndSchedule,
		"TurnedOff":                sqlBackupsTurnedOff,
		"WithoutBackups":           sqlBackupsWithoutBackups,
		"Deletion":                 sqlBackupsDeletion,
		"BackupRun":                sqlBackupsBackupRun,
		"RunOfAnotherIncarnation":  sqlBackupsRunOfAnotherIncarnation,
		"Restore":                  sqlBackupsRestore,
		"RestoreOfAScheduledRun":   sqlBackupsRestoreOfAScheduledRun,
		"RestoreOfAMissingRun":     sqlBackupsRestoreOfAMissingRun,
		"RestoreOfAPrunedRun":      sqlBackupsRestoreOfAPrunedRun,
		"PrunedRuns":               sqlBackupsPrunedRuns,
		"Clone":                    sqlBackupsClone,
		"CloneCopiesUsers":         sqlBackupsCloneCopiesUsers,
		"CloneToAPointInTime":      sqlBackupsCloneToAPointInTime,
		"CloneOfAGoneSource":       sqlBackupsCloneOfAGoneSource,
		"CloneBeforeARestore":      sqlBackupsCloneBeforeARestore,
		"CloneOutlivesItsSource":   sqlBackupsCloneOutlivesItsSource,
		"RestoreOfAnotherInstance": sqlBackupsRestoreOfAnotherInstance,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(t, backend{t: t, env: shared.env}, number)
		})
	}
}

func sqlBackupsObjectStoreAndSchedule(t *testing.T, b backend, number string) {
	instance := b.backedUpInstance("stored", "101", nil)
	b.ready(instance)

	objects := &cnpg.ObjectStore{}
	if !b.inProject(objects, "db-101") {
		t.Fatal("the instance has no ObjectStore")
	}
	configuration := objects.Spec.Configuration
	if want := "s3://" + kubetest.BackupBucket + "/" + number + "/" + string(instance.UID) + "/"; configuration.DestinationPath != want {
		t.Errorf("destination path = %q, want %q", configuration.DestinationPath, want)
	}
	if configuration.EndpointURL != kubetest.BackupEndpoint || objects.Spec.RetentionPolicy != "7d" {
		t.Errorf("endpoint = %q, retention = %q", configuration.EndpointURL, objects.Spec.RetentionPolicy)
	}
	credentials := configuration.S3Credentials
	if credentials == nil || credentials.AccessKeyID == nil || credentials.AccessKeyID.Name != "db-101-backup" ||
		credentials.AccessKeyID.Key != sql.AccessKeyIDKey || credentials.Region == nil || credentials.Region.Key != sql.RegionKey {
		t.Errorf("credentials = %+v", credentials)
	}
	if objects.Labels[ownerUID] != string(instance.UID) {
		t.Errorf("the ObjectStore is not marked as made for the instance: %v", objects.Labels)
	}

	secret := &corev1.Secret{}
	if !b.inProject(secret, "db-101-backup") {
		t.Fatal("the credentials of the store were not copied into the namespace of the project")
	}
	if string(secret.Data[sql.AccessKeyIDKey]) != kubetest.BackupAccessKey || string(secret.Data[sql.RegionKey]) != kubetest.BackupRegion {
		t.Errorf("the copy holds %v", secret.Data)
	}

	schedule := &cnpg.ScheduledBackup{}
	if !b.inProject(schedule, "db-101") {
		t.Fatal("the instance has no ScheduledBackup")
	}
	spec := schedule.Spec
	if spec.Schedule != "0 0 3 * * *" || spec.Cluster.Name != "db-101" || spec.Suspend == nil || *spec.Suspend ||
		spec.Method != cnpg.BackupMethodPlugin || spec.BackupOwnerReference != "self" {
		t.Errorf("schedule = %+v", spec)
	}

	cluster := b.clusterOfBackedUp(instance)
	var archiver *cnpg.PluginConfiguration
	for i := range cluster.Spec.Plugins {
		if cluster.Spec.Plugins[i].Name == cnpg.BarmanPluginName {
			archiver = &cluster.Spec.Plugins[i]
		}
	}
	if archiver == nil || archiver.IsWALArchiver == nil || !*archiver.IsWALArchiver ||
		archiver.Parameters[cnpg.BarmanObjectNameParameter] != "db-101" || archiver.Parameters[cnpg.BarmanServerNameParameter] != string(instance.UID) {
		t.Errorf("archiver = %+v", archiver)
	}

	policy := &networkingv1.NetworkPolicy{}
	if !b.inProject(policy, "sql-db-101") {
		t.Fatal("the instance has no policy")
	}
	// The servers reach the store on its port, at the ranges the installation names and nowhere else.
	reachesStore := false
	for _, rule := range policy.Spec.Egress {
		for _, port := range rule.Ports {
			if port.Port.IntValue() != 9000 {
				continue
			}
			reachesStore = true
			if len(rule.To) != 1 || rule.To[0].IPBlock == nil || rule.To[0].IPBlock.CIDR != kubetest.BackupEgressCIDR {
				t.Errorf("egress to the backup store = %+v, want %s only", rule.To, kubetest.BackupEgressCIDR)
			}
		}
	}
	if !reachesStore {
		t.Errorf("the servers may not reach the backup store: %+v", policy.Spec.Egress)
	}
}

func sqlBackupsTurnedOff(t *testing.T, b backend, _ string) {
	instance := b.backedUpInstance("turned-off", "102", nil)
	b.ready(instance)

	eventually(t, "the backups to be turned off", func() bool {
		if !b.get(instance) {
			return false
		}
		instance.Spec.Settings.BackupConfiguration.Enabled = false
		instance.Spec.Settings.SettingsVersion++
		return b.env.Client.Update(ctx, instance) == nil
	})
	b.ready(instance)

	eventually(t, "the schedule to be suspended and the archiver removed", func() bool {
		schedule := &cnpg.ScheduledBackup{}
		cluster := b.clusterOfBackedUp(instance)
		return b.inProject(schedule, "db-102") && schedule.Spec.Suspend != nil && *schedule.Spec.Suspend &&
			!hasBarmanPlugin(cluster)
	})
	if !b.inProject(&cnpg.ObjectStore{}, "db-102") {
		t.Error("the ObjectStore, which recoveries read, went with the backups")
	}
}

func hasBarmanPlugin(cluster *cnpg.Cluster) bool {
	for _, plugin := range cluster.Spec.Plugins {
		if plugin.Name == cnpg.BarmanPluginName {
			return true
		}
	}
	return false
}

func sqlBackupsWithoutBackups(t *testing.T, b backend, _ string) {
	instance := b.backedUpInstance("plain", "103", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Settings.BackupConfiguration = v1alpha1.SQLBackupConfiguration{}
	})
	b.ready(instance)

	for kind, object := range map[string]client.Object{
		"ObjectStore": &cnpg.ObjectStore{}, "ScheduledBackup": &cnpg.ScheduledBackup{}, "credentials": &corev1.Secret{},
	} {
		name := "db-103"
		if kind == "credentials" {
			name = "db-103-backup"
		}
		if b.inProject(object, name) {
			t.Errorf("an instance without backups has a %s", kind)
		}
	}
	if hasBarmanPlugin(b.clusterOfBackedUp(instance)) {
		t.Error("an instance without backups archives to the store")
	}
}

func sqlBackupsDeletion(t *testing.T, b backend, _ string) {
	instance := b.backedUpInstance("deleted", "104", nil)
	b.ready(instance)
	run := b.backupRun(instance, 1_700_000_000_000)
	b.ready(run)
	scheduled, err := b.env.ScheduleBackup(ctx, backupNamespace, "db-104")
	if err != nil {
		t.Fatal(err)
	}

	b.delete(instance)
	eventually(t, "the instance and what was made for it to be gone", func() bool {
		return b.gone(instance) && b.gone(&cnpg.Cluster{ObjectMeta: metav1.ObjectMeta{Namespace: backupNamespace, Name: "db-104"}}) &&
			b.gone(&cnpg.ObjectStore{ObjectMeta: metav1.ObjectMeta{Namespace: backupNamespace, Name: "db-104"}}) &&
			b.gone(&cnpg.ScheduledBackup{ObjectMeta: metav1.ObjectMeta{Namespace: backupNamespace, Name: "db-104"}}) &&
			b.gone(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: backupNamespace, Name: "db-104-backup"}}) &&
			b.gone(&cnpg.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: backupNamespace, Name: scheduled.Name}}) &&
			b.gone(&cnpg.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: backupNamespace, Name: "db-104-1700000000000"}})
	})
}

func sqlBackupsBackupRun(t *testing.T, b backend, _ string) {
	instance := b.backedUpInstance("runs", "105", nil)
	b.ready(instance)
	run := b.backupRun(instance, 1_700_000_000_001)
	b.ready(run)

	if run.Status.Phase != sql.BackupSuccessful || run.Status.StartTime == nil || run.Status.EndTime == nil {
		t.Errorf("run status = %+v", run.Status)
	}
	backup := &cnpg.Backup{}
	if !b.inProject(backup, "db-105-1700000000001") {
		t.Fatal("the run has no Backup")
	}
	if backup.Spec.Cluster.Name != "db-105" || backup.Spec.Method != cnpg.BackupMethodPlugin ||
		backup.Labels[store.BackupRunIDLabel] != "1700000000001" || backup.Annotations["cloudk8s.dev/server-name"] != string(instance.UID) {
		t.Errorf("backup = %+v, %v, %v", backup.Spec, backup.Labels, backup.Annotations)
	}

	b.delete(run)
	eventually(t, "the run and its Backup to be gone", func() bool { return b.gone(run) && b.gone(backup) })
}

func sqlBackupsRunOfAnotherIncarnation(t *testing.T, b backend, _ string) {
	instance := b.backedUpInstance("reborn", "106", nil)
	b.ready(instance)
	stranger := &v1alpha1.SQLBackupRun{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: backupNamespace, Name: "reborn.1700000000002",
			OwnerReferences: []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "SQLInstance", Name: "reborn", UID: "00000000-0000-0000-0000-000000000000"}},
		},
		Spec: v1alpha1.SQLBackupRunSpec{Instance: "reborn", BackupID: "1700000000002", Type: sql.BackupOnDemand},
	}
	if err := b.env.Client.Create(ctx, stranger); err != nil {
		t.Fatal(err)
	}
	if message := b.failed(stranger, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "gone") {
		t.Errorf("failure message: %s", message)
	}
	if b.inProject(&cnpg.Backup{}, "db-106-1700000000002") {
		t.Error("a backup was taken for the run of an instance that is gone")
	}
}

// backupOf takes a backup of an instance and waits for it: the run is what a restore names.
func (b backend) backupOf(instance *v1alpha1.SQLInstance, id int64) {
	b.t.Helper()
	b.ready(b.backupRun(instance, id))
}

func (b backend) instanceReady(instance *v1alpha1.SQLInstance) {
	b.t.Helper()
	b.ready(instance)
	b.get(instance)
}

func sqlBackupsRestore(t *testing.T, b backend, _ string) {
	instance := b.backedUpInstance("restored", "107", nil)
	b.instanceReady(instance)
	b.backupOf(instance, 1_700_000_000_010)
	before := b.clusterOfBackedUp(instance)

	b.changeBackedUp(instance, func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Restore = &v1alpha1.SQLRestoreRequest{
			Sequence: 1, SourceInstance: instance.Name, SourceUID: string(instance.UID), BackupRunID: "1700000000010",
		}
	})
	eventually(t, "the instance to recover its data", func() bool {
		return b.get(instance) && instance.Status.RestoredSequence == 1
	})
	b.ready(instance)

	after := b.clusterOfBackedUp(instance)
	if after.UID == before.UID {
		t.Fatal("the database cluster was not replaced")
	}
	recovery := after.Spec.Bootstrap.Recovery
	if recovery == nil || recovery.Source != "origin" || recovery.RecoveryTarget == nil ||
		recovery.RecoveryTarget.BackupID != "backup-db-107-1700000000010" || recovery.RecoveryTarget.TargetImmediate == nil || !*recovery.RecoveryTarget.TargetImmediate ||
		recovery.Database != sql.AdminRole || recovery.Owner != sql.AdminRole {
		t.Fatalf("bootstrap = %+v", after.Spec.Bootstrap)
	}
	origin := after.Spec.ExternalClusters[0]
	if origin.Name != "origin" || origin.Plugin == nil || origin.Plugin.Parameters[cnpg.BarmanObjectNameParameter] != "db-107" ||
		origin.Plugin.Parameters[cnpg.BarmanServerNameParameter] != string(instance.UID) {
		t.Errorf("external clusters = %+v", after.Spec.ExternalClusters)
	}
	// The data now written is another history, under a server name of its own.
	archiver := after.Spec.Plugins[len(after.Spec.Plugins)-1]
	if archiver.Parameters[cnpg.BarmanServerNameParameter] != string(instance.UID)+"-1" || after.Annotations["cloudk8s.dev/restore-sequence"] != "1" {
		t.Errorf("archiver = %+v, annotations = %v", archiver, after.Annotations)
	}
	if instance.Status.State != sql.StateRunnable {
		t.Errorf("state = %q", instance.Status.State)
	}
	// A first backup under that server name, so that its history can be recovered at once.
	base := &cnpg.Backup{}
	eventually(t, "a first backup of the restored servers", func() bool {
		return b.env.Client.Get(ctx, client.ObjectKey{Namespace: instance.Namespace, Name: "db-107-base-1"}, base) == nil
	})
	if base.Spec.Cluster.Name != "db-107" || base.Annotations["cloudk8s.dev/server-name"] != string(instance.UID)+"-1" {
		t.Errorf("base backup = %+v, annotations = %v", base.Spec, base.Annotations)
	}
}

func (b backend) changeBackedUp(instance *v1alpha1.SQLInstance, mutate func(*v1alpha1.SQLInstanceSpec)) {
	b.t.Helper()
	eventually(b.t, "the instance to take the change", func() bool {
		if !b.get(instance) {
			b.t.Fatal("the instance is gone")
		}
		mutate(&instance.Spec)
		return b.env.Client.Update(ctx, instance) == nil
	})
}

func sqlBackupsRestoreOfAScheduledRun(t *testing.T, b backend, _ string) {
	instance := b.backedUpInstance("scheduled", "108", nil)
	b.instanceReady(instance)
	scheduled, err := b.env.ScheduleBackup(ctx, backupNamespace, "db-108")
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the scheduled backup to complete", func() bool {
		return b.inProject(scheduled, scheduled.Name) && scheduled.Status.Phase == cnpg.BackupPhaseCompleted
	})
	// The platform records the server that took a backup the schedule made, at the latest on the
	// next resync of the instance: it does not watch backups.
	eventuallyWithin(t, controller.SQLResync+10*time.Second, "the backup to be stamped", func() bool {
		return b.inProject(scheduled, scheduled.Name) && scheduled.Annotations["cloudk8s.dev/server-name"] == string(instance.UID)
	})

	b.changeBackedUp(instance, func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Restore = &v1alpha1.SQLRestoreRequest{
			Sequence: 1, SourceInstance: instance.Name, SourceUID: string(instance.UID),
			BackupRunID: strconv.FormatInt(store.BackupRunIDOf(scheduled), 10),
		}
	})
	eventually(t, "the instance to recover its data", func() bool {
		return b.get(instance) && instance.Status.RestoredSequence == 1
	})
}

func sqlBackupsRestoreOfAMissingRun(t *testing.T, b backend, _ string) {
	instance := b.backedUpInstance("nothing-to-restore", "109", nil)
	b.instanceReady(instance)
	before := b.clusterOfBackedUp(instance)

	b.changeBackedUp(instance, func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Restore = &v1alpha1.SQLRestoreRequest{
			Sequence: 1, SourceInstance: instance.Name, SourceUID: string(instance.UID), BackupRunID: "1700000000999",
		}
	})
	b.refused(instance, "1700000000999")
	if b.clusterOfBackedUp(instance).UID != before.UID {
		t.Error("the data was replaced although the backup is not there")
	}
	b.carriesOn(instance)
}

// refused waits for the controller to refuse the restore an instance was asked for, and for the
// instance to be in force again: the refusal says why.
func (b backend) refused(instance *v1alpha1.SQLInstance, why string) {
	b.t.Helper()
	eventually(b.t, "the restore to be refused", func() bool {
		return b.get(instance) && instance.Status.RefusedRestore != nil && instance.Status.RefusedRestore.Sequence == 1 &&
			strings.Contains(instance.Status.RefusedRestore.Message, why)
	})
	b.ready(instance)
	if instance.Status.RestoredSequence != 0 {
		b.t.Errorf("restored sequence = %d after a restore that was refused", instance.Status.RestoredSequence)
	}
}

// carriesOn checks that an instance whose restore was refused still applies what is asked of it.
func (b backend) carriesOn(instance *v1alpha1.SQLInstance) {
	b.t.Helper()
	b.changeBackedUp(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.DataDiskSizeGB = 20 })
	eventually(b.t, "the instance to apply a change after a refused restore", func() bool {
		return b.clusterOfBackedUp(instance).Spec.StorageConfiguration.Size == "20Gi"
	})
	b.ready(instance)
}

func sqlBackupsRestoreOfAPrunedRun(t *testing.T, b backend, _ string) {
	instance := b.backedUpInstance("pruned", "116", nil)
	b.instanceReady(instance)
	run := b.backupRun(instance, 1_700_000_000_030)
	b.ready(run)
	before := b.clusterOfBackedUp(instance)
	// The retention of the store prunes the backup, which leaves its Backup object behind.
	if err := b.env.SetRecoveryWindow(ctx, backupNamespace, "db-116", string(instance.UID), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	b.changeBackedUp(instance, func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Restore = &v1alpha1.SQLRestoreRequest{
			Sequence: 1, SourceInstance: instance.Name, SourceUID: string(instance.UID), BackupRunID: "1700000000030",
		}
	})
	b.refused(instance, "older than the oldest backup")
	if b.clusterOfBackedUp(instance).UID != before.UID {
		t.Error("the data was replaced although the backup is not in the store any more")
	}
	// The retention is applied again once the restore is refused: the run it named is deleted.
	eventually(t, "the pruned run to be deleted", func() bool { return b.gone(run) })
	b.carriesOn(instance)
}

func sqlBackupsPrunedRuns(t *testing.T, b backend, _ string) {
	instance := b.backedUpInstance("retained", "117", nil)
	b.instanceReady(instance)
	run := b.backupRun(instance, 1_700_000_000_040)
	b.ready(run)
	scheduled, err := b.env.ScheduleBackup(ctx, backupNamespace, "db-117")
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the scheduled backup to complete", func() bool {
		return b.inProject(scheduled, scheduled.Name) && scheduled.Status.Phase == cnpg.BackupPhaseCompleted
	})
	backup := &cnpg.Backup{}
	if !b.inProject(backup, "db-117-1700000000040") {
		t.Fatal("the run has no Backup")
	}

	if err := b.env.SetRecoveryWindow(ctx, backupNamespace, "db-117", string(instance.UID), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Nothing prompts a look at the instance, but its resync: a change of it makes it look now.
	b.changeBackedUp(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.SettingsVersion++ })
	eventually(t, "the runs the store no longer keeps to be gone", func() bool {
		return b.gone(run) && b.gone(backup) && b.gone(scheduled)
	})
}

func sqlBackupsClone(t *testing.T, b backend, _ string) {
	source := b.backedUpInstance("origin", "110", nil)
	b.instanceReady(source)

	clone := b.backedUpInstance("copy", "111", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Clone = &v1alpha1.SQLCloneSource{SourceInstance: source.Name, SourceUID: string(source.UID)}
	})
	b.ready(clone)

	seed := &cnpg.Backup{}
	if !b.inProject(seed, "db-111-seed") || seed.Spec.Cluster.Name != "db-110" {
		t.Fatalf("the clone made no backup of its source: %+v", seed.Spec)
	}
	if _, onDemand := seed.Labels[ownerUID]; !onDemand {
		t.Error("the backup the clone starts from is not marked as the clone's, and would be listed as a run of the source")
	}
	cluster := b.clusterOfBackedUp(clone)
	recovery := cluster.Spec.Bootstrap.Recovery
	if recovery == nil || recovery.RecoveryTarget == nil || recovery.RecoveryTarget.BackupID != "backup-db-111-seed" ||
		recovery.Database != sql.AdminRole || recovery.Owner != sql.AdminRole {
		t.Fatalf("bootstrap = %+v", cluster.Spec.Bootstrap)
	}
	origin := cluster.Spec.ExternalClusters[0].Plugin.Parameters
	if origin[cnpg.BarmanObjectNameParameter] != "db-110" || origin[cnpg.BarmanServerNameParameter] != string(source.UID) {
		t.Errorf("origin = %v", origin)
	}
	archiver := cluster.Spec.Plugins[len(cluster.Spec.Plugins)-1].Parameters
	if archiver[cnpg.BarmanObjectNameParameter] != "db-111" || archiver[cnpg.BarmanServerNameParameter] != string(clone.UID) {
		t.Errorf("the clone does not archive to a place of its own: %v", archiver)
	}
}

func sqlBackupsCloneCopiesUsers(t *testing.T, b backend, _ string) {
	source := b.backedUpInstance("staffed", "123", nil)
	b.instanceReady(source)
	b.ready(b.sqlUser(source, "App", verifier))
	left := b.sqlUser(source, "Left", verifier)
	b.ready(left)
	if err := b.env.Client.Delete(ctx, left); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the deletion to be remembered by the source", func() bool {
		b.get(source)
		return b.gone(left) && slices.Equal(source.Status.DeletedUsers, []string{"Left"})
	})

	clone := b.backedUpInstance("staff-copy", "124", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Clone = &v1alpha1.SQLCloneSource{SourceInstance: source.Name, SourceUID: string(source.UID)}
	})
	b.ready(clone)
	b.get(clone)

	users := &v1alpha1.SQLUserList{}
	if err := b.env.Client.List(ctx, users, client.InNamespace(backupNamespace)); err != nil {
		t.Fatal(err)
	}
	var names []string
	for i := range users.Items {
		user := &users.Items[i]
		if user.Spec.Instance != clone.Name {
			continue
		}
		names = append(names, user.Spec.Name)
		if len(user.OwnerReferences) != 1 || user.OwnerReferences[0].UID != clone.UID || user.Spec.PasswordVerifier != verifier || user.Spec.Type != sql.UserTypeBuiltIn {
			t.Errorf("user %s = owners %+v, spec %+v", user.Name, user.OwnerReferences, user.Spec)
		}
	}
	if !slices.Equal(names, []string{"App"}) {
		t.Errorf("the clone's users = %v, want the source's only", names)
	}
	if !slices.Equal(clone.Status.DeletedUsers, []string{"Left"}) {
		t.Errorf("the clone remembers %v as deleted, want [Left]", clone.Status.DeletedUsers)
	}
	roles := b.clusterOfBackedUp(clone).Spec.Managed.Roles
	index := func(name string) int {
		return slices.IndexFunc(roles, func(role cnpg.RoleConfiguration) bool { return role.Name == name })
	}
	if i := index("Left"); i < 0 || roles[i].Ensure != cnpg.EnsureAbsent {
		t.Errorf("the clone does not declare the deleted user absent: %+v", roles)
	}
	eventually(t, "the copied user to be a role of the clone", func() bool {
		roles = b.clusterOfBackedUp(clone).Spec.Managed.Roles
		i := index("App")
		return i >= 0 && roles[i].Ensure == cnpg.EnsurePresent && roles[i].Login
	})
}

func sqlBackupsCloneToAPointInTime(t *testing.T, b backend, _ string) {
	source := b.backedUpInstance("history", "112", nil)
	b.instanceReady(source)
	at := metav1.NewTime(time.Now().Add(-time.Hour).UTC().Truncate(time.Second))

	if err := b.env.SetRecoveryWindow(ctx, backupNamespace, "db-112", string(source.UID), at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	refused := b.backedUpInstance("too-old", "113", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Clone = &v1alpha1.SQLCloneSource{SourceInstance: source.Name, SourceUID: string(source.UID), PointInTime: &at}
	})
	// A clone that cannot recover to its time is not left behind, failed, to hold its name.
	eventually(t, "the clone that cannot recover to its time to be removed", func() bool { return b.gone(refused) })
	if b.inProject(&cnpg.Cluster{}, "db-113") {
		t.Error("a clone that cannot recover to its time made a database cluster")
	}

	if err := b.env.SetRecoveryWindow(ctx, backupNamespace, "db-112", string(source.UID), at.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	retried := b.backedUpInstance("too-old", "125", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Clone = &v1alpha1.SQLCloneSource{SourceInstance: source.Name, SourceUID: string(source.UID), PointInTime: &at}
	})
	b.ready(retried)
	target := b.clusterOfBackedUp(retried).Spec.Bootstrap.Recovery.RecoveryTarget
	if target == nil || target.TargetTime != at.UTC().Format(time.RFC3339) || target.BackupID != "" {
		t.Errorf("recovery target = %+v, want the time %s", target, at.UTC().Format(time.RFC3339))
	}
}

// sqlBackupsCloneBeforeARestore clones a restored instance to a time before its restore: the
// servers it has now write a history that starts at the restore, and holds no such time.
func sqlBackupsCloneBeforeARestore(t *testing.T, b backend, _ string) {
	source := b.backedUpInstance("rewound", "118", nil)
	b.instanceReady(source)
	b.backupOf(source, 1_700_000_000_020)
	b.changeBackedUp(source, func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Restore = &v1alpha1.SQLRestoreRequest{
			Sequence: 1, SourceInstance: source.Name, SourceUID: string(source.UID), BackupRunID: "1700000000020",
		}
	})
	eventually(t, "the instance to recover its data", func() bool {
		return b.get(source) && source.Status.RestoredSequence == 1
	})
	b.ready(source)
	at := metav1.NewTime(time.Now().Add(-time.Hour).UTC().Truncate(time.Second))

	refused := b.backedUpInstance("before-restore", "119", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Clone = &v1alpha1.SQLCloneSource{SourceInstance: source.Name, SourceUID: string(source.UID), PointInTime: &at}
	})
	eventually(t, "the clone to a time before the restore to be removed", func() bool { return b.gone(refused) })
	if b.inProject(&cnpg.Cluster{}, "db-119") {
		t.Error("a clone to a time before the restore made a database cluster")
	}

	if err := b.env.SetRecoveryWindow(ctx, backupNamespace, "db-118", string(source.UID)+"-1", at.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	admitted := b.backedUpInstance("after-restore", "122", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Clone = &v1alpha1.SQLCloneSource{SourceInstance: source.Name, SourceUID: string(source.UID), PointInTime: &at}
	})
	b.ready(admitted)
	target := b.clusterOfBackedUp(admitted).Spec.Bootstrap.Recovery.RecoveryTarget
	if target == nil || target.TargetTime != at.UTC().Format(time.RFC3339) {
		t.Errorf("recovery target = %+v, want the time %s", target, at.UTC().Format(time.RFC3339))
	}
}

func sqlBackupsCloneOfAGoneSource(t *testing.T, b backend, _ string) {
	clone := b.backedUpInstance("orphan", "114", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Clone = &v1alpha1.SQLCloneSource{SourceInstance: "never-existed", SourceUID: "00000000-0000-0000-0000-000000000001"}
	})
	if message := b.failed(clone, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "never-existed") {
		t.Errorf("failure message: %s", message)
	}
	if b.inProject(&cnpg.Cluster{}, "db-114") || b.inProject(&networkingv1.NetworkPolicy{}, "sql-db-114") {
		t.Error("a clone without a source made objects")
	}
}

// usersOf lists the names of the users an instance owns, sorted.
func (b backend) usersOf(instance *v1alpha1.SQLInstance) []string {
	b.t.Helper()
	users := &v1alpha1.SQLUserList{}
	if err := b.env.Client.List(ctx, users, client.InNamespace(instance.Namespace)); err != nil {
		b.t.Fatal(err)
	}
	var names []string
	for i := range users.Items {
		if users.Items[i].Spec.Instance == instance.Name && users.Items[i].DeletionTimestamp.IsZero() {
			names = append(names, users.Items[i].Spec.Name)
		}
	}
	slices.Sort(names)
	return names
}

// userOf finds the user an instance owns by its name.
func (b backend) userOf(instance *v1alpha1.SQLInstance, name string) *v1alpha1.SQLUser {
	b.t.Helper()
	users := &v1alpha1.SQLUserList{}
	if err := b.env.Client.List(ctx, users, client.InNamespace(instance.Namespace)); err != nil {
		b.t.Fatal(err)
	}
	for i := range users.Items {
		if users.Items[i].Spec.Instance == instance.Name && users.Items[i].Spec.Name == name {
			return &users.Items[i]
		}
	}
	b.t.Fatalf("the instance %s has no user %s", instance.Name, name)
	return nil
}

// sqlBackupsCloneOutlivesItsSource removes the source of a clone that has been running, and its
// Cluster: the clone is not discarded for it, and does not take back the users its owner deleted.
func sqlBackupsCloneOutlivesItsSource(t *testing.T, b backend, _ string) {
	source := b.backedUpInstance("parent", "126", nil)
	b.instanceReady(source)
	b.ready(b.sqlUser(source, "App", verifier))
	b.ready(b.sqlUser(source, "Spare", verifier))
	clone := b.backedUpInstance("child", "127", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Clone = &v1alpha1.SQLCloneSource{SourceInstance: source.Name, SourceUID: string(source.UID)}
	})
	b.ready(clone)
	eventually(t, "the clone to be marked as made", func() bool { return b.get(clone) && clone.Status.CloneMade })

	spare := b.userOf(clone, "Spare")
	if err := b.env.Client.Delete(ctx, spare); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the deletion to be remembered by the clone", func() bool {
		return b.get(clone) && b.gone(spare) && slices.Equal(clone.Status.DeletedUsers, []string{"Spare"})
	})

	if err := b.env.Client.Delete(ctx, source); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the source to be gone", func() bool { return b.gone(source) })
	if err := b.env.Client.Delete(ctx, b.clusterOfBackedUp(clone)); err != nil {
		t.Fatal(err)
	}

	if message := b.failed(clone, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "parent") {
		t.Errorf("failure message: %s", message)
	}
	// A clone that was never made is deleted as it is reported on: this one is not.
	if !b.get(clone) || !clone.DeletionTimestamp.IsZero() {
		t.Error("the clone was deleted with its source")
	}
	if got := b.usersOf(clone); !slices.Equal(got, []string{"App"}) {
		t.Errorf("the clone's users = %v, want [App]", got)
	}
}

// sqlBackupsRestoreOfAnotherInstance restores a backup of another instance: its users become the
// target's, and the one it deleted after the backup stays deleted.
func sqlBackupsRestoreOfAnotherInstance(t *testing.T, b backend, _ string) {
	source := b.backedUpInstance("donor", "128", nil)
	b.instanceReady(source)
	b.ready(b.sqlUser(source, "App", verifier))
	left := b.sqlUser(source, "Left", verifier)
	b.ready(left)
	b.backupOf(source, 1_700_000_000_030)
	if err := b.env.Client.Delete(ctx, left); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the deletion to be remembered by the source", func() bool {
		return b.get(source) && b.gone(left) && slices.Equal(source.Status.DeletedUsers, []string{"Left"})
	})

	target := b.backedUpInstance("heir", "129", nil)
	b.instanceReady(target)
	b.ready(b.sqlUser(target, "Mine", verifier))
	b.changeBackedUp(target, func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Restore = &v1alpha1.SQLRestoreRequest{
			Sequence: 1, SourceInstance: source.Name, SourceUID: string(source.UID), BackupRunID: "1700000000030",
		}
	})
	eventually(t, "the target to recover the data", func() bool { return b.get(target) && target.Status.RestoredSequence == 1 })
	b.ready(target)

	if got := b.usersOf(target); !slices.Equal(got, []string{"App", "Mine"}) {
		t.Errorf("the target's users = %v, want [App Mine]", got)
	}
	if !slices.Equal(target.Status.DeletedUsers, []string{"Left"}) {
		t.Errorf("the target remembers %v as deleted, want [Left]", target.Status.DeletedUsers)
	}
	roles := b.clusterOfBackedUp(target).Spec.Managed.Roles
	if i := slices.IndexFunc(roles, func(role cnpg.RoleConfiguration) bool { return role.Name == "Left" }); i < 0 || roles[i].Ensure != cnpg.EnsureAbsent {
		t.Errorf("the target does not declare the deleted user absent: %+v", roles)
	}
}

// TestSQLBackupFailures runs the backups of an installation whose store refuses them, and whose
// backups are slow, on a server of its own: the simulated CloudNativePG is paused or made to fail
// for every instance at once.
func TestSQLBackupFailures(t *testing.T) {
	b, _ := startSQLBackups(t)
	instance := b.backedUpInstance("unlucky", "120", nil)
	b.ready(instance)

	t.Run("a backup that is waited for", func(t *testing.T) {
		b := backend{t: t, env: b.env}
		b.env.PauseBackups(true)
		run := b.backupRun(instance, 1_700_000_000_020)
		eventually(t, "the run to be enqueued", func() bool {
			return b.get(run) && run.Status.Phase == sql.BackupEnqueued
		})
		if condition := b.condition(run); condition == nil || condition.Status != metav1.ConditionFalse || !strings.Contains(condition.Message, "backup") {
			t.Errorf("condition = %+v", condition)
		}
		b.env.PauseBackups(false)
		b.ready(run)
	})
	t.Run("a backup that fails", func(t *testing.T) {
		b := backend{t: t, env: b.env}
		b.env.FailBackups(true)
		defer b.env.FailBackups(false)
		run := b.backupRun(instance, 1_700_000_000_021)
		if message := b.failed(run, v1alpha1.ReasonBackendFailed); !strings.Contains(message, kubetest.BackupFailure) {
			t.Errorf("failure message: %s", message)
		}
		if run.Status.Phase != sql.BackupFailed || run.Status.Error != kubetest.BackupFailure {
			t.Errorf("run status = %+v", run.Status)
		}
	})
	t.Run("an instance without backups", func(t *testing.T) {
		b := backend{t: t, env: b.env}
		plain := b.backedUpInstance("bare", "121", func(spec *v1alpha1.SQLInstanceSpec) {
			spec.Settings.BackupConfiguration = v1alpha1.SQLBackupConfiguration{}
		})
		b.ready(plain)
		run := b.backupRun(plain, 1_700_000_000_022)
		if message := b.failed(run, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "turned off") {
			t.Errorf("failure message: %s", message)
		}
	})
}

func TestSQLBackupStoreWithoutCredentials(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithSQLBackend(), kubetest.WithBackupPlugin())
	env.StartCNPGSimulator(t)
	env.StartControllersFor(t, kubetest.Topology(false), kubetest.SQLBackupConfig())
	project := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: backupProject}, Spec: v1alpha1.ProjectSpec{Creator: creator, CreatorUniqueID: creatorUniqueID}}
	if err := env.Client.Create(ctx, project); err != nil {
		t.Fatal(err)
	}
	readyProject(t, env, backupProject)
	b := backend{t: t, env: env}
	instance := b.backedUpInstance("keyless", "130", nil)
	if message := b.failed(instance, v1alpha1.ReasonBackendFailed); !strings.Contains(message, kubetest.BackupCredentials) {
		t.Errorf("failure message: %s", message)
	}
	if b.inProject(&cnpg.Cluster{}, "db-130") {
		t.Error("an instance whose backups cannot be written made servers")
	}
}
