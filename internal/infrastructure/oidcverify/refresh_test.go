package oidcverify_test

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/sts"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify/oidctest"
)

const discoveryPath = "/.well-known/openid-configuration"

// signWith signs a token of the issuer for alice with a key the test holds.
func signWith(t *testing.T, key oidctest.Key, issuer *oidctest.Issuer, c *clock) string {
	t.Helper()
	rawToken, err := key.Sign(claimsAt(issuer, c, "alice"))
	if err != nil {
		t.Fatal(err)
	}
	return rawToken
}

// TestAWithdrawnKeyStopsBeingAccepted withdraws the key the gateway fetched: tokens signed with
// it are accepted until the keys are an hour old, the exchange that finds them older fetches
// them again in the background, and once that fetch ended the withdrawn key is refused.
func TestAWithdrawnKeyStopsBeingAccepted(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	withdrawn := issuer.SigningKey()
	if _, err := verifier.Verify(ctx, providerOf(issuer), signWith(t, withdrawn, issuer, c)); err != nil {
		t.Fatal(err)
	}
	issuer.Rotate(t)
	issuer.Withdraw(withdrawn.ID)

	c.Advance(59 * time.Minute)
	if _, err := verifier.Verify(ctx, providerOf(issuer), signWith(t, withdrawn, issuer, c)); err != nil {
		t.Errorf("a withdrawn key within the lifetime of the keys: %v", err)
	}
	verifier.WaitForKeys(issuer.URL())
	if issuer.KeyFetches() != 1 {
		t.Errorf("within the lifetime of the keys: %d key fetches, want 1", issuer.KeyFetches())
	}

	// The fetch this exchange starts is held until the exchange has been answered: otherwise it
	// can end first, and the exchange then meets keys that no longer hold the withdrawn one.
	arrived, release := issuer.HoldKeys(t)
	c.Advance(2 * time.Minute)
	if _, err := verifier.Verify(ctx, providerOf(issuer), signWith(t, withdrawn, issuer, c)); err != nil {
		t.Errorf("a withdrawn key, on the exchange that refreshes the keys: %v", err)
	}
	waitFor(t, "the fetch started by the exchange that found the keys too old", arrived)
	release()
	verifier.WaitForDiscovery(issuer.URL())
	verifier.WaitForKeys(issuer.URL())
	if _, err := verifier.Verify(ctx, providerOf(issuer), signWith(t, withdrawn, issuer, c)); err == nil {
		t.Error("a withdrawn key is still accepted after the keys were refreshed")
	}
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "bob"))); err != nil {
		t.Errorf("the key the issuer publishes, after the refresh: %v", err)
	}
	c.Advance(10 * time.Second)
	rawToken := signWith(t, withdrawn, issuer, c)
	_, err := verifier.Verify(ctx, providerOf(issuer), rawToken)
	wantNotVerified(t, "a withdrawn key once the keys may be fetched again", rawToken, err)
}

// TestAKeyChangedUnderItsIDIsPickedUp replaces the key material the issuer publishes under the
// key id the gateway holds: the first token signed with the new material is refused at once as
// one that does not verify, without waiting for the issuer, and schedules a fetch; once that
// fetch ended, the new material is accepted.
func TestAKeyChangedUnderItsIDIsPickedUp(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "alice"))); err != nil {
		t.Fatal(err)
	}
	c.Advance(2 * time.Minute)
	issuer.ReplaceSigningKey(t)
	arrived, release := issuer.HoldKeys(t)
	rawToken := issuer.Sign(t, claimsAt(issuer, c, "alice"))
	wantNotVerified(t, "the first token of key material changed under a held key id", rawToken,
		outcomeOf(t, "the first token of changed key material", inBackground(ctx, verifier, issuer, rawToken)))
	waitFor(t, "the fetch scheduled by a bad signature under a held key id", arrived)
	release()
	verifier.WaitForKeys(issuer.URL())
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "bob"))); err != nil || issuer.KeyFetches() != 2 {
		t.Errorf("changed key material after the scheduled fetch: %v, %d key fetches, want 2", err, issuer.KeyFetches())
	}
}

// TestAMovedKeySetStartsFromTheKeysHeld moves the issuer's keys to an address that fails: once
// the discovery redone after its lifetime found that address, the keys fetched from the former
// one keep verifying instead of every token being answered unavailable.
func TestAMovedKeySetStartsFromTheKeysHeld(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "alice"))); err != nil {
		t.Fatal(err)
	}
	c.Advance(61 * time.Minute)
	issuer.MoveKeys("/keys-v2")
	issuer.SetKeysUnavailable(true)
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "bob"))); err != nil {
		t.Errorf("a held key while the discovery is redone: %v", err)
	}
	verifier.WaitForDiscovery(issuer.URL())
	verifier.WaitForKeys(issuer.URL())
	if issuer.KeyFetches() != 2 {
		t.Errorf("%d key fetches, want 2: the first one, at the former address, and the one the discovery started", issuer.KeyFetches())
	}
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "carol"))); err != nil {
		t.Errorf("a held key once the first fetch at the new address failed: %v", err)
	}
}

// gatedTransport passes requests to the issuer, except those of one path while armed: it
// reports their arrival, waits for the gate to open, then panics, as a parser fed by the issuer
// might.
type gatedTransport struct {
	base    http.RoundTripper
	path    string
	arrived chan struct{}
	gate    chan struct{}

	mu    sync.Mutex
	armed bool
}

func panicking(issuer *oidctest.Issuer, path string) *gatedTransport {
	return &gatedTransport{
		base: issuer.Transport(), path: path, arrived: make(chan struct{}, 8), gate: make(chan struct{}), armed: true,
	}
}

func (g *gatedTransport) setArmed(armed bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.armed = armed
}

func (g *gatedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	g.mu.Lock()
	armed := g.armed
	g.mu.Unlock()
	if armed && request.URL.Path == g.path {
		g.arrived <- struct{}{}
		<-g.gate
		panic("malformed answer of the issuer")
	}
	return g.base.RoundTrip(request)
}

// TestAPanicInAFetchFailsThatFetchOnly makes the discovery, then the fetch of the keys, panic
// while two requests wait for it: both are answered unavailable, the gateway goes on, and the
// next attempt once the interval has passed succeeds.
func TestAPanicInAFetchFailsThatFetchOnly(t *testing.T) {
	for name, path := range map[string]string{"discovery": discoveryPath, "keys": "/keys"} {
		issuer := oidctest.New(t)
		c := newClock()
		transport := panicking(issuer, path)
		verifier := oidcverify.New([]string{issuer.URL()}, oidcverify.WithTransport(transport), oidcverify.WithClock(c.Now))
		if path == "/keys" {
			transport.setArmed(false)
			if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "alice"))); err != nil {
				t.Fatal(err)
			}
			issuer.Rotate(t)
			c.Advance(time.Minute)
			transport.setArmed(true)
		}
		rawToken := issuer.Sign(t, claimsAt(issuer, c, "bob"))
		first := inBackground(ctx, verifier, issuer, rawToken)
		waitFor(t, name+" reaching the issuer", transport.arrived)
		second := inBackground(ctx, verifier, issuer, rawToken)
		close(transport.gate)
		for _, outcome := range []<-chan error{first, second} {
			if err := outcomeOf(t, "a request waiting for the "+name+" that panicked", outcome); !errors.Is(err, sts.ErrIssuerUnavailable) {
				t.Errorf("%s: a request waiting for a fetch that panicked: %v, want the issuer reported unavailable", name, err)
			}
		}
		transport.setArmed(false)
		c.Advance(10 * time.Second)
		if _, err := verifier.Verify(ctx, providerOf(issuer), rawToken); err != nil {
			t.Errorf("%s: the next attempt after a fetch that panicked: %v", name, err)
		}
	}
}

// TestARequestThatRacedAFetchUsesItsKeys reads the keys, lets another request fetch the
// rotated key, then checks the signature as the first request: it uses the keys just fetched
// rather than answer that the keys were fetched a moment ago.
func TestARequestThatRacedAFetchUsesItsKeys(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "alice"))); err != nil {
		t.Fatal(err)
	}
	issuer.Rotate(t)
	c.Advance(time.Minute)
	rotated := issuer.Sign(t, claimsAt(issuer, c, "alice"))
	read := verifier.ReadKeys(issuer.URL())
	if _, err := verifier.Verify(ctx, providerOf(issuer), rotated); err != nil {
		t.Fatal(err)
	}
	if err := read.VerifySignature(ctx, rotated); err != nil {
		t.Errorf("a request that read the keys before another fetched the rotated key: %v", err)
	}
	if issuer.KeyFetches() != 2 {
		t.Errorf("%d key fetches, want 2", issuer.KeyFetches())
	}
}

// TestRequestsWaitingForOneFetchAllUseIt holds the fetch of a rotated key while two requests
// need it: once the issuer answers, both are served.
func TestRequestsWaitingForOneFetchAllUseIt(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "alice"))); err != nil {
		t.Fatal(err)
	}
	issuer.Rotate(t)
	c.Advance(time.Minute)
	arrived, release := issuer.HoldKeys(t)
	rotated := issuer.Sign(t, claimsAt(issuer, c, "alice"))
	first := inBackground(ctx, verifier, issuer, rotated)
	waitFor(t, "the fetch of the rotated key", arrived)
	second := inBackground(ctx, verifier, issuer, rotated)
	release()
	for _, outcome := range []<-chan error{first, second} {
		if err := outcomeOf(t, "a request waiting for the fetch", outcome); err != nil {
			t.Errorf("a request waiting for the fetch of the rotated key: %v", err)
		}
	}
	if issuer.KeyFetches() != 2 {
		t.Errorf("%d key fetches, want 2", issuer.KeyFetches())
	}
}

// TestADisconnectingCallerDoesNotFailTheKeyFetch cancels the request that started a fetch of
// the keys while the issuer is slow: the fetch goes on, another request waiting for it is
// served, and nothing is recorded as a failure.
func TestADisconnectingCallerDoesNotFailTheKeyFetch(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "alice"))); err != nil {
		t.Fatal(err)
	}
	issuer.Rotate(t)
	c.Advance(time.Minute)
	arrived, release := issuer.HoldKeys(t)
	rotated := issuer.Sign(t, claimsAt(issuer, c, "alice"))
	leaving, leave := context.WithCancel(ctx)
	first := inBackground(leaving, verifier, issuer, rotated)
	waitFor(t, "the fetch of the rotated key", arrived)
	second := inBackground(ctx, verifier, issuer, rotated)
	leave()
	if err := outcomeOf(t, "the request whose client left", first); err == nil {
		t.Error("the request whose client left was answered as if the fetch had ended")
	}
	release()
	if err := outcomeOf(t, "the request still waiting", second); err != nil {
		t.Errorf("a request waiting for the fetch its starter left: %v", err)
	}
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "bob"))); err != nil {
		t.Errorf("the next request after a client left during the fetch: %v", err)
	}
	if issuer.KeyFetches() != 2 {
		t.Errorf("%d key fetches, want 2", issuer.KeyFetches())
	}
}
