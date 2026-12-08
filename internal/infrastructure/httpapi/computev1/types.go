package computev1

import (
	"fmt"
	"net/http"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

// Collections of the read-only zonal catalogues, as they appear in Compute paths.
const (
	machineTypes = "machineTypes"
	diskTypes    = "diskTypes"
	// maxDisksPerInstance is what the API reports as the number of disks an instance takes.
	maxDisksPerInstance = 16
)

type machineType struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	GuestCPUs   int    `json:"guestCpus"`
	MemoryMB    int    `json:"memoryMb"`
	IsSharedCPU bool   `json:"isSharedCpu"`
	MaxDisks    int    `json:"maximumPersistentDisks"`
	MaxDisksGB  string `json:"maximumPersistentDisksSizeGb"`
	// Zone is the name of the zone, not a link: that is how Compute returns it here.
	Zone     string `json:"zone"`
	SelfLink string `json:"selfLink"`
}

type diskType struct {
	Kind              string `json:"kind"`
	ID                string `json:"id"`
	Name              string `json:"name"`
	Description       string `json:"description"`
	ValidDiskSize     string `json:"validDiskSize"`
	DefaultDiskSizeGB string `json:"defaultDiskSizeGb"`
	Zone              string `json:"zone"`
	SelfLink          string `json:"selfLink"`
}

func (h *Handler) typeURL(project, zone, collection, name string) string {
	return h.zoneURL(project, zone) + "/" + collection + "/" + name
}

func (h *Handler) renderMachineType(at scope, m domain.MachineType) machineType {
	maxDiskGB := h.Compute.Topology.Catalog.EffectiveMaxDiskSizeGB()
	return machineType{
		Kind: "compute#machineType", ID: stableID(machineTypes + "/" + m.Name), Name: m.Name, Description: m.Description,
		GuestCPUs: m.CPUs, MemoryMB: m.MemoryMB, IsSharedCPU: m.SharedCPU,
		MaxDisks: maxDisksPerInstance, MaxDisksGB: formatInt(maxDisksPerInstance * maxDiskGB),
		Zone: at.zone, SelfLink: h.typeURL(at.project, at.zone, machineTypes, m.Name),
	}
}

func (h *Handler) renderDiskType(at scope, d domain.DiskType) diskType {
	return diskType{
		Kind: "compute#diskType", ID: stableID(diskTypes + "/" + d.Name), Name: d.Name, Description: d.Description,
		ValidDiskSize:     fmt.Sprintf("1GB-%dGB", h.Compute.Topology.Catalog.EffectiveMaxDiskSizeGB()),
		DefaultDiskSizeGB: formatInt(domain.DefaultDiskSizeGB),
		Zone:              h.zoneURL(at.project, at.zone), SelfLink: h.typeURL(at.project, at.zone, diskTypes, d.Name),
	}
}

func (h *Handler) matchMachineTypes(method string, at scope, rest []string) endpoint {
	switch {
	case method != http.MethodGet || len(rest) > 1:
		return nil
	case len(rest) == 0:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.ListMachineTypes(r.Context(), httpapi.Caller(r), at.project, at.zone)
			if err != nil {
				return nil, err
			}
			render := func(item domain.MachineType) machineType { return h.renderMachineType(at, item) }
			return page(h, r, "compute#machineTypeList", h.zoneURL(at.project, at.zone)+"/"+machineTypes, found, render)
		}
	}
	return func(_ http.ResponseWriter, r *http.Request) (any, error) {
		found, err := h.Compute.GetMachineType(r.Context(), httpapi.Caller(r), at.project, at.zone, rest[0])
		if err != nil {
			return nil, err
		}
		return h.renderMachineType(at, found), nil
	}
}

func (h *Handler) matchDiskTypes(method string, at scope, rest []string) endpoint {
	switch {
	case method != http.MethodGet || len(rest) > 1:
		return nil
	case len(rest) == 0:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.ListDiskTypes(r.Context(), httpapi.Caller(r), at.project, at.zone)
			if err != nil {
				return nil, err
			}
			render := func(item domain.DiskType) diskType { return h.renderDiskType(at, item) }
			return page(h, r, "compute#diskTypeList", h.zoneURL(at.project, at.zone)+"/"+diskTypes, found, render)
		}
	}
	return func(_ http.ResponseWriter, r *http.Request) (any, error) {
		found, err := h.Compute.GetDiskType(r.Context(), httpapi.Caller(r), at.project, at.zone, rest[0])
		if err != nil {
			return nil, err
		}
		return h.renderDiskType(at, found), nil
	}
}

// aggregated is the envelope of a Compute aggregated list: per scope, an object holding the
// resources under the name of their collection.
type aggregated[T any] struct {
	Kind     string                  `json:"kind"`
	ID       string                  `json:"id"`
	Items    map[string]map[string]T `json:"items"`
	SelfLink string                  `json:"selfLink"`
}

// aggregateByZone renders an aggregated list of a zonal collection: every zone of the
// installation appears, with what render returns for it.
func aggregateByZone[T any](h *Handler, at scope, kind, collection string, render func(zone string) []T) aggregated[[]T] {
	path := "/aggregated/" + collection
	response := aggregated[[]T]{
		Kind: kind, ID: "projects/" + at.project + path, Items: map[string]map[string][]T{}, SelfLink: h.projectURL(at.project) + path,
	}
	for _, zone := range h.Compute.Topology.Zones() {
		scoped := map[string][]T{}
		if items := render(zone.Name); len(items) > 0 {
			scoped[collection] = items
		}
		response.Items[domain.ScopeZones+"/"+zone.Name] = scoped
	}
	return response
}

func (h *Handler) aggregatedMachineTypes(r *http.Request, at scope) (any, error) {
	found, err := h.Compute.ListMachineTypes(r.Context(), httpapi.Caller(r), at.project, "")
	if err != nil {
		return nil, err
	}
	return aggregateByZone(h, at, "compute#machineTypeAggregatedList", machineTypes, func(zone string) []machineType {
		rendered := make([]machineType, 0, len(found))
		for _, item := range found {
			rendered = append(rendered, h.renderMachineType(scope{project: at.project, zone: zone}, item))
		}
		return rendered
	}), nil
}

func (h *Handler) aggregatedDiskTypes(r *http.Request, at scope) (any, error) {
	found, err := h.Compute.ListDiskTypes(r.Context(), httpapi.Caller(r), at.project, "")
	if err != nil {
		return nil, err
	}
	return aggregateByZone(h, at, "compute#diskTypeAggregatedList", diskTypes, func(zone string) []diskType {
		rendered := make([]diskType, 0, len(found))
		for _, item := range found {
			rendered = append(rendered, h.renderDiskType(scope{project: at.project, zone: zone}, item))
		}
		return rendered
	}), nil
}
