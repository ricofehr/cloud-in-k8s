package auth_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domainiam "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/token"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/token/tokentest"
)

const (
	externalURL = "https://cloud.example.test"
	projectID   = "demo-project"
	accountID   = "builder"
	uniqueID    = "100000000000000000001"
	poolID      = "people"
	providerID  = "corp-idp"
)

var (
	now   = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	email = domainiam.Email(accountID, projectID)
)

type fixture struct {
	service  *auth.Service
	memory   *apptest.Memory
	codec    *token.Codec
	key      iam.GeneratedKey
	pool     domainiam.WorkforcePool
	provider domainiam.WorkforcePoolProvider
	clock    time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	signingKey, err := token.NewSigningKey()
	if err != nil {
		t.Fatal(err)
	}
	codec, err := token.NewCodec(signingKey)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{memory: apptest.NewMemory(), codec: codec, clock: now}
	f.service = &auth.Service{
		Accounts: f.memory.Accounts, Keys: f.memory.Keys, Projects: f.memory.Projects,
		Pools: f.memory.Pools, Providers: f.memory.Providers,
		Codec: codec, ExternalURL: externalURL, Now: func() time.Time { return f.clock },
	}
	f.pool, err = f.memory.Pools.Create(ctx, domainiam.WorkforcePool{ID: poolID, Parent: "organizations/0"})
	if err != nil {
		t.Fatal(err)
	}
	f.provider, err = f.memory.Providers.Create(ctx, domainiam.WorkforcePoolProvider{Pool: poolID, ID: providerID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.memory.Projects.Create(ctx, resourcemanager.Project{ID: projectID}); err != nil {
		t.Fatal(err)
	}
	f.memory.Activate(projectID)
	account := domainiam.ServiceAccount{ProjectID: projectID, AccountID: accountID, UniqueID: uniqueID}
	if _, err := f.memory.Accounts.Create(ctx, account); err != nil {
		t.Fatal(err)
	}
	f.key, err = token.KeyGenerator{}.Generate(email, now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.memory.Keys.Create(ctx, domainiam.Key{
		ProjectID: projectID, AccountID: accountID, AccountUniqueID: uniqueID, ID: f.key.ID,
		CertificatePEM: f.key.CertificatePEM, ValidAfter: f.key.ValidAfter, ValidBefore: f.key.ValidBefore,
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) assertion(t *testing.T, change func(*tokentest.JWT)) string {
	spec := tokentest.JWT{KeyID: f.key.ID, Issuer: email, Audience: externalURL + "/token", IssuedAt: now, Lifetime: time.Hour}
	if change != nil {
		change(&spec)
	}
	return tokentest.Sign(t, f.key.PrivateKeyPEM, spec)
}

func (f *fixture) accessToken(t *testing.T) string {
	t.Helper()
	accessToken, err := f.service.Exchange(context.Background(), f.assertion(t, nil))
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	return accessToken.Value
}

func TestExchangeAndAuthenticate(t *testing.T) {
	f := newFixture(t)
	principal, err := f.service.Authenticate(context.Background(), f.accessToken(t), "iam")
	if err != nil || principal.Email != email || principal.UniqueID != uniqueID {
		t.Fatalf("got %+v, %v", principal, err)
	}
}

func TestExchangeAcceptsGoogleTokenAudience(t *testing.T) {
	f := newFixture(t)
	assertion := f.assertion(t, func(j *tokentest.JWT) { j.Audience = auth.GoogleTokenAudience })
	if _, err := f.service.Exchange(context.Background(), assertion); err != nil {
		t.Errorf("assertion built by a Google auth library refused: %v", err)
	}
	_, err := f.service.Authenticate(context.Background(), assertion, "iam")
	if !apierror.Is(err, apierror.Unauthenticated) {
		t.Errorf("an assertion was accepted as a bearer credential: %v", err)
	}
}

func TestExchangeRejectsWithOneError(t *testing.T) {
	f := newFixture(t)
	other, err := token.KeyGenerator{}.Generate(email, now)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"garbage":         "garbage",
		"wrong audience":  f.assertion(t, func(j *tokentest.JWT) { j.Audience = externalURL + "/iam/" }),
		"expired":         f.assertion(t, func(j *tokentest.JWT) { j.IssuedAt = now.Add(-2 * time.Hour) }),
		"unknown key":     f.assertion(t, func(j *tokentest.JWT) { j.KeyID = "0000" }),
		"unknown account": f.assertion(t, func(j *tokentest.JWT) { j.Issuer = "nobody@demo-project.iam.gserviceaccount.com" }),
		"unknown project": f.assertion(t, func(j *tokentest.JWT) { j.Issuer = "builder@other-project.iam.gserviceaccount.com" }),
		"not an sa email": f.assertion(t, func(j *tokentest.JWT) { j.Issuer = "someone@example.com" }),
		"missing key id":  f.assertion(t, func(j *tokentest.JWT) { j.KeyID = "" }),
		"bad signature": tokentest.Sign(t, other.PrivateKeyPEM, tokentest.JWT{
			KeyID: f.key.ID, Issuer: email, Audience: externalURL + "/token", IssuedAt: now, Lifetime: time.Hour,
		}),
	}
	for name, assertion := range cases {
		if _, err := f.service.Exchange(context.Background(), assertion); !errors.Is(err, auth.ErrInvalidGrant) {
			t.Errorf("%s: got %v, want ErrInvalidGrant", name, err)
		}
	}
}

func TestAuthenticateSelfSigned(t *testing.T) {
	f := newFixture(t)
	selfSigned := func(audience string) string {
		return tokentest.Sign(t, f.key.PrivateKeyPEM, tokentest.JWT{
			KeyID: f.key.ID, Issuer: email, Subject: email, Audience: audience, IssuedAt: now, Lifetime: time.Hour,
		})
	}
	for _, audience := range []string{externalURL + "/iam/", externalURL + "/", externalURL} {
		if _, err := f.service.Authenticate(context.Background(), selfSigned(audience), "iam"); err != nil {
			t.Errorf("audience %q rejected: %v", audience, err)
		}
	}
	for _, audience := range []string{externalURL + "/cloudresourcemanager/", "https://iam.googleapis.com/", externalURL + "/token"} {
		_, err := f.service.Authenticate(context.Background(), selfSigned(audience), "iam")
		if !apierror.Is(err, apierror.Unauthenticated) {
			t.Errorf("audience %q: got %v, want UNAUTHENTICATED", audience, err)
		}
	}
}

func TestAuthenticateRejectsExpiredAndForged(t *testing.T) {
	f := newFixture(t)
	accessToken := f.accessToken(t)
	for name, bearer := range map[string]string{"forged": accessToken + "x", "garbage": "ya29.garbage", "empty": ""} {
		if _, err := f.service.Authenticate(context.Background(), bearer, "iam"); !apierror.Is(err, apierror.Unauthenticated) {
			t.Errorf("%s: got %v, want UNAUTHENTICATED", name, err)
		}
	}
	f.clock = now.Add(61 * time.Minute)
	if _, err := f.service.Authenticate(context.Background(), accessToken, "iam"); !apierror.Is(err, apierror.Unauthenticated) {
		t.Errorf("expired token: got %v, want UNAUTHENTICATED", err)
	}
}

func TestRevocation(t *testing.T) {
	ctx := context.Background()
	revocations := map[string]func(*fixture) error{
		"key deleted": func(f *fixture) error { return f.memory.Keys.Delete(ctx, projectID, accountID, f.key.ID) },
		"account disabled": func(f *fixture) error {
			_, err := f.memory.Accounts.Update(ctx, projectID, accountID, func(account *domainiam.ServiceAccount) error {
				account.Disabled = true
				return nil
			})
			return err
		},
		"account deleted and created again": func(f *fixture) error {
			if err := f.memory.Accounts.Delete(ctx, projectID, accountID); err != nil {
				return err
			}
			recreated := domainiam.ServiceAccount{ProjectID: projectID, AccountID: accountID, UniqueID: "100000000000000000099"}
			_, err := f.memory.Accounts.Create(ctx, recreated)
			return err
		},
		"project not active": func(f *fixture) error {
			_, err := f.memory.Projects.Update(ctx, resourcemanager.Project{ID: projectID, State: resourcemanager.StateUnspecified})
			return err
		},
		"account deleted": func(f *fixture) error { return f.memory.Accounts.Delete(ctx, projectID, accountID) },
		"project deletion requested": func(f *fixture) error {
			_, err := f.memory.Projects.Update(ctx, resourcemanager.Project{ID: projectID, State: resourcemanager.StateDeleteRequested})
			return err
		},
		"project deleted": func(f *fixture) error { return f.memory.Projects.Delete(ctx, projectID) },
	}
	for name, revoke := range revocations {
		f := newFixture(t)
		accessToken := f.accessToken(t)
		if err := revoke(f); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := f.service.Authenticate(ctx, accessToken, "iam"); !apierror.Is(err, apierror.Unauthenticated) {
			t.Errorf("%s: existing token got %v, want UNAUTHENTICATED", name, err)
		}
		if _, err := f.service.Exchange(ctx, f.assertion(t, nil)); !errors.Is(err, auth.ErrInvalidGrant) {
			t.Errorf("%s: new exchange got %v, want ErrInvalidGrant", name, err)
		}
	}
}

func TestKeyOutsideValidity(t *testing.T) {
	f := newFixture(t)
	accessToken := f.accessToken(t)
	f.clock = f.key.ValidBefore.Add(time.Second)
	if _, err := f.service.Authenticate(context.Background(), accessToken, "iam"); !apierror.Is(err, apierror.Unauthenticated) {
		t.Errorf("got %v, want UNAUTHENTICATED", err)
	}
}

// federatedToken issues a federated access token for alice through the pool and provider of
// the fixture, as the token exchange does.
func (f *fixture) federatedToken(t *testing.T) string {
	t.Helper()
	issued, err := f.codec.IssueWorkforceToken(auth.WorkforceClaims{
		Pool: poolID, PoolUID: f.pool.UID, Provider: providerID, ProviderUID: f.provider.UID, Subject: "alice",
		Groups: []string{"admins"}, Attributes: map[string]string{"team": "core"}, DisplayName: "Alice",
	}, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	return issued.Value
}

func TestAuthenticateFederated(t *testing.T) {
	f := newFixture(t)
	principal, err := f.service.Authenticate(context.Background(), f.federatedToken(t), "iam")
	if err != nil {
		t.Fatal(err)
	}
	if principal.Member() != "principal://iam.googleapis.com/locations/global/workforcePools/people/subject/alice" {
		t.Errorf("evaluated as %q", principal.Member())
	}
	if principal.Kind != domainiam.WorkforceIdentity || principal.UniqueID != f.pool.UID || principal.Email != "" ||
		!slices.Equal(principal.Groups, []string{"admins"}) || principal.Attributes["team"] != "core" ||
		principal.DisplayName != "Alice" || principal.Username() != principal.Member() {
		t.Errorf("principal %+v", principal)
	}
}

func TestFederatedTokenStopsWithItsPoolOrProvider(t *testing.T) {
	ctx := context.Background()
	revocations := map[string]func(*fixture) error{
		"provider disabled": func(f *fixture) error {
			_, err := f.memory.Providers.Update(ctx, poolID, providerID, func(p *domainiam.WorkforcePoolProvider) error {
				p.Disabled = true
				return nil
			})
			return err
		},
		"provider deleted": func(f *fixture) error { return f.memory.Providers.DeleteCurrent(ctx, poolID, providerID) },
		"pool disabled": func(f *fixture) error {
			_, err := f.memory.Pools.Update(ctx, poolID, func(p *domainiam.WorkforcePool) error {
				p.Disabled = true
				return nil
			})
			return err
		},
		"pool deleted": func(f *fixture) error { return f.memory.Pools.DeleteCurrent(ctx, poolID) },
		"pool deleted and created again with the same provider": func(f *fixture) error {
			if err := f.memory.Pools.DeleteCurrent(ctx, poolID); err != nil {
				return err
			}
			if _, err := f.memory.Pools.Create(ctx, domainiam.WorkforcePool{ID: poolID, Parent: "organizations/0"}); err != nil {
				return err
			}
			_, err := f.memory.Providers.Create(ctx, domainiam.WorkforcePoolProvider{Pool: poolID, ID: providerID})
			return err
		},
		"provider deleted and created again": func(f *fixture) error {
			if err := f.memory.Providers.DeleteCurrent(ctx, poolID, providerID); err != nil {
				return err
			}
			_, err := f.memory.Providers.Create(ctx, domainiam.WorkforcePoolProvider{Pool: poolID, ID: providerID})
			return err
		},
		"pool created again while its provider was left over": func(f *fixture) error {
			if err := f.memory.Pools.DeleteCurrent(ctx, poolID); err != nil {
				return err
			}
			if _, err := f.memory.Pools.Create(ctx, domainiam.WorkforcePool{ID: poolID, Parent: "organizations/0"}); err != nil {
				return err
			}
			f.memory.Providers.PutLeftover(f.provider)
			return nil
		},
	}
	for name, revoke := range revocations {
		f := newFixture(t)
		bearer := f.federatedToken(t)
		if _, err := f.service.Authenticate(ctx, bearer, "iam"); err != nil {
			t.Fatalf("%s: token refused before the change: %v", name, err)
		}
		if err := revoke(f); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := f.service.Authenticate(ctx, bearer, "iam"); !apierror.Is(err, apierror.Unauthenticated) {
			t.Errorf("%s: got %v, want UNAUTHENTICATED", name, err)
		}
		if _, err := f.service.DescribeWorkforceToken(ctx, bearer); !apierror.Is(err, apierror.Unauthenticated) {
			t.Errorf("%s: introspection got %v, want UNAUTHENTICATED", name, err)
		}
	}
}

// TestLeftoverProviderAuthenticatesNobody presents a token naming the pool created again and a
// provider left over from the deleted pool of the same id: the provider serves no new pool.
func TestLeftoverProviderAuthenticatesNobody(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if err := f.memory.Pools.DeleteCurrent(ctx, poolID); err != nil {
		t.Fatal(err)
	}
	recreated, err := f.memory.Pools.Create(ctx, domainiam.WorkforcePool{ID: poolID, Parent: "organizations/0"})
	if err != nil {
		t.Fatal(err)
	}
	f.memory.Providers.PutLeftover(f.provider)
	f.pool = recreated
	bearer := f.federatedToken(t)
	if _, err := f.service.Authenticate(ctx, bearer, "iam"); !apierror.Is(err, apierror.Unauthenticated) {
		t.Errorf("token through a leftover provider: got %v, want UNAUTHENTICATED", err)
	}
	if _, err := f.service.DescribeWorkforceToken(ctx, bearer); !apierror.Is(err, apierror.Unauthenticated) {
		t.Errorf("introspection of a token through a leftover provider: got %v, want UNAUTHENTICATED", err)
	}
}

func TestDescribeWorkforceToken(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	bearer := f.federatedToken(t)
	info, err := f.service.DescribeWorkforceToken(ctx, bearer)
	if err != nil || info.Principal.Member() != domainiam.WorkforceSubjectMember(poolID, "alice") || info.Issuer != "cloud-in-k8s" ||
		!info.IssuedAt.Equal(now) || !info.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("description: %+v, %v", info, err)
	}
	for name, credential := range map[string]string{
		"service account access token": f.accessToken(t),
		"self-signed service account":  f.assertion(t, func(spec *tokentest.JWT) { spec.Subject, spec.Audience = email, externalURL }),
		"forged":                       bearer + "x",
		"not a token":                  "opaque",
	} {
		if _, err := f.service.DescribeWorkforceToken(ctx, credential); !apierror.Is(err, apierror.Unauthenticated) {
			t.Errorf("%s: got %v, want UNAUTHENTICATED", name, err)
		}
	}
	if _, err := f.memory.Pools.Update(ctx, poolID, func(p *domainiam.WorkforcePool) error {
		p.Disabled = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.DescribeWorkforceToken(ctx, bearer); !apierror.Is(err, apierror.Unauthenticated) {
		t.Errorf("token of a disabled pool: got %v, want UNAUTHENTICATED", err)
	}
}

func TestFederatedTokenExpires(t *testing.T) {
	f := newFixture(t)
	bearer := f.federatedToken(t)
	f.clock = now.Add(61 * time.Minute)
	if _, err := f.service.Authenticate(context.Background(), bearer, "iam"); !apierror.Is(err, apierror.Unauthenticated) {
		t.Errorf("expired federated token: got %v, want UNAUTHENTICATED", err)
	}
}

// TestIdentityProviderTokenIsNoBearerCredential presents ID tokens an identity provider would
// issue, for a person of the pool, as bearer credentials: only the token exchange takes them.
func TestIdentityProviderTokenIsNoBearerCredential(t *testing.T) {
	f := newFixture(t)
	idpKey, err := token.KeyGenerator{}.Generate("idp.example.com", now)
	if err != nil {
		t.Fatal(err)
	}
	idTokens := map[string]string{
		"signed by the provider": tokentest.Sign(t, idpKey.PrivateKeyPEM, tokentest.JWT{
			KeyID: "idp-key-1", Issuer: "https://idp.example.com/realms/cloud", Subject: "alice",
			Audience: "cloud-portal", IssuedAt: now, Lifetime: 5 * time.Minute,
		}),
		"with the gateway as audience": tokentest.Sign(t, idpKey.PrivateKeyPEM, tokentest.JWT{
			KeyID: "idp-key-1", Issuer: "https://idp.example.com/realms/cloud", Subject: "https://idp.example.com/realms/cloud",
			Audience: externalURL + "/iam/", IssuedAt: now, Lifetime: 5 * time.Minute,
		}),
	}
	for name, idToken := range idTokens {
		if _, err := f.service.Authenticate(context.Background(), idToken, "iam"); !apierror.Is(err, apierror.Unauthenticated) {
			t.Errorf("%s: got %v, want UNAUTHENTICATED", name, err)
		}
	}
}
