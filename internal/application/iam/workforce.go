package iam

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
)

// WorkforcePoolStore persists workforce pools. The store gives each pool its UID.
type WorkforcePoolStore interface {
	Create(ctx context.Context, pool domain.WorkforcePool) (domain.WorkforcePool, error)
	Get(ctx context.Context, poolID string) (domain.WorkforcePool, error)
	List(ctx context.Context) ([]domain.WorkforcePool, error)
	// Update applies mutate to the stored pool and writes the result back, refusing with ABORTED
	// when the pool changed in between.
	Update(ctx context.Context, poolID string, mutate func(*domain.WorkforcePool) error) (domain.WorkforcePool, error)
	// Delete removes the pool of that UID and its providers at once. It answers ABORTED when the
	// pool of that id is another one, created since uid was read: a delete aimed at one pool never
	// removes a pool that took its id.
	Delete(ctx context.Context, poolID, uid string) error
}

// WorkforceProviderStore persists the providers of workforce pools.
type WorkforceProviderStore interface {
	// Create stores a provider of an existing pool; it answers NOT_FOUND when the pool is gone.
	Create(ctx context.Context, provider domain.WorkforcePoolProvider) (domain.WorkforcePoolProvider, error)
	Get(ctx context.Context, poolID, providerID string) (domain.WorkforcePoolProvider, error)
	List(ctx context.Context, poolID string) ([]domain.WorkforcePoolProvider, error)
	// Update applies mutate to the stored provider and writes the result back, refusing with
	// ABORTED when the provider changed in between.
	Update(ctx context.Context, poolID, providerID string, mutate func(*domain.WorkforcePoolProvider) error) (domain.WorkforcePoolProvider, error)
	// Delete removes the provider of that UID, answering ABORTED when the provider of that id is
	// another one, created since uid was read.
	Delete(ctx context.Context, poolID, providerID, uid string) error
}

// Workforce implements the use cases of workforce pools and their providers. Pools belong to
// the organization of the installation, not to a project, so every call made on behalf of a
// caller is authorized by the platform-wide administrator policy alone.
type Workforce struct {
	Pools      WorkforcePoolStore
	Providers  WorkforceProviderStore
	Authorizer *Authorizer
	Federation domain.Federation
}

// WorkforcePoolPatch carries the fields of a pool a caller may change; nil keeps a field.
type WorkforcePoolPatch struct {
	DisplayName     *string
	Description     *string
	Disabled        *bool
	SessionDuration *time.Duration
}

// WorkforceProviderPatch carries the fields of a provider a caller may change; nil keeps a
// field. The last three record that the caller asked for what the platform does not serve.
type WorkforceProviderPatch struct {
	DisplayName                   *string
	Description                   *string
	Disabled                      *bool
	IssuerURI                     *string
	ClientID                      *string
	JWKS                          *string
	AttributeMapping              map[string]string
	WebSSOResponseType            *string
	WebSSOAssertionClaimsBehavior *string
	IsSAML                        bool
	HasAttributeCondition         bool
	HasClientSecret               bool
}

func (w *Workforce) require(ctx context.Context, caller auth.Principal, permission string) error {
	return w.Authorizer.Require(ctx, caller, "", permission)
}

func (w *Workforce) checkParent(parent string) error {
	if parent != w.Federation.Organization() {
		return apierror.New(apierror.InvalidArgument,
			"parent %q is not the organization of this installation, %s", parent, w.Federation.Organization())
	}
	return nil
}

// checkIssuer refuses a provider whose keys the gateway would have to fetch from an issuer the
// installation does not allow: creating a provider must not let anyone make the gateway fetch a
// URL of their choice.
func (w *Workforce) checkIssuer(provider domain.WorkforcePoolProvider) error {
	if provider.JWKS == "" && !w.Federation.IssuerAllowed(provider.IssuerURI) {
		return apierror.New(apierror.InvalidArgument,
			"oidc.jwksJson: inline keys are required for issuer %q, from which this installation does not fetch keys", provider.IssuerURI)
	}
	return nil
}

func refuseDeclared(declared bool, resource string) error {
	if declared {
		return apierror.New(apierror.FailedPrecondition, "%s is declared by the installation and cannot be changed through the API", resource)
	}
	return nil
}

func poolResource(poolID string) string { return "workforce pool " + poolID }

func providerResource(poolID, providerID string) string {
	return "provider " + providerID + " of workforce pool " + poolID
}

// CreatePool creates a pool under the organization of the installation.
func (w *Workforce) CreatePool(ctx context.Context, caller auth.Principal, pool domain.WorkforcePool) (domain.WorkforcePool, error) {
	if err := w.require(ctx, caller, domain.PermWorkforcePoolsCreate); err != nil {
		return domain.WorkforcePool{}, err
	}
	if err := w.checkParent(pool.Parent); err != nil {
		return domain.WorkforcePool{}, err
	}
	pool.Declared, pool.UID = false, ""
	if err := pool.Normalize(); err != nil {
		return domain.WorkforcePool{}, err
	}
	return w.Pools.Create(ctx, pool)
}

// GetPool returns one pool.
func (w *Workforce) GetPool(ctx context.Context, caller auth.Principal, poolID string) (domain.WorkforcePool, error) {
	if err := w.require(ctx, caller, domain.PermWorkforcePoolsGet); err != nil {
		return domain.WorkforcePool{}, err
	}
	return w.Pools.Get(ctx, poolID)
}

// ListPools returns the pools of the organization, ordered by id.
func (w *Workforce) ListPools(ctx context.Context, caller auth.Principal, parent string) ([]domain.WorkforcePool, error) {
	if err := w.require(ctx, caller, domain.PermWorkforcePoolsList); err != nil {
		return nil, err
	}
	if err := w.checkParent(parent); err != nil {
		return nil, err
	}
	pools, err := w.Pools.List(ctx)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(pools, func(a, b domain.WorkforcePool) int { return strings.Compare(a.ID, b.ID) })
	return pools, nil
}

// UpdatePool changes the fields of a pool the patch names. A declared pool is not changed.
func (w *Workforce) UpdatePool(ctx context.Context, caller auth.Principal, poolID string, patch WorkforcePoolPatch) (domain.WorkforcePool, error) {
	if err := w.require(ctx, caller, domain.PermWorkforcePoolsUpdate); err != nil {
		return domain.WorkforcePool{}, err
	}
	return w.Pools.Update(ctx, poolID, func(stored *domain.WorkforcePool) error {
		if err := refuseDeclared(stored.Declared, poolResource(poolID)); err != nil {
			return err
		}
		applyPoolPatch(stored, patch)
		return stored.Normalize()
	})
}

func applyPoolPatch(pool *domain.WorkforcePool, patch WorkforcePoolPatch) {
	if patch.DisplayName != nil {
		pool.DisplayName = *patch.DisplayName
	}
	if patch.Description != nil {
		pool.Description = *patch.Description
	}
	if patch.Disabled != nil {
		pool.Disabled = *patch.Disabled
	}
	if patch.SessionDuration != nil {
		pool.SessionDuration = *patch.SessionDuration
	}
}

// DeletePool deletes a pool and its providers at once, and returns the pool as it was. A
// declared pool is not deleted. The delete names the pool it read by its UID: if the pool was
// replaced in between, by a declared one for instance, it is answered ABORTED and the caller
// may read the pool again and retry.
func (w *Workforce) DeletePool(ctx context.Context, caller auth.Principal, poolID string) (domain.WorkforcePool, error) {
	if err := w.require(ctx, caller, domain.PermWorkforcePoolsDelete); err != nil {
		return domain.WorkforcePool{}, err
	}
	pool, err := w.Pools.Get(ctx, poolID)
	if err != nil {
		return domain.WorkforcePool{}, err
	}
	if err := refuseDeclared(pool.Declared, poolResource(poolID)); err != nil {
		return domain.WorkforcePool{}, err
	}
	return pool, w.Pools.Delete(ctx, poolID, pool.UID)
}

// CreateProvider adds a provider to a pool. A declared pool gets no provider through the API.
func (w *Workforce) CreateProvider(ctx context.Context, caller auth.Principal, provider domain.WorkforcePoolProvider) (domain.WorkforcePoolProvider, error) {
	if err := w.require(ctx, caller, domain.PermWorkforcePoolProvidersCreate); err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	pool, err := w.Pools.Get(ctx, provider.Pool)
	if err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	if err := refuseDeclared(pool.Declared, poolResource(pool.ID)); err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	provider.Declared = false
	if err := provider.Normalize(); err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	if err := w.checkIssuer(provider); err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	return w.createProvider(ctx, pool, provider)
}

// createProvider stores a provider in this very incarnation of its pool, after removing a
// provider of the same id left over from a deleted pool of the same id. A declared provider
// found under a pool that is not declared is no leftover: the installation replaced the pool
// since it was read, and its provider is not the API's to remove.
func (w *Workforce) createProvider(ctx context.Context, pool domain.WorkforcePool, provider domain.WorkforcePoolProvider) (domain.WorkforcePoolProvider, error) {
	leftover, err := w.Providers.Get(ctx, pool.ID, provider.ID)
	switch {
	case err == nil && leftover.Declared && !pool.Declared:
		return domain.WorkforcePoolProvider{}, apierror.New(apierror.Aborted,
			"%s was replaced by the installation, read it again", poolResource(pool.ID))
	case err == nil && !leftover.BelongsTo(pool):
		if err := ignoreNotFound(w.Providers.Delete(ctx, pool.ID, provider.ID, leftover.UID)); err != nil {
			return domain.WorkforcePoolProvider{}, fmt.Errorf("remove the leftover %s: %w", providerResource(pool.ID, provider.ID), err)
		}
	case err != nil && !apierror.Is(err, apierror.NotFound):
		return domain.WorkforcePoolProvider{}, err
	}
	provider.UID, provider.PoolUID = "", pool.UID
	return w.Providers.Create(ctx, provider)
}

// providerOf returns a provider with its pool. A provider left over from a deleted pool of the
// same id is not found: it serves no pool created again.
func (w *Workforce) providerOf(ctx context.Context, poolID, providerID string) (domain.WorkforcePool, domain.WorkforcePoolProvider, error) {
	pool, err := w.Pools.Get(ctx, poolID)
	if err != nil {
		return domain.WorkforcePool{}, domain.WorkforcePoolProvider{}, err
	}
	provider, err := w.Providers.Get(ctx, poolID, providerID)
	if err != nil {
		return domain.WorkforcePool{}, domain.WorkforcePoolProvider{}, err
	}
	if !provider.BelongsTo(pool) {
		return domain.WorkforcePool{}, domain.WorkforcePoolProvider{}, leftoverNotFound(poolID, providerID)
	}
	return pool, provider, nil
}

func leftoverNotFound(poolID, providerID string) error {
	return apierror.New(apierror.NotFound, "%s not found", providerResource(poolID, providerID))
}

// refuseDeclaredProvider refuses to change any provider of a declared pool, and a provider
// marked declared, whatever the other flag says.
func refuseDeclaredProvider(pool domain.WorkforcePool, provider domain.WorkforcePoolProvider) error {
	if pool.Declared {
		return apierror.New(apierror.FailedPrecondition,
			"%s is declared by the installation: its providers cannot be changed through the API", poolResource(pool.ID))
	}
	return refuseDeclared(provider.Declared, providerResource(pool.ID, provider.ID))
}

// GetProvider returns one provider of a pool.
func (w *Workforce) GetProvider(ctx context.Context, caller auth.Principal, poolID, providerID string) (domain.WorkforcePoolProvider, error) {
	if err := w.require(ctx, caller, domain.PermWorkforcePoolProvidersGet); err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	_, provider, err := w.providerOf(ctx, poolID, providerID)
	return provider, err
}

// ListProviders returns the providers of a pool, ordered by id.
func (w *Workforce) ListProviders(ctx context.Context, caller auth.Principal, poolID string) ([]domain.WorkforcePoolProvider, error) {
	if err := w.require(ctx, caller, domain.PermWorkforcePoolProvidersList); err != nil {
		return nil, err
	}
	pool, err := w.Pools.Get(ctx, poolID)
	if err != nil {
		return nil, err
	}
	stored, err := w.Providers.List(ctx, poolID)
	if err != nil {
		return nil, err
	}
	providers := make([]domain.WorkforcePoolProvider, 0, len(stored))
	for _, provider := range stored {
		if provider.BelongsTo(pool) {
			providers = append(providers, provider)
		}
	}
	slices.SortFunc(providers, func(a, b domain.WorkforcePoolProvider) int { return strings.Compare(a.ID, b.ID) })
	return providers, nil
}

// UpdateProvider changes the fields of a provider the patch names. No provider of a declared
// pool is changed.
func (w *Workforce) UpdateProvider(ctx context.Context, caller auth.Principal, poolID, providerID string, patch WorkforceProviderPatch) (domain.WorkforcePoolProvider, error) {
	if err := w.require(ctx, caller, domain.PermWorkforcePoolProvidersUpdate); err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	pool, err := w.Pools.Get(ctx, poolID)
	if err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	return w.Providers.Update(ctx, poolID, providerID, func(stored *domain.WorkforcePoolProvider) error {
		if !stored.BelongsTo(pool) {
			return leftoverNotFound(poolID, providerID)
		}
		if err := refuseDeclaredProvider(pool, *stored); err != nil {
			return err
		}
		applyProviderPatch(stored, patch)
		if err := stored.Normalize(); err != nil {
			return err
		}
		return w.checkIssuer(*stored)
	})
}

func applyProviderPatch(provider *domain.WorkforcePoolProvider, patch WorkforceProviderPatch) {
	for field, value := range map[*string]*string{
		&provider.DisplayName: patch.DisplayName, &provider.Description: patch.Description,
		&provider.IssuerURI: patch.IssuerURI, &provider.ClientID: patch.ClientID, &provider.JWKS: patch.JWKS,
		&provider.WebSSOResponseType: patch.WebSSOResponseType, &provider.WebSSOAssertionClaimsBehavior: patch.WebSSOAssertionClaimsBehavior,
	} {
		if value != nil {
			*field = *value
		}
	}
	if patch.Disabled != nil {
		provider.Disabled = *patch.Disabled
	}
	if patch.AttributeMapping != nil {
		provider.AttributeMapping = patch.AttributeMapping
	}
	provider.IsSAML, provider.HasAttributeCondition, provider.HasClientSecret = patch.IsSAML, patch.HasAttributeCondition, patch.HasClientSecret
}

// DeleteProvider deletes a provider and returns it as it was. No provider of a declared pool is
// deleted. As DeletePool, it deletes the provider it read, by its UID.
func (w *Workforce) DeleteProvider(ctx context.Context, caller auth.Principal, poolID, providerID string) (domain.WorkforcePoolProvider, error) {
	if err := w.require(ctx, caller, domain.PermWorkforcePoolProvidersDelete); err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	pool, provider, err := w.providerOf(ctx, poolID, providerID)
	if err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	if err := refuseDeclaredProvider(pool, provider); err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	return provider, w.Providers.Delete(ctx, poolID, providerID, provider.UID)
}

// EnsureDeclaredPool creates or updates a pool the installation declares, under its
// organization, and marks it declared. A declared pool inherits nothing from the API: a pool of
// that id created through the API is deleted with its providers and the declared pool is
// created afresh, with a new UID, so that no token or binding of the former carries over. It has
// no permission check: it serves the platform bootstrap. The pool it returns is the one the rest
// of the reconciliation works on.
func (w *Workforce) EnsureDeclaredPool(ctx context.Context, pool domain.WorkforcePool) (domain.WorkforcePool, error) {
	pool.Parent, pool.Declared, pool.UID = w.Federation.Organization(), true, ""
	if err := pool.Normalize(); err != nil {
		return domain.WorkforcePool{}, err
	}
	stored, err := w.Pools.Get(ctx, pool.ID)
	switch {
	case apierror.Is(err, apierror.NotFound):
		return w.createDeclaredPool(ctx, pool)
	case err != nil:
		return domain.WorkforcePool{}, err
	case !stored.Declared:
		if err := ignoreNotFound(w.Pools.Delete(ctx, pool.ID, stored.UID)); err != nil {
			return domain.WorkforcePool{}, fmt.Errorf("replace %s, created through the API: %w", poolResource(pool.ID), err)
		}
		return w.createDeclaredPool(ctx, pool)
	}
	return w.Pools.Update(ctx, pool.ID, func(stored *domain.WorkforcePool) error {
		if !stored.Declared {
			return apierror.New(apierror.Aborted, "%s was replaced while it was being declared", poolResource(pool.ID))
		}
		uid := stored.UID
		*stored = pool
		stored.UID = uid
		return nil
	})
}

// createDeclaredPool creates a declared pool. Finding its id taken means that someone created a
// pool of that id through the API since it was read: the run fails rather than adopt that pool.
func (w *Workforce) createDeclaredPool(ctx context.Context, pool domain.WorkforcePool) (domain.WorkforcePool, error) {
	created, err := w.Pools.Create(ctx, pool)
	if apierror.Is(err, apierror.AlreadyExists) {
		return domain.WorkforcePool{}, apierror.New(apierror.Aborted,
			"%s was created through the API while the installation declared it: it is not adopted, run the installation again",
			poolResource(pool.ID))
	}
	return created, err
}

// requireDeclaredPool fails unless the pool of that id is still pool, the declared pool the
// reconciliation created or updated: nothing the installation declares is written into a pool
// someone created in its place.
func (w *Workforce) requireDeclaredPool(ctx context.Context, pool domain.WorkforcePool) error {
	current, err := w.Pools.Get(ctx, pool.ID)
	if err != nil {
		return err
	}
	if !pool.Declared || !current.Declared || current.UID != pool.UID {
		return apierror.New(apierror.Aborted,
			"%s was replaced while the installation declared it: nothing is written into it, run the installation again",
			poolResource(pool.ID))
	}
	return nil
}

// EnsureDeclaredProvider creates or updates a provider the installation declares in pool, the
// declared pool EnsureDeclaredPool returned, and marks it declared. It fails when the pool of
// that id is no longer that very pool, and writes by the pool's UID, so the provider never lands
// in a pool created in its place. A provider of that id left over from a deleted pool of the
// same id is replaced, never updated. The issuer of a declared provider is allowed by being
// declared. It has no permission check: it serves the platform bootstrap.
func (w *Workforce) EnsureDeclaredProvider(ctx context.Context, pool domain.WorkforcePool, provider domain.WorkforcePoolProvider) (domain.WorkforcePoolProvider, error) {
	provider.Pool, provider.Declared = pool.ID, true
	if err := provider.Normalize(); err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	if err := w.requireDeclaredPool(ctx, pool); err != nil {
		return domain.WorkforcePoolProvider{}, err
	}
	stored, err := w.Providers.Get(ctx, provider.Pool, provider.ID)
	if err != nil && !apierror.Is(err, apierror.NotFound) {
		return domain.WorkforcePoolProvider{}, err
	}
	if err != nil || !stored.BelongsTo(pool) {
		created, err := w.createProvider(ctx, pool, provider)
		if apierror.Is(err, apierror.NotFound) {
			// The store refuses a provider of another pool of that id as NOT_FOUND: say why.
			if replaced := w.requireDeclaredPool(ctx, pool); replaced != nil {
				return domain.WorkforcePoolProvider{}, replaced
			}
		}
		return created, err
	}
	return w.Providers.Update(ctx, provider.Pool, provider.ID, func(stored *domain.WorkforcePoolProvider) error {
		if !stored.BelongsTo(pool) {
			return apierror.New(apierror.Aborted, "%s was replaced while it was being declared", providerResource(pool.ID, provider.ID))
		}
		uid, poolUID := stored.UID, stored.PoolUID
		*stored = provider
		stored.UID, stored.PoolUID = uid, poolUID
		return nil
	})
}

// RemoveDeclaredPool deletes a declared pool the installation no longer declares, with its
// providers. A pool that is gone already is fine; one created through the API is refused. It
// has no permission check: it serves the platform bootstrap.
func (w *Workforce) RemoveDeclaredPool(ctx context.Context, poolID string) error {
	pool, err := w.Pools.Get(ctx, poolID)
	if apierror.Is(err, apierror.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !pool.Declared {
		return apierror.New(apierror.FailedPrecondition, "%s was not declared by the installation", poolResource(poolID))
	}
	return ignoreNotFound(w.Pools.Delete(ctx, poolID, pool.UID))
}

// ReconcileDeclared brings the workforce pools and providers the installation declares to what
// it declares: it creates or updates each of them, then deletes the pools marked declared that
// it no longer lists. A pool that fails holds back nothing else: every declared pool and every
// removal is attempted, and the failures are answered together, each naming its pool. Pools
// created through the API under ids it does not declare are left as they are. It has no
// permission check: it serves the platform bootstrap.
func (w *Workforce) ReconcileDeclared(ctx context.Context, declared []domain.DeclaredWorkforcePool) error {
	var failures []error
	listed := map[string]bool{}
	for _, entry := range declared {
		listed[entry.Pool.ID] = true
		if err := w.reconcileDeclaredPool(ctx, entry); err != nil {
			failures = append(failures, err)
		}
	}
	pools, err := w.Pools.List(ctx)
	if err != nil {
		return errors.Join(append(failures, fmt.Errorf("list the workforce pools: %w", err))...)
	}
	for _, pool := range pools {
		if pool.Declared && !listed[pool.ID] {
			if err := w.RemoveDeclaredPool(ctx, pool.ID); err != nil {
				failures = append(failures, fmt.Errorf("remove %s, no longer declared: %w", poolResource(pool.ID), err))
			}
		}
	}
	return errors.Join(failures...)
}

// reconcileDeclaredPool declares one pool and exactly the providers its declaration lists: any
// other provider of the pool, declared or not, is deleted. Everything after the pool is done on
// the pool EnsureDeclaredPool returned.
func (w *Workforce) reconcileDeclaredPool(ctx context.Context, entry domain.DeclaredWorkforcePool) error {
	poolID := entry.Pool.ID
	pool, err := w.EnsureDeclaredPool(ctx, entry.Pool)
	if err != nil {
		return fmt.Errorf("declare %s: %w", poolResource(poolID), err)
	}
	listed := map[string]bool{}
	for _, provider := range entry.Providers {
		listed[provider.ID] = true
		if _, err := w.EnsureDeclaredProvider(ctx, pool, provider); err != nil {
			return fmt.Errorf("declare %s: %w", providerResource(poolID, provider.ID), err)
		}
	}
	if err := w.requireDeclaredPool(ctx, pool); err != nil {
		return fmt.Errorf("declare %s: %w", poolResource(poolID), err)
	}
	stored, err := w.Providers.List(ctx, poolID)
	if err != nil {
		return fmt.Errorf("list the providers of %s: %w", poolResource(poolID), err)
	}
	for _, provider := range stored {
		if !listed[provider.ID] {
			if err := ignoreNotFound(w.Providers.Delete(ctx, poolID, provider.ID, provider.UID)); err != nil {
				return fmt.Errorf("remove %s, which the installation does not declare: %w", providerResource(poolID, provider.ID), err)
			}
		}
	}
	return nil
}

func ignoreNotFound(err error) error {
	if apierror.Is(err, apierror.NotFound) {
		return nil
	}
	return err
}
