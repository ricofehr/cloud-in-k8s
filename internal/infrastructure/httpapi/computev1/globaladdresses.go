package computev1

import (
	"net/http"
	"net/netip"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const purposePrivateServiceConnect = "PRIVATE_SERVICE_CONNECT"

type globalAddress struct {
	Kind              string            `json:"kind"`
	ID                string            `json:"id"`
	CreationTimestamp string            `json:"creationTimestamp"`
	Name              string            `json:"name"`
	Description       string            `json:"description,omitempty"`
	Address           string            `json:"address,omitempty"`
	PrefixLength      int               `json:"prefixLength"`
	AddressType       string            `json:"addressType"`
	Purpose           string            `json:"purpose"`
	Network           string            `json:"network"`
	IPVersion         string            `json:"ipVersion"`
	Status            string            `json:"status"`
	Labels            map[string]string `json:"labels,omitempty"`
	LabelFingerprint  string            `json:"labelFingerprint"`
	SelfLink          string            `json:"selfLink"`
}

func (h *Handler) renderGlobalAddress(a domain.GlobalAddress) globalAddress {
	at := scope{project: a.ProjectID}
	rendered := globalAddress{
		Kind: "compute#address", ID: formatID(a.ID), CreationTimestamp: formatTime(a.CreationTime), Name: a.Name,
		Description: a.Description, PrefixLength: a.PrefixLength, AddressType: domain.AddressInternal,
		Purpose: domain.PurposeVPCPeering, Network: h.resourceURL(at, domain.Networks, a.Network), IPVersion: ipVersion4,
		Status: a.Status(), Labels: a.Labels, LabelFingerprint: domain.LabelFingerprint(a.Labels),
		SelfLink: h.resourceURL(at, domain.GlobalAddresses, a.Name),
	}
	if a.Range.IsValid() {
		rendered.Address = a.Range.Addr().String()
	}
	return rendered
}

func (h *Handler) matchGlobalAddresses(method string, at scope, rest []string) endpoint {
	switch {
	case len(rest) == 0 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.ListGlobalAddresses(r.Context(), httpapi.Caller(r), at.project)
			if err != nil {
				return nil, err
			}
			return page(h, r, "compute#addressList", h.collectionURL(at, domain.GlobalAddresses), found, h.renderGlobalAddress)
		}
	case len(rest) == 0 && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.insertGlobalAddress(w, r, at) }
	case len(rest) == 1 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.GetGlobalAddress(r.Context(), httpapi.Caller(r), at.project, rest[0])
			if err != nil {
				return nil, err
			}
			return h.renderGlobalAddress(found), nil
		}
	case len(rest) == 1 && method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			ref, err := h.Compute.DeleteGlobalAddress(r.Context(), httpapi.Caller(r), at.project, rest[0])
			return h.started(r, at, ref, err)
		}
	case len(rest) == 2 && method == http.MethodPost && rest[1] == "setLabels":
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.setGlobalAddressLabels(w, r, at, rest[0])
		}
	case len(rest) == 2 && method == http.MethodPost && rest[1] == "move":
		return unsupported("moving an address to another project")
	}
	return nil
}

// checkGlobalKind answers UNIMPLEMENTED to a global address other than an internal range for
// VPC peering: a global address states no type when it is external.
func checkGlobalKind(body fields) error {
	var addressType, purpose string
	if err := body.read("addressType", &addressType); err != nil {
		return err
	}
	if err := body.read("purpose", &purpose); err != nil {
		return err
	}
	switch {
	case addressType != domain.AddressInternal:
		return httpapi.Unimplemented("global addresses of type " + orDefault(addressType, addressExternal))
	case purpose == purposePrivateServiceConnect:
		return httpapi.Unimplemented("Private Service Connect")
	case purpose != domain.PurposeVPCPeering:
		return httpapi.Unimplemented("global internal addresses with purpose " + orDefault(purpose, "unset"))
	}
	return nil
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func (h *Handler) insertGlobalAddress(w http.ResponseWriter, r *http.Request, at scope) (any, error) {
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	if err := checkGlobalKind(body); err != nil {
		return nil, err
	}
	if err := body.accept("ipVersion", "addresses of IP version", ipVersion4); err != nil {
		return nil, err
	}
	if err := body.refuse(map[string]string{
		"subnetwork": "global addresses in a subnetwork", "ipv6EndpointType": "IPv6", "networkTier": "network tiers of internal addresses",
	}); err != nil {
		return nil, err
	}
	created := domain.GlobalAddress{Meta: domain.Meta{ProjectID: at.project}}
	var stated string
	for name, target := range map[string]any{
		"name": &created.Name, "description": &created.Description, "network": &created.Network, "prefixLength": &created.PrefixLength,
		"labels": &created.Labels, "address": &stated,
	} {
		if err := body.read(name, target); err != nil {
			return nil, err
		}
	}
	if stated != "" {
		if created.Requested, err = netip.ParseAddr(stated); err != nil {
			return nil, apierror.New(apierror.InvalidArgument, "address %q is not a valid IP address", stated)
		}
	}
	ref, err := h.Compute.InsertGlobalAddress(r.Context(), httpapi.Caller(r), created)
	return h.started(r, at, ref, err)
}

func (h *Handler) setGlobalAddressLabels(w http.ResponseWriter, r *http.Request, at scope, name string) (any, error) {
	var body struct {
		Labels           map[string]string `json:"labels"`
		LabelFingerprint string            `json:"labelFingerprint"`
	}
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	ref, err := h.Compute.SetGlobalAddressLabels(r.Context(), httpapi.Caller(r), at.project, name, body.Labels, body.LabelFingerprint)
	return h.started(r, at, ref, err)
}
