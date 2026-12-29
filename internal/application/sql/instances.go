package sql

import (
	"cmp"
	"context"
	"slices"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

// reasonInstanceExists is the reason Google reports when an instance name is taken.
const reasonInstanceExists = "instanceAlreadyExists"

// InsertInstance starts the creation of an instance. The request carries the instance as the
// caller described it, in its project, and the fields the platform refuses.
func (s *Service) InsertInstance(ctx context.Context, caller auth.Principal, request domain.InsertRequest) (Operation, error) {
	projectID := request.Instance.ProjectID
	if err := s.begin(ctx, caller, projectID, iam.PermSQLInstancesCreate); err != nil {
		return Operation{}, err
	}
	if err := domain.PrepareInsert(s.Catalog, &request); err != nil {
		return Operation{}, err
	}
	instance := request.Instance
	if _, found := s.Topology.Region(instance.Region); !found {
		return Operation{}, apierror.New(apierror.InvalidArgument, "region %q is not one this platform offers", instance.Region)
	}
	if err := s.checkRoom(ctx, projectID, instance.Name); err != nil {
		return Operation{}, err
	}
	id, err := s.NewID()
	if err != nil {
		return Operation{}, err
	}
	instance.ID, instance.BackendName = id, backendName(id)
	created, err := s.Instances.Create(ctx, instance)
	if err != nil {
		return Operation{}, err
	}
	return started(operation.VerbCreate, KindInstance, "", created.Meta), nil
}

// checkRoom refuses an instance whose name is taken in the project, or beyond its quota.
func (s *Service) checkRoom(ctx context.Context, projectID, name string) error {
	held, err := s.Instances.List(ctx, projectID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(held, func(other domain.Instance) bool { return other.Name == name }) {
		exists := apierror.New(apierror.AlreadyExists, "the Cloud SQL instance %s already exists", name)
		exists.Reason = reasonInstanceExists
		return exists
	}
	if len(held) >= s.InstanceQuota {
		return apierror.New(apierror.ResourceExhausted,
			"quota exceeded: the project already holds %d Cloud SQL instances, its quota", len(held))
	}
	return nil
}

// GetInstance returns an instance.
func (s *Service) GetInstance(ctx context.Context, caller auth.Principal, projectID, name string) (domain.Instance, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLInstancesGet); err != nil {
		return domain.Instance{}, err
	}
	return s.Instances.Get(ctx, projectID, "", name)
}

// ListInstances returns the instances of a project, ordered by name.
func (s *Service) ListInstances(ctx context.Context, caller auth.Principal, projectID string) ([]domain.Instance, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLInstancesList); err != nil {
		return nil, err
	}
	instances, err := s.Instances.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(instances, func(a, b domain.Instance) int { return cmp.Compare(a.Name, b.Name) })
	return instances, nil
}

// Update is a patch or an update of an instance. The database version and the region are only
// checked: they cannot change.
type Update struct {
	DatabaseVersion string
	Region          string
	// Settings proposes the new settings given the current ones: a patch merges what it sent
	// onto them, an update ignores them. The proposal carries the settings version the caller
	// made its change on.
	Settings func(current domain.Settings) (domain.Settings, error)
}

// UpdateInstance starts the change of the settings of an instance.
func (s *Service) UpdateInstance(ctx context.Context, caller auth.Principal, projectID, name string, change Update) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLInstancesUpdate); err != nil {
		return Operation{}, err
	}
	updated, err := s.Instances.Update(ctx, projectID, "", name, func(instance *domain.Instance) error {
		if err := refuseDeleting(*instance); err != nil {
			return err
		}
		if err := domain.CheckVersionUnchanged(*instance, change.DatabaseVersion); err != nil {
			return err
		}
		if change.Region != "" && change.Region != instance.Region {
			return apierror.New(apierror.InvalidArgument, "region cannot change from %s to %s after the instance is created", instance.Region, change.Region)
		}
		proposed, err := change.Settings(instance.Settings)
		if err != nil {
			return err
		}
		settings, err := domain.ApplySettings(s.Catalog, *instance, proposed)
		if err != nil {
			return err
		}
		instance.Settings = settings
		return nil
	})
	if err != nil {
		return Operation{}, err
	}
	return started(operation.VerbUpdate, KindInstance, "", updated.Meta), nil
}

// DeleteInstance starts the deletion of an instance, refused while deletion protection is on.
func (s *Service) DeleteInstance(ctx context.Context, caller auth.Principal, projectID, name string) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLInstancesDelete); err != nil {
		return Operation{}, err
	}
	instance, err := s.Instances.Get(ctx, projectID, "", name)
	if err != nil {
		return Operation{}, err
	}
	if err := domain.CheckDelete(instance); err != nil {
		return Operation{}, err
	}
	if err := s.Instances.Delete(ctx, projectID, "", name); err != nil {
		return Operation{}, err
	}
	return started(operation.VerbDelete, KindInstance, "", instance.Meta), nil
}

// RestartInstance starts a restart of the servers of a running instance.
func (s *Service) RestartInstance(ctx context.Context, caller auth.Principal, projectID, name string) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLInstancesRestart); err != nil {
		return Operation{}, err
	}
	restarted, err := s.Instances.Update(ctx, projectID, "", name, func(instance *domain.Instance) error {
		if err := refuseDeleting(*instance); err != nil {
			return err
		}
		if err := domain.CheckRunning(*instance); err != nil {
			return err
		}
		instance.RestartSequence++
		return nil
	})
	if err != nil {
		return Operation{}, err
	}
	return started(operation.VerbUpdate, KindRestart, "", restarted.Meta), nil
}

// ConnectSettings returns an instance for a client that wants to know how to connect to it.
func (s *Service) ConnectSettings(ctx context.Context, caller auth.Principal, projectID, name string) (domain.Instance, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLInstancesConnect); err != nil {
		return domain.Instance{}, err
	}
	return s.Instances.Get(ctx, projectID, "", name)
}
