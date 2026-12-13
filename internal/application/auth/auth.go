// Package auth establishes who is calling the platform: a service account, or a person
// federated through a workforce pool.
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

// Principal is an authenticated caller. A service account is identified by its email and by
// the unique id that tells it apart from an earlier account of the same name; a federated
// person by its pool and subject, and by the UID that tells its pool apart from an earlier pool
// of the same id. A federated person also carries the groups and attributes its provider
// mapped when its token was issued.
type Principal struct {
	Kind iam.IdentityKind
	// Email is the email of a service account; empty for a federated person.
	Email string
	// UniqueID is the unique id of a service account, or the UID of the pool of a federated person.
	UniqueID    string
	Pool        string
	Subject     string
	Groups      []string
	Attributes  map[string]string
	DisplayName string
}

// Identity returns the caller as authorization sees it.
func (p Principal) Identity() iam.Identity {
	return iam.Identity{
		Kind: p.Kind, Email: p.Email, UniqueID: p.UniqueID,
		Pool: p.Pool, Subject: p.Subject, Groups: p.Groups, Attributes: p.Attributes,
	}
}

// Member returns the policy member naming the caller itself: "serviceAccount:<email>", or the
// principal identifier of a federated person.
func (p Principal) Member() string { return p.Identity().Member() }

// Username is how the caller is shown to clients: the email of a service account, as Google
// shows it, or the principal identifier of a federated person.
func (p Principal) Username() string {
	if p.Kind == iam.WorkforceIdentity {
		return p.Member()
	}
	return p.Email
}

// Claims names the service account key a token derives from.
type Claims struct {
	Email string
	KeyID string
}

// WorkforceClaims is what a federated access token carries: the person, the pool and provider
// it was issued through, and what the provider's attribute mapping produced.
type WorkforceClaims struct {
	Pool string
	// PoolUID pins the token to one incarnation of its pool.
	PoolUID  string
	Provider string
	// ProviderUID pins the token to one incarnation of its provider.
	ProviderUID string
	Subject     string
	Groups      []string
	Attributes  map[string]string
	DisplayName string
}

// ParsedToken is a verified platform access token: Claims for a service account, Workforce for
// a federated person.
type ParsedToken struct {
	Kind      iam.IdentityKind
	Claims    Claims
	Workforce WorkforceClaims
	// Issuer, IssuedAt and ExpiresAt are the registered claims of the token.
	Issuer    string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// TokenInfo describes a federated access token that authenticates its caller right now.
type TokenInfo struct {
	Principal Principal
	Issuer    string
	IssuedAt  time.Time
	ExpiresAt time.Time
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
	// IssueWorkforceToken signs an access token for a federated person, valid for the lifetime:
	// the session duration of its pool.
	IssueWorkforceToken(claims WorkforceClaims, lifetime time.Duration, now time.Time) (AccessToken, error)
	// ParseAccessToken verifies a platform token of either kind; it returns ErrForeignToken for
	// any other token.
	ParseAccessToken(token string, now time.Time) (ParsedToken, error)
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

// WorkforcePoolReader and WorkforceProviderReader are the lookups a federated credential check
// needs.
type (
	WorkforcePoolReader interface {
		Get(ctx context.Context, poolID string) (iam.WorkforcePool, error)
	}
	WorkforceProviderReader interface {
		Get(ctx context.Context, poolID, providerID string) (iam.WorkforcePoolProvider, error)
	}
)

// Service exchanges assertions for access tokens and authenticates bearer credentials.
type Service struct {
	Accounts  ServiceAccountReader
	Keys      KeyReader
	Projects  ProjectReader
	Pools     WorkforcePoolReader
	Providers WorkforceProviderReader
	Codec     TokenCodec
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

// Authenticate identifies the caller of an API method of the given service from a bearer
// credential: an access token issued by Exchange, a federated access token, or a JWT
// self-signed with a service account key.
func (s *Service) Authenticate(ctx context.Context, bearer, service string) (Principal, error) {
	var (
		principal Principal
		account   iam.ServiceAccount
	)
	parsed, err := s.Codec.ParseAccessToken(bearer, s.Now())
	switch {
	case errors.Is(err, ErrForeignToken):
		audiences := []string{s.ExternalURL, s.ExternalURL + "/", s.ExternalURL + "/" + service + "/"}
		_, account, err = s.verifySigned(ctx, bearer, JWTCheck{Audiences: audiences, RequireSubject: true})
		principal = accountPrincipal(account)
	case err == nil && parsed.Kind == iam.WorkforceIdentity:
		principal, err = s.resolveWorkforce(ctx, parsed.Workforce)
	case err == nil:
		_, account, err = s.resolveKey(ctx, parsed.Claims)
		principal = accountPrincipal(account)
	}
	if err != nil {
		return Principal{}, asUnauthenticated(err)
	}
	return principal, nil
}

// DescribeWorkforceToken checks a federated access token exactly as Authenticate would and
// describes it. Any other credential, valid or not, is refused as UNAUTHENTICATED.
func (s *Service) DescribeWorkforceToken(ctx context.Context, token string) (TokenInfo, error) {
	parsed, err := s.Codec.ParseAccessToken(token, s.Now())
	if err == nil && parsed.Kind != iam.WorkforceIdentity {
		err = refused(errors.New("not a federated access token"))
	}
	var principal Principal
	if err == nil {
		principal, err = s.resolveWorkforce(ctx, parsed.Workforce)
	}
	if err != nil {
		return TokenInfo{}, asUnauthenticated(err)
	}
	return TokenInfo{Principal: principal, Issuer: parsed.Issuer, IssuedAt: parsed.IssuedAt, ExpiresAt: parsed.ExpiresAt}, nil
}

func accountPrincipal(account iam.ServiceAccount) Principal {
	return Principal{Email: account.Email(), UniqueID: account.UniqueID}
}

// resolveWorkforce is the federated counterpart of resolveKey: a token is honoured only while
// the very pool it was issued in exists and is enabled, and while the very provider it was
// issued through exists in that pool and is enabled. A pool or a provider created again under
// the same id has another UID and honours none of the tokens of the deleted one, and a provider
// left over from a deleted pool serves no pool created again.
func (s *Service) resolveWorkforce(ctx context.Context, claims WorkforceClaims) (Principal, error) {
	pool, err := s.Pools.Get(ctx, claims.Pool)
	if err != nil {
		return Principal{}, missingAsUnknown(err)
	}
	if pool.UID == "" || pool.UID != claims.PoolUID {
		return Principal{}, refused(errors.New("token belongs to a deleted workforce pool of the same id"))
	}
	if pool.Disabled {
		return Principal{}, refused(errors.New("workforce pool is disabled"))
	}
	provider, err := s.Providers.Get(ctx, claims.Pool, claims.Provider)
	if err != nil {
		return Principal{}, missingAsUnknown(err)
	}
	if !provider.BelongsTo(pool) {
		return Principal{}, refused(errors.New("provider is left over from a deleted workforce pool of the same id"))
	}
	if provider.UID == "" || provider.UID != claims.ProviderUID {
		return Principal{}, refused(errors.New("token was issued through a deleted provider of the same id"))
	}
	if provider.Disabled {
		return Principal{}, refused(errors.New("workforce pool provider is disabled"))
	}
	return Principal{
		Kind: iam.WorkforceIdentity, UniqueID: pool.UID, Pool: claims.Pool, Subject: claims.Subject,
		Groups: claims.Groups, Attributes: claims.Attributes, DisplayName: claims.DisplayName,
	}, nil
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
