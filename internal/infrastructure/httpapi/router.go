package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const (
	jwtBearerGrant = "urn:ietf:params:oauth:grant-type:jwt-bearer"
	bearerPrefix   = "Bearer "
)

// Authenticator identifies callers and issues access tokens.
type Authenticator interface {
	Exchange(ctx context.Context, assertion string) (auth.AccessToken, error)
	Authenticate(ctx context.Context, bearer, service string) (auth.Principal, error)
}

// Router is the gateway's HTTP entry point.
type Router struct {
	// Services maps a Google service name ("iam") to the handler of its API. A handler sees
	// paths without the service prefix and a request context carrying the authenticated caller.
	Services map[string]http.Handler
	// Public maps exact paths to the handlers of endpoints that take no bearer credential. They
	// are looked up before the services, and never from a batch.
	Public        map[string]http.Handler
	Authenticator Authenticator
	// Ready reports whether the gateway can serve, that is, whether it reaches the cluster API.
	Ready func(ctx context.Context) error
	// Description is the OpenAPI document served at /openapi.json; without one, neither it
	// nor the page that renders it is served.
	Description []byte
	// BatchHold bounds how long the calls of one batch may together hold it waiting; zero
	// means DefaultHold.
	BatchHold time.Duration
}

// ServeHTTP dispatches a request.
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt.serveLogged(w, r, rt.route)
}

// serveLogged serves a request and logs it. The calls of a batch are logged one by one this
// way, like direct calls.
func (rt *Router) serveLogged(w http.ResponseWriter, r *http.Request, serve http.HandlerFunc) {
	started := time.Now()
	recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	serve(recorder, r)
	slog.InfoContext(r.Context(), "request", "method", r.Method, "path", r.URL.Path,
		"status", recorder.status, "duration", time.Since(started).String())
}

func (rt *Router) route(w http.ResponseWriter, r *http.Request) {
	if isBatchPath(r.URL.Path) {
		rt.batch(w, r)
		return
	}
	switch r.URL.Path {
	case "/healthz":
		WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case "/readyz":
		rt.readiness(w, r)
	case "/token":
		rt.token(w, r)
	case openAPIPath, swaggerPath, swaggerInitPath:
		rt.description(w, r)
	default:
		if public, found := rt.Public[r.URL.Path]; found {
			public.ServeHTTP(w, r)
			return
		}
		rt.service(w, r)
	}
}

func (rt *Router) readiness(w http.ResponseWriter, r *http.Request) {
	if err := rt.Ready(r.Context()); err != nil {
		WriteError(w, r, apierror.Wrap(apierror.Unavailable, err, "the cluster API is unreachable"))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
}

type oauthError struct {
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

// token implements the OAuth 2.0 token endpoint for the JWT-bearer grant.
func (rt *Router) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteUnmatched(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := r.ParseForm(); err != nil {
		WriteJSON(w, http.StatusBadRequest, oauthError{"invalid_request", "the request body is not a valid form"})
		return
	}
	if r.PostForm.Get("grant_type") != jwtBearerGrant {
		WriteJSON(w, http.StatusBadRequest, oauthError{"unsupported_grant_type", "only the JWT-bearer grant is supported"})
		return
	}
	accessToken, err := rt.Authenticator.Exchange(r.Context(), r.PostForm.Get("assertion"))
	switch {
	case errors.Is(err, auth.ErrInvalidGrant):
		slog.InfoContext(r.Context(), "token exchange refused", "reason", err.Error())
		WriteJSON(w, http.StatusBadRequest, oauthError{"invalid_grant", "the assertion is invalid"})
	case err != nil:
		WriteError(w, r, err)
	default:
		w.Header().Set("Cache-Control", "no-store")
		WriteJSON(w, http.StatusOK, tokenResponse{
			AccessToken: accessToken.Value, TokenType: "Bearer", ExpiresIn: int(accessToken.Lifetime.Seconds()),
		})
	}
}

// service authenticates an API call and hands it to the handler of its service.
func (rt *Router) service(w http.ResponseWriter, r *http.Request) {
	name, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	handler, known := rt.Services[name]
	if !known {
		WriteUnmatched(w, r)
		return
	}
	bearer, found := strings.CutPrefix(r.Header.Get("Authorization"), bearerPrefix)
	if !found {
		WriteError(w, r, apierror.New(apierror.Unauthenticated, "request is missing an authentication credential"))
		return
	}
	principal, err := rt.Authenticator.Authenticate(r.Context(), bearer, name)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	request := r.Clone(auth.WithPrincipal(r.Context(), principal))
	request.URL.Path = "/" + rest
	handler.ServeHTTP(w, request)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(status int) {
	s.status = status
	s.ResponseWriter.WriteHeader(status)
}

// Caller returns the authenticated caller the router stored in the request.
func Caller(r *http.Request) auth.Principal {
	principal, _ := auth.PrincipalFrom(r.Context())
	return principal
}
