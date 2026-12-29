package sqlv1beta4

import (
	"net/http"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	computedomain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

// userBody is a user. Password is only ever read from a request: no response carries one.
type userBody struct {
	Kind     string `json:"kind,omitempty"`
	Name     string `json:"name"`
	Host     string `json:"host,omitempty"`
	Instance string `json:"instance,omitempty"`
	Project  string `json:"project,omitempty"`
	Type     string `json:"type,omitempty"`
	Password string `json:"password,omitempty"`
}

func renderUser(project string, user domain.User) userBody {
	return userBody{Kind: "sql#user", Name: user.Name, Instance: user.Instance, Project: project, Type: user.Type}
}

type usersList struct {
	Kind          string     `json:"kind"`
	Items         []userBody `json:"items,omitempty"`
	NextPageToken string     `json:"nextPageToken,omitempty"`
}

func readUser(w http.ResponseWriter, r *http.Request) (domain.User, string, error) {
	var body userBody
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return domain.User{}, "", err
	}
	return domain.User{Meta: computedomain.Meta{Name: body.Name}, Type: body.Type}, body.Password, nil
}

// userName reads the name of the user a put or a delete is about, which Google carries in the
// name query parameter.
func userName(r *http.Request) (string, error) {
	name := r.URL.Query().Get("name")
	if name == "" {
		return "", apierror.New(apierror.InvalidArgument, "the name query parameter is required")
	}
	return name, nil
}

func (h *Handler) insertUser(w http.ResponseWriter, r *http.Request, project, instance string) (any, error) {
	user, password, err := readUser(w, r)
	if err != nil {
		return nil, err
	}
	op, err := h.SQL.InsertUser(r.Context(), caller(r), project, instance, user, password)
	return h.started(r, op, err)
}

func (h *Handler) getUser(r *http.Request, project, instance, name string) (any, error) {
	user, err := h.SQL.GetUser(r.Context(), caller(r), project, instance, name)
	if err != nil {
		return nil, err
	}
	return renderUser(project, user), nil
}

func (h *Handler) listUsers(r *http.Request, project, instance string) (any, error) {
	users, err := h.SQL.ListUsers(r.Context(), caller(r), project, instance)
	if err != nil {
		return nil, err
	}
	page, next, err := httpapi.PaginateBy(users, r.URL.Query(), "maxResults")
	if err != nil {
		return nil, err
	}
	list := usersList{Kind: "sql#usersList", NextPageToken: next}
	for _, user := range page {
		list.Items = append(list.Items, renderUser(project, user))
	}
	return list, nil
}

func (h *Handler) updateUser(w http.ResponseWriter, r *http.Request, project, instance string) (any, error) {
	name, err := userName(r)
	if err != nil {
		return nil, err
	}
	user, password, err := readUser(w, r)
	if err != nil {
		return nil, err
	}
	op, err := h.SQL.UpdateUser(r.Context(), caller(r), project, instance, name, user, password)
	return h.started(r, op, err)
}

func (h *Handler) deleteUser(r *http.Request, project, instance string) (any, error) {
	name, err := userName(r)
	if err != nil {
		return nil, err
	}
	op, err := h.SQL.DeleteUser(r.Context(), caller(r), project, instance, name)
	return h.started(r, op, err)
}
