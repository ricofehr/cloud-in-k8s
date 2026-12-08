package computev1

import (
	"net/http"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const statusUp = "UP"

type region struct {
	Kind        string   `json:"kind"`
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Status      string   `json:"status"`
	Zones       []string `json:"zones"`
	SelfLink    string   `json:"selfLink"`
}

type zone struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Status      string `json:"status"`
	Region      string `json:"region"`
	SelfLink    string `json:"selfLink"`
}

func (h *Handler) zoneURL(project, name string) string {
	return h.projectURL(project) + "/zones/" + name
}

func (h *Handler) renderRegion(project string, r domain.Region) region {
	rendered := region{
		Kind: "compute#region", ID: stableID("regions/" + r.Name), Name: r.Name, Description: r.Name,
		Status: statusUp, SelfLink: h.regionURL(project, r.Name),
	}
	for _, name := range r.Zones {
		rendered.Zones = append(rendered.Zones, h.zoneURL(project, name))
	}
	return rendered
}

func (h *Handler) renderZone(project string, z domain.Zone) zone {
	return zone{
		Kind: "compute#zone", ID: stableID("zones/" + z.Name), Name: z.Name, Description: z.Name,
		Status: statusUp, Region: h.regionURL(project, z.Region), SelfLink: h.zoneURL(project, z.Name),
	}
}

func (h *Handler) matchRegions(method string, at scope, rest []string) endpoint {
	if method != http.MethodGet {
		return nil
	}
	if len(rest) == 0 {
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			regions, err := h.Compute.ListRegions(r.Context(), httpapi.Caller(r), at.project)
			if err != nil {
				return nil, err
			}
			render := func(item domain.Region) region { return h.renderRegion(at.project, item) }
			return page(h, r, "compute#regionList", h.projectURL(at.project)+"/regions", regions, render)
		}
	}
	return func(_ http.ResponseWriter, r *http.Request) (any, error) {
		found, err := h.Compute.GetRegion(r.Context(), httpapi.Caller(r), at.project, rest[0])
		return h.renderRegion(at.project, found), err
	}
}

func (h *Handler) matchZones(method string, at scope, rest []string) endpoint {
	switch {
	case method != http.MethodGet || len(rest) > 1:
		return nil
	case len(rest) == 0:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			zones, err := h.Compute.ListZones(r.Context(), httpapi.Caller(r), at.project)
			if err != nil {
				return nil, err
			}
			render := func(item domain.Zone) zone { return h.renderZone(at.project, item) }
			return page(h, r, "compute#zoneList", h.projectURL(at.project)+"/zones", zones, render)
		}
	}
	return func(_ http.ResponseWriter, r *http.Request) (any, error) {
		found, err := h.Compute.GetZone(r.Context(), httpapi.Caller(r), at.project, rest[0])
		return h.renderZone(at.project, found), err
	}
}

// computeProject is what Compute keeps about a project. The platform keeps nothing there:
// the project has no metadata common to its instances, no shared VPC and no usage to report.
type computeProject struct {
	Kind                   string           `json:"kind"`
	ID                     string           `json:"id"`
	Name                   string           `json:"name"`
	CommonInstanceMetadata instanceMetadata `json:"commonInstanceMetadata"`
	XPNProjectStatus       string           `json:"xpnProjectStatus"`
	DefaultNetworkTier     string           `json:"defaultNetworkTier"`
	SelfLink               string           `json:"selfLink"`
}

// matchProject routes a call on the project itself, which gcloud reads before it creates an
// instance.
func (h *Handler) matchProject(method, project string) endpoint {
	switch method {
	case http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			if err := h.Compute.CheckProjectRead(r.Context(), httpapi.Caller(r), project); err != nil {
				return nil, err
			}
			return computeProject{
				Kind: "compute#project", ID: stableID("projects/" + project), Name: project,
				CommonInstanceMetadata: instanceMetadata{Kind: "compute#metadata", Fingerprint: domain.MetadataFingerprint(nil)},
				XPNProjectStatus:       "UNSPECIFIED_XPN_PROJECT_STATUS", DefaultNetworkTier: "PREMIUM",
				SelfLink: h.projectURL(project),
			}, nil
		}
	}
	return nil
}
