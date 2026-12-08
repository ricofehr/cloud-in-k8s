package store

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// SigningKeySecret holds the key that signs platform access tokens.
	SigningKeySecret = "cloud-in-k8s-signing-key"
	// AdminKeySecret holds the key file of the bootstrap administrator.
	AdminKeySecret = "cloud-in-k8s-admin-key"

	signingKeyField = "signing-key.pem"
	adminKeyField   = "key.json"
)

// Secrets keeps the platform's own secrets in its namespace.
type Secrets struct {
	Client    client.Client
	Namespace string
}

// EnsureSigningKey returns the platform signing key, generating and storing it on first use.
// Replicas racing on the first start all end up with the key that was stored first.
func (s *Secrets) EnsureSigningKey(ctx context.Context, generate func() ([]byte, error)) ([]byte, error) {
	key := client.ObjectKey{Namespace: s.Namespace, Name: SigningKeySecret}
	secret := &corev1.Secret{}
	err := s.Client.Get(ctx, key, secret)
	if err == nil {
		return secret.Data[signingKeyField], nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, err
	}
	generated, err := generate()
	if err != nil {
		return nil, err
	}
	secret = &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: s.Namespace, Name: SigningKeySecret},
		Data:       map[string][]byte{signingKeyField: generated},
	}
	err = s.Client.Create(ctx, secret)
	if apierrors.IsAlreadyExists(err) {
		err = s.Client.Get(ctx, key, secret)
	}
	if err != nil {
		return nil, err
	}
	return secret.Data[signingKeyField], nil
}

// AdminKeyExists reports whether the administrator key file was already delivered.
func (s *Secrets) AdminKeyExists(ctx context.Context) (bool, error) {
	err := s.Client.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: AdminKeySecret}, &corev1.Secret{})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// SaveAdminKey delivers the administrator key file as a Secret.
func (s *Secrets) SaveAdminKey(ctx context.Context, keyFile []byte) error {
	return s.Client.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: s.Namespace, Name: AdminKeySecret},
		Data:       map[string][]byte{adminKeyField: keyFile},
	})
}
