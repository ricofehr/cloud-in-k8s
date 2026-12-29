package sql

import (
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestInstanceNames(t *testing.T) {
	valid := []string{"a", "db1", "my-instance-2", "a" + strings.Repeat("b", 97)}
	invalid := []string{"", "1db", "-db", "Db", "db_1", "db-", "db.1", "a" + strings.Repeat("b", 98), "é"}
	for _, name := range valid {
		if err := ValidateInstanceName(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range invalid {
		wantStatus(t, "name "+name, ValidateInstanceName(name), apierror.InvalidArgument)
	}
}

func newInsert() *InsertRequest {
	return &InsertRequest{Instance: Instance{
		Meta: testInstance().Meta, Region: "europe-west1", DatabaseVersion: "POSTGRES_17", Settings: testSettings(),
	}}
}

func TestPrepareInsertDefaults(t *testing.T) {
	request := newInsert()
	if err := PrepareInsert(testCatalog(), request); err != nil {
		t.Fatal(err)
	}
	settings := request.Instance.Settings
	if settings.AvailabilityType != Zonal || settings.ActivationPolicy != Always || settings.DataDiskSizeGB != 10 || settings.SettingsVersion != 1 {
		t.Errorf("defaults: %+v", settings)
	}
	if got := request.Instance.ConnectionName(); got != "demo-project:europe-west1:db1" {
		t.Errorf("connection name: %s", got)
	}
}

func TestPrepareInsertRefusals(t *testing.T) {
	cases := map[string]struct {
		change   func(*InsertRequest)
		status   apierror.Status
		fragment string
	}{
		"bad name":           {func(r *InsertRequest) { r.Instance.Name = "Bad_Name" }, apierror.InvalidArgument, "Bad_Name"},
		"bad region":         {func(r *InsertRequest) { r.Instance.Region = "Europe" }, apierror.InvalidArgument, "region"},
		"other engine":       {func(r *InsertRequest) { r.Instance.DatabaseVersion = "MYSQL_8_0" }, apierror.InvalidArgument, "MYSQL_8_0"},
		"no version":         {func(r *InsertRequest) { r.Instance.DatabaseVersion = "" }, apierror.InvalidArgument, "databaseVersion"},
		"unknown tier":       {func(r *InsertRequest) { r.Instance.Settings.Tier = "db-n1-standard-96" }, apierror.InvalidArgument, "db-n1-standard-96"},
		"no tier":            {func(r *InsertRequest) { r.Instance.Settings.Tier = "" }, apierror.InvalidArgument, "tier"},
		"root password":      {func(r *InsertRequest) { r.RootPassword = "hunter2" }, apierror.InvalidArgument, "rootPassword"},
		"read replica":       {func(r *InsertRequest) { r.MasterInstanceName = "other" }, apierror.InvalidArgument, "masterInstanceName"},
		"replica names":      {func(r *InsertRequest) { r.ReplicaNames = []string{"r1"} }, apierror.InvalidArgument, "replicas"},
		"failover replica":   {func(r *InsertRequest) { r.FailoverReplica = "r1" }, apierror.InvalidArgument, "replicas"},
		"no address":         {func(r *InsertRequest) { r.Instance.Settings.IPConfiguration.IPv4Enabled = false }, apierror.InvalidArgument, "no address"},
		"bad availability":   {func(r *InsertRequest) { r.Instance.Settings.AvailabilityType = "GLOBAL" }, apierror.InvalidArgument, "availabilityType"},
		"on demand":          {func(r *InsertRequest) { r.Instance.Settings.ActivationPolicy = OnDemand }, apierror.InvalidArgument, "ON_DEMAND"},
		"unknown policy":     {func(r *InsertRequest) { r.Instance.Settings.ActivationPolicy = "SOMETIMES" }, apierror.InvalidArgument, "activationPolicy"},
		"disk below minimum": {func(r *InsertRequest) { r.Instance.Settings.DataDiskSizeGB = 5 }, apierror.InvalidArgument, "at least 10"},
		"disk above quota": {func(r *InsertRequest) {
			r.Instance.Settings.Tier, r.Instance.Settings.DataDiskSizeGB = "db-g1-small", 101
		}, apierror.InvalidArgument, "100 GB"},
		"unknown flag": {func(r *InsertRequest) {
			r.Instance.Settings.DatabaseFlags = []DatabaseFlag{{"shared_preload_libraries", "x"}}
		}, apierror.InvalidArgument, "shared_preload_libraries"},
		"client certificate mode": {func(r *InsertRequest) {
			r.Instance.Settings.IPConfiguration.SSLMode = SSLTrustedClientRequired
		}, apierror.InvalidArgument, "client certificates are not checked"},
		"bad ssl mode": {func(r *InsertRequest) { r.Instance.Settings.IPConfiguration.SSLMode = "MAYBE" }, apierror.InvalidArgument, "sslMode"},
		"bad authorized source": {func(r *InsertRequest) {
			r.Instance.Settings.IPConfiguration.AuthorizedNetworks = []AuthorizedNetwork{{Value: "not-an-ip"}}
		}, apierror.InvalidArgument, "not-an-ip"},
		"ipv6 source": {func(r *InsertRequest) {
			r.Instance.Settings.IPConfiguration.AuthorizedNetworks = []AuthorizedNetwork{{Value: "2001:db8::/32"}}
		}, apierror.InvalidArgument, "2001:db8::/32"},
		"range without network": {func(r *InsertRequest) { r.Instance.Settings.IPConfiguration.AllocatedIPRange = "sql-range" }, apierror.InvalidArgument, "allocatedIpRange"},
		"too many labels": {func(r *InsertRequest) {
			r.Instance.Settings.UserLabels = map[string]string{}
			for i := range 65 {
				r.Instance.Settings.UserLabels[strings.Repeat("k", i+1)] = "v"
			}
		}, apierror.InvalidArgument, "userLabels"},
	}
	for name, tc := range cases {
		request := newInsert()
		tc.change(request)
		err := PrepareInsert(testCatalog(), request)
		wantStatus(t, name, err, tc.status)
		wantMessage(t, name, err, tc.fragment)
	}
}

func TestRootPasswordMessage(t *testing.T) {
	request := newInsert()
	request.RootPassword = "x"
	wantMessage(t, "root password", PrepareInsert(testCatalog(), request),
		"the platform gives administrative rights to the users the caller creates")
}

func TestPrepareInsertCapabilities(t *testing.T) {
	cases := map[string]struct {
		capabilities Capabilities
		change       func(*Settings)
		fragment     string
	}{
		"no external network": {Capabilities{Backups: true, PrivateIP: true}, func(*Settings) {}, "external network"},
		"no private access": {Capabilities{Backups: true, PublicIP: true}, func(s *Settings) {
			s.IPConfiguration.PrivateNetwork = "projects/demo-project/global/networks/net-a"
		}, "private services access"},
		"no backup store": {Capabilities{PublicIP: true, PrivateIP: true}, func(s *Settings) {
			s.BackupConfiguration.Enabled = true
		}, "backup store"},
	}
	for name, tc := range cases {
		catalog := testCatalog()
		catalog.Capabilities = tc.capabilities
		request := newInsert()
		tc.change(&request.Instance.Settings)
		err := PrepareInsert(catalog, request)
		wantStatus(t, name, err, apierror.InvalidArgument)
		wantMessage(t, name, err, tc.fragment)
	}
}

func TestPrivateOnlyInstance(t *testing.T) {
	request := newInsert()
	request.Instance.Settings.IPConfiguration = IPConfiguration{
		PrivateNetwork: "projects/demo-project/global/networks/net-a", AllocatedIPRange: "sql-range",
	}
	if err := PrepareInsert(testCatalog(), request); err != nil {
		t.Fatal(err)
	}
	network, err := request.Instance.Settings.IPConfiguration.Network("demo-project")
	if err != nil || network != "net-a" {
		t.Errorf("network: %q, %v", network, err)
	}
	if name, err := (IPConfiguration{}).Network("demo-project"); err != nil || name != "" {
		t.Errorf("no network: %q, %v", name, err)
	}
	for _, raw := range []string{"projects/other-project/global/networks/net-a", "projects/demo-project/global/subnetworks/net-a", "a/b/c"} {
		_, err := IPConfiguration{PrivateNetwork: raw}.Network("demo-project")
		wantStatus(t, raw, err, apierror.InvalidArgument)
	}
}

func TestRequiresTLS(t *testing.T) {
	cases := map[string]struct {
		config IPConfiguration
		want   bool
	}{
		"default":          {IPConfiguration{}, false},
		"allow both":       {IPConfiguration{SSLMode: SSLAllowUnencrypted}, false},
		"encrypted only":   {IPConfiguration{SSLMode: SSLEncryptedOnly}, true},
		"require ssl":      {IPConfiguration{RequireSSL: true}, true},
		"explicit not ssl": {IPConfiguration{RequireSSL: false, SSLMode: ""}, false},
	}
	for name, tc := range cases {
		if got := tc.config.RequiresTLS(); got != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestBackupConfiguration(t *testing.T) {
	cases := map[string]struct {
		config   BackupConfiguration
		fragment string
	}{
		"point in time without backups": {BackupConfiguration{PointInTimeRecoveryEnabled: true}, "pointInTimeRecoveryEnabled"},
		"bad start time":                {BackupConfiguration{Enabled: true, StartTime: "25:00"}, "HH:MM"},
		"start time with seconds":       {BackupConfiguration{Enabled: true, StartTime: "03:00:00"}, "HH:MM"},
		"too many retained":             {BackupConfiguration{Enabled: true, StartTime: "03:00", RetainedBackups: 366}, "retainedBackups"},
		"log retention above seven": {BackupConfiguration{Enabled: true, StartTime: "03:00", PointInTimeRecoveryEnabled: true,
			TransactionLogRetentionDays: 8}, "transactionLogRetentionDays"},
	}
	for name, tc := range cases {
		request := newInsert()
		request.Instance.Settings.BackupConfiguration = tc.config
		err := PrepareInsert(testCatalog(), request)
		wantStatus(t, name, err, apierror.InvalidArgument)
		wantMessage(t, name, err, tc.fragment)
	}

	request := newInsert()
	request.Instance.Settings.BackupConfiguration = BackupConfiguration{Enabled: true, PointInTimeRecoveryEnabled: true}
	if err := PrepareInsert(testCatalog(), request); err != nil {
		t.Fatal(err)
	}
	backup := request.Instance.Settings.BackupConfiguration
	if backup.StartTime != "00:00" || backup.RetainedBackups != 7 || backup.TransactionLogRetentionDays != 7 {
		t.Errorf("defaults: %+v", backup)
	}
	if got := (BackupConfiguration{StartTime: "03:30"}).StartHour(); got != 3 {
		t.Errorf("start hour: %d", got)
	}
}

func TestApplySettings(t *testing.T) {
	current := testInstance()

	proposed := current.Settings
	proposed.Tier = "db-g1-small"
	proposed.DataDiskSizeGB = 20
	proposed.DatabaseFlags = []DatabaseFlag{{"max_connections", "200"}}
	applied, err := ApplySettings(testCatalog(), current, proposed)
	if err != nil || applied.SettingsVersion != 5 || applied.Tier != "db-g1-small" || applied.DataDiskSizeGB != 20 {
		t.Fatalf("applied: %+v, %v", applied, err)
	}

	stale := current.Settings
	stale.SettingsVersion = 3
	_, err = ApplySettings(testCatalog(), current, stale)
	wantStatus(t, "stale version", err, apierror.Aborted)
	if apierror.From(err).Status.HTTPCode() != 409 {
		t.Errorf("a stale version must answer HTTP 409, got %d", apierror.From(err).Status.HTTPCode())
	}

	noVersion := current.Settings
	noVersion.SettingsVersion = 0
	_, err = ApplySettings(testCatalog(), current, noVersion)
	wantStatus(t, "version left out", err, apierror.Aborted)

	shrunk := current.Settings
	shrunk.DataDiskSizeGB = 20
	grown := current
	grown.Settings = shrunk
	smaller := shrunk
	smaller.DataDiskSizeGB = 10
	_, err = ApplySettings(testCatalog(), grown, smaller)
	wantStatus(t, "shrink", err, apierror.InvalidArgument)
	wantMessage(t, "shrink", err, "cannot shrink")

	same := current.Settings
	if applied, err := ApplySettings(testCatalog(), current, same); err != nil || applied.DataDiskSizeGB != 10 {
		t.Errorf("same size: %+v, %v", applied, err)
	}

	onDemand := current.Settings
	onDemand.ActivationPolicy = OnDemand
	_, err = ApplySettings(testCatalog(), current, onDemand)
	wantStatus(t, "on demand", err, apierror.InvalidArgument)

	stopped := current.Settings
	stopped.ActivationPolicy = Never
	if applied, err := ApplySettings(testCatalog(), current, stopped); err != nil || applied.ActivationPolicy != Never {
		t.Errorf("stop: %+v, %v", applied, err)
	}

	unused := current.Settings
	unused.Unused = `{"diskAutoresize":true,"pricingPlan":"PER_USE"}`
	if applied, err := ApplySettings(testCatalog(), current, unused); err != nil || applied.Unused != unused.Unused {
		t.Errorf("settings without effect are kept as sent: %+v, %v", applied, err)
	}
}

func TestApplySettingsKeepsThePrivateNetwork(t *testing.T) {
	const network, other = "projects/demo-project/global/networks/vpc", "projects/demo-project/global/networks/other"
	private := testInstance()
	private.Settings.IPConfiguration = IPConfiguration{IPv4Enabled: true, PrivateNetwork: network, AllocatedIPRange: "sql-range"}
	publicOnly := testInstance()

	change := func(base Instance, mutate func(*IPConfiguration)) error {
		proposed := base.Settings
		mutate(&proposed.IPConfiguration)
		_, err := ApplySettings(testCatalog(), base, proposed)
		return err
	}
	refused := map[string]func(*IPConfiguration){
		"another network":   func(c *IPConfiguration) { c.PrivateNetwork = other },
		"network removed":   func(c *IPConfiguration) { c.PrivateNetwork, c.AllocatedIPRange = "", "" },
		"another range":     func(c *IPConfiguration) { c.AllocatedIPRange = "elsewhere" },
		"range removed":     func(c *IPConfiguration) { c.AllocatedIPRange = "" },
		"network of a typo": func(c *IPConfiguration) { c.PrivateNetwork = "not/a/network" },
	}
	for name, mutate := range refused {
		err := change(private, mutate)
		wantStatus(t, name, err, apierror.InvalidArgument)
		if apierror.From(err).Status.HTTPCode() != 400 {
			t.Errorf("%s: HTTP %d, want 400", name, apierror.From(err).Status.HTTPCode())
		}
	}
	wantMessage(t, "message", change(private, refused["another network"]), "cannot change")

	unchanged := map[string]func(*IPConfiguration){
		"nothing":                   func(*IPConfiguration) {},
		"another spelling":          func(c *IPConfiguration) { c.PrivateNetwork = "vpc" },
		"public address turned off": func(c *IPConfiguration) { c.IPv4Enabled = false },
	}
	for name, mutate := range unchanged {
		if err := change(private, mutate); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// An instance that has none is given a private network, which its proxy takes.
	if err := change(publicOnly, func(c *IPConfiguration) { c.PrivateNetwork, c.AllocatedIPRange = network, "sql-range" }); err != nil {
		t.Errorf("a private network added to a public instance: %v", err)
	}
}

func TestCheckVersionUnchanged(t *testing.T) {
	current := testInstance()
	for _, sent := range []string{"", "POSTGRES_17"} {
		if err := CheckVersionUnchanged(current, sent); err != nil {
			t.Errorf("%q: %v", sent, err)
		}
	}
	wantStatus(t, "other version", CheckVersionUnchanged(current, "POSTGRES_16"), apierror.InvalidArgument)
}

func TestCheckDeleteAndRunning(t *testing.T) {
	instance := testInstance()
	if err := CheckDelete(instance); err != nil {
		t.Errorf("unprotected: %v", err)
	}
	instance.Settings.DeletionProtection = true
	err := CheckDelete(instance)
	wantStatus(t, "protected", err, apierror.FailedPrecondition)
	wantMessage(t, "protected", err, "deletion protection")

	if err := CheckRunning(testInstance()); err != nil {
		t.Errorf("running: %v", err)
	}
	stopped := testInstance()
	stopped.Settings.ActivationPolicy = Never
	wantStatus(t, "stopped", CheckRunning(stopped), apierror.FailedPrecondition)
}
