// Package oidctest plays an OpenID Connect identity provider for tests: Issuer runs one in the
// test process, publishing its discovery document and its keys over HTTPS, signing real ID
// tokens and rotating its keys; Key signs the ID tokens of the end-to-end suite's test issuer.
package oidctest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

const (
	discoveryPath   = "/.well-known/openid-configuration"
	defaultKeysPath = "/keys"
	// heldRequestsBuffer bounds how many arrivals of held requests are reported.
	heldRequestsBuffer = 64
	// TokenLifetime is how long the tokens of Claims last.
	TokenLifetime = 5 * time.Minute
)

// Issuer is an identity provider of the test. Its issuer URI is the URL of its HTTPS server.
type Issuer struct {
	server *httptest.Server

	mu               sync.Mutex
	keys             []Key
	keysPath         string
	jwksURI          string
	discoveryTarget  string
	keysUnavailable  bool
	requests         int
	keyFetches       int
	discoveryFetches int
	// holds makes the requests of a path wait until they are released.
	holds map[string]*hold
}

// hold keeps the requests of one path waiting until it is released.
type hold struct {
	arrived chan struct{}
	release chan struct{}
	once    sync.Once
}

// New starts an issuer with one signing key; it stops with the test.
func New(t testing.TB) *Issuer {
	t.Helper()
	issuer := &Issuer{keysPath: defaultKeysPath, holds: map[string]*hold{}}
	issuer.server = httptest.NewTLSServer(http.HandlerFunc(issuer.serve))
	t.Cleanup(issuer.server.Close)
	issuer.Rotate(t)
	return issuer
}

// URL is the issuer URI, which names the issuer in its tokens and serves its discovery.
func (i *Issuer) URL() string { return i.server.URL }

// Transport trusts the certificate of the issuer's server, and only that one.
func (i *Issuer) Transport() http.RoundTripper { return i.server.Client().Transport }

// Close stops the server: the issuer becomes unreachable.
func (i *Issuer) Close() { i.server.Close() }

// Rotate makes a new key the signing key. The keys signed with before stay published.
func (i *Issuer) Rotate(t testing.TB) {
	t.Helper()
	i.mu.Lock()
	defer i.mu.Unlock()
	key, err := GenerateKey(fmt.Sprintf("key-%d", len(i.keys)+1))
	if err != nil {
		t.Fatal(err)
	}
	i.keys = append(i.keys, key)
}

// SigningKey returns the key the issuer signs with now, so that a test can go on signing with
// it after a rotation.
func (i *Issuer) SigningKey() Key {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.keys[len(i.keys)-1]
}

// Withdraw stops publishing the key of that id, as an issuer does with a compromised key.
func (i *Issuer) Withdraw(keyID string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.keys = slices.DeleteFunc(i.keys, func(key Key) bool { return key.ID == keyID })
}

// ReplaceSigningKey publishes new key material under the key id of the signing key, in place
// of the former, and signs with it.
func (i *Issuer) ReplaceSigningKey(t testing.TB) {
	t.Helper()
	i.mu.Lock()
	defer i.mu.Unlock()
	last := len(i.keys) - 1
	key, err := GenerateKey(i.keys[last].ID)
	if err != nil {
		t.Fatal(err)
	}
	i.keys[last] = key
}

// SetJWKSURI makes the discovery document point at keys published elsewhere.
func (i *Issuer) SetJWKSURI(uri string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.jwksURI = uri
}

// RedirectDiscovery makes the discovery document a redirect to another address.
func (i *Issuer) RedirectDiscovery(target string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.discoveryTarget = target
}

// MoveKeys publishes the keys at another path of the issuer's host, and no longer at the former
// one; the discovery document names the new address.
func (i *Issuer) MoveKeys(path string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.keysPath = path
}

// HoldDiscovery makes requests for the discovery document wait, as a slow issuer does, until
// release is called or the test ends. arrived receives a value as each request starts waiting.
func (i *Issuer) HoldDiscovery(t testing.TB) (arrived <-chan struct{}, release func()) {
	t.Helper()
	return i.holdPath(t, discoveryPath)
}

// HoldKeys makes requests for the keys wait as HoldDiscovery does for the discovery document.
func (i *Issuer) HoldKeys(t testing.TB) (arrived <-chan struct{}, release func()) {
	t.Helper()
	i.mu.Lock()
	path := i.keysPath
	i.mu.Unlock()
	return i.holdPath(t, path)
}

func (i *Issuer) holdPath(t testing.TB, path string) (<-chan struct{}, func()) {
	held := &hold{arrived: make(chan struct{}, heldRequestsBuffer), release: make(chan struct{})}
	release := func() {
		held.once.Do(func() {
			i.mu.Lock()
			delete(i.holds, path)
			i.mu.Unlock()
			close(held.release)
		})
	}
	i.mu.Lock()
	i.holds[path] = held
	i.mu.Unlock()
	t.Cleanup(release)
	return held.arrived, release
}

// SetKeysUnavailable makes the keys endpoint answer 503, as an issuer in trouble does.
func (i *Issuer) SetKeysUnavailable(unavailable bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.keysUnavailable = unavailable
}

// Requests counts the requests the issuer received; KeyFetches and DiscoveryFetches count
// those of its keys and of its discovery document.
func (i *Issuer) Requests() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.requests
}

func (i *Issuer) KeyFetches() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.keyFetches
}

func (i *Issuer) DiscoveryFetches() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.discoveryFetches
}

// serve counts a request as it arrives, waits while its path is held, then answers it.
func (i *Issuer) serve(w http.ResponseWriter, r *http.Request) {
	i.mu.Lock()
	i.requests++
	switch r.URL.Path {
	case discoveryPath:
		i.discoveryFetches++
	case i.keysPath:
		i.keyFetches++
	}
	held := i.holds[r.URL.Path]
	i.mu.Unlock()
	if held != nil {
		select {
		case held.arrived <- struct{}{}:
		default:
		}
		select {
		case <-held.release:
		case <-r.Context().Done():
			return
		}
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	switch r.URL.Path {
	case discoveryPath:
		if i.discoveryTarget != "" {
			http.Redirect(w, r, i.discoveryTarget, http.StatusFound)
			return
		}
		jwksURI := i.jwksURI
		if jwksURI == "" {
			jwksURI = i.server.URL + i.keysPath
		}
		writeJSON(w, map[string]any{
			"issuer": i.server.URL, "jwks_uri": jwksURI, "id_token_signing_alg_values_supported": []string{"RS256"},
			"authorization_endpoint": i.server.URL + "/authorize", "token_endpoint": i.server.URL + "/token",
			"response_types_supported": []string{"id_token"}, "subject_types_supported": []string{"public"},
		})
	case i.keysPath:
		if i.keysUnavailable {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, KeySet(i.keys...))
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

// JWKS returns the public keys as a JSON Web Key Set, as a provider carries them inline.
func (i *Issuer) JWKS(t testing.TB) string {
	t.Helper()
	i.mu.Lock()
	defer i.mu.Unlock()
	jwks, err := JWKS(i.keys...)
	if err != nil {
		t.Fatal(err)
	}
	return jwks
}

// Claims returns the claims of a token of this issuer for a subject and an audience, valid
// for TokenLifetime from now. Tests change them before signing.
func (i *Issuer) Claims(subject, audience string) map[string]any {
	return IDTokenClaims(i.server.URL, subject, audience, time.Now(), TokenLifetime)
}

// Sign signs claims with the current key, naming it in the header.
func (i *Issuer) Sign(t testing.TB, claims map[string]any) string {
	t.Helper()
	i.mu.Lock()
	key := i.keys[len(i.keys)-1]
	i.mu.Unlock()
	signed, err := key.Sign(claims)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}
