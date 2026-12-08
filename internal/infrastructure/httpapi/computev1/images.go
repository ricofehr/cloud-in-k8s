package computev1

import (
	"net/http"

	"github.com/ricofehr/cloud-in-k8s/internal/application/compute"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const imageSourceRaw = "RAW"

type image struct {
	Kind         string `json:"kind"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	Family       string `json:"family,omitempty"`
	Architecture string `json:"architecture"`
	SourceType   string `json:"sourceType"`
	Status       string `json:"status"`
	DiskSizeGB   string `json:"diskSizeGb"`
	SelfLink     string `json:"selfLink"`
}

func (h *Handler) imageURL(project, name string) string {
	return h.resourceURL(scope{project: project}, domain.Images, name)
}

func (h *Handler) renderImage(i compute.Image) image {
	return image{
		Kind: "compute#image", ID: formatID(i.ID()), Name: i.Name, Description: i.Description, Family: i.Family,
		Architecture: i.Architecture, SourceType: imageSourceRaw, Status: i.Status,
		DiskSizeGB: formatInt(i.SizeGB), SelfLink: h.imageURL(i.Project, i.Name),
	}
}

func (h *Handler) matchImages(method string, at scope, rest []string) endpoint {
	switch {
	case len(rest) == 0 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			images, err := h.Compute.ListImages(r.Context(), httpapi.Caller(r), at.project)
			if err != nil {
				return nil, err
			}
			return page(h, r, "compute#imageList", h.collectionURL(at, domain.Images), images, h.renderImage)
		}
	case len(rest) == 1 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.GetImage(r.Context(), httpapi.Caller(r), at.project, rest[0])
			if err != nil {
				return nil, err
			}
			return h.renderImage(found), nil
		}
	case len(rest) == 2 && rest[0] == "family" && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.GetImageFromFamily(r.Context(), httpapi.Caller(r), at.project, rest[1])
			if err != nil {
				return nil, err
			}
			return h.renderImage(found), nil
		}
	case len(rest) <= 2 && method != http.MethodGet:
		// Insert, patch, delete, deprecate, setLabels: the catalogue is not the API's to change.
		return func(http.ResponseWriter, *http.Request) (any, error) { return nil, h.Compute.RefuseImageChange() }
	}
	return nil
}
