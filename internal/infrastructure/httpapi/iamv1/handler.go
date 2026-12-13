// Package iamv1 serves the subset of the Google IAM v1 REST API the platform implements.
package iamv1

import (
	"net/http"

	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

// ServiceName is the path prefix and endpoint-override name of the API.
const ServiceName = "iam"

// Handler serves IAM v1.
type Handler struct {
	IAM       *iam.Service
	Workforce *iam.Workforce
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

func unimplemented(feature string) endpoint {
	return func(http.ResponseWriter, *http.Request) (any, error) {
		return nil, httpapi.Unimplemented(feature)
	}
}

// match finds the endpoint for a method and path, or nil.
func (h *Handler) match(r *http.Request) endpoint {
	segments, verb := httpapi.SplitPath(r.URL.Path)
	if segments[0] != "v1" {
		return nil
	}
	path := segments[1:]
	switch {
	case len(path) >= 1 && path[0] == "roles":
		return h.matchRoles(r.Method, path[1:], verb)
	case len(path) >= 3 && (path[0] == "projects" || path[0] == "organizations") && path[2] == "roles":
		return unimplemented("custom roles")
	case len(path) >= 3 && path[0] == "projects" && path[2] == "serviceAccounts":
		return h.matchServiceAccounts(r.Method, path[1], path[3:], verb)
	case len(path) >= 3 && path[0] == "locations" && path[1] == "global" && path[2] == "workforcePools":
		return h.matchWorkforcePools(r.Method, path[3:], verb)
	}
	return nil
}

func (h *Handler) matchRoles(method string, rest []string, verb string) endpoint {
	switch {
	case method != http.MethodGet || verb != "":
		return nil
	case len(rest) == 0:
		return h.listRoles
	case len(rest) == 1:
		return func(_ http.ResponseWriter, _ *http.Request) (any, error) { return getRole("roles/" + rest[0]) }
	}
	return nil
}

func (h *Handler) matchServiceAccounts(method, projectID string, rest []string, verb string) endpoint {
	switch len(rest) {
	case 0:
		return h.matchAccountCollection(method, projectID, verb)
	case 1:
		return h.matchAccount(method, accountRef{projectID, rest[0]}, verb)
	case 2:
		if rest[1] == "keys" {
			return h.matchKeyCollection(method, accountRef{projectID, rest[0]}, verb)
		}
	case 3:
		if rest[1] == "keys" {
			return h.matchKey(method, accountRef{projectID, rest[0]}, rest[2], verb)
		}
	}
	return nil
}

func (h *Handler) matchAccountCollection(method, projectID, verb string) endpoint {
	switch {
	case verb != "":
		return nil
	case method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.listAccounts(r, projectID) }
	case method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.createAccount(w, r, projectID) }
	}
	return nil
}

func (h *Handler) matchAccount(method string, ref accountRef, verb string) endpoint {
	switch {
	case verb == "" && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.getAccount(r, ref) }
	case verb == "" && method == http.MethodPatch:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.patchAccount(w, r, ref) }
	case verb == "" && method == http.MethodPut:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.updateAccount(w, r, ref) }
	case verb == "" && method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return empty{}, h.IAM.DeleteServiceAccount(r.Context(), httpapi.Caller(r), ref.projectID, ref.account)
		}
	case method != http.MethodPost:
		return nil
	case verb == "enable" || verb == "disable":
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return empty{}, h.IAM.SetServiceAccountDisabled(r.Context(), httpapi.Caller(r), ref.projectID, ref.account, verb == "disable")
		}
	case verb == "undelete":
		return unimplemented("undeleting a service account")
	case verb == "getIamPolicy" || verb == "setIamPolicy" || verb == "testIamPermissions":
		return unimplemented("IAM policies on service accounts")
	case verb == "signBlob" || verb == "signJwt":
		return unimplemented("signing with a service account")
	}
	return nil
}

func (h *Handler) matchKeyCollection(method string, ref accountRef, verb string) endpoint {
	switch {
	case verb == "upload" && method == http.MethodPost:
		return unimplemented("uploading a public key")
	case verb != "":
		return nil
	case method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.listKeys(r, ref) }
	case method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.createKey(w, r, ref) }
	}
	return nil
}

func (h *Handler) matchKey(method string, ref accountRef, keyID, verb string) endpoint {
	switch {
	case verb == "" && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.getKey(r, ref, keyID) }
	case verb == "" && method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return empty{}, h.IAM.DeleteKey(r.Context(), httpapi.Caller(r), ref.projectID, ref.account, keyID)
		}
	case (verb == "enable" || verb == "disable") && method == http.MethodPost:
		return unimplemented("disabling a service account key")
	}
	return nil
}

// accountRef addresses a service account as it appears in a request path: the project segment,
// which may be the "-" wildcard, and the email or unique id.
type accountRef struct {
	projectID string
	account   string
}

type empty struct{}

func invalidArgument(format string, args ...any) error {
	return apierror.New(apierror.InvalidArgument, format, args...)
}
