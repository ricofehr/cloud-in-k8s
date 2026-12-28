package store_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

func sqlInstance(name string, id uint64) sql.Instance {
	return sql.Instance{
		Meta: domain.Meta{ProjectID: computeProject, Name: name, ID: id}, Region: "europe-west1",
		DatabaseVersion: "POSTGRES_17", BackendName: "sql-" + strconv.FormatUint(id, 10),
		Settings: sql.Settings{
			Tier: "db-f1-micro", AvailabilityType: sql.Regional, ActivationPolicy: sql.Always, DataDiskSizeGB: 10,
			SettingsVersion: 1, UserLabels: map[string]string{"env": "dev"}, Unused: `{"pricingPlan":"PER_USE"}`,
			DatabaseFlags: []sql.DatabaseFlag{{Name: "max_connections", Value: "200"}},
			IPConfiguration: sql.IPConfiguration{
				IPv4Enabled: true, PrivateNetwork: "projects/compute-project/global/networks/net-a", AllocatedIPRange: "sql-range",
				AuthorizedNetworks: []sql.AuthorizedNetwork{{Name: "office", Value: "203.0.113.0/24"}}, SSLMode: sql.SSLEncryptedOnly,
			},
			BackupConfiguration: sql.BackupConfiguration{
				Enabled: true, StartTime: "03:00", PointInTimeRecoveryEnabled: true, TransactionLogRetentionDays: 7, RetainedBackups: 7,
			},
		},
	}
}

func TestSQLStores(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithSQLBackend())
	namespaceName := v1alpha1.ProjectNamespace(computeProject)
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespaceName}}); err != nil {
		t.Fatal(err)
	}
	instances := store.NewSQLInstances(env.Client)
	databases := store.NewSQLDatabases(env.Client)
	users := store.NewSQLUsers(env.Client)
	runs := store.NewSQLBackupRuns(env.Client)

	t.Run("instances", func(t *testing.T) {
		created, err := instances.Create(ctx, sqlInstance("db1", 41))
		if err != nil || created.UID == "" || created.ID != 41 || created.Ready {
			t.Fatalf("create: %+v, %v", created, err)
		}
		_, err = instances.Create(ctx, sqlInstance("db1", 42))
		wantStatus(t, "duplicate", err, apierror.AlreadyExists)
		longName := "a" + strings.Repeat("b", 97)
		if _, err := instances.Create(ctx, sqlInstance(longName, 43)); err != nil {
			t.Errorf("a name of 98 characters: %v", err)
		}
		if got, err := instances.Get(ctx, computeProject, "", longName); err != nil || got.Name != longName {
			t.Errorf("get the long name: %+v, %v", got, err)
		}

		got, err := instances.Get(ctx, computeProject, "", "db1")
		if err != nil {
			t.Fatal(err)
		}
		want := sqlInstance("db1", 41)
		if got.Name != "db1" || got.Region != want.Region || got.DatabaseVersion != "POSTGRES_17" || got.BackendName != "sql-41" ||
			got.ProjectID != computeProject || got.CreationTime.IsZero() || got.Generation != 1 {
			t.Errorf("get: %+v", got)
		}
		settings := got.Settings
		if settings.Tier != "db-f1-micro" || settings.AvailabilityType != sql.Regional || settings.DataDiskSizeGB != 10 ||
			settings.SettingsVersion != 1 || settings.UserLabels["env"] != "dev" || settings.Unused != want.Settings.Unused ||
			len(settings.DatabaseFlags) != 1 || settings.DatabaseFlags[0].Value != "200" {
			t.Errorf("settings: %+v", settings)
		}
		if settings.IPConfiguration.PrivateNetwork != want.Settings.IPConfiguration.PrivateNetwork || !settings.IPConfiguration.IPv4Enabled ||
			settings.IPConfiguration.AuthorizedNetworks[0].Value != "203.0.113.0/24" || settings.IPConfiguration.SSLMode != sql.SSLEncryptedOnly ||
			settings.IPConfiguration.AllocatedIPRange != "sql-range" {
			t.Errorf("ip configuration: %+v", settings.IPConfiguration)
		}
		if settings.BackupConfiguration != want.Settings.BackupConfiguration {
			t.Errorf("backup configuration: %+v", settings.BackupConfiguration)
		}
		if got.Clone != nil || got.Restore != nil || got.State != "" {
			t.Errorf("nothing observed or asked yet: %+v", got)
		}

		for _, missing := range []string{"ghost", "Bad_Name", "a.b", "db1-"} {
			_, err := instances.Get(ctx, computeProject, "", missing)
			wantStatus(t, "get "+missing, err, apierror.NotFound)
		}
		if list, err := instances.List(ctx, computeProject); err != nil || len(list) != 2 {
			t.Errorf("list: %+v, %v", list, err)
		}
		if list, err := instances.List(ctx, "no-such-project"); err != nil || len(list) != 0 {
			t.Errorf("list of an absent project: %+v, %v", list, err)
		}

		updated, err := instances.Update(ctx, computeProject, "", "db1", func(i *sql.Instance) error {
			i.Settings.Tier, i.Settings.SettingsVersion, i.Settings.DataDiskSizeGB = "db-g1-small", 2, 20
			i.RestartSequence = 3
			i.Restore = &sql.RestoreRequest{Sequence: 1, SourceInstance: "other", SourceInstanceUID: "uid-9", BackupRunID: 1700000000000}
			return nil
		})
		if err != nil || updated.Settings.Tier != "db-g1-small" || updated.Generation != 2 || updated.UID != created.UID ||
			updated.RestartSequence != 3 || updated.Restore == nil || updated.Restore.BackupRunID != 1700000000000 || updated.Restore.Sequence != 1 {
			t.Errorf("update: %+v, %v", updated, err)
		}
		if _, err := instances.Update(ctx, computeProject, "", "db1", func(i *sql.Instance) error {
			i.Restore.Sequence = 0
			return nil
		}); err == nil {
			t.Error("lowering the restore sequence must be refused")
		}
	})

	t.Run("immutable fields", func(t *testing.T) {
		object := &v1alpha1.SQLInstance{}
		key := client.ObjectKey{Namespace: namespaceName, Name: "db1"}
		for name, change := range map[string]func(*v1alpha1.SQLInstance){
			"id":               func(o *v1alpha1.SQLInstance) { o.Spec.ID = "99" },
			"region":           func(o *v1alpha1.SQLInstance) { o.Spec.Region = "europe-west2" },
			"database version": func(o *v1alpha1.SQLInstance) { o.Spec.DatabaseVersion = "POSTGRES_16" },
			"backend name":     func(o *v1alpha1.SQLInstance) { o.Spec.BackendName = "sql-other" },
			"clone added": func(o *v1alpha1.SQLInstance) {
				o.Spec.Clone = &v1alpha1.SQLCloneSource{SourceInstance: "x", SourceUID: "u"}
			},
		} {
			if err := env.Client.Get(ctx, key, object); err != nil {
				t.Fatal(err)
			}
			change(object)
			if err := env.Client.Update(ctx, object); !apierrors.IsInvalid(err) {
				t.Errorf("changing the %s must be refused by the API server, got %v", name, err)
			}
		}
		for name, change := range map[string]func(*v1alpha1.SQLInstance){
			"availability": func(o *v1alpha1.SQLInstance) { o.Spec.Settings.AvailabilityType = "GLOBAL" },
			"policy":       func(o *v1alpha1.SQLInstance) { o.Spec.Settings.ActivationPolicy = "ON_DEMAND" },
			"disk shrink":  func(o *v1alpha1.SQLInstance) { o.Spec.Settings.DataDiskSizeGB = 5 },
		} {
			if err := env.Client.Get(ctx, key, object); err != nil {
				t.Fatal(err)
			}
			change(object)
			if err := env.Client.Update(ctx, object); !apierrors.IsInvalid(err) {
				t.Errorf("an invalid %s must be refused by the API server, got %v", name, err)
			}
		}
	})

	t.Run("observed state", func(t *testing.T) {
		object := &v1alpha1.SQLInstance{}
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: namespaceName, Name: "db1"}, object); err != nil {
			t.Fatal(err)
		}
		expiry := metav1.NewTime(time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC))
		object.Status.State = sql.StateRunnable
		object.Status.GCEZone, object.Status.SecondaryGCEZone = "europe-west1-b", "europe-west1-c"
		object.Status.IPAddresses = []v1alpha1.SQLIPAddress{{Type: sql.AddressPrivate, IPAddress: "10.60.0.2"}, {Type: sql.AddressPrimary, IPAddress: "192.0.2.10"}}
		object.Status.ServerCACert = &v1alpha1.SQLServerCACert{Cert: "-----BEGIN CERTIFICATE-----", CommonName: "ca", ExpirationTime: &expiry}
		object.Status.RestoredSequence = 1
		object.Status.RefusedRestore = &v1alpha1.SQLRestoreRefusal{Sequence: 2, Message: "the backup run no longer exists"}
		object.Status.ObservedGeneration = object.Generation
		object.Status.Conditions = []metav1.Condition{{
			Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Provisioned", LastTransitionTime: metav1.Now(),
		}}
		if err := env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
		got, err := instances.Get(ctx, computeProject, "", "db1")
		if err != nil || !got.Ready || got.ObservedGeneration != got.Generation || got.State != sql.StateRunnable ||
			got.GCEZone != "europe-west1-b" || got.SecondaryGCEZone != "europe-west1-c" || got.RestoredSequence != 1 {
			t.Fatalf("get: %+v, %v", got, err)
		}
		if want := (&sql.RestoreRefusal{Sequence: 2, Message: "the backup run no longer exists"}); got.RefusedRestore == nil || *got.RefusedRestore != *want {
			t.Errorf("refused restore: %+v", got.RefusedRestore)
		}
		if len(got.IPAddresses) != 2 || got.IPAddresses[0] != (sql.IPAddress{Type: "PRIVATE", Address: "10.60.0.2"}) {
			t.Errorf("addresses: %+v", got.IPAddresses)
		}
		if got.ServerCA == nil || got.ServerCA.CommonName != "ca" || !got.ServerCA.ExpirationTime.Equal(expiry.Time) {
			t.Errorf("server CA: %+v", got.ServerCA)
		}
		if got.ConnectionName() != "compute-project:europe-west1:db1" {
			t.Errorf("connection name: %s", got.ConnectionName())
		}

		object.Status.ProducerSubnetwork = "db1-private"
		if err := env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
		object.Status.ProducerSubnetwork = "other"
		if err := env.Client.Status().Update(ctx, object); !apierrors.IsInvalid(err) {
			t.Errorf("an instance keeps its private block, got %v", err)
		}
	})

	t.Run("clone", func(t *testing.T) {
		clone := sqlInstance("db1-clone", 44)
		clone.Clone = &sql.CloneSource{Instance: "db1", InstanceUID: "uid-1", PointInTime: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)}
		if _, err := instances.Create(ctx, clone); err != nil {
			t.Fatal(err)
		}
		got, err := instances.Get(ctx, computeProject, "", "db1-clone")
		if err != nil || got.Clone == nil || got.Clone.Instance != "db1" || got.Clone.InstanceUID != "uid-1" ||
			!got.Clone.PointInTime.Equal(clone.Clone.PointInTime) {
			t.Errorf("clone: %+v, %v", got.Clone, err)
		}
		latest := sqlInstance("db1-latest", 45)
		latest.Clone = &sql.CloneSource{Instance: "db1", InstanceUID: "uid-1"}
		if _, err := instances.Create(ctx, latest); err != nil {
			t.Fatal(err)
		}
		if got, err := instances.Get(ctx, computeProject, "", "db1-latest"); err != nil || got.Clone == nil || !got.Clone.PointInTime.IsZero() {
			t.Errorf("clone without a time: %+v, %v", got.Clone, err)
		}
	})

	owner, err := instances.Get(ctx, computeProject, "", "db1")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("databases", func(t *testing.T) {
		app := sql.Database{Instance: "db1", InstanceUID: owner.UID, Charset: "UTF8", Collation: "en_US.UTF8"}
		app.ProjectID, app.Name = computeProject, "app_2"
		created, err := databases.Create(ctx, app)
		if err != nil || created.UID == "" || created.Name != "app_2" || created.Instance != "db1" || created.InstanceUID != owner.UID {
			t.Fatalf("create: %+v, %v", created, err)
		}
		_, err = databases.Create(ctx, app)
		wantStatus(t, "duplicate", err, apierror.AlreadyExists)
		upper := app
		upper.Name = "App_2"
		if _, err := databases.Create(ctx, upper); err != nil {
			t.Errorf("names differing by case are different databases: %v", err)
		}
		other := app
		other.Instance, other.InstanceUID = "db1-clone", ""
		if _, err := databases.Create(ctx, other); err != nil {
			t.Errorf("the same name in another instance: %v", err)
		}

		got, err := databases.Get(ctx, computeProject, "db1", "app_2")
		if err != nil || got.Name != "app_2" || got.Charset != "UTF8" || got.Collation != "en_US.UTF8" {
			t.Errorf("get: %+v, %v", got, err)
		}
		_, err = databases.Get(ctx, computeProject, "db1", "ghost")
		wantStatus(t, "get a missing database", err, apierror.NotFound)
		_, err = databases.Get(ctx, computeProject, "ghost", "app_2")
		wantStatus(t, "get from a missing instance", err, apierror.NotFound)

		list, err := databases.ListIn(ctx, computeProject, "db1")
		if err != nil || len(list) != 2 {
			t.Fatalf("list of db1: %+v, %v", list, err)
		}
		names := []string{list[0].Name, list[1].Name}
		slices.Sort(names)
		if !slices.Equal(names, []string{"App_2", "app_2"}) {
			t.Errorf("listed names: %v", names)
		}
		if all, err := databases.List(ctx, computeProject); err != nil || len(all) != 3 {
			t.Errorf("list of all: %+v, %v", all, err)
		}

		object := &v1alpha1.SQLDatabase{}
		objects := &v1alpha1.SQLDatabaseList{}
		if err := env.Client.List(ctx, objects, client.InNamespace(namespaceName)); err != nil {
			t.Fatal(err)
		}
		for _, item := range objects.Items {
			if !strings.HasPrefix(item.Name, "db1.") && !strings.HasPrefix(item.Name, "db1-clone.") {
				t.Errorf("object %q is not named after its instance", item.Name)
			}
			if item.Spec.Name == "app_2" && item.Spec.Instance == "db1" {
				object = item.DeepCopy()
			}
		}
		if len(object.OwnerReferences) != 1 || object.OwnerReferences[0].Kind != "SQLInstance" || string(object.OwnerReferences[0].UID) != owner.UID {
			t.Errorf("owner references: %+v", object.OwnerReferences)
		}
		for name, change := range map[string]func(*v1alpha1.SQLDatabase){
			"name":      func(o *v1alpha1.SQLDatabase) { o.Spec.Name = "renamed" },
			"instance":  func(o *v1alpha1.SQLDatabase) { o.Spec.Instance = "db1-clone" },
			"charset":   func(o *v1alpha1.SQLDatabase) { o.Spec.Charset = "LATIN1" },
			"collation": func(o *v1alpha1.SQLDatabase) { o.Spec.Collation = "C" },
		} {
			changed := object.DeepCopy()
			change(changed)
			if err := env.Client.Update(ctx, changed); !apierrors.IsInvalid(err) {
				t.Errorf("changing the %s must be refused by the API server, got %v", name, err)
			}
		}

		if err := databases.Delete(ctx, computeProject, "db1", "app_2"); err != nil {
			t.Errorf("delete: %v", err)
		}
		_, err = databases.Get(ctx, computeProject, "db1", "app_2")
		wantStatus(t, "get a deleted database", err, apierror.NotFound)
	})

	t.Run("users", func(t *testing.T) {
		verifier := "SCRAM-SHA-256$4096:c2FsdA==$c3RvcmVk:c2VydmVy"
		app := sql.User{Instance: "db1", InstanceUID: owner.UID, Type: sql.UserTypeBuiltIn, PasswordVerifier: verifier}
		app.ProjectID, app.Name = computeProject, "App.User-1"
		created, err := users.Create(ctx, app)
		if err != nil || created.Name != "App.User-1" || created.PasswordVerifier != verifier || created.InstanceUID != owner.UID {
			t.Fatalf("create: %+v, %v", created, err)
		}
		_, err = users.Create(ctx, app)
		wantStatus(t, "duplicate", err, apierror.AlreadyExists)

		bad := app
		bad.Name, bad.PasswordVerifier = "clear", "hunter2"
		_, err = users.Create(ctx, bad)
		wantStatus(t, "a password that is no verifier", err, apierror.InvalidArgument)
		noPassword := app
		noPassword.Name, noPassword.PasswordVerifier = "nopass", ""
		if _, err := users.Create(ctx, noPassword); err != nil {
			t.Errorf("a user without a password: %v", err)
		}
		iam := app
		iam.Name, iam.Type = "iam-user", "CLOUD_IAM_USER"
		_, err = users.Create(ctx, iam)
		wantStatus(t, "another type", err, apierror.InvalidArgument)

		updated, err := users.Update(ctx, computeProject, "db1", "App.User-1", func(u *sql.User) error {
			u.PasswordVerifier = "SCRAM-SHA-256$4096:b3RoZXI=$a2V5:a2V5Mg=="
			return nil
		})
		if err != nil || updated.PasswordVerifier == verifier || updated.Generation != 2 {
			t.Errorf("update: %+v, %v", updated, err)
		}
		list, err := users.ListIn(ctx, computeProject, "db1")
		if err != nil || len(list) != 2 {
			t.Errorf("list of db1: %+v, %v", list, err)
		}
		if err := users.Delete(ctx, computeProject, "db1", "App.User-1"); err != nil {
			t.Errorf("delete: %v", err)
		}
		_, err = users.Get(ctx, computeProject, "db1", "App.User-1")
		wantStatus(t, "get a deleted user", err, apierror.NotFound)
		_, err = users.Get(ctx, computeProject, "db1", strings.Repeat("a", 64))
		wantStatus(t, "a name too long to be a user", err, apierror.NotFound)
	})

	t.Run("backup runs", func(t *testing.T) {
		run := sql.BackupRun{
			ID: 1767225600000, Instance: "db1", InstanceUID: owner.UID, Type: sql.BackupOnDemand, Description: "before the migration",
		}
		run.ProjectID, run.Name = computeProject, "1767225600000"
		created, err := runs.Create(ctx, run)
		if err != nil || created.ID != 1767225600000 || created.Status != sql.BackupEnqueued || created.Name != "1767225600000" {
			t.Fatalf("create: %+v, %v", created, err)
		}
		_, err = runs.Create(ctx, run)
		wantStatus(t, "duplicate", err, apierror.AlreadyExists)
		second := run
		second.ID, second.Name = 1767225700000, "1767225700000"
		if _, err := runs.Create(ctx, second); err != nil {
			t.Fatal(err)
		}

		object := &v1alpha1.SQLBackupRun{}
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: namespaceName, Name: "db1.1767225600000"}, object); err != nil {
			t.Fatal(err)
		}
		started, stopped := metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 1, 0, time.UTC)), metav1.NewTime(time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC))
		object.Status.Phase, object.Status.StartTime, object.Status.EndTime = sql.BackupSuccessful, &started, &stopped
		if err := env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
		got, err := runs.Get(ctx, computeProject, "db1", "1767225600000")
		if err != nil || got.Status != sql.BackupSuccessful || !got.StartTime.Equal(started.Time) || !got.EndTime.Equal(stopped.Time) ||
			got.Description != "before the migration" || got.Type != sql.BackupOnDemand || got.InstanceUID != owner.UID {
			t.Errorf("get: %+v, %v", got, err)
		}
		if list, err := runs.ListIn(ctx, computeProject, "db1"); err != nil || len(list) != 2 {
			t.Errorf("list: %+v, %v", list, err)
		}
		if list, err := runs.ListIn(ctx, computeProject, "db1-clone"); err != nil || len(list) != 0 {
			t.Errorf("list of another instance: %+v, %v", list, err)
		}
		for _, missing := range []string{"ghost", "12a", "-1", "99999999999999999999"} {
			_, err := runs.Get(ctx, computeProject, "db1", missing)
			wantStatus(t, "get "+missing, err, apierror.NotFound)
		}

		changed := object.DeepCopy()
		changed.Spec.BackupID = "1"
		if err := env.Client.Update(ctx, changed); !apierrors.IsInvalid(err) {
			t.Errorf("changing the id must be refused by the API server, got %v", err)
		}
		if err := runs.Delete(ctx, computeProject, "db1", "1767225600000"); err != nil {
			t.Errorf("delete: %v", err)
		}
		_, err = runs.Get(ctx, computeProject, "db1", "1767225600000")
		wantStatus(t, "get a deleted run", err, apierror.NotFound)
	})

	t.Run("automated backup runs", func(t *testing.T) {
		scheduled := &cnpg.Backup{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespaceName, Name: "sql-41-20261201030000"},
			Spec:       cnpg.BackupSpec{Cluster: cnpg.LocalObjectReference{Name: "sql-41"}, Method: cnpg.BackupMethodPlugin},
		}
		onDemand := &cnpg.Backup{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: namespaceName, Name: "sql-41-1767225700000",
				Labels: map[string]string{v1alpha1.OwnerUIDLabel: "a-run", store.BackupRunIDLabel: "1767225700000"},
			},
			Spec: cnpg.BackupSpec{Cluster: cnpg.LocalObjectReference{Name: "sql-41"}, Method: cnpg.BackupMethodPlugin},
		}
		another := &cnpg.Backup{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespaceName, Name: "sql-43-20261201030000"},
			Spec:       cnpg.BackupSpec{Cluster: cnpg.LocalObjectReference{Name: "sql-43"}, Method: cnpg.BackupMethodPlugin},
		}
		for _, backup := range []*cnpg.Backup{scheduled, onDemand, another} {
			if err := env.Client.Create(ctx, backup); err != nil {
				t.Fatal(err)
			}
		}
		id := strconv.FormatInt(scheduled.CreationTimestamp.UnixMilli(), 10)

		listed, err := runs.ListIn(ctx, computeProject, "db1")
		if err != nil || len(listed) != 2 {
			t.Fatalf("list: %+v, %v", listed, err)
		}
		index := slices.IndexFunc(listed, func(run sql.BackupRun) bool { return run.Type == sql.BackupAutomated })
		if index < 0 || listed[index].Name != id || listed[index].Status != sql.BackupEnqueued || listed[index].Instance != "db1" || listed[index].InstanceUID == "" {
			t.Fatalf("the automated run: %+v", listed)
		}

		started, stopped := metav1.NewTime(scheduled.CreationTimestamp.Add(time.Second)), metav1.NewTime(scheduled.CreationTimestamp.Add(time.Minute))
		scheduled.Status = cnpg.BackupStatus{Phase: cnpg.BackupPhaseCompleted, BackupID: "20261201T030000", StartedAt: &started, StoppedAt: &stopped}
		if err := env.Client.Status().Update(ctx, scheduled); err != nil {
			t.Fatal(err)
		}
		got, err := runs.Get(ctx, computeProject, "db1", id)
		if err != nil || got.Status != sql.BackupSuccessful || !got.Ready || got.Type != sql.BackupAutomated ||
			!got.StartTime.Equal(started.Time) || !got.EndTime.Equal(stopped.Time) {
			t.Errorf("get: %+v, %v", got, err)
		}
		if others, err := runs.ListIn(ctx, computeProject, "db1-latest"); err != nil || len(others) != 0 {
			t.Errorf("list of an instance with another cluster: %+v, %v", others, err)
		}
		if _, err := runs.ListIn(ctx, computeProject, "ghost"); err == nil {
			t.Error("a list for an instance that does not exist must fail")
		}

		if err := runs.Delete(ctx, computeProject, "db1", id); err != nil {
			t.Errorf("delete: %v", err)
		}
		_, err = runs.Get(ctx, computeProject, "db1", id)
		wantStatus(t, "get a deleted automated run", err, apierror.NotFound)
		wantStatus(t, "delete it again", runs.Delete(ctx, computeProject, "db1", id), apierror.NotFound)
	})

	t.Run("delete with the instance", func(t *testing.T) {
		// The garbage collector does not run in the test API server: the owner reference is what
		// would make it remove what the instance holds.
		list := &v1alpha1.SQLUserList{}
		if err := env.Client.List(ctx, list, client.InNamespace(namespaceName)); err != nil {
			t.Fatal(err)
		}
		for _, item := range list.Items {
			if item.Spec.Instance == "db1" && len(item.OwnerReferences) != 1 {
				t.Errorf("user %q has no owner", item.Spec.Name)
			}
		}
		if err := instances.Delete(ctx, computeProject, "", "db1-latest"); err != nil {
			t.Errorf("delete: %v", err)
		}
		_, err := instances.Get(ctx, computeProject, "", "db1-latest")
		wantStatus(t, "get a deleted instance", err, apierror.NotFound)
	})

	t.Run("project that does not exist", func(t *testing.T) {
		missing := sqlInstance("db2", 50)
		missing.ProjectID = "no-such-project"
		_, err := instances.Create(ctx, missing)
		wantStatus(t, "create", err, apierror.NotFound)
	})
}
