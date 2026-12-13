package oidcverify_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/sts"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify/oidctest"
)

// guard bounds how long a test waits for what must happen at once; it is reached only when the
// verifier wrongly waits.
const guard = 5 * time.Second

// clock is a clock tests move forward while verifications run in other goroutines.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *clock { return &clock{now: time.Now()} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// claimsAt are the claims of a token of the issuer for a subject, issued at the test clock's
// time, so that moving the clock does not expire it.
func claimsAt(issuer *oidctest.Issuer, c *clock, subject string) map[string]any {
	return oidctest.IDTokenClaims(issuer.URL(), subject, clientID, c.Now(), oidctest.TokenLifetime)
}

func allowingAt(issuer *oidctest.Issuer, c *clock) *oidcverify.Verifier {
	return oidcverify.New([]string{issuer.URL()}, oidcverify.WithTransport(issuer.Transport()), oidcverify.WithClock(c.Now))
}

// inBackground runs a verification in another goroutine and returns where its outcome arrives.
func inBackground(ctx context.Context, verifier *oidcverify.Verifier, issuer *oidctest.Issuer, rawToken string) <-chan error {
	outcome := make(chan error, 1)
	go func() {
		_, err := verifier.Verify(ctx, providerOf(issuer), rawToken)
		outcome <- err
	}()
	return outcome
}

func waitFor(t *testing.T, what string, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(guard):
		t.Fatalf("%s did not happen", what)
	}
}

func outcomeOf(t *testing.T, what string, outcome <-chan error) error {
	t.Helper()
	select {
	case err := <-outcome:
		return err
	case <-time.After(guard):
		t.Fatalf("%s waited for the issuer", what)
		return nil
	}
}

// TestCachedKeysDoNotWaitForASlowIssuer holds a fetch of the keys at the issuer: a token signed
// with a key the gateway holds verifies meanwhile, and the next fetch waits a full interval
// after the slow one ended, not after it started.
func TestCachedKeysDoNotWaitForASlowIssuer(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "alice"))); err != nil {
		t.Fatal(err)
	}
	signedWithHeldKey := issuer.Sign(t, claimsAt(issuer, c, "bob"))
	issuer.Rotate(t)
	c.Advance(time.Minute)
	arrived, release := issuer.HoldKeys(t)
	rotated := inBackground(ctx, verifier, issuer, issuer.Sign(t, claimsAt(issuer, c, "carol")))
	waitFor(t, "the fetch of the rotated key", arrived)

	if err := outcomeOf(t, "a token signed with a held key", inBackground(ctx, verifier, issuer, signedWithHeldKey)); err != nil {
		t.Errorf("a token signed with a held key while the issuer is slow: %v", err)
	}
	c.Advance(time.Minute)
	release()
	if err := outcomeOf(t, "the token of the rotated key", rotated); err != nil {
		t.Errorf("the token of the rotated key, once the issuer answered: %v", err)
	}
	unknown, err := oidctest.GenerateKey("unknown-key")
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := unknown.Sign(claimsAt(issuer, c, "mallory"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = verifier.Verify(ctx, providerOf(issuer), stranger)
	if !errors.Is(err, sts.ErrIssuerUnavailable) || issuer.KeyFetches() != 2 {
		t.Errorf("an unknown key id right after a slow fetch ended: %v, %d key fetches, want unavailable and 2", err, issuer.KeyFetches())
	}
}

// TestADisconnectingCallerDoesNotFailTheDiscovery cancels the request that started the
// discovery of an issuer while the issuer is slow: the discovery goes on, and the next request
// is served.
func TestADisconnectingCallerDoesNotFailTheDiscovery(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	arrived, release := issuer.HoldDiscovery(t)
	leaving, leave := context.WithCancel(ctx)
	first := inBackground(leaving, verifier, issuer, issuer.Sign(t, claimsAt(issuer, c, "alice")))
	waitFor(t, "the discovery", arrived)
	leave()
	if err := outcomeOf(t, "the request whose client left", first); err == nil {
		t.Error("the request whose client left was answered as if the discovery had ended")
	}
	release()
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "bob"))); err != nil {
		t.Errorf("the next request after a client left during the discovery: %v", err)
	}
	if issuer.DiscoveryFetches() != 1 {
		t.Errorf("%d discoveries, want 1", issuer.DiscoveryFetches())
	}
}

// TestBadSignaturesOfAKnownKeyAreBounded posts, as anyone may, tokens naming a key the gateway
// holds with a signature that does not verify, mixed with tokens naming keys nobody publishes:
// each is answered at once as a token that does not verify or as an issuer out of reach, a bad
// signature makes the gateway fetch the keys again only once they are older than a minute, and
// whatever the stream, the gateway fetches at most once per interval.
func TestBadSignaturesOfAKnownKeyAreBounded(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "alice"))); err != nil {
		t.Fatal(err)
	}
	impostor := oidctest.New(t) // its first key is named key-1 too
	for range 20 {
		c.Advance(2 * time.Second)
		rawToken := impostor.Sign(t, claimsAt(issuer, c, "mallory"))
		_, err := verifier.Verify(ctx, providerOf(issuer), rawToken)
		wantNotVerified(t, "a bad signature naming a held key less than a minute old", rawToken, err)
	}
	verifier.WaitForKeys(issuer.URL())
	if issuer.KeyFetches() != 1 {
		t.Errorf("20 bad signatures naming keys less than a minute old: %d key fetches, want 1", issuer.KeyFetches())
	}

	unknown, err := oidctest.GenerateKey("never-published")
	if err != nil {
		t.Fatal(err)
	}
	const seconds = 120
	for second := range seconds {
		c.Advance(time.Second)
		rawToken := impostor.Sign(t, claimsAt(issuer, c, "mallory"))
		_, err := verifier.Verify(ctx, providerOf(issuer), rawToken)
		wantNotVerified(t, "a bad signature naming a held key", rawToken, err)
		if second%3 == 0 {
			stranger, err := unknown.Sign(claimsAt(issuer, c, "mallory"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := verifier.Verify(ctx, providerOf(issuer), stranger); err == nil {
				t.Error("a token of a key nobody publishes verified")
			}
		}
	}
	verifier.WaitForKeys(issuer.URL())
	fetched, bound := issuer.KeyFetches()-1, seconds/int(oidcverify.MinRefetchInterval/time.Second)+1
	if fetched == 0 || fetched > bound {
		t.Errorf("%d s of bad signatures and unknown keys: %d key fetches, want between 1 and %d", seconds, fetched, bound)
	}
}

// TestRotationUnderAStreamOfUnknownKeys rotates the issuer's key right after the keys were
// fetched, while tokens naming keys nobody publishes keep arriving: within the interval every
// token that would need a fetch is answered as unavailable, never as refused, and the new key
// is picked up once the interval has passed.
func TestRotationUnderAStreamOfUnknownKeys(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "alice"))); err != nil {
		t.Fatal(err)
	}
	issuer.Rotate(t)
	rotated := issuer.Sign(t, claimsAt(issuer, c, "alice"))
	unknown, err := oidctest.GenerateKey("never-published")
	if err != nil {
		t.Fatal(err)
	}
	for second := range 4 {
		stranger, err := unknown.Sign(claimsAt(issuer, c, "mallory"))
		if err != nil {
			t.Fatal(err)
		}
		for name, rawToken := range map[string]string{"an unknown key": stranger, "the rotated key": rotated} {
			if _, err := verifier.Verify(ctx, providerOf(issuer), rawToken); !errors.Is(err, sts.ErrIssuerUnavailable) {
				t.Errorf("%s, %d s after the fetch: got %v, want the issuer reported unavailable", name, second, err)
			}
		}
		c.Advance(time.Second)
	}
	if issuer.KeyFetches() != 1 {
		t.Errorf("within the interval: %d key fetches, want 1", issuer.KeyFetches())
	}
	c.Advance(2 * time.Second)
	if _, err := verifier.Verify(ctx, providerOf(issuer), rotated); err != nil || issuer.KeyFetches() != 2 {
		t.Errorf("the rotated key once the interval passed: %v, %d key fetches, want 2", err, issuer.KeyFetches())
	}
}

// TestDiscoveryIsRedoneAfterItsLifetime moves the issuer's keys to another address: once its
// discovery has expired, the gateway redoes it in the background while held keys keep
// verifying without waiting, follows the new address, and keeps the key set it found when a
// later discovery fails.
func TestDiscoveryIsRedoneAfterItsLifetime(t *testing.T) {
	issuer := oidctest.New(t)
	c := newClock()
	verifier := allowingAt(issuer, c)
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "alice"))); err != nil {
		t.Fatal(err)
	}
	c.Advance(61 * time.Minute)
	signedWithHeldKey := issuer.Sign(t, claimsAt(issuer, c, "bob"))
	issuer.MoveKeys("/keys-v2")
	issuer.Rotate(t)
	moved := issuer.Sign(t, claimsAt(issuer, c, "alice"))

	arrived, release := issuer.HoldDiscovery(t)
	if err := outcomeOf(t, "a held key while the discovery is redone", inBackground(ctx, verifier, issuer, signedWithHeldKey)); err != nil {
		t.Errorf("a held key while the discovery is redone: %v", err)
	}
	waitFor(t, "the discovery redone after its lifetime", arrived)
	release()
	verifier.WaitForDiscovery(issuer.URL())
	if _, err := verifier.Verify(ctx, providerOf(issuer), moved); err != nil || issuer.DiscoveryFetches() != 2 {
		t.Fatalf("a key published at the new address after the discovery was redone: %v, %d discoveries, want 2", err, issuer.DiscoveryFetches())
	}

	elsewhere := oidctest.New(t)
	issuer.RedirectDiscovery(elsewhere.URL() + "/.well-known/openid-configuration")
	c.Advance(61 * time.Minute)
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "bob"))); err != nil {
		t.Errorf("a held key while the discovery is redone: %v", err)
	}
	verifier.WaitForDiscovery(issuer.URL())
	if _, err := verifier.Verify(ctx, providerOf(issuer), issuer.Sign(t, claimsAt(issuer, c, "carol"))); err != nil {
		t.Errorf("a held key once the discovery failed: %v", err)
	}
	if issuer.DiscoveryFetches() != 3 {
		t.Errorf("%d discoveries, want 3", issuer.DiscoveryFetches())
	}
}
