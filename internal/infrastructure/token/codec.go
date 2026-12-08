// Package token signs and verifies the credentials of the platform: platform access tokens
// (EdDSA) and JWTs signed with service account keys (RS256).
package token

import (
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
)

const (
	accessTokenIssuer = "cloud-in-k8s"
	// MaxLifetime bounds every token the platform issues or accepts.
	MaxLifetime = time.Hour
	keyIDClaim  = "kid"
	// clockSkew is how far a client's clock may run ahead of or behind the gateway's.
	clockSkew = 30 * time.Second
)

// Codec implements auth.TokenCodec.
type Codec struct {
	signingKey ed25519.PrivateKey
}

// NewCodec builds a codec from the platform signing key, a PEM-encoded PKCS#8 Ed25519 key.
func NewCodec(signingKeyPEM []byte) (*Codec, error) {
	block, _ := pem.Decode(signingKeyPEM)
	if block == nil {
		return nil, errors.New("signing key is not PEM encoded")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse signing key: %w", err)
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("signing key is not an Ed25519 key")
	}
	return &Codec{signingKey: key}, nil
}

type accessClaims struct {
	jwt.RegisteredClaims
	KeyID string `json:"kid"`
}

// IssueAccessToken signs a platform access token for a service account.
func (c *Codec) IssueAccessToken(claims auth.Claims, now time.Time) (auth.AccessToken, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, accessClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    accessTokenIssuer,
			Subject:   claims.Email,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(MaxLifetime)),
		},
		KeyID: claims.KeyID,
	})
	signed, err := token.SignedString(c.signingKey)
	if err != nil {
		return auth.AccessToken{}, fmt.Errorf("sign access token: %w", err)
	}
	return auth.AccessToken{Value: signed, Lifetime: MaxLifetime}, nil
}

// ParseAccessToken verifies a platform access token. A token signed with another algorithm
// cannot be a platform token and yields auth.ErrForeignToken.
func (c *Codec) ParseAccessToken(raw string, now time.Time) (auth.Claims, error) {
	unverified, _, err := jwt.NewParser().ParseUnverified(raw, &accessClaims{})
	if err != nil || unverified.Method.Alg() != jwt.SigningMethodEdDSA.Alg() {
		return auth.Claims{}, auth.ErrForeignToken
	}
	var claims accessClaims
	_, err = jwt.ParseWithClaims(raw, &claims,
		func(*jwt.Token) (any, error) { return c.signingKey.Public(), nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(accessTokenIssuer),
		jwt.WithLeeway(clockSkew),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(func() time.Time { return now }),
	)
	if err != nil {
		return auth.Claims{}, fmt.Errorf("invalid access token: %w", err)
	}
	return auth.Claims{Email: claims.Subject, KeyID: claims.KeyID}, nil
}

// PeekServiceAccountJWT reads the issuer and key id of a JWT without verifying it.
func (c *Codec) PeekServiceAccountJWT(raw string) (auth.Claims, error) {
	var claims jwt.RegisteredClaims
	token, _, err := jwt.NewParser().ParseUnverified(raw, &claims)
	if err != nil {
		return auth.Claims{}, fmt.Errorf("malformed JWT: %w", err)
	}
	keyID, _ := token.Header[keyIDClaim].(string)
	return auth.Claims{Email: claims.Issuer, KeyID: keyID}, nil
}

// VerifyServiceAccountJWT checks a JWT against the certificate of the key that signed it.
func (c *Codec) VerifyServiceAccountJWT(raw string, certificatePEM []byte, check auth.JWTCheck, now time.Time) error {
	publicKey, err := PublicKeyFromCertificate(certificatePEM)
	if err != nil {
		return err
	}
	var claims jwt.RegisteredClaims
	_, err = jwt.ParseWithClaims(raw, &claims,
		func(*jwt.Token) (any, error) { return publicKey, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithAudience(check.Audiences...),
		jwt.WithLeeway(clockSkew),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(func() time.Time { return now }),
	)
	if err != nil {
		return fmt.Errorf("invalid service account JWT (issuer %q, audience %q): %w", claims.Issuer, claims.Audience, err)
	}
	if claims.IssuedAt == nil || claims.ExpiresAt.Sub(claims.IssuedAt.Time) > MaxLifetime {
		return errors.New("service account JWT lifetime exceeds one hour")
	}
	if check.RequireSubject && claims.Subject != claims.Issuer {
		return errors.New("service account JWT subject differs from its issuer")
	}
	return nil
}

// PublicKeyFromCertificate extracts the RSA public key of a PEM-encoded X.509 certificate.
func PublicKeyFromCertificate(certificatePEM []byte) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(certificatePEM)
	if block == nil {
		return nil, errors.New("certificate is not PEM encoded")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse certificate: %w", err)
	}
	publicKey, ok := certificate.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("certificate does not hold an RSA key")
	}
	return publicKey, nil
}
