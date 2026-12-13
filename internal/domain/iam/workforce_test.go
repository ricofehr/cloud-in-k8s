package iam

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestWorkforcePoolNormalize(t *testing.T) {
	pool := WorkforcePool{ID: "people", Parent: "organizations/0"}
	if err := pool.Normalize(); err != nil || pool.SessionDuration != time.Hour {
		t.Fatalf("defaults: %+v, %v", pool, err)
	}
	valid := map[string]func(*WorkforcePool){
		"shortest id":              func(p *WorkforcePool) { p.ID = "abcdef" },
		"longest id":               func(p *WorkforcePool) { p.ID = "a" + strings.Repeat("b", 62) },
		"shortest session":         func(p *WorkforcePool) { p.SessionDuration = 15 * time.Minute },
		"longest session":          func(p *WorkforcePool) { p.SessionDuration = 12 * time.Hour },
		"longest display name":     func(p *WorkforcePool) { p.DisplayName = strings.Repeat("x", 32) },
		"long organization number": func(p *WorkforcePool) { p.Parent = "organizations/1234567890123" },
	}
	invalid := map[string]func(*WorkforcePool){
		"id too short":           func(p *WorkforcePool) { p.ID = "abcde" },
		"id too long":            func(p *WorkforcePool) { p.ID = "a" + strings.Repeat("b", 63) },
		"id with capitals":       func(p *WorkforcePool) { p.ID = "People" },
		"id starting with digit": func(p *WorkforcePool) { p.ID = "1people" },
		"id ending with hyphen":  func(p *WorkforcePool) { p.ID = "people-" },
		"reserved id prefix":     func(p *WorkforcePool) { p.ID = "gcp-people" },
		"no parent":              func(p *WorkforcePool) { p.Parent = "" },
		"project parent":         func(p *WorkforcePool) { p.Parent = "projects/demo-project" },
		"session too short":      func(p *WorkforcePool) { p.SessionDuration = 15*time.Minute - time.Second },
		"session too long":       func(p *WorkforcePool) { p.SessionDuration = 12*time.Hour + time.Second },
		"display name too long":  func(p *WorkforcePool) { p.DisplayName = strings.Repeat("x", 33) },
		"description too long":   func(p *WorkforcePool) { p.Description = strings.Repeat("x", 257) },
	}
	for name, change := range valid {
		candidate := WorkforcePool{ID: "people", Parent: "organizations/0"}
		change(&candidate)
		if err := candidate.Normalize(); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}
	for name, change := range invalid {
		candidate := WorkforcePool{ID: "people", Parent: "organizations/0"}
		change(&candidate)
		if err := candidate.Normalize(); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%s: got %v, want INVALID_ARGUMENT", name, err)
		}
	}
}

func validProvider() WorkforcePoolProvider {
	return WorkforcePoolProvider{
		Pool: "people", ID: "corp-idp", IssuerURI: "https://idp.example.com/realms/cloud", ClientID: "cloud-portal",
		AttributeMapping: map[string]string{MappingSubject: "assertion.sub"},
	}
}

func TestWorkforcePoolProviderNormalize(t *testing.T) {
	if provider := validProvider(); provider.Normalize() != nil {
		t.Fatalf("valid provider refused: %v", provider.Normalize())
	}
	manyAttributes := map[string]string{MappingSubject: "assertion.sub"}
	for i := range MaxAttributes + 1 {
		manyAttributes[fmt.Sprintf("attribute.a%d", i)] = "assertion.sub"
	}
	fiftyAttributes := map[string]string{MappingSubject: "assertion.sub"}
	for i := range MaxAttributes {
		fiftyAttributes[fmt.Sprintf("attribute.a%d", i)] = "assertion.sub"
	}
	valid := map[string]func(*WorkforcePoolProvider){
		"full mapping": func(p *WorkforcePoolProvider) {
			p.AttributeMapping = map[string]string{
				MappingSubject: "assertion.sub", MappingGroups: "assertion.groups", MappingDisplayName: "assertion.name",
				"attribute.team": "assertion.team", "attribute.cost_center": "assertion.cost_center",
			}
		},
		"fifty attributes": func(p *WorkforcePoolProvider) { p.AttributeMapping = fiftyAttributes },
		"inline keys":      func(p *WorkforcePoolProvider) { p.JWKS = `{"keys":[{"kty":"RSA","kid":"k1","n":"AQAB","e":"AQAB"}]}` },
		"web sign-in as gcloud sends it": func(p *WorkforcePoolProvider) {
			p.WebSSOResponseType, p.WebSSOAssertionClaimsBehavior = ResponseTypeIDToken, AssertionClaimsOnlyIDToken
		},
		"issuer with a port":       func(p *WorkforcePoolProvider) { p.IssuerURI = "https://idp.example.com:8443" },
		"shortest id":              func(p *WorkforcePoolProvider) { p.ID = "abcd" },
		"id starting with a digit": func(p *WorkforcePoolProvider) { p.ID = "1idp" },
	}
	invalid := map[string]struct {
		change  func(*WorkforcePoolProvider)
		message string
	}{
		"saml":                     {func(p *WorkforcePoolProvider) { p.IsSAML = true }, "saml"},
		"attribute condition":      {func(p *WorkforcePoolProvider) { p.HasAttributeCondition = true }, "attributeCondition"},
		"client secret":            {func(p *WorkforcePoolProvider) { p.HasClientSecret = true }, "oidc.clientSecret"},
		"id too short":             {func(p *WorkforcePoolProvider) { p.ID = "idp" }, "provider id"},
		"id ending with a hyphen":  {func(p *WorkforcePoolProvider) { p.ID = "corp-idp-" }, "provider id"},
		"id too long":              {func(p *WorkforcePoolProvider) { p.ID = "a" + strings.Repeat("b", 32) }, "provider id"},
		"reserved id prefix":       {func(p *WorkforcePoolProvider) { p.ID = "gcp-idp" }, "provider id"},
		"id with a dot":            {func(p *WorkforcePoolProvider) { p.ID = "my.idp" }, "provider id"},
		"invalid pool":             {func(p *WorkforcePoolProvider) { p.Pool = "Pool" }, "workforce pool id"},
		"http issuer":              {func(p *WorkforcePoolProvider) { p.IssuerURI = "http://idp.example.com" }, "oidc.issuerUri"},
		"issuer without host":      {func(p *WorkforcePoolProvider) { p.IssuerURI = "https:///realms" }, "oidc.issuerUri"},
		"issuer with credentials":  {func(p *WorkforcePoolProvider) { p.IssuerURI = "https://user:pass@idp.example.com" }, "oidc.issuerUri"},
		"issuer with a query":      {func(p *WorkforcePoolProvider) { p.IssuerURI = "https://idp.example.com/?x=1" }, "oidc.issuerUri"},
		"issuer with a fragment":   {func(p *WorkforcePoolProvider) { p.IssuerURI = "https://idp.example.com/#x" }, "oidc.issuerUri"},
		"no issuer":                {func(p *WorkforcePoolProvider) { p.IssuerURI = "" }, "oidc.issuerUri"},
		"no client id":             {func(p *WorkforcePoolProvider) { p.ClientID = "" }, "oidc.clientId"},
		"client id too long":       {func(p *WorkforcePoolProvider) { p.ClientID = strings.Repeat("c", 257) }, "oidc.clientId"},
		"keys that are not a set":  {func(p *WorkforcePoolProvider) { p.JWKS = `{"kty":"RSA"}` }, "oidc.jwksJson"},
		"keys that are not JSON":   {func(p *WorkforcePoolProvider) { p.JWKS = "-----BEGIN PUBLIC KEY-----" }, "oidc.jwksJson"},
		"empty key set":            {func(p *WorkforcePoolProvider) { p.JWKS = `{"keys":[]}` }, "oidc.jwksJson"},
		"unknown response type":    {func(p *WorkforcePoolProvider) { p.WebSSOResponseType = "TOKEN" }, "responseType"},
		"unknown claims behaviour": {func(p *WorkforcePoolProvider) { p.WebSSOAssertionClaimsBehavior = "ALL" }, "assertionClaimsBehavior"},
		"display name too long":    {func(p *WorkforcePoolProvider) { p.DisplayName = strings.Repeat("x", 33) }, "display name"},
		"mapping without subject": {func(p *WorkforcePoolProvider) {
			p.AttributeMapping = map[string]string{MappingGroups: "assertion.groups"}
		}, "google.subject"},
		"no mapping": {func(p *WorkforcePoolProvider) { p.AttributeMapping = nil }, "google.subject"},
		"CEL expression": {func(p *WorkforcePoolProvider) {
			p.AttributeMapping[MappingSubject] = `"x-" + assertion.sub`
		}, "assertion.<claim>"},
		"nested claim": {func(p *WorkforcePoolProvider) {
			p.AttributeMapping[MappingSubject] = "assertion.address.country"
		}, "assertion.<claim>"},
		"bracketed claim": {func(p *WorkforcePoolProvider) {
			p.AttributeMapping[MappingGroups] = "assertion['groups']"
		}, "assertion.<claim>"},
		"bare claim": {func(p *WorkforcePoolProvider) {
			p.AttributeMapping[MappingSubject] = "sub"
		}, "assertion.<claim>"},
		"unknown google key": {func(p *WorkforcePoolProvider) {
			p.AttributeMapping["google.posix_username"] = "assertion.sub"
		}, "google.posix_username"},
		"unknown key": {func(p *WorkforcePoolProvider) {
			p.AttributeMapping["groups"] = "assertion.groups"
		}, `"groups"`},
		"invalid attribute name": {func(p *WorkforcePoolProvider) {
			p.AttributeMapping["attribute.Team"] = "assertion.team"
		}, "attribute.Team"},
		"too many attributes": {func(p *WorkforcePoolProvider) { p.AttributeMapping = manyAttributes }, "at most 50 attributes"},
	}
	for name, change := range valid {
		candidate := validProvider()
		change(&candidate)
		if err := candidate.Normalize(); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}
	for name, tc := range invalid {
		candidate := validProvider()
		tc.change(&candidate)
		err := candidate.Normalize()
		if !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%s: got %v, want INVALID_ARGUMENT", name, err)
			continue
		}
		if !strings.Contains(apierror.From(err).Message, tc.message) {
			t.Errorf("%s: the message %q does not name %q", name, apierror.From(err).Message, tc.message)
		}
	}
}

func TestMappedClaim(t *testing.T) {
	for expression, want := range map[string]string{"assertion.sub": "sub", "assertion.preferred_username": "preferred_username"} {
		if claim, ok := MappedClaim(expression); !ok || claim != want {
			t.Errorf("%q: got %q, %v", expression, claim, ok)
		}
	}
	for _, expression := range []string{"", "assertion.", "assertion.a.b", "assertion.1st", "assertion.sub ", "google.subject"} {
		if claim, ok := MappedClaim(expression); ok {
			t.Errorf("%q selected claim %q", expression, claim)
		}
	}
}
