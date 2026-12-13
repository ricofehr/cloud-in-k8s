// Package resourcemanager holds the project use cases.
package resourcemanager

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

// ProjectKind is the target kind written into project operations.
const ProjectKind = "Project"

// ProjectStore persists projects.
type ProjectStore interface {
	Create(ctx context.Context, project domain.Project) (domain.Project, error)
	Get(ctx context.Context, projectID string) (domain.Project, error)
	List(ctx context.Context) ([]domain.Project, error)
	Update(ctx context.Context, project domain.Project) (domain.Project, error)
	Delete(ctx context.Context, projectID string) error
}

// Authorizer checks that a caller holds a permission on a project ("" for the platform).
type Authorizer interface {
	Require(ctx context.Context, caller auth.Principal, projectID, permission string) error
}

// Service implements the project use cases. Every method checks the caller's permission first.
type Service struct {
	Projects   ProjectStore
	Authorizer Authorizer
	// ReservedIDs are project ids nobody may create, because their namespace is taken.
	ReservedIDs []string
	// ProtectedIDs are projects nobody may delete, because the platform depends on them.
	ProtectedIDs []string
}

// CreateProject starts the creation of a project and returns the operation tracking it.
func (s *Service) CreateProject(ctx context.Context, caller auth.Principal, project domain.Project) (operation.Ref, error) {
	if err := s.Authorizer.Require(ctx, caller, "", iam.PermProjectsCreate); err != nil {
		return operation.Ref{}, err
	}
	if err := project.Validate(); err != nil {
		return operation.Ref{}, err
	}
	if slices.Contains(s.ReservedIDs, project.ID) {
		return operation.Ref{}, apierror.New(apierror.InvalidArgument, "project id %q is reserved", project.ID)
	}
	project.Creator, project.CreatorUniqueID = caller.Member(), caller.UniqueID
	created, err := s.Projects.Create(ctx, project)
	if err != nil {
		return operation.Ref{}, err
	}
	return operation.Ref{Verb: operation.VerbCreate, Kind: ProjectKind, Name: created.ID, UID: created.UID}, nil
}

// GetProject returns a project addressed by id or by number.
func (s *Service) GetProject(ctx context.Context, caller auth.Principal, idOrNumber string) (domain.Project, error) {
	projectID, err := s.resolveID(ctx, idOrNumber)
	if err != nil {
		return domain.Project{}, err
	}
	if err := s.Authorizer.Require(ctx, caller, projectID, iam.PermProjectsGet); err != nil {
		return domain.Project{}, err
	}
	return s.Projects.Get(ctx, projectID)
}

// ListProjects returns the projects the caller may get, ordered by id.
func (s *Service) ListProjects(ctx context.Context, caller auth.Principal) ([]domain.Project, error) {
	all, err := s.Projects.List(ctx)
	if err != nil {
		return nil, err
	}
	visible := []domain.Project{}
	for _, project := range all {
		err := s.Authorizer.Require(ctx, caller, project.ID, iam.PermProjectsGet)
		if apierror.Is(err, apierror.PermissionDenied) {
			continue
		}
		if err != nil {
			return nil, err
		}
		visible = append(visible, project)
	}
	slices.SortFunc(visible, func(a, b domain.Project) int { return strings.Compare(a.ID, b.ID) })
	return visible, nil
}

// ProjectUpdate carries the mutable fields of a project, and its identity as the caller
// restated it, if at all: an update must not try to change the id or the number.
type ProjectUpdate struct {
	DisplayName string
	Labels      map[string]string
	ID          string
	Number      int64
}

// UpdateProject replaces the display name and labels of a project.
func (s *Service) UpdateProject(ctx context.Context, caller auth.Principal, projectID string, update ProjectUpdate) (domain.Project, error) {
	if err := s.Authorizer.Require(ctx, caller, projectID, iam.PermProjectsUpdate); err != nil {
		return domain.Project{}, err
	}
	project, err := s.Projects.Get(ctx, projectID)
	if err != nil {
		return domain.Project{}, err
	}
	if (update.ID != "" && update.ID != project.ID) || (update.Number != 0 && update.Number != project.Number) {
		return domain.Project{}, apierror.New(apierror.InvalidArgument, "the id and the number of a project cannot be changed")
	}
	project.DisplayName = update.DisplayName
	project.Labels = update.Labels
	if err := project.Validate(); err != nil {
		return domain.Project{}, err
	}
	return s.Projects.Update(ctx, project)
}

// DeleteProject deletes a project and everything it owns.
func (s *Service) DeleteProject(ctx context.Context, caller auth.Principal, projectID string) error {
	if err := s.Authorizer.Require(ctx, caller, projectID, iam.PermProjectsDelete); err != nil {
		return err
	}
	if slices.Contains(s.ProtectedIDs, projectID) {
		return apierror.New(apierror.FailedPrecondition, "project %q belongs to the platform and cannot be deleted", projectID)
	}
	return s.Projects.Delete(ctx, projectID)
}

// OperationResult is the state of a polled operation and, once it succeeded, its project.
type OperationResult struct {
	Ref     operation.Ref
	State   operation.State
	Project *domain.Project
}

// GetOperation polls a project operation. The caller must be allowed to read the project. Until
// the project is active its own policy does not exist yet, so during that time, and only then,
// its creator is let through.
func (s *Service) GetOperation(ctx context.Context, caller auth.Principal, id string) (OperationResult, error) {
	ref, err := operation.Decode(id)
	if err != nil {
		return OperationResult{}, err
	}
	if ref.Kind != ProjectKind {
		return OperationResult{}, apierror.New(apierror.NotFound, "operation not found")
	}
	project, err := s.Projects.Get(ctx, ref.Name)
	exists := err == nil
	if err != nil && !apierror.Is(err, apierror.NotFound) {
		return OperationResult{}, err
	}
	beingCreatedByCaller := exists && project.UID == ref.UID && project.State == domain.StateUnspecified &&
		iam.AsMember(project.Creator) == caller.Member() && project.CreatorUniqueID == caller.UniqueID
	if !beingCreatedByCaller {
		if err := s.Authorizer.Require(ctx, caller, ref.Name, iam.PermProjectsGet); err != nil {
			return OperationResult{}, err
		}
	}
	snapshot := operation.Snapshot{Exists: exists, UID: project.UID, Ready: project.State == domain.StateActive}
	if project.Failure != "" {
		snapshot.Failure = apierror.New(apierror.FailedPrecondition, "%s", project.Failure)
	}
	state, err := operation.Derive(ref, snapshot)
	if err != nil {
		return OperationResult{}, err
	}
	result := OperationResult{Ref: ref, State: state}
	if state.Done && ref.Verb == operation.VerbCreate && state.Err == nil {
		result.Project = &project
	}
	return result, nil
}

// resolveID turns a project number into a project id; anything else is taken as an id.
func (s *Service) resolveID(ctx context.Context, idOrNumber string) (string, error) {
	number, parseErr := strconv.ParseInt(idOrNumber, 10, 64)
	if isNumber := parseErr == nil && number > 0; isNumber {
		projects, err := s.Projects.List(ctx)
		if err != nil {
			return "", err
		}
		for _, project := range projects {
			if project.Number == number {
				return project.ID, nil
			}
		}
	}
	return idOrNumber, nil
}
