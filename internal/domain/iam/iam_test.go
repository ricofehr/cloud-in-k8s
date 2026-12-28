package iam

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const (
	alice = "alice-sa@project-a.iam.gserviceaccount.com"
	bob   = "bobby-sa@project-b.iam.gserviceaccount.com"
)

func TestServiceAccountValidate(t *testing.T) {
	cases := map[string]bool{
		"builder": true, "abc-12": true, "short": false, "Builder": false,
		"ends-with-": false, "1builder": false, strings.Repeat("a", 31): false,
	}
	for id, valid := range cases {
		err := ServiceAccount{AccountID: id}.Validate()
		if valid != (err == nil) {
			t.Errorf("%q: valid=%v, got %v", id, valid, err)
		}
		if !valid && !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%q: got %v, want INVALID_ARGUMENT", id, err)
		}
	}
	if err := (ServiceAccount{AccountID: "builder", DisplayName: strings.Repeat("x", 101)}).Validate(); err == nil {
		t.Error("oversized display name accepted")
	}
}

func TestEmailRoundTrip(t *testing.T) {
	account := ServiceAccount{ProjectID: "demo-project", AccountID: "builder"}
	if account.Email() != "builder@demo-project.iam.gserviceaccount.com" {
		t.Fatalf("unexpected email %q", account.Email())
	}
	accountID, projectID, ok := ParseEmail(account.Email())
	if !ok || accountID != "builder" || projectID != "demo-project" {
		t.Errorf("round trip failed: %q %q %v", accountID, projectID, ok)
	}
	for _, bad := range []string{"", "builder", "builder@example.com", "@demo-project.iam.gserviceaccount.com", "builder@.iam.gserviceaccount.com"} {
		if _, _, ok := ParseEmail(bad); ok {
			t.Errorf("%q parsed as a service account email", bad)
		}
	}
}

func TestKeyUsableAt(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	key := Key{ValidAfter: start, ValidBefore: start.Add(time.Hour)}
	if key.UsableAt(start.Add(-time.Second)) || !key.UsableAt(start) || key.UsableAt(start.Add(time.Hour)) {
		t.Error("validity window not honoured")
	}
}

func TestRoleCatalogue(t *testing.T) {
	required := []string{
		"roles/owner", "roles/editor", "roles/viewer", "roles/iam.serviceAccountAdmin",
		"roles/iam.serviceAccountKeyAdmin", "roles/iam.serviceAccountUser",
		"roles/resourcemanager.projectIamAdmin", "roles/resourcemanager.projectCreator",
		"roles/compute.networkAdmin", "roles/compute.securityAdmin", "roles/compute.networkViewer",
		"roles/compute.storageAdmin", "roles/compute.instanceAdmin.v1", "roles/compute.networkUser",
		"roles/iam.workforcePoolAdmin", "roles/iam.workforcePoolViewer",
		"roles/resourcemanager.organizationAdmin", "roles/resourcemanager.organizationViewer",
		"roles/resourcemanager.folderAdmin", "roles/resourcemanager.folderCreator", "roles/resourcemanager.folderEditor",
		"roles/resourcemanager.folderViewer", "roles/resourcemanager.folderMover", "roles/resourcemanager.projectMover",
	}
	for _, name := range required {
		role, ok := LookupRole(name)
		if !ok {
			t.Fatalf("role %s missing", name)
		}
		for _, permission := range role.Permissions {
			if !slices.Contains(allPermissions, permission) {
				t.Errorf("%s holds unknown permission %s", name, permission)
			}
		}
	}
	viewer, _ := LookupRole("roles/viewer")
	for _, permission := range viewer.Permissions {
		if !isRead(permission) {
			t.Errorf("viewer holds write permission %s", permission)
		}
	}
	if !slices.IsSortedFunc(Roles(), func(a, b Role) int { return strings.Compare(a.Name, b.Name) }) {
		t.Error("catalogue is not sorted by name")
	}
}

func TestComputeNetworkingRoles(t *testing.T) {
	holds := func(roleName, permission string) bool {
		role, _ := LookupRole(roleName)
		return slices.Contains(role.Permissions, permission)
	}
	writes := []string{
		PermNetworksCreate, PermNetworksDelete, PermNetworksUpdatePolicy, PermSubnetworksCreate, PermSubnetworksDelete,
		PermFirewallsCreate, PermFirewallsUpdate, PermFirewallsDelete, PermRoutersCreate, PermRoutersUpdate, PermRoutersDelete,
	}
	reads := slices.Concat(computeLocationRead, computeNetworkRead)
	firewallWrites := []string{PermFirewallsCreate, PermFirewallsUpdate, PermFirewallsDelete}

	for _, permission := range slices.Concat(reads, writes) {
		for _, role := range []string{"roles/owner", "roles/editor"} {
			if !holds(role, permission) {
				t.Errorf("%s lacks %s", role, permission)
			}
		}
	}
	for _, permission := range reads {
		for _, role := range []string{"roles/viewer", "roles/compute.networkViewer", "roles/compute.networkAdmin"} {
			if !holds(role, permission) {
				t.Errorf("%s lacks %s", role, permission)
			}
		}
	}
	for _, permission := range writes {
		isFirewallWrite := slices.Contains(firewallWrites, permission)
		if holds("roles/compute.networkViewer", permission) {
			t.Errorf("networkViewer holds write permission %s", permission)
		}
		if holds("roles/compute.networkAdmin", permission) == isFirewallWrite {
			t.Errorf("networkAdmin: unexpected grant state of %s", permission)
		}
		wantSecurity := isFirewallWrite || permission == PermNetworksUpdatePolicy
		if holds("roles/compute.securityAdmin", permission) != wantSecurity {
			t.Errorf("securityAdmin: unexpected grant state of %s", permission)
		}
	}
	for _, permission := range []string{PermSubnetworksGet, PermRoutersGet} {
		if holds("roles/compute.securityAdmin", permission) {
			t.Errorf("securityAdmin holds %s", permission)
		}
	}
}

func TestPolicyValidate(t *testing.T) {
	valid := Policy{Bindings: []Binding{
		{Role: "roles/viewer", Members: []string{ServiceAccountMember(alice), "user:someone@example.com", "group:team@example.com", "allUsers"}},
	}}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
	tooMany := make([]string, maxPolicyMembers+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("user:u%d@example.com", i)
	}
	invalid := map[string]Policy{
		"unknown role": {Bindings: []Binding{{Role: "roles/compute.admin", Members: []string{ServiceAccountMember(alice)}}}},
		"condition":    {Bindings: []Binding{{Role: "roles/viewer", Members: []string{ServiceAccountMember(alice)}, HasCondition: true}}},
		"bad member":   {Bindings: []Binding{{Role: "roles/viewer", Members: []string{"alice"}}}},
		"empty member": {Bindings: []Binding{{Role: "roles/viewer", Members: []string{"user:"}}}},
		"too large":    {Bindings: []Binding{{Role: "roles/viewer", Members: tooMany}}},
	}
	for name, policy := range invalid {
		if err := policy.Validate(); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%s: got %v, want INVALID_ARGUMENT", name, err)
		}
	}
}

var (
	aliceID = Identity{Email: alice, UniqueID: "100000000000000000001"}
	bobID   = Identity{Email: bob, UniqueID: "100000000000000000002"}
)

func TestAllowed(t *testing.T) {
	projectA := Grant(aliceID, "roles/viewer")
	projectA.Bindings[0].Members = append(projectA.Bindings[0].Members, "user:"+bob, "allAuthenticatedUsers")
	admin := Grant(bobID, "roles/owner")

	if !Allowed(aliceID, PermServiceAccountsGet, projectA) {
		t.Error("viewer cannot read")
	}
	if Allowed(aliceID, PermServiceAccountsCreate, projectA) {
		t.Error("viewer can create")
	}
	if Allowed(bobID, PermServiceAccountsGet, projectA) {
		t.Error("a user: or allAuthenticatedUsers member matched a service account")
	}
	if !Allowed(bobID, PermServiceAccountsCreate, projectA, admin) {
		t.Error("platform administrator policy not honoured")
	}
	if Allowed(aliceID, PermServiceAccountsGet, Policy{}) {
		t.Error("binding of one project granted access with another project's policy")
	}
	if Allowed(bobID, PermProjectsCreate, admin) {
		t.Error("owner can create projects without the project creator role")
	}
}

func TestAllowedIsBoundToTheAccountIncarnation(t *testing.T) {
	policy := Grant(aliceID, "roles/owner")
	recreated := Identity{Email: alice, UniqueID: "100000000000000000099"}
	if Allowed(recreated, PermServiceAccountsGet, policy) {
		t.Error("an account created again under the same email inherited the bindings of the deleted one")
	}
	if Allowed(Identity{Email: alice}, PermServiceAccountsGet, policy) {
		t.Error("a caller without unique id matched")
	}
	unpinned := Policy{Bindings: policy.Bindings}
	if Allowed(aliceID, PermServiceAccountsGet, unpinned) {
		t.Error("a member with no recorded account matched")
	}
	emptyPin := Policy{Bindings: policy.Bindings, MemberIDs: map[string]string{ServiceAccountMember(alice): ""}}
	if Allowed(Identity{Email: alice}, PermServiceAccountsGet, emptyPin) {
		t.Error("an empty recorded id matched a caller without unique id")
	}
}

func TestGranted(t *testing.T) {
	policy := Grant(aliceID, "roles/viewer")
	got := Granted(aliceID, []string{PermServiceAccountsGet, PermServiceAccountsCreate}, policy)
	if !slices.Equal(got, []string{PermServiceAccountsGet}) {
		t.Errorf("got %v", got)
	}
	if got := Granted(bobID, []string{PermServiceAccountsGet}, policy); got == nil || len(got) != 0 {
		t.Errorf("want an empty, non-nil list, got %v", got)
	}
}

func TestHierarchyRoles(t *testing.T) {
	exact := map[string][]string{
		"roles/resourcemanager.organizationAdmin":  slices.Concat(organizationPermissions, folderPermissions, projectPolicyAccess),
		"roles/resourcemanager.organizationViewer": {PermOrganizationsGet},
		"roles/resourcemanager.folderAdmin":        slices.Concat(folderPermissions, projectPolicyAccess, []string{PermProjectsMove, PermOrganizationsGet}),
		"roles/resourcemanager.folderCreator":      {PermFoldersCreate, PermFoldersGet, PermFoldersList},
		"roles/resourcemanager.folderEditor":       {PermFoldersGet, PermFoldersList, PermFoldersUpdate, PermFoldersGetIAMPolicy},
		"roles/resourcemanager.folderViewer":       {PermFoldersGet, PermFoldersList},
		"roles/resourcemanager.folderMover":        {PermFoldersMove, PermFoldersGet, PermFoldersList},
		"roles/resourcemanager.projectMover":       {PermProjectsGet, PermProjectsUpdate, PermProjectsMove, PermFoldersGet, PermFoldersList},
		"roles/resourcemanager.projectCreator":     {PermProjectsCreate},
	}
	for name, want := range exact {
		role, _ := LookupRole(name)
		if !slices.Equal(slices.Sorted(slices.Values(role.Permissions)), slices.Sorted(slices.Values(want))) {
			t.Errorf("%s holds %v, want %v", name, role.Permissions, want)
		}
	}
	holds := func(roleName, permission string) bool {
		role, _ := LookupRole(roleName)
		return slices.Contains(role.Permissions, permission)
	}
	for _, permission := range slices.Concat(organizationPermissions, folderPermissions, []string{PermProjectsMove}) {
		if !holds("roles/owner", permission) {
			t.Errorf("owner lacks %s", permission)
		}
		if holds("roles/viewer", permission) != isRead(permission) {
			t.Errorf("viewer: unexpected grant state of %s", permission)
		}
		wantEditor := isRead(permission) || permission == PermFoldersUpdate
		if holds("roles/editor", permission) != wantEditor {
			t.Errorf("editor: unexpected grant state of %s", permission)
		}
	}
	if holds("roles/owner", PermProjectsCreate) || holds("roles/editor", PermProjectsCreate) {
		t.Error("owner or editor holds resourcemanager.projects.create")
	}
}

func TestComputeStorageRole(t *testing.T) {
	holds := func(roleName, permission string) bool {
		role, _ := LookupRole(roleName)
		return slices.Contains(role.Permissions, permission)
	}
	all := slices.Concat(computeDisks, computeCatalogRead, []string{PermImagesUseReadOnly})
	for _, permission := range all {
		for _, role := range []string{"roles/owner", "roles/editor", "roles/compute.storageAdmin"} {
			if !holds(role, permission) {
				t.Errorf("%s lacks %s", role, permission)
			}
		}
		if holds("roles/viewer", permission) != isRead(permission) {
			t.Errorf("viewer: unexpected grant state of %s", permission)
		}
	}
	storageAdmin, _ := LookupRole("roles/compute.storageAdmin")
	want := slices.Concat(computeLocationRead, all, []string{PermProjectsGet})
	if len(storageAdmin.Permissions) != len(want) {
		t.Errorf("storageAdmin holds %d permissions, want %d", len(storageAdmin.Permissions), len(want))
	}
	for _, permission := range []string{PermNetworksCreate, PermNetworksGet, PermFirewallsList} {
		if holds("roles/compute.storageAdmin", permission) {
			t.Errorf("storageAdmin holds %s", permission)
		}
	}
}

func TestComputeInstanceRoles(t *testing.T) {
	holds := func(roleName, permission string) bool {
		role, _ := LookupRole(roleName)
		return slices.Contains(role.Permissions, permission)
	}
	sameSet := func(roleName string, want []string) {
		t.Helper()
		role, _ := LookupRole(roleName)
		got := slices.Clone(role.Permissions)
		want = slices.Clone(want)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s holds %v, want %v", roleName, got, want)
		}
	}
	networkRead := []string{PermNetworksGet, PermNetworksList, PermSubnetworksGet, PermSubnetworksList}
	sameSet("roles/compute.instanceAdmin.v1", slices.Concat(computeLocationRead, computeCatalogRead, computeDisks, computeInstances,
		networkRead, computeAddressUse, []string{PermProjectsGet, PermComputeProjectsGet, PermImagesUseReadOnly, PermSubnetworksUse}))
	sameSet("roles/compute.networkUser", slices.Concat(networkRead, computeAddressUse, []string{PermProjectsGet, PermSubnetworksUse}))
	if holds("roles/compute.instanceAdmin.v1", PermAddressesCreate) || holds("roles/compute.networkUser", PermAddressesCreate) {
		t.Error("only network administrators reserve addresses")
	}

	addresses := []string{
		PermAddressesCreate, PermAddressesGet, PermAddressesList, PermAddressesDelete, PermAddressesSetLabels, PermAddressesUse,
		PermSubnetworksUseExternalIP,
	}
	for _, permission := range addresses {
		if !holds("roles/compute.networkAdmin", permission) {
			t.Errorf("networkAdmin lacks %s", permission)
		}
		if holds("roles/compute.networkViewer", permission) != isRead(permission) {
			t.Errorf("networkViewer: unexpected grant state of %s", permission)
		}
	}
	for _, permission := range slices.Concat(computeInstances, addresses, []string{PermSubnetworksUse}) {
		for _, role := range []string{"roles/owner", "roles/editor"} {
			if !holds(role, permission) {
				t.Errorf("%s lacks %s", role, permission)
			}
		}
		if holds("roles/viewer", permission) != isRead(permission) {
			t.Errorf("viewer: unexpected grant state of %s", permission)
		}
	}
	if !holds("roles/viewer", PermInstancesGetSerialPortOutput) || holds("roles/viewer", PermInstancesStop) {
		t.Error("the viewer reads the serial console and stops nothing")
	}
	if !holds("roles/compute.networkAdmin", PermSubnetworksUse) {
		t.Error("networkAdmin lacks the use of subnetworks")
	}
	for _, permission := range []string{PermFirewallsCreate, PermNetworksCreate, PermSubnetworksCreate} {
		if holds("roles/compute.instanceAdmin.v1", permission) {
			t.Errorf("instanceAdmin holds %s", permission)
		}
	}
}

func TestWorkforcePoolRoles(t *testing.T) {
	sameSet := func(roleName string, want []string) {
		t.Helper()
		role, _ := LookupRole(roleName)
		got := slices.Sorted(slices.Values(role.Permissions))
		want = slices.Sorted(slices.Values(want))
		if !slices.Equal(got, want) {
			t.Errorf("%s holds %v, want %v", roleName, got, want)
		}
	}
	reads := []string{PermWorkforcePoolsGet, PermWorkforcePoolsList, PermWorkforcePoolProvidersGet, PermWorkforcePoolProvidersList}
	writes := []string{
		PermWorkforcePoolsCreate, PermWorkforcePoolsUpdate, PermWorkforcePoolsDelete,
		PermWorkforcePoolProvidersCreate, PermWorkforcePoolProvidersUpdate, PermWorkforcePoolProvidersDelete,
	}
	sameSet("roles/iam.workforcePoolAdmin", slices.Concat(reads, writes))
	sameSet("roles/iam.workforcePoolViewer", reads)

	holds := func(roleName, permission string) bool {
		role, _ := LookupRole(roleName)
		return slices.Contains(role.Permissions, permission)
	}
	for _, permission := range slices.Concat(reads, writes) {
		if !holds("roles/owner", permission) {
			t.Errorf("the owner, which the platform administrator is, lacks %s", permission)
		}
		if holds("roles/viewer", permission) != isRead(permission) || holds("roles/editor", permission) != isRead(permission) {
			t.Errorf("viewer or editor: unexpected grant state of %s", permission)
		}
	}
}

func TestCloudSQLRoles(t *testing.T) {
	var all []string
	for _, permission := range allPermissions {
		if strings.HasPrefix(permission, "cloudsql.") {
			all = append(all, permission)
		}
	}
	if len(all) != 22 {
		t.Fatalf("the catalogue holds %d cloudsql permissions, want 22", len(all))
	}
	sameSet := func(roleName string, want []string) {
		t.Helper()
		role, ok := LookupRole(roleName)
		if !ok {
			t.Fatalf("role %s missing", roleName)
		}
		got := slices.Clone(role.Permissions)
		want = slices.Clone(want)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s holds %v, want %v", roleName, got, want)
		}
	}
	notDeleteOrUsers := slices.DeleteFunc(slices.Clone(all), func(p string) bool {
		return p == PermSQLInstancesDelete || strings.HasPrefix(p, "cloudsql.users.")
	})
	readOnly := slices.DeleteFunc(slices.Clone(all), func(p string) bool {
		return !isRead(p) || strings.HasPrefix(p, "cloudsql.users.")
	})
	sameSet("roles/cloudsql.admin", all)
	sameSet("roles/cloudsql.editor", notDeleteOrUsers)
	sameSet("roles/cloudsql.viewer", readOnly)
	sameSet("roles/cloudsql.client", []string{PermSQLInstancesGet, PermSQLInstancesConnect})

	holds := func(roleName, permission string) bool {
		role, _ := LookupRole(roleName)
		return slices.Contains(role.Permissions, permission)
	}
	for _, permission := range all {
		for _, role := range []string{"roles/owner", "roles/editor"} {
			if !holds(role, permission) {
				t.Errorf("%s lacks %s", role, permission)
			}
		}
		if holds("roles/viewer", permission) != isRead(permission) {
			t.Errorf("viewer: unexpected grant state of %s", permission)
		}
	}
}
