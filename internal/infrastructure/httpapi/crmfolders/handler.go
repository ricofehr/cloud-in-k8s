// Package crmfolders serves the folders of the Google Cloud Resource Manager API, on the v2 paths
// gcloud uses and on the v3 paths Terraform uses. Both versions call the same use cases; they
// differ only in the shape of their requests and responses.
package crmfolders

import (
	"net/http"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const (
	v2 = "v2"
	v3 = "v3"

	foldersCollection       = "folders"
	effectiveTagsCollection = "effectiveTags"
	// fullNamePrefix starts the full resource name of a node of the hierarchy.
	fullNamePrefix  = "//cloudresourcemanager.googleapis.com/"
	deleteRequested = "DELETE_REQUESTED"
	// operationPrefix starts the name of a folder operation, followed by the version that
	// returned it and the folder id: Resource Manager v1 serves every operation, folders' too.
	operationPrefix = "operations/folders."
)

// Handler serves the folders of Cloud Resource Manager v2 and v3.
type Handler struct {
	Folders *resourcemanager.Service
}

type endpoint func(w http.ResponseWriter, r *http.Request, version string) (any, error)

// ServeHTTP routes a request whose path no longer carries the service prefix.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	segments, verb := httpapi.SplitPath(r.URL.Path)
	handle := h.match(r.Method, segments, verb)
	if handle == nil {
		httpapi.WriteUnmatched(w, r)
		return
	}
	body, err := handle(w, r, segments[0])
	if err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (h *Handler) match(method string, segments []string, verb string) endpoint {
	if segments[0] == v3 && len(segments) == 2 && segments[1] == effectiveTagsCollection && verb == "" && method == http.MethodGet {
		return h.effectiveTags
	}
	if (segments[0] != v2 && segments[0] != v3) || len(segments) < 2 || segments[1] != foldersCollection {
		return nil
	}
	switch {
	case len(segments) == 2 && verb == "" && method == http.MethodPost:
		return h.create
	case len(segments) == 2 && verb == "" && method == http.MethodGet:
		return h.list
	case len(segments) == 2 && verb == "search" && (method == http.MethodPost || method == http.MethodGet):
		return h.search
	case len(segments) == 3:
		return h.matchFolder(method, segments[2], verb)
	}
	return nil
}

func (h *Handler) matchFolder(method, folderID, verb string) endpoint {
	switch {
	case verb == "" && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request, version string) (any, error) {
			folder, err := h.Folders.GetFolder(r.Context(), httpapi.Caller(r), folderID)
			return render(version, folder), err
		}
	case verb == "" && method == http.MethodPatch:
		return func(w http.ResponseWriter, r *http.Request, version string) (any, error) {
			return h.rename(w, r, version, folderID)
		}
	case verb == "" && method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request, version string) (any, error) {
			return h.delete(r, version, folderID)
		}
	case method != http.MethodPost:
		return nil
	case verb == "move":
		return func(w http.ResponseWriter, r *http.Request, version string) (any, error) {
			return h.move(w, r, version, folderID)
		}
	case verb == "undelete":
		return func(http.ResponseWriter, *http.Request, string) (any, error) {
			return nil, httpapi.Unimplemented("undeleting a folder: deletion is immediate and final; this")
		}
	case verb == "getIamPolicy":
		return func(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
			policy, err := h.Folders.GetFolderPolicy(r.Context(), httpapi.Caller(r), folderID)
			return httpapi.PolicyFromDomain(policy), err
		}
	case verb == "setIamPolicy":
		return func(w http.ResponseWriter, r *http.Request, _ string) (any, error) {
			return h.setPolicy(w, r, folderID)
		}
	case verb == "testIamPermissions":
		return func(w http.ResponseWriter, r *http.Request, _ string) (any, error) {
			return h.testPermissions(w, r, folderID)
		}
	}
	return nil
}

// folder is the JSON form of a folder in both versions: v2 calls the state lifecycleState and
// has no etag, v3 calls it state.
type folder struct {
	Name           string `json:"name,omitempty"`
	Parent         string `json:"parent,omitempty"`
	DisplayName    string `json:"displayName,omitempty"`
	LifecycleState string `json:"lifecycleState,omitempty"`
	State          string `json:"state,omitempty"`
	CreateTime     string `json:"createTime,omitempty"`
	Etag           string `json:"etag,omitempty"`
}

func render(version string, f domain.Folder) folder {
	if f.ID == "" {
		return folder{}
	}
	rendered := folder{Name: f.Ref().String(), Parent: f.Parent.String(), DisplayName: f.DisplayName}
	if !f.CreateTime.IsZero() {
		rendered.CreateTime = f.CreateTime.UTC().Format(time.RFC3339)
	}
	if version == v2 {
		rendered.LifecycleState = string(f.State)
	} else {
		rendered.State, rendered.Etag = string(f.State), f.Etag
	}
	return rendered
}

// operationBody is a folder operation. Folders are written before the API answers, so every
// operation is already done and carries its folder.
type operationBody struct {
	Name     string      `json:"name"`
	Done     bool        `json:"done"`
	Response typedFolder `json:"response"`
}

type typedFolder struct {
	Type string `json:"@type"`
	folder
}

// DoneOperation is the done operation of a change to a folder, in the shape of a version.
func DoneOperation(version string, f domain.Folder) any { return done(version, f) }

// ParseOperation reads the version and the folder id out of the id of a folder operation, the
// name without its "operations/" prefix.
func ParseOperation(id string) (version, folderID string, ok bool) {
	rest, found := strings.CutPrefix("operations/"+id, operationPrefix)
	if !found {
		return "", "", false
	}
	version, folderID, ok = strings.Cut(rest, ".")
	return version, folderID, ok && (version == v2 || version == v3) && domain.ValidNumericID(folderID)
}

func done(version string, f domain.Folder) operationBody {
	return operationBody{
		Name: operationPrefix + version + "." + f.ID, Done: true,
		Response: typedFolder{Type: "type.googleapis.com/google.cloud.resourcemanager." + version + ".Folder", folder: render(version, f)},
	}
}

func parseParent(name string) (domain.Ref, error) {
	if name == "" {
		return domain.Ref{}, apierror.New(apierror.InvalidArgument, "a parent is required")
	}
	return domain.ParseParent(name)
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request, version string) (any, error) {
	var request folder
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return nil, err
	}
	parentName := request.Parent
	if version == v2 {
		parentName = r.URL.Query().Get("parent")
	}
	parent, err := parseParent(parentName)
	if err != nil {
		return nil, err
	}
	created, err := h.Folders.CreateFolder(r.Context(), httpapi.Caller(r), domain.Folder{DisplayName: request.DisplayName, Parent: parent})
	if err != nil {
		return nil, err
	}
	return done(version, created), nil
}

type listBody struct {
	Folders       []folder `json:"folders,omitempty"`
	NextPageToken string   `json:"nextPageToken,omitempty"`
}

func paged(r *http.Request, version string, folders []domain.Folder) (any, error) {
	page, next, err := httpapi.Paginate(folders, r.URL.Query())
	if err != nil {
		return nil, err
	}
	response := listBody{NextPageToken: next}
	for _, listed := range page {
		response.Folders = append(response.Folders, render(version, listed))
	}
	return response, nil
}

func (h *Handler) list(_ http.ResponseWriter, r *http.Request, version string) (any, error) {
	parent, err := parseParent(r.URL.Query().Get("parent"))
	if err != nil {
		return nil, err
	}
	children, err := h.Folders.ListFolders(r.Context(), httpapi.Caller(r), parent)
	if err != nil {
		return nil, err
	}
	return paged(r, version, children)
}

// search reads the query from the body (v2, POST) or from the URL (v3, GET).
func (h *Handler) search(w http.ResponseWriter, r *http.Request, version string) (any, error) {
	query := r.URL.Query().Get("query")
	if r.Method == http.MethodPost {
		var request struct {
			Query     string `json:"query"`
			PageSize  int    `json:"pageSize"`
			PageToken string `json:"pageToken"`
		}
		if err := httpapi.DecodeJSON(w, r, &request); err != nil {
			return nil, err
		}
		query = request.Query
		values := r.URL.Query()
		if request.PageToken != "" {
			values.Set("pageToken", request.PageToken)
		}
		r.URL.RawQuery = values.Encode()
	}
	parsed, err := parseQuery(query)
	if err != nil {
		return nil, err
	}
	found, err := h.Folders.SearchFolders(r.Context(), httpapi.Caller(r), parsed)
	if err != nil {
		return nil, err
	}
	return paged(r, version, found)
}

func (h *Handler) rename(w http.ResponseWriter, r *http.Request, version, folderID string) (any, error) {
	var request folder
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return nil, err
	}
	if mask := r.URL.Query().Get("updateMask"); mask != "" && mask != "displayName" && mask != "display_name" {
		return nil, apierror.New(apierror.InvalidArgument, "only the display name of a folder can be updated, not %q", mask)
	}
	renamed, err := h.Folders.RenameFolder(r.Context(), httpapi.Caller(r), folderID, request.DisplayName, request.Etag)
	if err != nil {
		return nil, err
	}
	if version == v2 {
		return render(version, renamed), nil
	}
	return done(version, renamed), nil
}

func (h *Handler) move(w http.ResponseWriter, r *http.Request, version, folderID string) (any, error) {
	var request struct {
		DestinationParent string `json:"destinationParent"`
	}
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return nil, err
	}
	destination, err := parseParent(request.DestinationParent)
	if err != nil {
		return nil, err
	}
	moved, err := h.Folders.MoveFolder(r.Context(), httpapi.Caller(r), folderID, destination)
	if err != nil {
		return nil, err
	}
	return done(version, moved), nil
}

// delete deletes a folder at once. v2 answers with the folder, marked as being deleted; v3 with
// a done operation.
func (h *Handler) delete(r *http.Request, version, folderID string) (any, error) {
	caller := httpapi.Caller(r)
	deleted, err := h.Folders.GetFolder(r.Context(), caller, folderID)
	if err != nil {
		return nil, err
	}
	if err := h.Folders.DeleteFolder(r.Context(), caller, folderID); err != nil {
		return nil, err
	}
	if version == v2 {
		rendered := render(version, deleted)
		rendered.LifecycleState = deleteRequested
		return rendered, nil
	}
	return done(version, deleted), nil
}

func (h *Handler) setPolicy(w http.ResponseWriter, r *http.Request, folderID string) (any, error) {
	var request struct {
		Policy httpapi.Policy `json:"policy"`
	}
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return nil, err
	}
	stored, err := h.Folders.SetFolderPolicy(r.Context(), httpapi.Caller(r), folderID, request.Policy.ToDomain())
	return httpapi.PolicyFromDomain(stored), err
}

func (h *Handler) testPermissions(w http.ResponseWriter, r *http.Request, folderID string) (any, error) {
	var request struct {
		Permissions []string `json:"permissions"`
	}
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return nil, err
	}
	granted, err := h.Folders.TestFolderPermissions(r.Context(), httpapi.Caller(r), folderID, request.Permissions)
	return struct {
		Permissions []string `json:"permissions,omitempty"`
	}{granted}, err
}

// parseQuery compiles the search query both clients send: terms on displayName, parent and the
// state (state in v3, lifecycleState in v2), written field=value or field:value, joined by
// spaces or AND.
func parseQuery(query string) (resourcemanager.FolderQuery, error) {
	var parsed resourcemanager.FolderQuery
	for _, term := range domain.QueryTerms(query) {
		if strings.EqualFold(term, "AND") {
			continue
		}
		separator := strings.IndexAny(term, ":=")
		if separator <= 0 {
			return resourcemanager.FolderQuery{}, apierror.New(apierror.InvalidArgument, "unsupported query term %q", term)
		}
		field, value := term[:separator], strings.Trim(term[separator+1:], `"'`)
		switch field {
		case "displayName", "display_name":
			parsed.DisplayName = value
		case "parent":
			parent, err := domain.ParseParent(value)
			if err != nil {
				return resourcemanager.FolderQuery{}, err
			}
			parsed.Parent = parent
		case "state", "lifecycleState":
			parsed.State = domain.FolderState(value)
		default:
			return resourcemanager.FolderQuery{}, apierror.New(apierror.InvalidArgument, "unsupported query field %q", field)
		}
	}
	return parsed, nil
}

// effectiveTags lists the tags of a resource, which the Terraform provider reads for folders.
// The platform has no tags, so a caller who may read the resource gets an empty list.
func (h *Handler) effectiveTags(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
	name, found := strings.CutPrefix(r.URL.Query().Get("parent"), fullNamePrefix)
	if !found {
		return nil, apierror.New(apierror.InvalidArgument, "the parent must be the full resource name of a folder, a project or the organization")
	}
	caller := httpapi.Caller(r)
	kind, id, _ := strings.Cut(name, "/")
	var err error
	switch kind {
	case foldersCollection:
		_, err = h.Folders.GetFolder(r.Context(), caller, id)
	case "organizations":
		_, err = h.Folders.GetOrganization(r.Context(), caller, id)
	case "projects":
		_, err = h.Folders.GetProject(r.Context(), caller, id)
	default:
		err = apierror.New(apierror.InvalidArgument, "tags of %q are not supported by this platform", name)
	}
	return struct{}{}, err
}
