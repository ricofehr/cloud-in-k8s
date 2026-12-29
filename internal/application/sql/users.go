package sql

import (
	"cmp"
	"context"
	"slices"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

// verifierOf turns a password into the verifier that is stored; no password gives none.
func verifierOf(password string) (string, error) {
	if password == "" {
		return "", nil
	}
	return domain.ScramSHA256Verifier(password)
}

func listedPostgres(projectID, instanceName string) domain.User {
	user := domain.ListedPostgresUser(instanceName)
	user.ProjectID = projectID
	return user
}

// InsertUser starts the creation of a user in a running instance. Only a verifier of the
// password is kept.
func (s *Service) InsertUser(ctx context.Context, caller auth.Principal, projectID, instanceName string, user domain.User, password string) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLUsersCreate); err != nil {
		return Operation{}, err
	}
	instance, err := s.changeable(ctx, projectID, instanceName)
	if err != nil {
		return Operation{}, err
	}
	user.ProjectID, user.Instance, user.InstanceUID = projectID, instance.Name, instance.UID
	if err := domain.PrepareUser(&user); err != nil {
		return Operation{}, err
	}
	if user.PasswordVerifier, err = verifierOf(password); err != nil {
		return Operation{}, err
	}
	created, err := s.Users.Create(ctx, user)
	if err != nil {
		return Operation{}, err
	}
	return started(operation.VerbCreate, KindUser, instance.Name, created.Meta), nil
}

// GetUser returns a user of an instance, without its password.
func (s *Service) GetUser(ctx context.Context, caller auth.Principal, projectID, instanceName, name string) (domain.User, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLUsersList); err != nil {
		return domain.User{}, err
	}
	if _, err := s.Instances.Get(ctx, projectID, "", instanceName); err != nil {
		return domain.User{}, err
	}
	if name == domain.PostgresUser {
		return listedPostgres(projectID, instanceName), nil
	}
	user, err := s.Users.Get(ctx, projectID, instanceName, name)
	user.PasswordVerifier = ""
	return user, err
}

// ListUsers returns the users of an instance, without their passwords: postgres, then the others
// by name.
func (s *Service) ListUsers(ctx context.Context, caller auth.Principal, projectID, instanceName string) ([]domain.User, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLUsersList); err != nil {
		return nil, err
	}
	if _, err := s.Instances.Get(ctx, projectID, "", instanceName); err != nil {
		return nil, err
	}
	stored, err := s.Users.ListIn(ctx, projectID, instanceName)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(stored, func(a, b domain.User) int { return cmp.Compare(a.Name, b.Name) })
	for i := range stored {
		stored[i].PasswordVerifier = ""
	}
	return append([]domain.User{listedPostgres(projectID, instanceName)}, stored...), nil
}

// UpdateUser starts the update of a user: a new password replaces the old one, and none leaves
// it as it is.
func (s *Service) UpdateUser(ctx context.Context, caller auth.Principal, projectID, instanceName, name string, proposed domain.User, password string) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLUsersUpdate); err != nil {
		return Operation{}, err
	}
	if err := domain.CheckUserModifiable(name); err != nil {
		return Operation{}, err
	}
	if err := domain.NormalizeUserType(&proposed); err != nil {
		return Operation{}, err
	}
	if _, err := s.changeable(ctx, projectID, instanceName); err != nil {
		return Operation{}, err
	}
	verifier, err := verifierOf(password)
	if err != nil {
		return Operation{}, err
	}
	updated, err := s.Users.Update(ctx, projectID, instanceName, name, func(user *domain.User) error {
		if verifier != "" {
			user.PasswordVerifier = verifier
		}
		return nil
	})
	if err != nil {
		return Operation{}, err
	}
	return started(operation.VerbUpdate, KindUser, instanceName, updated.Meta), nil
}

// DeleteUser starts the deletion of a user.
func (s *Service) DeleteUser(ctx context.Context, caller auth.Principal, projectID, instanceName, name string) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLUsersDelete); err != nil {
		return Operation{}, err
	}
	if err := domain.CheckUserModifiable(name); err != nil {
		return Operation{}, err
	}
	if _, err := s.changeable(ctx, projectID, instanceName); err != nil {
		return Operation{}, err
	}
	user, err := s.Users.Get(ctx, projectID, instanceName, name)
	if err != nil {
		return Operation{}, err
	}
	if err := s.Users.Delete(ctx, projectID, instanceName, name); err != nil {
		return Operation{}, err
	}
	return started(operation.VerbDelete, KindUser, instanceName, user.Meta), nil
}
