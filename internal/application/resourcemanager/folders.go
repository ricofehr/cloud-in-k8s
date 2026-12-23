package resourcemanager

import (
	"context"
	"slices"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

// CreateFolder creates a folder under the organization or a folder.
func (s *Service) CreateFolder(ctx context.Context, caller auth.Principal, folder domain.Folder) (domain.Folder, error) {
	if err := s.requireOnNode(ctx, caller, folder.Parent, iam.PermFoldersCreate); err != nil {
		return domain.Folder{}, err
	}
	if err := domain.ValidateFolderDisplayName(folder.DisplayName); err != nil {
		return domain.Folder{}, err
	}
	var created domain.Folder
	err := s.withTree(ctx, func(tree domain.Tree) error {
		if err := s.requireInTree(tree, folder.Parent, iam.PermFoldersCreate); err != nil {
			return err
		}
		if err := tree.CheckPlacement("", folder.DisplayName, folder.Parent); err != nil {
			return err
		}
		var err error
		created, err = s.Folders.Create(ctx, domain.Folder{DisplayName: folder.DisplayName, Parent: folder.Parent, State: domain.FolderActive})
		return err
	})
	return created, err
}

// GetFolder returns a folder. A folder that does not exist is answered as one the caller may
// not see.
func (s *Service) GetFolder(ctx context.Context, caller auth.Principal, folderID string) (domain.Folder, error) {
	return s.authorizedFolder(ctx, caller, folderID, iam.PermFoldersGet)
}

// ListFolders returns the folders directly under a parent that the caller may get, ordered by
// display name.
func (s *Service) ListFolders(ctx context.Context, caller auth.Principal, parent domain.Ref) ([]domain.Folder, error) {
	if err := s.requireOnNode(ctx, caller, parent, iam.PermFoldersList); err != nil {
		return nil, err
	}
	folders, err := s.Folders.List(ctx)
	if err != nil {
		return nil, err
	}
	tree := domain.NewTree(folders)
	if err := s.requireInTree(tree, parent, iam.PermFoldersList); err != nil {
		return nil, err
	}
	return s.visible(ctx, caller, tree.Children(parent))
}

// FolderQuery selects folders in a search; an empty field selects any value.
type FolderQuery struct {
	DisplayName string
	Parent      domain.Ref
	State       domain.FolderState
}

// SearchFolders returns the folders matching the query that the caller may get, ordered by
// display name.
func (s *Service) SearchFolders(ctx context.Context, caller auth.Principal, query FolderQuery) ([]domain.Folder, error) {
	folders, err := s.Folders.List(ctx)
	if err != nil {
		return nil, err
	}
	matching := slices.DeleteFunc(folders, func(folder domain.Folder) bool {
		return (query.DisplayName != "" && folder.DisplayName != query.DisplayName) ||
			(!query.Parent.IsZero() && folder.Parent != query.Parent) ||
			(query.State != "" && folder.State != query.State)
	})
	return s.visible(ctx, caller, matching)
}

// RenameFolder changes the display name of a folder. A non-empty etag must be the folder's
// current one.
func (s *Service) RenameFolder(ctx context.Context, caller auth.Principal, folderID, displayName, etag string) (domain.Folder, error) {
	if _, err := s.authorizedFolder(ctx, caller, folderID, iam.PermFoldersUpdate); err != nil {
		return domain.Folder{}, err
	}
	if err := domain.ValidateFolderDisplayName(displayName); err != nil {
		return domain.Folder{}, err
	}
	var renamed domain.Folder
	err := s.withTree(ctx, func(tree domain.Tree) error {
		folder, exists := tree[folderID]
		if !exists {
			return denied(iam.PermFoldersUpdate, domain.FolderRef(folderID))
		}
		if err := tree.CheckPlacement(folderID, displayName, folder.Parent); err != nil {
			return err
		}
		folder.DisplayName, folder.Etag = displayName, etag
		var err error
		renamed, err = s.Folders.Update(ctx, folder)
		return err
	})
	return renamed, err
}

// MoveFolder places a folder under another parent. The rights are checked again under the
// hierarchy lock, against the ancestors the folder and the destination have when it is written.
func (s *Service) MoveFolder(ctx context.Context, caller auth.Principal, folderID string, destination domain.Ref) (domain.Folder, error) {
	if _, err := s.authorizedFolder(ctx, caller, folderID, iam.PermFoldersMove); err != nil {
		return domain.Folder{}, err
	}
	if err := s.requireOnNode(ctx, caller, destination, iam.PermFoldersCreate); err != nil {
		return domain.Folder{}, err
	}
	var moved domain.Folder
	err := s.withTree(ctx, func(tree domain.Tree) error {
		folder, exists := tree[folderID]
		if !exists {
			return denied(iam.PermFoldersMove, domain.FolderRef(folderID))
		}
		if err := s.requireInTree(tree, destination, iam.PermFoldersCreate); err != nil {
			return err
		}
		if err := s.Authorizer.RequireOn(ctx, caller, domain.FolderRef(folderID), iam.PermFoldersMove); err != nil {
			return err
		}
		if err := s.requireOnNode(ctx, caller, destination, iam.PermFoldersCreate); err != nil {
			return err
		}
		if err := tree.CheckPlacement(folderID, folder.DisplayName, destination); err != nil {
			return err
		}
		folder.Parent, folder.Etag = destination, ""
		var err error
		moved, err = s.Folders.Update(ctx, folder)
		return err
	})
	return moved, err
}

// DeleteFolder deletes a folder that holds no folder and no project, at once and for good.
func (s *Service) DeleteFolder(ctx context.Context, caller auth.Principal, folderID string) error {
	if _, err := s.authorizedFolder(ctx, caller, folderID, iam.PermFoldersDelete); err != nil {
		return err
	}
	return s.withTree(ctx, func(tree domain.Tree) error {
		if _, exists := tree[folderID]; !exists {
			return denied(iam.PermFoldersDelete, domain.FolderRef(folderID))
		}
		if len(tree.Children(domain.FolderRef(folderID))) > 0 {
			return apierror.New(apierror.FailedPrecondition, "folder %s holds folders: move or delete them first", folderID)
		}
		projects, err := s.Projects.List(ctx)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(projects, func(project domain.Project) bool { return project.Parent == domain.FolderRef(folderID) }) {
			return apierror.New(apierror.FailedPrecondition, "folder %s holds projects: move or delete them first", folderID)
		}
		return s.Folders.Delete(ctx, folderID)
	})
}

// GetFolderPolicy returns the IAM policy of a folder.
func (s *Service) GetFolderPolicy(ctx context.Context, caller auth.Principal, folderID string) (iam.Policy, error) {
	node, err := folderNode(folderID, iam.PermFoldersGetIAMPolicy)
	if err != nil {
		return iam.Policy{}, err
	}
	return s.Policies.GetPolicyOn(ctx, caller, node)
}

// SetFolderPolicy replaces the IAM policy of a folder.
func (s *Service) SetFolderPolicy(ctx context.Context, caller auth.Principal, folderID string, policy iam.Policy) (iam.Policy, error) {
	node, err := folderNode(folderID, iam.PermFoldersSetIAMPolicy)
	if err != nil {
		return iam.Policy{}, err
	}
	return s.Policies.SetPolicyOn(ctx, caller, node, policy)
}

// TestFolderPermissions returns the permissions among those submitted that the caller holds on
// a folder, inherited ones included; none on a folder that does not exist.
func (s *Service) TestFolderPermissions(ctx context.Context, caller auth.Principal, folderID string, permissions []string) ([]string, error) {
	if !domain.ValidNumericID(folderID) {
		return []string{}, nil
	}
	_, err := s.Folders.Get(ctx, folderID)
	if apierror.Is(err, apierror.NotFound) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return s.Policies.TestPermissionsOn(ctx, caller, domain.FolderRef(folderID), permissions)
}

func folderNode(folderID, permission string) (domain.Ref, error) {
	node := domain.FolderRef(folderID)
	if !domain.ValidNumericID(folderID) {
		return domain.Ref{}, denied(permission, node)
	}
	return node, nil
}

// authorizedFolder checks a permission on a folder and loads it.
func (s *Service) authorizedFolder(ctx context.Context, caller auth.Principal, folderID, permission string) (domain.Folder, error) {
	node, err := folderNode(folderID, permission)
	if err != nil {
		return domain.Folder{}, err
	}
	if err := s.Authorizer.RequireOn(ctx, caller, node, permission); err != nil {
		return domain.Folder{}, err
	}
	folder, err := s.Folders.Get(ctx, folderID)
	if apierror.Is(err, apierror.NotFound) {
		return domain.Folder{}, denied(permission, node)
	}
	return folder, err
}

// withTree runs change under the hierarchy lock, on the folders as they are once it holds it.
func (s *Service) withTree(ctx context.Context, change func(domain.Tree) error) error {
	return s.underLockIf(ctx, true, func() error {
		folders, err := s.Folders.List(ctx)
		if err != nil {
			return err
		}
		return change(domain.NewTree(folders))
	})
}

// requireInTree refuses a parent folder missing from the tree as one the caller may not see.
func (s *Service) requireInTree(tree domain.Tree, parent domain.Ref, permission string) error {
	if _, exists := tree[parent.ID]; parent.Type == domain.TypeFolder && !exists {
		return denied(permission, parent)
	}
	return nil
}

// visible returns the folders the caller may get, ordered by display name.
func (s *Service) visible(ctx context.Context, caller auth.Principal, folders []domain.Folder) ([]domain.Folder, error) {
	kept := []domain.Folder{}
	for _, folder := range folders {
		err := s.Authorizer.RequireOn(ctx, caller, folder.Ref(), iam.PermFoldersGet)
		if apierror.Is(err, apierror.PermissionDenied) {
			continue
		}
		if err != nil {
			return nil, err
		}
		kept = append(kept, folder)
	}
	slices.SortFunc(kept, func(a, b domain.Folder) int {
		return strings.Compare(a.DisplayName+"\x00"+a.ID, b.DisplayName+"\x00"+b.ID)
	})
	return kept, nil
}
