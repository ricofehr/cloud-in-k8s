package iam

import (
	"strings"
	"testing"
	"time"
)

const declaredConfig = `{"federation":{
  "workforcePools":[{"id":"people","displayName":"People","sessionDuration":"7200s","providers":[
    {"id":"corp-idp","issuerUri":"https://idp.example.com/realms/cloud","clientId":"cloud-portal",
     "attributeMapping":{"google.subject":"assertion.sub","google.groups":"assertion.groups"}}]}],
  "administrators":["principalSet://iam.googleapis.com/locations/global/workforcePools/people/group/admins"]}}`

func TestParseDeclaredFederation(t *testing.T) {
	federation, err := ParseFederation([]byte(declaredConfig))
	if err != nil {
		t.Fatal(err)
	}
	if len(federation.Pools) != 1 || len(federation.Pools[0].Providers) != 1 || len(federation.Administrators) != 1 {
		t.Fatalf("declared: %+v", federation)
	}
	pool, provider := federation.Pools[0].Pool, federation.Pools[0].Providers[0]
	if pool.ID != "people" || pool.DisplayName != "People" || pool.SessionDuration != 2*time.Hour || !pool.Declared {
		t.Errorf("pool: %+v", pool)
	}
	if provider.Pool != "people" || provider.ID != "corp-idp" || provider.ClientID != "cloud-portal" || !provider.Declared ||
		provider.AttributeMapping[MappingGroups] != "assertion.groups" {
		t.Errorf("provider: %+v", provider)
	}
}

// TestParseFederationRefusesInvalidDeclarations applies to the binary the rules the chart applies
// at render time, naming the pool, the provider and the field, or the member.
func TestParseFederationRefusesInvalidDeclarations(t *testing.T) {
	provider := `{"id":"corp-idp","issuerUri":"https://idp.example.com","clientId":"c","attributeMapping":{"google.subject":"assertion.sub"}}`
	pool := func(id, providers string) string {
		return `{"id":"` + id + `","providers":[` + providers + `]}`
	}
	config := func(pools, administrators string) string {
		return `{"federation":{"workforcePools":[` + pools + `],"administrators":[` + administrators + `]}}`
	}
	for name, tc := range map[string]struct{ raw, want string }{
		"provider without issuer": {config(pool("people",
			`{"id":"corp-idp","clientId":"c","attributeMapping":{"google.subject":"assertion.sub"}}`), ""),
			`pool "people": provider "corp-idp": oidc.issuerUri`},
		"mapping without subject": {config(pool("people",
			`{"id":"corp-idp","issuerUri":"https://idp.example.com","clientId":"c","attributeMapping":{"google.groups":"assertion.groups"}}`), ""),
			`pool "people": provider "corp-idp": attributeMapping must map google.subject`},
		"plain HTTP issuer": {config(pool("people",
			`{"id":"corp-idp","issuerUri":"http://idp.example.com","clientId":"c","attributeMapping":{"google.subject":"assertion.sub"}}`), ""),
			`provider "corp-idp": oidc.issuerUri "http://idp.example.com"`},
		"invalid pool id":        {config(pool("ppl", provider), ""), `pool "ppl": workforce pool id`},
		"invalid provider id":    {config(pool("people", strings.Replace(provider, "corp-idp", "x", 1)), ""), `provider "x": provider id`},
		"pool listed twice":      {config(pool("people", provider)+","+pool("people", provider), ""), `pool "people" is listed twice`},
		"provider listed twice":  {config(pool("people", provider+","+provider), ""), `provider "corp-idp" is listed twice`},
		"session duration":       {`{"federation":{"workforcePools":[{"id":"people","sessionDuration":"an hour"}]}}`, `pool "people": sessionDuration`},
		"session duration short": {`{"federation":{"workforcePools":[{"id":"people","sessionDuration":"60s"}]}}`, `pool "people": session duration`},
		"administrator of a pool not declared": {config(pool("people", provider),
			`"principal://iam.googleapis.com/locations/global/workforcePools/partners/subject/alice"`),
			`"principal://iam.googleapis.com/locations/global/workforcePools/partners/subject/alice" names workforce pool "partners"`},
		"administrator that is not federated": {config(pool("people", provider), `"user:alice@example.com"`),
			`"user:alice@example.com" is not a principal:// or principalSet:// workforce member`},
	} {
		_, err := ParseFederation([]byte(tc.raw))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error saying %s", name, err, tc.want)
		}
	}
}
