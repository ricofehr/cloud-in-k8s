package iam

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

var fullMapping = map[string]string{
	MappingSubject: "assertion.sub", MappingGroups: "assertion.groups", MappingDisplayName: "assertion.name",
	"attribute.department": "assertion.dept",
}

func manyGroups(count int) []any {
	groups := make([]any, count)
	for i := range groups {
		groups[i] = fmt.Sprintf("group-%d", i)
	}
	return groups
}

func TestMapClaims(t *testing.T) {
	mapped, err := MapClaims(fullMapping, map[string]any{
		"sub": "alice", "groups": []any{"admins", "dev"}, "name": "Alice", "dept": "research", "email": "alice@example.com",
	})
	if err != nil || mapped.Subject != "alice" || !slices.Equal(mapped.Groups, []string{"admins", "dev"}) ||
		mapped.DisplayName != "Alice" || len(mapped.Attributes) != 1 || mapped.Attributes["department"] != "research" {
		t.Fatalf("subject and groups: %+v, %v", mapped, err)
	}

	cases := map[string]struct {
		claims map[string]any
		check  func(MappedIdentity) bool
	}{
		"groups as a single string": {map[string]any{"sub": "alice", "groups": "admins"},
			func(m MappedIdentity) bool { return slices.Equal(m.Groups, []string{"admins"}) }},
		"no groups claim": {map[string]any{"sub": "alice"},
			func(m MappedIdentity) bool { return m.Groups == nil && m.Attributes == nil && m.DisplayName == "" }},
		"exactly the most groups": {map[string]any{"sub": "alice", "groups": manyGroups(MaxGroups)},
			func(m MappedIdentity) bool { return len(m.Groups) == MaxGroups }},
		"longest subject": {map[string]any{"sub": strings.Repeat("a", MaxSubjectLength)},
			func(m MappedIdentity) bool { return len(m.Subject) == MaxSubjectLength }},
		"null claims": {map[string]any{"sub": "alice", "groups": nil, "name": nil},
			func(m MappedIdentity) bool { return m.Groups == nil && m.DisplayName == "" }},
	}
	for name, tc := range cases {
		mapped, err := MapClaims(fullMapping, tc.claims)
		if err != nil || !tc.check(mapped) {
			t.Errorf("%s: %+v, %v", name, mapped, err)
		}
	}
}

func TestMapClaimsRefusals(t *testing.T) {
	refused := map[string]map[string]any{
		"no subject claim":            {"groups": []any{"admins"}},
		"empty subject":               {"sub": ""},
		"subject too long":            {"sub": strings.Repeat("a", MaxSubjectLength+1)},
		"subject that is a number":    {"sub": 42.0},
		"subject with a control char": {"sub": "ali\nce"},
		"too many groups":             {"sub": "alice", "groups": manyGroups(MaxGroups + 1)},
		"group that is not a string":  {"sub": "alice", "groups": []any{"admins", 7.0}},
		"empty group":                 {"sub": "alice", "groups": []any{""}},
		"groups that are an object":   {"sub": "alice", "groups": map[string]any{"admins": true}},
		"display name not a string":   {"sub": "alice", "name": []any{"Alice"}},
		"attribute not a string":      {"sub": "alice", "dept": true},
	}
	for name, claims := range refused {
		mapped, err := MapClaims(fullMapping, claims)
		if err == nil {
			t.Errorf("%s: accepted as %+v", name, mapped)
			continue
		}
		if value, isString := claims["sub"].(string); isString && len(value) > 8 && strings.Contains(err.Error(), value) {
			t.Errorf("%s: the error repeats the claim: %v", name, err)
		}
	}
}

func TestWorkforceProviderAudience(t *testing.T) {
	audience := WorkforceProviderAudience("people", "corp-idp")
	if audience != "//iam.googleapis.com/locations/global/workforcePools/people/providers/corp-idp" {
		t.Fatalf("audience %q", audience)
	}
	if pool, provider, ok := ParseWorkforceProviderAudience(audience); !ok || pool != "people" || provider != "corp-idp" {
		t.Errorf("parse: %q %q %v", pool, provider, ok)
	}
	for _, invalid := range []string{
		"", "people", "https://iam.googleapis.com/locations/global/workforcePools/people/providers/corp-idp",
		"//iam.googleapis.com/locations/global/workforcePools/people",
		"//iam.googleapis.com/locations/global/workforcePools/people/providers/",
		"//iam.googleapis.com/locations/global/workforcePools/Bad/providers/corp-idp",
		"//iam.googleapis.com/locations/global/workforcePools/people/providers/x",
		"//iam.googleapis.com/locations/global/workforcePools/people/providers/corp-idp/extra",
		"//iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/people/providers/corp-idp",
	} {
		if pool, provider, ok := ParseWorkforceProviderAudience(invalid); ok {
			t.Errorf("%q parsed as %q %q", invalid, pool, provider)
		}
	}
}

func TestParseFederation(t *testing.T) {
	defaults, err := ParseFederation([]byte(`{"regions":[]}`))
	if err != nil || defaults.OrganizationID != "0" || defaults.Organization() != "organizations/0" || len(defaults.AllowedIssuers) != 0 ||
		defaults.Stated {
		t.Fatalf("defaults: %+v, %v", defaults, err)
	}
	for name, raw := range map[string]string{"null section": `{"federation":null}`, "no section": `{"organization":{"id":"1"}}`} {
		if parsed, err := ParseFederation([]byte(raw)); err != nil || parsed.Stated {
			t.Errorf("%s: a configuration without the federation section must say it states none: %+v, %v", name, parsed, err)
		}
	}
	if empty, err := ParseFederation([]byte(`{"federation":{}}`)); err != nil || !empty.Stated || len(empty.Pools) != 0 {
		t.Errorf("an empty federation section states that nothing is declared: %+v, %v", empty, err)
	}
	stated, err := ParseFederation([]byte(`{"organization":{"id":"123456789"},"federation":{"allowedIssuers":["https://idp.example.com/realms/cloud"]}}`))
	if err != nil || stated.Organization() != "organizations/123456789" ||
		!stated.IssuerAllowed("https://idp.example.com/realms/cloud") || stated.IssuerAllowed("https://idp.example.com/realms/cloud/") ||
		stated.IssuerAllowed("https://idp.example.com") {
		t.Errorf("stated: %+v, %v", stated, err)
	}
	for name, raw := range map[string]string{
		"not JSON":            `{`,
		"organization letter": `{"organization":{"id":"org"}}`,
		"organization long":   `{"organization":{"id":"12345678901234567890"}}`,
		"plain HTTP issuer":   `{"federation":{"allowedIssuers":["http://idp.example.com"]}}`,
		"issuer with query":   `{"federation":{"allowedIssuers":["https://idp.example.com/?realm=cloud"]}}`,
	} {
		if _, err := ParseFederation([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
