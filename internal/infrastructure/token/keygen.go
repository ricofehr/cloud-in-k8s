package token

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
)

const (
	rsaKeyBits  = 2048
	keyIDBytes  = 20
	keyValidity = 10 * 365 * 24 * time.Hour
)

// KeyGenerator implements iam.KeyGenerator with RSA-2048 keys and self-signed certificates.
type KeyGenerator struct{}

// Generate creates a key pair for a service account.
func (KeyGenerator) Generate(email string, now time.Time) (iam.GeneratedKey, error) {
	privateKey, err := rsa.GenerateKey(rand.Reader, rsaKeyBits)
	if err != nil {
		return iam.GeneratedKey{}, fmt.Errorf("generate RSA key: %w", err)
	}
	idBytes := make([]byte, keyIDBytes)
	if _, err := rand.Read(idBytes); err != nil {
		return iam.GeneratedKey{}, fmt.Errorf("generate key id: %w", err)
	}
	validAfter, validBefore := now.UTC().Truncate(time.Second), now.UTC().Truncate(time.Second).Add(keyValidity)
	template := &x509.Certificate{
		SerialNumber: new(big.Int).SetBytes(idBytes),
		Subject:      pkix.Name{CommonName: email},
		NotBefore:    validAfter,
		NotAfter:     validBefore,
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	certificate, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return iam.GeneratedKey{}, fmt.Errorf("create certificate: %w", err)
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return iam.GeneratedKey{}, fmt.Errorf("encode private key: %w", err)
	}
	return iam.GeneratedKey{
		ID:             hex.EncodeToString(idBytes),
		PrivateKeyPEM:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER}),
		CertificatePEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate}),
		ValidAfter:     validAfter,
		ValidBefore:    validBefore,
	}, nil
}

// NewSigningKey generates a platform signing key, PEM-encoded as NewCodec expects it.
func NewSigningKey() ([]byte, error) {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate signing key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return nil, fmt.Errorf("encode signing key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}
