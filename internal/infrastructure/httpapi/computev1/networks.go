package computev1

import (
	"net/http"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

// enforcementOrder is the only firewall policy enforcement order there is without firewall
// policies; clients state it and expect it back.
const enforcementOrder = "AFTER_CLASSIC_FIREWALL"

type routingConfig struct {
	RoutingMode string `json:"routingMode,omitempty"`
}

type network struct {
	Kind                  string        `json:"kind"`
	ID                    string        `json:"id"`
	CreationTimestamp     string        `json:"creationTimestamp,omitempty"`
	Name                  string        `json:"name"`
	Description           string        `json:"description,omitempty"`
	SelfLink              string        `json:"selfLink"`
	AutoCreateSubnetworks bool          `json:"autoCreateSubnetworks"`
	Subnetworks           []string      `json:"subnetworks,omitempty"`
	RoutingConfig         routingConfig `json:"routingConfig"`
	MTU                   int           `json:"mtu"`
	EnforcementOrder      string        `json:"networkFirewallPolicyEnforcementOrder"`
	Peerings              []peering     `json:"peerings,omitempty"`
}

// peering is the peering a Service Networking connection gives its network: subnet routes
// are exchanged, custom routes are not.
type peering struct {
	Name                 string `json:"name"`
	Network              string `json:"network"`
	State                string `json:"state"`
	StateDetails         string `json:"stateDetails"`
	AutoCreateRoutes     bool   `json:"autoCreateRoutes"`
	ExchangeSubnetRoutes bool   `json:"exchangeSubnetRoutes"`
	ExportCustomRoutes   bool   `json:"exportCustomRoutes"`
	ImportCustomRoutes   bool   `json:"importCustomRoutes"`
	StackType            string `json:"stackType"`
}

func (h *Handler) renderPeering(connection servicenetworking.Connection) peering {
	state, details := "INACTIVE", "Waiting for the producer network."
	if connection.Ready {
		state, details = "ACTIVE", "Connected."
	}
	return peering{
		Name: servicenetworking.PeeringName, Network: h.ExternalURL + "/" + ServiceName + "/" + apiVersion + "/" + connection.ProducerNetwork(),
		State: state, StateDetails: details, AutoCreateRoutes: true, ExchangeSubnetRoutes: true, StackType: "IPV4_ONLY",
	}
}

func (h *Handler) renderNetwork(n domain.Network, subnetworks []domain.Subnetwork, connections map[string]servicenetworking.Connection) network {
	at := scope{project: n.ProjectID}
	rendered := network{
		Kind: "compute#network", ID: formatID(n.ID), CreationTimestamp: formatTime(n.CreationTime), Name: n.Name,
		Description: n.Description, SelfLink: h.resourceURL(at, domain.Networks, n.Name),
		AutoCreateSubnetworks: n.AutoCreateSubnetworks, RoutingConfig: routingConfig{RoutingMode: n.RoutingMode},
		MTU: n.MTU, EnforcementOrder: enforcementOrder,
	}
	for _, subnetwork := range subnetworks {
		rendered.Subnetworks = append(rendered.Subnetworks,
			h.resourceURL(scope{project: n.ProjectID, region: subnetwork.Region}, domain.Subnetworks, subnetwork.Name))
	}
	if connection, connected := connections[n.Name]; connected {
		rendered.Peerings = []peering{h.renderPeering(connection)}
	}
	return rendered
}

func (h *Handler) matchNetworks(method string, at scope, rest []string) endpoint {
	switch {
	case len(rest) == 0 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.listNetworks(r, at) }
	case len(rest) == 0 && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.insertNetwork(w, r, at) }
	case len(rest) == 1 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.getNetwork(r, at, rest[0]) }
	case len(rest) == 1 && method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			ref, err := h.Compute.DeleteNetwork(r.Context(), httpapi.Caller(r), at.project, rest[0])
			return h.started(r, at, ref, err)
		}
	case len(rest) == 1 && method == http.MethodPatch:
		return unsupported("changing a network after its creation")
	case len(rest) == 2 && rest[1] == "switchToCustomMode" && method == http.MethodPost:
		return unsupported("switching a network to custom mode")
	case len(rest) == 2 && rest[1] == "removePeering" && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.removePeering(w, r, at, rest[0]) }
	case len(rest) == 2 && rest[1] == "addPeering" && method == http.MethodPost:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return nil, h.Compute.AddPeering(r.Context(), httpapi.Caller(r), at.project)
		}
	case len(rest) == 2 && rest[1] == "updatePeering" && method == http.MethodPatch:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return nil, h.Compute.UpdatePeering(r.Context(), httpapi.Caller(r), at.project)
		}
	}
	return nil
}

func (h *Handler) listNetworks(r *http.Request, at scope) (any, error) {
	networks, err := h.Compute.ListNetworks(r.Context(), httpapi.Caller(r), at.project)
	if err != nil {
		return nil, err
	}
	byNetwork, err := h.Compute.SubnetworksByNetwork(r.Context(), at.project)
	if err != nil {
		return nil, err
	}
	connections, err := h.Compute.ConnectionsByNetwork(r.Context(), at.project)
	if err != nil {
		return nil, err
	}
	render := func(item domain.Network) network { return h.renderNetwork(item, byNetwork[item.Name], connections) }
	return page(h, r, "compute#networkList", h.collectionURL(at, domain.Networks), networks, render)
}

func (h *Handler) getNetwork(r *http.Request, at scope, name string) (any, error) {
	found, err := h.Compute.GetNetwork(r.Context(), httpapi.Caller(r), at.project, name)
	if err != nil {
		return nil, err
	}
	byNetwork, err := h.Compute.SubnetworksByNetwork(r.Context(), at.project)
	if err != nil {
		return nil, err
	}
	connections, err := h.Compute.ConnectionsByNetwork(r.Context(), at.project)
	if err != nil {
		return nil, err
	}
	return h.renderNetwork(found, byNetwork[name], connections), nil
}

func (h *Handler) removePeering(w http.ResponseWriter, r *http.Request, at scope, network string) (any, error) {
	var body struct {
		Name string `json:"name"`
	}
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	ref, err := h.Compute.RemovePeering(r.Context(), httpapi.Caller(r), at.project, network, body.Name)
	return h.started(r, at, ref, err)
}

func (h *Handler) insertNetwork(w http.ResponseWriter, r *http.Request, at scope) (any, error) {
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	// A network is in auto mode unless the caller says otherwise, as at Google.
	created := domain.Network{Meta: domain.Meta{ProjectID: at.project}, AutoCreateSubnetworks: true}
	var routing routingConfig
	for name, target := range map[string]any{
		"name": &created.Name, "description": &created.Description, "autoCreateSubnetworks": &created.AutoCreateSubnetworks,
		"mtu": &created.MTU, "routingConfig": &routing,
	} {
		if err := body.read(name, target); err != nil {
			return nil, err
		}
	}
	created.RoutingMode = routing.RoutingMode
	if err := body.refuse(map[string]string{
		"IPv4Range": "legacy networks", "enableUlaInternalIpv6": "IPv6", "internalIpv6Range": "IPv6",
		"networkProfile": "network profiles", "peerings": "VPC peering stated at insertion",
	}); err != nil {
		return nil, err
	}
	if err := body.accept("networkFirewallPolicyEnforcementOrder", "firewall policy enforcement order", enforcementOrder); err != nil {
		return nil, err
	}
	ref, err := h.Compute.InsertNetwork(r.Context(), httpapi.Caller(r), created)
	return h.started(r, at, ref, err)
}

type subnetwork struct {
	Kind                  string `json:"kind"`
	ID                    string `json:"id"`
	CreationTimestamp     string `json:"creationTimestamp,omitempty"`
	Name                  string `json:"name"`
	Description           string `json:"description,omitempty"`
	Network               string `json:"network"`
	IPCIDRRange           string `json:"ipCidrRange"`
	GatewayAddress        string `json:"gatewayAddress"`
	Region                string `json:"region"`
	SelfLink              string `json:"selfLink"`
	PrivateIPGoogleAccess bool   `json:"privateIpGoogleAccess"`
	Purpose               string `json:"purpose"`
	StackType             string `json:"stackType"`
}

const (
	purposePrivate = "PRIVATE"
	stackIPv4Only  = "IPV4_ONLY"
)

func (h *Handler) renderSubnetwork(s domain.Subnetwork) subnetwork {
	at := scope{project: s.ProjectID, region: s.Region}
	return subnetwork{
		Kind: "compute#subnetwork", ID: formatID(s.ID), CreationTimestamp: formatTime(s.CreationTime), Name: s.Name,
		Description: s.Description, Network: h.resourceURL(scope{project: s.ProjectID}, domain.Networks, s.Network),
		IPCIDRRange: s.Range.String(), GatewayAddress: domain.GatewayAddress(s.Range).String(),
		Region: h.regionURL(s.ProjectID, s.Region), SelfLink: h.resourceURL(at, domain.Subnetworks, s.Name),
		Purpose: purposePrivate, StackType: stackIPv4Only,
	}
}

func (h *Handler) matchSubnetworks(method string, at scope, rest []string) endpoint {
	switch {
	case len(rest) == 0 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			subnetworks, err := h.Compute.ListSubnetworks(r.Context(), httpapi.Caller(r), at.project, at.region)
			if err != nil {
				return nil, err
			}
			return page(h, r, "compute#subnetworkList", h.collectionURL(at, domain.Subnetworks), subnetworks, h.renderSubnetwork)
		}
	case len(rest) == 0 && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.insertSubnetwork(w, r, at) }
	case len(rest) == 1 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.GetSubnetwork(r.Context(), httpapi.Caller(r), at.project, at.region, rest[0])
			if err != nil {
				return nil, err
			}
			return h.renderSubnetwork(found), nil
		}
	case len(rest) == 1 && method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			ref, err := h.Compute.DeleteSubnetwork(r.Context(), httpapi.Caller(r), at.project, at.region, rest[0])
			return h.started(r, at, ref, err)
		}
	case len(rest) == 1 && method == http.MethodPatch:
		return unsupported("changing a subnetwork after its creation")
	case len(rest) == 2 && rest[1] == "expandIpCidrRange" && method == http.MethodPost:
		return unsupported("expanding the range of a subnetwork")
	case len(rest) == 2 && rest[1] == "setPrivateIpGoogleAccess" && method == http.MethodPost:
		return unsupported("Private Google Access")
	}
	return nil
}

func (h *Handler) insertSubnetwork(w http.ResponseWriter, r *http.Request, at scope) (any, error) {
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	created := domain.Subnetwork{Meta: domain.Meta{ProjectID: at.project}, Region: at.region}
	var ipRange string
	for name, target := range map[string]any{
		"name": &created.Name, "description": &created.Description, "network": &created.Network, "ipCidrRange": &ipRange,
	} {
		if err := body.read(name, target); err != nil {
			return nil, err
		}
	}
	if err := body.refuse(map[string]string{
		"secondaryIpRanges": "secondary ranges", "privateIpGoogleAccess": "Private Google Access",
		"enableFlowLogs": "flow logs", "ipv6AccessType": "IPv6", "externalIpv6Prefix": "IPv6",
		"role": "proxy-only subnetworks", "reservedInternalRange": "internal range reservations",
	}); err != nil {
		return nil, err
	}
	var logConfig struct {
		Enable bool `json:"enable"`
	}
	if err := body.read("logConfig", &logConfig); err != nil {
		return nil, err
	}
	if logConfig.Enable {
		return nil, httpapi.Unimplemented("flow logs")
	}
	if err := body.accept("purpose", "subnetwork purpose", purposePrivate); err != nil {
		return nil, err
	}
	if err := body.accept("stackType", "stack type", stackIPv4Only); err != nil {
		return nil, err
	}
	if err := body.accept("privateIpv6GoogleAccess", "private IPv6 Google access", "DISABLE_GOOGLE_ACCESS"); err != nil {
		return nil, err
	}
	if created.Range, err = domain.ParseRange(ipRange); err != nil {
		return nil, err
	}
	ref, err := h.Compute.InsertSubnetwork(r.Context(), httpapi.Caller(r), created)
	return h.started(r, at, ref, err)
}

type subnetworksScopedList struct {
	Subnetworks []subnetwork `json:"subnetworks,omitempty"`
}

type aggregatedList struct {
	Kind     string                           `json:"kind"`
	ID       string                           `json:"id"`
	Items    map[string]subnetworksScopedList `json:"items"`
	SelfLink string                           `json:"selfLink"`
}

func (h *Handler) aggregatedSubnetworks(r *http.Request, at scope) (any, error) {
	byRegion, err := h.Compute.AggregatedSubnetworks(r.Context(), httpapi.Caller(r), at.project)
	if err != nil {
		return nil, err
	}
	path := "/aggregated/" + string(domain.Subnetworks)
	response := aggregatedList{
		Kind: "compute#subnetworkAggregatedList", ID: "projects/" + at.project + path,
		Items: map[string]subnetworksScopedList{}, SelfLink: h.projectURL(at.project) + path,
	}
	for regionName, subnetworks := range byRegion {
		scoped := subnetworksScopedList{}
		for _, item := range subnetworks {
			scoped.Subnetworks = append(scoped.Subnetworks, h.renderSubnetwork(item))
		}
		response.Items["regions/"+regionName] = scoped
	}
	return response, nil
}
