package iam_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

const (
	projectA = "project-a"
	projectB = "project-b"
	tokenURL = "https://cloud.example.test/token"
)

var (
	ownerA  = auth.Principal{Email: "owner-a@project-a.iam.gserviceaccount.com", UniqueID: "100000000000000000001"}
	ownerB  = auth.Principal{Email: "owner-b@project-b.iam.gserviceaccount.com", UniqueID: "100000000000000000002"}
	viewerA = auth.Principal{Email: "viewer@project-a.iam.gserviceaccount.com", UniqueID: "100000000000000000003"}
	ctx     = context.Background()
)

type stubGenerator struct{ count int }

func (g *stubGenerator) Generate(string, time.Time) (iam.GeneratedKey, error) {
	g.count++
	return iam.GeneratedKey{
		ID: fmt.Sprintf("key-%02d", g.count), PrivateKeyPEM: []byte("PRIVATE"), CertificatePEM: []byte("CERTIFICATE"),
	}, nil
}

func newService(t *testing.T) (*iam.Service, *apptest.Memory) {
	t.Helper()
	memory := apptest.NewMemory()
	for projectID, owner := range map[string]auth.Principal{projectA: ownerA, projectB: ownerB} {
		project := resourcemanager.Project{ID: projectID, Creator: owner.Email, CreatorUniqueID: owner.UniqueID}
		if _, err := memory.Projects.Create(ctx, project); err != nil {
			t.Fatal(err)
		}
		memory.Activate(projectID)
	}
	for _, principal := range []auth.Principal{ownerA, ownerB, viewerA} {
		accountID, projectID, _ := domain.ParseEmail(principal.Email)
		account := domain.ServiceAccount{ProjectID: projectID, AccountID: accountID, UniqueID: principal.UniqueID}
		if _, err := memory.Accounts.Create(ctx, account); err != nil {
			t.Fatal(err)
		}
	}
	service := &iam.Service{
		Accounts: memory.Accounts, Keys: memory.Keys, Policies: memory.Policies, Pools: memory.Pools,
		Authorizer: &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy},
		Generator:  &stubGenerator{}, TokenURL: tokenURL, Now: time.Now,
	}
	policy, err := service.GetPolicy(ctx, ownerA, projectA)
	if err != nil {
		t.Fatal(err)
	}
	policy.Bindings = append(policy.Bindings, domain.Binding{Role: "roles/viewer", Members: []string{domain.ServiceAccountMember(viewerA.Email)}})
	if _, err := service.SetPolicy(ctx, ownerA, projectA, policy); err != nil {
		t.Fatal(err)
	}
	return service, memory
}

func createAccount(t *testing.T, service *iam.Service, accountID string) domain.ServiceAccount {
	t.Helper()
	account, err := service.CreateServiceAccount(ctx, ownerA, domain.ServiceAccount{ProjectID: projectA, AccountID: accountID})
	if err != nil {
		t.Fatal(err)
	}
	return account
}

func wantStatus(t *testing.T, name string, err error, status apierror.Status) {
	t.Helper()
	if !apierror.Is(err, status) {
		t.Errorf("%s: got %v, want %s", name, err, status)
	}
}

func TestServiceAccountLifecycle(t *testing.T) {
	service, _ := newService(t)
	account := createAccount(t, service, "builder")
	if account.Email() != "builder@project-a.iam.gserviceaccount.com" || len(account.UniqueID) != 21 {
		t.Fatalf("unexpected account %+v", account)
	}

	_, err := service.CreateServiceAccount(ctx, ownerA, domain.ServiceAccount{ProjectID: projectA, AccountID: "builder"})
	wantStatus(t, "duplicate", err, apierror.AlreadyExists)
	_, err = service.CreateServiceAccount(ctx, ownerA, domain.ServiceAccount{ProjectID: projectA, AccountID: "Bad"})
	wantStatus(t, "invalid id", err, apierror.InvalidArgument)

	for _, ref := range []string{account.Email(), account.UniqueID} {
		got, err := service.GetServiceAccount(ctx, viewerA, projectA, ref)
		if err != nil || got.AccountID != "builder" {
			t.Errorf("get by %q: %+v, %v", ref, got, err)
		}
	}
	if _, err := service.GetServiceAccount(ctx, viewerA, iam.AnyProject, account.Email()); err != nil {
		t.Errorf("get with wildcard project: %v", err)
	}
	_, err = service.GetServiceAccount(ctx, viewerA, iam.AnyProject, account.UniqueID)
	wantStatus(t, "wildcard project with unique id", err, apierror.InvalidArgument)
	_, err = service.GetServiceAccount(ctx, viewerA, projectA, "missing@project-a.iam.gserviceaccount.com")
	wantStatus(t, "missing account", err, apierror.NotFound)
	_, err = service.GetServiceAccount(ctx, ownerA, projectA, "builder@project-b.iam.gserviceaccount.com")
	wantStatus(t, "email of another project", err, apierror.NotFound)

	name := "Build robot"
	patched, err := service.PatchServiceAccount(ctx, ownerA, projectA, account.Email(), iam.ServiceAccountPatch{DisplayName: &name})
	if err != nil || patched.DisplayName != name || patched.UniqueID != account.UniqueID {
		t.Errorf("patch: %+v, %v", patched, err)
	}

	if err := service.SetServiceAccountDisabled(ctx, ownerA, projectA, account.Email(), true); err != nil {
		t.Fatal(err)
	}
	if got, _ := service.GetServiceAccount(ctx, ownerA, projectA, account.Email()); !got.Disabled {
		t.Error("account not disabled")
	}

	createAccount(t, service, "another")
	accounts, err := service.ListServiceAccounts(ctx, viewerA, projectA)
	if err != nil || len(accounts) != 4 || accounts[0].AccountID != "another" {
		t.Errorf("list: %+v, %v", accounts, err)
	}
}

func TestDeleteServiceAccountRemovesKeys(t *testing.T) {
	service, memory := newService(t)
	account := createAccount(t, service, "builder")
	if _, err := service.CreateKey(ctx, ownerA, projectA, account.Email()); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteServiceAccount(ctx, ownerA, projectA, account.Email()); err != nil {
		t.Fatal(err)
	}
	_, err := service.GetServiceAccount(ctx, ownerA, projectA, account.Email())
	wantStatus(t, "get after delete", err, apierror.NotFound)
	if keys, _ := memory.Keys.List(ctx, projectA, "builder"); len(keys) != 0 {
		t.Errorf("%d keys survived their account", len(keys))
	}
}

func TestKeys(t *testing.T) {
	service, _ := newService(t)
	account := createAccount(t, service, "builder")
	created, err := service.CreateKey(ctx, ownerA, projectA, account.Email())
	if err != nil {
		t.Fatal(err)
	}
	var keyFile map[string]string
	if err := json.Unmarshal(created.KeyFile, &keyFile); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"type": "service_account", "project_id": projectA, "private_key_id": created.Key.ID, "private_key": "PRIVATE",
		"client_email": account.Email(), "client_id": account.UniqueID, "token_uri": tokenURL,
	}
	for field, value := range want {
		if keyFile[field] != value {
			t.Errorf("key file %s = %q, want %q", field, keyFile[field], value)
		}
	}

	got, err := service.GetKey(ctx, viewerA, projectA, account.Email(), created.Key.ID)
	if err != nil || got.ID != created.Key.ID {
		t.Errorf("get key: %+v, %v", got, err)
	}
	for range domain.MaxKeysPerAccount - 1 {
		if _, err := service.CreateKey(ctx, ownerA, projectA, account.Email()); err != nil {
			t.Fatal(err)
		}
	}
	_, err = service.CreateKey(ctx, ownerA, projectA, account.Email())
	wantStatus(t, "eleventh key", err, apierror.ResourceExhausted)

	keys, err := service.ListKeys(ctx, viewerA, projectA, account.Email())
	if err != nil || len(keys) != domain.MaxKeysPerAccount || keys[0].ID != "key-01" {
		t.Errorf("list keys: %d keys, first %q, %v", len(keys), keys[0].ID, err)
	}
	if err := service.DeleteKey(ctx, ownerA, projectA, account.Email(), created.Key.ID); err != nil {
		t.Fatal(err)
	}
	_, err = service.GetKey(ctx, ownerA, projectA, account.Email(), created.Key.ID)
	wantStatus(t, "get deleted key", err, apierror.NotFound)
}

func TestEnforcement(t *testing.T) {
	service, _ := newService(t)
	account := createAccount(t, service, "builder")

	_, err := service.CreateServiceAccount(ctx, viewerA, domain.ServiceAccount{ProjectID: projectA, AccountID: "intruder"})
	wantStatus(t, "viewer creates", err, apierror.PermissionDenied)
	_, err = service.CreateKey(ctx, viewerA, projectA, account.Email())
	wantStatus(t, "viewer creates key", err, apierror.PermissionDenied)
	_, err = service.SetPolicy(ctx, viewerA, projectA, domain.Policy{})
	wantStatus(t, "viewer sets policy", err, apierror.PermissionDenied)

	_, err = service.GetServiceAccount(ctx, ownerB, projectA, account.Email())
	wantStatus(t, "cross-project get", err, apierror.PermissionDenied)
	_, err = service.GetServiceAccount(ctx, ownerB, iam.AnyProject, account.Email())
	wantStatus(t, "cross-project get through wildcard", err, apierror.PermissionDenied)
	_, err = service.ListServiceAccounts(ctx, ownerB, projectA)
	wantStatus(t, "cross-project list", err, apierror.PermissionDenied)
	_, err = service.GetPolicy(ctx, ownerB, "ghost-project")
	wantStatus(t, "project that does not exist", err, apierror.PermissionDenied)
}

func TestBindingRemovalTakesEffect(t *testing.T) {
	service, _ := newService(t)
	policy, err := service.GetPolicy(ctx, ownerA, projectA)
	if err != nil {
		t.Fatal(err)
	}
	policy.Bindings = slices.DeleteFunc(policy.Bindings, func(b domain.Binding) bool { return b.Role == "roles/viewer" })
	if _, err := service.SetPolicy(ctx, ownerA, projectA, policy); err != nil {
		t.Fatal(err)
	}
	_, err = service.ListServiceAccounts(ctx, viewerA, projectA)
	wantStatus(t, "after binding removal", err, apierror.PermissionDenied)
}

func TestPolicyEtagAndValidation(t *testing.T) {
	service, _ := newService(t)
	first, err := service.GetPolicy(ctx, ownerA, projectA)
	if err != nil {
		t.Fatal(err)
	}
	updated := first
	updated.Bindings = append(slices.Clone(first.Bindings), domain.Binding{Role: "roles/editor", Members: []string{"user:someone@example.com"}})
	stored, err := service.SetPolicy(ctx, ownerA, projectA, updated)
	if err != nil || stored.Etag == first.Etag {
		t.Fatalf("set: etag %q -> %q, %v", first.Etag, stored.Etag, err)
	}
	if last := stored.Bindings[len(stored.Bindings)-1]; last.Role != "roles/editor" || last.Members[0] != "user:someone@example.com" {
		t.Errorf("a user: member was not stored as written: %+v", stored.Bindings)
	}
	if _, pinned := stored.MemberIDs["user:someone@example.com"]; pinned {
		t.Error("a user: member was pinned to an account")
	}

	_, err = service.SetPolicy(ctx, ownerA, projectA, first)
	wantStatus(t, "stale etag", err, apierror.Aborted)
	if current, _ := service.GetPolicy(ctx, ownerA, projectA); current.Etag != stored.Etag {
		t.Error("a rejected write changed the stored policy")
	}

	conditional := stored
	conditional.Bindings = []domain.Binding{{Role: "roles/owner", Members: []string{domain.ServiceAccountMember(ownerA.Email)}, HasCondition: true}}
	_, err = service.SetPolicy(ctx, ownerA, projectA, conditional)
	wantStatus(t, "conditional binding", err, apierror.InvalidArgument)
}

func TestPolicyMembersArePinnedToAccounts(t *testing.T) {
	service, memory := newService(t)
	builder := createAccount(t, service, "builder")
	policy, err := service.GetPolicy(ctx, ownerA, projectA)
	if err != nil {
		t.Fatal(err)
	}

	ghost := policy
	ghost.Bindings = append(slices.Clone(policy.Bindings), domain.Binding{
		Role: "roles/viewer", Members: []string{domain.ServiceAccountMember("ghost-sa@project-a.iam.gserviceaccount.com")},
	})
	_, err = service.SetPolicy(ctx, ownerA, projectA, ghost)
	wantStatus(t, "member naming an account that does not exist", err, apierror.InvalidArgument)

	policy.Bindings = append(policy.Bindings, domain.Binding{Role: "roles/editor", Members: []string{domain.ServiceAccountMember(builder.Email())}})
	stored, err := service.SetPolicy(ctx, ownerA, projectA, policy)
	if err != nil {
		t.Fatal(err)
	}
	first := auth.Principal{Email: builder.Email(), UniqueID: builder.UniqueID}
	if _, err := service.ListServiceAccounts(ctx, first, projectA); err != nil {
		t.Fatalf("bound account denied: %v", err)
	}

	if err := memory.Accounts.Delete(ctx, projectA, "builder"); err != nil {
		t.Fatal(err)
	}
	recreated := createAccount(t, service, "builder")
	second := auth.Principal{Email: recreated.Email(), UniqueID: recreated.UniqueID}
	_, err = service.ListServiceAccounts(ctx, second, projectA)
	wantStatus(t, "account created again under the same name", err, apierror.PermissionDenied)

	if _, err := service.SetPolicy(ctx, ownerA, projectA, stored); err != nil {
		t.Fatal(err)
	}
	_, err = service.ListServiceAccounts(ctx, second, projectA)
	wantStatus(t, "after the policy was saved again unchanged", err, apierror.PermissionDenied)
}

func TestTestPermissions(t *testing.T) {
	service, _ := newService(t)
	submitted := []string{domain.PermServiceAccountsGet, domain.PermServiceAccountsCreate}
	got, err := service.TestPermissions(ctx, viewerA, projectA, submitted)
	if err != nil || !slices.Equal(got, []string{domain.PermServiceAccountsGet}) {
		t.Errorf("viewer: %v, %v", got, err)
	}
	got, err = service.TestPermissions(ctx, ownerB, projectA, submitted)
	if err != nil || len(got) != 0 {
		t.Errorf("stranger: %v, %v", got, err)
	}
}

func TestAdminPolicyGrantsEverywhere(t *testing.T) {
	service, memory := newService(t)
	admin := auth.Principal{Email: "platform-admin@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000009"}
	memory.SetAdminPolicy(domain.Grant(admin.Identity(), "roles/owner"))
	if _, err := service.ListServiceAccounts(ctx, admin, projectB); err != nil {
		t.Errorf("administrator denied: %v", err)
	}
	_, err := service.GetPolicy(ctx, admin, "ghost-project")
	wantStatus(t, "administrator on a missing project", err, apierror.NotFound)
}
