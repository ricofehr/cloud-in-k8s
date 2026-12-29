package wiring_test

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/wiring"
)

const sqlAPI = "/sql/v1beta4"

func TestLoadSQL(t *testing.T) {
	write := func(content string) string {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	config, err := wiring.LoadSQL(write(`{"sqlBackend":{"enabled":true},"sql":{"versions":[{"name":"POSTGRES_17","image":"registry.example.test/postgresql:17@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}],
		"tiers":[{"name":"db-f1-micro","milliCpu":1000,"ramBytes":645922816,"diskQuotaGb":3070}]}}`))
	if err != nil || !config.Enabled || config.InstanceQuota != 4 || len(config.Catalog.Tiers) != 1 {
		t.Errorf("valid file: %+v, %v", config, err)
	}
	if absent, err := wiring.LoadSQL(write(`{}`)); err != nil || absent.Enabled {
		t.Errorf("a file without Cloud SQL settings: %+v, %v", absent, err)
	}
	if _, err := wiring.LoadSQL(filepath.Join(t.TempDir(), "missing.json")); err == nil || !strings.Contains(err.Error(), "missing.json") {
		t.Errorf("a missing file must be named: %v", err)
	}
	_, err = wiring.LoadSQL(write(`{"sqlBackend":{"enabled":true},"sql":{"versions":[{"name":"MYSQL_8_0"}],
		"tiers":[{"name":"db-f1-micro","milliCpu":1000,"ramBytes":645922816,"diskQuotaGb":3070}]}}`))
	if err == nil || !strings.Contains(err.Error(), "MYSQL_8_0") {
		t.Errorf("an invalid file must say what is wrong: %v", err)
	}
}

// TestChartSQLConfigurationIsReadable keeps the Cloud SQL settings the chart renders and the
// ones the binary reads the same format.
func TestChartSQLConfigurationIsReadable(t *testing.T) {
	config, err := wiring.LoadSQL(renderedConfiguration(t, "sql-values.yaml"))
	if err != nil {
		t.Fatalf("the binary refuses the configuration the chart renders: %v", err)
	}
	catalog := config.Catalog
	if !config.Enabled || config.InstanceQuota != 4 || len(catalog.Versions) != 3 || catalog.Versions[2] != "POSTGRES_18" ||
		len(catalog.Tiers) != 2 || catalog.Tiers[0].Name != "db-f1-micro" || catalog.Tiers[0].RAMBytes != 645922816 ||
		catalog.Tiers[1].RAMBytes != 1745879040 || len(catalog.Flags) != 9 {
		t.Errorf("configuration read from the chart: %+v", config)
	}
	if limited := catalog.FlagsFor("POSTGRES_17"); len(limited) != 9 {
		t.Errorf("flags of POSTGRES_17: %+v", limited)
	}
	withStore, err := wiring.LoadSQL(renderedConfiguration(t, "sql-backup-values.yaml"))
	if err != nil || withStore.BackupStore.Bucket != "sql-backups" || withStore.BackupStore.CredentialsSecret != "sql-backup-credentials" ||
		withStore.BackupStore.Region != "eu-test-1" || withStore.BackupStore.Endpoint != "https://s3.example.test:9000" ||
		!slices.Equal(withStore.BackupStore.EgressCIDRs, []string{"192.0.2.0/24"}) {
		t.Errorf("the backup store read from the chart: %+v, %v", withStore.BackupStore, err)
	}
	if config.BackupStore.Configured() {
		t.Errorf("an installation without a backup store has one: %+v", config.BackupStore)
	}
	disabled, err := wiring.LoadSQL(renderedConfiguration(t, "network-values.yaml"))
	if err != nil || disabled.Enabled {
		t.Errorf("the default installation has the SQL backend: %+v, %v", disabled, err)
	}
}

func TestSQLWithoutBackend(t *testing.T) {
	p := startPlatform(t)
	admin := p.token(p.adminKey())
	p.createProject(admin, "plain-project")
	instances := sqlAPI + "/projects/plain-project/instances"
	for name, got := range map[string]response{
		"list":   p.call(admin, http.MethodGet, instances, nil),
		"insert": p.call(admin, http.MethodPost, instances, map[string]any{"name": "db1"}),
		"tiers":  p.call(admin, http.MethodGet, sqlAPI+"/projects/plain-project/tiers", nil),
		"flags":  p.call(admin, http.MethodGet, sqlAPI+"/flags", nil),
	} {
		p.want(name, got, http.StatusNotImplemented, "UNIMPLEMENTED")
		detail, _ := got.body["error"].(map[string]any)
		if message, _ := detail["message"].(string); !strings.Contains(message, "no SQL backend") {
			t.Errorf("%s: the message does not name the missing backend: %v", name, got.body)
		}
	}
	p.want("no credential", p.call("", http.MethodGet, instances, nil), http.StatusUnauthorized, "UNAUTHENTICATED")
}

// sqlFinished polls an operation of Cloud SQL, by the link it carries, until it is done.
func (p *platform) sqlFinished(bearer string, operation response) {
	p.t.Helper()
	link, _ := operation.body["selfLink"].(string)
	path := strings.TrimPrefix(link, p.url)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		polled := p.call(bearer, http.MethodGet, path, nil)
		if polled.status != http.StatusOK {
			p.t.Fatalf("poll %s: %d %v", path, polled.status, polled.body)
		}
		if polled.body["status"] == "DONE" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	p.t.Fatalf("%s never finished", path)
}

func TestSQL(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithNetworkBackend())
	env.StartSimulator(t)
	env.StartSQLSimulator(t)
	p := startPlatformWithSQL(t, env, kubetest.Topology(true), kubetest.SQLConfig())
	admin := p.token(p.adminKey())
	p.createProject(admin, "project-a")
	projectAPI := sqlAPI + "/projects/project-a"
	instancesAPI := projectAPI + "/instances"

	reader := p.newAccountKey(admin, "project-a", "reader")
	p.want("bind the viewer role", p.bind(admin, "roles/cloudsql.viewer", reader.ClientEmail), http.StatusOK, "")
	viewer := p.token(reader)

	t.Run("an instance is created, read and listed", func(t *testing.T) {
		op := p.call(admin, http.MethodPost, instancesAPI, `{"name": "db1", "region": "us-central1", "databaseVersion": "POSTGRES_17",
			"settings": {"tier": "db-f1-micro", "databaseFlags": [{"name": "max_connections", "value": "100"}]}}`)
		p.want("insert", op, http.StatusOK, "")
		if op.body["operationType"] != "CREATE" {
			t.Fatalf("insert operation: %v", op.body)
		}
		p.sqlFinished(admin, op)
		got := p.call(admin, http.MethodGet, instancesAPI+"/db1", nil)
		addresses, _ := got.body["ipAddresses"].([]any)
		if got.status != http.StatusOK || got.body["state"] != "RUNNABLE" || len(addresses) != 1 ||
			addresses[0].(map[string]any)["ipAddress"] != kubetest.SQLPublicAddress {
			t.Errorf("instance: %d %v", got.status, got.body)
		}
		listed := p.call(viewer, http.MethodGet, instancesAPI, nil)
		if items, _ := listed.body["items"].([]any); listed.status != http.StatusOK || len(items) != 1 {
			t.Errorf("list as a viewer: %d %v", listed.status, listed.body)
		}
		p.want("duplicate", p.call(admin, http.MethodPost, instancesAPI, `{"name": "db1", "region": "us-central1",
			"databaseVersion": "POSTGRES_17", "settings": {"tier": "db-f1-micro"}}`), http.StatusConflict, "ALREADY_EXISTS")
		p.want("viewer inserts", p.call(viewer, http.MethodPost, instancesAPI, `{"name": "db2"}`), http.StatusForbidden, "PERMISSION_DENIED")
	})

	t.Run("settings are patched against their version", func(t *testing.T) {
		p.sqlFinished(admin, p.call(admin, http.MethodPatch, instancesAPI+"/db1", `{"settings": {"settingsVersion": "1", "tier": "db-g1-small"}}`))
		got := p.call(admin, http.MethodGet, instancesAPI+"/db1", nil)
		settings, _ := got.body["settings"].(map[string]any)
		if settings["tier"] != "db-g1-small" || settings["settingsVersion"] != "2" {
			t.Errorf("settings after the patch: %v", settings)
		}
		p.want("stale version", p.call(admin, http.MethodPatch, instancesAPI+"/db1", `{"settings": {"settingsVersion": "1", "tier": "db-f1-micro"}}`),
			http.StatusConflict, "ABORTED")
	})

	t.Run("databases and users", func(t *testing.T) {
		p.sqlFinished(admin, p.call(admin, http.MethodPost, instancesAPI+"/db1/databases", `{"name": "app"}`))
		listed := p.call(admin, http.MethodGet, instancesAPI+"/db1/databases", nil)
		if items, _ := listed.body["items"].([]any); len(items) != 2 {
			t.Errorf("databases: %v", listed.body)
		}
		p.sqlFinished(admin, p.call(admin, http.MethodPost, instancesAPI+"/db1/users", `{"name": "app", "password": "s3cret-passw0rd"}`))
		user := p.call(admin, http.MethodGet, instancesAPI+"/db1/users/app", nil)
		if user.status != http.StatusOK || user.body["name"] != "app" || user.body["password"] != nil {
			t.Errorf("user: %d %v", user.status, user.body)
		}
		p.want("viewer lists users", p.call(viewer, http.MethodGet, instancesAPI+"/db1/users", nil), http.StatusForbidden, "PERMISSION_DENIED")
		p.sqlFinished(admin, p.call(admin, http.MethodDelete, instancesAPI+"/db1/users?name=app", nil))
		p.want("deleted user", p.call(admin, http.MethodGet, instancesAPI+"/db1/users/app", nil), http.StatusNotFound, "NOT_FOUND")
	})

	t.Run("the catalogue", func(t *testing.T) {
		tiers := p.call(viewer, http.MethodGet, projectAPI+"/tiers", nil)
		if items, _ := tiers.body["items"].([]any); tiers.status != http.StatusOK || len(items) != 2 {
			t.Errorf("tiers: %d %v", tiers.status, tiers.body)
		}
		flags := p.call(viewer, http.MethodGet, sqlAPI+"/flags?databaseVersion=POSTGRES_17", nil)
		if items, _ := flags.body["items"].([]any); flags.status != http.StatusOK || len(items) != 3 {
			t.Errorf("flags: %d %v", flags.status, flags.body)
		}
	})

	t.Run("an instance is deleted", func(t *testing.T) {
		p.sqlFinished(admin, p.call(admin, http.MethodDelete, instancesAPI+"/db1", nil))
		p.want("deleted", p.call(admin, http.MethodGet, instancesAPI+"/db1", nil), http.StatusNotFound, "NOT_FOUND")
	})

	t.Run("backups need a backup store", func(t *testing.T) {
		p.want("backup run", p.call(admin, http.MethodPost, instancesAPI+"/db1/backupRuns", `{}`), http.StatusBadRequest, "INVALID_ARGUMENT")
		p.want("clone", p.call(admin, http.MethodPost, instancesAPI+"/db1/clone",
			`{"cloneContext": {"destinationInstanceName": "db1-copy"}}`), http.StatusBadRequest, "INVALID_ARGUMENT")
	})
}

func TestSQLBackups(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithNetworkBackend(), kubetest.WithSQLBackend())
	env.StartSimulator(t)
	env.StartSQLSimulator(t)
	p := startPlatformWithSQL(t, env, kubetest.Topology(true), kubetest.SQLBackupConfig())
	admin := p.token(p.adminKey())
	p.createProject(admin, "project-a")
	instancesAPI := sqlAPI + "/projects/project-a/instances"
	reader := p.newAccountKey(admin, "project-a", "reader")
	p.want("bind the viewer role", p.bind(admin, "roles/cloudsql.viewer", reader.ClientEmail), http.StatusOK, "")
	viewer := p.token(reader)

	p.sqlFinished(admin, p.call(admin, http.MethodPost, instancesAPI, `{"name": "db1", "region": "us-central1", "databaseVersion": "POSTGRES_17",
		"settings": {"tier": "db-f1-micro", "backupConfiguration": {"enabled": true, "startTime": "03:00", "pointInTimeRecoveryEnabled": true}}}`))

	var id string
	t.Run("an on-demand backup is taken, listed and read", func(t *testing.T) {
		op := p.call(admin, http.MethodPost, instancesAPI+"/db1/backupRuns", `{"description": "before the change"}`)
		p.want("insert", op, http.StatusOK, "")
		if op.body["operationType"] != "BACKUP_VOLUME" {
			t.Fatalf("operation: %v", op.body)
		}
		p.sqlFinished(admin, op)
		listed := p.call(viewer, http.MethodGet, instancesAPI+"/db1/backupRuns", nil)
		items, _ := listed.body["items"].([]any)
		if listed.status != http.StatusOK || len(items) != 1 {
			t.Fatalf("list: %d %v", listed.status, listed.body)
		}
		run, _ := items[0].(map[string]any)
		id, _ = run["id"].(string)
		if run["status"] != "SUCCESSFUL" || run["type"] != "ON_DEMAND" || run["description"] != "before the change" || id == "" {
			t.Errorf("run: %v", run)
		}
		p.want("get", p.call(viewer, http.MethodGet, instancesAPI+"/db1/backupRuns/"+id, nil), http.StatusOK, "")
		p.want("viewer takes a backup", p.call(viewer, http.MethodPost, instancesAPI+"/db1/backupRuns", `{}`), http.StatusForbidden, "PERMISSION_DENIED")
	})

	t.Run("a backup is restored", func(t *testing.T) {
		op := p.call(admin, http.MethodPost, instancesAPI+"/db1/restoreBackup", `{"restoreBackupContext": {"backupRunId": "`+id+`"}}`)
		p.want("restore", op, http.StatusOK, "")
		if op.body["operationType"] != "RESTORE_VOLUME" {
			t.Fatalf("operation: %v", op.body)
		}
		p.sqlFinished(admin, op)
		p.want("a run that does not exist", p.call(admin, http.MethodPost, instancesAPI+"/db1/restoreBackup",
			`{"restoreBackupContext": {"backupRunId": "1"}}`), http.StatusNotFound, "NOT_FOUND")
	})

	t.Run("an instance is cloned", func(t *testing.T) {
		op := p.call(admin, http.MethodPost, instancesAPI+"/db1/clone", `{"cloneContext": {"destinationInstanceName": "db1-copy"}}`)
		p.want("clone", op, http.StatusOK, "")
		if op.body["operationType"] != "CLONE" {
			t.Fatalf("operation: %v", op.body)
		}
		p.sqlFinished(admin, op)
		p.want("the copy", p.call(admin, http.MethodGet, instancesAPI+"/db1-copy", nil), http.StatusOK, "")
	})

	t.Run("a backup is deleted", func(t *testing.T) {
		p.sqlFinished(admin, p.call(admin, http.MethodDelete, instancesAPI+"/db1/backupRuns/"+id, nil))
		p.want("deleted", p.call(admin, http.MethodGet, instancesAPI+"/db1/backupRuns/"+id, nil), http.StatusNotFound, "NOT_FOUND")
	})
}
