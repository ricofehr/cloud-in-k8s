package crmv1

import (
	"net/http"
	"time"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const organizationStateActive = "ACTIVE"

type organization struct {
	Name           string            `json:"name"`
	DisplayName    string            `json:"displayName"`
	Owner          organizationOwner `json:"owner"`
	CreationTime   string            `json:"creationTime,omitempty"`
	LifecycleState string            `json:"lifecycleState"`
}

// organizationOwner names the directory customer of an organization; the platform has none.
type organizationOwner struct {
	DirectoryCustomerID string `json:"directoryCustomerId"`
}

func renderOrganization(o domain.Organization) organization {
	rendered := organization{
		Name: domain.OrganizationRef(o.ID).String(), DisplayName: o.DisplayName, LifecycleState: organizationStateActive,
	}
	if !o.CreateTime.IsZero() {
		rendered.CreationTime = o.CreateTime.UTC().Format(time.RFC3339)
	}
	return rendered
}

func (h *Handler) matchOrganization(method, organizationID, verb string) endpoint {
	switch {
	case verb == "" && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Projects.GetOrganization(r.Context(), httpapi.Caller(r), organizationID)
			return renderOrganization(found), err
		}
	case method != http.MethodPost:
		return nil
	case verb == "getIamPolicy":
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			policy, err := h.Projects.GetOrganizationPolicy(r.Context(), httpapi.Caller(r), organizationID)
			return httpapi.PolicyFromDomain(policy), err
		}
	case verb == "setIamPolicy":
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			submitted, err := decodePolicy(w, r)
			if err != nil {
				return nil, err
			}
			stored, err := h.Projects.SetOrganizationPolicy(r.Context(), httpapi.Caller(r), organizationID, submitted)
			return httpapi.PolicyFromDomain(stored), err
		}
	case verb == "testIamPermissions":
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			permissions, err := decodePermissions(w, r)
			if err != nil {
				return nil, err
			}
			granted, err := h.Projects.TestOrganizationPermissions(r.Context(), httpapi.Caller(r), organizationID, permissions)
			return permissionsBody{granted}, err
		}
	}
	return nil
}

func (h *Handler) searchOrganizations(w http.ResponseWriter, r *http.Request) (any, error) {
	var request struct {
		Filter    string `json:"filter"`
		PageSize  int    `json:"pageSize"`
		PageToken string `json:"pageToken"`
	}
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return nil, err
	}
	found, err := h.Projects.SearchOrganizations(r.Context(), httpapi.Caller(r), request.Filter)
	if err != nil {
		return nil, err
	}
	response := struct {
		Organizations []organization `json:"organizations,omitempty"`
	}{}
	for _, listed := range found {
		response.Organizations = append(response.Organizations, renderOrganization(listed))
	}
	return response, nil
}

type ancestor struct {
	ResourceID *resourceID `json:"resourceId"`
}

func (h *Handler) getAncestry(r *http.Request, projectID string) (any, error) {
	ancestry, err := h.Projects.GetAncestry(r.Context(), httpapi.Caller(r), projectID)
	if err != nil {
		return nil, err
	}
	response := struct {
		Ancestor []ancestor `json:"ancestor"`
	}{}
	for _, node := range ancestry {
		response.Ancestor = append(response.Ancestor, ancestor{ResourceID: renderResourceID(node)})
	}
	return response, nil
}
