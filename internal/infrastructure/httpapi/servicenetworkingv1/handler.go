// Package servicenetworkingv1 serves the Service Networking API v1: the connections that peer
// a network with the service producer for private services access, and their operations.
package servicenetworkingv1

import (
	"net/http"
	"strconv"

	"github.com/ricofehr/cloud-in-k8s/internal/application/servicenetworking"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

// ServiceName is the path prefix of the API at the gateway.
const ServiceName = "servicenetworking"

const (
	apiVersion           = "v1"
	servicesCollection   = "services"
	connections          = "connections"
	operationsSegment    = "operations"
	rangesField          = "reservedPeeringRanges"
	connectionType       = "type.googleapis.com/google.cloud.servicenetworking.v1.Connection"
	emptyType            = "type.googleapis.com/google.protobuf.Empty"
	deleteConnectionVerb = "deleteConnection"
)

// Handler serves Service Networking v1.
type Handler struct {
	ServiceNetworking *servicenetworking.Service
}

type endpoint func(w http.ResponseWriter, r *http.Request) (any, error)

// ServeHTTP routes a request whose path no longer carries the service prefix.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	segments, verb := httpapi.SplitPath(r.URL.Path)
	handle := h.match(r.Method, segments, verb)
	if handle == nil {
		httpapi.WriteUnmatched(w, r)
		return
	}
	body, err := handle(w, r)
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (h *Handler) match(method string, segments []string, verb string) endpoint {
	if len(segments) < 3 || segments[0] != apiVersion {
		return nil
	}
	if segments[1] == operationsSegment && len(segments) == 3 && verb == "" && method == http.MethodGet {
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.getOperation(r, segments[2]) }
	}
	if segments[1] != servicesCollection || len(segments) < 4 || segments[3] != connections {
		return nil
	}
	service := segments[2]
	switch {
	case len(segments) == 4 && verb == "" && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.create(w, r, service) }
	case len(segments) == 4 && verb == "" && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.list(r, service) }
	case len(segments) == 5 && verb == "" && method == http.MethodPatch:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.update(w, r, service) }
	// Google's discovery document, and so the client libraries Terraform uses, post to the
	// connection itself; its REST reference writes the :deleteConnection verb. Both are served.
	case len(segments) == 5 && (verb == "" || verb == deleteConnectionVerb) && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.delete(w, r, service) }
	}
	return nil
}

// connection is the JSON form of a connection.
type connection struct {
	Network               string   `json:"network"`
	ReservedPeeringRanges []string `json:"reservedPeeringRanges"`
	Peering               string   `json:"peering,omitempty"`
	Service               string   `json:"service,omitempty"`
}

func render(c servicenetworking.Connection) connection {
	return connection{
		Network: c.Network.String(), ReservedPeeringRanges: c.ReservedRanges,
		Peering: domain.PeeringName, Service: servicesCollection + "/" + domain.ServiceName,
	}
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request, service string) (any, error) {
	var body connection
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	op, err := h.ServiceNetworking.CreateConnection(r.Context(), httpapi.Caller(r), service, body.Network, body.ReservedPeeringRanges)
	if err != nil {
		return nil, err
	}
	return pending(op), nil
}

type listBody struct {
	Connections []connection `json:"connections"`
}

func (h *Handler) list(r *http.Request, service string) (any, error) {
	found, err := h.ServiceNetworking.ListConnections(r.Context(), httpapi.Caller(r), service, r.URL.Query().Get("network"))
	if err != nil {
		return nil, err
	}
	listed := listBody{Connections: []connection{}}
	for _, c := range found {
		listed.Connections = append(listed.Connections, render(c))
	}
	return listed, nil
}

// update replaces the ranges of a connection. The connection is named by the network of the
// body, whatever the path says: clients send "-".
func (h *Handler) update(w http.ResponseWriter, r *http.Request, service string) (any, error) {
	query := r.URL.Query()
	if mask := query.Get("updateMask"); mask != "" && mask != rangesField {
		return nil, apierror.New(apierror.InvalidArgument, "only %s can be updated, not %q", rangesField, mask)
	}
	force := false
	if stated := query.Get("force"); stated != "" {
		parsed, err := strconv.ParseBool(stated)
		if err != nil {
			return nil, apierror.New(apierror.InvalidArgument, "force %q is not a boolean", stated)
		}
		force = parsed
	}
	var body connection
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	op, err := h.ServiceNetworking.UpdateConnection(r.Context(), httpapi.Caller(r), service, body.Network, body.ReservedPeeringRanges, force)
	if err != nil {
		return nil, err
	}
	return pending(op), nil
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request, service string) (any, error) {
	var body struct {
		ConsumerNetwork string `json:"consumerNetwork"`
	}
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	op, err := h.ServiceNetworking.DeleteConnection(r.Context(), httpapi.Caller(r), service, body.ConsumerNetwork)
	if err != nil {
		return nil, err
	}
	return pending(op), nil
}

func (h *Handler) getOperation(r *http.Request, id string) (any, error) {
	op, err := parseOperation(id)
	if err != nil {
		return nil, err
	}
	polled, err := h.ServiceNetworking.GetOperation(r.Context(), httpapi.Caller(r), op)
	if err != nil {
		return nil, err
	}
	return renderOperation(op, polled), nil
}
