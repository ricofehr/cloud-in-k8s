package iam_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/bootstrap"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
)

// racingPools is a pool store in which someone acts through the API between two calls of the
// code under test: each hook runs once, right after the call it is named after.
type racingPools struct {
	iam.WorkforcePoolStore
	afterGet, afterCreate, afterDelete func()
}

func runOnce(hook *func()) {
	if run := *hook; run != nil {
		*hook = nil
		run()
	}
}

func (r *racingPools) Get(ctx context.Context, poolID string) (domain.WorkforcePool, error) {
	pool, err := r.WorkforcePoolStore.Get(ctx, poolID)
	runOnce(&r.afterGet)
	return pool, err
}

func (r *racingPools) Create(ctx context.Context, pool domain.WorkforcePool) (domain.WorkforcePool, error) {
	created, err := r.WorkforcePoolStore.Create(ctx, pool)
	runOnce(&r.afterCreate)
	return created, err
}

func (r *racingPools) Delete(ctx context.Context, poolID, uid string) error {
	err := r.WorkforcePoolStore.Delete(ctx, poolID, uid)
	runOnce(&r.afterDelete)
	return err
}

// installation runs what the bootstrap does with the declarations of the installation.
type installation struct {
	workforce *iam.Workforce
	service   *iam.Service
}

func (i installation) run(declared []domain.DeclaredWorkforcePool, administrators []string) error {
	federation := i.workforce.Federation
	federation.Pools, federation.Administrators = declared, administrators
	b := &bootstrap.Bootstrapper{IAM: i.service, Workforce: i.workforce, Federation: federation}
	return b.ReconcileFederation(ctx, platformAdmin)
}

// raceFixture is an installation whose pool store lets the test act between its calls, with the
// pool admin of newWorkforce acting through the API on the same datastore.
type raceFixture struct {
	memory   *apptest.Memory
	pools    *racingPools
	api      *iam.Workforce
	install  installation
	declared []domain.DeclaredWorkforcePool
	admins   string
}

func newRaceFixture(t *testing.T) *raceFixture {
	t.Helper()
	service, memory := newService(t)
	memory.SetAdminPolicy(domain.Grant(poolAdmin.Identity(), "roles/iam.workforcePoolAdmin"))
	federation := domain.Federation{OrganizationID: "0", AllowedIssuers: []string{allowedIssuer}}
	api := &iam.Workforce{
		Pools: memory.Pools, Providers: memory.Providers, Authorizer: &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy}, Federation: federation,
	}
	pools := &racingPools{WorkforcePoolStore: memory.Pools}
	bootstrap := &iam.Workforce{Pools: pools, Providers: memory.Providers, Federation: federation}
	return &raceFixture{
		memory: memory, pools: pools, api: api, install: installation{workforce: bootstrap, service: service},
		declared: []domain.DeclaredWorkforcePool{{Pool: samplePool(), Providers: []domain.WorkforcePoolProvider{sampleProvider()}}},
		admins:   domain.WorkforceGroupMember("people", "admins"),
	}
}

// installOnce runs the installation successfully, as an earlier install would have.
func (f *raceFixture) installOnce(t *testing.T) {
	t.Helper()
	if err := f.install.run(f.declared, []string{f.admins}); err != nil {
		t.Fatal(err)
	}
}

// foreignPool creates, through the API, a pool of the declared id.
func (f *raceFixture) foreignPool(t *testing.T) domain.WorkforcePool {
	t.Helper()
	pool, err := f.api.CreatePool(ctx, poolAdmin, samplePool())
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

// replaceByForeignPool deletes whatever pool holds the declared id and creates one through the
// API in its place, as a delete that landed late followed by a create would.
func (f *raceFixture) replaceByForeignPool(t *testing.T) func() {
	t.Helper()
	return func() {
		if err := f.memory.Pools.DeleteCurrent(ctx, "people"); err != nil {
			t.Error(err)
		}
		f.foreignPool(t)
	}
}

// wantNothingBoundToTheForeignPool checks that the pool holding a declared id is not declared,
// holds no declared provider and that the given administrators of that pool are neither bound
// nor pinned: an administrator of a pool that is not declared gets no platform-wide right.
func (f *raceFixture) wantNothingBoundToTheForeignPool(t *testing.T, name, poolID string, administrators ...string) {
	t.Helper()
	foreign, err := f.memory.Pools.Get(ctx, poolID)
	if err != nil || foreign.Declared {
		t.Fatalf("%s: the pool holding the id: %+v, %v", name, foreign, err)
	}
	providers, _ := f.memory.Providers.List(ctx, poolID)
	for _, provider := range providers {
		if provider.Declared || provider.PoolUID == foreign.UID {
			t.Errorf("%s: a provider was written into the foreign pool: %+v", name, provider)
		}
	}
	for _, member := range administrators {
		f.wantNotAdministrator(t, name, member)
	}
}

// wantNotAdministrator checks that a member is neither bound in the platform-wide administrator
// policy nor pinned there.
func (f *raceFixture) wantNotAdministrator(t *testing.T, name, member string) {
	t.Helper()
	admin, _ := f.memory.Policies.GetOrganization(ctx)
	if pinned, held := admin.MemberIDs[member]; held {
		t.Errorf("%s: %s is pinned to %q", name, member, pinned)
	}
	for _, binding := range admin.Bindings {
		if slices.Contains(binding.Members, member) {
			t.Errorf("%s: %s is still bound to %s", name, member, binding.Role)
		}
	}
}

// TestInstallationFailsWhenItsPoolIsReplaced replaces the declared pool by a pool created through
// the API between the calls of the installation: the run fails, writes no provider into that
// pool and binds no administrator to it.
func TestInstallationFailsWhenItsPoolIsReplaced(t *testing.T) {
	cases := map[string]struct {
		prepare func(*raceFixture, *testing.T)
		want    string
	}{
		"pool replaced right after the installation created it": {
			prepare: func(f *raceFixture, t *testing.T) { f.pools.afterCreate = f.replaceByForeignPool(t) },
			want:    "was replaced while the installation declared it",
		},
		"pool replaced on a later run, right after the installation read it": {
			prepare: func(f *raceFixture, t *testing.T) {
				f.installOnce(t)
				f.pools.afterGet = f.replaceByForeignPool(t)
			},
			want: "was replaced while it was being declared",
		},
		"pool replaced on a later run, after the check that precedes its providers": {
			prepare: func(f *raceFixture, t *testing.T) {
				f.installOnce(t)
				f.pools.afterGet = func() { f.pools.afterGet = f.replaceByForeignPool(t) }
			},
			want: "was replaced while the installation declared it",
		},
		"id taken again between the delete and the create of the declared pool": {
			prepare: func(f *raceFixture, t *testing.T) {
				f.foreignPool(t)
				f.pools.afterDelete = func() { f.foreignPool(t) }
			},
			want: "was created through the API while the installation declared it",
		},
	}
	for name, tc := range cases {
		f := newRaceFixture(t)
		tc.prepare(f, t)
		err := f.install.run(f.declared, []string{f.admins})
		if !apierror.Is(err, apierror.Aborted) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "workforce pool people") {
			t.Errorf("%s: got %v, want ABORTED saying the pool %s", name, err, tc.want)
		}
		f.wantNothingBoundToTheForeignPool(t, name, "people", f.admins)
	}
}

// declaredPool is the declaration of a pool of that id with its provider corp-idp.
func declaredPool(poolID, clientID string) domain.DeclaredWorkforcePool {
	pool, provider := samplePool(), sampleProvider()
	pool.ID, provider.Pool, provider.ClientID = poolID, poolID, clientID
	return domain.DeclaredWorkforcePool{Pool: pool, Providers: []domain.WorkforcePoolProvider{provider}}
}

// wantDeclared checks that a declared pool holds the declared provider corp-idp with that client
// id, and returns the pool.
func (f *raceFixture) wantDeclared(t *testing.T, name, poolID, clientID string) domain.WorkforcePool {
	t.Helper()
	pool, err := f.memory.Pools.Get(ctx, poolID)
	if err != nil || !pool.Declared {
		t.Fatalf("%s: the declared pool %s: %+v, %v", name, poolID, pool, err)
	}
	provider, err := f.memory.Providers.Get(ctx, poolID, "corp-idp")
	if err != nil || !provider.Declared || !provider.BelongsTo(pool) || provider.ClientID != clientID {
		t.Errorf("%s: the declared provider of %s: %+v, %v (want client id %s)", name, poolID, provider, err, clientID)
	}
	return pool
}

// wantAdministrator checks that a member is a platform administrator pinned to pool.
func (f *raceFixture) wantAdministrator(t *testing.T, name, member string, pool domain.WorkforcePool) {
	t.Helper()
	admin, _ := f.memory.Policies.GetOrganization(ctx)
	if admin.MemberIDs[member] != pool.UID {
		t.Errorf("%s: %s is pinned to %q, want the declared pool %s, %q", name, member, admin.MemberIDs[member], pool.ID, pool.UID)
	}
	for _, role := range iam.AdministratorRoles {
		if !slices.ContainsFunc(admin.Bindings, func(b domain.Binding) bool { return b.Role == role && slices.Contains(b.Members, member) }) {
			t.Errorf("%s: %s is not bound to %s", name, member, role)
		}
	}
}

// TestAContestedPoolDoesNotHoldBackTheRest declares a pool whose id a pool admin holds through
// the API, and has them create it again while the installation replaces it: the installation
// fails naming that pool, but the other declared pool is updated, a pool no longer declared is
// removed, an administrator no longer declared loses their rights, the administrators of the
// other pool are pinned to it and those of the contested pool are not. A later run without
// interference declares everything.
func TestAContestedPoolDoesNotHoldBackTheRest(t *testing.T) {
	f := newRaceFixture(t)
	peopleAdmins, bob := domain.WorkforceGroupMember("people", "admins"), domain.WorkforceSubjectMember("people", "bob")
	partnersAdmins := domain.WorkforceGroupMember("partners", "admins")
	if err := f.install.run([]domain.DeclaredWorkforcePool{declaredPool("people", "cloud-portal"), declaredPool("contractors", "cloud-portal")},
		[]string{peopleAdmins, bob}); err != nil {
		t.Fatal(err)
	}
	contested := samplePool()
	contested.ID = "partners"
	if _, err := f.api.CreatePool(ctx, poolAdmin, contested); err != nil {
		t.Fatal(err)
	}

	upgrade := []domain.DeclaredWorkforcePool{declaredPool("partners", "partner-portal"), declaredPool("people", "another-client")}
	administrators := []string{peopleAdmins, partnersAdmins}
	f.pools.afterDelete = func() {
		if _, err := f.api.CreatePool(ctx, poolAdmin, contested); err != nil {
			t.Error(err)
		}
	}
	err := f.install.run(upgrade, administrators)
	if !apierror.Is(err, apierror.Aborted) || !strings.Contains(err.Error(), "workforce pool partners") ||
		strings.Contains(err.Error(), "workforce pool people") || strings.Contains(err.Error(), "workforce pool contractors") {
		t.Errorf("the upgrade with a contested pool: got %v, want ABORTED naming the pool partners only", err)
	}
	if err == nil || !strings.Contains(err.Error(), "everything else was applied") {
		t.Errorf("the upgrade with a contested pool does not say the rest was applied: %v", err)
	}
	people := f.wantDeclared(t, "the other pool, beside a contested one", "people", "another-client")
	if _, err := f.memory.Pools.Get(ctx, "contractors"); !apierror.Is(err, apierror.NotFound) {
		t.Errorf("a pool no longer declared, beside a contested one: %v", err)
	}
	f.wantNotAdministrator(t, "an administrator no longer declared, beside a contested pool", bob)
	f.wantAdministrator(t, "an administrator of the other pool, beside a contested one", peopleAdmins, people)
	f.wantNothingBoundToTheForeignPool(t, "the contested pool", "partners", partnersAdmins)

	if err := f.install.run(upgrade, administrators); err != nil {
		t.Fatalf("the upgrade run again without interference: %v", err)
	}
	partners := f.wantDeclared(t, "the contested pool, run again", "partners", "partner-portal")
	people = f.wantDeclared(t, "the other pool, run again", "people", "another-client")
	f.wantAdministrator(t, "an administrator of the contested pool, run again", partnersAdmins, partners)
	f.wantAdministrator(t, "an administrator of the other pool, run again", peopleAdmins, people)
}

// TestAStaleDeleteDoesNotRemoveTheDeclaredPool deletes, through the API, a pool created through
// the API, while the installation replaces it by the declared pool between the read and the
// delete: the delete is refused as a concurrent change and the declared pool stays, with its
// provider and its administrators.
func TestAStaleDeleteDoesNotRemoveTheDeclaredPool(t *testing.T) {
	f := newRaceFixture(t)
	apiPool := f.foreignPool(t)
	f.api.Pools = &racingPools{WorkforcePoolStore: f.memory.Pools, afterGet: func() { f.installOnce(t) }}
	_, err := f.api.DeletePool(ctx, poolAdmin, "people")
	wantStatus(t, "a delete of the pool the installation replaced", err, apierror.Aborted)

	declared, err := f.memory.Pools.Get(ctx, "people")
	if err != nil || !declared.Declared || declared.UID == apiPool.UID {
		t.Fatalf("the declared pool after a stale delete: %+v, %v", declared, err)
	}
	if provider, err := f.memory.Providers.Get(ctx, "people", "corp-idp"); err != nil || !provider.BelongsTo(declared) {
		t.Errorf("the declared provider after a stale delete: %+v, %v", provider, err)
	}
	if admin, _ := f.memory.Policies.GetOrganization(ctx); admin.MemberIDs[f.admins] != declared.UID {
		t.Errorf("the administrators after a stale delete are pinned to %q, want %q", admin.MemberIDs[f.admins], declared.UID)
	}
	_, err = f.api.DeletePool(ctx, poolAdmin, "people")
	wantStatus(t, "the delete retried, now of the declared pool", err, apierror.FailedPrecondition)
}

// TestACreateRacingTheInstallationKeepsTheDeclaredProvider creates a provider through the API
// in a pool the installation replaces between the two reads of the create, under the id of a
// declared provider: the create is refused as a concurrent change and the declared provider
// stays.
func TestACreateRacingTheInstallationKeepsTheDeclaredProvider(t *testing.T) {
	f := newRaceFixture(t)
	f.foreignPool(t)
	f.api.Pools = &racingPools{WorkforcePoolStore: f.memory.Pools, afterGet: func() { f.installOnce(t) }}
	_, err := f.api.CreateProvider(ctx, poolAdmin, sampleProvider())
	wantStatus(t, "a create in a pool the installation replaced", err, apierror.Aborted)

	declared, err := f.memory.Pools.Get(ctx, "people")
	if err != nil || !declared.Declared {
		t.Fatalf("the declared pool after the create: %+v, %v", declared, err)
	}
	if provider, err := f.memory.Providers.Get(ctx, "people", "corp-idp"); err != nil || !provider.Declared || !provider.BelongsTo(declared) {
		t.Errorf("the declared provider after the create: %+v, %v", provider, err)
	}
}

// TestAStaleProviderDeleteDoesNotRemoveItsReplacement deletes a provider through the API while
// it is deleted and created again between the read and the delete: the new provider stays.
func TestAStaleProviderDeleteDoesNotRemoveItsReplacement(t *testing.T) {
	f := newRaceFixture(t)
	f.foreignPool(t)
	if _, err := f.api.CreateProvider(ctx, poolAdmin, sampleProvider()); err != nil {
		t.Fatal(err)
	}
	var replacement domain.WorkforcePoolProvider
	f.api.Providers = &racingProviders{WorkforceProviderStore: f.memory.Providers, afterGet: func() {
		if err := f.memory.Providers.DeleteCurrent(ctx, "people", "corp-idp"); err != nil {
			t.Fatal(err)
		}
		var err error
		if replacement, err = f.memory.Providers.Create(ctx, sampleProvider()); err != nil {
			t.Fatal(err)
		}
	}}
	_, err := f.api.DeleteProvider(ctx, poolAdmin, "people", "corp-idp")
	wantStatus(t, "a delete of a provider replaced since it was read", err, apierror.Aborted)
	if kept, err := f.memory.Providers.Get(ctx, "people", "corp-idp"); err != nil || kept.UID != replacement.UID {
		t.Errorf("the replacement after a stale delete: %+v, %v (want UID %s)", kept, err, replacement.UID)
	}
}

// racingProviders is racingPools for providers.
type racingProviders struct {
	iam.WorkforceProviderStore
	afterGet func()
}

func (r *racingProviders) Get(ctx context.Context, poolID, providerID string) (domain.WorkforcePoolProvider, error) {
	provider, err := r.WorkforceProviderStore.Get(ctx, poolID, providerID)
	runOnce(&r.afterGet)
	return provider, err
}
