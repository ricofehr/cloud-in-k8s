package store

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// WorkforcePools stores workforce pools as cluster-scoped IAMWorkforcePool resources. The UID
// of a pool is the UID of its object.
type WorkforcePools struct {
	Client client.Client
}

func poolLabel(poolID string) string { return fmt.Sprintf("workforce pool %q", poolID) }

func (s *WorkforcePools) Create(ctx context.Context, pool domain.WorkforcePool) (domain.WorkforcePool, error) {
	object := &v1alpha1.IAMWorkforcePool{ObjectMeta: metav1.ObjectMeta{Name: pool.ID}, Spec: poolSpec(pool)}
	if err := s.Client.Create(ctx, object); err != nil {
		return domain.WorkforcePool{}, mapError(err, poolLabel(pool.ID))
	}
	return toPool(object), nil
}

func (s *WorkforcePools) Get(ctx context.Context, poolID string) (domain.WorkforcePool, error) {
	object, err := s.get(ctx, poolID)
	if err != nil {
		return domain.WorkforcePool{}, err
	}
	return toPool(object), nil
}

func (s *WorkforcePools) List(ctx context.Context) ([]domain.WorkforcePool, error) {
	list := &v1alpha1.IAMWorkforcePoolList{}
	if err := s.Client.List(ctx, list); err != nil {
		return nil, mapError(err, "workforce pools")
	}
	pools := make([]domain.WorkforcePool, 0, len(list.Items))
	for i := range list.Items {
		pools = append(pools, toPool(&list.Items[i]))
	}
	return pools, nil
}

// Update reads the pool, applies mutate and writes it back with the resource version it read,
// so the API server refuses the write if the pool changed in between.
func (s *WorkforcePools) Update(ctx context.Context, poolID string, mutate func(*domain.WorkforcePool) error) (domain.WorkforcePool, error) {
	object, err := s.get(ctx, poolID)
	if err != nil {
		return domain.WorkforcePool{}, err
	}
	pool := toPool(object)
	if err := mutate(&pool); err != nil {
		return domain.WorkforcePool{}, err
	}
	object.Spec = poolSpec(pool)
	if err := s.Client.Update(ctx, object); err != nil {
		return domain.WorkforcePool{}, mapError(err, poolLabel(poolID))
	}
	return toPool(object), nil
}

// Delete removes the pool of that UID, then its providers. The API server checks the UID: a
// pool created under the same name since uid was read is refused as a conflict, answered
// ABORTED, and stays. The providers are owned by the pool, so the garbage collector removes
// them too, but not at once: deleting them here is what makes them gone when the call returns.
// Only the providers of that very pool are deleted, each by its own UID, so that those of a pool
// created again under the same name are not.
func (s *WorkforcePools) Delete(ctx context.Context, poolID, uid string) error {
	if !validNames(poolID) {
		return notFound(poolLabel(poolID))
	}
	object := &v1alpha1.IAMWorkforcePool{ObjectMeta: metav1.ObjectMeta{Name: poolID}}
	if err := s.Client.Delete(ctx, object, withUID(uid)); err != nil {
		return mapError(err, poolLabel(poolID))
	}
	providers := &v1alpha1.IAMWorkforcePoolProviderList{}
	if err := s.Client.List(ctx, providers, client.MatchingLabels{v1alpha1.WorkforcePoolLabel: poolID}); err != nil {
		return mapError(err, "providers of "+poolLabel(poolID))
	}
	for i := range providers.Items {
		provider := &providers.Items[i]
		if ownerPoolUID(provider) != uid {
			continue
		}
		err := s.Client.Delete(ctx, provider, withUID(string(provider.UID)))
		if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return mapError(err, "providers of "+poolLabel(poolID))
		}
	}
	return nil
}

// withUID makes a delete apply only to the object of that UID.
func withUID(uid string) client.Preconditions {
	objectUID := types.UID(uid)
	return client.Preconditions{UID: &objectUID}
}

func (s *WorkforcePools) get(ctx context.Context, poolID string) (*v1alpha1.IAMWorkforcePool, error) {
	if !validNames(poolID) {
		return nil, notFound(poolLabel(poolID))
	}
	object := &v1alpha1.IAMWorkforcePool{}
	if err := s.Client.Get(ctx, client.ObjectKey{Name: poolID}, object); err != nil {
		return nil, mapError(err, poolLabel(poolID))
	}
	return object, nil
}

func poolSpec(pool domain.WorkforcePool) v1alpha1.IAMWorkforcePoolSpec {
	return v1alpha1.IAMWorkforcePoolSpec{
		Parent: pool.Parent, DisplayName: pool.DisplayName, Description: pool.Description, Disabled: pool.Disabled,
		SessionDuration: metav1.Duration{Duration: pool.SessionDuration}, Declared: pool.Declared,
	}
}

func toPool(object *v1alpha1.IAMWorkforcePool) domain.WorkforcePool {
	return domain.WorkforcePool{
		ID: object.Name, Parent: object.Spec.Parent, DisplayName: object.Spec.DisplayName, Description: object.Spec.Description,
		Disabled: object.Spec.Disabled, SessionDuration: object.Spec.SessionDuration.Duration, Declared: object.Spec.Declared,
		UID: string(object.UID),
	}
}

// WorkforceProviders stores workforce pool providers as cluster-scoped
// IAMWorkforcePoolProvider resources named "<pool>.<provider>", owned by their pool.
type WorkforceProviders struct {
	Client client.Client
}

const workforcePoolKind = "IAMWorkforcePool"

func providerLabel(poolID, providerID string) string {
	return fmt.Sprintf("provider %q of workforce pool %q", providerID, poolID)
}

// Create stores a provider owned by its pool, so that Kubernetes garbage-collects it with the
// pool; the owner reference records which incarnation of the pool it belongs to. It fails with
// NOT_FOUND when the pool does not exist, or when provider.PoolUID names another incarnation of
// it.
func (s *WorkforceProviders) Create(ctx context.Context, provider domain.WorkforcePoolProvider) (domain.WorkforcePoolProvider, error) {
	if !validNames(provider.ID) {
		return domain.WorkforcePoolProvider{}, notFound(providerLabel(provider.Pool, provider.ID))
	}
	pool, err := (&WorkforcePools{Client: s.Client}).get(ctx, provider.Pool)
	if err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	if provider.PoolUID != "" && provider.PoolUID != string(pool.UID) {
		return domain.WorkforcePoolProvider{}, notFound(poolLabel(provider.Pool))
	}
	object := &v1alpha1.IAMWorkforcePoolProvider{
		ObjectMeta: metav1.ObjectMeta{
			Name:   v1alpha1.WorkforceProviderName(provider.Pool, provider.ID),
			Labels: map[string]string{v1alpha1.WorkforcePoolLabel: provider.Pool},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: v1alpha1.GroupVersion.String(), Kind: workforcePoolKind, Name: pool.Name, UID: pool.UID,
			}},
		},
		Spec: providerSpec(provider),
	}
	if err := s.Client.Create(ctx, object); err != nil {
		return domain.WorkforcePoolProvider{}, mapError(err, providerLabel(provider.Pool, provider.ID))
	}
	return toProvider(object), nil
}

func (s *WorkforceProviders) Get(ctx context.Context, poolID, providerID string) (domain.WorkforcePoolProvider, error) {
	object, err := s.get(ctx, poolID, providerID)
	if err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	return toProvider(object), nil
}

func (s *WorkforceProviders) List(ctx context.Context, poolID string) ([]domain.WorkforcePoolProvider, error) {
	if !validNames(poolID) {
		return []domain.WorkforcePoolProvider{}, nil
	}
	list := &v1alpha1.IAMWorkforcePoolProviderList{}
	if err := s.Client.List(ctx, list, client.MatchingLabels{v1alpha1.WorkforcePoolLabel: poolID}); err != nil {
		return nil, mapError(err, "providers of "+poolLabel(poolID))
	}
	providers := make([]domain.WorkforcePoolProvider, 0, len(list.Items))
	for i := range list.Items {
		providers = append(providers, toProvider(&list.Items[i]))
	}
	return providers, nil
}

// Update reads the provider, applies mutate and writes it back with the resource version it
// read, so the API server refuses the write if the provider changed in between.
func (s *WorkforceProviders) Update(ctx context.Context, poolID, providerID string, mutate func(*domain.WorkforcePoolProvider) error) (domain.WorkforcePoolProvider, error) {
	object, err := s.get(ctx, poolID, providerID)
	if err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	provider := toProvider(object)
	if err := mutate(&provider); err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	object.Spec = providerSpec(provider)
	object.Spec.Pool = poolID
	if err := s.Client.Update(ctx, object); err != nil {
		return domain.WorkforcePoolProvider{}, mapError(err, providerLabel(poolID, providerID))
	}
	return toProvider(object), nil
}

// Delete removes the provider of that UID; a provider created under the same name since uid was
// read is refused as a conflict, answered ABORTED, and stays.
func (s *WorkforceProviders) Delete(ctx context.Context, poolID, providerID, uid string) error {
	if !validNames(poolID, providerID) {
		return notFound(providerLabel(poolID, providerID))
	}
	object := &v1alpha1.IAMWorkforcePoolProvider{ObjectMeta: metav1.ObjectMeta{Name: v1alpha1.WorkforceProviderName(poolID, providerID)}}
	return mapError(s.Client.Delete(ctx, object, withUID(uid)), providerLabel(poolID, providerID))
}

func (s *WorkforceProviders) get(ctx context.Context, poolID, providerID string) (*v1alpha1.IAMWorkforcePoolProvider, error) {
	if !validNames(poolID, providerID) {
		return nil, notFound(providerLabel(poolID, providerID))
	}
	object := &v1alpha1.IAMWorkforcePoolProvider{}
	if err := s.Client.Get(ctx, client.ObjectKey{Name: v1alpha1.WorkforceProviderName(poolID, providerID)}, object); err != nil {
		return nil, mapError(err, providerLabel(poolID, providerID))
	}
	return object, nil
}

func providerSpec(provider domain.WorkforcePoolProvider) v1alpha1.IAMWorkforcePoolProviderSpec {
	return v1alpha1.IAMWorkforcePoolProviderSpec{
		Pool: provider.Pool, DisplayName: provider.DisplayName, Description: provider.Description, Disabled: provider.Disabled,
		OIDC: v1alpha1.WorkforceOIDC{
			IssuerURI: provider.IssuerURI, ClientID: provider.ClientID, JWKSJSON: provider.JWKS,
			WebSSOResponseType: provider.WebSSOResponseType, WebSSOAssertionClaimsBehavior: provider.WebSSOAssertionClaimsBehavior,
		},
		AttributeMapping: provider.AttributeMapping, Declared: provider.Declared,
	}
}

func toProvider(object *v1alpha1.IAMWorkforcePoolProvider) domain.WorkforcePoolProvider {
	spec := object.Spec
	return domain.WorkforcePoolProvider{
		Pool: spec.Pool, ID: object.Name[len(spec.Pool)+1:],
		DisplayName: spec.DisplayName, Description: spec.Description, Disabled: spec.Disabled,
		IssuerURI: spec.OIDC.IssuerURI, ClientID: spec.OIDC.ClientID, JWKS: spec.OIDC.JWKSJSON,
		WebSSOResponseType: spec.OIDC.WebSSOResponseType, WebSSOAssertionClaimsBehavior: spec.OIDC.WebSSOAssertionClaimsBehavior,
		AttributeMapping: spec.AttributeMapping, Declared: spec.Declared,
		UID: string(object.UID), PoolUID: ownerPoolUID(object),
	}
}

// ownerPoolUID returns the UID of the pool a provider was created in, read from its owner
// reference; empty when it has none, which matches no pool.
func ownerPoolUID(object *v1alpha1.IAMWorkforcePoolProvider) string {
	for _, owner := range object.OwnerReferences {
		if owner.APIVersion == v1alpha1.GroupVersion.String() && owner.Kind == workforcePoolKind && owner.Name == object.Spec.Pool {
			return string(owner.UID)
		}
	}
	return ""
}
