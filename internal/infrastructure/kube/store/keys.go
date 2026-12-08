package store

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// Keys stores the public half of service account keys as IAMServiceAccountKey resources.
type Keys struct {
	Client client.Client
}

func keyLabel(keyID string) string { return fmt.Sprintf("key %q", keyID) }

// Create stores a key owned by its service account, so that Kubernetes garbage-collects it with
// the account. It fails when the account is gone or is no longer the one the key was made for.
func (s *Keys) Create(ctx context.Context, key domain.Key) (domain.Key, error) {
	owner, err := (&Accounts{Client: s.Client}).get(ctx, key.ProjectID, key.AccountID)
	if err != nil {
		return domain.Key{}, err
	}
	if owner.Spec.UniqueID != key.AccountUniqueID {
		return domain.Key{}, notFound(accountLabel(key.ProjectID, key.AccountID))
	}
	object := &v1alpha1.IAMServiceAccountKey{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: v1alpha1.ProjectNamespace(key.ProjectID), Name: key.ID,
			Labels: map[string]string{v1alpha1.ServiceAccountLabel: key.AccountID},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: v1alpha1.GroupVersion.String(), Kind: "IAMServiceAccount", Name: owner.Name, UID: owner.UID,
			}},
		},
		Spec: v1alpha1.IAMServiceAccountKeySpec{
			ServiceAccount: key.AccountID, ServiceAccountUniqueID: key.AccountUniqueID, CertificatePEM: string(key.CertificatePEM),
			ValidAfter: metav1.NewTime(key.ValidAfter), ValidBefore: metav1.NewTime(key.ValidBefore),
		},
	}
	if err := s.Client.Create(ctx, object); err != nil {
		return domain.Key{}, mapError(err, keyLabel(key.ID))
	}
	return key, nil
}

func (s *Keys) Get(ctx context.Context, projectID, accountID, keyID string) (domain.Key, error) {
	if !validNames(projectID, accountID, keyID) {
		return domain.Key{}, notFound(keyLabel(keyID))
	}
	object := &v1alpha1.IAMServiceAccountKey{}
	objectKey := client.ObjectKey{Namespace: v1alpha1.ProjectNamespace(projectID), Name: keyID}
	if err := s.Client.Get(ctx, objectKey, object); err != nil {
		return domain.Key{}, mapError(err, keyLabel(keyID))
	}
	if object.Spec.ServiceAccount != accountID {
		return domain.Key{}, apierror.New(apierror.NotFound, "%s not found", keyLabel(keyID))
	}
	return toKey(projectID, object), nil
}

func (s *Keys) List(ctx context.Context, projectID, accountID string) ([]domain.Key, error) {
	if !validNames(projectID, accountID) {
		return []domain.Key{}, nil
	}
	list := &v1alpha1.IAMServiceAccountKeyList{}
	err := s.Client.List(ctx, list,
		client.InNamespace(v1alpha1.ProjectNamespace(projectID)),
		client.MatchingLabels{v1alpha1.ServiceAccountLabel: accountID})
	if err != nil {
		return nil, mapError(err, "keys of "+accountLabel(projectID, accountID))
	}
	keys := make([]domain.Key, 0, len(list.Items))
	for i := range list.Items {
		keys = append(keys, toKey(projectID, &list.Items[i]))
	}
	return keys, nil
}

func (s *Keys) Delete(ctx context.Context, projectID, accountID, keyID string) error {
	if _, err := s.Get(ctx, projectID, accountID, keyID); err != nil {
		return err
	}
	object := &v1alpha1.IAMServiceAccountKey{
		ObjectMeta: metav1.ObjectMeta{Namespace: v1alpha1.ProjectNamespace(projectID), Name: keyID},
	}
	return mapError(s.Client.Delete(ctx, object), keyLabel(keyID))
}

func toKey(projectID string, object *v1alpha1.IAMServiceAccountKey) domain.Key {
	return domain.Key{
		ProjectID: projectID, AccountID: object.Spec.ServiceAccount, ID: object.Name,
		AccountUniqueID: object.Spec.ServiceAccountUniqueID,
		CertificatePEM:  []byte(object.Spec.CertificatePEM),
		ValidAfter:      object.Spec.ValidAfter.Time, ValidBefore: object.Spec.ValidBefore.Time,
	}
}
