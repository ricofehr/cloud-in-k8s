package oidcverify_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/sts"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify/oidctest"
)

const clientID = "cloud-portal"

var (
	_   sts.IDTokenVerifier = (*oidcverify.Verifier)(nil)
	ctx                     = context.Background()
)

func providerOf(issuer *oidctest.Issuer) iam.WorkforcePoolProvider {
	return iam.WorkforcePoolProvider{
		Pool: "people", ID: "corp-idp", IssuerURI: issuer.URL(), ClientID: clientID,
		AttributeMapping: map[string]string{iam.MappingSubject: "assertion.sub"},
	}
}

func allowing(issuer *oidctest.Issuer) *oidcverify.Verifier {
	return oidcverify.New([]string{issuer.URL()}, oidcverify.WithTransport(issuer.Transport()))
}

// wantNotVerified checks that a token is refused as one that does not verify, not as an issuer
// that cannot be reached, and that the error does not hold the token.
func wantNotVerified(t *testing.T, name, rawToken string, err error) {
	t.Helper()
	switch {
	case err == nil:
		t.Errorf("%s: accepted", name)
	case errors.Is(err, sts.ErrIssuerUnavailable):
		t.Errorf("%s: reported as an unreachable issuer: %v", name, err)
	case strings.Contains(err.Error(), rawToken):
		t.Errorf("%s: the error holds the token: %v", name, err)
	}
}

func TestVerifyWithTheIssuersPublishedKeys(t *testing.T) {
	issuer := oidctest.New(t)
	verifier := allowing(issuer)
	claims := issuer.Claims("alice", clientID)
	claims["groups"] = []string{"admins", "dev"}
	verified, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claims))
	if err != nil || verified["sub"] != "alice" || len(verified["groups"].([]any)) != 2 {
		t.Fatalf("valid token: %v, %v", verified, err)
	}
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, issuer.Claims("bob", clientID))); err != nil {
		t.Fatal(err)
	}
	if issuer.DiscoveryFetches() != 1 || issuer.KeyFetches() != 1 {
		t.Errorf("keys are not cached: %d discoveries, %d key fetches", issuer.DiscoveryFetches(), issuer.KeyFetches())
	}

	audiences := issuer.Claims("alice", "another-client")
	audiences["aud"] = []string{"another-client", clientID}
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, audiences)); err != nil {
		t.Errorf("an audience list holding the client id: %v", err)
	}
}

func TestVerifyRefusesTokensThatDoNotVerify(t *testing.T) {
	issuer := oidctest.New(t)
	verifier := allowing(issuer)
	provider := providerOf(issuer)
	foreign := oidctest.New(t)

	expired := issuer.Claims("alice", clientID)
	expired["exp"] = time.Now().Add(-time.Minute).Unix()
	otherIssuer := issuer.Claims("alice", clientID)
	otherIssuer["iss"] = foreign.URL()
	tokens := map[string]string{
		"expired":                   issuer.Sign(t, expired),
		"signed by another key":     foreign.Sign(t, issuer.Claims("alice", clientID)),
		"issued by another issuer":  issuer.Sign(t, otherIssuer),
		"meant for another client":  issuer.Sign(t, issuer.Claims("alice", "another-client")),
		"not a JWT":                 "not-a-token-at-all",
		"unsigned":                  "eyJhbGciOiJub25lIn0.eyJzdWIiOiJhbGljZSJ9.",
		"payload changed after sig": tamper(issuer.Sign(t, issuer.Claims("alice", clientID))),
	}
	for name, rawToken := range tokens {
		_, err := verifier.Verify(ctx, provider, rawToken)
		wantNotVerified(t, name, rawToken, err)
	}

	withinLeeway := issuer.Claims("alice", clientID)
	withinLeeway["exp"] = time.Now().Add(-10 * time.Second).Unix()
	if _, err := verifier.Verify(ctx, provider, issuer.Sign(t, withinLeeway)); err != nil {
		t.Errorf("a token expired 10 s ago is within the leeway: %v", err)
	}
}

// tamper replaces the payload of a JWT by another one, keeping the signature.
func tamper(rawToken string) string {
	parts := strings.Split(rawToken, ".")
	parts[1] = "eyJpc3MiOiJodHRwczovL2lkcC5leGFtcGxlLmNvbSIsInN1YiI6Im1hbGxvcnkifQ"
	return strings.Join(parts, ".")
}

func TestVerifyWithInlineKeys(t *testing.T) {
	issuer := oidctest.New(t)
	provider := providerOf(issuer)
	provider.JWKS = issuer.JWKS(t)
	// No issuer is allowed and no transport trusts the issuer: inline keys need no network.
	verifier := oidcverify.New(nil)
	if _, err := verifier.Verify(ctx, provider, issuer.Sign(t, issuer.Claims("alice", clientID))); err != nil {
		t.Fatalf("token verified with inline keys: %v", err)
	}
	if issuer.Requests() != 0 {
		t.Errorf("inline keys made %d requests to the issuer", issuer.Requests())
	}
	foreign := oidctest.New(t)
	rawToken := foreign.Sign(t, issuer.Claims("alice", clientID))
	_, err := verifier.Verify(ctx, provider, rawToken)
	wantNotVerified(t, "signed by a key outside the inline keys", rawToken, err)

	provider.JWKS = `{"keys":[]}`
	_, err = verifier.Verify(ctx, provider, rawToken)
	wantNotVerified(t, "inline keys holding no key", rawToken, err)
}

// allowingWithClock is allowing, with a clock the test moves forward.
func allowingWithClock(issuer *oidctest.Issuer, now *time.Time) *oidcverify.Verifier {
	return oidcverify.New([]string{issuer.URL()}, oidcverify.WithTransport(issuer.Transport()),
		oidcverify.WithClock(func() time.Time { return *now }))
}

func TestVerifyFollowsKeyRotation(t *testing.T) {
	issuer := oidctest.New(t)
	now := time.Now()
	verifier := allowingWithClock(issuer, &now)
	provider := providerOf(issuer)
	if _, err := verifier.Verify(ctx, provider, issuer.Sign(t, issuer.Claims("alice", clientID))); err != nil {
		t.Fatal(err)
	}
	issuer.Rotate(t)
	now = now.Add(time.Minute)
	if _, err := verifier.Verify(ctx, provider, issuer.Sign(t, issuer.Claims("alice", clientID))); err != nil {
		t.Fatalf("token signed with the new key: %v", err)
	}
	if issuer.KeyFetches() != 2 || issuer.DiscoveryFetches() != 1 {
		t.Errorf("rotation: %d key fetches, %d discoveries, want 2 and 1", issuer.KeyFetches(), issuer.DiscoveryFetches())
	}
}

func TestVerifyFetchesOnlyFromAllowedIssuers(t *testing.T) {
	issuer := oidctest.New(t)
	rawToken := issuer.Sign(t, issuer.Claims("alice", clientID))

	notAllowed := oidcverify.New([]string{"https://idp.example.com/realms/cloud"}, oidcverify.WithTransport(issuer.Transport()))
	_, err := notAllowed.Verify(ctx, providerOf(issuer), rawToken)
	wantNotVerified(t, "issuer that is not allowed", rawToken, err)
	if issuer.Requests() != 0 {
		t.Errorf("the gateway made %d requests to an issuer that is not allowed", issuer.Requests())
	}

	declared := providerOf(issuer)
	declared.Declared = true
	if _, err := notAllowed.Verify(ctx, declared, rawToken); err != nil {
		t.Errorf("the issuer of a declared provider is allowed by its declaration: %v", err)
	}

	plain := providerOf(issuer)
	plain.IssuerURI = strings.Replace(issuer.URL(), "https://", "http://", 1)
	plainVerifier := oidcverify.New([]string{plain.IssuerURI}, oidcverify.WithTransport(issuer.Transport()))
	_, err = plainVerifier.Verify(ctx, plain, rawToken)
	wantNotVerified(t, "plain HTTP issuer", rawToken, err)
}

func TestVerifyStaysOnTheIssuersHost(t *testing.T) {
	elsewhere := oidctest.New(t)
	for name, misdirect := range map[string]func(*oidctest.Issuer){
		"jwks_uri on another host":           func(i *oidctest.Issuer) { i.SetJWKSURI(elsewhere.URL() + "/keys") },
		"discovery redirected to other host": func(i *oidctest.Issuer) { i.RedirectDiscovery(elsewhere.URL() + "/.well-known/openid-configuration") },
	} {
		issuer := oidctest.New(t)
		misdirect(issuer)
		before := elsewhere.Requests()
		_, err := allowing(issuer).Verify(ctx, providerOf(issuer), issuer.Sign(t, issuer.Claims("alice", clientID)))
		if !errors.Is(err, sts.ErrIssuerUnavailable) {
			t.Errorf("%s: got %v, want the keys reported as out of reach", name, err)
		}
		if elsewhere.Requests() != before {
			t.Errorf("%s: the gateway sent %d requests to another host", name, elsewhere.Requests()-before)
		}
	}
}

func TestVerifyReportsAnUnreachableIssuer(t *testing.T) {
	issuer := oidctest.New(t)
	now := time.Now()
	verifier := allowingWithClock(issuer, &now)
	provider := providerOf(issuer)
	if _, err := verifier.Verify(ctx, provider, issuer.Sign(t, issuer.Claims("alice", clientID))); err != nil {
		t.Fatal(err)
	}
	issuer.Rotate(t)
	issuer.SetKeysUnavailable(true)
	now = now.Add(time.Minute)
	rawToken := issuer.Sign(t, issuer.Claims("alice", clientID))
	_, err := verifier.Verify(ctx, provider, rawToken)
	if !errors.Is(err, sts.ErrIssuerUnavailable) || strings.Contains(err.Error(), rawToken) {
		t.Errorf("keys endpoint failing: %v", err)
	}

	gone := oidctest.New(t)
	goneToken := gone.Sign(t, gone.Claims("alice", clientID))
	gone.Close()
	_, err = allowing(gone).Verify(ctx, providerOf(gone), goneToken)
	if !errors.Is(err, sts.ErrIssuerUnavailable) || strings.Contains(err.Error(), goneToken) {
		t.Errorf("issuer down at discovery: %v", err)
	}
}

// TestVerifyBoundsFetchesFromAnIssuer posts, as anyone may, tokens the known keys do not verify
// and tokens of an issuer whose discovery fails: the gateway fetches from that issuer at most
// once every few seconds, whatever the pace of the requests.
func TestVerifyBoundsFetchesFromAnIssuer(t *testing.T) {
	issuer := oidctest.New(t)
	now := time.Now()
	verifier := allowingWithClock(issuer, &now)
	provider := providerOf(issuer)
	if _, err := verifier.Verify(ctx, provider, issuer.Sign(t, issuer.Claims("alice", clientID))); err != nil {
		t.Fatal(err)
	}
	foreign := oidctest.New(t)
	for range 20 {
		rawToken := foreign.Sign(t, issuer.Claims("mallory", clientID))
		_, err := verifier.Verify(ctx, provider, rawToken)
		wantNotVerified(t, "a token signed by an unknown key", rawToken, err)
	}
	if issuer.KeyFetches() != 1 {
		t.Errorf("20 tokens signed by an unknown key right after the keys were fetched: %d key fetches, want 1", issuer.KeyFetches())
	}
	issuer.Rotate(t)
	rotated := issuer.Sign(t, issuer.Claims("alice", clientID))
	if _, err := verifier.Verify(ctx, provider, rotated); err == nil {
		t.Error("a token of a key published since the last fetch, a moment ago, verified without a fetch")
	}
	now = now.Add(10 * time.Second)
	if _, err := verifier.Verify(ctx, provider, rotated); err != nil || issuer.KeyFetches() != 2 {
		t.Errorf("the same token once the interval passed: %v, %d key fetches, want 2", err, issuer.KeyFetches())
	}

	failing := oidctest.New(t)
	failing.RedirectDiscovery(foreign.URL() + "/.well-known/openid-configuration")
	failingVerifier := allowingWithClock(failing, &now)
	for range 20 {
		_, err := failingVerifier.Verify(ctx, providerOf(failing), failing.Sign(t, failing.Claims("alice", clientID)))
		if !errors.Is(err, sts.ErrIssuerUnavailable) {
			t.Fatalf("discovery failing: %v", err)
		}
	}
	if failing.DiscoveryFetches() != 1 {
		t.Errorf("20 tokens of an issuer whose discovery fails: %d discoveries, want 1", failing.DiscoveryFetches())
	}
	now = now.Add(10 * time.Second)
	_, _ = failingVerifier.Verify(ctx, providerOf(failing), failing.Sign(t, failing.Claims("alice", clientID)))
	if failing.DiscoveryFetches() != 2 {
		t.Errorf("once the interval passed: %d discoveries, want 2", failing.DiscoveryFetches())
	}
}
