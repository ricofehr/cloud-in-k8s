// Package crmv1 serves the subset of the Google Cloud Resource Manager v1 REST API the platform
// implements: the organization, projects, their IAM policies and the operations that track
// project creation.
package crmv1

import (
	"net/http"
	"strconv"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/application/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	iamdomain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/crmfolders"
)

// ServiceName is the path prefix and endpoint-override name of the API.
const ServiceName = "cloudresourcemanager"

const (
	operationPrefix = "operations/"
	projectTypeURL  = "type.googleapis.com/google.cloudresourcemanager.v1.Project"
)

// Handler serves Cloud Resource Manager v1.
type Handler struct {
	Projects *resourcemanager.Service
	IAM      *iam.Service
}

type endpoint func(w http.ResponseWriter, r *http.Request) (any, error)

// ServeHTTP routes a request whose path no longer carries the service prefix.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	handle := h.match(r)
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

func (h *Handler) match(r *http.Request) endpoint {
	segments, verb := httpapi.SplitPath(r.URL.Path)
	if segments[0] != "v1" || len(segments) < 2 {
		return nil
	}
	switch {
	case segments[1] == "organizations" && len(segments) == 2 && verb == "search" && r.Method == http.MethodPost:
		return h.searchOrganizations
	case segments[1] == "organizations" && len(segments) == 3:
		return h.matchOrganization(r.Method, segments[2], verb)
	case segments[1] == "projects" && len(segments) == 2 && verb == "":
		return h.matchCollection(r.Method)
	case segments[1] == "projects" && len(segments) == 3:
		return h.matchProject(r.Method, segments[2], verb)
	case segments[1] == "operations" && len(segments) == 3 && verb == "" && r.Method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.getOperation(r, segments[2]) }
	}
	return nil
}

func (h *Handler) matchCollection(method string) endpoint {
	switch method {
	case http.MethodGet:
		return h.listProjects
	case http.MethodPost:
		return h.createProject
	}
	return nil
}

func (h *Handler) matchProject(method, projectID, verb string) endpoint {
	switch {
	case verb == "" && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			project, err := h.Projects.GetProject(r.Context(), httpapi.Caller(r), projectID)
			return renderProject(project), err
		}
	case verb == "" && method == http.MethodPut:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.updateProject(w, r, projectID) }
	case verb == "" && method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return struct{}{}, h.Projects.DeleteProject(r.Context(), httpapi.Caller(r), projectID)
		}
	case method != http.MethodPost:
		return nil
	case verb == "getIamPolicy":
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			policy, err := h.IAM.GetPolicy(r.Context(), httpapi.Caller(r), projectID)
			return httpapi.PolicyFromDomain(policy), err
		}
	case verb == "setIamPolicy":
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.setPolicy(w, r, projectID) }
	case verb == "testIamPermissions":
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.testPermissions(w, r, projectID) }
	case verb == "undelete":
		return func(http.ResponseWriter, *http.Request) (any, error) {
			return nil, httpapi.Unimplemented("undeleting a project: deletion is immediate and final; this")
		}
	case verb == "getAncestry":
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.getAncestry(r, projectID) }
	}
	return nil
}

// resourceID is how Resource Manager v1 names a node of the hierarchy: a type and an id.
type resourceID struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

func renderResourceID(ref domain.Ref) *resourceID {
	return &resourceID{Type: string(ref.Type), ID: ref.ID}
}

type project struct {
	ProjectNumber  string            `json:"projectNumber,omitempty"`
	ProjectID      string            `json:"projectId"`
	LifecycleState domain.State      `json:"lifecycleState,omitempty"`
	Name           string            `json:"name,omitempty"`
	Labels         map[string]string `json:"labels,omitempty"`
	CreateTime     string            `json:"createTime,omitempty"`
	Parent         *resourceID       `json:"parent,omitempty"`
}

// parent reads the parent a caller stated, if any.
func (p project) parent() (*domain.Ref, error) {
	if p.Parent == nil {
		return nil, nil
	}
	parent, err := domain.ParseTypedParent(p.Parent.Type, p.Parent.ID)
	return &parent, err
}

func renderProject(p domain.Project) project {
	rendered := project{ProjectID: p.ID, LifecycleState: p.State, Name: p.DisplayName, Labels: p.Labels}
	if !p.Parent.IsZero() {
		rendered.Parent = renderResourceID(p.Parent)
	}
	if p.Number != 0 {
		rendered.ProjectNumber = strconv.FormatInt(p.Number, 10)
	}
	if !p.CreateTime.IsZero() {
		rendered.CreateTime = p.CreateTime.UTC().Format(time.RFC3339)
	}
	return rendered
}

type operationBody struct {
	Name     string          `json:"name"`
	Done     bool            `json:"done"`
	Response *typedProject   `json:"response,omitempty"`
	Error    *operationError `json:"error,omitempty"`
}

type typedProject struct {
	Type string `json:"@type"`
	project
}

type operationError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (h *Handler) createProject(w http.ResponseWriter, r *http.Request) (any, error) {
	var request project
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return nil, err
	}
	parent, err := request.parent()
	if err != nil {
		return nil, err
	}
	created := domain.Project{ID: request.ProjectID, DisplayName: request.Name, Labels: request.Labels}
	if parent != nil {
		created.Parent = *parent
	}
	ref, err := h.Projects.CreateProject(r.Context(), httpapi.Caller(r), created)
	if err != nil {
		return nil, err
	}
	return operationBody{Name: operationPrefix + ref.Encode()}, nil
}

func (h *Handler) getOperation(r *http.Request, id string) (any, error) {
	if version, folderID, isFolder := crmfolders.ParseOperation(id); isFolder {
		folder, err := h.Projects.GetFolder(r.Context(), httpapi.Caller(r), folderID)
		if err != nil {
			return nil, err
		}
		return crmfolders.DoneOperation(version, folder), nil
	}
	result, err := h.Projects.GetOperation(r.Context(), httpapi.Caller(r), id)
	if err != nil {
		return nil, err
	}
	body := operationBody{Name: operationPrefix + id, Done: result.State.Done}
	if result.State.Err != nil {
		body.Error = &operationError{Code: result.State.Err.Status.RPCCode(), Message: result.State.Err.Message}
	}
	if result.Project != nil {
		body.Response = &typedProject{Type: projectTypeURL, project: renderProject(*result.Project)}
	}
	return body, nil
}

func (h *Handler) listProjects(_ http.ResponseWriter, r *http.Request) (any, error) {
	matches, err := parseFilter(r.URL.Query().Get("filter"))
	if err != nil {
		return nil, err
	}
	visible, err := h.Projects.ListProjects(r.Context(), httpapi.Caller(r))
	if err != nil {
		return nil, err
	}
	selected := make([]domain.Project, 0, len(visible))
	for _, candidate := range visible {
		if matches(candidate) {
			selected = append(selected, candidate)
		}
	}
	page, next, err := httpapi.Paginate(selected, r.URL.Query())
	if err != nil {
		return nil, err
	}
	response := struct {
		Projects      []project `json:"projects,omitempty"`
		NextPageToken string    `json:"nextPageToken,omitempty"`
	}{NextPageToken: next}
	for _, listed := range page {
		response.Projects = append(response.Projects, renderProject(listed))
	}
	return response, nil
}

func (h *Handler) updateProject(w http.ResponseWriter, r *http.Request, projectID string) (any, error) {
	var request project
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return nil, err
	}
	parent, err := request.parent()
	if err != nil {
		return nil, err
	}
	var number int64
	if request.ProjectNumber != "" {
		var err error
		if number, err = strconv.ParseInt(request.ProjectNumber, 10, 64); err != nil {
			return nil, apierror.New(apierror.InvalidArgument, "invalid projectNumber %q", request.ProjectNumber)
		}
	}
	updated, err := h.Projects.UpdateProject(r.Context(), httpapi.Caller(r), projectID, resourcemanager.ProjectUpdate{
		DisplayName: request.Name, Labels: request.Labels, ID: request.ProjectID, Number: number, Parent: parent,
	})
	if err != nil {
		return nil, err
	}
	return renderProject(updated), nil
}

func (h *Handler) setPolicy(w http.ResponseWriter, r *http.Request, projectID string) (any, error) {
	submitted, err := decodePolicy(w, r)
	if err != nil {
		return nil, err
	}
	stored, err := h.IAM.SetPolicy(r.Context(), httpapi.Caller(r), projectID, submitted)
	if err != nil {
		return nil, err
	}
	return httpapi.PolicyFromDomain(stored), nil
}

func (h *Handler) testPermissions(w http.ResponseWriter, r *http.Request, projectID string) (any, error) {
	permissions, err := decodePermissions(w, r)
	if err != nil {
		return nil, err
	}
	granted, err := h.IAM.TestPermissions(r.Context(), httpapi.Caller(r), projectID, permissions)
	if err != nil {
		return nil, err
	}
	return permissionsBody{granted}, nil
}

type permissionsBody struct {
	Permissions []string `json:"permissions,omitempty"`
}

func decodePolicy(w http.ResponseWriter, r *http.Request) (iamdomain.Policy, error) {
	var request struct {
		Policy httpapi.Policy `json:"policy"`
	}
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return iamdomain.Policy{}, err
	}
	return request.Policy.ToDomain(), nil
}

func decodePermissions(w http.ResponseWriter, r *http.Request) ([]string, error) {
	var request struct {
		Permissions []string `json:"permissions"`
	}
	err := httpapi.DecodeJSON(w, r, &request)
	return request.Permissions, err
}
