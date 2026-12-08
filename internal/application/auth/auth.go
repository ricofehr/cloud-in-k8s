// Package auth establishes which service account is calling the platform.
package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

// GoogleTokenAudience is the audience Google's auth libraries put in every assertion, whatever
// the token_uri of the key file. Accepting it is what lets unmodified clients authenticate.
const GoogleTokenAudience = "https://oauth2.googleapis.com/token"

var (
	// ErrInvalidGrant is returned for every assertion that cannot be exchanged, whatever the cause,
	// so the token endpoint does not disclose which accounts or keys exist.
	ErrInvalidGrant = errors.New("invalid grant")
	// ErrForeignToken is returned by a TokenCodec for a token the platform did not issue.
	ErrForeignToken = errors.New("token not issued by the platform")

	errUnknownCredential = errors.New("unknown or revoked credential")
)

// Principal is an authenticated caller: a service account, identified by its email and by the
// unique id that tells it apart from an earlier account of the same name.
type Principal struct {
	Email    string
	UniqueID string
}

// Identity returns the caller as authorization sees it.
func (p Principal) Identity() iam.Identity {
	return iam.Identity{Email: p.Email, UniqueID: p.UniqueID}
}

// Claims names the service account key a token derives from.
type Claims struct {
	Email string
	KeyID string
}

// JWTCheck lists what a service-account-signed JWT must satisfy besides its signature.
type JWTCheck struct {
	Audiences []string
	// RequireSubject demands that the subject equals the issuer, as in a self-signed access token.
	RequireSubject bool
}

// AccessToken is a bearer token issued by the platform.
type AccessToken struct {
	Value    string
	Lifetime time.Duration
}

// TokenCodec signs and verifies tokens.
type TokenCodec interface {
	IssueAccessToken(claims Claims, now time.Time) (AccessToken, error)
	// ParseAccessToken verifies a platform token; it returns ErrForeignToken for any other token.
	ParseAccessToken(token string, now time.Time) (Claims, error)
	// PeekServiceAccountJWT reads, without verifying anything, which key claims to have signed a JWT.
	PeekServiceAccountJWT(token string) (Claims, error)
	VerifyServiceAccountJWT(token string, certificatePEM []byte, check JWTCheck, now time.Time) error
}

// ServiceAccountReader, KeyReader and ProjectReader are the lookups a credential check needs.
type (
	ServiceAccountReader interface {
		Get(ctx context.Context, projectID, accountID string) (iam.ServiceAccount, error)
	}
	KeyReader interface {
		Get(ctx context.Context, projectID, accountID, keyID string) (iam.Key, error)
	}
	ProjectReader interface {
		Get(ctx context.Context, projectID string) (resourcemanager.Project, error)
	}
)

// Service exchanges assertions for access tokens and authenticates bearer credentials.
type Service struct {
	Accounts ServiceAccountReader
	Keys     KeyReader
	Projects ProjectReader
	Codec    TokenCodec
	// ExternalURL is the public base URL of the gateway, without trailing slash.
	ExternalURL string
	Now         func() time.Time
}

// TokenURL is the address of the OAuth 2.0 token endpoint written into key files.
func (s *Service) TokenURL() string { return s.ExternalURL + "/token" }

// Exchange implements the JWT-bearer grant: an assertion signed with a service account key
// buys an access token.
func (s *Service) Exchange(ctx context.Context, assertion string) (AccessToken, error) {
	claims, _, err := s.verifySigned(ctx, assertion, JWTCheck{Audiences: []string{s.TokenURL(), GoogleTokenAudience}})
	if err != nil {
		return AccessToken{}, asInvalidGrant(err)
	}
	return s.Codec.IssueAccessToken(claims, s.Now())
}

// Authenticate identifies the caller of an API method of the given service from a bearer credential:
// either an access token issued by Exchange or a JWT self-signed with a service account key.
func (s *Service) Authenticate(ctx context.Context, bearer, service string) (Principal, error) {
	var account iam.ServiceAccount
	claims, err := s.Codec.ParseAccessToken(bearer, s.Now())
	switch {
	case errors.Is(err, ErrForeignToken):
		audiences := []string{s.ExternalURL, s.ExternalURL + "/", s.ExternalURL + "/" + service + "/"}
		_, account, err = s.verifySigned(ctx, bearer, JWTCheck{Audiences: audiences, RequireSubject: true})
	case err == nil:
		_, account, err = s.resolveKey(ctx, claims)
	}
	if err != nil {
		return Principal{}, asUnauthenticated(err)
	}
	return Principal{Email: account.Email(), UniqueID: account.UniqueID}, nil
}

func (s *Service) verifySigned(ctx context.Context, token string, check JWTCheck) (Claims, iam.ServiceAccount, error) {
	claims, err := s.Codec.PeekServiceAccountJWT(token)
	if err != nil {
		return Claims{}, iam.ServiceAccount{}, refused(err)
	}
	key, account, err := s.resolveKey(ctx, claims)
	if err != nil {
		return Claims{}, iam.ServiceAccount{}, err
	}
	if err := s.Codec.VerifyServiceAccountJWT(token, key.CertificatePEM, check, s.Now()); err != nil {
		return Claims{}, iam.ServiceAccount{}, refused(err)
	}
	return claims, account, nil
}

// resolveKey returns the key behind a credential and its account, provided the project is
// active, the account is enabled, and the key is valid and was issued to this very account
// rather than to an earlier one of the same name. This is what makes revocation immediate.
func (s *Service) resolveKey(ctx context.Context, claims Claims) (iam.Key, iam.ServiceAccount, error) {
	accountID, projectID, ok := iam.ParseEmail(claims.Email)
	if !ok || claims.KeyID == "" {
		return iam.Key{}, iam.ServiceAccount{}, errUnknownCredential
	}
	project, err := s.Projects.Get(ctx, projectID)
	if err != nil {
		return iam.Key{}, iam.ServiceAccount{}, missingAsUnknown(err)
	}
	if project.State != resourcemanager.StateActive {
		return iam.Key{}, iam.ServiceAccount{}, refused(errors.New("project is not active"))
	}
	account, err := s.Accounts.Get(ctx, projectID, accountID)
	if err != nil {
		return iam.Key{}, iam.ServiceAccount{}, missingAsUnknown(err)
	}
	if account.Disabled {
		return iam.Key{}, iam.ServiceAccount{}, refused(errors.New("service account is disabled"))
	}
	key, err := s.Keys.Get(ctx, projectID, accountID, claims.KeyID)
	if err != nil {
		return iam.Key{}, iam.ServiceAccount{}, missingAsUnknown(err)
	}
	if key.AccountUniqueID != account.UniqueID {
		return iam.Key{}, iam.ServiceAccount{}, refused(errors.New("key belongs to a deleted account of the same name"))
	}
	if !key.UsableAt(s.Now()) {
		return iam.Key{}, iam.ServiceAccount{}, refused(errors.New("key is outside its validity period"))
	}
	return key, account, nil
}

// refused marks a credential as unusable while keeping the reason for the server's logs.
func refused(reason error) error {
	return fmt.Errorf("%w: %w", errUnknownCredential, reason)
}

func missingAsUnknown(err error) error {
	if apierror.Is(err, apierror.NotFound) {
		return refused(err)
	}
	return err
}

// asInvalidGrant hides why an assertion was refused behind the one error clients may see; the
// reason stays in the chain for the server's logs.
func asInvalidGrant(err error) error {
	if errors.Is(err, errUnknownCredential) {
		return fmt.Errorf("%w: %w", ErrInvalidGrant, err)
	}
	return err
}

func asUnauthenticated(err error) error {
	if errors.Is(err, errUnknownCredential) || errors.Is(err, ErrForeignToken) {
		return apierror.New(apierror.Unauthenticated, "request had invalid authentication credentials")
	}
	var apiErr *apierror.Error
	if errors.As(err, &apiErr) {
		return err
	}
	return apierror.New(apierror.Unauthenticated, "request had invalid authentication credentials")
}

type principalKey struct{}

// WithPrincipal stores the authenticated caller in the request context.
func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, principal)
}

// PrincipalFrom returns the authenticated caller of a request.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	principal, ok := ctx.Value(principalKey{}).(Principal)
	return principal, ok
}
