package store_test

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	appiam "github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

var (
	_ appiam.WorkforcePoolStore     = (*store.WorkforcePools)(nil)
	_ appiam.WorkforceProviderStore = (*store.WorkforceProviders)(nil)
	_ auth.WorkforcePoolReader      = (*store.WorkforcePools)(nil)
	_ auth.WorkforceProviderReader  = (*store.WorkforceProviders)(nil)
)

func examplePool(id string) iam.WorkforcePool {
	return iam.WorkforcePool{ID: id, Parent: "organizations/0", DisplayName: "People", SessionDuration: 2 * time.Hour}
}

func exampleProvider(pool, id string) iam.WorkforcePoolProvider {
	return iam.WorkforcePoolProvider{
		Pool: pool, ID: id, DisplayName: "Corporate", IssuerURI: "https://idp.example.com/realms/cloud", ClientID: "cloud-portal",
		JWKS:                          `{"keys":[{"kty":"OKP","crv":"Ed25519","x":"AAAA"}]}`,
		AttributeMapping:              map[string]string{iam.MappingSubject: "assertion.sub", iam.MappingGroups: "assertion.groups"},
		WebSSOResponseType:            iam.ResponseTypeIDToken,
		WebSSOAssertionClaimsBehavior: iam.AssertionClaimsOnlyIDToken,
	}
}

func TestWorkforceStores(t *testing.T) {
	env := kubetest.Start(t)
	pools := &store.WorkforcePools{Client: env.Client}
	providers := &store.WorkforceProviders{Client: env.Client}
	var firstUID string

	t.Run("pools", func(t *testing.T) {
		created, err := pools.Create(ctx, examplePool("people"))
		if err != nil || created.UID == "" {
			t.Fatalf("create: %+v, %v", created, err)
		}
		firstUID = created.UID
		_, err = pools.Create(ctx, examplePool("people"))
		wantStatus(t, "duplicate", err, apierror.AlreadyExists)
		_, err = pools.Create(ctx, examplePool("gcp-people"))
		wantStatus(t, "id refused by the API server", err, apierror.InvalidArgument)

		got, err := pools.Get(ctx, "people")
		want := examplePool("people")
		want.UID = created.UID
		if err != nil || got != want {
			t.Errorf("get: %+v, %v", got, err)
		}
		for _, missing := range []string{"ghost-pool", "..", "a/b", "UPPER"} {
			_, err = pools.Get(ctx, missing)
			wantStatus(t, "get "+missing, err, apierror.NotFound)
		}
		updated, err := pools.Update(ctx, "people", func(pool *iam.WorkforcePool) error {
			pool.Disabled, pool.Description, pool.Declared = true, "Everyone", true
			return nil
		})
		if err != nil || !updated.Disabled || updated.Description != "Everyone" || !updated.Declared || updated.UID != created.UID {
			t.Errorf("update: %+v, %v", updated, err)
		}
		_, err = pools.Update(ctx, "people", func(pool *iam.WorkforcePool) error {
			pool.DisplayName = "renamed"
			_, concurrent := pools.Update(ctx, "people", func(inner *iam.WorkforcePool) error {
				inner.Disabled = false
				return nil
			})
			return concurrent
		})
		wantStatus(t, "update racing with another write", err, apierror.Aborted)
		if list, err := pools.List(ctx); err != nil || len(list) != 1 {
			t.Errorf("list: %+v, %v", list, err)
		}
	})

	t.Run("providers", func(t *testing.T) {
		provider := exampleProvider("people", "corp-idp")
		if _, err := providers.Create(ctx, provider); err != nil {
			t.Fatal(err)
		}
		_, err := providers.Create(ctx, provider)
		wantStatus(t, "duplicate", err, apierror.AlreadyExists)
		_, err = providers.Create(ctx, exampleProvider("ghost-pool", "corp-idp"))
		wantStatus(t, "provider of a pool that does not exist", err, apierror.NotFound)
		_, err = providers.Create(ctx, exampleProvider("people", "idp"))
		wantStatus(t, "id refused by the API server", err, apierror.InvalidArgument)

		pool := &v1alpha1.IAMWorkforcePool{}
		if err := env.Client.Get(ctx, client.ObjectKey{Name: "people"}, pool); err != nil {
			t.Fatal(err)
		}
		stored := &v1alpha1.IAMWorkforcePoolProvider{}
		if err := env.Client.Get(ctx, client.ObjectKey{Name: "people.corp-idp"}, stored); err != nil {
			t.Fatal(err)
		}
		if len(stored.OwnerReferences) != 1 || stored.OwnerReferences[0].Kind != "IAMWorkforcePool" || stored.OwnerReferences[0].UID != pool.UID {
			t.Errorf("provider is not owned by its pool: %+v", stored.OwnerReferences)
		}

		got, err := providers.Get(ctx, "people", "corp-idp")
		if err != nil || got.ID != "corp-idp" || got.Pool != "people" || got.IssuerURI != provider.IssuerURI || got.ClientID != provider.ClientID ||
			got.JWKS != provider.JWKS || got.AttributeMapping[iam.MappingGroups] != "assertion.groups" ||
			got.WebSSOResponseType != iam.ResponseTypeIDToken || got.WebSSOAssertionClaimsBehavior != iam.AssertionClaimsOnlyIDToken {
			t.Errorf("get: %+v, %v", got, err)
		}
		_, err = providers.Get(ctx, "partners", "corp-idp")
		wantStatus(t, "provider read through another pool", err, apierror.NotFound)
		_, err = providers.Get(ctx, "people", "..")
		wantStatus(t, "provider id that cannot name an object", err, apierror.NotFound)

		updated, err := providers.Update(ctx, "people", "corp-idp", func(p *iam.WorkforcePoolProvider) error {
			p.Disabled, p.Pool = true, "partners"
			return nil
		})
		if err != nil || !updated.Disabled || updated.Pool != "people" {
			t.Errorf("update: %+v, %v", updated, err)
		}
		second, err := providers.Create(ctx, exampleProvider("people", "second-idp"))
		if err != nil {
			t.Fatal(err)
		}
		if list, err := providers.List(ctx, "people"); err != nil || len(list) != 2 {
			t.Errorf("list: %+v, %v", list, err)
		}
		if list, err := providers.List(ctx, "partners"); err != nil || len(list) != 0 {
			t.Errorf("list of another pool: %+v, %v", list, err)
		}
		if err := providers.Delete(ctx, "people", "second-idp", second.UID); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, "delete missing", providers.Delete(ctx, "people", "second-idp", second.UID), apierror.NotFound)
	})

	t.Run("deleting a pool deletes its providers", func(t *testing.T) {
		if _, err := pools.Create(ctx, examplePool("partners")); err != nil {
			t.Fatal(err)
		}
		if _, err := providers.Create(ctx, exampleProvider("partners", "corp-idp")); err != nil {
			t.Fatal(err)
		}
		if err := pools.Delete(ctx, "people", firstUID); err != nil {
			t.Fatal(err)
		}
		_, err := pools.Get(ctx, "people")
		wantStatus(t, "get deleted pool", err, apierror.NotFound)
		_, err = providers.Get(ctx, "people", "corp-idp")
		wantStatus(t, "get provider of the deleted pool", err, apierror.NotFound)
		if _, err := providers.Get(ctx, "partners", "corp-idp"); err != nil {
			t.Errorf("the provider of another pool went with it: %v", err)
		}
		wantStatus(t, "delete missing", pools.Delete(ctx, "people", firstUID), apierror.NotFound)

		recreated, err := pools.Create(ctx, examplePool("people"))
		if err != nil {
			t.Fatal(err)
		}
		if recreated.UID == "" || recreated.UID == firstUID {
			t.Errorf("a pool created again has UID %q", recreated.UID)
		}
	})

	t.Run("a provider knows its own UID and the pool it was created in", func(t *testing.T) {
		pool, err := pools.Get(ctx, "people")
		if err != nil {
			t.Fatal(err)
		}
		created, err := providers.Create(ctx, exampleProvider("people", "corp-idp"))
		if err != nil || created.UID == "" || created.PoolUID != pool.UID || !created.BelongsTo(pool) {
			t.Fatalf("create: %+v, %v (pool UID %s)", created, err, pool.UID)
		}
		if got, err := providers.Get(ctx, "people", "corp-idp"); err != nil || got.UID != created.UID || got.PoolUID != pool.UID {
			t.Errorf("get: %+v, %v", got, err)
		}
		if err := providers.Delete(ctx, "people", "corp-idp", created.UID); err != nil {
			t.Fatal(err)
		}
		again, err := providers.Create(ctx, exampleProvider("people", "corp-idp"))
		if err != nil || again.UID == created.UID {
			t.Errorf("a provider created again has UID %q, was %q: %v", again.UID, created.UID, err)
		}

		stale := exampleProvider("people", "other-idp")
		stale.PoolUID = firstUID
		_, err = providers.Create(ctx, stale)
		wantStatus(t, "provider naming a deleted pool of the same id", err, apierror.NotFound)

		// A provider left behind by a deleted pool of the same id: its owner is the former pool.
		leftover := &v1alpha1.IAMWorkforcePoolProvider{
			ObjectMeta: metav1.ObjectMeta{
				Name: "people.left-idp", Labels: map[string]string{v1alpha1.WorkforcePoolLabel: "people"},
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: v1alpha1.GroupVersion.String(), Kind: "IAMWorkforcePool", Name: "people", UID: types.UID(firstUID),
				}},
			},
			Spec: v1alpha1.IAMWorkforcePoolProviderSpec{
				Pool: "people", OIDC: v1alpha1.WorkforceOIDC{IssuerURI: "https://idp.example.com/realms/cloud", ClientID: "cloud-portal"},
				AttributeMapping: map[string]string{iam.MappingSubject: "assertion.sub"},
			},
		}
		if err := env.Client.Create(ctx, leftover); err != nil {
			t.Fatal(err)
		}
		got, err := providers.Get(ctx, "people", "left-idp")
		if err != nil || got.PoolUID != firstUID || got.BelongsTo(pool) {
			t.Errorf("a leftover provider must be told apart from the providers of the pool: %+v, %v", got, err)
		}
	})

	t.Run("a delete removes only the object it read", func(t *testing.T) {
		read, err := pools.Create(ctx, examplePool("contractors"))
		if err != nil {
			t.Fatal(err)
		}
		if err := pools.Delete(ctx, "contractors", read.UID); err != nil {
			t.Fatal(err)
		}
		recreated, err := pools.Create(ctx, examplePool("contractors"))
		if err != nil {
			t.Fatal(err)
		}
		provider, err := providers.Create(ctx, exampleProvider("contractors", "corp-idp"))
		if err != nil {
			t.Fatal(err)
		}
		wantStatus(t, "delete of a pool with the UID of the one deleted before", pools.Delete(ctx, "contractors", read.UID), apierror.Aborted)
		if kept, err := pools.Get(ctx, "contractors"); err != nil || kept.UID != recreated.UID {
			t.Errorf("the pool created again after a stale delete: %+v, %v", kept, err)
		}
		if kept, err := providers.Get(ctx, "contractors", "corp-idp"); err != nil || kept.UID != provider.UID {
			t.Errorf("its provider after a stale delete: %+v, %v", kept, err)
		}

		if err := providers.Delete(ctx, "contractors", "corp-idp", provider.UID); err != nil {
			t.Fatal(err)
		}
		replacement, err := providers.Create(ctx, exampleProvider("contractors", "corp-idp"))
		if err != nil {
			t.Fatal(err)
		}
		wantStatus(t, "delete of a provider with the UID of the one deleted before",
			providers.Delete(ctx, "contractors", "corp-idp", provider.UID), apierror.Aborted)
		if kept, err := providers.Get(ctx, "contractors", "corp-idp"); err != nil || kept.UID != replacement.UID {
			t.Errorf("the provider created again after a stale delete: %+v, %v", kept, err)
		}
	})

	t.Run("the fake store deletes as the cluster store does", func(t *testing.T) {
		memory := apptest.NewMemory()
		read, err := memory.Pools.Create(ctx, examplePool("contractors"))
		if err != nil {
			t.Fatal(err)
		}
		if err := memory.Pools.Delete(ctx, "contractors", read.UID); err != nil {
			t.Fatal(err)
		}
		recreated, err := memory.Pools.Create(ctx, examplePool("contractors"))
		if err != nil {
			t.Fatal(err)
		}
		provider, err := memory.Providers.Create(ctx, exampleProvider("contractors", "corp-idp"))
		if err != nil {
			t.Fatal(err)
		}
		wantStatus(t, "fake: delete of a pool with a stale UID", memory.Pools.Delete(ctx, "contractors", read.UID), apierror.Aborted)
		if kept, err := memory.Pools.Get(ctx, "contractors"); err != nil || kept.UID != recreated.UID {
			t.Errorf("fake: the pool after a stale delete: %+v, %v", kept, err)
		}
		wantStatus(t, "fake: delete of a provider with a stale UID", memory.Providers.Delete(ctx, "contractors", "corp-idp", "stale"), apierror.Aborted)
		if kept, err := memory.Providers.Get(ctx, "contractors", "corp-idp"); err != nil || kept.UID != provider.UID {
			t.Errorf("fake: the provider after a stale delete: %+v, %v", kept, err)
		}
	})
}
