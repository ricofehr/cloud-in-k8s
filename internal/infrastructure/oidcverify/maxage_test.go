package oidcverify_test

import (
	"errors"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/sts"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify/oidctest"
)

// settled verifies a token, waits for the discovery and the fetch of the keys it may have started
// in the background, and returns the outcome of the verification.
func settled(verifier *oidcverify.Verifier, issuer *oidctest.Issuer, rawToken string) error {
	_, err := verifier.Verify(ctx, providerOf(issuer), rawToken)
	verifier.WaitForDiscovery(issuer.URL())
	verifier.WaitForKeys(issuer.URL())
	return err
}

// wantUnavailable checks that a token is answered as an issuer out of reach, which the client
// may retry, and not verified with keys past their maximum age.
func wantUnavailable(t *testing.T, name string, err error) {
	t.Helper()
	if !errors.Is(err, sts.ErrIssuerUnavailable) {
		t.Errorf("%s: got %v, want the issuer reported unavailable", name, err)
	}
}

// TestKeysPastTheirMaximumAgeStopServing makes the issuer's keys unreachable after the gateway
// fetched them: a token signed with a held key verifies while the keys are younger than their
// maximum age, is answered unavailable once they are older, and verifies again as soon as the
// issuer answers.
func TestKeysPastTheirMaximumAgeStopServing(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	if _, err := verifier.Verify(ctx, providerOf(issuer), signWith(t, issuer.SigningKey(), issuer, c)); err != nil {
		t.Fatal(err)
	}
	issuer.SetKeysUnavailable(true)

	c.Advance(23 * time.Hour)
	if err := settled(verifier, issuer, signWith(t, issuer.SigningKey(), issuer, c)); err != nil {
		t.Errorf("a held key 23 h after the last fetch, the issuer unreachable: %v", err)
	}
	c.Advance(2 * time.Hour)
	rawToken := signWith(t, issuer.SigningKey(), issuer, c)
	wantUnavailable(t, "a held key 25 h after the last successful fetch", settled(verifier, issuer, rawToken))

	issuer.SetKeysUnavailable(false)
	c.Advance(oidcverify.MinRefetchInterval)
	if err := settled(verifier, issuer, rawToken); err != nil {
		t.Errorf("the same token once the issuer answers again: %v", err)
	}
}

// TestKeysCarriedToAMovedKeySetKeepTheirAge moves the issuer's keys to an address that fails:
// the keys fetched from the former address keep serving, but only until their maximum age,
// counted from the fetch at the former address.
func TestKeysCarriedToAMovedKeySetKeepTheirAge(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	if _, err := verifier.Verify(ctx, providerOf(issuer), signWith(t, issuer.SigningKey(), issuer, c)); err != nil {
		t.Fatal(err)
	}
	c.Advance(61 * time.Minute)
	issuer.MoveKeys("/keys-v2")
	issuer.SetKeysUnavailable(true)
	if err := settled(verifier, issuer, signWith(t, issuer.SigningKey(), issuer, c)); err != nil {
		t.Errorf("a held key while the discovery finds the new address: %v", err)
	}
	if issuer.DiscoveryFetches() != 2 {
		t.Fatalf("%d discoveries, want 2: the moved key set was not found", issuer.DiscoveryFetches())
	}

	c.Advance(22 * time.Hour)
	if err := settled(verifier, issuer, signWith(t, issuer.SigningKey(), issuer, c)); err != nil {
		t.Errorf("a carried key 23 h after its fetch: %v", err)
	}
	c.Advance(2 * time.Hour)
	wantUnavailable(t, "a carried key 25 h after its fetch at the former address",
		settled(verifier, issuer, signWith(t, issuer.SigningKey(), issuer, c)))
}

// TestFetchesPastTheMaximumAgeAreBounded posts, as anyone may, a stream of tokens signed with a
// held key once the keys are past their maximum age and the issuer fails: each is answered
// unavailable, and the gateway still fetches at most once per interval.
func TestFetchesPastTheMaximumAgeAreBounded(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	if _, err := verifier.Verify(ctx, providerOf(issuer), signWith(t, issuer.SigningKey(), issuer, c)); err != nil {
		t.Fatal(err)
	}
	issuer.SetKeysUnavailable(true)
	c.Advance(25 * time.Hour)
	before := issuer.KeyFetches()

	const seconds = 120
	answered := 0
	for range seconds {
		c.Advance(time.Second)
		for range 3 {
			if _, err := verifier.Verify(ctx, providerOf(issuer), signWith(t, issuer.SigningKey(), issuer, c)); !errors.Is(err, sts.ErrIssuerUnavailable) {
				answered++
			}
		}
	}
	if answered > 0 {
		t.Errorf("%d tokens signed with a held key past the maximum age, the issuer failing, were not answered unavailable", answered)
	}
	verifier.WaitForDiscovery(issuer.URL())
	verifier.WaitForKeys(issuer.URL())
	fetched, bound := issuer.KeyFetches()-before, seconds/int(oidcverify.MinRefetchInterval/time.Second)+1
	if fetched == 0 || fetched > bound {
		t.Errorf("%d s of tokens past the maximum age: %d key fetches, want between 1 and %d", seconds, fetched, bound)
	}
}
