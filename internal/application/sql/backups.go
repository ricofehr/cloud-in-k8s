package sql

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	computedomain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

// InsertBackupRun starts an on-demand backup of a running instance that has backups turned on.
func (s *Service) InsertBackupRun(ctx context.Context, caller auth.Principal, projectID, instanceName, description string) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLBackupRunsCreate); err != nil {
		return Operation{}, err
	}
	if err := s.Catalog.CheckBackups(); err != nil {
		return Operation{}, err
	}
	instance, err := s.changeable(ctx, projectID, instanceName)
	if err != nil {
		return Operation{}, err
	}
	if err := domain.CheckBackupRunInsert(instance); err != nil {
		return Operation{}, err
	}
	id := domain.NewBackupRunID(s.Now())
	created, err := s.BackupRuns.Create(ctx, domain.BackupRun{
		Meta: computedomain.Meta{ProjectID: projectID, Name: strconv.FormatInt(id, 10), Description: description},
		ID:   id, Instance: instance.Name, InstanceUID: instance.UID, Type: domain.BackupOnDemand, Description: description,
	})
	if err != nil {
		return Operation{}, err
	}
	return started(operation.VerbCreate, KindBackupRun, instance.Name, created.Meta), nil
}

// GetBackupRun returns a backup run of an instance.
func (s *Service) GetBackupRun(ctx context.Context, caller auth.Principal, projectID, instanceName, id string) (domain.BackupRun, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLBackupRunsGet); err != nil {
		return domain.BackupRun{}, err
	}
	_, run, err := s.runOf(ctx, projectID, instanceName, id)
	return run, err
}

// runOf reads an instance and one of its backup runs. A run of an earlier instance of the same
// name is not found, nor is one that is being deleted.
func (s *Service) runOf(ctx context.Context, projectID, instanceName, id string) (domain.Instance, domain.BackupRun, error) {
	if _, err := domain.ParseBackupRunID(id); err != nil {
		return domain.Instance{}, domain.BackupRun{}, err
	}
	instance, err := s.Instances.Get(ctx, projectID, "", instanceName)
	if err != nil {
		return domain.Instance{}, domain.BackupRun{}, err
	}
	run, err := s.BackupRuns.Get(ctx, projectID, instanceName, id)
	if err != nil {
		return domain.Instance{}, domain.BackupRun{}, err
	}
	if run.InstanceUID != instance.UID || run.Deleting {
		return domain.Instance{}, domain.BackupRun{}, apierror.New(apierror.NotFound, "the backup run %s was not found", id)
	}
	return instance, run, nil
}

// ListBackupRuns returns the backup runs of an instance, the newest first.
func (s *Service) ListBackupRuns(ctx context.Context, caller auth.Principal, projectID, instanceName string) ([]domain.BackupRun, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLBackupRunsList); err != nil {
		return nil, err
	}
	instance, err := s.Instances.Get(ctx, projectID, "", instanceName)
	if err != nil {
		return nil, err
	}
	runs, err := s.currentRuns(ctx, instance)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(runs, func(run domain.BackupRun) bool { return run.Deleting }), nil
}

// currentRuns lists the runs of this incarnation of an instance, the newest first.
func (s *Service) currentRuns(ctx context.Context, instance domain.Instance) ([]domain.BackupRun, error) {
	runs, err := s.BackupRuns.ListIn(ctx, instance.ProjectID, instance.Name)
	if err != nil {
		return nil, err
	}
	runs = slices.DeleteFunc(runs, func(run domain.BackupRun) bool { return run.InstanceUID != instance.UID })
	slices.SortFunc(runs, func(a, b domain.BackupRun) int { return cmp.Compare(b.ID, a.ID) })
	return runs, nil
}

// DeleteBackupRun starts the deletion of a backup run: it is no longer listed or restorable.
func (s *Service) DeleteBackupRun(ctx context.Context, caller auth.Principal, projectID, instanceName, id string) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLBackupRunsDelete); err != nil {
		return Operation{}, err
	}
	_, run, err := s.runOf(ctx, projectID, instanceName, id)
	if err != nil {
		return Operation{}, err
	}
	if err := s.BackupRuns.Delete(ctx, projectID, instanceName, id); err != nil {
		return Operation{}, err
	}
	return started(operation.VerbDelete, KindBackupRun, instanceName, run.Meta), nil
}

// RestoreRequest is what an instances.restoreBackup call asks for: the backup run of an
// instance of the project, the target's own when the instance is left empty.
type RestoreRequest struct {
	// Project is the project of the backup, and must be the target's.
	Project string
	// Instance names the instance that took the backup.
	Instance    string
	BackupRunID string
}

// RestoreBackup starts the replacement of the data of an instance with a successful backup run.
func (s *Service) RestoreBackup(ctx context.Context, caller auth.Principal, projectID, name string, request RestoreRequest) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLInstancesRestoreBackup); err != nil {
		return Operation{}, err
	}
	if err := s.Catalog.CheckBackups(); err != nil {
		return Operation{}, err
	}
	if request.Project != "" && request.Project != projectID {
		return Operation{}, apierror.New(apierror.NotFound, "the backup run %s was not found: backups are only read within the project", request.BackupRunID)
	}
	if _, err := s.changeable(ctx, projectID, name); err != nil {
		return Operation{}, err
	}
	sourceName := cmp.Or(request.Instance, name)
	source, run, err := s.runOf(ctx, projectID, sourceName, request.BackupRunID)
	if err != nil {
		return Operation{}, err
	}
	restored, err := s.Instances.Update(ctx, projectID, "", name, func(target *domain.Instance) error {
		if err := refuseDeleting(*target); err != nil {
			return err
		}
		if err := domain.CheckRestore(*target, source, run); err != nil {
			return err
		}
		target.RequestRestore(source, run)
		return nil
	})
	if err != nil {
		return Operation{}, err
	}
	op := started(operation.VerbUpdate, KindRestore, "", restored.Meta)
	op.Ref.Sequence = restored.Restore.Sequence
	return op, nil
}

// CloneInstance starts the creation of an instance from the data of another.
func (s *Service) CloneInstance(ctx context.Context, caller auth.Principal, projectID, sourceName string, request domain.CloneRequest) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLInstancesClone); err != nil {
		return Operation{}, err
	}
	if err := s.Catalog.CheckBackups(); err != nil {
		return Operation{}, err
	}
	source, err := s.changeable(ctx, projectID, sourceName)
	if err != nil {
		return Operation{}, err
	}
	clone, err := domain.PrepareClone(source, request, s.Now())
	if err != nil {
		return Operation{}, err
	}
	if err := s.checkRoom(ctx, projectID, clone.Name); err != nil {
		return Operation{}, err
	}
	id, err := s.NewID()
	if err != nil {
		return Operation{}, err
	}
	clone.ID, clone.BackendName = id, backendName(id)
	created, err := s.Instances.Create(ctx, clone)
	if err != nil {
		return Operation{}, err
	}
	return started(operation.VerbCreate, KindClone, "", created.Meta), nil
}
