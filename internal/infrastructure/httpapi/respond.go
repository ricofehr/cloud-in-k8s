// Package httpapi is the HTTP adapter of the platform: a router that authenticates calls and
// dispatches them to one handler per Google service, plus the conventions those handlers share.
package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/ricofehr/gcp-in-k8s/internal/domain/apierror"
)

const maxBodyBytes = 1 << 20

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Status  apierror.Status `json:"status"`
}

// WriteJSON sends a JSON response.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	w.WriteHeader(status)
	// A failed write means the client went away; there is nobody left to tell.
	_ = json.NewEncoder(w).Encode(body)
}

// WriteError sends a Google-style error body. The cause of a server-side failure is logged and
// never sent.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	apiErr := apierror.From(err)
	if apiErr.Status.HTTPCode() >= http.StatusInternalServerError {
		slog.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "status", apiErr.Status, "cause", err)
	}
	WriteJSON(w, apiErr.Status.HTTPCode(), errorBody{Error: errorDetail{
		Code: apiErr.Status.HTTPCode(), Message: apiErr.Message, Status: apiErr.Status,
	}})
}

// WriteUnmatched answers a call to a path or method the platform does not know. The log record
// is how missing client calls are found.
func WriteUnmatched(w http.ResponseWriter, r *http.Request) {
	slog.WarnContext(r.Context(), "unmatched route", "method", r.Method, "path", r.URL.Path)
	WriteError(w, r, apierror.New(apierror.NotFound, "no method matches %s %s", r.Method, r.URL.Path))
}

// Unimplemented builds the error for a feature that exists at Google and not here.
func Unimplemented(feature string) error {
	return apierror.New(apierror.Unimplemented, "%s is not supported by this platform", feature)
}

// DecodeJSON reads a JSON request body into target. An empty body leaves target untouched and
// unknown fields are ignored, as Google APIs do.
func DecodeJSON(w http.ResponseWriter, r *http.Request, target any) error {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(target)
	if err == nil || errors.Is(err, io.EOF) {
		return nil
	}
	return apierror.New(apierror.InvalidArgument, "invalid JSON request body")
}

// SplitPath cuts a request path into its segments and the custom verb of the last one:
// "/v1/projects/demo:getIamPolicy" gives ["v1", "projects", "demo"] and "getIamPolicy".
func SplitPath(path string) (segments []string, verb string) {
	segments = strings.Split(strings.Trim(path, "/"), "/")
	last := len(segments) - 1
	if resource, customVerb, found := strings.Cut(segments[last], ":"); found {
		segments[last], verb = resource, customVerb
	}
	return segments, verb
}
