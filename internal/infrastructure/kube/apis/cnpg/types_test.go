package cnpg

import (
	"encoding/json"
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"
)

// decode reads a manifest, refusing a field the types do not mirror: a sample that uses only
// documented fields proves the JSON names are CloudNativePG's.
func decode[T any](t *testing.T, manifest string) T {
	t.Helper()
	var object T
	if err := yaml.UnmarshalStrict([]byte(manifest), &object); err != nil {
		t.Fatalf("decoding %q: %v", manifest, err)
	}
	return object
}

// roundTrip writes an object back as JSON and reads it again, which must change nothing.
func roundTrip[T any](t *testing.T, object T) {
	t.Helper()
	raw, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	var again T
	if err := json.Unmarshal(raw, &again); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(object, again) {
		t.Errorf("round trip changed the object:\n%s", raw)
	}
}

func TestScheme(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	kinds := map[schema.GroupVersion][]string{
		GroupVersion:       {"Cluster", "ClusterList", "Database", "DatabaseList", "Backup", "BackupList", "ScheduledBackup", "ScheduledBackupList"},
		BarmanGroupVersion: {"ObjectStore", "ObjectStoreList"},
	}
	for groupVersion, names := range kinds {
		for _, kind := range names {
			if _, err := scheme.New(groupVersion.WithKind(kind)); err != nil {
				t.Errorf("%s %s: %v", groupVersion, kind, err)
			}
		}
	}
}

func TestClusterWithManagedRoles(t *testing.T) {
	cluster := decode[Cluster](t, `
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: sql-demo
  namespace: cloud-demo-project
spec:
  instances: 2
  imageName: ghcr.io/cloudnative-pg/postgresql@sha256:0123456789abcdef
  inheritedMetadata:
    labels:
      cloudk8s.dev/owner-uid: abc
  enableSuperuserAccess: false
  storage:
    size: 10Gi
    storageClass: fast
  resources:
    requests:
      memory: 614Mi
      cpu: 250m
    limits:
      memory: 614Mi
  affinity:
    enablePodAntiAffinity: true
    topologyKey: topology.kubernetes.io/zone
    podAntiAffinityType: preferred
  postgresql:
    parameters:
      max_connections: "200"
    pg_hba:
      - hostssl all postgres all reject
  managed:
    roles:
      - name: cloudsqlsuperuser
        ensure: present
        login: false
        createdb: true
        createrole: true
        inRoles: [pg_read_all_data, pg_write_all_data, pg_monitor, pg_signal_backend]
      - name: app
        ensure: present
        login: true
        connectionLimit: -1
        inRoles: [cloudsqlsuperuser]
        passwordSecret:
          name: sql-demo-user-app
status:
  instances: 2
  readyInstances: 2
  currentPrimary: sql-demo-1
  phase: Cluster in healthy state
  writeService: sql-demo-rw
  certificates:
    serverCASecret: sql-demo-ca
    serverTLSSecret: sql-demo-server
  managedRolesStatus:
    byStatus:
      reconciled: [app, cloudsqlsuperuser]
`)
	spec := cluster.Spec
	if spec.Instances != 2 || spec.StorageConfiguration.Size != "10Gi" || *spec.StorageConfiguration.StorageClass != "fast" {
		t.Errorf("sizing: %+v", spec)
	}
	if spec.EnableSuperuserAccess == nil || *spec.EnableSuperuserAccess {
		t.Error("enableSuperuserAccess false must be kept")
	}
	if spec.PostgresConfiguration.Parameters["max_connections"] != "200" || len(spec.PostgresConfiguration.PgHBA) != 1 {
		t.Errorf("postgresql: %+v", spec.PostgresConfiguration)
	}
	if spec.Affinity.PodAntiAffinityType != PodAntiAffinityPreferred || *spec.Affinity.EnablePodAntiAffinity != true {
		t.Errorf("affinity: %+v", spec.Affinity)
	}
	roles := spec.Managed.Roles
	if len(roles) != 2 || !roles[0].CreateDB || !roles[0].CreateRole || roles[0].Login ||
		roles[1].PasswordSecret.Name != "sql-demo-user-app" || roles[1].ConnectionLimit != -1 || roles[1].InRoles[0] != "cloudsqlsuperuser" {
		t.Errorf("roles: %+v", roles)
	}
	status := cluster.Status
	if status.ReadyInstances != 2 || status.CurrentPrimary != "sql-demo-1" || status.Phase != PhaseHealthy ||
		status.Certificates.ServerCASecret != ServerCASecret("sql-demo") || status.WriteService != ReadWriteService("sql-demo") ||
		status.ManagedRolesStatus.ByStatus["reconciled"][0] != "app" {
		t.Errorf("status: %+v", status)
	}
	roundTrip(t, cluster)
}

// The manifests of CloudNativePG's recovery documentation.
func TestClusterRecovery(t *testing.T) {
	pitr := decode[Cluster](t, `
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: cluster-restore-pitr
spec:
  instances: 3
  storage:
    size: 5Gi
  bootstrap:
    recovery:
      source: origin
      recoveryTarget:
        backupID: 20220616T142236
        targetTime: "2023-08-11 11:14:21.00000+02"
  externalClusters:
    - name: origin
      plugin:
        name: barman-cloud.cloudnative-pg.io
        parameters:
          barmanObjectName: cluster-example-backup
          serverName: cluster-example
`)
	recovery := pitr.Spec.Bootstrap.Recovery
	if recovery == nil || pitr.Spec.Bootstrap.InitDB != nil || recovery.Source != "origin" ||
		recovery.RecoveryTarget.TargetTime != "2023-08-11 11:14:21.00000+02" || recovery.RecoveryTarget.BackupID != "20220616T142236" {
		t.Errorf("bootstrap: %+v", pitr.Spec.Bootstrap)
	}
	origin := pitr.Spec.ExternalClusters[0]
	if origin.Name != "origin" || origin.Plugin.Name != BarmanPluginName ||
		origin.Plugin.Parameters[BarmanObjectNameParameter] != "cluster-example-backup" ||
		origin.Plugin.Parameters[BarmanServerNameParameter] != "cluster-example" {
		t.Errorf("external cluster: %+v", origin)
	}
	roundTrip(t, pitr)

	fromBackup := decode[Cluster](t, `
spec:
  instances: 1
  bootstrap:
    recovery:
      backup:
        name: backup-example
`)
	if fromBackup.Spec.Bootstrap.Recovery.Backup.Name != "backup-example" {
		t.Errorf("backup source: %+v", fromBackup.Spec.Bootstrap.Recovery)
	}
}

func TestClusterWithBackupPlugin(t *testing.T) {
	cluster := decode[Cluster](t, `
spec:
  instances: 1
  bootstrap:
    initdb:
      database: postgres
      owner: postgres
      encoding: UTF8
      localeCollate: en_US.UTF8
      localeCType: en_US.UTF8
      postInitSQL:
        - ALTER ROLE postgres NOLOGIN
  plugins:
    - name: barman-cloud.cloudnative-pg.io
      isWALArchiver: true
      parameters:
        barmanObjectName: sql-demo
        serverName: uid-1
`)
	initdb := cluster.Spec.Bootstrap.InitDB
	if initdb.Database != "postgres" || initdb.LocaleCollate != "en_US.UTF8" || len(initdb.PostInitSQL) != 1 {
		t.Errorf("initdb: %+v", initdb)
	}
	plugin := cluster.Spec.Plugins[0]
	if plugin.Name != BarmanPluginName || plugin.IsWALArchiver == nil || !*plugin.IsWALArchiver ||
		plugin.Parameters[BarmanObjectNameParameter] != "sql-demo" {
		t.Errorf("plugin: %+v", plugin)
	}
	roundTrip(t, cluster)
}

func TestDatabase(t *testing.T) {
	database := decode[Database](t, `
apiVersion: postgresql.cnpg.io/v1
kind: Database
metadata:
  name: cluster-example-one
spec:
  name: one
  owner: app
  cluster:
    name: cluster-example
  ensure: present
  encoding: UTF8
  localeCollate: en_US.UTF8
  localeCType: en_US.UTF8
  databaseReclaimPolicy: delete
status:
  observedGeneration: 1
  applied: true
`)
	spec := database.Spec
	if spec.Name != "one" || spec.Owner != "app" || spec.ClusterRef.Name != "cluster-example" || spec.Ensure != EnsurePresent ||
		spec.Encoding != "UTF8" || spec.LocaleCollate != "en_US.UTF8" || spec.LocaleCType != "en_US.UTF8" || spec.ReclaimPolicy != "delete" {
		t.Errorf("spec: %+v", spec)
	}
	if database.Status.Applied == nil || !*database.Status.Applied || database.Status.ObservedGeneration != 1 {
		t.Errorf("status: %+v", database.Status)
	}
	roundTrip(t, database)
}

func TestBackup(t *testing.T) {
	backup := decode[Backup](t, `
apiVersion: postgresql.cnpg.io/v1
kind: Backup
metadata:
  name: backup-example
spec:
  method: plugin
  cluster:
    name: cluster-example
  pluginConfiguration:
    name: barman-cloud.cloudnative-pg.io
status:
  backupId: 20260101T030000
  backupName: backup-20260101030000
  serverName: uid-1
  phase: completed
  startedAt: "2026-01-01T03:00:00Z"
  stoppedAt: "2026-01-01T03:01:10Z"
  method: plugin
`)
	if backup.Spec.Method != BackupMethodPlugin || backup.Spec.Cluster.Name != "cluster-example" ||
		backup.Spec.PluginConfiguration.Name != BarmanPluginName {
		t.Errorf("spec: %+v", backup.Spec)
	}
	status := backup.Status
	if status.BackupID != "20260101T030000" || status.Phase != BackupPhaseCompleted || status.StartedAt == nil ||
		status.StoppedAt.Sub(status.StartedAt.Time).Seconds() != 70 || status.ServerName != "uid-1" {
		t.Errorf("status: %+v", status)
	}
	roundTrip(t, backup)

	failed := decode[Backup](t, "status:\n  phase: failed\n  error: the object store refused the credentials\n")
	if failed.Status.Phase != BackupPhaseFailed || failed.Status.Error == "" {
		t.Errorf("failed: %+v", failed.Status)
	}
}

func TestScheduledBackup(t *testing.T) {
	scheduled := decode[ScheduledBackup](t, `
apiVersion: postgresql.cnpg.io/v1
kind: ScheduledBackup
metadata:
  name: backup-example
spec:
  schedule: "0 0 3 * * *"
  backupOwnerReference: cluster
  immediate: false
  cluster:
    name: pg-backup
  method: plugin
  pluginConfiguration:
    name: barman-cloud.cloudnative-pg.io
`)
	spec := scheduled.Spec
	if spec.Schedule != "0 0 3 * * *" || spec.BackupOwnerReference != BackupOwnerCluster || spec.Cluster.Name != "pg-backup" ||
		spec.Method != BackupMethodPlugin || spec.Immediate == nil || *spec.Immediate {
		t.Errorf("spec: %+v", spec)
	}
	roundTrip(t, scheduled)
}

// The manifest of the Barman Cloud plugin's documentation, with MinIO as the store.
func TestObjectStore(t *testing.T) {
	store := decode[ObjectStore](t, `
apiVersion: barmancloud.cnpg.io/v1
kind: ObjectStore
metadata:
  name: minio-store
spec:
  configuration:
    destinationPath: s3://backups/1234/uid-1/
    endpointURL: http://minio:9000
    s3AddressingStyle: path
    endpointCA:
      name: minio-ca
      key: ca.crt
    s3Credentials:
      accessKeyId:
        name: minio-eu
        key: ACCESS_KEY_ID
      secretAccessKey:
        name: minio-eu
        key: ACCESS_SECRET_KEY
      region:
        name: minio-eu
        key: REGION
  retentionPolicy: "7d"
status:
  serverRecoveryWindow:
    uid-1:
      firstRecoverabilityPoint: "2026-01-01T03:01:10Z"
      lastSuccessfulBackupTime: "2026-01-02T03:01:10Z"
`)
	configuration := store.Spec.Configuration
	if configuration.DestinationPath != "s3://backups/1234/uid-1/" || configuration.EndpointURL != "http://minio:9000" ||
		configuration.S3AddressingStyle != "path" || configuration.EndpointCA.Key != "ca.crt" {
		t.Errorf("configuration: %+v", configuration)
	}
	credentials := configuration.S3Credentials
	if credentials.AccessKeyID.Name != "minio-eu" || credentials.AccessKeyID.Key != "ACCESS_KEY_ID" ||
		credentials.SecretAccessKey.Key != "ACCESS_SECRET_KEY" || credentials.Region.Key != "REGION" {
		t.Errorf("credentials: %+v", credentials)
	}
	if store.Spec.RetentionPolicy != "7d" {
		t.Errorf("retention: %q", store.Spec.RetentionPolicy)
	}
	window := store.Status.ServerRecoveryWindow["uid-1"]
	if window.FirstRecoverabilityPoint == nil || window.FirstRecoverabilityPoint.Year() != 2026 || window.LastFailedBackupTime != nil {
		t.Errorf("recovery window: %+v", window)
	}
	roundTrip(t, store)
}

func TestHibernationAnnotation(t *testing.T) {
	if HibernationAnnotation != "cnpg.io/hibernation" || HibernationOn != "on" {
		t.Error("the hibernation annotation is CloudNativePG's")
	}
}
