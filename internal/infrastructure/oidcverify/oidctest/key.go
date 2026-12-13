package oidctest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
)

const (
	keyBits      = 2048
	pemBlockType = "PRIVATE KEY"
)

// Key is a signing key of a test identity provider. It signs ID tokens with RS256 and names
// itself in their header.
type Key struct {
	ID      string
	private *rsa.PrivateKey
}

// GenerateKey makes a new signing key with the given key id.
func GenerateKey(id string) (Key, error) {
	private, err := rsa.GenerateKey(rand.Reader, keyBits)
	if err != nil {
		return Key{}, fmt.Errorf("generate a signing key: %w", err)
	}
	return Key{ID: id, private: private}, nil
}

// ParseKey reads a signing key written by PEM.
func ParseKey(id string, encoded []byte) (Key, error) {
	block, _ := pem.Decode(encoded)
	if block == nil || block.Type != pemBlockType {
		return Key{}, errors.New("not a PEM-encoded private key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return Key{}, fmt.Errorf("read the private key: %w", err)
	}
	private, isRSA := parsed.(*rsa.PrivateKey)
	if !isRSA {
		return Key{}, errors.New("the private key is not an RSA key")
	}
	return Key{ID: id, private: private}, nil
}

// PEM writes the private key, PKCS #8 in PEM.
func (k Key) PEM() ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(k.private)
	if err != nil {
		return nil, fmt.Errorf("write the private key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: pemBlockType, Bytes: der}), nil
}

// Sign signs claims, naming the key in the header.
func (k Key) Sign(claims map[string]any) (string, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims(claims))
	token.Header["kid"] = k.ID
	return token.SignedString(k.private)
}

// KeySet returns the public halves of keys as a JSON Web Key Set, as an issuer publishes them
// and as a provider carries them inline.
func KeySet(keys ...Key) jose.JSONWebKeySet {
	var set jose.JSONWebKeySet
	for _, key := range keys {
		set.Keys = append(set.Keys, jose.JSONWebKey{Key: &key.private.PublicKey, KeyID: key.ID, Algorithm: "RS256", Use: "sig"})
	}
	return set
}

// JWKS returns KeySet written as JSON.
func JWKS(keys ...Key) (string, error) {
	raw, err := json.Marshal(KeySet(keys...))
	if err != nil {
		return "", fmt.Errorf("write the key set: %w", err)
	}
	return string(raw), nil
}

// IDTokenClaims returns the claims of an ID token of an issuer for a subject and an audience,
// valid for lifetime from now. Callers add or change claims before signing.
func IDTokenClaims(issuer, subject, audience string, now time.Time, lifetime time.Duration) map[string]any {
	return map[string]any{
		"iss": issuer, "sub": subject, "aud": audience,
		"iat": now.Unix(), "exp": now.Add(lifetime).Unix(),
	}
}
