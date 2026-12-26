// Package iam holds the IAM use cases: authorization, service accounts, keys, roles and policies.
package iam

import (
	"context"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

// PolicyStore persists IAM policies: one per project, one per folder and the organization's.
type PolicyStore interface {
	// Get returns the policy of a project, or NOT_FOUND when the project has none.
	Get(ctx context.Context, projectID string) (domain.Policy, error)
	// Set replaces the policy of a project; a stale etag yields ABORTED.
	Set(ctx context.Context, projectID string, policy domain.Policy) (domain.Policy, error)
	// GetOrganization returns the policy of the organization, empty when none exists. It is
	// the policy that grants the platform administrators their rights.
	GetOrganization(ctx context.Context) (domain.Policy, error)
	// SetOrganization replaces the policy of the organization, creating it when none exists; a
	// stale etag yields ABORTED.
	SetOrganization(ctx context.Context, policy domain.Policy) (domain.Policy, error)
	// GetDeclared returns the organization policy with the federated administrators the
	// bootstrap last declared.
	GetDeclared(ctx context.Context) (DeclaredPolicy, error)
	// SetDeclared replaces the organization policy and the declared administrators in one
	// write; a stale etag yields ABORTED.
	SetDeclared(ctx context.Context, declared DeclaredPolicy) (domain.Policy, error)
	// GetFolder returns the policy of a folder, or NOT_FOUND when the folder has none.
	GetFolder(ctx context.Context, folderID string) (domain.Policy, error)
	// SetFolder replaces the policy of a folder; a stale etag yields ABORTED.
	SetFolder(ctx context.Context, folderID string, policy domain.Policy) (domain.Policy, error)
	// ListFolders returns the policies of every folder, by folder id.
	ListFolders(ctx context.Context) (map[string]domain.Policy, error)
}

// DeclaredPolicy is the organization policy together with the federated administrators the
// bootstrap bound the last time it ran. Recorded is false on an installation where it never
// recorded them, one upgraded from a version that did not.
type DeclaredPolicy struct {
	Policy   domain.Policy
	Declared []string
	Recorded bool
}

// Hierarchy tells where a resource sits in the resource hierarchy.
type Hierarchy interface {
	// Ancestors returns the folders above a project or folder, nearest first; none for a
	// resource directly under the organization or that does not exist.
	Ancestors(ctx context.Context, resource resourcemanager.Ref) ([]resourcemanager.Ref, error)
}

// Authorizer decides whether a caller holds a permission on a resource: it does when a binding
// of the resource's own policy, or of the policy of any of its ancestors, grants it.
type Authorizer struct {
	Policies  PolicyStore
	Hierarchy Hierarchy
}

// Require fails with PERMISSION_DENIED unless the caller holds the permission on the project.
// An empty project id checks the organization.
func (a *Authorizer) Require(ctx context.Context, caller auth.Principal, projectID, permission string) error {
	return a.RequireOn(ctx, caller, projectRef(projectID), permission)
}

// Granted returns the permissions among those submitted that the caller holds on the project.
func (a *Authorizer) Granted(ctx context.Context, caller auth.Principal, projectID string, permissions []string) ([]string, error) {
	return a.GrantedOn(ctx, caller, projectRef(projectID), permissions)
}

// RequireOn fails with PERMISSION_DENIED unless the caller holds the permission on the project,
// folder or organization.
func (a *Authorizer) RequireOn(ctx context.Context, caller auth.Principal, resource resourcemanager.Ref, permission string) error {
	policies, err := a.policiesFor(ctx, resource)
	if err != nil {
		return err
	}
	if !domain.Allowed(caller.Identity(), permission, policies...) {
		return apierror.New(apierror.PermissionDenied, "permission %q denied on %s", permission, resourceLabel(resource))
	}
	return nil
}

// GrantedOn returns the permissions among those submitted that the caller holds on the
// project, folder or organization.
func (a *Authorizer) GrantedOn(ctx context.Context, caller auth.Principal, resource resourcemanager.Ref, permissions []string) ([]string, error) {
	policies, err := a.policiesFor(ctx, resource)
	if err != nil {
		return nil, err
	}
	return domain.Granted(caller.Identity(), permissions, policies...), nil
}

func projectRef(projectID string) resourcemanager.Ref {
	if projectID == "" {
		return resourcemanager.Ref{Type: resourcemanager.TypeOrganization}
	}
	return resourcemanager.ProjectRef(projectID)
}

// policiesFor returns the policies that decide on a resource: the organization's, then those of
// the folders above it from the top down, then its own.
func (a *Authorizer) policiesFor(ctx context.Context, resource resourcemanager.Ref) ([]domain.Policy, error) {
	organization, err := a.Policies.GetOrganization(ctx)
	if err != nil || resource.Type == resourcemanager.TypeOrganization {
		return []domain.Policy{organization}, err
	}
	ancestors, err := a.Hierarchy.Ancestors(ctx, resource)
	if err != nil {
		return nil, err
	}
	policies := []domain.Policy{organization}
	if len(ancestors) > 0 || resource.Type == resourcemanager.TypeFolder {
		folderPolicies, err := a.Policies.ListFolders(ctx)
		if err != nil {
			return nil, err
		}
		for i := len(ancestors) - 1; i >= 0; i-- {
			policies = append(policies, folderPolicies[ancestors[i].ID])
		}
		if resource.Type == resourcemanager.TypeFolder {
			return append(policies, folderPolicies[resource.ID]), nil
		}
	}
	project, err := a.Policies.Get(ctx, resource.ID)
	if apierror.Is(err, apierror.NotFound) {
		return policies, nil
	}
	if err != nil {
		return nil, err
	}
	return append(policies, project), nil
}

func resourceLabel(resource resourcemanager.Ref) string {
	switch resource.Type {
	case resourcemanager.TypeOrganization:
		return "the organization"
	case resourcemanager.TypeFolder:
		return "folder " + resource.ID
	}
	return "project " + resource.ID
}
