// Package computev1 serves the subset of the Compute Engine v1 REST API the platform
// implements: regions and zones, VPC networks, subnetworks, firewall rules, routers, images,
// machine types, disk types, disks, instances and the operations that track changes.
package computev1

import (
	"encoding/json"
	"hash/fnv"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

// ServiceName is the path prefix and endpoint-override name of the API.
const ServiceName = "compute"

const (
	apiVersion = "v1"
	// DefaultWaitTimeout and DefaultWaitInterval bound the wait method of operations: clients
	// call it in a loop, so it must hold the call while the operation runs.
	DefaultWaitTimeout  = httpapi.DefaultHold
	DefaultWaitInterval = 500 * time.Millisecond
	// maxWaitInterval caps the growing pause between two looks at a waited operation, and
	// maxWaitsPerCaller the calls one caller may have held at a time.
	maxWaitInterval   = 4 * time.Second
	maxWaitsPerCaller = 8
	// maxConsoleReadsPerCaller bounds the serial port reads one caller may have in progress:
	// each one makes the cluster read a pod log from its start.
	maxConsoleReadsPerCaller = 2
)

// Handler serves Compute Engine v1.
type Handler struct {
	Compute *compute.Service
	// ExternalURL is the public base URL of the gateway, without trailing slash.
	ExternalURL string
	// WaitTimeout and WaitInterval tune the wait method of operations; zero means the defaults.
	WaitTimeout  time.Duration
	WaitInterval time.Duration

	waitMutex sync.Mutex
	// waiting counts, per caller, the wait calls being held.
	waiting map[string]int

	consoleMutex sync.Mutex
	// reading counts, per caller, the serial port reads in progress.
	reading map[string]int
}

type endpoint func(w http.ResponseWriter, r *http.Request) (any, error)

// ServeHTTP routes a request whose path no longer carries the service prefix.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	handle := h.match(r)
	if handle == nil {
		httpapi.WriteUnmatchedWithReason(w, r, reason)
		return
	}
	body, err := handle(w, r)
	if err != nil {
		httpapi.WriteErrorWithReason(w, r, err, reason)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

var reasons = map[apierror.Status]string{
	apierror.InvalidArgument:    "invalid",
	apierror.FailedPrecondition: "failedPrecondition",
	apierror.Unauthenticated:    "required",
	apierror.PermissionDenied:   "forbidden",
	apierror.NotFound:           "notFound",
	apierror.AlreadyExists:      "alreadyExists",
	apierror.Aborted:            "conditionNotMet",
	apierror.ResourceExhausted:  "quotaExceeded",
	apierror.Internal:           "internalError",
	apierror.Unimplemented:      "notImplemented",
	apierror.Unavailable:        "backendError",
	apierror.PreconditionFailed: "conditionNotMet",
}

// reason gives the Compute reason of an error.
func reason(err *apierror.Error) string {
	if err.Reason != "" {
		return err.Reason
	}
	return reasons[err.Status]
}

// scope is where a request addresses resources: a project and, for regional or zonal ones, a
// region or a zone.
type scope struct {
	project string
	region  string
	zone    string
}

// kind tells whether the scope is global, a region or a zone, as Compute paths spell it.
func (s scope) kind() string {
	switch {
	case s.zone != "":
		return domain.ScopeZones
	case s.region != "":
		return domain.ScopeRegions
	}
	return domain.ScopeGlobal
}

// location is the region or the zone of the scope, empty for the global one.
func (s scope) location() string { return s.region + s.zone }

func (h *Handler) match(r *http.Request) endpoint {
	segments, verb := httpapi.SplitPath(r.URL.Path)
	if len(segments) < 3 || segments[0] != apiVersion || segments[1] != "projects" || verb != "" {
		return nil
	}
	if len(segments) == 3 {
		return h.matchProject(r.Method, segments[2])
	}
	at, rest := scope{project: segments[2]}, segments[3:]
	switch {
	case rest[0] == "zones" && len(rest) <= 2:
		return h.matchZones(r.Method, at, rest[1:])
	case rest[0] == "zones":
		at.zone = rest[1]
		return h.matchCollection(r.Method, at, rest[2], rest[3:])
	case rest[0] == "aggregated" && len(rest) == 2 && r.Method == http.MethodGet:
		return h.matchAggregated(at, rest[1])
	case rest[0] == "global" && len(rest) >= 2:
		return h.matchCollection(r.Method, at, rest[1], rest[2:])
	case rest[0] == "regions" && len(rest) <= 2:
		return h.matchRegions(r.Method, at, rest[1:])
	case rest[0] == "regions":
		at.region = rest[1]
		return h.matchCollection(r.Method, at, rest[2], rest[3:])
	}
	return nil
}

// matchCollection routes a call on a collection, on one of its resources (rest holds its name)
// or on an action of a resource (rest holds its name and the action).
func (h *Handler) matchCollection(method string, at scope, collection string, rest []string) endpoint {
	regional, zonal := at.region != "", at.zone != ""
	if zonal {
		if collection == "operations" {
			return h.matchOperations(method, at, rest)
		}
		return h.matchZonal(method, at, collection, rest)
	}
	switch {
	case collection == "operations":
		return h.matchOperations(method, at, rest)
	case collection == string(domain.Networks) && !regional:
		return h.matchNetworks(method, at, rest)
	case collection == string(domain.Firewalls) && !regional:
		return h.matchFirewalls(method, at, rest)
	case collection == string(domain.Subnetworks) && regional:
		return h.matchSubnetworks(method, at, rest)
	case collection == string(domain.Routers) && regional:
		return h.matchRouters(method, at, rest)
	case collection == string(domain.Addresses) && regional:
		return h.matchAddresses(method, at, rest)
	case collection == string(domain.Addresses):
		return h.matchGlobalAddresses(method, at, rest)
	case collection == string(domain.Images) && !regional:
		return h.matchImages(method, at, rest)
	}
	return nil
}

// matchZonal routes a call on a collection of a zone.
func (h *Handler) matchZonal(method string, at scope, collection string, rest []string) endpoint {
	switch collection {
	case string(domain.Disks):
		return h.matchDisks(method, at, rest)
	case string(domain.Instances):
		return h.matchInstances(method, at, rest)
	case machineTypes:
		return h.matchMachineTypes(method, at, rest)
	case diskTypes:
		return h.matchDiskTypes(method, at, rest)
	}
	return nil
}

// matchAggregated routes the list of a collection across the regions or zones of a project.
func (h *Handler) matchAggregated(at scope, collection string) endpoint {
	var list func(*http.Request, scope) (any, error)
	switch collection {
	case string(domain.Subnetworks):
		list = h.aggregatedSubnetworks
	case string(domain.Addresses):
		list = h.aggregatedAddresses
	case string(domain.Disks):
		list = h.aggregatedDisks
	case string(domain.Instances):
		list = h.aggregatedInstances
	case machineTypes:
		list = h.aggregatedMachineTypes
	case diskTypes:
		list = h.aggregatedDiskTypes
	default:
		return nil
	}
	return func(_ http.ResponseWriter, r *http.Request) (any, error) { return list(r, at) }
}

func unsupported(feature string) endpoint {
	return func(http.ResponseWriter, *http.Request) (any, error) { return nil, httpapi.Unimplemented(feature) }
}

// projectURL is the selfLink of a project, the root of every other link.
func (h *Handler) projectURL(project string) string {
	return h.ExternalURL + "/" + ServiceName + "/" + apiVersion + "/projects/" + project
}

func (h *Handler) regionURL(project, region string) string {
	return h.projectURL(project) + "/regions/" + region
}

// scopeURL is the link of a scope: a region, a zone, or the global scope of a project.
func (h *Handler) scopeURL(at scope) string {
	switch at.kind() {
	case domain.ScopeZones:
		return h.zoneURL(at.project, at.zone)
	case domain.ScopeRegions:
		return h.regionURL(at.project, at.region)
	}
	return h.projectURL(at.project) + "/global"
}

func (h *Handler) collectionURL(at scope, collection domain.Collection) string {
	return h.scopeURL(at) + "/" + collection.Segment()
}

func (h *Handler) resourceURL(at scope, collection domain.Collection, name string) string {
	return h.collectionURL(at, collection) + "/" + name
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func formatID(id uint64) string { return strconv.FormatUint(id, 10) }

// stableID derives the numeric id of something that has a name and no stored id.
func stableID(name string) string {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(name))
	return formatID(hash.Sum64() >> 1)
}

// list is the envelope of a Compute list response.
type list[T any] struct {
	Kind          string `json:"kind"`
	ID            string `json:"id"`
	Items         []T    `json:"items,omitempty"`
	SelfLink      string `json:"selfLink"`
	NextPageToken string `json:"nextPageToken,omitempty"`
}

// page renders one page of the collection at the given URL, whose items are ordered already.
func page[D, T any](h *Handler, r *http.Request, kind, collectionURL string, items []D, render func(D) T) (any, error) {
	selected, next, err := httpapi.PaginateBy(items, r.URL.Query(), "maxResults")
	if err != nil {
		return nil, err
	}
	rendered := make([]T, 0, len(selected))
	for _, item := range selected {
		rendered = append(rendered, render(item))
	}
	id := strings.TrimPrefix(collectionURL, h.ExternalURL+"/"+ServiceName+"/"+apiVersion+"/")
	return list[T]{Kind: kind, ID: id, Items: rendered, SelfLink: collectionURL, NextPageToken: next}, nil
}

// fields is a JSON object whose keys tell which fields a request body states.
type fields map[string]json.RawMessage

func decodeFields(w http.ResponseWriter, r *http.Request) (fields, error) {
	body := fields{}
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	return body, nil
}

// read decodes a field into target when the body states it.
func (f fields) read(name string, target any) error {
	raw, stated := f[name]
	if !stated || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return apierror.New(apierror.InvalidArgument, "field %q has an invalid value", name)
	}
	return nil
}

// set reports whether a JSON value asks for something: a false, an empty string, a zero and a
// null ask for nothing, and neither does a list or an object holding only such values.
func set(raw json.RawMessage) bool {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return true
	}
	return asks(value)
}

func asks(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0
	case []any:
		return slices.ContainsFunc(typed, asks)
	case map[string]any:
		for _, member := range typed {
			if asks(member) {
				return true
			}
		}
		return false
	}
	return true
}

// refuse answers UNIMPLEMENTED when the body sets one of the named fields to something other
// than a value that leaves the feature off.
func (f fields) refuse(features map[string]string) error {
	for name, feature := range features {
		if raw, stated := f[name]; stated && set(raw) {
			return httpapi.Unimplemented(feature)
		}
	}
	return nil
}

// accept answers UNIMPLEMENTED when the body sets a field to a value other than those listed.
func (f fields) accept(name, feature string, values ...string) error {
	var stated string
	if err := f.read(name, &stated); err != nil {
		return err
	}
	if stated == "" {
		return nil
	}
	for _, value := range values {
		if stated == value {
			return nil
		}
	}
	return httpapi.Unimplemented(feature + " " + stated)
}
