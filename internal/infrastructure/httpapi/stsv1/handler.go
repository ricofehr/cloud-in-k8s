// Package stsv1 serves the endpoints of the Google Security Token Service v1 the platform
// implements: the token exchange and the introspection of a token. Neither takes a bearer
// credential, and both answer in the OAuth 2.0 format, as the platform's /token does.
package stsv1

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/ricofehr/cloud-in-k8s/internal/application/sts"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const (
	// ServiceName is the path prefix of the service.
	ServiceName    = "sts"
	tokenPath      = "/v1/token"
	introspectPath = "/v1/introspect"
	// maxBodyBytes bounds a request body, as the platform's /token does.
	maxBodyBytes = 1 << 20
	contentJSON  = "application/json"
	bearerType   = "Bearer"
)

// Routes lists the methods of the service. They take no credential.
func Routes() []httpapi.Route {
	return []httpapi.Route{
		httpapi.Post(tokenPath, "Exchange an ID token of a workforce pool provider for an access token valid for the session duration of the pool").
			WithoutCredential("an ID token signed by an enabled provider of an enabled workforce pool"),
		httpapi.Post(introspectPath, "Say whether a federated access token is active, and to whom it was issued").WithoutCredential(""),
	}
}

// Handler serves the Security Token Service.
type Handler struct {
	STS *sts.Service
}

// Public returns the handlers of the service by their full path, for the router's endpoints
// that take no credential.
func (h *Handler) Public() map[string]http.Handler {
	return map[string]http.Handler{
		"/" + ServiceName + tokenPath:      http.HandlerFunc(h.token),
		"/" + ServiceName + introspectPath: http.HandlerFunc(h.introspect),
	}
}

type tokenResponse struct {
	AccessToken     string `json:"access_token"`
	IssuedTokenType string `json:"issued_token_type"`
	TokenType       string `json:"token_type"`
	ExpiresIn       int    `json:"expires_in"`
}

type oauthError struct {
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

// The description of every refused identity: one sentence, whatever the reason.
const notAccepted = "the subject token is not accepted for this audience"

// token implements the token exchange. Client authentication, which Google's clients send with
// their own public client id, is accepted and ignored, and so are the scopes and options.
func (h *Handler) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpapi.WriteUnmatched(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	parameters, err := readParameters(w, r)
	if err != nil {
		httpapi.WriteJSON(w, http.StatusBadRequest, oauthError{"invalid_request", err.Error()})
		return
	}
	issued, err := h.STS.Exchange(r.Context(), sts.ExchangeRequest{
		GrantType: parameters["grant_type"], Audience: parameters["audience"], SubjectToken: parameters["subject_token"],
		SubjectTokenType: parameters["subject_token_type"], RequestedTokenType: parameters["requested_token_type"],
	})
	var requestError *sts.RequestError
	switch {
	case errors.Is(err, sts.ErrUnsupportedGrantType):
		httpapi.WriteJSON(w, http.StatusBadRequest, oauthError{"unsupported_grant_type", "only " + sts.GrantTypeTokenExchange + " is supported"})
	case errors.As(err, &requestError):
		httpapi.WriteJSON(w, http.StatusBadRequest, oauthError{"invalid_request", requestError.Description})
	case errors.Is(err, sts.ErrInvalidGrant):
		slog.InfoContext(r.Context(), "token exchange refused", "reason", loggedReason(err))
		httpapi.WriteJSON(w, http.StatusBadRequest, oauthError{"invalid_grant", notAccepted})
	case errors.Is(err, sts.ErrIssuerUnavailable):
		slog.WarnContext(r.Context(), "token exchange failed: identity provider unreachable", "reason", loggedReason(err))
		httpapi.WriteJSON(w, http.StatusServiceUnavailable, oauthError{"temporarily_unavailable", "the identity provider could not be reached, retry later"})
	case err != nil:
		slog.ErrorContext(r.Context(), "token exchange failed", "cause", loggedReason(err))
		httpapi.WriteJSON(w, http.StatusInternalServerError, oauthError{"server_error", "the token could not be issued"})
	default:
		httpapi.WriteJSON(w, http.StatusOK, tokenResponse{
			AccessToken: issued.Value, IssuedTokenType: sts.TokenTypeAccessToken, TokenType: bearerType,
			ExpiresIn: int(issued.Lifetime.Seconds()),
		})
	}
}

type introspection struct {
	Active    bool   `json:"active"`
	Username  string `json:"username,omitempty"`
	Expiry    int64  `json:"exp,omitempty"`
	IssuedAt  int64  `json:"iat,omitempty"`
	Issuer    string `json:"iss,omitempty"`
	TokenType string `json:"token_type,omitempty"`
}

// introspect describes the posted token. Whatever is wrong with the request or the token, the
// answer is only that it is not active.
func (h *Handler) introspect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpapi.WriteUnmatched(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	parameters, err := readParameters(w, r)
	if err != nil {
		httpapi.WriteJSON(w, http.StatusOK, introspection{})
		return
	}
	described, err := h.STS.Introspect(r.Context(), parameters["token"])
	switch {
	case err != nil:
		slog.ErrorContext(r.Context(), "token introspection failed", "cause", err.Error())
		httpapi.WriteJSON(w, http.StatusInternalServerError, oauthError{"server_error", "the token could not be described"})
	case !described.Active:
		httpapi.WriteJSON(w, http.StatusOK, introspection{})
	default:
		httpapi.WriteJSON(w, http.StatusOK, introspection{
			Active: true, Username: described.Username, Expiry: unix(described.ExpiresAt), IssuedAt: unix(described.IssuedAt),
			Issuer: described.Issuer, TokenType: bearerType,
		})
	}
}

// maxLoggedReasonBytes bounds the reason a refused exchange is logged with: it quotes claims of
// the ID token, such as its issuer and audience, which the caller chooses freely.
const maxLoggedReasonBytes = 300

// loggedReason is the reason of a failed exchange as logged, cut to maxLoggedReasonBytes at a
// character boundary.
func loggedReason(err error) string {
	reason := err.Error()
	if len(reason) <= maxLoggedReasonBytes {
		return reason
	}
	cut := maxLoggedReasonBytes
	for cut > 0 && !utf8.RuneStart(reason[cut]) {
		cut--
	}
	return reason[:cut] + "… (truncated)"
}

func unix(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.Unix()
}

// errUnreadable describes a body that is neither a form nor a JSON object.
var errUnreadable = errors.New("the request body must be a form or a JSON object whose parameters are strings, of at most 1 MiB")

// readParameters are the parameters the endpoints read. In a JSON body they may also be
// written in Google's camelCase.
var readParameterNames = map[string]string{
	"grant_type": "grant_type", "grantType": "grant_type",
	"audience":      "audience",
	"subject_token": "subject_token", "subjectToken": "subject_token",
	"subject_token_type": "subject_token_type", "subjectTokenType": "subject_token_type",
	"requested_token_type": "requested_token_type", "requestedTokenType": "requested_token_type",
	"token": "token",
}

// readParameters reads the parameters of a request from its body, a form or a JSON object.
// Parameters in the query string are ignored: a token there would end up in logs.
func readParameters(w http.ResponseWriter, r *http.Request) (map[string]string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && mediaType == contentJSON {
		var fields map[string]any
		if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
			return nil, errUnreadable
		}
		parameters := map[string]string{}
		for field, value := range fields {
			name, read := readParameterNames[field]
			if !read {
				continue
			}
			text, isString := value.(string)
			if !isString {
				return nil, errUnreadable
			}
			// Both spellings of one parameter would leave the winner to the order of a map.
			if _, given := parameters[name]; given {
				return nil, fmt.Errorf("the parameter %s is given twice, in snake_case and in camelCase", name)
			}
			parameters[name] = text
		}
		return parameters, nil
	}
	if err := r.ParseForm(); err != nil {
		return nil, errUnreadable
	}
	parameters := map[string]string{}
	for name := range r.PostForm {
		parameters[name] = r.PostForm.Get(name)
	}
	return parameters, nil
}
