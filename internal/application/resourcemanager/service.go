// Package resourcemanager holds the use cases of the resource hierarchy: the organization,
// folders and projects.
package resourcemanager

import (
	"context"
	"maps"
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

// Authorizer checks that a caller holds a permission on a project ("" for the organization),
// or on any node of the hierarchy.
type Authorizer interface {
	Require(ctx context.Context, caller auth.Principal, projectID, permission string) error
	RequireOn(ctx context.Context, caller auth.Principal, resource domain.Ref, permission string) error
}

// Service implements the use cases of the resource hierarchy. Every method checks the caller's
// permission first.
type Service struct {
	Projects   ProjectStore
	Folders    FolderStore
	Authorizer Authorizer
	// Policies reads and writes the IAM policies of the organization and of folders.
	Policies PolicyAdmin
	// Lock serializes the changes that can alter the shape of the hierarchy.
	Lock HierarchyLock
	// Organization is the one organization of the installation.
	Organization domain.Organization
	// ReservedIDs are project ids nobody may create, because their namespace is taken.
	ReservedIDs []string
	// ProtectedIDs are projects nobody may delete, because the platform depends on them.
	ProtectedIDs []string
}

// CreateProject starts the creation of a project and returns the operation tracking it.
// A project without a parent is created under the organization.
func (s *Service) CreateProject(ctx context.Context, caller auth.Principal, project domain.Project) (operation.Ref, error) {
	parent := s.parentOrOrganization(project.Parent)
	if err := s.requireOnNode(ctx, caller, parent, iam.PermProjectsCreate); err != nil {
		return operation.Ref{}, err
	}
	if err := project.Validate(); err != nil {
		return operation.Ref{}, err
	}
	if slices.Contains(s.ReservedIDs, project.ID) {
		return operation.Ref{}, apierror.New(apierror.InvalidArgument, "project id %q is reserved", project.ID)
	}
	project.Creator, project.CreatorUniqueID = caller.Member(), caller.UniqueID
	project.Parent = s.stored(parent)
	var created domain.Project
	err := s.underLockIf(ctx, parent.Type == domain.TypeFolder, func() error {
		if err := s.requireFolderExists(ctx, parent, iam.PermProjectsCreate); err != nil {
			return err
		}
		var err error
		created, err = s.Projects.Create(ctx, project)
		return err
	})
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
	project, err := s.Projects.Get(ctx, projectID)
	return s.withParent(project), err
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
		visible = append(visible, s.withParent(project))
	}
	slices.SortFunc(visible, func(a, b domain.Project) int { return strings.Compare(a.ID, b.ID) })
	return visible, nil
}

// ProjectUpdate carries the mutable fields of a project, and its identity as the caller
// restated it, if at all: an update must not try to change the id or the number. Parent is nil
// when the caller did not state it; a parent other than the current one moves the project.
type ProjectUpdate struct {
	DisplayName string
	Labels      map[string]string
	ID          string
	Number      int64
	Parent      *domain.Ref
}

// UpdateProject replaces the display name and labels of a project, and moves it when the update
// names another parent. Changing the display name or labels takes
// resourcemanager.projects.update; a move takes resourcemanager.projects.move on the project
// and resourcemanager.projects.create on the destination.
func (s *Service) UpdateProject(ctx context.Context, caller auth.Principal, projectID string, update ProjectUpdate) (domain.Project, error) {
	project, err := s.Projects.Get(ctx, projectID)
	if apierror.Is(err, apierror.NotFound) {
		err = s.Authorizer.Require(ctx, caller, projectID, iam.PermProjectsUpdate)
		if err == nil {
			err = apierror.New(apierror.NotFound, "project %q not found", projectID)
		}
	}
	if err != nil {
		return domain.Project{}, err
	}
	project = s.withParent(project)
	moves := update.Parent != nil && *update.Parent != project.Parent
	edits := update.DisplayName != project.DisplayName || !maps.Equal(update.Labels, project.Labels)
	required := iam.PermProjectsUpdate
	if moves && !edits {
		required = iam.PermProjectsMove
	}
	if err := s.Authorizer.Require(ctx, caller, projectID, required); err != nil {
		return domain.Project{}, s.hideProject(ctx, caller, projectID, err)
	}
	if (update.ID != "" && update.ID != project.ID) || (update.Number != 0 && update.Number != project.Number) {
		return domain.Project{}, apierror.New(apierror.InvalidArgument, "the id and the number of a project cannot be changed")
	}
	project.DisplayName, project.Labels = update.DisplayName, update.Labels
	if err := project.Validate(); err != nil {
		return domain.Project{}, err
	}
	if !moves {
		return s.editProject(ctx, project)
	}
	return s.moveProject(ctx, caller, project, *update.Parent)
}

// editProject writes the display name and labels of a project under the hierarchy lock, with
// the parent read under it, so that it neither undoes a move nor names a folder deleted since.
func (s *Service) editProject(ctx context.Context, project domain.Project) (domain.Project, error) {
	var updated domain.Project
	err := s.underLockIf(ctx, true, func() error {
		current, err := s.Projects.Get(ctx, project.ID)
		if err != nil {
			return err
		}
		project.Parent = current.Parent
		updated, err = s.Projects.Update(ctx, project)
		return err
	})
	return s.withParent(updated), err
}

// hideProject turns a refusal to a caller who cannot even read the project into the refusal a
// missing project gets, so that a request naming another permission cannot probe project ids.
func (s *Service) hideProject(ctx context.Context, caller auth.Principal, projectID string, refused error) error {
	if s.Authorizer.Require(ctx, caller, projectID, iam.PermProjectsGet) == nil {
		return refused
	}
	if err := s.Authorizer.Require(ctx, caller, projectID, iam.PermProjectsUpdate); err != nil {
		return err
	}
	return refused
}

// moveProject writes a project with a new parent, once the caller may move it there. The
// rights are checked again under the hierarchy lock, against the ancestors the project and the
// destination have when it is written.
func (s *Service) moveProject(ctx context.Context, caller auth.Principal, project domain.Project, destination domain.Ref) (domain.Project, error) {
	if err := s.requireOnNode(ctx, caller, destination, iam.PermProjectsCreate); err != nil {
		return domain.Project{}, err
	}
	if slices.Contains(s.ProtectedIDs, project.ID) {
		return domain.Project{}, apierror.New(apierror.FailedPrecondition, "project %q belongs to the platform and cannot be moved", project.ID)
	}
	var moved domain.Project
	err := s.underLockIf(ctx, true, func() error {
		if err := s.requireFolderExists(ctx, destination, iam.PermProjectsCreate); err != nil {
			return err
		}
		if err := s.Authorizer.Require(ctx, caller, project.ID, iam.PermProjectsMove); err != nil {
			return err
		}
		if err := s.requireOnNode(ctx, caller, destination, iam.PermProjectsCreate); err != nil {
			return err
		}
		project.Parent = s.stored(destination)
		var err error
		moved, err = s.Projects.Update(ctx, project)
		return err
	})
	return s.withParent(moved), err
}

// GetAncestry returns the project, then each folder above it, then the organization.
func (s *Service) GetAncestry(ctx context.Context, caller auth.Principal, projectID string) ([]domain.Ref, error) {
	project, err := s.GetProject(ctx, caller, projectID)
	if err != nil {
		return nil, err
	}
	folders, err := s.Folders.List(ctx)
	if err != nil {
		return nil, err
	}
	ancestry := slices.Concat([]domain.Ref{domain.ProjectRef(project.ID)}, domain.NewTree(folders).FolderChain(project.Parent))
	return append(ancestry, s.organizationRef()), nil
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
		project = s.withParent(project)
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
