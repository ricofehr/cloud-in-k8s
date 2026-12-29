package sql

import (
	"strconv"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

// Types of a backup run.
const (
	BackupAutomated = "AUTOMATED"
	BackupOnDemand  = "ON_DEMAND"
)

// Statuses of a backup run.
const (
	BackupEnqueued   = "ENQUEUED"
	BackupRunning    = "RUNNING"
	BackupSuccessful = "SUCCESSFUL"
	BackupFailed     = "FAILED"
)

// BackupRun is one backup of an instance. Its Name is its ID written in decimal, which is how
// the API names it.
type BackupRun struct {
	compute.Meta
	// ID is the creation time of the run in milliseconds since the epoch, which Google's ids
	// look like too.
	ID int64
	// Instance names the instance that was backed up, and InstanceUID its incarnation.
	Instance    string
	InstanceUID string
	Type        string
	Description string

	// The rest is what the platform observed.

	Status       string
	StartTime    time.Time
	EndTime      time.Time
	ErrorMessage string
}

// NewBackupRunID is the id of a run created at a time: the time in milliseconds since the epoch.
func NewBackupRunID(created time.Time) int64 { return created.UnixMilli() }

// ParseBackupRunID reads the id of a backup run as it is written in a path.
func ParseBackupRunID(text string) (int64, error) {
	id, err := strconv.ParseInt(text, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != text {
		return 0, apierror.New(apierror.InvalidArgument, "%q is not the id of a backup run", text)
	}
	return id, nil
}

// ServerName is the name an instance's server writes its backups and archived log under in the
// store: the instance UID, and the number of restores counted after it. A restored server thus
// starts a new archive instead of writing into the one it was restored from.
func ServerName(instanceUID string, restores int64) string {
	if restores == 0 {
		return instanceUID
	}
	return instanceUID + "-" + strconv.FormatInt(restores, 10)
}

// CheckBackupRunInsert refuses an on-demand backup of an instance that is not backed up: it
// has no backup store location to write to.
func CheckBackupRunInsert(instance Instance) error {
	if !instance.Settings.BackupConfiguration.Enabled {
		return apierror.New(apierror.FailedPrecondition,
			"the instance %s has backups turned off: set settings.backupConfiguration.enabled first", instance.Name)
	}
	return nil
}

// CheckRestore refuses a restore that cannot succeed: onto an instance of another major
// version than the backup's, of a backup that did not complete, or while a restore is still
// running on the target. A restore that failed is not running: it can be asked for again.
func CheckRestore(target, source Instance, run BackupRun) error {
	switch {
	case run.InstanceUID != source.UID:
		return apierror.New(apierror.NotFound, "the backup run %d does not belong to the instance %s", run.ID, source.Name)
	case target.DatabaseVersion != source.DatabaseVersion:
		return apierror.New(apierror.InvalidArgument,
			"the backup was taken on %s and cannot be restored onto %s: the major version must match",
			source.DatabaseVersion, target.DatabaseVersion)
	case run.Status != BackupSuccessful:
		return apierror.New(apierror.FailedPrecondition, "the backup run %d is %s, only a SUCCESSFUL one can be restored", run.ID, run.Status)
	case target.RestoreRunning() && target.Failure == "":
		return apierror.New(apierror.FailedPrecondition, "a restore of the instance %s is still running", target.Name)
	}
	return nil
}

// RestoreRunning tells whether a restore was asked for that the platform has neither completed nor
// refused.
func (i Instance) RestoreRunning() bool {
	restore := i.Restore
	if restore == nil || restore.Sequence <= i.RestoredSequence {
		return false
	}
	return i.RefusedRestore == nil || restore.Sequence > i.RefusedRestore.Sequence
}

// RequestRestore records on the target a restore of a backup run, which the platform acts on
// once.
func (i *Instance) RequestRestore(source Instance, run BackupRun) {
	var sequence int64
	if i.Restore != nil {
		sequence = i.Restore.Sequence
	}
	i.Restore = &RestoreRequest{
		Sequence: sequence + 1, SourceInstance: source.Name, SourceInstanceUID: source.UID, BackupRunID: run.ID,
	}
}
