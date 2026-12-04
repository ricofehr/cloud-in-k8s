// Package tokentest signs service account JWTs the way Google client libraries do, for tests.
package tokentest

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// JWT describes a service-account-signed JWT. Zero values leave the claim out.
type JWT struct {
	KeyID    string
	Issuer   string
	Subject  string
	Audience string
	IssuedAt time.Time
	Lifetime time.Duration
}

// Sign signs the JWT with a PEM-encoded RSA private key.
func Sign(t testing.TB, privateKeyPEM []byte, spec JWT) string {
	t.Helper()
	key, err := jwt.ParseRSAPrivateKeyFromPEM(privateKeyPEM)
	if err != nil {
		t.Fatalf("parse private key: %v", err)
	}
	claims := jwt.MapClaims{"iat": spec.IssuedAt.Unix(), "exp": spec.IssuedAt.Add(spec.Lifetime).Unix()}
	for name, value := range map[string]string{"iss": spec.Issuer, "sub": spec.Subject, "aud": spec.Audience} {
		if value != "" {
			claims[name] = value
		}
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = spec.KeyID
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("sign JWT: %v", err)
	}
	return signed
}
