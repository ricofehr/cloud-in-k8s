package sql

import (
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestBackupRunIDs(t *testing.T) {
	created := time.Date(2026, 12, 1, 3, 4, 5, 6_000_000, time.UTC)
	if got := NewBackupRunID(created); got != created.UnixMilli() {
		t.Errorf("id: %d", got)
	}
	for _, valid := range []string{"1", "1764558245006"} {
		if _, err := ParseBackupRunID(valid); err != nil {
			t.Errorf("%q: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "0", "-4", "12a", "007", "1.5", " 5"} {
		_, err := ParseBackupRunID(invalid)
		wantStatus(t, invalid, err, apierror.InvalidArgument)
	}
}

func TestServerName(t *testing.T) {
	if got := ServerName("uid-1", 0); got != "uid-1" {
		t.Errorf("first server: %q", got)
	}
	if got := ServerName("uid-1", 3); got != "uid-1-3" {
		t.Errorf("after three restores: %q", got)
	}
}

func TestBackupConfigurationScheduleAndRetention(t *testing.T) {
	configuration := BackupConfiguration{Enabled: true, StartTime: "03:30", RetainedBackups: 9}
	if got := configuration.Schedule(); got != "0 0 3 * * *" {
		t.Errorf("schedule: %q", got)
	}
	if got := configuration.RetentionPolicy(); got != "9d" {
		t.Errorf("retention: %q", got)
	}
}

func TestCheckBackupRunInsert(t *testing.T) {
	instance := testInstance()
	wantStatus(t, "backups off", CheckBackupRunInsert(instance), apierror.FailedPrecondition)
	instance.Settings.BackupConfiguration.Enabled = true
	if err := CheckBackupRunInsert(instance); err != nil {
		t.Errorf("backups on: %v", err)
	}
}

func TestCheckRestore(t *testing.T) {
	source := testInstance()
	source.UID = "source-uid"
	target := testInstance()
	target.Name = "target"
	run := BackupRun{ID: 7, InstanceUID: "source-uid", Status: BackupSuccessful}

	if err := CheckRestore(target, source, run); err != nil {
		t.Fatalf("a successful backup of the same version: %v", err)
	}

	otherInstance := run
	otherInstance.InstanceUID = "another"
	older := target
	older.DatabaseVersion = "POSTGRES_16"
	restoring := target
	restoring.Restore = &RestoreRequest{Sequence: 2}
	restoring.RestoredSequence = 1
	restored := restoring
	restored.RestoredSequence = 2
	failedRun := run
	failedRun.Status = BackupFailed
	failedRestore := restoring
	failedRestore.Failure = "the backup is gone"

	cases := map[string]struct {
		target Instance
		run    BackupRun
		status apierror.Status
	}{
		"run of another instance": {target, otherInstance, apierror.NotFound},
		"other major version":     {older, run, apierror.InvalidArgument},
		"run that failed":         {target, failedRun, apierror.FailedPrecondition},
		"restore still running":   {restoring, run, apierror.FailedPrecondition},
	}
	for name, tc := range cases {
		wantStatus(t, name, CheckRestore(tc.target, source, tc.run), tc.status)
	}
	if err := CheckRestore(restored, source, run); err != nil {
		t.Errorf("after the earlier restore is done: %v", err)
	}
	if err := CheckRestore(failedRestore, source, run); err != nil {
		t.Errorf("after the earlier restore failed: %v", err)
	}
}

func TestRequestRestoreCountsRestores(t *testing.T) {
	source := testInstance()
	source.UID = "source-uid"
	target := testInstance()
	run := BackupRun{ID: 7, InstanceUID: "source-uid", Status: BackupSuccessful}

	target.RequestRestore(source, run)
	if want := (RestoreRequest{Sequence: 1, SourceInstance: "db1", SourceInstanceUID: "source-uid", BackupRunID: 7}); *target.Restore != want {
		t.Errorf("first restore: %+v", *target.Restore)
	}
	run.ID = 9
	target.RequestRestore(source, run)
	if target.Restore.Sequence != 2 || target.Restore.BackupRunID != 9 {
		t.Errorf("second restore: %+v", *target.Restore)
	}
}
