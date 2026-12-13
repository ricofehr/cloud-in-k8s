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
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
)

const (
	accessTokenIssuer = "cloud-in-k8s"
	// MaxLifetime bounds every service account token the platform issues or accepts.
	MaxLifetime = time.Hour
	// workforceType is the "typ" claim of a federated access token. A token without one is a
	// service account token, as every token issued before federation is.
	workforceType = "workforce"
	keyIDClaim    = "kid"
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
	KeyID string `json:"kid,omitempty"`
	// Type and what follows are set on federated access tokens only.
	Type        string            `json:"typ,omitempty"`
	Pool        string            `json:"pool,omitempty"`
	PoolUID     string            `json:"pool_uid,omitempty"`
	Provider    string            `json:"provider,omitempty"`
	ProviderUID string            `json:"provider_uid,omitempty"`
	Groups      []string          `json:"groups,omitempty"`
	Attributes  map[string]string `json:"attrs,omitempty"`
	DisplayName string            `json:"name,omitempty"`
}

// IssueAccessToken signs a platform access token for a service account.
func (c *Codec) IssueAccessToken(claims auth.Claims, now time.Time) (auth.AccessToken, error) {
	return c.sign(accessClaims{RegisteredClaims: registered(claims.Email, now, MaxLifetime), KeyID: claims.KeyID}, MaxLifetime)
}

// IssueWorkforceToken signs a platform access token for a federated person. Its subject is the
// principal identifier of the person.
func (c *Codec) IssueWorkforceToken(claims auth.WorkforceClaims, lifetime time.Duration, now time.Time) (auth.AccessToken, error) {
	if lifetime <= 0 || lifetime > iam.MaxSessionDuration {
		return auth.AccessToken{}, fmt.Errorf("federated token lifetime %s is outside (0, %s]", lifetime, iam.MaxSessionDuration)
	}
	if claims.PoolUID == "" || claims.Provider == "" || claims.ProviderUID == "" || !iam.ValidSubject(claims.Subject) {
		return auth.AccessToken{}, errors.New("a federated token needs a pool UID, a provider, a provider UID and a valid subject")
	}
	return c.sign(accessClaims{
		RegisteredClaims: registered(iam.WorkforceSubjectMember(claims.Pool, claims.Subject), now, lifetime),
		Type:             workforceType, Pool: claims.Pool, PoolUID: claims.PoolUID,
		Provider: claims.Provider, ProviderUID: claims.ProviderUID,
		Groups: claims.Groups, Attributes: claims.Attributes, DisplayName: claims.DisplayName,
	}, lifetime)
}

func registered(subject string, now time.Time, lifetime time.Duration) jwt.RegisteredClaims {
	return jwt.RegisteredClaims{
		Issuer: accessTokenIssuer, Subject: subject,
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(lifetime)),
	}
}

func (c *Codec) sign(claims accessClaims, lifetime time.Duration) (auth.AccessToken, error) {
	signed, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(c.signingKey)
	if err != nil {
		return auth.AccessToken{}, fmt.Errorf("sign access token: %w", err)
	}
	return auth.AccessToken{Value: signed, Lifetime: lifetime}, nil
}

// ParseAccessToken verifies a platform access token of either kind. A token signed with
// another algorithm cannot be a platform token and yields auth.ErrForeignToken.
func (c *Codec) ParseAccessToken(raw string, now time.Time) (auth.ParsedToken, error) {
	unverified, _, err := jwt.NewParser().ParseUnverified(raw, &accessClaims{})
	if err != nil || unverified.Method.Alg() != jwt.SigningMethodEdDSA.Alg() {
		return auth.ParsedToken{}, auth.ErrForeignToken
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
		return auth.ParsedToken{}, fmt.Errorf("invalid access token: %w", err)
	}
	var parsed auth.ParsedToken
	switch claims.Type {
	case "":
		parsed = auth.ParsedToken{Claims: auth.Claims{Email: claims.Subject, KeyID: claims.KeyID}}
	case workforceType:
		if parsed, err = workforceToken(claims); err != nil {
			return auth.ParsedToken{}, err
		}
	default:
		return auth.ParsedToken{}, fmt.Errorf("access token of unknown type %q", claims.Type)
	}
	parsed.Issuer, parsed.ExpiresAt = claims.Issuer, claims.ExpiresAt.Time
	if claims.IssuedAt != nil {
		parsed.IssuedAt = claims.IssuedAt.Time
	}
	return parsed, nil
}

func workforceToken(claims accessClaims) (auth.ParsedToken, error) {
	pool, subject, ok := iam.ParseWorkforceSubjectMember(claims.Subject)
	if !ok || pool != claims.Pool || claims.PoolUID == "" || claims.Provider == "" || claims.ProviderUID == "" {
		return auth.ParsedToken{}, errors.New("federated access token without a valid principal, pool UID, provider or provider UID")
	}
	return auth.ParsedToken{Kind: iam.WorkforceIdentity, Workforce: auth.WorkforceClaims{
		Pool: pool, PoolUID: claims.PoolUID, Provider: claims.Provider, ProviderUID: claims.ProviderUID, Subject: subject,
		Groups: claims.Groups, Attributes: claims.Attributes, DisplayName: claims.DisplayName,
	}}, nil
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
