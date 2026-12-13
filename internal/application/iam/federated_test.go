package iam_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
)

var (
	_ iam.WorkforcePoolStore       = (*apptest.WorkforcePoolStore)(nil)
	_ iam.WorkforceProviderStore   = (*apptest.WorkforceProviderStore)(nil)
	_ auth.WorkforcePoolReader     = (*apptest.WorkforcePoolStore)(nil)
	_ auth.WorkforceProviderReader = (*apptest.WorkforceProviderStore)(nil)
)

const (
	peopleUID   = "8f1c2a4e-0000-4000-8000-000000000001"
	partnersUID = "8f1c2a4e-0000-4000-8000-000000000002"
)

func federatedCaller(pool, poolUID, subject string, groups ...string) auth.Principal {
	return auth.Principal{Kind: domain.WorkforceIdentity, UniqueID: poolUID, Pool: pool, Subject: subject, Groups: groups}
}

// TestFederatedCallersAreAuthorizedThroughTheirMembers binds federated members in a project
// policy, pinned to their pool as SetPolicy will pin them, and calls the use cases as people of
// that pool and of others.
func TestFederatedCallersAreAuthorizedThroughTheirMembers(t *testing.T) {
	service, memory := newService(t)
	admins, alice := domain.WorkforceGroupMember("people", "admins"), domain.WorkforceSubjectMember("people", "alice")
	policy, err := memory.Policies.Get(ctx, projectA)
	if err != nil {
		t.Fatal(err)
	}
	policy.Bindings = append(policy.Bindings,
		domain.Binding{Role: "roles/owner", Members: []string{admins}},
		domain.Binding{Role: "roles/viewer", Members: []string{alice}})
	policy.MemberIDs[admins], policy.MemberIDs[alice] = peopleUID, peopleUID
	if _, err := memory.Policies.Set(ctx, projectA, policy); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		caller auth.Principal
		read   bool
		create bool
	}{
		{"subject binding", federatedCaller("people", peopleUID, "alice"), true, false},
		{"group binding", federatedCaller("people", peopleUID, "carol", "admins"), true, true},
		{"another person of the pool", federatedCaller("people", peopleUID, "bob"), false, false},
		{"same subject and group in another pool", federatedCaller("partners", partnersUID, "alice", "admins"), false, false},
		{"pool created again under the same id", federatedCaller("people", "8f1c2a4e-0000-4000-8000-000000000099", "alice", "admins"), false, false},
	}
	for i, tc := range cases {
		_, err := service.ListServiceAccounts(ctx, tc.caller, projectA)
		if tc.read != (err == nil) || (!tc.read && !apierror.Is(err, apierror.PermissionDenied)) {
			t.Errorf("%s: list got %v, want allowed=%v", tc.name, err, tc.read)
		}
		account := domain.ServiceAccount{ProjectID: projectA, AccountID: "federated-" + string(rune('a'+i))}
		_, err = service.CreateServiceAccount(ctx, tc.caller, account)
		if tc.create != (err == nil) || (!tc.create && !apierror.Is(err, apierror.PermissionDenied)) {
			t.Errorf("%s: create got %v, want allowed=%v", tc.name, err, tc.create)
		}
	}
}

func TestSetPolicyRefusesMalformedFederatedMembers(t *testing.T) {
	service, _ := newService(t)
	for _, member := range []string{
		"principal://iam.googleapis.com/locations/global/workforcePools/people/group/admins",
		"principalSet://iam.googleapis.com/locations/global/workforcePools/people/subject/alice",
		"principalSet://iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/people/*",
	} {
		policy, err := service.GetPolicy(ctx, ownerA, projectA)
		if err != nil {
			t.Fatal(err)
		}
		policy.Bindings = append(policy.Bindings, domain.Binding{Role: "roles/viewer", Members: []string{member}})
		if _, err := service.SetPolicy(ctx, ownerA, projectA, policy); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%q: got %v, want INVALID_ARGUMENT", member, err)
		}
	}
}

func createPeoplePool(t *testing.T, memory *apptest.Memory) domain.WorkforcePool {
	t.Helper()
	return createPool(t, memory, domain.WorkforcePool{ID: "people", Parent: "organizations/0"})
}

// createDeclaredPeoplePool stores a declared pool, as the bootstrap creates one.
func createDeclaredPeoplePool(t *testing.T, memory *apptest.Memory) domain.WorkforcePool {
	t.Helper()
	return createPool(t, memory, domain.WorkforcePool{ID: "people", Parent: "organizations/0", Declared: true})
}

func createPool(t *testing.T, memory *apptest.Memory, pool domain.WorkforcePool) domain.WorkforcePool {
	t.Helper()
	created, err := memory.Pools.Create(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func bindMember(t *testing.T, service *iam.Service, role, member string) (domain.Policy, error) {
	t.Helper()
	policy, err := service.GetPolicy(ctx, ownerA, projectA)
	if err != nil {
		t.Fatal(err)
	}
	policy.Bindings = append(policy.Bindings, domain.Binding{Role: role, Members: []string{member}})
	return service.SetPolicy(ctx, ownerA, projectA, policy)
}

// TestSetPolicyPinsFederatedMembersToTheirPool covers "Add a federated member", "Federated
// member of a pool that does not exist", "Group membership follows the token" and the pinning
// of a binding to the pool it was granted in.
func TestSetPolicyPinsFederatedMembersToTheirPool(t *testing.T) {
	service, memory := newService(t)
	admins := domain.WorkforceGroupMember("people", "admins")
	_, err := bindMember(t, service, "roles/viewer", admins)
	wantStatus(t, "member of a pool that does not exist", err, apierror.InvalidArgument)
	_, err = bindMember(t, service, "roles/viewer", domain.WorkforceSubjectMember("people", "alice"))
	wantStatus(t, "subject of a pool that does not exist", err, apierror.InvalidArgument)

	people := createPeoplePool(t, memory)
	stored, err := bindMember(t, service, "roles/viewer", admins)
	if err != nil || stored.MemberIDs[admins] != people.UID || !slices.Contains(stored.Bindings[len(stored.Bindings)-1].Members, admins) {
		t.Fatalf("add a federated member: %+v, %v", stored, err)
	}
	if _, err := service.ListServiceAccounts(ctx, federatedCaller("people", people.UID, "alice", "admins"), projectA); err != nil {
		t.Errorf("a person holding the group is denied: %v", err)
	}
	// A token obtained after the person left the group carries no group.
	_, err = service.ListServiceAccounts(ctx, federatedCaller("people", people.UID, "alice"), projectA)
	wantStatus(t, "the same person without the group", err, apierror.PermissionDenied)

	if err := memory.Pools.DeleteCurrent(ctx, "people"); err != nil {
		t.Fatal(err)
	}
	recreated := createPeoplePool(t, memory)
	if _, err := service.SetPolicy(ctx, ownerA, projectA, stored); err != nil {
		t.Fatal(err)
	}
	kept, _ := service.GetPolicy(ctx, ownerA, projectA)
	if kept.MemberIDs[admins] != people.UID {
		t.Errorf("saving the policy again re-pinned the member to the new pool: %q", kept.MemberIDs[admins])
	}
	_, err = service.ListServiceAccounts(ctx, federatedCaller("people", recreated.UID, "alice", "admins"), projectA)
	wantStatus(t, "group of the pool created again", err, apierror.PermissionDenied)
}

func TestSetFederatedAdministrators(t *testing.T) {
	service, memory := newService(t)
	adminAccount := auth.Principal{Email: "platform-admin@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000009"}
	memory.SetAdminPolicy(domain.Grant(adminAccount.Identity(), iam.AdministratorRoles...))
	admins, bob := domain.WorkforceGroupMember("people", "admins"), domain.WorkforceSubjectMember("people", "bob")

	_, err := service.SetFederatedAdministrators(ctx, []string{admins})
	wantStatus(t, "administrator of a pool that does not exist", err, apierror.InvalidArgument)
	_, err = service.SetFederatedAdministrators(ctx, []string{"user:alice@example.com"})
	wantStatus(t, "administrator that is not federated", err, apierror.InvalidArgument)

	apiPool := createPeoplePool(t, memory)
	_, err = service.SetFederatedAdministrators(ctx, []string{admins})
	wantStatus(t, "administrator of a pool created through the API", err, apierror.FailedPrecondition)
	if refused, _ := memory.Policies.GetAdmin(ctx); refused.MemberIDs[admins] != "" || len(refused.Bindings) != len(iam.AdministratorRoles) {
		t.Errorf("a refused administrator was bound: %+v", refused)
	}
	if err := memory.Pools.Delete(ctx, "people", apiPool.UID); err != nil {
		t.Fatal(err)
	}

	people := createDeclaredPeoplePool(t, memory)
	// An administrator of a pool that is not declared is left out; the others are bound.
	createPool(t, memory, domain.WorkforcePool{ID: "partners", Parent: "organizations/0"})
	partnersAdmins := domain.WorkforceGroupMember("partners", "admins")
	_, err = service.SetFederatedAdministrators(ctx, []string{partnersAdmins, admins})
	wantStatus(t, "an administrator of a pool created through the API, beside a declared one", err, apierror.FailedPrecondition)
	if err == nil || !strings.Contains(err.Error(), partnersAdmins) {
		t.Errorf("the error does not name the administrator left out: %v", err)
	}
	if partial, _ := memory.Policies.GetAdmin(ctx); partial.MemberIDs[admins] != people.UID || partial.MemberIDs[partnersAdmins] != "" {
		t.Errorf("administrators beside one left out: %+v", partial.MemberIDs)
	}
	if _, err := service.SetFederatedAdministrators(ctx, []string{admins, bob}); err != nil {
		t.Fatal(err)
	}
	alice := federatedCaller("people", people.UID, "alice", "admins")
	if _, err := service.ListServiceAccounts(ctx, alice, projectB); err != nil {
		t.Errorf("a declared administrator is denied: %v", err)
	}
	if granted, _ := service.Authorizer.Granted(ctx, alice, "", []string{domain.PermProjectsCreate}); len(granted) != 1 {
		t.Error("a declared administrator cannot create projects")
	}
	if _, err := service.ListServiceAccounts(ctx, adminAccount, projectB); err != nil {
		t.Errorf("the administrator account lost its rights: %v", err)
	}

	// The pool is created again and bob is no longer declared: the group follows the new pool.
	if err := memory.Pools.DeleteCurrent(ctx, "people"); err != nil {
		t.Fatal(err)
	}
	recreated := createDeclaredPeoplePool(t, memory)
	policy, err := service.SetFederatedAdministrators(ctx, []string{admins})
	if err != nil {
		t.Fatal(err)
	}
	if policy.MemberIDs[admins] != recreated.UID || policy.MemberIDs[bob] != "" {
		t.Errorf("administrator policy after the change: %+v", policy)
	}
	for _, binding := range policy.Bindings {
		if slices.Contains(binding.Members, bob) {
			t.Errorf("bob is still bound to %s", binding.Role)
		}
	}
	if _, err := service.ListServiceAccounts(ctx, federatedCaller("people", recreated.UID, "alice", "admins"), projectB); err != nil {
		t.Errorf("a declared administrator of the pool created again is denied: %v", err)
	}

	if _, err := service.SetFederatedAdministrators(ctx, nil); err != nil {
		t.Fatal(err)
	}
	_, err = service.ListServiceAccounts(ctx, federatedCaller("people", recreated.UID, "alice", "admins"), projectB)
	wantStatus(t, "an administrator no longer declared", err, apierror.PermissionDenied)
	if _, err := service.ListServiceAccounts(ctx, adminAccount, projectB); err != nil {
		t.Errorf("the administrator account lost its rights: %v", err)
	}
}
