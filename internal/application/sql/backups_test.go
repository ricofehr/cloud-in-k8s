package sql_test

import (
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	appsql "github.com/ricofehr/cloud-in-k8s/internal/application/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

// createBackedUp inserts the instance name with backups and point-in-time recovery on, and
// lets the platform bring it up.
func (f *fixture) createBackedUp(t *testing.T, name string) domain.Instance {
	t.Helper()
	r := request(name)
	r.Instance.Settings.BackupConfiguration = domain.BackupConfiguration{
		Enabled: true, StartTime: "03:00", PointInTimeRecoveryEnabled: true, TransactionLogRetentionDays: 7, RetainedBackups: 7,
	}
	must(f.InsertInstance(ctx, owner, r))
	f.instances.Reconcile(project, "", name, func(i *domain.Instance) { i.State = domain.StateRunnable })
	return must(f.GetInstance(ctx, owner, project, name))
}

// succeed plays the platform finishing a backup run of the instance db1.
func (f *fixture) succeed(id string) {
	f.runs.Reconcile(project, "db1", id, func(run *domain.BackupRun) { run.Status = domain.BackupSuccessful })
}

func TestBackupRunLifecycle(t *testing.T) {
	f := newFixture(t)
	instance := f.createBackedUp(t, "db1")

	op := must(f.InsertBackupRun(ctx, owner, project, "db1", "before the migration"))
	id := op.Ref.Name
	if op.Type() != "BACKUP_VOLUME" || op.Instance() != "db1" || op.State.Done {
		t.Fatalf("insert operation: %+v (%s)", op, op.Type())
	}
	run := must(f.GetBackupRun(ctx, owner, project, "db1", op.Resource()))
	if run.Type != domain.BackupOnDemand || run.Description != "before the migration" || run.InstanceUID != instance.UID ||
		run.ID != f.now.UnixMilli() {
		t.Errorf("run: %+v (operation %s)", run, id)
	}
	if polled := must(f.GetOperation(ctx, owner, project, op.Ref.Encode())); polled.State.Done {
		t.Error("the operation is done before the backup is")
	}
	f.succeed(op.Resource())
	if polled := must(f.GetOperation(ctx, owner, project, op.Ref.Encode())); !polled.State.Done {
		t.Errorf("the operation after the backup: %+v", polled.State)
	}

	f.now = f.now.Add(time.Minute)
	second := must(f.InsertBackupRun(ctx, owner, project, "db1", ""))
	listed := must(f.ListBackupRuns(ctx, owner, project, "db1"))
	if len(listed) != 2 || listed[0].ID <= listed[1].ID {
		t.Errorf("list, the newest first: %+v", listed)
	}
	if operations := must(f.ListOperations(ctx, owner, project, "db1")); len(operations) != 3 {
		t.Errorf("the backup runs are operations of the instance: %d", len(operations))
	}

	deleted := must(f.DeleteBackupRun(ctx, owner, project, "db1", second.Resource()))
	if deleted.Type() != "DELETE_BACKUP" || deleted.Resource() != second.Resource() {
		t.Errorf("delete operation: %+v (%s)", deleted, deleted.Type())
	}
	if poll := must(f.GetOperation(ctx, owner, project, deleted.Ref.Encode())); !poll.State.Done {
		t.Errorf("deleting a run that is gone: %+v", poll.State)
	}
	if listed := must(f.ListBackupRuns(ctx, owner, project, "db1")); len(listed) != 1 {
		t.Errorf("list after the delete: %+v", listed)
	}
	_, err := f.GetBackupRun(ctx, owner, project, "db1", second.Resource())
	wantStatus(t, "deleted run", err, apierror.NotFound)
}

func TestBackupRunRefusals(t *testing.T) {
	f := newFixture(t)
	f.create(t)
	_, err := f.InsertBackupRun(ctx, owner, project, "db1", "")
	wantStatus(t, "backups off", err, apierror.FailedPrecondition)

	f.createBackedUp(t, "db2")
	_, err = f.InsertBackupRun(ctx, viewer, project, "db2", "")
	wantStatus(t, "viewer inserts", err, apierror.PermissionDenied)
	_, err = f.ListBackupRuns(ctx, stranger, project, "db2")
	wantStatus(t, "stranger lists", err, apierror.PermissionDenied)
	_, err = f.InsertBackupRun(ctx, owner, project, "ghost", "")
	wantStatus(t, "unknown instance", err, apierror.NotFound)
	_, err = f.GetBackupRun(ctx, owner, project, "db2", "not-a-number")
	wantStatus(t, "bad id", err, apierror.InvalidArgument)
	_, err = f.GetBackupRun(ctx, owner, project, "db2", "12345")
	wantStatus(t, "unknown run", err, apierror.NotFound)

	f.Catalog.Backups = false
	_, err = f.InsertBackupRun(ctx, owner, project, "db2", "")
	wantStatus(t, "no backup store", err, apierror.InvalidArgument)

	f.Catalog.Backups = true
	must(f.UpdateInstance(ctx, owner, project, "db2", proposing(1, func(s *domain.Settings) { s.ActivationPolicy = domain.Never })))
	_, err = f.InsertBackupRun(ctx, owner, project, "db2", "")
	wantStatus(t, "stopped instance", err, apierror.FailedPrecondition)
}

func TestBackupRunsOfAnEarlierInstanceAreNotListed(t *testing.T) {
	f := newFixture(t)
	f.createBackedUp(t, "db1")
	op := must(f.InsertBackupRun(ctx, owner, project, "db1", ""))
	f.succeed(op.Resource())

	must(f.DeleteInstance(ctx, owner, project, "db1"))
	f.createBackedUp(t, "db1")
	if listed := must(f.ListBackupRuns(ctx, owner, project, "db1")); len(listed) != 0 {
		t.Errorf("the new instance lists the runs of the earlier one: %+v", listed)
	}
	_, err := f.GetBackupRun(ctx, owner, project, "db1", op.Resource())
	wantStatus(t, "a run of the earlier instance", err, apierror.NotFound)
}

func TestDeletedBackupRunIsHidden(t *testing.T) {
	f := newFixture(t)
	f.createBackedUp(t, "db1")
	op := must(f.InsertBackupRun(ctx, owner, project, "db1", ""))
	f.succeed(op.Resource())
	f.runs.Reconcile(project, "db1", op.Resource(), func(run *domain.BackupRun) { run.Deleting = true })

	_, err := f.GetBackupRun(ctx, owner, project, "db1", op.Resource())
	wantStatus(t, "a run that is being deleted", err, apierror.NotFound)
	if listed := must(f.ListBackupRuns(ctx, owner, project, "db1")); len(listed) != 0 {
		t.Errorf("a run that is being deleted is listed: %+v", listed)
	}
}

func TestRestoreBackup(t *testing.T) {
	f := newFixture(t)
	source := f.createBackedUp(t, "db1")
	target := f.createBackedUp(t, "db2")
	op := must(f.InsertBackupRun(ctx, owner, project, "db1", ""))
	id := op.Resource()

	_, err := f.RestoreBackup(ctx, owner, project, "db2", appsql.RestoreRequest{Instance: "db1", BackupRunID: id})
	wantStatus(t, "backup still running", err, apierror.FailedPrecondition)
	f.succeed(id)

	restore := must(f.RestoreBackup(ctx, owner, project, "db2", appsql.RestoreRequest{Project: project, Instance: "db1", BackupRunID: id}))
	if restore.Type() != "RESTORE_VOLUME" || restore.Instance() != "db2" || restore.Ref.Generation == 0 {
		t.Errorf("restore operation: %+v (%s)", restore, restore.Type())
	}
	stored := must(f.GetInstance(ctx, owner, project, "db2"))
	want := domain.RestoreRequest{Sequence: 1, SourceInstance: "db1", SourceInstanceUID: source.UID, BackupRunID: must(domain.ParseBackupRunID(id))}
	if stored.Restore == nil || *stored.Restore != want {
		t.Errorf("restore recorded on the target: %+v, want %+v", stored.Restore, want)
	}
	if stored.Settings.SettingsVersion != target.Settings.SettingsVersion {
		t.Errorf("a restore changes no setting: %+v", stored.Settings)
	}
	if polled := must(f.GetOperation(ctx, owner, project, restore.Ref.Encode())); polled.State.Done {
		t.Error("the restore is done before the platform acted")
	}
	f.instances.Reconcile(project, "", "db2", func(i *domain.Instance) { i.RestoredSequence = 1 })
	if polled := must(f.GetOperation(ctx, owner, project, restore.Ref.Encode())); !polled.State.Done {
		t.Errorf("the restore after the platform acted: %+v", polled.State)
	}

	own := must(f.RestoreBackup(ctx, owner, project, "db2", appsql.RestoreRequest{Instance: "db1", BackupRunID: id}))
	if own.Type() != "RESTORE_VOLUME" || must(f.GetInstance(ctx, owner, project, "db2")).Restore.Sequence != 2 {
		t.Errorf("second restore: %+v", own)
	}
}

func TestRestoreRefusedByThePlatformEndsInAnError(t *testing.T) {
	f := newFixture(t)
	f.createBackedUp(t, "db1")
	id := must(f.InsertBackupRun(ctx, owner, project, "db1", "")).Resource()
	f.succeed(id)

	restore := must(f.RestoreBackup(ctx, owner, project, "db1", appsql.RestoreRequest{BackupRunID: id}))
	if restore.Ref.Sequence != 1 {
		t.Errorf("restore operation sequence = %d, want 1", restore.Ref.Sequence)
	}
	f.instances.Reconcile(project, "", "db1", func(i *domain.Instance) {
		i.RefusedRestore = &domain.RestoreRefusal{Sequence: 1, Message: "the backup run is older than the oldest backup kept"}
	})
	polled := must(f.GetOperation(ctx, owner, project, restore.Ref.Encode()))
	if !polled.State.Done || polled.State.Err == nil || polled.State.Err.Message != "the backup run is older than the oldest backup kept" {
		t.Errorf("the refused restore: %+v", polled.State)
	}

	// The instance carries on: a later change leaves the restore ended in its error.
	update := must(f.UpdateInstance(ctx, owner, project, "db1", proposing(1, func(s *domain.Settings) { s.DataDiskSizeGB = 30 })))
	f.instances.Reconcile(project, "", "db1", nil)
	if polled = must(f.GetOperation(ctx, owner, project, restore.Ref.Encode())); polled.State.Err == nil {
		t.Errorf("the refused restore ends without an error after another change: %+v", polled.State)
	}
	if done := must(f.GetOperation(ctx, owner, project, update.Ref.Encode())); !done.State.Done || done.State.Err != nil {
		t.Errorf("the change that followed: %+v", done.State)
	}

	// A restore that was refused is not running: another can be asked for, and is a request of its own.
	again := must(f.RestoreBackup(ctx, owner, project, "db1", appsql.RestoreRequest{BackupRunID: id}))
	f.instances.Reconcile(project, "", "db1", nil)
	if polled = must(f.GetOperation(ctx, owner, project, again.Ref.Encode())); again.Ref.Sequence != 2 || polled.State.Err != nil {
		t.Errorf("the second restore: sequence %d, %+v", again.Ref.Sequence, polled.State)
	}
}

func TestRestoreBackupRefusals(t *testing.T) {
	f := newFixture(t)
	f.InstanceQuota = 4
	f.createBackedUp(t, "db1")
	f.createBackedUp(t, "db2")
	op := must(f.InsertBackupRun(ctx, owner, project, "db1", ""))
	id := op.Resource()
	f.succeed(id)

	older := request("old")
	older.Instance.DatabaseVersion = "POSTGRES_16"
	older.Instance.Settings.BackupConfiguration = domain.BackupConfiguration{Enabled: true, StartTime: "03:00", RetainedBackups: 7}
	must(f.InsertInstance(ctx, owner, older))

	cases := map[string]struct {
		caller  auth.Principal
		target  string
		request appsql.RestoreRequest
		status  apierror.Status
	}{
		"backup of another project": {owner, "db2", appsql.RestoreRequest{Project: "other-project", Instance: "db1", BackupRunID: id}, apierror.NotFound},
		"unknown run":               {owner, "db2", appsql.RestoreRequest{Instance: "db1", BackupRunID: "4242"}, apierror.NotFound},
		"unknown source":            {owner, "db2", appsql.RestoreRequest{Instance: "ghost", BackupRunID: id}, apierror.NotFound},
		"unknown target":            {owner, "ghost", appsql.RestoreRequest{Instance: "db1", BackupRunID: id}, apierror.NotFound},
		"other major version":       {owner, "old", appsql.RestoreRequest{Instance: "db1", BackupRunID: id}, apierror.InvalidArgument},
		"bad run id":                {owner, "db2", appsql.RestoreRequest{Instance: "db1", BackupRunID: "x"}, apierror.InvalidArgument},
		"viewer":                    {viewer, "db2", appsql.RestoreRequest{Instance: "db1", BackupRunID: id}, apierror.PermissionDenied},
	}
	for name, tc := range cases {
		_, err := f.RestoreBackup(ctx, tc.caller, project, tc.target, tc.request)
		wantStatus(t, name, err, tc.status)
	}

	must(f.RestoreBackup(ctx, owner, project, "db2", appsql.RestoreRequest{Instance: "db1", BackupRunID: id}))
	_, err := f.RestoreBackup(ctx, owner, project, "db2", appsql.RestoreRequest{Instance: "db1", BackupRunID: id})
	wantStatus(t, "restore still running", err, apierror.FailedPrecondition)

	f.Catalog.Backups = false
	_, err = f.RestoreBackup(ctx, owner, project, "db1", appsql.RestoreRequest{Instance: "db1", BackupRunID: id})
	wantStatus(t, "no backup store", err, apierror.InvalidArgument)
}

func TestCloneInstance(t *testing.T) {
	f := newFixture(t)
	source := f.createBackedUp(t, "db1")
	at := f.now.Add(-time.Hour)

	op := must(f.CloneInstance(ctx, owner, project, "db1", domain.CloneRequest{Destination: "db1-copy", PointInTime: at}))
	if op.Type() != "CLONE" || op.Instance() != "db1-copy" || op.State.Done {
		t.Fatalf("clone operation: %+v (%s)", op, op.Type())
	}
	clone := must(f.GetInstance(ctx, owner, project, "db1-copy"))
	if clone.Clone == nil || clone.Clone.InstanceUID != source.UID || !clone.Clone.PointInTime.Equal(at) ||
		clone.BackendName == source.BackendName || clone.BackendName == "" || clone.Settings.Tier != source.Settings.Tier {
		t.Errorf("clone: %+v", clone)
	}
	f.instances.Reconcile(project, "", "db1-copy", func(i *domain.Instance) { i.State = domain.StateRunnable })
	if polled := must(f.GetOperation(ctx, owner, project, op.Ref.Encode())); !polled.State.Done {
		t.Errorf("clone operation once running: %+v", polled.State)
	}
}

func TestCloneOfDataThatCannotBeRecovered(t *testing.T) {
	f := newFixture(t)
	f.createBackedUp(t, "db1")
	op := must(f.CloneInstance(ctx, owner, project, "db1", domain.CloneRequest{Destination: "db1-copy", PointInTime: f.now.Add(-time.Hour)}))

	// The platform removes a clone that cannot start, rather than leave it failed.
	if err := f.instances.Delete(ctx, project, "", "db1-copy"); err != nil {
		t.Fatal(err)
	}
	polled := must(f.GetOperation(ctx, owner, project, op.Ref.Encode()))
	if !polled.State.Done || !apierror.Is(polled.State.Err, apierror.FailedPrecondition) {
		t.Errorf("operation of a clone that was removed: %+v", polled.State)
	}
}

func TestCloneInstanceRefusals(t *testing.T) {
	f := newFixture(t)
	f.createBackedUp(t, "db1")

	_, err := f.CloneInstance(ctx, owner, project, "db1", domain.CloneRequest{Destination: "db1"})
	wantStatus(t, "name taken", err, apierror.AlreadyExists)
	_, err = f.CloneInstance(ctx, viewer, project, "db1", domain.CloneRequest{Destination: "copy"})
	wantStatus(t, "viewer", err, apierror.PermissionDenied)
	_, err = f.CloneInstance(ctx, owner, project, "ghost", domain.CloneRequest{Destination: "copy"})
	wantStatus(t, "unknown source", err, apierror.NotFound)
	_, err = f.CloneInstance(ctx, owner, project, "db1", domain.CloneRequest{Destination: "copy", PointInTime: f.now.Add(time.Hour)})
	wantStatus(t, "future time", err, apierror.InvalidArgument)

	must(f.CloneInstance(ctx, owner, project, "db1", domain.CloneRequest{Destination: "copy"}))
	_, err = f.CloneInstance(ctx, owner, project, "db1", domain.CloneRequest{Destination: "another-copy"})
	wantStatus(t, "over the instance quota", err, apierror.ResourceExhausted)

	f.Catalog.Backups = false
	_, err = f.CloneInstance(ctx, owner, project, "db1", domain.CloneRequest{Destination: "third"})
	wantStatus(t, "no backup store", err, apierror.InvalidArgument)
}
