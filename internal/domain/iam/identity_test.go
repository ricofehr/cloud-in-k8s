package iam

import (
	"slices"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const (
	poolPrefix = "iam.googleapis.com/locations/global/workforcePools/"
	peopleUID  = "8f1c2a4e-0000-4000-8000-000000000001"
)

var aliceOfPeople = Identity{
	Kind: WorkforceIdentity, UniqueID: peopleUID, Pool: "people", Subject: "alice",
	Groups: []string{"admins", "dev"}, Attributes: map[string]string{"team": "core", "country": "fr"},
}

func TestIdentityMembers(t *testing.T) {
	cases := []struct {
		name       string
		identity   Identity
		wantMember string
		want       []string
	}{
		{
			name:       "service account",
			identity:   Identity{Email: alice, UniqueID: "100000000000000000001"},
			wantMember: "serviceAccount:" + alice,
			want:       []string{"serviceAccount:" + alice},
		},
		{
			name:       "federated person",
			identity:   aliceOfPeople,
			wantMember: "principal://" + poolPrefix + "people/subject/alice",
			want: []string{
				"principal://" + poolPrefix + "people/subject/alice",
				"principalSet://" + poolPrefix + "people/group/admins",
				"principalSet://" + poolPrefix + "people/group/dev",
				"principalSet://" + poolPrefix + "people/attribute.country/fr",
				"principalSet://" + poolPrefix + "people/attribute.team/core",
				"principalSet://" + poolPrefix + "people/*",
			},
		},
		{
			name:       "federated person without groups or attributes",
			identity:   Identity{Kind: WorkforceIdentity, UniqueID: peopleUID, Pool: "people", Subject: "bob"},
			wantMember: "principal://" + poolPrefix + "people/subject/bob",
			want:       []string{"principal://" + poolPrefix + "people/subject/bob", "principalSet://" + poolPrefix + "people/*"},
		},
	}
	for _, tc := range cases {
		if got := tc.identity.Member(); got != tc.wantMember {
			t.Errorf("%s: member %q, want %q", tc.name, got, tc.wantMember)
		}
		if got := tc.identity.Members(); !slices.Equal(got, tc.want) {
			t.Errorf("%s: members %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestWorkforceMemberGrammar(t *testing.T) {
	valid := map[string]string{
		"principal://" + poolPrefix + "people/subject/alice":                                    "people",
		"principal://" + poolPrefix + "people/subject/alice@example.com":                        "people",
		"principal://" + poolPrefix + "people/subject/" + strings.Repeat("s", MaxSubjectLength): "people",
		"principalSet://" + poolPrefix + "people/group/admins":                                  "people",
		"principalSet://" + poolPrefix + "people/attribute.team/core":                           "people",
		"principalSet://" + poolPrefix + "people/attribute.cost_center/42":                      "people",
		"principalSet://" + poolPrefix + "people/*":                                             "people",
		"principalSet://" + poolPrefix + "partners-2026/*":                                      "partners-2026",
	}
	for member, wantPool := range valid {
		if pool, ok := WorkforcePoolOfMember(member); !ok || pool != wantPool {
			t.Errorf("%q: got pool %q, %v; want %q", member, pool, ok, wantPool)
		}
		if !validMember(member) {
			t.Errorf("%q refused as a policy member", member)
		}
	}
	malformed := []string{
		"principal://" + poolPrefix + "people/subject/",
		"principal://" + poolPrefix + "people/subject/" + strings.Repeat("s", MaxSubjectLength+1),
		"principal://" + poolPrefix + "people/subject/al\nice",
		"principal://" + poolPrefix + "people/group/admins",
		"principal://" + poolPrefix + "people/*",
		"principal://" + poolPrefix + "people",
		"principal://" + poolPrefix + "Bad_Pool/subject/alice",
		"principal://" + poolPrefix + "short/subject/alice",
		"principal://" + poolPrefix + "gcp-people/subject/alice",
		"principal://iam.googleapis.com/locations/europe/workforcePools/people/subject/alice",
		"principal://iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/people/subject/alice",
		"principalSet://" + poolPrefix + "people/subject/alice",
		"principalSet://" + poolPrefix + "people/group/",
		"principalSet://" + poolPrefix + "people/attribute.team",
		"principalSet://" + poolPrefix + "people/attribute.team/",
		"principalSet://" + poolPrefix + "people/attribute.Team/core",
		"principalSet://" + poolPrefix + "people/attribute./core",
		"principalSet://" + poolPrefix + "people/**",
		"principalSet://" + poolPrefix + "people/",
		"principalSet://" + poolPrefix + "people",
		"principalSet://" + poolPrefix + "/*",
		"principalSet://iam.googleapis.com/locations/global/workforcePools/people/*/extra",
		"principal:" + poolPrefix + "people/subject/alice",
	}
	for _, member := range malformed {
		if pool, ok := WorkforcePoolOfMember(member); ok {
			t.Errorf("%q parsed as a workforce member of %q", member, pool)
		}
		policy := Policy{Bindings: []Binding{{Role: "roles/viewer", Members: []string{member}}}}
		if err := policy.Validate(); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%q: got %v, want INVALID_ARGUMENT", member, err)
		}
	}
	pool, subject, ok := ParseWorkforceSubjectMember(aliceOfPeople.Member())
	if !ok || pool != "people" || subject != "alice" {
		t.Errorf("subject member round trip: %q %q %v", pool, subject, ok)
	}
}

func TestAllowedForFederatedPeople(t *testing.T) {
	bind := func(member, pinnedTo string) Policy {
		return Policy{
			Bindings:  []Binding{{Role: "roles/viewer", Members: []string{member}}},
			MemberIDs: map[string]string{member: pinnedTo},
		}
	}
	bobOfPeople := Identity{Kind: WorkforceIdentity, UniqueID: peopleUID, Pool: "people", Subject: "bob"}
	aliceOfPartners := Identity{Kind: WorkforceIdentity, UniqueID: "8f1c2a4e-0000-4000-8000-000000000002", Pool: "partners", Subject: "alice",
		Groups: []string{"admins"}, Attributes: map[string]string{"team": "core"}}
	aliceOfRecreatedPeople := aliceOfPeople
	aliceOfRecreatedPeople.UniqueID = "8f1c2a4e-0000-4000-8000-000000000099"

	cases := []struct {
		name   string
		policy Policy
		caller Identity
		want   bool
	}{
		{"subject binding", bind(WorkforceSubjectMember("people", "alice"), peopleUID), aliceOfPeople, true},
		{"subject binding, another person", bind(WorkforceSubjectMember("people", "alice"), peopleUID), bobOfPeople, false},
		{"subject binding, same subject in another pool", bind(WorkforceSubjectMember("people", "alice"), peopleUID), aliceOfPartners, false},
		{"group binding", bind(WorkforceGroupMember("people", "admins"), peopleUID), aliceOfPeople, true},
		{"group binding, not in the group", bind(WorkforceGroupMember("people", "admins"), peopleUID), bobOfPeople, false},
		{"group binding, same group in another pool", bind(WorkforceGroupMember("people", "admins"), peopleUID), aliceOfPartners, false},
		{"attribute binding", bind(WorkforceAttributeMember("people", "team", "core"), peopleUID), aliceOfPeople, true},
		{"attribute binding, another value", bind(WorkforceAttributeMember("people", "team", "edge"), peopleUID), aliceOfPeople, false},
		{"attribute binding, another pool", bind(WorkforceAttributeMember("people", "team", "core"), peopleUID), aliceOfPartners, false},
		{"whole pool binding", bind(WorkforcePoolMember("people"), peopleUID), bobOfPeople, true},
		{"whole pool binding, another pool", bind(WorkforcePoolMember("people"), peopleUID), aliceOfPartners, false},
		{"pool created again", bind(WorkforceGroupMember("people", "admins"), peopleUID), aliceOfRecreatedPeople, false},
		{"member never pinned", Policy{Bindings: bind(WorkforcePoolMember("people"), peopleUID).Bindings}, aliceOfPeople, false},
		{"service account binding", Grant(Identity{Email: alice, UniqueID: peopleUID}, "roles/viewer"), aliceOfPeople, false},
		{"user: member", bind("user:alice", peopleUID), aliceOfPeople, false},
		{"allAuthenticatedUsers", bind(allAuthenticatedUsers, peopleUID), aliceOfPeople, false},
		{"federated binding for a service account", bind(WorkforcePoolMember("people"), aliceID.UniqueID), aliceID, false},
	}
	for _, tc := range cases {
		if got := Allowed(tc.caller, PermServiceAccountsGet, tc.policy); got != tc.want {
			t.Errorf("%s: allowed=%v, want %v", tc.name, got, tc.want)
		}
	}
	if Allowed(aliceOfPeople, PermServiceAccountsCreate, bind(WorkforcePoolMember("people"), peopleUID)) {
		t.Error("a viewer binding granted a write permission")
	}
	granted := Granted(aliceOfPeople, []string{PermServiceAccountsCreate, PermServiceAccountsGet}, bind(WorkforceGroupMember("people", "dev"), peopleUID))
	if !slices.Equal(granted, []string{PermServiceAccountsGet}) {
		t.Errorf("granted %v", granted)
	}
}

func TestGrantAndAsMember(t *testing.T) {
	policy := Grant(aliceOfPeople, "roles/owner")
	member := aliceOfPeople.Member()
	if policy.MemberIDs[member] != peopleUID || !slices.Equal(policy.Bindings[0].Members, []string{member}) {
		t.Errorf("grant to a federated person: %+v", policy)
	}
	if !Allowed(aliceOfPeople, PermServiceAccountsCreate, policy) {
		t.Error("a federated person was not granted its own binding")
	}
	cases := map[string]string{
		alice:                     "serviceAccount:" + alice,
		"serviceAccount:" + alice: "serviceAccount:" + alice,
		aliceOfPeople.Member():    aliceOfPeople.Member(),
	}
	for stored, want := range cases {
		if got := AsMember(stored); got != want {
			t.Errorf("AsMember(%q) = %q, want %q", stored, got, want)
		}
	}
}
