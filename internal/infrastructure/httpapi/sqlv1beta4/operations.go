package sqlv1beta4

import (
	"net/http"

	appsql "github.com/ricofehr/cloud-in-k8s/internal/application/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const (
	statusRunning = "RUNNING"
	statusDone    = "DONE"
)

type operationErrorBody struct {
	Kind    string `json:"kind"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type operationErrors struct {
	Kind   string               `json:"kind"`
	Errors []operationErrorBody `json:"errors"`
}

// operationBody is a Cloud SQL operation. The platform keeps no record of operations, so the
// body carries no start or end time.
type operationBody struct {
	Kind          string           `json:"kind"`
	Name          string           `json:"name"`
	OperationType string           `json:"operationType"`
	Status        string           `json:"status"`
	TargetID      string           `json:"targetId"`
	TargetProject string           `json:"targetProject"`
	TargetLink    string           `json:"targetLink"`
	SelfLink      string           `json:"selfLink"`
	User          string           `json:"user,omitempty"`
	Error         *operationErrors `json:"error,omitempty"`
}

func (h *Handler) renderOperation(op appsql.Operation) operationBody {
	project, name := op.Ref.Namespace, op.Ref.Encode()
	body := operationBody{
		Kind: "sql#operation", Name: name, OperationType: op.Type(), Status: statusRunning,
		TargetID: op.Instance(), TargetProject: project, TargetLink: h.instanceURL(project, op.Instance()),
		SelfLink: h.projectURL(project) + "/" + operationsCollection + "/" + name,
	}
	if op.State.Done {
		body.Status = statusDone
	}
	if failure := op.State.Err; failure != nil {
		body.Error = &operationErrors{Kind: "sql#operationErrors", Errors: []operationErrorBody{
			{Kind: "sql#operationError", Code: string(failure.Status), Message: failure.Message},
		}}
	}
	return body
}

// started renders the operation a mutating call returns: the change has just begun.
func (h *Handler) started(r *http.Request, op appsql.Operation, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	body := h.renderOperation(op)
	body.User = caller(r).Username()
	return body, nil
}

func (h *Handler) getOperation(r *http.Request, project, name string) (any, error) {
	op, err := h.SQL.GetOperation(r.Context(), caller(r), project, name)
	if err != nil {
		return nil, err
	}
	return h.renderOperation(op), nil
}

type operationsList struct {
	Kind          string          `json:"kind"`
	Items         []operationBody `json:"items,omitempty"`
	NextPageToken string          `json:"nextPageToken,omitempty"`
}

func (h *Handler) listOperations(r *http.Request, project string) (any, error) {
	instance := r.URL.Query().Get("instance")
	if instance == "" {
		return nil, apierror.New(apierror.InvalidArgument, "the instance query parameter is required")
	}
	operations, err := h.SQL.ListOperations(r.Context(), caller(r), project, instance)
	if err != nil {
		return nil, err
	}
	page, next, err := httpapi.PaginateBy(operations, r.URL.Query(), "maxResults")
	if err != nil {
		return nil, err
	}
	list := operationsList{Kind: "sql#operationsList", NextPageToken: next}
	for _, op := range page {
		list.Items = append(list.Items, h.renderOperation(op))
	}
	return list, nil
}
