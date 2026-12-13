package wiring_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify/oidctest"
)

// TestDeclaredPoolReplacesAnAPIPool declares a pool whose id a pool created through the API
// holds, with a provider of the same id whose inline keys are another issuer's: the declared
// pool is a new pool, so neither the former providers, nor the tokens obtained through them, nor
// the bindings granted to the former pool benefit it. A member bound anew in two policy updates
// matches the declared pool; one update that removes and adds it back keeps the former pin.
func TestDeclaredPoolReplacesAnAPIPool(t *testing.T) {
	p := startPlatform(t)
	admin := p.token(p.adminKey())
	foreign, declaredIssuer := oidctest.New(t), oidctest.New(t)

	p.want("create the pool through the API", p.call(admin, http.MethodPost, workforcePoolsAPI+"?workforcePoolId=people",
		map[string]any{"parent": "organizations/0"}), http.StatusOK, "")
	for _, providerID := range []string{"corp-idp", "partner-idp"} {
		provider := map[string]any{
			"attributeMapping": map[string]string{"google.subject": "assertion.sub", "google.groups": "assertion.groups"},
			"oidc":             map[string]any{"issuerUri": foreign.URL(), "clientId": consoleClientID, "jwksJson": foreign.JWKS(t)},
		}
		p.want("create "+providerID+" through the API", p.call(admin, http.MethodPost,
			workforcePoolsAPI+"/people/providers?workforcePoolProviderId="+providerID, provider), http.StatusOK, "")
	}
	pools := &store.WorkforcePools{Client: p.env.Client}
	apiPool, err := pools.Get(ctx, "people")
	if err != nil {
		t.Fatal(err)
	}

	p.createProject(admin, "legacy-project")
	admins := iam.WorkforceGroupMember("people", "admins")
	project := crmAPI + "/projects/legacy-project"
	policy := p.call(admin, http.MethodPost, project+":getIamPolicy", nil)
	bindings, _ := policy.body["bindings"].([]any)
	withAdmins := append(slices.Clone(bindings), map[string]any{"role": "roles/viewer", "members": []string{admins}})
	policy.body["bindings"] = withAdmins
	p.want("bind the group of the API pool", p.call(admin, http.MethodPost, project+":setIamPolicy", map[string]any{"policy": policy.body}),
		http.StatusOK, "")
	formerToken := consoleToken(t, p, idTokenFor(t, foreign, "alice", "admins"))
	p.want("the group of the API pool reads the project", p.call(formerToken, http.MethodGet, project, nil), http.StatusOK, "")

	p.config.Federation = iam.Federation{OrganizationID: "0", Pools: []iam.DeclaredWorkforcePool{declaredPeople(t, declaredIssuer, consoleClientID)}}
	p.bootstrap()

	declared, err := pools.Get(ctx, "people")
	if err != nil || !declared.Declared || declared.UID == apiPool.UID {
		t.Fatalf("the declared pool must be a new pool: %+v, %v (API pool UID %s)", declared, err, apiPool.UID)
	}
	p.want("a provider of the API pool", p.call(admin, http.MethodGet, workforcePoolsAPI+"/people/providers/partner-idp", nil),
		http.StatusNotFound, "NOT_FOUND")
	p.want("a token obtained through the API pool", p.call(formerToken, http.MethodGet, project, nil), http.StatusUnauthorized, "UNAUTHENTICATED")
	status, body := consoleExchange(t, p, idTokenFor(t, foreign, "alice", "admins"))
	refusedAsTheConsoleSeesIt(t, "an ID token signed with the keys of the API pool's provider", status, body)

	alice := consoleToken(t, p, idTokenFor(t, declaredIssuer, "alice", "admins"))
	p.want("the group of the declared pool, through a binding of the API pool", p.call(alice, http.MethodGet, project, nil),
		http.StatusForbidden, "PERMISSION_DENIED")

	// Removing the member and adding it back in one update keeps the pin to the former pool.
	policy = p.call(admin, http.MethodPost, project+":getIamPolicy", nil)
	p.want("remove and add back the group in one update", p.call(admin, http.MethodPost, project+":setIamPolicy",
		map[string]any{"policy": policy.body}), http.StatusOK, "")
	p.want("after one update", p.call(alice, http.MethodGet, project, nil), http.StatusForbidden, "PERMISSION_DENIED")

	// Two updates: the first drops the member and its pin, the second pins it to the declared pool.
	policy = p.call(admin, http.MethodPost, project+":getIamPolicy", nil)
	policy.body["bindings"] = bindings
	p.want("remove the group", p.call(admin, http.MethodPost, project+":setIamPolicy", map[string]any{"policy": policy.body}), http.StatusOK, "")
	policy = p.call(admin, http.MethodPost, project+":getIamPolicy", nil)
	policy.body["bindings"] = withAdmins
	p.want("add the group back", p.call(admin, http.MethodPost, project+":setIamPolicy", map[string]any{"policy": policy.body}), http.StatusOK, "")
	p.want("after two updates", p.call(alice, http.MethodGet, project, nil), http.StatusOK, "")
}
