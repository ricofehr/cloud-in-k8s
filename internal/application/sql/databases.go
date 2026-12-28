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

// InsertDatabase starts the creation of a database in a running instance.
func (s *Service) InsertDatabase(ctx context.Context, caller auth.Principal, projectID, instanceName string, database domain.Database) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLDatabasesCreate); err != nil {
		return Operation{}, err
	}
	instance, err := s.changeable(ctx, projectID, instanceName)
	if err != nil {
		return Operation{}, err
	}
	database.ProjectID, database.Instance, database.InstanceUID = projectID, instance.Name, instance.UID
	if err := domain.PrepareDatabase(&database); err != nil {
		return Operation{}, err
	}
	created, err := s.Databases.Create(ctx, database)
	if err != nil {
		return Operation{}, err
	}
	return started(operation.VerbCreate, KindDatabase, instance.Name, created.Meta), nil
}

// GetDatabase returns a database of an instance.
func (s *Service) GetDatabase(ctx context.Context, caller auth.Principal, projectID, instanceName, name string) (domain.Database, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLDatabasesGet); err != nil {
		return domain.Database{}, err
	}
	if _, err := s.Instances.Get(ctx, projectID, "", instanceName); err != nil {
		return domain.Database{}, err
	}
	if domain.IsBuiltInDatabase(name) {
		return withProject(domain.BuiltInDatabase(instanceName, name), projectID), nil
	}
	return s.Databases.Get(ctx, projectID, instanceName, name)
}

func withProject(database domain.Database, projectID string) domain.Database {
	database.ProjectID = projectID
	return database
}

// ListDatabases returns the databases of an instance: postgres, then the others by name.
func (s *Service) ListDatabases(ctx context.Context, caller auth.Principal, projectID, instanceName string) ([]domain.Database, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLDatabasesList); err != nil {
		return nil, err
	}
	if _, err := s.Instances.Get(ctx, projectID, "", instanceName); err != nil {
		return nil, err
	}
	stored, err := s.Databases.ListIn(ctx, projectID, instanceName)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(stored, func(a, b domain.Database) int { return cmp.Compare(a.Name, b.Name) })
	return append([]domain.Database{withProject(domain.BuiltInDatabase(instanceName, domain.PostgresDatabase), projectID)}, stored...), nil
}

// UpdateDatabase starts the update of a database. Nothing about a database can change, so the
// call only checks that what it sends is what the database has.
func (s *Service) UpdateDatabase(ctx context.Context, caller auth.Principal, projectID, instanceName, name string, proposed domain.Database) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLDatabasesUpdate); err != nil {
		return Operation{}, err
	}
	if _, err := s.Instances.Get(ctx, projectID, "", instanceName); err != nil {
		return Operation{}, err
	}
	if domain.IsBuiltInDatabase(name) {
		return Operation{}, apierror.New(apierror.InvalidArgument, "database %q is built in and cannot be changed", name)
	}
	updated, err := s.Databases.Update(ctx, projectID, instanceName, name, func(current *domain.Database) error {
		return domain.CheckDatabaseUpdate(*current, proposed)
	})
	if err != nil {
		return Operation{}, err
	}
	return started(operation.VerbUpdate, KindDatabase, instanceName, updated.Meta), nil
}

// DeleteDatabase starts the deletion of a database; the built-in ones are kept.
func (s *Service) DeleteDatabase(ctx context.Context, caller auth.Principal, projectID, instanceName, name string) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLDatabasesDelete); err != nil {
		return Operation{}, err
	}
	if _, err := s.changeable(ctx, projectID, instanceName); err != nil {
		return Operation{}, err
	}
	if err := domain.CheckDatabaseDelete(name); err != nil {
		return Operation{}, err
	}
	database, err := s.Databases.Get(ctx, projectID, instanceName, name)
	if err != nil {
		return Operation{}, err
	}
	if err := s.Databases.Delete(ctx, projectID, instanceName, name); err != nil {
		return Operation{}, err
	}
	return started(operation.VerbDelete, KindDatabase, instanceName, database.Meta), nil
}
