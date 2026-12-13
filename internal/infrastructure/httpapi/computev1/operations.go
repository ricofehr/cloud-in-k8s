package computev1

import (
	"net/http"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const (
	operationPrefix = "operation-"
	statusRunning   = "RUNNING"
	statusDone      = "DONE"
)

var operationTypes = map[operation.Verb]string{
	operation.VerbCreate: "insert", operation.VerbDelete: "delete", operation.VerbUpdate: "patch",
}

type operationErrorItem struct {
	Code    apierror.Status `json:"code"`
	Message string          `json:"message"`
}

type operationError struct {
	Errors []operationErrorItem `json:"errors"`
}

type operationBody struct {
	Kind                string          `json:"kind"`
	ID                  string          `json:"id"`
	Name                string          `json:"name"`
	OperationType       string          `json:"operationType"`
	Status              string          `json:"status"`
	Progress            int             `json:"progress"`
	TargetLink          string          `json:"targetLink"`
	User                string          `json:"user,omitempty"`
	Region              string          `json:"region,omitempty"`
	Zone                string          `json:"zone,omitempty"`
	SelfLink            string          `json:"selfLink"`
	Error               *operationError `json:"error,omitempty"`
	HTTPErrorStatusCode int             `json:"httpErrorStatusCode,omitempty"`
	HTTPErrorMessage    string          `json:"httpErrorMessage,omitempty"`
}

// started renders the operation a mutating call returns: the change has just begun.
func (h *Handler) started(r *http.Request, at scope, ref operation.Ref, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	body := h.renderOperation(at, ref, operation.State{})
	body.User = httpapi.Caller(r).Username()
	return body, nil
}

func (h *Handler) renderOperation(at scope, ref operation.Ref, state operation.State) operationBody {
	name := operationPrefix + ref.Encode()
	_, target := domain.SplitObjectKey(ref.Name)
	body := operationBody{
		Kind: "compute#operation", ID: stableID(name), Name: name, OperationType: operationTypes[ref.Verb],
		Status: statusRunning, TargetLink: h.resourceURL(at, compute.CollectionOf(ref.Kind), target),
		SelfLink: h.scopeURL(at) + "/operations/" + name,
	}
	if at.region != "" {
		body.Region = h.regionURL(at.project, at.region)
	}
	if at.zone != "" {
		body.Zone = h.zoneURL(at.project, at.zone)
	}
	if state.Done {
		body.Status, body.Progress = statusDone, 100
	}
	if state.Err != nil {
		body.Error = &operationError{Errors: []operationErrorItem{{Code: state.Err.Status, Message: state.Err.Message}}}
		body.HTTPErrorStatusCode = state.Err.Status.HTTPCode()
		body.HTTPErrorMessage = http.StatusText(state.Err.Status.HTTPCode())
	}
	return body
}

func (h *Handler) matchOperations(method string, at scope, rest []string) endpoint {
	switch {
	case len(rest) == 1 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.getOperation(r, at, rest[0]) }
	case len(rest) == 2 && rest[1] == "wait" && method == http.MethodPost:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.waitOperation(r, at, rest[0]) }
	}
	return nil
}

func (h *Handler) getOperation(r *http.Request, at scope, name string) (operationBody, error) {
	id, issuedHere := strings.CutPrefix(name, operationPrefix)
	if !issuedHere {
		return operationBody{}, apierror.New(apierror.NotFound, "operation not found")
	}
	polled, err := h.Compute.GetOperation(r.Context(), httpapi.Caller(r), at.project, at.kind(), at.location(), id)
	if err != nil {
		return operationBody{}, err
	}
	return h.renderOperation(at, polled.Ref, polled.State), nil
}

// enterWait counts one more wait call of a caller and reports whether the caller is within
// its share. The matching leaveWait must follow in every case.
func (h *Handler) enterWait(caller string) bool {
	h.waitMutex.Lock()
	defer h.waitMutex.Unlock()
	if h.waiting == nil {
		h.waiting = map[string]int{}
	}
	h.waiting[caller]++
	return h.waiting[caller] <= maxWaitsPerCaller
}

func (h *Handler) leaveWait(caller string) {
	h.waitMutex.Lock()
	defer h.waitMutex.Unlock()
	if h.waiting[caller]--; h.waiting[caller] == 0 {
		delete(h.waiting, caller)
	}
}

// waitOperation answers as soon as the operation is finished and otherwise once the bound is
// reached, with the operation still running. Each look at the operation costs reads of the
// cluster API, so the looks are spaced further and further apart, and a caller that already has
// its share of calls waiting gets a single look after one interval instead of a held call.
func (h *Handler) waitOperation(r *http.Request, at scope, name string) (any, error) {
	timeout, interval := h.WaitTimeout, h.WaitInterval
	if timeout == 0 {
		timeout = DefaultWaitTimeout
	}
	if interval == 0 {
		interval = DefaultWaitInterval
	}
	if until, bounded := httpapi.HoldUntil(r.Context()); bounded {
		// The call is one of a batch, whose calls share one bound.
		timeout = max(min(timeout, time.Until(until)), 0)
	}
	caller := httpapi.Caller(r).UniqueID
	if !h.enterWait(caller) {
		timeout = min(timeout, interval)
	}
	defer h.leaveWait(caller)

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		body, err := h.getOperation(r, at, name)
		if err != nil || body.Status == statusDone {
			return body, err
		}
		pause := time.NewTimer(interval)
		select {
		case <-pause.C:
			interval = min(2*interval, maxWaitInterval)
		case <-deadline.C:
			pause.Stop()
			return h.getOperation(r, at, name)
		case <-r.Context().Done():
			pause.Stop()
			return body, nil
		}
	}
}
