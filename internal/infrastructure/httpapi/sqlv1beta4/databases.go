package sqlv1beta4

import (
	"net/http"

	computedomain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

type databaseBody struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Instance  string `json:"instance"`
	Project   string `json:"project"`
	Charset   string `json:"charset,omitempty"`
	Collation string `json:"collation,omitempty"`
	SelfLink  string `json:"selfLink"`
}

func (h *Handler) renderDatabase(project string, database domain.Database) databaseBody {
	return databaseBody{
		Kind: "sql#database", Name: database.Name, Instance: database.Instance, Project: project,
		Charset: database.Charset, Collation: database.Collation,
		SelfLink: h.instanceURL(project, database.Instance) + "/" + databasesCollection + "/" + database.Name,
	}
}

type databasesList struct {
	Kind          string         `json:"kind"`
	Items         []databaseBody `json:"items,omitempty"`
	NextPageToken string         `json:"nextPageToken,omitempty"`
}

func readDatabase(w http.ResponseWriter, r *http.Request) (domain.Database, error) {
	var body databaseBody
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return domain.Database{}, err
	}
	return domain.Database{Meta: computedomain.Meta{Name: body.Name}, Charset: body.Charset, Collation: body.Collation}, nil
}

func (h *Handler) insertDatabase(w http.ResponseWriter, r *http.Request, project, instance string) (any, error) {
	database, err := readDatabase(w, r)
	if err != nil {
		return nil, err
	}
	op, err := h.SQL.InsertDatabase(r.Context(), caller(r), project, instance, database)
	return h.started(r, op, err)
}

func (h *Handler) getDatabase(r *http.Request, project, instance, name string) (any, error) {
	database, err := h.SQL.GetDatabase(r.Context(), caller(r), project, instance, name)
	if err != nil {
		return nil, err
	}
	return h.renderDatabase(project, database), nil
}

func (h *Handler) listDatabases(r *http.Request, project, instance string) (any, error) {
	databases, err := h.SQL.ListDatabases(r.Context(), caller(r), project, instance)
	if err != nil {
		return nil, err
	}
	page, next, err := httpapi.PaginateBy(databases, r.URL.Query(), "maxResults")
	if err != nil {
		return nil, err
	}
	list := databasesList{Kind: "sql#databasesList", NextPageToken: next}
	for _, database := range page {
		list.Items = append(list.Items, h.renderDatabase(project, database))
	}
	return list, nil
}

// updateDatabase serves both the patch and the update of a database: only the charset and the
// collation could change, and neither can.
func (h *Handler) updateDatabase(w http.ResponseWriter, r *http.Request, project, instance, name string) (any, error) {
	proposed, err := readDatabase(w, r)
	if err != nil {
		return nil, err
	}
	op, err := h.SQL.UpdateDatabase(r.Context(), caller(r), project, instance, name, proposed)
	return h.started(r, op, err)
}

func (h *Handler) deleteDatabase(r *http.Request, project, instance, name string) (any, error) {
	op, err := h.SQL.DeleteDatabase(r.Context(), caller(r), project, instance, name)
	return h.started(r, op, err)
}
