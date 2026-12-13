package oidcverify

import "context"

// MinRefetchInterval is minRefetchInterval, for the tests that count fetches.
const MinRefetchInterval = minRefetchInterval

// WaitForDiscovery waits until no discovery of the issuer runs, so that tests can observe the
// outcome of a discovery redone in the background.
func (v *Verifier) WaitForDiscovery(issuer string) {
	state := v.issuerState(issuer)
	state.mu.Lock()
	done := state.discovering
	state.mu.Unlock()
	if done != nil {
		<-done
	}
}

// WaitForKeys waits until no fetch of the keys the issuer's discovery names runs, so that tests
// can observe the outcome of a fetch started in the background.
func (v *Verifier) WaitForKeys(issuer string) {
	keys := v.currentKeys(issuer)
	if keys == nil {
		return
	}
	keys.mu.Lock()
	done := keys.fetching
	keys.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (v *Verifier) currentKeys(issuer string) *remoteKeys {
	state := v.issuerState(issuer)
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.keys
}

// KeysRead is the key set of an issuer as one request read it.
type KeysRead struct {
	keys *remoteKeys
	seen *keyCache
}

// ReadKeys reads the keys of the issuer as a request does before checking a signature.
func (v *Verifier) ReadKeys(issuer string) KeysRead {
	keys := v.currentKeys(issuer)
	return KeysRead{keys: keys, seen: keys.cached.Load()}
}

// VerifySignature checks the signature of a JWT as the request that read the keys does, at
// whatever point the test calls it.
func (r KeysRead) VerifySignature(ctx context.Context, jwt string) error {
	_, err := r.keys.verifyWith(ctx, r.seen, jwt)
	return err
}
