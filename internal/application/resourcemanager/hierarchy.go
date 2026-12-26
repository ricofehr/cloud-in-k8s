package resourcemanager

import (
	"context"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

// FolderStore persists folders. Creating a folder gives it an empty IAM policy, and deleting it
// deletes that policy.
type FolderStore interface {
	// Create stores a new folder under an id the store draws.
	Create(ctx context.Context, folder domain.Folder) (domain.Folder, error)
	Get(ctx context.Context, folderID string) (domain.Folder, error)
	List(ctx context.Context) ([]domain.Folder, error)
	// Update writes the display name and the parent of a folder; a stale etag yields ABORTED.
	Update(ctx context.Context, folder domain.Folder) (domain.Folder, error)
	Delete(ctx context.Context, folderID string) error
}

// HierarchyLock serializes the changes that can alter the shape of the hierarchy, so that the
// checks of one are never invalidated by another running at the same time.
type HierarchyLock interface {
	// Lock waits for the lock and returns the function that releases it.
	Lock(ctx context.Context) (unlock func(), err error)
}

// PolicyAdmin reads and writes the IAM policies of the organization and of folders.
type PolicyAdmin interface {
	GetPolicyOn(ctx context.Context, caller auth.Principal, node domain.Ref) (iam.Policy, error)
	SetPolicyOn(ctx context.Context, caller auth.Principal, node domain.Ref, policy iam.Policy) (iam.Policy, error)
	TestPermissionsOn(ctx context.Context, caller auth.Principal, node domain.Ref, permissions []string) ([]string, error)
}

// Hierarchy finds the folders above a project or folder from the stores.
type Hierarchy struct {
	Projects ProjectStore
	Folders  FolderStore
}

// Ancestors returns the folders above a project or folder, nearest first. A resource that does
// not exist has none.
func (h *Hierarchy) Ancestors(ctx context.Context, resource domain.Ref) ([]domain.Ref, error) {
	if resource.Type == domain.TypeProject {
		project, err := h.Projects.Get(ctx, resource.ID)
		if apierror.Is(err, apierror.NotFound) || (err == nil && project.Parent.Type != domain.TypeFolder) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return h.chain(ctx, func(domain.Tree) (domain.Ref, bool) { return project.Parent, true })
	}
	return h.chain(ctx, func(tree domain.Tree) (domain.Ref, bool) {
		folder, exists := tree[resource.ID]
		return folder.Parent, exists
	})
}

func (h *Hierarchy) chain(ctx context.Context, parentIn func(domain.Tree) (domain.Ref, bool)) ([]domain.Ref, error) {
	folders, err := h.Folders.List(ctx)
	if err != nil {
		return nil, err
	}
	tree := domain.NewTree(folders)
	parent, exists := parentIn(tree)
	if !exists {
		return nil, nil
	}
	return tree.FolderChain(parent), nil
}

func (s *Service) organizationRef() domain.Ref { return domain.OrganizationRef(s.Organization.ID) }

// parentOrOrganization returns the given parent, or the organization when none is given.
func (s *Service) parentOrOrganization(parent domain.Ref) domain.Ref {
	if parent.IsZero() {
		return s.organizationRef()
	}
	return parent
}

// stored returns the parent as the stores keep it: none for the organization, which is the
// parent of every project stored before folders existed.
func (s *Service) stored(parent domain.Ref) domain.Ref {
	if parent.Type == domain.TypeOrganization {
		return domain.Ref{}
	}
	return parent
}

// withParent returns the project with its parent spelled out.
func (s *Service) withParent(project domain.Project) domain.Project {
	project.Parent = s.parentOrOrganization(project.Parent)
	return project
}

// requireOnNode checks a permission on the organization or a folder, refusing another
// organization as a node the caller may not see.
func (s *Service) requireOnNode(ctx context.Context, caller auth.Principal, node domain.Ref, permission string) error {
	if node.Type == domain.TypeOrganization && node.ID != s.Organization.ID {
		return denied(permission, node)
	}
	return s.Authorizer.RequireOn(ctx, caller, node, permission)
}

// requireFolderExists refuses a folder that does not exist as one the caller may not see, so
// that folder ids cannot be probed.
func (s *Service) requireFolderExists(ctx context.Context, node domain.Ref, permission string) error {
	if node.Type != domain.TypeFolder {
		return nil
	}
	_, err := s.Folders.Get(ctx, node.ID)
	if apierror.Is(err, apierror.NotFound) {
		return denied(permission, node)
	}
	return err
}

// underLockIf runs change while holding the hierarchy lock when locked is true.
func (s *Service) underLockIf(ctx context.Context, locked bool, change func() error) error {
	if !locked {
		return change()
	}
	unlock, err := s.Lock.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return change()
}

func denied(permission string, node domain.Ref) error {
	return apierror.New(apierror.PermissionDenied, "permission %q denied on %s", permission, node)
}
