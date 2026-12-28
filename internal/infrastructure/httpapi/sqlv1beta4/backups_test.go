package sqlv1beta4_test

import (
	"net/http"
	"testing"
	"time"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

const backedUpBody = `{
  "name": "db1", "region": "us-central1", "databaseVersion": "POSTGRES_17",
  "settings": {
    "tier": "db-f1-micro", "ipConfiguration": {"ipv4Enabled": true},
    "backupConfiguration": {"enabled": true, "startTime": "03:00", "pointInTimeRecoveryEnabled": true,
      "transactionLogRetentionDays": 7, "backupRetentionSettings": {"retentionUnit": "COUNT", "retainedBackups": 7}}
  }
}`

func (h *harness) insertBackedUp() {
	h.t.Helper()
	h.ok(http.MethodPost, instances, backedUpBody)
	h.instances.Reconcile(project, "", "db1", func(i *domain.Instance) { i.State = domain.StateRunnable })
}

// TestBackupConfigurationNumbers checks the counts of the backup configuration are numbers, as
// Google's int32 fields are: the clients that type them as such refuse a string.
func TestBackupConfigurationNumbers(t *testing.T) {
	h := newHarness(t)
	h.insertBackedUp()

	got := h.ok(http.MethodGet, instances+"/db1", "")
	settings, _ := got.at("settings").(map[string]any)
	config, _ := settings["backupConfiguration"].(map[string]any)
	retention, _ := config["backupRetentionSettings"].(map[string]any)
	if config["transactionLogRetentionDays"] != float64(7) || retention["retainedBackups"] != float64(7) {
		t.Errorf("backup configuration: %v", config)
	}
}

// TestPatchTurnsBackupsOff checks a patch that only turns backups off, as gcloud --no-backup
// sends, takes point-in-time recovery down with them, and one that asks to keep it is refused.
func TestPatchTurnsBackupsOff(t *testing.T) {
	h := newHarness(t)
	h.insertBackedUp()

	h.want("recovery without backups", h.call(owner, http.MethodPatch, instances+"/db1",
		`{"settings": {"backupConfiguration": {"enabled": false, "pointInTimeRecoveryEnabled": true}}}`),
		http.StatusBadRequest, "invalid")

	h.ok(http.MethodPatch, instances+"/db1", `{"settings": {"backupConfiguration": {"enabled": false}}}`)
	got := h.ok(http.MethodGet, instances+"/db1", "")
	if got.at("settings", "backupConfiguration", "enabled") != false ||
		got.at("settings", "backupConfiguration", "pointInTimeRecoveryEnabled") != nil &&
			got.at("settings", "backupConfiguration", "pointInTimeRecoveryEnabled") != false {
		t.Errorf("backup configuration after --no-backup: %v", got.at("settings", "backupConfiguration"))
	}
}

func TestBackupRuns(t *testing.T) {
	h := newHarness(t)
	h.insertBackedUp()

	op := h.ok(http.MethodPost, instances+"/db1/backupRuns", `{"description": "before the migration"}`)
	if op.str("operationType") != "BACKUP_VOLUME" || op.str("targetId") != "db1" || op.str("status") != "RUNNING" {
		t.Fatalf("insert operation: %v", op.body)
	}
	listed := h.ok(http.MethodGet, instances+"/db1/backupRuns", "")
	items, _ := listed.at("items").([]any)
	if listed.str("kind") != "sql#backupRunsList" || len(items) != 1 {
		t.Fatalf("list: %v", listed.body)
	}
	run := items[0].(map[string]any)
	runID, _ := run["id"].(string)
	if run["kind"] != "sql#backupRun" || run["type"] != "ON_DEMAND" || run["description"] != "before the migration" ||
		run["instance"] != "db1" || run["backupKind"] != "PHYSICAL" || runID == "" ||
		run["selfLink"] != root+"/sql"+instances+"/db1/backupRuns/"+runID {
		t.Errorf("run: %v", run)
	}

	h.runs.Reconcile(project, "db1", runID, func(r *domain.BackupRun) {
		r.Status, r.StartTime, r.EndTime = domain.BackupSuccessful, h.now, h.now.Add(time.Minute)
	})
	got := h.ok(http.MethodGet, instances+"/db1/backupRuns/"+runID, "")
	if got.str("status") != "SUCCESSFUL" || got.str("startTime") != "2026-12-01T12:00:00Z" || got.str("endTime") != "2026-12-01T12:01:00Z" {
		t.Errorf("get: %v", got.body)
	}
	if polled := h.poll(op); polled.str("status") != "DONE" {
		t.Errorf("operation after the run ends: %v", polled.body)
	}

	deleted := h.ok(http.MethodDelete, instances+"/db1/backupRuns/"+runID, "")
	if deleted.str("operationType") != "DELETE_BACKUP" {
		t.Errorf("delete operation: %v", deleted.body)
	}
	h.want("deleted run", h.call(owner, http.MethodGet, instances+"/db1/backupRuns/"+runID, ""), http.StatusNotFound, "notFound")
}

func TestBackupRunRefusals(t *testing.T) {
	h := newHarness(t)
	h.insert()
	h.want("backups off", h.call(owner, http.MethodPost, instances+"/db1/backupRuns", "{}"), http.StatusBadRequest, "invalidState")
	h.want("bad id", h.call(owner, http.MethodGet, instances+"/db1/backupRuns/abc", ""), http.StatusBadRequest, "invalid")
	h.want("unknown run", h.call(owner, http.MethodGet, instances+"/db1/backupRuns/123", ""), http.StatusNotFound, "notFound")
	h.want("viewer inserts", h.call(viewer, http.MethodPost, instances+"/db1/backupRuns", "{}"), http.StatusForbidden, "forbidden")
	if got := h.call(viewer, http.MethodGet, instances+"/db1/backupRuns", ""); got.status != http.StatusOK {
		t.Errorf("viewer lists: %v", got.body)
	}
	h.want("patch on a run", h.call(owner, http.MethodPatch, instances+"/db1/backupRuns/1", "{}"), http.StatusNotFound, "")
}

func TestRestoreBackup(t *testing.T) {
	h := newHarness(t)
	h.insertBackedUp()
	h.ok(http.MethodPost, instances+"/db1/backupRuns", "{}")
	run := h.ok(http.MethodGet, instances+"/db1/backupRuns", "").at("items").([]any)[0].(map[string]any)
	id := run["id"].(string)
	h.runs.Reconcile(project, "db1", id, func(r *domain.BackupRun) { r.Status = domain.BackupSuccessful })

	op := h.ok(http.MethodPost, instances+"/db1/restoreBackup", `{"restoreBackupContext": {"backupRunId": "`+id+`", "instanceId": "db1", "project": "`+project+`"}}`)
	if op.str("operationType") != "RESTORE_VOLUME" || op.str("targetId") != "db1" {
		t.Errorf("restore operation: %v", op.body)
	}
	h.instances.Reconcile(project, "", "db1", func(i *domain.Instance) { i.RestoredSequence = 1 })
	if polled := h.poll(op); polled.str("status") != "DONE" {
		t.Errorf("operation after the restore: %v", polled.body)
	}
	numeric := h.call(owner, http.MethodPost, instances+"/db1/restoreBackup", `{"restoreBackupContext": {"backupRunId": `+id+`}}`)
	if numeric.status != http.StatusOK {
		t.Errorf("run id written as a number: %v", numeric.body)
	}

	h.want("no run", h.call(owner, http.MethodPost, instances+"/db1/restoreBackup", `{}`), http.StatusBadRequest, "invalid")
	h.want("another project", h.call(owner, http.MethodPost, instances+"/db1/restoreBackup",
		`{"restoreBackupContext": {"backupRunId": "`+id+`", "project": "other-project"}}`), http.StatusNotFound, "notFound")
}

func TestCloneInstance(t *testing.T) {
	h := newHarness(t)
	h.insertBackedUp()

	op := h.ok(http.MethodPost, instances+"/db1/clone",
		`{"cloneContext": {"destinationInstanceName": "db1-copy", "pointInTime": "2026-12-01T11:00:00Z"}}`)
	if op.str("operationType") != "CLONE" || op.str("targetId") != "db1-copy" {
		t.Errorf("clone operation: %v", op.body)
	}
	if clone := h.ok(http.MethodGet, instances+"/db1-copy", ""); clone.str("databaseVersion") != "POSTGRES_17" {
		t.Errorf("clone: %v", clone.body)
	}

	for name, body := range map[string]string{
		"no name":            `{"cloneContext": {}}`,
		"bad time":           `{"cloneContext": {"destinationInstanceName": "x", "pointInTime": "yesterday"}}`,
		"future time":        `{"cloneContext": {"destinationInstanceName": "x", "pointInTime": "2026-12-02T00:00:00Z"}}`,
		"binlog coordinates": `{"cloneContext": {"destinationInstanceName": "x", "binLogCoordinates": {"binLogFileName": "f"}}}`,
		"partial clone":      `{"cloneContext": {"destinationInstanceName": "x", "databaseNames": ["app"]}}`,
	} {
		h.want(name, h.call(owner, http.MethodPost, instances+"/db1/clone", body), http.StatusBadRequest, "invalid")
	}
	h.want("name taken", h.call(owner, http.MethodPost, instances+"/db1/clone", `{"cloneContext": {"destinationInstanceName": "db1"}}`),
		http.StatusConflict, "instanceAlreadyExists")
	h.want("viewer", h.call(viewer, http.MethodPost, instances+"/db1/clone", `{"cloneContext": {"destinationInstanceName": "y"}}`),
		http.StatusForbidden, "forbidden")
}
