// Package sts holds the use cases of the Security Token Service: the exchange of an ID token
// issued by a workforce pool's provider for a platform access token, and the introspection of
// such a token.
package sts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
)

// The values of Google's token-exchange grant (RFC 8693) the service accepts.
const (
	GrantTypeTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"
	TokenTypeIDToken       = "urn:ietf:params:oauth:token-type:id_token"
	TokenTypeJWT           = "urn:ietf:params:oauth:token-type:jwt"
	TokenTypeAccessToken   = "urn:ietf:params:oauth:token-type:access_token"
)

var (
	// ErrUnsupportedGrantType is returned for any grant other than the token exchange.
	ErrUnsupportedGrantType = errors.New("unsupported grant type")
	// ErrInvalidGrant is returned for every reason an identity is not accepted, so that clients
	// cannot tell an unknown pool from a disabled provider or from a token that does not
	// verify. The reason is wrapped for the server's logs.
	ErrInvalidGrant = errors.New("the identity is not accepted")
	// ErrIssuerUnavailable says the keys of a provider could not be obtained from its issuer.
	ErrIssuerUnavailable = errors.New("the issuer of the provider could not be reached")
)

// RequestError is a token exchange request the service does not serve, described for the
// client.
type RequestError struct {
	Description string
}

func (e *RequestError) Error() string { return "invalid request: " + e.Description }

func invalidRequest(format string, args ...any) error {
	return &RequestError{Description: fmt.Sprintf(format, args...)}
}

func notAccepted(reason error) error {
	return fmt.Errorf("%w: %w", ErrInvalidGrant, reason)
}

// IDTokenVerifier checks an ID token against a provider: signed by one of the provider's keys,
// issued by its issuer, for an audience holding its client id, not expired. It returns the
// claims of the token. An error wrapping ErrIssuerUnavailable says the keys could not be
// obtained; any other error, that the token does not verify. No error holds the token.
type IDTokenVerifier interface {
	Verify(ctx context.Context, provider iam.WorkforcePoolProvider, rawToken string) (map[string]any, error)
}

// PoolReader and ProviderReader are the lookups an exchange needs.
type (
	PoolReader interface {
		Get(ctx context.Context, poolID string) (iam.WorkforcePool, error)
	}
	ProviderReader interface {
		Get(ctx context.Context, poolID, providerID string) (iam.WorkforcePoolProvider, error)
	}
)

// TokenIssuer signs federated access tokens.
type TokenIssuer interface {
	IssueWorkforceToken(claims auth.WorkforceClaims, lifetime time.Duration, now time.Time) (auth.AccessToken, error)
}

// TokenDescriber checks a federated access token as a bearer credential is checked.
type TokenDescriber interface {
	DescribeWorkforceToken(ctx context.Context, token string) (auth.TokenInfo, error)
}

// ExchangeRequest holds the parameters of a token exchange the service reads; the others,
// such as the scopes and options Google's client libraries send, change nothing.
type ExchangeRequest struct {
	GrantType          string
	Audience           string
	SubjectToken       string
	SubjectTokenType   string
	RequestedTokenType string
}

// Service implements the Security Token Service.
type Service struct {
	Pools     PoolReader
	Providers ProviderReader
	Verifier  IDTokenVerifier
	Issuer    TokenIssuer
	Tokens    TokenDescriber
	Now       func() time.Time
}

// Exchange buys a platform access token with an ID token of an enabled provider of an enabled
// pool. The token lasts the session duration of the pool.
func (s *Service) Exchange(ctx context.Context, request ExchangeRequest) (auth.AccessToken, error) {
	poolID, providerID, err := checkRequest(&request)
	if err != nil {
		return auth.AccessToken{}, err
	}
	pool, err := s.Pools.Get(ctx, poolID)
	if err != nil {
		return auth.AccessToken{}, missingAsNotAccepted(err)
	}
	if pool.Disabled {
		return auth.AccessToken{}, notAccepted(fmt.Errorf("workforce pool %s is disabled", poolID))
	}
	provider, err := s.Providers.Get(ctx, poolID, providerID)
	if err != nil {
		return auth.AccessToken{}, missingAsNotAccepted(err)
	}
	if !provider.BelongsTo(pool) {
		return auth.AccessToken{}, notAccepted(fmt.Errorf("provider %s is left over from a deleted workforce pool %s", providerID, poolID))
	}
	if provider.Disabled {
		return auth.AccessToken{}, notAccepted(fmt.Errorf("provider %s of workforce pool %s is disabled", providerID, poolID))
	}
	claims, err := s.Verifier.Verify(ctx, provider, request.SubjectToken)
	if errors.Is(err, ErrIssuerUnavailable) {
		return auth.AccessToken{}, err
	}
	if err != nil {
		return auth.AccessToken{}, notAccepted(fmt.Errorf("the ID token does not verify against provider %s of pool %s: %w", providerID, poolID, err))
	}
	mapped, err := iam.MapClaims(provider.AttributeMapping, claims)
	if err != nil {
		return auth.AccessToken{}, notAccepted(fmt.Errorf("provider %s of pool %s: %w", providerID, poolID, err))
	}
	lifetime := pool.SessionDuration
	if lifetime == 0 {
		lifetime = iam.DefaultSessionDuration
	}
	return s.Issuer.IssueWorkforceToken(auth.WorkforceClaims{
		Pool: poolID, PoolUID: pool.UID, Provider: providerID, ProviderUID: provider.UID, Subject: mapped.Subject,
		Groups: mapped.Groups, Attributes: mapped.Attributes, DisplayName: mapped.DisplayName,
	}, lifetime, s.Now())
}

// checkRequest refuses what the service does not serve and returns the pool and provider the
// audience names. It trims the subject token, which clients reading it from a file send with a
// trailing newline.
func checkRequest(request *ExchangeRequest) (poolID, providerID string, err error) {
	if request.GrantType != GrantTypeTokenExchange {
		return "", "", ErrUnsupportedGrantType
	}
	if request.SubjectTokenType != TokenTypeIDToken && request.SubjectTokenType != TokenTypeJWT {
		return "", "", invalidRequest("subject_token_type must be %s or %s", TokenTypeIDToken, TokenTypeJWT)
	}
	if request.RequestedTokenType != "" && request.RequestedTokenType != TokenTypeAccessToken {
		return "", "", invalidRequest("requested_token_type must be %s", TokenTypeAccessToken)
	}
	request.SubjectToken = strings.TrimSpace(request.SubjectToken)
	if request.SubjectToken == "" {
		return "", "", invalidRequest("subject_token is required")
	}
	poolID, providerID, isProvider := iam.ParseWorkforceProviderAudience(request.Audience)
	if !isProvider {
		return "", "", invalidRequest("audience must name a workforce pool provider, %s",
			iam.WorkforceProviderAudience("<pool>", "<provider>"))
	}
	return poolID, providerID, nil
}

func missingAsNotAccepted(err error) error {
	if apierror.Is(err, apierror.NotFound) {
		return notAccepted(err)
	}
	return err
}

// Introspection describes a token: only whether it is active, unless it is.
type Introspection struct {
	Active bool
	// Username is the principal identifier of the person the token was issued to.
	Username  string
	Issuer    string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// Introspect says whether a token is a federated access token that authenticates its caller
// right now, and if so to whom it was issued. Anything else, a valid service account token
// included, is inactive.
func (s *Service) Introspect(ctx context.Context, token string) (Introspection, error) {
	info, err := s.Tokens.DescribeWorkforceToken(ctx, strings.TrimSpace(token))
	if apierror.Is(err, apierror.Unauthenticated) {
		return Introspection{}, nil
	}
	if err != nil {
		return Introspection{}, err
	}
	return Introspection{
		Active: true, Username: info.Principal.Username(), Issuer: info.Issuer, IssuedAt: info.IssuedAt, ExpiresAt: info.ExpiresAt,
	}, nil
}
