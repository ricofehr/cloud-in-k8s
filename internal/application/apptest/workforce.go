package apptest

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
)

// WorkforcePoolStore is the in-memory workforce pool store. Every pool it creates gets a new
// UID, as a pool created again under the same id does in the cluster.
type WorkforcePoolStore struct{ m *Memory }

func poolNotFound(poolID string) error {
	return apierror.New(apierror.NotFound, "workforce pool %q not found", poolID)
}

func (s *WorkforcePoolStore) Create(_ context.Context, pool iam.WorkforcePool) (iam.WorkforcePool, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if _, exists := s.m.pools[pool.ID]; exists {
		return iam.WorkforcePool{}, apierror.New(apierror.AlreadyExists, "workforce pool %q already exists", pool.ID)
	}
	pool.UID = fmt.Sprintf("pool-uid-%d", s.m.next())
	s.m.pools[pool.ID] = pool
	return pool, nil
}

func (s *WorkforcePoolStore) Get(_ context.Context, poolID string) (iam.WorkforcePool, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	pool, exists := s.m.pools[poolID]
	if !exists {
		return iam.WorkforcePool{}, poolNotFound(poolID)
	}
	return pool, nil
}

func (s *WorkforcePoolStore) List(context.Context) ([]iam.WorkforcePool, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	pools := make([]iam.WorkforcePool, 0, len(s.m.pools))
	for _, pool := range s.m.pools {
		pools = append(pools, pool)
	}
	slices.SortFunc(pools, func(a, b iam.WorkforcePool) int { return strings.Compare(a.ID, b.ID) })
	return pools, nil
}

func (s *WorkforcePoolStore) Update(_ context.Context, poolID string, mutate func(*iam.WorkforcePool) error) (iam.WorkforcePool, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	pool, exists := s.m.pools[poolID]
	if !exists {
		return iam.WorkforcePool{}, poolNotFound(poolID)
	}
	if err := mutate(&pool); err != nil {
		return iam.WorkforcePool{}, err
	}
	s.m.pools[poolID] = pool
	return pool, nil
}

// Delete removes the pool of that UID and its providers at once. As the cluster store does with
// a UID precondition, it refuses with ABORTED when the pool of that id has another UID.
func (s *WorkforcePoolStore) Delete(_ context.Context, poolID, uid string) error {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	pool, exists := s.m.pools[poolID]
	if !exists {
		return poolNotFound(poolID)
	}
	if pool.UID != uid {
		return changedConcurrently(fmt.Sprintf("workforce pool %q", poolID))
	}
	delete(s.m.pools, poolID)
	for key, provider := range s.m.providers {
		if provider.Pool == poolID && provider.PoolUID == uid {
			delete(s.m.providers, key)
		}
	}
	return nil
}

func changedConcurrently(resource string) error {
	return apierror.New(apierror.Aborted, "%s was changed concurrently, read it again and retry", resource)
}

// WorkforceProviderStore is the in-memory store of workforce pool providers.
type WorkforceProviderStore struct{ m *Memory }

func providerKey(poolID, providerID string) string { return poolID + "/" + providerID }

func providerNotFound(poolID, providerID string) error {
	return apierror.New(apierror.NotFound, "provider %q of workforce pool %q not found", providerID, poolID)
}

// Create stores a provider of the current incarnation of its pool, with a new UID. A provider
// naming another incarnation of its pool is refused as NOT_FOUND, as the cluster store does.
func (s *WorkforceProviderStore) Create(_ context.Context, provider iam.WorkforcePoolProvider) (iam.WorkforcePoolProvider, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	pool, exists := s.m.pools[provider.Pool]
	if !exists || (provider.PoolUID != "" && provider.PoolUID != pool.UID) {
		return iam.WorkforcePoolProvider{}, poolNotFound(provider.Pool)
	}
	key := providerKey(provider.Pool, provider.ID)
	if _, exists := s.m.providers[key]; exists {
		return iam.WorkforcePoolProvider{}, apierror.New(apierror.AlreadyExists,
			"provider %q of workforce pool %q already exists", provider.ID, provider.Pool)
	}
	provider.PoolUID, provider.UID = pool.UID, fmt.Sprintf("provider-uid-%d", s.m.next())
	s.m.providers[key] = provider
	return provider, nil
}

// PutLeftover stores a provider as given, UIDs included, whether or not its pool exists: it
// stands for a provider the cluster still holds after its pool was deleted.
func (s *WorkforceProviderStore) PutLeftover(provider iam.WorkforcePoolProvider) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	s.m.providers[providerKey(provider.Pool, provider.ID)] = provider
}

func (s *WorkforceProviderStore) Get(_ context.Context, poolID, providerID string) (iam.WorkforcePoolProvider, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	provider, exists := s.m.providers[providerKey(poolID, providerID)]
	if !exists {
		return iam.WorkforcePoolProvider{}, providerNotFound(poolID, providerID)
	}
	return provider, nil
}

func (s *WorkforceProviderStore) List(_ context.Context, poolID string) ([]iam.WorkforcePoolProvider, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	providers := []iam.WorkforcePoolProvider{}
	for _, provider := range s.m.providers {
		if provider.Pool == poolID {
			providers = append(providers, provider)
		}
	}
	slices.SortFunc(providers, func(a, b iam.WorkforcePoolProvider) int { return strings.Compare(a.ID, b.ID) })
	return providers, nil
}

func (s *WorkforceProviderStore) Update(_ context.Context, poolID, providerID string, mutate func(*iam.WorkforcePoolProvider) error) (iam.WorkforcePoolProvider, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	key := providerKey(poolID, providerID)
	provider, exists := s.m.providers[key]
	if !exists {
		return iam.WorkforcePoolProvider{}, providerNotFound(poolID, providerID)
	}
	uid, poolUID := provider.UID, provider.PoolUID
	if err := mutate(&provider); err != nil {
		return iam.WorkforcePoolProvider{}, err
	}
	// As in the cluster, an update changes what the provider says, never which provider it is.
	provider.Pool, provider.ID, provider.UID, provider.PoolUID = poolID, providerID, uid, poolUID
	s.m.providers[key] = provider
	return provider, nil
}

// Delete removes the provider of that UID, refusing with ABORTED when the provider of that id
// has another UID.
func (s *WorkforceProviderStore) Delete(_ context.Context, poolID, providerID, uid string) error {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	key := providerKey(poolID, providerID)
	provider, exists := s.m.providers[key]
	if !exists {
		return providerNotFound(poolID, providerID)
	}
	if provider.UID != uid {
		return changedConcurrently(fmt.Sprintf("provider %q of workforce pool %q", providerID, poolID))
	}
	delete(s.m.providers, key)
	return nil
}

// DeleteCurrent deletes whichever pool holds the id now, as someone who has just read it does.
func (s *WorkforcePoolStore) DeleteCurrent(ctx context.Context, poolID string) error {
	pool, err := s.Get(ctx, poolID)
	if err != nil {
		return err
	}
	return s.Delete(ctx, poolID, pool.UID)
}

// DeleteCurrent deletes whichever provider holds the id now, as someone who has just read it
// does.
func (s *WorkforceProviderStore) DeleteCurrent(ctx context.Context, poolID, providerID string) error {
	provider, err := s.Get(ctx, poolID, providerID)
	if err != nil {
		return err
	}
	return s.Delete(ctx, poolID, providerID, provider.UID)
}
