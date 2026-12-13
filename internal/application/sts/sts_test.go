package sts_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/sts"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/token"
)

const (
	idToken  = "header.payload.signature"
	audience = "//iam.googleapis.com/locations/global/workforcePools/people/providers/corp-idp"
)

var (
	ctx = context.Background()
	now = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
)

// fakeVerifier accepts idToken for the provider it was set up with and answers the claims it
// holds; it records the token it was handed.
type fakeVerifier struct {
	claims  map[string]any
	err     error
	handed  string
	calls   int
	checked iam.WorkforcePoolProvider
}

func (v *fakeVerifier) Verify(_ context.Context, provider iam.WorkforcePoolProvider, raw string) (map[string]any, error) {
	v.calls++
	v.handed, v.checked = raw, provider
	if v.err != nil {
		return nil, v.err
	}
	if raw != idToken {
		return nil, errors.New("signature does not verify")
	}
	return v.claims, nil
}

type fixture struct {
	service  *sts.Service
	memory   *apptest.Memory
	verifier *fakeVerifier
	auth     *auth.Service
	pool     iam.WorkforcePool
	provider iam.WorkforcePoolProvider
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	signingKey, err := token.NewSigningKey()
	if err != nil {
		t.Fatal(err)
	}
	codec, err := token.NewCodec(signingKey)
	if err != nil {
		t.Fatal(err)
	}
	memory := apptest.NewMemory()
	pool, err := memory.Pools.Create(ctx, iam.WorkforcePool{ID: "people", Parent: "organizations/0", SessionDuration: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	provider, err := memory.Providers.Create(ctx, iam.WorkforcePoolProvider{
		Pool: "people", ID: "corp-idp", IssuerURI: "https://idp.example.com/realms/cloud", ClientID: "cloud-portal",
		AttributeMapping: map[string]string{
			iam.MappingSubject: "assertion.sub", iam.MappingGroups: "assertion.groups", iam.MappingDisplayName: "assertion.name",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return now }
	authentication := &auth.Service{Pools: memory.Pools, Providers: memory.Providers, Codec: codec, Now: clock}
	verifier := &fakeVerifier{claims: map[string]any{"sub": "alice", "groups": []any{"admins", "dev"}, "name": "Alice"}}
	return &fixture{
		service: &sts.Service{
			Pools: memory.Pools, Providers: memory.Providers, Verifier: verifier, Issuer: codec, Tokens: authentication, Now: clock,
		},
		memory: memory, verifier: verifier, auth: authentication, pool: pool, provider: provider,
	}
}

func request() sts.ExchangeRequest {
	return sts.ExchangeRequest{
		GrantType: sts.GrantTypeTokenExchange, Audience: audience, SubjectToken: idToken + "\n",
		SubjectTokenType: sts.TokenTypeIDToken, RequestedTokenType: sts.TokenTypeAccessToken,
	}
}

func TestExchangeValidIDToken(t *testing.T) {
	f := newFixture(t)
	issued, err := f.service.Exchange(ctx, request())
	if err != nil || issued.Value == "" || issued.Lifetime != 2*time.Hour {
		t.Fatalf("exchange: %+v, %v", issued, err)
	}
	if f.verifier.handed != idToken || f.verifier.checked.ClientID != "cloud-portal" {
		t.Errorf("the verifier was handed %q for %+v", f.verifier.handed, f.verifier.checked)
	}
	principal, err := f.auth.Authenticate(ctx, issued.Value, "iam")
	if err != nil || principal.Member() != iam.WorkforceSubjectMember("people", "alice") || principal.UniqueID != f.pool.UID ||
		!slices.Equal(principal.Groups, []string{"admins", "dev"}) || principal.DisplayName != "Alice" {
		t.Errorf("the exchanged token authenticates %+v, %v", principal, err)
	}

	for name, change := range map[string]func(*sts.ExchangeRequest){
		"JWT subject token type":        func(r *sts.ExchangeRequest) { r.SubjectTokenType = sts.TokenTypeJWT },
		"no requested token type":       func(r *sts.ExchangeRequest) { r.RequestedTokenType = "" },
		"subject token with whitespace": func(r *sts.ExchangeRequest) { r.SubjectToken = "  " + idToken + "\r\n" },
	} {
		accepted := request()
		change(&accepted)
		if _, err := f.service.Exchange(ctx, accepted); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestExchangeDefaultLifetimeIsOneHour(t *testing.T) {
	f := newFixture(t)
	if _, err := f.memory.Pools.Update(ctx, "people", func(p *iam.WorkforcePool) error {
		p.SessionDuration = 0
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if issued, err := f.service.Exchange(ctx, request()); err != nil || issued.Lifetime != time.Hour {
		t.Errorf("exchange: %+v, %v", issued, err)
	}
}

func TestExchangeUnsupportedRequests(t *testing.T) {
	f := newFixture(t)
	if _, err := f.service.Exchange(ctx, sts.ExchangeRequest{GrantType: "client_credentials"}); !errors.Is(err, sts.ErrUnsupportedGrantType) {
		t.Errorf("grant type: got %v", err)
	}
	invalid := map[string]func(*sts.ExchangeRequest){
		"subject token type":    func(r *sts.ExchangeRequest) { r.SubjectTokenType = "urn:ietf:params:oauth:token-type:saml2" },
		"no subject token type": func(r *sts.ExchangeRequest) { r.SubjectTokenType = "" },
		"requested token type":  func(r *sts.ExchangeRequest) { r.RequestedTokenType = sts.TokenTypeIDToken },
		"no subject token":      func(r *sts.ExchangeRequest) { r.SubjectToken = " \n" },
		"no audience":           func(r *sts.ExchangeRequest) { r.Audience = "" },
		"audience of a workload identity provider": func(r *sts.ExchangeRequest) {
			r.Audience = "//iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/people/providers/corp-idp"
		},
		"audience of a pool": func(r *sts.ExchangeRequest) {
			r.Audience = "//iam.googleapis.com/locations/global/workforcePools/people"
		},
	}
	for name, change := range invalid {
		refused := request()
		change(&refused)
		var requestError *sts.RequestError
		if _, err := f.service.Exchange(ctx, refused); !errors.As(err, &requestError) || requestError.Description == "" {
			t.Errorf("%s: got %v, want an invalid request", name, err)
		}
	}
	if f.verifier.calls != 0 {
		t.Errorf("the verifier was called %d times for requests that are not served", f.verifier.calls)
	}
}

// TestIdentitiesThatAreNotAccepted covers every reason an identity is refused: each answers the
// same ErrInvalidGrant, and none issues a token or names the token in its reason.
func TestIdentitiesThatAreNotAccepted(t *testing.T) {
	refusals := map[string]func(*fixture) sts.ExchangeRequest{
		"unknown pool": func(*fixture) sts.ExchangeRequest {
			r := request()
			r.Audience = iam.WorkforceProviderAudience("partners", "corp-idp")
			return r
		},
		"unknown provider": func(*fixture) sts.ExchangeRequest {
			r := request()
			r.Audience = iam.WorkforceProviderAudience("people", "other-idp")
			return r
		},
		"disabled pool": func(f *fixture) sts.ExchangeRequest {
			_, _ = f.memory.Pools.Update(ctx, "people", func(p *iam.WorkforcePool) error { p.Disabled = true; return nil })
			return request()
		},
		"disabled provider": func(f *fixture) sts.ExchangeRequest {
			_, _ = f.memory.Providers.Update(ctx, "people", "corp-idp", func(p *iam.WorkforcePoolProvider) error { p.Disabled = true; return nil })
			return request()
		},
		"provider left over from a deleted pool": func(f *fixture) sts.ExchangeRequest {
			_ = f.memory.Pools.DeleteCurrent(ctx, "people")
			_, _ = f.memory.Pools.Create(ctx, iam.WorkforcePool{ID: "people", Parent: "organizations/0"})
			f.memory.Providers.PutLeftover(f.provider)
			return request()
		},
		"token that does not verify": func(*fixture) sts.ExchangeRequest {
			r := request()
			r.SubjectToken = "forged.token.value"
			return r
		},
		"missing subject": func(f *fixture) sts.ExchangeRequest {
			f.verifier.claims = map[string]any{"groups": []any{"admins"}}
			return request()
		},
		"empty subject": func(f *fixture) sts.ExchangeRequest {
			f.verifier.claims = map[string]any{"sub": ""}
			return request()
		},
		"subject longer than 127 bytes": func(f *fixture) sts.ExchangeRequest {
			f.verifier.claims = map[string]any{"sub": strings.Repeat("a", 128)}
			return request()
		},
		"more than 100 groups": func(f *fixture) sts.ExchangeRequest {
			groups := make([]any, 101)
			for i := range groups {
				groups[i] = fmt.Sprintf("group-%d", i)
			}
			f.verifier.claims = map[string]any{"sub": "alice", "groups": groups}
			return request()
		},
	}
	for name, setUp := range refusals {
		f := newFixture(t)
		refused := setUp(f)
		issued, err := f.service.Exchange(ctx, refused)
		if !errors.Is(err, sts.ErrInvalidGrant) || issued.Value != "" {
			t.Errorf("%s: got %+v, %v, want ErrInvalidGrant", name, issued, err)
			continue
		}
		if strings.Contains(err.Error(), strings.TrimSpace(refused.SubjectToken)) {
			t.Errorf("%s: the reason holds the token: %v", name, err)
		}
		if refusedBeforeVerification[name] && f.verifier.calls != 0 {
			t.Errorf("%s: the ID token was verified before the refusal", name)
		}
	}
}

// refusedBeforeVerification are the refusals answered before the ID token is looked at, which
// the documentation of the token endpoint's timing states.
var refusedBeforeVerification = map[string]bool{
	"unknown pool": true, "unknown provider": true, "disabled pool": true, "disabled provider": true,
	"provider left over from a deleted pool": true,
}

func TestExchangeWithAnUnreachableIssuer(t *testing.T) {
	f := newFixture(t)
	f.verifier.err = fmt.Errorf("%w: connection refused", sts.ErrIssuerUnavailable)
	_, err := f.service.Exchange(ctx, request())
	if !errors.Is(err, sts.ErrIssuerUnavailable) || errors.Is(err, sts.ErrInvalidGrant) {
		t.Errorf("got %v, want ErrIssuerUnavailable only", err)
	}
}

func TestIntrospect(t *testing.T) {
	f := newFixture(t)
	issued, err := f.service.Exchange(ctx, request())
	if err != nil {
		t.Fatal(err)
	}
	active, err := f.service.Introspect(ctx, issued.Value)
	if err != nil || !active.Active || active.Username != iam.WorkforceSubjectMember("people", "alice") ||
		active.Issuer != "cloud-in-k8s" || !active.ExpiresAt.Equal(now.Add(2*time.Hour)) || !active.IssuedAt.Equal(now) {
		t.Fatalf("active token: %+v, %v", active, err)
	}
	serviceAccountToken, err := f.service.Issuer.(*token.Codec).IssueAccessToken(auth.Claims{
		Email: "builder@demo-project.iam.gserviceaccount.com", KeyID: "key-1",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	for name, credential := range map[string]string{
		"forged":                         issued.Value + "x",
		"not a platform token":           idToken,
		"empty":                          "",
		"a service account access token": serviceAccountToken.Value,
	} {
		if inactive, err := f.service.Introspect(ctx, credential); err != nil || inactive != (sts.Introspection{}) {
			t.Errorf("%s: %+v, %v", name, inactive, err)
		}
	}
	if _, err := f.memory.Providers.Update(ctx, "people", "corp-idp", func(p *iam.WorkforcePoolProvider) error { p.Disabled = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if revoked, err := f.service.Introspect(ctx, issued.Value); err != nil || revoked.Active {
		t.Errorf("token of a disabled provider: %+v, %v", revoked, err)
	}
}

func TestTokenOfAProviderCreatedAgainIsInactive(t *testing.T) {
	f := newFixture(t)
	issued, err := f.service.Exchange(ctx, request())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.memory.Providers.DeleteCurrent(ctx, "people", "corp-idp"); err != nil {
		t.Fatal(err)
	}
	again := f.provider
	again.UID, again.PoolUID = "", ""
	if _, err := f.memory.Providers.Create(ctx, again); err != nil {
		t.Fatal(err)
	}
	if inactive, err := f.service.Introspect(ctx, issued.Value); err != nil || inactive.Active {
		t.Errorf("token of a deleted provider: %+v, %v", inactive, err)
	}
	if _, err := f.service.Exchange(ctx, request()); err != nil {
		t.Errorf("the provider created again exchanges ID tokens: %v", err)
	}
}
