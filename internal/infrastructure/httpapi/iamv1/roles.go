package iamv1

import (
	"net/http"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

type role struct {
	Name                string   `json:"name"`
	Title               string   `json:"title"`
	Description         string   `json:"description"`
	IncludedPermissions []string `json:"includedPermissions,omitempty"`
	Stage               string   `json:"stage"`
}

func renderRole(r domain.Role, withPermissions bool) role {
	rendered := role{Name: r.Name, Title: r.Title, Description: r.Description, Stage: "GA"}
	if withPermissions {
		rendered.IncludedPermissions = r.Permissions
	}
	return rendered
}

// listRoles serves the predefined role catalogue; any authenticated caller may read it.
func (h *Handler) listRoles(_ http.ResponseWriter, r *http.Request) (any, error) {
	page, next, err := httpapi.Paginate(domain.Roles(), r.URL.Query())
	if err != nil {
		return nil, err
	}
	response := struct {
		Roles         []role `json:"roles"`
		NextPageToken string `json:"nextPageToken,omitempty"`
	}{NextPageToken: next}
	full := r.URL.Query().Get("view") == "FULL"
	for _, catalogued := range page {
		response.Roles = append(response.Roles, renderRole(catalogued, full))
	}
	return response, nil
}

func getRole(name string) (any, error) {
	catalogued, known := domain.LookupRole(name)
	if !known {
		return nil, apierror.New(apierror.NotFound, "role %q not found", name)
	}
	return renderRole(catalogued, true), nil
}
