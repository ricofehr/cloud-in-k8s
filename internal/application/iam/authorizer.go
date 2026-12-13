// Package iam holds the IAM use cases: authorization, service accounts, keys, roles and policies.
package iam

import (
	"context"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
)

// PolicyStore persists IAM policies.
type PolicyStore interface {
	// Get returns the policy of a project, or NOT_FOUND when the project has none.
	Get(ctx context.Context, projectID string) (domain.Policy, error)
	// Set replaces the policy of a project; a stale etag yields ABORTED.
	Set(ctx context.Context, projectID string, policy domain.Policy) (domain.Policy, error)
	// GetAdmin returns the platform-wide administrator policy, empty when none exists.
	GetAdmin(ctx context.Context) (domain.Policy, error)
	// SetAdmin replaces the platform-wide administrator policy, creating it when none exists; a
	// stale etag yields ABORTED.
	SetAdmin(ctx context.Context, policy domain.Policy) (domain.Policy, error)
}

// Authorizer decides whether a caller holds a permission.
type Authorizer struct {
	Policies PolicyStore
}

// Require fails with PERMISSION_DENIED unless the caller holds the permission on the project.
// An empty project id checks the platform-wide policy only.
func (a *Authorizer) Require(ctx context.Context, caller auth.Principal, projectID, permission string) error {
	policies, err := a.policiesFor(ctx, projectID)
	if err != nil {
		return err
	}
	if !domain.Allowed(caller.Identity(), permission, policies...) {
		return apierror.New(apierror.PermissionDenied, "permission %q denied on %s", permission, resourceLabel(projectID))
	}
	return nil
}

// Granted returns the permissions among those submitted that the caller holds on the project.
func (a *Authorizer) Granted(ctx context.Context, caller auth.Principal, projectID string, permissions []string) ([]string, error) {
	policies, err := a.policiesFor(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return domain.Granted(caller.Identity(), permissions, policies...), nil
}

func (a *Authorizer) policiesFor(ctx context.Context, projectID string) ([]domain.Policy, error) {
	admin, err := a.Policies.GetAdmin(ctx)
	if err != nil {
		return nil, err
	}
	if projectID == "" {
		return []domain.Policy{admin}, nil
	}
	project, err := a.Policies.Get(ctx, projectID)
	if apierror.Is(err, apierror.NotFound) {
		return []domain.Policy{admin}, nil
	}
	if err != nil {
		return nil, err
	}
	return []domain.Policy{admin, project}, nil
}

func resourceLabel(projectID string) string {
	if projectID == "" {
		return "the platform"
	}
	return "project " + projectID
}
