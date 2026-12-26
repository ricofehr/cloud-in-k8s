package iam

import (
	"context"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

// policyPermissions are the permissions that read and replace the policy of a kind of node.
var policyPermissions = map[resourcemanager.RefType][2]string{
	resourcemanager.TypeOrganization: {domain.PermOrganizationsGetIAMPolicy, domain.PermOrganizationsSetIAMPolicy},
	resourcemanager.TypeFolder:       {domain.PermFoldersGetIAMPolicy, domain.PermFoldersSetIAMPolicy},
}

// GetPolicyOn returns the IAM policy of the organization or of a folder. The caller is expected
// to have checked that the node exists; a folder without a policy is answered as one the caller
// may not see.
func (s *Service) GetPolicyOn(ctx context.Context, caller auth.Principal, node resourcemanager.Ref) (domain.Policy, error) {
	if err := s.Authorizer.RequireOn(ctx, caller, node, policyPermissions[node.Type][0]); err != nil {
		return domain.Policy{}, err
	}
	if node.Type == resourcemanager.TypeOrganization {
		return s.Policies.GetOrganization(ctx)
	}
	policy, err := s.Policies.GetFolder(ctx, node.ID)
	return policy, hiddenIfMissing(err, node, policyPermissions[node.Type][0])
}

// SetPolicyOn replaces the IAM policy of the organization or of a folder.
func (s *Service) SetPolicyOn(ctx context.Context, caller auth.Principal, node resourcemanager.Ref, policy domain.Policy) (domain.Policy, error) {
	permission := policyPermissions[node.Type][1]
	if err := s.Authorizer.RequireOn(ctx, caller, node, permission); err != nil {
		return domain.Policy{}, err
	}
	if err := policy.Validate(); err != nil {
		return domain.Policy{}, err
	}
	var current domain.Policy
	var err error
	if node.Type == resourcemanager.TypeOrganization {
		current, err = s.Policies.GetOrganization(ctx)
	} else {
		current, err = s.Policies.GetFolder(ctx, node.ID)
	}
	if err != nil {
		return domain.Policy{}, hiddenIfMissing(err, node, permission)
	}
	if policy.MemberIDs, err = s.resolveMembers(ctx, policy, current); err != nil {
		return domain.Policy{}, err
	}
	if node.Type == resourcemanager.TypeOrganization {
		return s.Policies.SetOrganization(ctx, policy)
	}
	written, err := s.Policies.SetFolder(ctx, node.ID, policy)
	return written, hiddenIfMissing(err, node, permission)
}

// TestPermissionsOn returns the permissions among those submitted that the caller holds on the
// organization or a folder, inherited ones included.
func (s *Service) TestPermissionsOn(ctx context.Context, caller auth.Principal, node resourcemanager.Ref, permissions []string) ([]string, error) {
	return s.Authorizer.GrantedOn(ctx, caller, node, permissions)
}

// hiddenIfMissing answers a folder that does not exist as one the caller may not see, so that
// folder ids cannot be probed.
func hiddenIfMissing(err error, node resourcemanager.Ref, permission string) error {
	if apierror.Is(err, apierror.NotFound) {
		return apierror.New(apierror.PermissionDenied, "permission %q denied on %s", permission, resourceLabel(node))
	}
	return err
}
