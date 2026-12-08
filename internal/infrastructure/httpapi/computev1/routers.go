package computev1

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const (
	natAutoOnly          = "AUTO_ONLY"
	natAllSubnetworks    = "ALL_SUBNETWORKS_ALL_IP_RANGES"
	natListOfSubnetworks = "LIST_OF_SUBNETWORKS"
	natAllIPRanges       = "ALL_IP_RANGES"
	natPrimaryIPRange    = "PRIMARY_IP_RANGE"
	natTypePublic        = "PUBLIC"
)

type natSubnetwork struct {
	Name                string   `json:"name"`
	SourceIPRangesToNat []string `json:"sourceIpRangesToNat,omitempty"`
}

// natFields are the keys of a NAT the platform interprets; every other accepted key is kept
// as a setting and returned as written.
var natFields = []string{
	"name", "natIpAllocateOption", "sourceSubnetworkIpRangesToNat", "subnetworks", "natIps", "drainNatIps", "rules", "type",
}

// parseNAT reads one NAT configuration of a request body.
func parseNAT(body fields) (domain.NAT, error) {
	nat := domain.NAT{}
	var coverage string
	var listed []natSubnetwork
	var logConfig struct {
		Enable bool `json:"enable"`
	}
	for name, target := range map[string]any{
		"name": &nat.Name, "sourceSubnetworkIpRangesToNat": &coverage, "subnetworks": &listed, "logConfig": &logConfig,
	} {
		if err := body.read(name, target); err != nil {
			return domain.NAT{}, err
		}
	}
	if err := body.refuse(map[string]string{
		"natIps": "manually assigned NAT addresses", "drainNatIps": "manually assigned NAT addresses", "rules": "NAT rules",
	}); err != nil {
		return domain.NAT{}, err
	}
	if logConfig.Enable {
		return domain.NAT{}, httpapi.Unimplemented("NAT logging")
	}
	if err := body.accept("natIpAllocateOption", "NAT address allocation option", natAutoOnly); err != nil {
		return domain.NAT{}, err
	}
	if err := body.accept("type", "NAT type", natTypePublic); err != nil {
		return domain.NAT{}, err
	}
	switch coverage {
	case natAllSubnetworks:
		nat.AllSubnetworks = true
	case natListOfSubnetworks:
	default:
		return domain.NAT{}, httpapi.Unimplemented("NAT source ranges option " + coverage)
	}
	for _, subnetwork := range listed {
		// A subnetwork has a single range here: its primary range is all its ranges. Which of
		// the two the caller wrote is kept, to return it unchanged.
		switch {
		case len(subnetwork.SourceIPRangesToNat) == 0, slices.Equal(subnetwork.SourceIPRangesToNat, []string{natAllIPRanges}):
		case slices.Equal(subnetwork.SourceIPRangesToNat, []string{natPrimaryIPRange}):
			nat.PrimaryRangeOnly = append(nat.PrimaryRangeOnly, subnetwork.Name)
		default:
			return domain.NAT{}, httpapi.Unimplemented("NAT on the ranges " + strings.Join(subnetwork.SourceIPRangesToNat, ", ") + " of a subnetwork")
		}
		nat.Subnetworks = append(nat.Subnetworks, subnetwork.Name)
	}
	settings := fields{}
	for name, value := range body {
		settings[name] = value
	}
	for _, name := range natFields {
		delete(settings, name)
	}
	if len(settings) > 0 {
		// Marshalling a map of raw JSON values cannot fail, and orders the keys.
		raw, _ := json.Marshal(settings)
		nat.Settings = string(raw)
	}
	return nat, nil
}

// routerChange is what a request body states about a router.
type routerChange struct {
	body fields
	nats []domain.NAT
	bgp  string
}

func parseRouter(body fields) (routerChange, error) {
	change := routerChange{body: body}
	if err := body.refuse(map[string]string{
		"bgpPeers": "BGP peers", "interfaces": "router interfaces", "encryptedInterconnectRouter": "encrypted Interconnect",
		"md5AuthenticationKeys": "BGP peers",
	}); err != nil {
		return routerChange{}, err
	}
	var nats []fields
	if err := body.read("nats", &nats); err != nil {
		return routerChange{}, err
	}
	for _, natBody := range nats {
		nat, err := parseNAT(natBody)
		if err != nil {
			return routerChange{}, err
		}
		change.nats = append(change.nats, nat)
	}
	if raw, stated := body["bgp"]; stated && string(raw) != "null" {
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil || compact.Bytes()[0] != '{' {
			return routerChange{}, apierror.New(apierror.InvalidArgument, "field %q has an invalid value", "bgp")
		}
		change.bgp = compact.String()
	}
	return change, nil
}

// apply copies what the body states onto a router.
func (c routerChange) apply(router *domain.Router) {
	// The fields were decoded once already when the body was parsed.
	_ = c.body.read("description", &router.Description)
	_ = c.body.read("network", &router.Network)
	if _, stated := c.body["nats"]; stated {
		router.NATs = c.nats
	}
	if _, stated := c.body["bgp"]; stated {
		router.BGP = c.bgp
	}
}

func (h *Handler) renderNAT(router domain.Router, nat domain.NAT) fields {
	rendered := fields{}
	if nat.Settings != "" {
		// Settings were marshalled from a JSON object when the NAT was written.
		_ = json.Unmarshal([]byte(nat.Settings), &rendered)
	}
	coverage := natListOfSubnetworks
	if nat.AllSubnetworks {
		coverage = natAllSubnetworks
	}
	var listed []natSubnetwork
	for _, name := range nat.Subnetworks {
		at := scope{project: router.ProjectID, region: router.Region}
		ranges := natAllIPRanges
		if slices.Contains(nat.PrimaryRangeOnly, name) {
			ranges = natPrimaryIPRange
		}
		listed = append(listed, natSubnetwork{Name: h.resourceURL(at, domain.Subnetworks, name), SourceIPRangesToNat: []string{ranges}})
	}
	for name, value := range map[string]any{
		"name": nat.Name, "natIpAllocateOption": natAutoOnly, "sourceSubnetworkIpRangesToNat": coverage, "type": natTypePublic,
	} {
		rendered[name], _ = json.Marshal(value)
	}
	if len(listed) > 0 {
		rendered["subnetworks"], _ = json.Marshal(listed)
	}
	return rendered
}

type router struct {
	Kind              string          `json:"kind"`
	ID                string          `json:"id"`
	CreationTimestamp string          `json:"creationTimestamp,omitempty"`
	Name              string          `json:"name"`
	Description       string          `json:"description,omitempty"`
	Region            string          `json:"region"`
	Network           string          `json:"network"`
	BGP               json.RawMessage `json:"bgp,omitempty"`
	NATs              []fields        `json:"nats,omitempty"`
	SelfLink          string          `json:"selfLink"`
}

func (h *Handler) renderRouter(r domain.Router) router {
	at := scope{project: r.ProjectID, region: r.Region}
	rendered := router{
		Kind: "compute#router", ID: formatID(r.ID), CreationTimestamp: formatTime(r.CreationTime), Name: r.Name,
		Description: r.Description, Region: h.regionURL(r.ProjectID, r.Region),
		Network:  h.resourceURL(scope{project: r.ProjectID}, domain.Networks, r.Network),
		SelfLink: h.resourceURL(at, domain.Routers, r.Name),
	}
	if r.BGP != "" {
		rendered.BGP = json.RawMessage(r.BGP)
	}
	for _, nat := range r.NATs {
		rendered.NATs = append(rendered.NATs, h.renderNAT(r, nat))
	}
	return rendered
}

type natStatus struct {
	Name                string   `json:"name"`
	AutoAllocatedNatIPs []string `json:"autoAllocatedNatIps,omitempty"`
}

type routerStatus struct {
	Network   string      `json:"network"`
	NATStatus []natStatus `json:"natStatus,omitempty"`
}

type routerStatusResponse struct {
	Kind   string       `json:"kind"`
	Result routerStatus `json:"result"`
}

func (h *Handler) renderRouterStatus(r domain.Router) routerStatusResponse {
	status := routerStatus{Network: h.resourceURL(scope{project: r.ProjectID}, domain.Networks, r.Network)}
	for _, nat := range r.NATs {
		entry := natStatus{Name: nat.Name}
		if r.NATAddress != "" {
			entry.AutoAllocatedNatIPs = []string{r.NATAddress}
		}
		status.NATStatus = append(status.NATStatus, entry)
	}
	return routerStatusResponse{Kind: "compute#routerStatusResponse", Result: status}
}

func (h *Handler) matchRouters(method string, at scope, rest []string) endpoint {
	switch {
	case len(rest) == 0 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			routers, err := h.Compute.ListRouters(r.Context(), httpapi.Caller(r), at.project, at.region)
			if err != nil {
				return nil, err
			}
			return page(h, r, "compute#routerList", h.collectionURL(at, domain.Routers), routers, h.renderRouter)
		}
	case len(rest) == 0 && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.insertRouter(w, r, at) }
	case len(rest) == 2 && rest[1] == "getRouterStatus" && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.GetRouter(r.Context(), httpapi.Caller(r), at.project, at.region, rest[0])
			if err != nil {
				return nil, err
			}
			return h.renderRouterStatus(found), nil
		}
	case len(rest) != 1:
		return nil
	case method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.GetRouter(r.Context(), httpapi.Caller(r), at.project, at.region, rest[0])
			if err != nil {
				return nil, err
			}
			return h.renderRouter(found), nil
		}
	case method == http.MethodPatch:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.changeRouter(w, r, at, rest[0], false)
		}
	case method == http.MethodPut:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.changeRouter(w, r, at, rest[0], true)
		}
	case method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			ref, err := h.Compute.DeleteRouter(r.Context(), httpapi.Caller(r), at.project, at.region, rest[0])
			return h.started(r, at, ref, err)
		}
	}
	return nil
}

func (h *Handler) insertRouter(w http.ResponseWriter, r *http.Request, at scope) (any, error) {
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	change, err := parseRouter(body)
	if err != nil {
		return nil, err
	}
	created := domain.Router{Meta: domain.Meta{ProjectID: at.project}, Region: at.region}
	if err := body.read("name", &created.Name); err != nil {
		return nil, err
	}
	change.apply(&created)
	ref, err := h.Compute.InsertRouter(r.Context(), httpapi.Caller(r), created)
	return h.started(r, at, ref, err)
}

// changeRouter serves patch, which rewrites the fields the body states, and update, which
// replaces the router: fields the body leaves out are emptied.
func (h *Handler) changeRouter(w http.ResponseWriter, r *http.Request, at scope, name string, replace bool) (any, error) {
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	change, err := parseRouter(body)
	if err != nil {
		return nil, err
	}
	ref, err := h.Compute.ChangeRouter(r.Context(), httpapi.Caller(r), at.project, at.region, name, func(router *domain.Router) {
		if replace {
			router.Description, router.BGP, router.NATs = "", "", nil
		}
		change.apply(router)
	})
	return h.started(r, at, ref, err)
}
