package sql_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	appiam "github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	appsql "github.com/ricofehr/cloud-in-k8s/internal/application/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	computedomain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	domainiam "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	rmdomain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

const (
	project = "demo-project"
	region  = "us-central1"
)

var (
	ctx      = context.Background()
	owner    = principal("owner", 1)
	viewer   = principal("viewer", 2)
	client   = principal("client", 3)
	stranger = principal("stranger", 4)
	roleOf   = map[string]auth.Principal{"roles/owner": owner, "roles/cloudsql.viewer": viewer, "roles/cloudsql.client": client}
)

func principal(name string, number int) auth.Principal {
	return auth.Principal{Email: name + "@platform-system.iam.gserviceaccount.com", UniqueID: "10000000000000000000" + strconv.Itoa(number)}
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

type fixture struct {
	*appsql.Service
	instances *apptest.ComputeStore[domain.Instance]
	databases *apptest.ComputeStore[domain.Database]
	users     *apptest.ComputeStore[domain.User]
	runs      *apptest.ComputeStore[domain.BackupRun]
	// now is the time of the service's clock, which a test moves by hand.
	now time.Time
}

func catalog() domain.Catalog {
	return domain.Catalog{
		Versions: []string{"POSTGRES_16", "POSTGRES_17"},
		Tiers: []domain.Tier{
			{Name: "db-g1-small", MilliCPU: 1000, RAMBytes: 1745879040, DiskQuotaGB: 3070},
			{Name: "db-f1-micro", MilliCPU: 1000, RAMBytes: 645922816, DiskQuotaGB: 3070},
		},
		Flags: []domain.Flag{
			{Name: "max_connections", Type: domain.FlagInteger, Min: 14, Max: 262143, RequiresRestart: true},
			{Name: "log_connections", Type: domain.FlagBoolean},
			{Name: "io_method", Type: domain.FlagEnum, Allowed: []string{"sync", "worker"}, Versions: []string{"POSTGRES_17"}},
		},
		Capabilities: domain.Capabilities{Backups: true, PrivateIP: true, PublicIP: true},
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	memory := apptest.NewMemory()
	policy := domainiam.Policy{MemberIDs: map[string]string{}}
	for role, caller := range roleOf {
		member := domainiam.ServiceAccountMember(caller.Email)
		policy.Bindings = append(policy.Bindings, domainiam.Binding{Role: role, Members: []string{member}})
		policy.MemberIDs[member] = caller.UniqueID
	}
	memory.SetAdminPolicy(policy)
	must(memory.Projects.Create(ctx, rmdomain.Project{ID: project}))
	memory.Activate(project)
	f := &fixture{
		instances: apptest.NewSQLInstanceStore(), databases: apptest.NewSQLDatabaseStore(), users: apptest.NewSQLUserStore(),
		runs: apptest.NewSQLBackupRunStore(), now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
	}
	nextID := uint64(5000)
	f.Service = &appsql.Service{
		Instances: f.instances, Databases: f.databases, Users: f.users, BackupRuns: f.runs,
		Now:     func() time.Time { return f.now },
		Catalog: catalog(), InstanceQuota: 2,
		Topology:   computedomain.Topology{Regions: []computedomain.Region{{Name: region}, {Name: "europe-west1"}}},
		Authorizer: &appiam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy},
		NewID:      func() (uint64, error) { nextID++; return nextID, nil },
	}
	return f
}

func request(name string) domain.InsertRequest {
	return domain.InsertRequest{Instance: domain.Instance{
		Meta: computedomain.Meta{ProjectID: project, Name: name}, Region: region, DatabaseVersion: "POSTGRES_17",
		Settings: domain.Settings{Tier: "db-f1-micro", IPConfiguration: domain.IPConfiguration{IPv4Enabled: true}},
	}}
}

// create inserts the instance db1 and lets the platform bring it up.
func (f *fixture) create(t *testing.T) domain.Instance {
	t.Helper()
	must(f.InsertInstance(ctx, owner, request("db1")))
	f.instances.Reconcile(project, "", "db1", func(i *domain.Instance) { i.State = domain.StateRunnable })
	return must(f.GetInstance(ctx, owner, project, "db1"))
}

func wantStatus(t *testing.T, name string, err error, status apierror.Status) {
	t.Helper()
	if !apierror.Is(err, status) {
		t.Errorf("%s: got %v, want %s", name, err, status)
	}
}

func wantMessage(t *testing.T, name string, err error, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		if err == nil || !strings.Contains(err.Error(), fragment) {
			t.Errorf("%s: error %v lacks %q", name, err, fragment)
		}
	}
}

func TestInstanceLifecycle(t *testing.T) {
	f := newFixture(t)
	op := must(f.InsertInstance(ctx, owner, request("db1")))
	if op.Type() != "CREATE" || op.Instance() != "db1" || op.Resource() != "" || op.State.Done {
		t.Errorf("insert operation: %+v (%s)", op, op.Type())
	}
	created := must(f.GetInstance(ctx, owner, project, "db1"))
	if created.Settings.SettingsVersion != 1 || created.Settings.DataDiskSizeGB != domain.DefaultDiskSizeGB ||
		created.Settings.AvailabilityType != domain.Zonal || created.BackendName != "db-5001" || created.ID != 5001 {
		t.Errorf("created instance: %+v", created)
	}
	if created.ReportedState() != domain.StatePendingCreate {
		t.Errorf("state before the platform acted: %s", created.ReportedState())
	}

	polled := must(f.GetOperation(ctx, owner, project, op.Ref.Encode()))
	if polled.State.Done {
		t.Error("the operation is done before the instance is ready")
	}
	f.instances.Reconcile(project, "", "db1", func(i *domain.Instance) { i.State = domain.StateRunnable })
	if polled = must(f.GetOperation(ctx, owner, project, op.Ref.Encode())); !polled.State.Done || polled.State.Err != nil {
		t.Errorf("the operation after reconciliation: %+v", polled.State)
	}

	must(f.InsertInstance(ctx, owner, request("a-first")))
	listed := must(f.ListInstances(ctx, owner, project))
	if len(listed) != 2 || listed[0].Name != "a-first" || listed[1].Name != "db1" {
		t.Errorf("list: %+v", listed)
	}

	deleted := must(f.DeleteInstance(ctx, owner, project, "db1"))
	if deleted.Type() != "DELETE" {
		t.Errorf("delete operation type: %s", deleted.Type())
	}
	if poll := must(f.GetOperation(ctx, owner, project, deleted.Ref.Encode())); !poll.State.Done {
		t.Errorf("a delete operation of an instance that is gone is not done: %+v", poll)
	}
}

func TestInsertRefusals(t *testing.T) {
	f := newFixture(t)
	must(f.InsertInstance(ctx, owner, request("taken")))
	with := func(change func(*domain.InsertRequest)) domain.InsertRequest {
		r := request("db1")
		change(&r)
		return r
	}
	cases := map[string]struct {
		request domain.InsertRequest
		status  apierror.Status
		message string
	}{
		"duplicate name": {request("taken"), apierror.AlreadyExists, "taken"},
		"bad name":       {with(func(r *domain.InsertRequest) { r.Instance.Name = "Bad_Name" }), apierror.InvalidArgument, "Bad_Name"},
		"other engine":   {with(func(r *domain.InsertRequest) { r.Instance.DatabaseVersion = "MYSQL_8_0" }), apierror.InvalidArgument, "MYSQL_8_0"},
		"unknown tier":   {with(func(r *domain.InsertRequest) { r.Instance.Settings.Tier = "db-custom-1-3840" }), apierror.InvalidArgument, "db-custom-1-3840"},
		"unknown region": {with(func(r *domain.InsertRequest) { r.Instance.Region = "mars-north1" }), apierror.InvalidArgument, "mars-north1"},
		"no address": {with(func(r *domain.InsertRequest) { r.Instance.Settings.IPConfiguration.IPv4Enabled = false }),
			apierror.InvalidArgument, "no address"},
		"root password": {with(func(r *domain.InsertRequest) { r.RootPassword = "secret" }), apierror.InvalidArgument, "rootPassword"},
		"read replica":  {with(func(r *domain.InsertRequest) { r.MasterInstanceName = "other" }), apierror.InvalidArgument, "masterInstanceName"},
		"unknown flag": {with(func(r *domain.InsertRequest) {
			r.Instance.Settings.DatabaseFlags = []domain.DatabaseFlag{{Name: "shared_preload_libraries", Value: "x"}}
		}), apierror.InvalidArgument, "shared_preload_libraries"},
		"client certificate mode": {with(func(r *domain.InsertRequest) {
			r.Instance.Settings.IPConfiguration.SSLMode = domain.SSLTrustedClientRequired
		}), apierror.InvalidArgument, "client certificates are not checked"},
		"disk over quota": {with(func(r *domain.InsertRequest) { r.Instance.Settings.DataDiskSizeGB = 4000 }), apierror.InvalidArgument, "dataDiskSizeGb"},
	}
	for name, tc := range cases {
		_, err := f.InsertInstance(ctx, owner, tc.request)
		wantStatus(t, name, err, tc.status)
		wantMessage(t, name, err, tc.message)
	}
	_, err := f.InsertInstance(ctx, owner, request("taken"))
	if exists := apierror.From(err); exists.Reason != "instanceAlreadyExists" {
		t.Errorf("reason of a taken name: %q", exists.Reason)
	}

	must(f.InsertInstance(ctx, owner, request("second")))
	_, err = f.InsertInstance(ctx, owner, request("third"))
	wantStatus(t, "quota", err, apierror.ResourceExhausted)
	wantMessage(t, "quota", err, "quota")
}

func TestPermissions(t *testing.T) {
	f := newFixture(t)
	f.create(t)
	_, err := f.InsertInstance(ctx, stranger, request("db2"))
	wantStatus(t, "stranger inserts", err, apierror.PermissionDenied)
	_, err = f.InsertInstance(ctx, viewer, request("db2"))
	wantStatus(t, "viewer inserts", err, apierror.PermissionDenied)
	if _, err := f.GetInstance(ctx, viewer, project, "db1"); err != nil {
		t.Errorf("viewer reads: %v", err)
	}
	_, err = f.ConnectSettings(ctx, viewer, project, "db1")
	wantStatus(t, "viewer connects", err, apierror.PermissionDenied)
	if _, err := f.ConnectSettings(ctx, client, project, "db1"); err != nil {
		t.Errorf("client connects: %v", err)
	}
	_, err = f.ListUsers(ctx, viewer, project, "db1")
	wantStatus(t, "viewer lists users", err, apierror.PermissionDenied)
	_, err = f.DeleteInstance(ctx, viewer, project, "db1")
	wantStatus(t, "viewer deletes", err, apierror.PermissionDenied)
	_, err = f.ListTiers(ctx, stranger, project)
	wantStatus(t, "stranger lists tiers", err, apierror.PermissionDenied)
}

// proposing builds the settings change a patch makes: its fields onto the current settings.
func proposing(version int64, change func(*domain.Settings)) appsql.Update {
	return appsql.Update{Settings: func(current domain.Settings) (domain.Settings, error) {
		proposed := current
		proposed.SettingsVersion = version
		change(&proposed)
		return proposed, nil
	}}
}

func TestUpdateInstance(t *testing.T) {
	f := newFixture(t)
	f.create(t)

	op := must(f.UpdateInstance(ctx, owner, project, "db1", proposing(1, func(s *domain.Settings) {
		s.Tier, s.DataDiskSizeGB = "db-g1-small", 20
	})))
	if op.Type() != "UPDATE" || op.Ref.Generation != 2 {
		t.Errorf("update operation: %+v", op)
	}
	got := must(f.GetInstance(ctx, owner, project, "db1"))
	if got.Settings.Tier != "db-g1-small" || got.Settings.DataDiskSizeGB != 20 || got.Settings.SettingsVersion != 2 {
		t.Errorf("updated settings: %+v", got.Settings)
	}
	if pending := must(f.GetOperation(ctx, owner, project, op.Ref.Encode())); pending.State.Done {
		t.Error("an update is done before the platform acted on it")
	}
	f.instances.Reconcile(project, "", "db1", nil)
	if done := must(f.GetOperation(ctx, owner, project, op.Ref.Encode())); !done.State.Done {
		t.Error("an update stays pending after the platform acted on it")
	}

	cases := map[string]struct {
		update  appsql.Update
		status  apierror.Status
		message string
	}{
		"stale settings version": {proposing(1, func(*domain.Settings) {}), apierror.Aborted, "settings version"},
		"shrink the disk":        {proposing(2, func(s *domain.Settings) { s.DataDiskSizeGB = 10 }), apierror.InvalidArgument, "shrink"},
		"unknown tier":           {proposing(2, func(s *domain.Settings) { s.Tier = "nope" }), apierror.InvalidArgument, "nope"},
		"client certificate mode": {proposing(2, func(s *domain.Settings) {
			s.IPConfiguration.SSLMode = domain.SSLTrustedClientRequired
		}), apierror.InvalidArgument, "client certificates are not checked"},
		"on demand":     {proposing(2, func(s *domain.Settings) { s.ActivationPolicy = domain.OnDemand }), apierror.InvalidArgument, "ON_DEMAND"},
		"other version": {appsql.Update{DatabaseVersion: "POSTGRES_16", Settings: proposing(2, func(*domain.Settings) {}).Settings}, apierror.InvalidArgument, "databaseVersion"},
		"other region":  {appsql.Update{Region: "europe-west1", Settings: proposing(2, func(*domain.Settings) {}).Settings}, apierror.InvalidArgument, "region"},
	}
	for name, tc := range cases {
		_, err := f.UpdateInstance(ctx, owner, project, "db1", tc.update)
		wantStatus(t, name, err, tc.status)
		wantMessage(t, name, err, tc.message)
	}
	if got := must(f.GetInstance(ctx, owner, project, "db1")); got.Settings.SettingsVersion != 2 {
		t.Errorf("a refused update changed the instance: %+v", got.Settings)
	}
	_, err := f.UpdateInstance(ctx, owner, project, "missing", proposing(1, func(*domain.Settings) {}))
	wantStatus(t, "missing instance", err, apierror.NotFound)
}

func TestUpdateInstanceKeepsItsPrivateNetwork(t *testing.T) {
	f := newFixture(t)
	private := request("db1")
	private.Instance.Settings.IPConfiguration = domain.IPConfiguration{
		IPv4Enabled: true, PrivateNetwork: "projects/" + project + "/global/networks/vpc", AllocatedIPRange: "sql-range",
	}
	must(f.InsertInstance(ctx, owner, private))

	for name, change := range map[string]func(*domain.Settings){
		"another network": func(s *domain.Settings) {
			s.IPConfiguration.PrivateNetwork = "projects/" + project + "/global/networks/other"
		},
		"network cleared": func(s *domain.Settings) {
			s.IPConfiguration.PrivateNetwork, s.IPConfiguration.AllocatedIPRange = "", ""
		},
		"another range": func(s *domain.Settings) { s.IPConfiguration.AllocatedIPRange = "elsewhere" },
	} {
		_, err := f.UpdateInstance(ctx, owner, project, "db1", proposing(1, change))
		wantStatus(t, name, err, apierror.InvalidArgument)
		wantMessage(t, name, err, "cannot change")
	}
	if got := must(f.GetInstance(ctx, owner, project, "db1")); got.Settings.SettingsVersion != 1 {
		t.Errorf("a refused update changed the instance: %+v", got.Settings)
	}
	must(f.UpdateInstance(ctx, owner, project, "db1", proposing(1, func(s *domain.Settings) { s.DataDiskSizeGB = 20 })))
}

func TestDeletionProtection(t *testing.T) {
	f := newFixture(t)
	f.create(t)
	must(f.UpdateInstance(ctx, owner, project, "db1", proposing(1, func(s *domain.Settings) { s.DeletionProtection = true })))
	_, err := f.DeleteInstance(ctx, owner, project, "db1")
	wantStatus(t, "protected", err, apierror.FailedPrecondition)
	if _, err := f.GetInstance(ctx, owner, project, "db1"); err != nil {
		t.Errorf("a protected instance was deleted: %v", err)
	}
	must(f.UpdateInstance(ctx, owner, project, "db1", proposing(2, func(s *domain.Settings) { s.DeletionProtection = false })))
	if _, err := f.DeleteInstance(ctx, owner, project, "db1"); err != nil {
		t.Errorf("delete once unprotected: %v", err)
	}
}

func TestRestart(t *testing.T) {
	f := newFixture(t)
	f.create(t)
	op := must(f.RestartInstance(ctx, owner, project, "db1"))
	if op.Type() != "RESTART" || op.Instance() != "db1" || must(f.GetInstance(ctx, owner, project, "db1")).RestartSequence != 1 {
		t.Errorf("restart operation: %+v (%s)", op, op.Type())
	}
	f.instances.Reconcile(project, "", "db1", nil)
	if !must(f.GetOperation(ctx, owner, project, op.Ref.Encode())).State.Done {
		t.Error("a restart stays pending after the platform acted on it")
	}

	must(f.UpdateInstance(ctx, owner, project, "db1", proposing(1, func(s *domain.Settings) { s.ActivationPolicy = domain.Never })))
	_, err := f.RestartInstance(ctx, owner, project, "db1")
	wantStatus(t, "stopped instance", err, apierror.FailedPrecondition)
	_, err = f.RestartInstance(ctx, owner, project, "missing")
	wantStatus(t, "missing instance", err, apierror.NotFound)
}

func TestDatabases(t *testing.T) {
	f := newFixture(t)
	instance := f.create(t)

	op := must(f.InsertDatabase(ctx, owner, project, "db1", domain.Database{Meta: computedomain.Meta{Name: "app"}}))
	if op.Type() != "CREATE_DATABASE" || op.Instance() != "db1" || op.Resource() != "app" {
		t.Errorf("insert operation: %+v", op)
	}
	stored := must(f.GetDatabase(ctx, owner, project, "db1", "app"))
	if stored.Charset != domain.Charset || stored.Collation != domain.DefaultCollation || stored.InstanceUID != instance.UID {
		t.Errorf("stored database: %+v", stored)
	}
	listed := must(f.ListDatabases(ctx, owner, project, "db1"))
	if len(listed) != 2 || listed[0].Name != "postgres" || listed[1].Name != "app" {
		t.Errorf("list: %+v", listed)
	}
	if postgres := must(f.GetDatabase(ctx, owner, project, "db1", "postgres")); postgres.Collation != domain.DefaultCollation {
		t.Errorf("postgres: %+v", postgres)
	}

	_, err := f.InsertDatabase(ctx, owner, project, "db1", domain.Database{Meta: computedomain.Meta{Name: "app"}})
	wantStatus(t, "duplicate", err, apierror.AlreadyExists)
	_, err = f.InsertDatabase(ctx, owner, project, "db1", domain.Database{Meta: computedomain.Meta{Name: "latin"}, Charset: "LATIN1"})
	wantStatus(t, "charset", err, apierror.InvalidArgument)
	wantMessage(t, "charset", err, "LATIN1")
	_, err = f.InsertDatabase(ctx, owner, project, "nowhere", domain.Database{Meta: computedomain.Meta{Name: "app"}})
	wantStatus(t, "no instance", err, apierror.NotFound)
	_, err = f.DeleteDatabase(ctx, owner, project, "db1", "postgres")
	wantStatus(t, "delete postgres", err, apierror.InvalidArgument)
	_, err = f.UpdateDatabase(ctx, owner, project, "db1", "app", domain.Database{Collation: "C"})
	wantStatus(t, "change the collation", err, apierror.InvalidArgument)
	if _, err := f.UpdateDatabase(ctx, owner, project, "db1", "app", domain.Database{Charset: "utf8"}); err != nil {
		t.Errorf("update with the same charset: %v", err)
	}
	_, err = f.UpdateDatabase(ctx, owner, project, "db1", "postgres", domain.Database{})
	wantStatus(t, "update postgres", err, apierror.InvalidArgument)

	deleted := must(f.DeleteDatabase(ctx, owner, project, "db1", "app"))
	if deleted.Type() != "DELETE_DATABASE" || !must(f.GetOperation(ctx, owner, project, deleted.Ref.Encode())).State.Done {
		t.Errorf("delete operation: %+v", deleted)
	}

	must(f.InsertDatabase(ctx, owner, project, "db1", domain.Database{Meta: computedomain.Meta{Name: "kept"}}))
	must(f.UpdateInstance(ctx, owner, project, "db1", proposing(1, func(s *domain.Settings) { s.ActivationPolicy = domain.Never })))
	_, err = f.InsertDatabase(ctx, owner, project, "db1", domain.Database{Meta: computedomain.Meta{Name: "again"}})
	wantStatus(t, "stopped instance", err, apierror.FailedPrecondition)
	_, err = f.DeleteDatabase(ctx, owner, project, "db1", "kept")
	wantStatus(t, "delete on a stopped instance", err, apierror.FailedPrecondition)
}

func TestUsers(t *testing.T) {
	f := newFixture(t)
	f.create(t)

	op := must(f.InsertUser(ctx, owner, project, "db1", domain.User{Meta: computedomain.Meta{Name: "app"}}, "s3cret-passw0rd"))
	if op.Type() != "CREATE_USER" || op.Resource() != "app" {
		t.Errorf("insert operation: %+v", op)
	}
	stored := must(f.users.Get(ctx, project, "db1", "app"))
	if !strings.HasPrefix(stored.PasswordVerifier, "SCRAM-SHA-256$4096:") || strings.Contains(stored.PasswordVerifier, "s3cret-passw0rd") || stored.Type != domain.UserTypeBuiltIn {
		t.Errorf("stored user: %+v", stored)
	}
	if got := must(f.GetUser(ctx, owner, project, "db1", "app")); got.PasswordVerifier != "" || got.Name != "app" {
		t.Errorf("read user: %+v", got)
	}
	listed := must(f.ListUsers(ctx, owner, project, "db1"))
	if len(listed) != 2 || listed[0].Name != "postgres" || listed[1].Name != "app" || listed[1].PasswordVerifier != "" {
		t.Errorf("list: %+v", listed)
	}
	if postgres := must(f.GetUser(ctx, owner, project, "db1", "postgres")); postgres.Type != domain.UserTypeBuiltIn {
		t.Errorf("postgres: %+v", postgres)
	}

	before := stored.PasswordVerifier
	must(f.UpdateUser(ctx, owner, project, "db1", "app", domain.User{}, ""))
	if after := must(f.users.Get(ctx, project, "db1", "app")).PasswordVerifier; after != before {
		t.Error("an update without a password changed the verifier")
	}
	must(f.UpdateUser(ctx, owner, project, "db1", "app", domain.User{}, "an0ther-passw0rd"))
	if after := must(f.users.Get(ctx, project, "db1", "app")).PasswordVerifier; after == before || after == "" {
		t.Error("an update with a password kept the verifier")
	}

	user := func(name, userType string) domain.User {
		return domain.User{Meta: computedomain.Meta{Name: name}, Type: userType}
	}
	_, err := f.InsertUser(ctx, owner, project, "db1", user("postgres", ""), "x")
	wantStatus(t, "insert postgres", err, apierror.InvalidArgument)
	_, err = f.UpdateUser(ctx, owner, project, "db1", "postgres", domain.User{}, "x")
	wantStatus(t, "update postgres", err, apierror.InvalidArgument)
	wantMessage(t, "update postgres", err, "administrative rights")
	_, err = f.DeleteUser(ctx, owner, project, "db1", "postgres")
	wantStatus(t, "delete postgres", err, apierror.InvalidArgument)
	_, err = f.InsertUser(ctx, owner, project, "db1", user("iam", "CLOUD_IAM_USER"), "")
	wantStatus(t, "iam user", err, apierror.InvalidArgument)
	_, err = f.InsertUser(ctx, owner, project, "db1", user("pg_admin", ""), "x")
	wantStatus(t, "reserved name", err, apierror.InvalidArgument)
	_, err = f.InsertUser(ctx, owner, project, "db1", user("accent", ""), "pässword")
	wantStatus(t, "non ASCII password", err, apierror.InvalidArgument)
	_, err = f.InsertUser(ctx, owner, project, "db1", user("app", ""), "x")
	wantStatus(t, "duplicate", err, apierror.AlreadyExists)
	_, err = f.UpdateUser(ctx, owner, project, "db1", "ghost", domain.User{}, "x")
	wantStatus(t, "update unknown", err, apierror.NotFound)
	_, err = f.GetUser(ctx, owner, project, "db1", "ghost")
	wantStatus(t, "get unknown", err, apierror.NotFound)

	deleted := must(f.DeleteUser(ctx, owner, project, "db1", "app"))
	if deleted.Type() != "DELETE_USER" {
		t.Errorf("delete operation: %s", deleted.Type())
	}

	must(f.InsertUser(ctx, owner, project, "db1", user("kept", ""), "s3cret-passw0rd"))
	must(f.UpdateInstance(ctx, owner, project, "db1", proposing(1, func(s *domain.Settings) { s.ActivationPolicy = domain.Never })))
	_, err = f.DeleteUser(ctx, owner, project, "db1", "kept")
	wantStatus(t, "delete on a stopped instance", err, apierror.FailedPrecondition)
}

func TestTiersAndFlags(t *testing.T) {
	f := newFixture(t)
	tiers := must(f.ListTiers(ctx, owner, project))
	if len(tiers) != 2 || tiers[0].Name != "db-f1-micro" || tiers[1].Name != "db-g1-small" ||
		len(tiers[0].Regions) != 2 || tiers[0].Regions[0] != "europe-west1" {
		t.Errorf("tiers: %+v", tiers)
	}
	all := must(f.ListFlags(ctx, stranger, ""))
	if len(all) != 3 || all[0].Name != "io_method" || len(all[2].AppliesTo) != 2 || len(all[0].AppliesTo) != 1 {
		t.Errorf("flags: %+v", all)
	}
	if forSixteen := must(f.ListFlags(ctx, stranger, "POSTGRES_16")); len(forSixteen) != 2 {
		t.Errorf("flags of version 16: %+v", forSixteen)
	}
	if none := must(f.ListFlags(ctx, stranger, "MYSQL_8_0")); len(none) != 0 {
		t.Errorf("flags of another engine: %+v", none)
	}
}

func TestOperations(t *testing.T) {
	f := newFixture(t)
	f.create(t)
	must(f.InsertDatabase(ctx, owner, project, "db1", domain.Database{Meta: computedomain.Meta{Name: "app"}}))
	must(f.InsertUser(ctx, owner, project, "db1", domain.User{Meta: computedomain.Meta{Name: "app"}}, "passw0rd"))

	listed := must(f.ListOperations(ctx, owner, project, "db1"))
	types := map[string]bool{}
	for _, op := range listed {
		types[op.Type()] = true
	}
	if len(listed) != 3 || !types["CREATE"] || !types["CREATE_DATABASE"] || !types["CREATE_USER"] {
		t.Errorf("operations: %+v", types)
	}
	_, err := f.ListOperations(ctx, owner, project, "ghost")
	wantStatus(t, "unknown instance", err, apierror.NotFound)

	instanceOp := must(f.GetOperation(ctx, owner, project, listed[0].Ref.Encode()))
	_, err = f.GetOperation(ctx, stranger, project, instanceOp.Ref.Encode())
	wantStatus(t, "stranger", err, apierror.PermissionDenied)
	_, err = f.GetOperation(ctx, owner, project, "garbage")
	wantStatus(t, "garbage", err, apierror.NotFound)
	foreign := operation.Ref{Verb: operation.VerbCreate, Kind: appsql.KindInstance, Namespace: "other-project", Name: "db1", UID: "x"}
	_, err = f.GetOperation(ctx, owner, project, foreign.Encode())
	wantStatus(t, "an operation of another project", err, apierror.NotFound)
	other := operation.Ref{Verb: operation.VerbCreate, Kind: "ComputeNetwork", Namespace: project, Name: "db1", UID: "x"}
	_, err = f.GetOperation(ctx, owner, project, other.Encode())
	wantStatus(t, "an operation of another service", err, apierror.NotFound)
	replaced := operation.Ref{Verb: operation.VerbCreate, Kind: appsql.KindInstance, Namespace: project, Name: "db1", UID: "an-older-incarnation"}
	_, err = f.GetOperation(ctx, owner, project, replaced.Encode())
	wantStatus(t, "an older incarnation", err, apierror.NotFound)
}

func TestFailedOperation(t *testing.T) {
	f := newFixture(t)
	op := must(f.InsertInstance(ctx, owner, request("db1")))
	f.instances.Reconcile(project, "", "db1", func(i *domain.Instance) {
		i.Failure = "the network has no private services connection"
	})
	polled := must(f.GetOperation(ctx, owner, project, op.Ref.Encode()))
	if !polled.State.Done || !apierror.Is(polled.State.Err, apierror.FailedPrecondition) {
		t.Errorf("failed operation: %+v", polled.State)
	}
	if state := must(f.GetInstance(ctx, owner, project, "db1")).ReportedState(); state != domain.StateFailed {
		t.Errorf("state of a failed instance: %s", state)
	}
}

func TestWithoutBackend(t *testing.T) {
	f := newFixture(t)
	f.Unavailable = "this installation has no SQL backend"
	checks := map[string]error{
		"insert":    second(f.InsertInstance(ctx, owner, request("db1"))),
		"get":       second(f.GetInstance(ctx, owner, project, "db1")),
		"list":      second(f.ListInstances(ctx, owner, project)),
		"update":    second(f.UpdateInstance(ctx, owner, project, "db1", appsql.Update{})),
		"delete":    second(f.DeleteInstance(ctx, owner, project, "db1")),
		"restart":   second(f.RestartInstance(ctx, owner, project, "db1")),
		"connect":   second(f.ConnectSettings(ctx, owner, project, "db1")),
		"databases": second(f.ListDatabases(ctx, owner, project, "db1")),
		"users":     second(f.ListUsers(ctx, owner, project, "db1")),
		"tiers":     second(f.ListTiers(ctx, owner, project)),
		"flags":     second(f.ListFlags(ctx, owner, "")),
		"operation": second(f.GetOperation(ctx, owner, project, "x")),
		"list ops":  second(f.ListOperations(ctx, owner, project, "db1")),
	}
	for name, err := range checks {
		wantStatus(t, name, err, apierror.Unimplemented)
		wantMessage(t, name, err, "no SQL backend")
	}
}

func second[T any](_ T, err error) error { return err }
