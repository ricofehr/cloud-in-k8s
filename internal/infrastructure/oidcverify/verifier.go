package oidcverify

import (
	"context"
	"crypto"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"

	"github.com/ricofehr/cloud-in-k8s/internal/application/sts"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
)

const (
	// fetchTimeout bounds every request to an issuer, redirects included.
	fetchTimeout = 10 * time.Second
	maxRedirects = 3
	// maxResponseBytes bounds a discovery document or a key set.
	maxResponseBytes = 1 << 20
	// clockSkew is how long after its expiry an ID token is still accepted, as the platform's
	// own tokens are.
	clockSkew = 30 * time.Second
	// minRefetchInterval is how long the gateway waits, after a fetch of the keys or a failed
	// discovery of one issuer ended, before it fetches from that issuer again. Anyone may post a
	// token to the exchange: a token naming a key the gateway has not seen must not make it fetch
	// from the issuer at the caller's pace.
	minRefetchInterval = 5 * time.Second
	// cacheLifetime is how long a successful discovery, and a fetched key set, stand before they
	// are fetched again in the background, so that an issuer moving its keys to another address,
	// withdrawing a key or changing the key published under a key id is followed without a
	// restart.
	cacheLifetime = time.Hour
	// staleKeysAge is how old the keys must be for a bad signature under a key id they hold to
	// make the gateway fetch them again in the background: the issuer may have changed the key
	// published under that id.
	staleKeysAge = time.Minute
	// maxKeyAge is how long after the last successful fetch the keys may still verify a token.
	// Past it, a token waits for a fetch, and is answered as an issuer out of reach when that
	// fetch cannot run or fails: a key the issuer withdrew is not trusted for longer than this
	// while the issuer cannot be reached.
	maxKeyAge = 24 * time.Hour
)

// errKeysUnreachable marks a failure to fetch an issuer's keys, as opposed to a token that does
// not verify.
var errKeysUnreachable = errors.New("the keys of the issuer could not be fetched")

// signingAlgorithms are the asymmetric algorithms an ID token may be signed with.
var signingAlgorithms = []string{
	oidc.RS256, oidc.RS384, oidc.RS512, oidc.ES256, oidc.ES384, oidc.ES512, oidc.PS256, oidc.PS384, oidc.PS512, oidc.EdDSA,
}

// joseAlgorithms are signingAlgorithms, as go-jose names them.
var joseAlgorithms = func() []jose.SignatureAlgorithm {
	algorithms := make([]jose.SignatureAlgorithm, 0, len(signingAlgorithms))
	for _, algorithm := range signingAlgorithms {
		algorithms = append(algorithms, jose.SignatureAlgorithm(algorithm))
	}
	return algorithms
}()

// Verifier implements sts.IDTokenVerifier. It keeps the keys of each issuer it fetched, and
// fetches them again for a token naming a key it does not hold, in the background once they are
// older than cacheLifetime, or after a bad signature under a key id they hold; keys older than
// maxKeyAge verify nothing until a fetch succeeds. At most one fetch runs at a time per issuer,
// and the next one waits minRefetchInterval after it ended.
type Verifier struct {
	allowedIssuers []string
	transport      http.RoundTripper
	now            func() time.Time

	mu      sync.Mutex
	issuers map[string]*issuerState
}

// Option changes how a Verifier is built.
type Option func(*Verifier)

// WithTransport makes the verifier send its requests through a transport of the caller's,
// still to the issuer's host only and over HTTPS only. Tests use it to trust the certificate
// of an in-process issuer; nothing in the installation's configuration sets it.
func WithTransport(transport http.RoundTripper) Option {
	return func(v *Verifier) { v.transport = transport }
}

// WithClock replaces the clock expiry is checked against.
func WithClock(now func() time.Time) Option {
	return func(v *Verifier) { v.now = now }
}

// New builds a verifier that fetches keys only from the allowed issuers and from the issuers
// of declared providers.
func New(allowedIssuers []string, options ...Option) *Verifier {
	v := &Verifier{
		allowedIssuers: slices.Clone(allowedIssuers), transport: http.DefaultTransport, now: time.Now,
		issuers: map[string]*issuerState{},
	}
	for _, option := range options {
		option(v)
	}
	return v
}

// Verify checks an ID token against a provider and returns its claims.
func (v *Verifier) Verify(ctx context.Context, provider iam.WorkforcePoolProvider, rawToken string) (map[string]any, error) {
	keys, err := v.keySet(ctx, provider)
	if err != nil {
		return nil, err
	}
	verifier := oidc.NewVerifier(provider.IssuerURI, recordingKeySet{keys}, &oidc.Config{
		ClientID: provider.ClientID, SupportedSigningAlgs: signingAlgorithms,
		Now: func() time.Time { return v.now().Add(-clockSkew) },
	})
	outcome := &fetchOutcome{}
	token, err := verifier.Verify(context.WithValue(ctx, outcomeKey{}, outcome), rawToken)
	if outcome.err != nil {
		return nil, fmt.Errorf("%w: fetch the keys of %s: %w", sts.ErrIssuerUnavailable, provider.IssuerURI, outcome.err)
	}
	if err != nil {
		return nil, fmt.Errorf("verify the ID token: %w", err)
	}
	var claims map[string]any
	if err := token.Claims(&claims); err != nil {
		return nil, fmt.Errorf("read the claims of the ID token: %w", err)
	}
	return claims, nil
}

// keySet returns the keys to verify a token of the provider with: its inline keys, or those
// its issuer publishes.
func (v *Verifier) keySet(ctx context.Context, provider iam.WorkforcePoolProvider) (oidc.KeySet, error) {
	if provider.JWKS != "" {
		return staticKeys(provider.JWKS)
	}
	issuer := provider.IssuerURI
	if !provider.Declared && !slices.Contains(v.allowedIssuers, issuer) {
		return nil, fmt.Errorf("the gateway does not fetch keys from issuer %q, which the installation does not allow", issuer)
	}
	parsed, err := url.Parse(issuer)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, fmt.Errorf("the gateway fetches keys over HTTPS only, not from issuer %q", issuer)
	}
	return v.discovered(ctx, issuer, parsed.Host)
}

// issuerState is what the verifier knows of one issuer: the key set its discovery document
// names, and how its last discovery went. At most one discovery of an issuer runs at a time.
type issuerState struct {
	mu   sync.Mutex
	keys *remoteKeys
	// discoveredAt and failedAt are when the last successful and the last failed discovery
	// ended; lastErr is the error of the last failed one.
	discoveredAt time.Time
	failedAt     time.Time
	lastErr      error
	// discovering is closed when the running discovery ends; nil when none runs.
	discovering chan struct{}
}

func (v *Verifier) issuerState(issuer string) *issuerState {
	v.mu.Lock()
	defer v.mu.Unlock()
	state, known := v.issuers[issuer]
	if !known {
		state = &issuerState{}
		v.issuers[issuer] = state
	}
	return state
}

// discovered returns the key set an issuer's discovery document names. A discovery is redone
// in the background once cacheLifetime has passed, so that an issuer moving its keys is
// followed; meanwhile, and when that discovery fails, the key set found before keeps serving,
// without waiting. Only the first discovery of an issuer is waited for, and one that fails
// makes the issuer unavailable for minRefetchInterval.
func (v *Verifier) discovered(ctx context.Context, issuer, host string) (oidc.KeySet, error) {
	state := v.issuerState(issuer)
	state.mu.Lock()
	now := v.now()
	previous := state.keys
	recentlyFailed := !state.failedAt.IsZero() && now.Sub(state.failedAt) < minRefetchInterval
	expired := now.Sub(state.discoveredAt) >= cacheLifetime
	if previous == nil && state.discovering == nil && recentlyFailed {
		lastErr := state.lastErr
		state.mu.Unlock()
		return nil, fmt.Errorf("%w: the discovery of %s failed less than %s ago: %w", sts.ErrIssuerUnavailable, issuer, minRefetchInterval, lastErr)
	}
	done := state.discovering
	if done == nil && (previous == nil || (expired && !recentlyFailed)) {
		done = make(chan struct{})
		state.discovering = done
		go v.runDiscovery(context.WithoutCancel(ctx), state, issuer, host, done)
	}
	state.mu.Unlock()
	if previous != nil {
		return previous, nil
	}

	select {
	case <-done:
	case <-ctx.Done():
		// The caller left: the discovery goes on for the others, and is no failure of the issuer.
		return nil, fmt.Errorf("%w: the request ended while the discovery of %s ran: %w", sts.ErrIssuerUnavailable, issuer, ctx.Err())
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.keys == nil {
		return nil, fmt.Errorf("%w: discover the keys of %s: %w", sts.ErrIssuerUnavailable, issuer, state.lastErr)
	}
	return state.keys, nil
}

// runDiscovery discovers an issuer's key set and records the outcome, then closes done. It is
// detached from the request that started it, whose outcome other requests wait for; the
// client's timeout bounds it, and a panic fails this discovery only. A key set at the same
// address is kept, with the keys it holds; a key set at a new address starts from those keys,
// so that tokens they verify keep verifying until the keys at the new address are fetched. A
// discovery redone also fetches the keys again, in the background.
func (v *Verifier) runDiscovery(ctx context.Context, state *issuerState, issuer, host string, done chan struct{}) {
	defer close(done)
	keys, err := recovering(func() (*remoteKeys, error) { return v.discover(ctx, issuer, host) })
	state.mu.Lock()
	defer state.mu.Unlock()
	state.discovering = nil
	if err != nil {
		state.failedAt, state.lastErr = v.now(), err
		return
	}
	state.failedAt, state.lastErr, state.discoveredAt = time.Time{}, nil, v.now()
	previous := state.keys
	if previous == nil {
		state.keys = keys
		return
	}
	if previous.url != keys.url {
		keys.cached.Store(previous.cached.Load())
		state.keys = keys
	}
	state.keys.refreshInBackground(ctx)
}

// recovering runs a fetch from an issuer and turns a panic in it, for instance in a parser fed
// by the issuer, into the failure of that fetch.
func recovering[T any](fetch func() (T, error)) (result T, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("the fetch from the issuer panicked: %v", recovered)
		}
	}()
	return fetch()
}

// discover reads the discovery document of an issuer and returns the remote key set it names.
// The key set must be on the issuer's own host: an issuer the installation allows cannot send
// the gateway anywhere else.
func (v *Verifier) discover(ctx context.Context, issuer, host string) (*remoteKeys, error) {
	client := v.client(host)
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, client), issuer)
	if err != nil {
		return nil, err
	}
	var metadata struct {
		JWKSURI string `json:"jwks_uri"`
	}
	if err := provider.Claims(&metadata); err != nil {
		return nil, err
	}
	jwksURL, err := url.Parse(metadata.JWKSURI)
	if err != nil || jwksURL.Scheme != "https" || jwksURL.Host != host {
		return nil, fmt.Errorf("jwks_uri %q is not an HTTPS address on the issuer's host %s", metadata.JWKSURI, host)
	}
	return &remoteKeys{client: client, url: jwksURL.String(), now: v.now}, nil
}

// remoteKeys is the key set an issuer publishes. The keys it holds are read without waiting for
// any fetch. A token naming a key id it does not hold, or naming none and verifying with none of
// its keys, waits for a fetch of the keys; keys older than cacheLifetime, and a bad signature
// under a key id they hold once they are older than staleKeysAge, make it fetch them in the
// background while they keep serving. Keys older than maxKeyAge no longer serve: every token
// waits for a fetch, as one naming an unknown key id does. At most one fetch runs at a time, and
// the next one waits minRefetchInterval after the last one ended. A token that needs a fetch while fetches wait is
// answered as an issuer out of reach, which the client may retry, never as a token that does not
// verify: a key the issuer has just published is not refused for good.
type remoteKeys struct {
	client *http.Client
	url    string
	now    func() time.Time

	// cached is nil until a fetch succeeds; a fetched key set replaces it, a failed fetch leaves
	// it as it is.
	cached atomic.Pointer[keyCache]

	mu sync.Mutex
	// fetching is closed when the running fetch ends; nil when none runs.
	fetching chan struct{}
	// fetchedAt is when the last fetch ended, and fetchErr how it failed, if it did.
	fetchedAt time.Time
	fetchErr  error
}

// keyCache is one fetched key set: all its keys, those of each key id, and when it was fetched.
type keyCache struct {
	all       *oidc.StaticKeySet
	byID      map[string]*oidc.StaticKeySet
	fetchedAt time.Time
}

// verify checks a JWT with the keys of its key id when the set holds that id, held then being
// true, and with all the keys otherwise.
func (c *keyCache) verify(ctx context.Context, keyID, jwt string) (payload []byte, held bool, err error) {
	if keys, ok := c.byID[keyID]; ok && keyID != "" {
		payload, err := keys.VerifySignature(ctx, jwt)
		return payload, true, err
	}
	payload, err = c.all.VerifySignature(ctx, jwt)
	return payload, false, err
}

func (k *remoteKeys) VerifySignature(ctx context.Context, jwt string) ([]byte, error) {
	return k.verifyWith(ctx, k.cached.Load(), jwt)
}

// verifyWith verifies a JWT with seen, the keys the request read, and fetches the keys again
// when seen cannot tell or is older than maxKeyAge.
func (k *remoteKeys) verifyWith(ctx context.Context, seen *keyCache, jwt string) ([]byte, error) {
	keyID, err := keyIDOf(jwt)
	if err != nil {
		return nil, err
	}
	age := maxKeyAge
	if seen != nil {
		age = k.now().Sub(seen.fetchedAt)
	}
	if age < maxKeyAge {
		payload, held, err := seen.verify(ctx, keyID, jwt)
		if age >= cacheLifetime || (held && err != nil && age >= staleKeysAge) {
			k.refreshInBackground(ctx)
		}
		if held || err == nil {
			return payload, err
		}
	}
	cache, err := k.refresh(ctx, seen)
	if err != nil {
		return nil, err
	}
	payload, _, err := cache.verify(ctx, keyID, jwt)
	return payload, err
}

// refresh returns keys fetched since the request read seen: those another fetch stored
// meanwhile, those of the fetch that runs, or those of a fetch it starts. Within
// minRefetchInterval of the end of the last fetch it fetches nothing and answers that the keys
// are out of reach.
func (k *remoteKeys) refresh(ctx context.Context, seen *keyCache) (*keyCache, error) {
	k.mu.Lock()
	if current := k.cached.Load(); current != nil && current != seen {
		k.mu.Unlock()
		return current, nil
	}
	if k.fetching == nil && k.throttled() {
		lastErr := k.fetchErr
		k.mu.Unlock()
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("%w: the keys were fetched less than %s ago and none of them is the token's", errKeysUnreachable, minRefetchInterval)
	}
	done := k.fetching
	if done == nil {
		done = k.startFetch(ctx)
	}
	k.mu.Unlock()

	select {
	case <-done:
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: the request ended while the keys were fetched: %w", errKeysUnreachable, ctx.Err())
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.fetchErr != nil {
		return nil, k.fetchErr
	}
	return k.cached.Load(), nil
}

// refreshInBackground starts a fetch of the keys, unless one runs or the last one ended less
// than minRefetchInterval ago; nobody waits for it.
func (k *remoteKeys) refreshInBackground(ctx context.Context) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.fetching == nil && !k.throttled() {
		k.startFetch(ctx)
	}
}

// throttled tells whether the last fetch ended less than minRefetchInterval ago. k.mu is held.
func (k *remoteKeys) throttled() bool {
	return !k.fetchedAt.IsZero() && k.now().Sub(k.fetchedAt) < minRefetchInterval
}

// startFetch starts a fetch detached from the request and returns what is closed when it ends.
// k.mu is held.
func (k *remoteKeys) startFetch(ctx context.Context) chan struct{} {
	done := make(chan struct{})
	k.fetching = done
	go k.runFetch(context.WithoutCancel(ctx), done)
	return done
}

// runFetch fetches the keys and records the outcome, then closes done. It is detached from the
// request that started it, whose outcome other requests wait for; the client's timeout bounds
// it, and a panic fails this fetch only. The keys fetched replace those held; after a failed
// fetch the keys held are kept, so that the tokens they verify keep verifying.
func (k *remoteKeys) runFetch(ctx context.Context, done chan struct{}) {
	defer close(done)
	cache, err := recovering(func() (*keyCache, error) { return k.fetch(ctx) })
	k.mu.Lock()
	defer k.mu.Unlock()
	k.fetching, k.fetchedAt = nil, k.now()
	if err != nil {
		k.fetchErr = fmt.Errorf("%w: %w", errKeysUnreachable, err)
		return
	}
	k.fetchErr = nil
	cache.fetchedAt = k.fetchedAt
	k.cached.Store(cache)
}

// fetch reads the published key set.
func (k *remoteKeys) fetch(ctx context.Context) (*keyCache, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, k.url, nil)
	if err != nil {
		return nil, err
	}
	response, err := k.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	var set jose.JSONWebKeySet
	if err := json.NewDecoder(response.Body).Decode(&set); err != nil {
		return nil, fmt.Errorf("read the key set at %s: %w", k.url, err)
	}
	cache := &keyCache{byID: map[string]*oidc.StaticKeySet{}}
	if cache.all, err = publicKeys(set); err != nil {
		return nil, err
	}
	for _, key := range set.Keys {
		if public := key.Public(); public.Valid() && key.KeyID != "" {
			byID := cache.byID[key.KeyID]
			if byID == nil {
				byID = &oidc.StaticKeySet{}
				cache.byID[key.KeyID] = byID
			}
			byID.PublicKeys = append(byID.PublicKeys, public.Key)
		}
	}
	return cache, nil
}

// keyIDOf reads the key id a JWT names in its header, empty when it names none.
func keyIDOf(jwt string) (string, error) {
	signed, err := jose.ParseSignedCompact(jwt, joseAlgorithms)
	if err != nil {
		return "", fmt.Errorf("malformed JWT: %w", err)
	}
	if len(signed.Signatures) != 1 {
		return "", errors.New("a JWT carries exactly one signature")
	}
	return signed.Signatures[0].Header.KeyID, nil
}

// client returns the HTTP client of one issuer: it reaches that host only, over HTTPS only,
// within a bounded time.
func (v *Verifier) client(host string) *http.Client {
	return &http.Client{
		Timeout:   fetchTimeout,
		Transport: pinnedTransport{host: host, base: v.transport},
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("too many redirects")
			}
			if request.URL.Scheme != "https" || request.URL.Host != host {
				return fmt.Errorf("refused redirect to %s://%s, off the issuer's host", request.URL.Scheme, request.URL.Host)
			}
			return nil
		},
	}
}

// pinnedTransport refuses any request that is not HTTPS to one host, answers an error status
// as an error, and bounds the size of what it reads.
type pinnedTransport struct {
	host string
	base http.RoundTripper
}

func (t pinnedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Scheme != "https" || request.URL.Host != t.host {
		return nil, fmt.Errorf("refused request to %s://%s, off the issuer's host %s", request.URL.Scheme, request.URL.Host, t.host)
	}
	response, err := t.base.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode >= http.StatusBadRequest {
		_ = response.Body.Close()
		return nil, fmt.Errorf("%s answered %s", request.URL.Redacted(), response.Status)
	}
	response.Body = &limitedBody{ReadCloser: response.Body, remaining: maxResponseBytes}
	return response, nil
}

// limitedBody fails a read past its limit rather than truncating silently.
type limitedBody struct {
	io.ReadCloser
	remaining int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		return 0, fmt.Errorf("the issuer's answer exceeds %d bytes", maxResponseBytes)
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.ReadCloser.Read(p)
	b.remaining -= int64(n)
	return n, err
}

// staticKeys reads the public keys of an inline JSON Web Key Set.
func staticKeys(jwks string) (oidc.KeySet, error) {
	var set jose.JSONWebKeySet
	if err := json.Unmarshal([]byte(jwks), &set); err != nil {
		return nil, fmt.Errorf("the inline keys of the provider are not a JSON Web Key Set: %w", err)
	}
	keys, err := publicKeys(set)
	if err != nil {
		return nil, err
	}
	return keys, nil
}

// publicKeys returns the usable public keys of a key set.
func publicKeys(set jose.JSONWebKeySet) (*oidc.StaticKeySet, error) {
	var keys []crypto.PublicKey
	for _, key := range set.Keys {
		if public := key.Public(); public.Valid() {
			keys = append(keys, public.Key)
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("the key set holds no usable public key")
	}
	return &oidc.StaticKeySet{PublicKeys: keys}, nil
}

// fetchOutcome records, for one verification, that the keys could not be fetched: go-oidc
// reports every failure of the signature step alike, and only the key set knows which one was
// a fetch.
type fetchOutcome struct {
	err error
}

type outcomeKey struct{}

// recordingKeySet passes signature checks to a key set and records a failed fetch in the
// outcome carried by the context.
type recordingKeySet struct {
	keys oidc.KeySet
}

func (k recordingKeySet) VerifySignature(ctx context.Context, jwt string) ([]byte, error) {
	payload, err := k.keys.VerifySignature(ctx, jwt)
	if errors.Is(err, errKeysUnreachable) {
		if outcome, ok := ctx.Value(outcomeKey{}).(*fetchOutcome); ok {
			outcome.err = err
		}
	}
	return payload, err
}
