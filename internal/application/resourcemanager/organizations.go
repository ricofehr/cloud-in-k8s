package resourcemanager

import (
	"context"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

// GetOrganization returns the organization of the installation. Any other id is answered as an
// organization the caller may not see.
func (s *Service) GetOrganization(ctx context.Context, caller auth.Principal, organizationID string) (domain.Organization, error) {
	if err := s.requireOnNode(ctx, caller, domain.OrganizationRef(organizationID), iam.PermOrganizationsGet); err != nil {
		return domain.Organization{}, err
	}
	return s.organization(), nil
}

// SearchOrganizations returns the organization when the caller may get it and the query does
// not rule it out: an empty query, or one whose terms all name its display name or its id. A
// query naming a domain, another display name or anything else matches nothing.
func (s *Service) SearchOrganizations(ctx context.Context, caller auth.Principal, query string) ([]domain.Organization, error) {
	err := s.Authorizer.RequireOn(ctx, caller, s.organizationRef(), iam.PermOrganizationsGet)
	if apierror.Is(err, apierror.PermissionDenied) || (err == nil && !s.organizationMatches(query)) {
		return []domain.Organization{}, nil
	}
	if err != nil {
		return nil, err
	}
	return []domain.Organization{s.organization()}, nil
}

func (s *Service) organization() domain.Organization {
	organization := s.Organization
	if organization.DisplayName == "" {
		organization.DisplayName = organization.ID
	}
	return organization
}

func (s *Service) organizationMatches(query string) bool {
	organization := s.organization()
	for _, term := range domain.QueryTerms(query) {
		if strings.EqualFold(term, "AND") {
			continue
		}
		field, value, found := strings.Cut(term, ":")
		if !found {
			field, value, _ = strings.Cut(term, "=")
		}
		value = strings.Trim(value, `"'`)
		switch strings.ToLower(field) {
		case "displayname":
			if value != organization.DisplayName {
				return false
			}
		case "id", "name":
			if value != organization.ID && value != s.organizationRef().String() {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// GetOrganizationPolicy returns the IAM policy of the organization.
func (s *Service) GetOrganizationPolicy(ctx context.Context, caller auth.Principal, organizationID string) (iam.Policy, error) {
	node, err := s.knownOrganization(organizationID, iam.PermOrganizationsGetIAMPolicy)
	if err != nil {
		return iam.Policy{}, err
	}
	return s.Policies.GetPolicyOn(ctx, caller, node)
}

// SetOrganizationPolicy replaces the IAM policy of the organization.
func (s *Service) SetOrganizationPolicy(ctx context.Context, caller auth.Principal, organizationID string, policy iam.Policy) (iam.Policy, error) {
	node, err := s.knownOrganization(organizationID, iam.PermOrganizationsSetIAMPolicy)
	if err != nil {
		return iam.Policy{}, err
	}
	return s.Policies.SetPolicyOn(ctx, caller, node, policy)
}

// TestOrganizationPermissions returns the permissions among those submitted that the caller
// holds on the organization; none on another organization.
func (s *Service) TestOrganizationPermissions(ctx context.Context, caller auth.Principal, organizationID string, permissions []string) ([]string, error) {
	if organizationID != s.Organization.ID {
		return []string{}, nil
	}
	return s.Policies.TestPermissionsOn(ctx, caller, s.organizationRef(), permissions)
}

func (s *Service) knownOrganization(organizationID, permission string) (domain.Ref, error) {
	node := domain.OrganizationRef(organizationID)
	if organizationID != s.Organization.ID {
		return domain.Ref{}, denied(permission, node)
	}
	return node, nil
}
