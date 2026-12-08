package computev1

import (
	"net/http"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

type protocolPorts struct {
	IPProtocol string   `json:"IPProtocol"`
	Ports      []string `json:"ports,omitempty"`
}

type firewallLogConfig struct {
	Enable bool `json:"enable"`
}

type firewall struct {
	Kind              string            `json:"kind"`
	ID                string            `json:"id"`
	CreationTimestamp string            `json:"creationTimestamp,omitempty"`
	Name              string            `json:"name"`
	Description       string            `json:"description,omitempty"`
	Network           string            `json:"network"`
	Priority          int               `json:"priority"`
	Direction         domain.Direction  `json:"direction"`
	Allowed           []protocolPorts   `json:"allowed,omitempty"`
	Denied            []protocolPorts   `json:"denied,omitempty"`
	SourceRanges      []string          `json:"sourceRanges,omitempty"`
	DestinationRanges []string          `json:"destinationRanges,omitempty"`
	SourceTags        []string          `json:"sourceTags,omitempty"`
	TargetTags        []string          `json:"targetTags,omitempty"`
	Disabled          bool              `json:"disabled"`
	LogConfig         firewallLogConfig `json:"logConfig"`
	SelfLink          string            `json:"selfLink"`
}

func renderEntries(entries []domain.ProtocolPorts) []protocolPorts {
	var rendered []protocolPorts
	for _, entry := range entries {
		rendered = append(rendered, protocolPorts{IPProtocol: entry.Protocol, Ports: entry.Ports})
	}
	return rendered
}

func parseEntries(entries []protocolPorts) []domain.ProtocolPorts {
	var parsed []domain.ProtocolPorts
	for _, entry := range entries {
		parsed = append(parsed, domain.ProtocolPorts{Protocol: entry.IPProtocol, Ports: entry.Ports})
	}
	return parsed
}

func (h *Handler) renderFirewall(f domain.Firewall) firewall {
	at := scope{project: f.ProjectID}
	return firewall{
		Kind: "compute#firewall", ID: formatID(f.ID), CreationTimestamp: formatTime(f.CreationTime), Name: f.Name,
		Description: f.Description, Network: h.resourceURL(at, domain.Networks, f.Network),
		Priority: f.Priority, Direction: f.Direction, Allowed: renderEntries(f.Allowed), Denied: renderEntries(f.Denied),
		SourceRanges: f.SourceRanges, DestinationRanges: f.DestinationRanges, SourceTags: f.SourceTags, TargetTags: f.TargetTags,
		Disabled: f.Disabled, SelfLink: h.resourceURL(at, domain.Firewalls, f.Name),
	}
}

func (h *Handler) matchFirewalls(method string, at scope, rest []string) endpoint {
	switch {
	case len(rest) == 0 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			firewalls, err := h.Compute.ListFirewalls(r.Context(), httpapi.Caller(r), at.project)
			if err != nil {
				return nil, err
			}
			return page(h, r, "compute#firewallList", h.collectionURL(at, domain.Firewalls), firewalls, h.renderFirewall)
		}
	case len(rest) == 0 && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.insertFirewall(w, r, at) }
	case len(rest) != 1:
		return nil
	case method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.GetFirewall(r.Context(), httpapi.Caller(r), at.project, rest[0])
			if err != nil {
				return nil, err
			}
			return h.renderFirewall(found), nil
		}
	case method == http.MethodPatch:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.changeFirewall(w, r, at, rest[0], false)
		}
	case method == http.MethodPut:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.changeFirewall(w, r, at, rest[0], true)
		}
	case method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			ref, err := h.Compute.DeleteFirewall(r.Context(), httpapi.Caller(r), at.project, rest[0])
			return h.started(r, at, ref, err)
		}
	}
	return nil
}

// applyFirewall copies the fields a request body states onto a rule.
func applyFirewall(body fields, rule *domain.Firewall) error {
	if err := body.refuse(map[string]string{
		"sourceServiceAccounts": "firewall rules on service accounts", "targetServiceAccounts": "firewall rules on service accounts",
		"enableLogging": "firewall rule logging",
	}); err != nil {
		return err
	}
	var logConfig firewallLogConfig
	var allowed, denied []protocolPorts
	for name, target := range map[string]any{
		"description": &rule.Description, "network": &rule.Network, "priority": &rule.Priority, "direction": &rule.Direction,
		"sourceRanges": &rule.SourceRanges, "destinationRanges": &rule.DestinationRanges, "sourceTags": &rule.SourceTags,
		"targetTags": &rule.TargetTags, "disabled": &rule.Disabled, "logConfig": &logConfig, "allowed": &allowed, "denied": &denied,
	} {
		if err := body.read(name, target); err != nil {
			return err
		}
	}
	if logConfig.Enable {
		return httpapi.Unimplemented("firewall rule logging")
	}
	if _, stated := body["allowed"]; stated {
		rule.Allowed = parseEntries(allowed)
	}
	if _, stated := body["denied"]; stated {
		rule.Denied = parseEntries(denied)
	}
	return nil
}

func (h *Handler) insertFirewall(w http.ResponseWriter, r *http.Request, at scope) (any, error) {
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	created := domain.NewFirewall()
	created.ProjectID = at.project
	if err := body.read("name", &created.Name); err != nil {
		return nil, err
	}
	if err := applyFirewall(body, &created); err != nil {
		return nil, err
	}
	ref, err := h.Compute.InsertFirewall(r.Context(), httpapi.Caller(r), created)
	return h.started(r, at, ref, err)
}

// changeFirewall serves patch, which rewrites the fields the body states, and update, which
// replaces the rule: fields the body leaves out go back to their defaults.
func (h *Handler) changeFirewall(w http.ResponseWriter, r *http.Request, at scope, name string, replace bool) (any, error) {
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	// The body is applied to a scratch rule first, so that a malformed one is refused before
	// anything is read or written.
	if err := applyFirewall(body, new(domain.Firewall)); err != nil {
		return nil, err
	}
	ref, err := h.Compute.ChangeFirewall(r.Context(), httpapi.Caller(r), at.project, name, func(rule *domain.Firewall) {
		if replace {
			*rule = domain.NewFirewall()
		}
		_ = applyFirewall(body, rule)
	})
	return h.started(r, at, ref, err)
}
