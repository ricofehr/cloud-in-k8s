package computev1

import (
	"net/http"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const (
	addressExternal = "EXTERNAL"
	ipVersion4      = "IPV4"
)

type address struct {
	Kind              string            `json:"kind"`
	ID                string            `json:"id"`
	CreationTimestamp string            `json:"creationTimestamp"`
	Name              string            `json:"name"`
	Description       string            `json:"description,omitempty"`
	Address           string            `json:"address,omitempty"`
	AddressType       string            `json:"addressType"`
	IPVersion         string            `json:"ipVersion"`
	NetworkTier       string            `json:"networkTier"`
	Status            string            `json:"status"`
	Region            string            `json:"region"`
	Users             []string          `json:"users,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	LabelFingerprint  string            `json:"labelFingerprint"`
	SelfLink          string            `json:"selfLink"`
}

func (h *Handler) renderAddress(a domain.Address) address {
	at := scope{project: a.ProjectID, region: a.Region}
	rendered := address{
		Kind: "compute#address", ID: formatID(a.ID), CreationTimestamp: formatTime(a.CreationTime), Name: a.Name,
		Description: a.Description, Address: a.IP, AddressType: addressExternal, IPVersion: ipVersion4,
		NetworkTier: a.NetworkTier, Status: a.Status(), Region: h.regionURL(a.ProjectID, a.Region), Labels: a.Labels,
		LabelFingerprint: domain.LabelFingerprint(a.Labels), SelfLink: h.resourceURL(at, domain.Addresses, a.Name),
	}
	for _, user := range a.Users {
		zone, name := domain.SplitObjectKey(user)
		rendered.Users = append(rendered.Users, h.resourceURL(scope{project: a.ProjectID, zone: zone}, domain.Instances, name))
	}
	return rendered
}

func (h *Handler) matchAddresses(method string, at scope, rest []string) endpoint {
	switch {
	case len(rest) == 0 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.ListAddresses(r.Context(), httpapi.Caller(r), at.project, at.region)
			if err != nil {
				return nil, err
			}
			return page(h, r, "compute#addressList", h.collectionURL(at, domain.Addresses), found, h.renderAddress)
		}
	case len(rest) == 0 && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.insertAddress(w, r, at) }
	case len(rest) == 1 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.GetAddress(r.Context(), httpapi.Caller(r), at.project, at.region, rest[0])
			if err != nil {
				return nil, err
			}
			return h.renderAddress(found), nil
		}
	case len(rest) == 1 && method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			ref, err := h.Compute.DeleteAddress(r.Context(), httpapi.Caller(r), at.project, at.region, rest[0])
			return h.started(r, at, ref, err)
		}
	case len(rest) == 2 && method == http.MethodPost && rest[1] == "setLabels":
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.setAddressLabels(w, r, at, rest[0])
		}
	case len(rest) == 2 && method == http.MethodPost && rest[1] == "move":
		return unsupported("moving an address to another project")
	}
	return nil
}

func (h *Handler) insertAddress(w http.ResponseWriter, r *http.Request, at scope) (any, error) {
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	if err := body.accept("addressType", "addresses of type", addressExternal); err != nil {
		return nil, err
	}
	if err := body.accept("ipVersion", "addresses of IP version", ipVersion4); err != nil {
		return nil, err
	}
	if err := body.refuse(map[string]string{
		"address": "the promotion of an address in use to a static address, or an address chosen by the caller",
		"purpose": "addresses with a purpose", "subnetwork": "internal addresses", "network": "internal addresses",
		"prefixLength": "address ranges", "ipv6EndpointType": "IPv6",
	}); err != nil {
		return nil, err
	}
	created := domain.Address{Meta: domain.Meta{ProjectID: at.project}, Region: at.region}
	for name, target := range map[string]any{
		"name": &created.Name, "description": &created.Description, "networkTier": &created.NetworkTier, "labels": &created.Labels,
	} {
		if err := body.read(name, target); err != nil {
			return nil, err
		}
	}
	ref, err := h.Compute.InsertAddress(r.Context(), httpapi.Caller(r), created)
	return h.started(r, at, ref, err)
}

func (h *Handler) setAddressLabels(w http.ResponseWriter, r *http.Request, at scope, name string) (any, error) {
	var body struct {
		Labels           map[string]string `json:"labels"`
		LabelFingerprint string            `json:"labelFingerprint"`
	}
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	ref, err := h.Compute.SetAddressLabels(r.Context(), httpapi.Caller(r), at.project, at.region, name, body.Labels, body.LabelFingerprint)
	return h.started(r, at, ref, err)
}

func (h *Handler) aggregatedAddresses(r *http.Request, at scope) (any, error) {
	byRegion, err := h.Compute.AggregatedAddresses(r.Context(), httpapi.Caller(r), at.project)
	if err != nil {
		return nil, err
	}
	path := "/aggregated/" + string(domain.Addresses)
	response := aggregated[[]address]{
		Kind: "compute#addressAggregatedList", ID: "projects/" + at.project + path,
		Items: map[string]map[string][]address{}, SelfLink: h.projectURL(at.project) + path,
	}
	for region, found := range byRegion {
		scoped := map[string][]address{}
		for _, item := range found {
			scoped[string(domain.Addresses)] = append(scoped[string(domain.Addresses)], h.renderAddress(item))
		}
		response.Items[domain.ScopeRegions+"/"+region] = scoped
	}
	return response, nil
}
