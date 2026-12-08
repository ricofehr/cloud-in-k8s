package store

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// Accounts stores service accounts as IAMServiceAccount resources in their project namespace.
type Accounts struct {
	Client client.Client
}

func accountLabel(projectID, accountID string) string {
	return "service account " + domain.Email(accountID, projectID)
}

func (s *Accounts) Create(ctx context.Context, account domain.ServiceAccount) (domain.ServiceAccount, error) {
	if !validNames(account.ProjectID) {
		return domain.ServiceAccount{}, notFound(projectLabel(account.ProjectID))
	}
	object := &v1alpha1.IAMServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Namespace: v1alpha1.ProjectNamespace(account.ProjectID), Name: account.AccountID},
		Spec:       accountSpec(account),
	}
	if err := s.Client.Create(ctx, object); err != nil {
		if apierrors.IsNotFound(err) {
			// Creation only reports "not found" for the namespace, that is, for the project.
			return domain.ServiceAccount{}, mapError(err, projectLabel(account.ProjectID))
		}
		return domain.ServiceAccount{}, mapError(err, accountLabel(account.ProjectID, account.AccountID))
	}
	return account, nil
}

func (s *Accounts) Get(ctx context.Context, projectID, accountID string) (domain.ServiceAccount, error) {
	object, err := s.get(ctx, projectID, accountID)
	if err != nil {
		return domain.ServiceAccount{}, err
	}
	return toAccount(projectID, object), nil
}

func (s *Accounts) List(ctx context.Context, projectID string) ([]domain.ServiceAccount, error) {
	if !validNames(projectID) {
		return []domain.ServiceAccount{}, nil
	}
	list := &v1alpha1.IAMServiceAccountList{}
	if err := s.Client.List(ctx, list, client.InNamespace(v1alpha1.ProjectNamespace(projectID))); err != nil {
		return nil, mapError(err, fmt.Sprintf("service accounts of project %q", projectID))
	}
	accounts := make([]domain.ServiceAccount, 0, len(list.Items))
	for i := range list.Items {
		accounts = append(accounts, toAccount(projectID, &list.Items[i]))
	}
	return accounts, nil
}

// Update reads the account, applies mutate and writes it back with the resource version it
// read, so the API server refuses the write if the account changed in between.
func (s *Accounts) Update(ctx context.Context, projectID, accountID string, mutate func(*domain.ServiceAccount) error) (domain.ServiceAccount, error) {
	object, err := s.get(ctx, projectID, accountID)
	if err != nil {
		return domain.ServiceAccount{}, err
	}
	account := toAccount(projectID, object)
	if err := mutate(&account); err != nil {
		return domain.ServiceAccount{}, err
	}
	object.Spec = accountSpec(account)
	if err := s.Client.Update(ctx, object); err != nil {
		return domain.ServiceAccount{}, mapError(err, accountLabel(projectID, accountID))
	}
	return account, nil
}

func (s *Accounts) Delete(ctx context.Context, projectID, accountID string) error {
	if !validNames(projectID, accountID) {
		return notFound(accountLabel(projectID, accountID))
	}
	object := &v1alpha1.IAMServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Namespace: v1alpha1.ProjectNamespace(projectID), Name: accountID},
	}
	return mapError(s.Client.Delete(ctx, object), accountLabel(projectID, accountID))
}

func (s *Accounts) get(ctx context.Context, projectID, accountID string) (*v1alpha1.IAMServiceAccount, error) {
	if !validNames(projectID, accountID) {
		return nil, notFound(accountLabel(projectID, accountID))
	}
	object := &v1alpha1.IAMServiceAccount{}
	key := client.ObjectKey{Namespace: v1alpha1.ProjectNamespace(projectID), Name: accountID}
	if err := s.Client.Get(ctx, key, object); err != nil {
		return nil, mapError(err, accountLabel(projectID, accountID))
	}
	return object, nil
}

func accountSpec(account domain.ServiceAccount) v1alpha1.IAMServiceAccountSpec {
	return v1alpha1.IAMServiceAccountSpec{
		DisplayName: account.DisplayName, Description: account.Description,
		Disabled: account.Disabled, UniqueID: account.UniqueID,
	}
}

func toAccount(projectID string, object *v1alpha1.IAMServiceAccount) domain.ServiceAccount {
	return domain.ServiceAccount{
		ProjectID: projectID, AccountID: object.Name,
		DisplayName: object.Spec.DisplayName, Description: object.Spec.Description,
		Disabled: object.Spec.Disabled, UniqueID: object.Spec.UniqueID,
	}
}
