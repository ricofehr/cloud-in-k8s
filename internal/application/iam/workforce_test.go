package iam_test

import (
	"strings"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
)

const (
	organization  = "organizations/0"
	allowedIssuer = "https://idp.example.com/realms/cloud"
	inlineJWKS    = `{"keys":[{"kty":"OKP","crv":"Ed25519","x":"11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo"}]}`
)

var (
	poolAdmin  = auth.Principal{Email: "pool-admin@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000011"}
	poolViewer = auth.Principal{Email: "pool-viewer@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000012"}
)

func newWorkforce(t *testing.T) *iam.Workforce {
	t.Helper()
	_, memory := newService(t)
	admin := domain.Grant(poolAdmin.Identity(), "roles/iam.workforcePoolAdmin")
	viewerMember := poolViewer.Member()
	admin.Bindings = append(admin.Bindings, domain.Binding{Role: "roles/iam.workforcePoolViewer", Members: []string{viewerMember}})
	admin.MemberIDs[viewerMember] = poolViewer.UniqueID
	memory.SetAdminPolicy(admin)
	return &iam.Workforce{
		Pools: memory.Pools, Providers: memory.Providers, Authorizer: &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy},
		Federation: domain.Federation{OrganizationID: "0", AllowedIssuers: []string{allowedIssuer}},
	}
}

func samplePool() domain.WorkforcePool {
	return domain.WorkforcePool{ID: "people", Parent: organization, DisplayName: "People", SessionDuration: time.Hour}
}

func sampleProvider() domain.WorkforcePoolProvider {
	return domain.WorkforcePoolProvider{
		Pool: "people", ID: "corp-idp", IssuerURI: allowedIssuer, ClientID: "cloud-portal",
		AttributeMapping: map[string]string{domain.MappingSubject: "assertion.sub", domain.MappingGroups: "assertion.groups"},
	}
}

func TestWorkforcePoolLifecycle(t *testing.T) {
	workforce := newWorkforce(t)
	created, err := workforce.CreatePool(ctx, poolAdmin, domain.WorkforcePool{ID: "people", Parent: organization, Declared: true})
	if err != nil || created.UID == "" || created.SessionDuration != domain.DefaultSessionDuration || created.Declared {
		t.Fatalf("create: %+v, %v", created, err)
	}
	_, err = workforce.CreatePool(ctx, poolAdmin, samplePool())
	wantStatus(t, "duplicate id", err, apierror.AlreadyExists)
	invalid := samplePool()
	invalid.ID = "Bad"
	_, err = workforce.CreatePool(ctx, poolAdmin, invalid)
	wantStatus(t, "invalid id", err, apierror.InvalidArgument)
	elsewhere := samplePool()
	elsewhere.ID, elsewhere.Parent = "partners", "organizations/42"
	_, err = workforce.CreatePool(ctx, poolAdmin, elsewhere)
	wantStatus(t, "create under another organization", err, apierror.InvalidArgument)
	_, err = workforce.ListPools(ctx, poolAdmin, "organizations/42")
	wantStatus(t, "list another organization", err, apierror.InvalidArgument)

	description, disabled := "the staff", true
	updated, err := workforce.UpdatePool(ctx, poolAdmin, "people", iam.WorkforcePoolPatch{Description: &description, Disabled: &disabled})
	if err != nil || updated.Description != description || !updated.Disabled || updated.UID != created.UID {
		t.Errorf("update: %+v, %v", updated, err)
	}
	tooShort := time.Minute
	_, err = workforce.UpdatePool(ctx, poolAdmin, "people", iam.WorkforcePoolPatch{SessionDuration: &tooShort})
	wantStatus(t, "session too short", err, apierror.InvalidArgument)

	if _, err := workforce.CreateProvider(ctx, poolAdmin, sampleProvider()); err != nil {
		t.Fatal(err)
	}
	pools, err := workforce.ListPools(ctx, poolAdmin, organization)
	if err != nil || len(pools) != 1 || pools[0].ID != "people" {
		t.Errorf("list: %+v, %v", pools, err)
	}
	deleted, err := workforce.DeletePool(ctx, poolAdmin, "people")
	if err != nil || deleted.ID != "people" {
		t.Fatalf("delete: %+v, %v", deleted, err)
	}
	_, err = workforce.GetPool(ctx, poolAdmin, "people")
	wantStatus(t, "get a deleted pool", err, apierror.NotFound)
	_, err = workforce.GetProvider(ctx, poolAdmin, "people", "corp-idp")
	wantStatus(t, "provider of a deleted pool", err, apierror.NotFound)
}

func TestWorkforcePoolAuthorization(t *testing.T) {
	workforce := newWorkforce(t)
	_, err := workforce.CreatePool(ctx, poolViewer, samplePool())
	wantStatus(t, "viewer creates a pool", err, apierror.PermissionDenied)
	if _, err := workforce.ListPools(ctx, poolViewer, organization); err != nil {
		t.Errorf("viewer lists pools: %v", err)
	}
	// ownerA owns project-a and holds nothing platform-wide.
	_, err = workforce.ListPools(ctx, ownerA, organization)
	wantStatus(t, "project owner lists pools", err, apierror.PermissionDenied)
	_, err = workforce.CreateProvider(ctx, ownerA, sampleProvider())
	wantStatus(t, "project owner creates a provider", err, apierror.PermissionDenied)
}

func TestWorkforceProviderRules(t *testing.T) {
	workforce := newWorkforce(t)
	_, err := workforce.CreateProvider(ctx, poolAdmin, sampleProvider())
	wantStatus(t, "provider of a pool that does not exist", err, apierror.NotFound)
	_, err = workforce.ListProviders(ctx, poolAdmin, "people")
	wantStatus(t, "providers of a pool that does not exist", err, apierror.NotFound)
	if _, err := workforce.CreatePool(ctx, poolAdmin, samplePool()); err != nil {
		t.Fatal(err)
	}

	refused := map[string]func(*domain.WorkforcePoolProvider){
		"SAML":                func(p *domain.WorkforcePoolProvider) { p.IsSAML = true },
		"attribute condition": func(p *domain.WorkforcePoolProvider) { p.HasAttributeCondition = true },
		"client secret":       func(p *domain.WorkforcePoolProvider) { p.HasClientSecret = true },
		"CEL expression": func(p *domain.WorkforcePoolProvider) {
			p.AttributeMapping[domain.MappingGroups] = "assertion.groups.map(g, g)"
		},
		"mapping without sub":  func(p *domain.WorkforcePoolProvider) { delete(p.AttributeMapping, domain.MappingSubject) },
		"issuer not allowed":   func(p *domain.WorkforcePoolProvider) { p.IssuerURI = "https://other.example.com" },
		"plain HTTP issuer":    func(p *domain.WorkforcePoolProvider) { p.IssuerURI, p.JWKS = "http://idp.example.com", inlineJWKS },
		"invalid provider id":  func(p *domain.WorkforcePoolProvider) { p.ID = "gcp-idp" },
		"unknown web sign-in":  func(p *domain.WorkforcePoolProvider) { p.WebSSOResponseType = "TOKEN" },
		"inline keys not JSON": func(p *domain.WorkforcePoolProvider) { p.IssuerURI, p.JWKS = "https://other.example.com", "{" },
	}
	for name, change := range refused {
		provider := sampleProvider()
		change(&provider)
		_, err := workforce.CreateProvider(ctx, poolAdmin, provider)
		wantStatus(t, name, err, apierror.InvalidArgument)
		if name == "issuer not allowed" && (err == nil || !strings.Contains(err.Error(), "inline keys are required")) {
			t.Errorf("the refusal of an issuer that is not allowed must say inline keys are required: %v", err)
		}
	}

	withKeys := sampleProvider()
	withKeys.ID, withKeys.IssuerURI, withKeys.JWKS = "partner-idp", "https://other.example.com", inlineJWKS
	if _, err := workforce.CreateProvider(ctx, poolAdmin, withKeys); err != nil {
		t.Errorf("a provider of another issuer with inline keys: %v", err)
	}
	created, err := workforce.CreateProvider(ctx, poolAdmin, sampleProvider())
	if err != nil || created.IssuerURI != allowedIssuer || created.Declared {
		t.Fatalf("a provider of an allowed issuer: %+v, %v", created, err)
	}
	_, err = workforce.CreateProvider(ctx, poolAdmin, sampleProvider())
	wantStatus(t, "duplicate provider", err, apierror.AlreadyExists)

	otherIssuer, disabled := "https://other.example.com", true
	_, err = workforce.UpdateProvider(ctx, poolAdmin, "people", "corp-idp", iam.WorkforceProviderPatch{IssuerURI: &otherIssuer})
	wantStatus(t, "update to an issuer that is not allowed", err, apierror.InvalidArgument)
	_, err = workforce.UpdateProvider(ctx, poolAdmin, "people", "corp-idp", iam.WorkforceProviderPatch{HasClientSecret: true})
	wantStatus(t, "update with a client secret", err, apierror.InvalidArgument)
	updated, err := workforce.UpdateProvider(ctx, poolAdmin, "people", "corp-idp", iam.WorkforceProviderPatch{Disabled: &disabled})
	if err != nil || !updated.Disabled || updated.IssuerURI != allowedIssuer || updated.ClientID != "cloud-portal" {
		t.Errorf("update of the disabled flag only: %+v, %v", updated, err)
	}
	providers, err := workforce.ListProviders(ctx, poolAdmin, "people")
	if err != nil || len(providers) != 2 || providers[0].ID != "corp-idp" {
		t.Errorf("list: %+v, %v", providers, err)
	}
	if _, err := workforce.DeleteProvider(ctx, poolAdmin, "people", "corp-idp"); err != nil {
		t.Fatal(err)
	}
	_, err = workforce.GetProvider(ctx, poolAdmin, "people", "corp-idp")
	wantStatus(t, "get a deleted provider", err, apierror.NotFound)
}

func TestDeclaredPoolsAndProvidersAreReadOnly(t *testing.T) {
	workforce := newWorkforce(t)
	declared := samplePool()
	declared.Parent = ""
	pool, err := workforce.EnsureDeclaredPool(ctx, declared)
	if err != nil || !pool.Declared || pool.Parent != organization {
		t.Fatalf("declare a pool: %+v, %v", pool, err)
	}
	declaredProvider := sampleProvider()
	declaredProvider.IssuerURI = "https://declared.example.com"
	provider, err := workforce.EnsureDeclaredProvider(ctx, pool, declaredProvider)
	if err != nil || !provider.Declared {
		t.Fatalf("declare a provider of an issuer outside the allow-list: %+v, %v", provider, err)
	}
	if got, err := workforce.GetPool(ctx, poolAdmin, "people"); err != nil || !got.Declared {
		t.Errorf("a declared pool is readable: %+v, %v", got, err)
	}

	_, err = workforce.DeletePool(ctx, poolAdmin, "people")
	wantStatus(t, "delete a declared pool", err, apierror.FailedPrecondition)
	description := "changed"
	_, err = workforce.UpdatePool(ctx, poolAdmin, "people", iam.WorkforcePoolPatch{Description: &description})
	wantStatus(t, "update a declared pool", err, apierror.FailedPrecondition)
	another := sampleProvider()
	another.ID = "other-idp"
	_, err = workforce.CreateProvider(ctx, poolAdmin, another)
	wantStatus(t, "provider added to a declared pool", err, apierror.FailedPrecondition)
	_, err = workforce.UpdateProvider(ctx, poolAdmin, "people", "corp-idp", iam.WorkforceProviderPatch{Description: &description})
	wantStatus(t, "update a declared provider", err, apierror.FailedPrecondition)
	_, err = workforce.DeleteProvider(ctx, poolAdmin, "people", "corp-idp")
	wantStatus(t, "delete a declared provider", err, apierror.FailedPrecondition)
	if unchanged, _ := workforce.GetPool(ctx, poolAdmin, "people"); unchanged.Description != "" || unchanged.UID != pool.UID {
		t.Errorf("a refused change changed the pool: %+v", unchanged)
	}

	declared.DisplayName = "Staff"
	again, err := workforce.EnsureDeclaredPool(ctx, declared)
	if err != nil || again.UID != pool.UID || again.DisplayName != "Staff" {
		t.Errorf("a changed declaration: %+v, %v", again, err)
	}
	if err := workforce.RemoveDeclaredPool(ctx, "people"); err != nil {
		t.Fatal(err)
	}
	if err := workforce.RemoveDeclaredPool(ctx, "people"); err != nil {
		t.Errorf("removing a declared pool that is gone: %v", err)
	}
	if _, err := workforce.CreatePool(ctx, poolAdmin, samplePool()); err != nil {
		t.Fatal(err)
	}
	err = workforce.RemoveDeclaredPool(ctx, "people")
	wantStatus(t, "removing a pool created through the API", err, apierror.FailedPrecondition)
}

func TestReconcileDeclared(t *testing.T) {
	workforce := newWorkforce(t)
	apiCreated := samplePool()
	apiCreated.ID = "partners"
	if _, err := workforce.CreatePool(ctx, poolAdmin, apiCreated); err != nil {
		t.Fatal(err)
	}
	second := sampleProvider()
	second.ID = "second-idp"
	declared := []domain.DeclaredWorkforcePool{{Pool: samplePool(), Providers: []domain.WorkforcePoolProvider{sampleProvider(), second}}}
	if err := workforce.ReconcileDeclared(ctx, declared); err != nil {
		t.Fatal(err)
	}
	pool, err := workforce.GetPool(ctx, poolAdmin, "people")
	if err != nil || !pool.Declared {
		t.Fatalf("declared pool: %+v, %v", pool, err)
	}
	if providers, err := workforce.ListProviders(ctx, poolAdmin, "people"); err != nil || len(providers) != 2 || !providers[0].Declared {
		t.Fatalf("declared providers: %+v, %v", providers, err)
	}

	changed := sampleProvider()
	changed.ClientID = "another-client"
	declared[0].Providers = []domain.WorkforcePoolProvider{changed}
	if err := workforce.ReconcileDeclared(ctx, declared); err != nil {
		t.Fatal(err)
	}
	if got, err := workforce.GetProvider(ctx, poolAdmin, "people", "corp-idp"); err != nil || got.ClientID != "another-client" {
		t.Errorf("changed declaration: %+v, %v", got, err)
	}
	_, err = workforce.GetProvider(ctx, poolAdmin, "people", "second-idp")
	wantStatus(t, "a provider no longer declared", err, apierror.NotFound)
	if again, _ := workforce.GetPool(ctx, poolAdmin, "people"); again.UID != pool.UID {
		t.Errorf("an unchanged pool declaration made a new pool: %s, was %s", again.UID, pool.UID)
	}

	if err := workforce.ReconcileDeclared(ctx, nil); err != nil {
		t.Fatal(err)
	}
	_, err = workforce.GetPool(ctx, poolAdmin, "people")
	wantStatus(t, "a pool no longer declared", err, apierror.NotFound)
	if _, err := workforce.GetPool(ctx, poolAdmin, "partners"); err != nil {
		t.Errorf("a pool created through the API: %v", err)
	}

	invalid := samplePool()
	invalid.ID = "Bad"
	err = workforce.ReconcileDeclared(ctx, []domain.DeclaredWorkforcePool{{Pool: invalid}})
	if !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), "workforce pool Bad") {
		t.Errorf("an invalid declaration: %v", err)
	}
}

// TestDeclaredPoolReplacesAPIPool declares a pool whose id a pool created through the API holds,
// with a provider of other keys: the declared pool inherits neither the UID nor the provider.
func TestDeclaredPoolReplacesAPIPool(t *testing.T) {
	workforce := newWorkforce(t)
	apiPool, err := workforce.CreatePool(ctx, poolAdmin, samplePool())
	if err != nil {
		t.Fatal(err)
	}
	foreign := sampleProvider()
	foreign.ID, foreign.IssuerURI, foreign.JWKS = "foreign-idp", "https://other.example.com", inlineJWKS
	if _, err := workforce.CreateProvider(ctx, poolAdmin, foreign); err != nil {
		t.Fatal(err)
	}

	if err := workforce.ReconcileDeclared(ctx, []domain.DeclaredWorkforcePool{
		{Pool: samplePool(), Providers: []domain.WorkforcePoolProvider{sampleProvider()}},
	}); err != nil {
		t.Fatal(err)
	}
	declared, err := workforce.GetPool(ctx, poolAdmin, "people")
	if err != nil || !declared.Declared || declared.UID == apiPool.UID {
		t.Fatalf("the declared pool must be a new pool: %+v, %v (API pool UID %s)", declared, err, apiPool.UID)
	}
	_, err = workforce.GetProvider(ctx, poolAdmin, "people", "foreign-idp")
	wantStatus(t, "provider of the replaced pool", err, apierror.NotFound)
	providers, err := workforce.ListProviders(ctx, poolAdmin, "people")
	if err != nil || len(providers) != 1 || providers[0].ID != "corp-idp" || providers[0].PoolUID != declared.UID {
		t.Errorf("providers of the declared pool: %+v, %v", providers, err)
	}
}

// TestProvidersOfDeclaredPoolsAreReadOnly covers a provider that is not marked declared in a
// declared pool, as a pool adopted before declared pools were replaced would hold: the API
// refuses to change it, and the next reconciliation removes it.
func TestProvidersOfDeclaredPoolsAreReadOnly(t *testing.T) {
	workforce := newWorkforce(t)
	if _, err := workforce.CreatePool(ctx, poolAdmin, samplePool()); err != nil {
		t.Fatal(err)
	}
	if _, err := workforce.CreateProvider(ctx, poolAdmin, sampleProvider()); err != nil {
		t.Fatal(err)
	}
	if _, err := workforce.Pools.Update(ctx, "people", func(p *domain.WorkforcePool) error {
		p.Declared = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	disabled := true
	_, err := workforce.UpdateProvider(ctx, poolAdmin, "people", "corp-idp", iam.WorkforceProviderPatch{Disabled: &disabled})
	wantStatus(t, "update a provider of a declared pool", err, apierror.FailedPrecondition)
	_, err = workforce.DeleteProvider(ctx, poolAdmin, "people", "corp-idp")
	wantStatus(t, "delete a provider of a declared pool", err, apierror.FailedPrecondition)
	if unchanged, err := workforce.GetProvider(ctx, poolAdmin, "people", "corp-idp"); err != nil || unchanged.Disabled {
		t.Errorf("a refused change changed the provider: %+v, %v", unchanged, err)
	}

	if err := workforce.ReconcileDeclared(ctx, []domain.DeclaredWorkforcePool{{Pool: samplePool()}}); err != nil {
		t.Fatal(err)
	}
	_, err = workforce.GetProvider(ctx, poolAdmin, "people", "corp-idp")
	wantStatus(t, "a provider the declaration does not list", err, apierror.NotFound)
}

// TestLeftoverProviderServesNoNewPool stores a provider of an earlier pool of the same id: the
// API does not show it, and creating or declaring a provider of that id replaces it.
func TestLeftoverProviderServesNoNewPool(t *testing.T) {
	workforce := newWorkforce(t)
	pool, err := workforce.CreatePool(ctx, poolAdmin, samplePool())
	if err != nil {
		t.Fatal(err)
	}
	leftover := sampleProvider()
	leftover.UID, leftover.PoolUID = "provider-uid-old", "pool-uid-old"
	workforce.Providers.(*apptest.WorkforceProviderStore).PutLeftover(leftover)

	_, err = workforce.GetProvider(ctx, poolAdmin, "people", "corp-idp")
	wantStatus(t, "get a leftover provider", err, apierror.NotFound)
	if providers, err := workforce.ListProviders(ctx, poolAdmin, "people"); err != nil || len(providers) != 0 {
		t.Errorf("list shows a leftover provider: %+v, %v", providers, err)
	}
	description := "changed"
	_, err = workforce.UpdateProvider(ctx, poolAdmin, "people", "corp-idp", iam.WorkforceProviderPatch{Description: &description})
	wantStatus(t, "update a leftover provider", err, apierror.NotFound)
	_, err = workforce.DeleteProvider(ctx, poolAdmin, "people", "corp-idp")
	wantStatus(t, "delete a leftover provider", err, apierror.NotFound)

	created, err := workforce.CreateProvider(ctx, poolAdmin, sampleProvider())
	if err != nil || created.PoolUID != pool.UID || created.UID == "" || created.UID == leftover.UID {
		t.Fatalf("a provider created over a leftover: %+v, %v", created, err)
	}

	workforce.Providers.(*apptest.WorkforceProviderStore).PutLeftover(leftover)
	if _, err := workforce.DeletePool(ctx, poolAdmin, "people"); err != nil {
		t.Fatal(err)
	}
	declared, err := workforce.EnsureDeclaredPool(ctx, samplePool())
	if err != nil {
		t.Fatal(err)
	}
	workforce.Providers.(*apptest.WorkforceProviderStore).PutLeftover(leftover)
	ensured, err := workforce.EnsureDeclaredProvider(ctx, declared, sampleProvider())
	if err != nil || ensured.PoolUID != declared.UID || ensured.UID == leftover.UID {
		t.Errorf("a declared provider over a leftover keeps its stale pool: %+v, %v", ensured, err)
	}
}
