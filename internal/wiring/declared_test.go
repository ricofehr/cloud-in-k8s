package wiring_test

import (
	"net/http"
	"os/exec"
	"testing"
	"time"

	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify/oidctest"
	"github.com/ricofehr/cloud-in-k8s/internal/wiring"
)

const bootstrapUser = "system:serviceaccount:" + kubetest.PlatformNamespace + ":" + chartRelease + "-bootstrap"

// TestChartFederationIsReadable keeps the federation settings the chart renders and those the
// binary reads the same format.
func TestChartFederationIsReadable(t *testing.T) {
	federation, err := wiring.LoadFederation(renderedConfiguration(t, "federation-values.yaml"))
	if err != nil {
		t.Fatalf("the binary refuses the federation settings the chart renders: %v", err)
	}
	if federation.Organization() != "organizations/123456789" || !federation.IssuerAllowed("https://partners.example.com/realms/cloud") ||
		len(federation.Administrators) != 2 || len(federation.Pools) != 2 {
		t.Fatalf("federation read from the chart: %+v", federation)
	}
	people, contractors := federation.Pools[0], federation.Pools[1]
	if people.Pool.ID != "people" || people.Pool.SessionDuration != 2*time.Hour || people.Pool.Description != "The staff" ||
		len(people.Providers) != 2 || !contractors.Pool.Disabled || contractors.Pool.SessionDuration != time.Hour {
		t.Errorf("declared pools read from the chart: %+v", federation.Pools)
	}
	corp, offline := people.Providers[0], people.Providers[1]
	if corp.ClientID != "cloud-portal" || corp.JWKS != "" || corp.AttributeMapping["attribute.department"] != "assertion.department" ||
		!offline.Disabled || offline.JWKS == "" {
		t.Errorf("declared providers read from the chart: %+v", people.Providers)
	}
}

// TestBootstrapRunsWithTheChartRights runs the bootstrap as the chart's bootstrap account, with
// a declared pool and administrator and then without them: the rights the chart grants it are
// enough to keep the declarations, at install as at upgrade.
func TestBootstrapRunsWithTheChartRights(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	env := kubetest.Start(t)
	applyChartRights(t, env)
	env.StartControllers(t, kubetest.Topology(false))
	config := rest.CopyConfig(env.Config)
	config.Impersonate = rest.ImpersonationConfig{UserName: bootstrapUser}
	bootstrapClient, err := client.New(config, client.Options{Scheme: env.Scheme})
	if err != nil {
		t.Fatal(err)
	}
	issuer := oidctest.New(t)
	settings := wiring.Config{ExternalURL: "https://cloud.example.test", Namespace: kubetest.PlatformNamespace, Federation: iam.Federation{
		OrganizationID: "0", Pools: []iam.DeclaredWorkforcePool{declaredPeople(t, issuer, consoleClientID)},
		Administrators: []string{iam.WorkforceGroupMember("people", "admins")},
	}}
	run := func(when string) {
		t.Helper()
		if err := onceGranted(func() error { return wiring.NewBootstrapper(bootstrapClient, settings, 30*time.Second).Run(ctx) }); err != nil {
			t.Fatalf("bootstrap with the chart's rights, %s: %v", when, err)
		}
	}
	run("at install")
	pools := &store.WorkforcePools{Client: env.Client}
	if pool, err := pools.Get(ctx, "people"); err != nil || !pool.Declared {
		t.Fatalf("the declared pool: %+v, %v", pool, err)
	}
	settings.Federation.Pools, settings.Federation.Administrators = nil, nil
	run("at an upgrade removing the declarations")
	if _, err := pools.Get(ctx, "people"); !apierror.Is(err, apierror.NotFound) {
		t.Errorf("a pool no longer declared: %v", err)
	}
}

// declaredPeople is the declaration of the pool "people" with its provider "corp-idp", whose
// keys are those of the test issuer, inline.
func declaredPeople(t *testing.T, issuer *oidctest.Issuer, clientID string) iam.DeclaredWorkforcePool {
	t.Helper()
	return iam.DeclaredWorkforcePool{
		Pool: iam.WorkforcePool{ID: "people", DisplayName: "People"},
		Providers: []iam.WorkforcePoolProvider{{
			ID: "corp-idp", IssuerURI: issuer.URL(), ClientID: clientID, JWKS: issuer.JWKS(t),
			AttributeMapping: map[string]string{iam.MappingSubject: "assertion.sub", iam.MappingGroups: "assertion.groups"},
		}},
	}
}

// TestBootstrapKeepsTheDeclaredFederation runs the bootstrap as the chart does at each install
// and upgrade, with the declarations of the values changing between runs: declared pools and
// administrators follow the declarations, pools created through the API are left alone, and the
// administrator service account keeps its rights throughout.
func TestBootstrapKeepsTheDeclaredFederation(t *testing.T) {
	p := startPlatform(t)
	issuer := oidctest.New(t)
	adminKey := p.adminKey()
	adminStillWorks := func(when string) {
		t.Helper()
		listed := p.call(p.token(adminKey), http.MethodGet, workforcePoolsAPI+"?parent=organizations/0", nil)
		p.want(when+": the administrator service account lists the pools", listed, http.StatusOK, "")
	}

	admins := iam.WorkforceGroupMember("people", "admins")
	p.config.Federation = iam.Federation{
		OrganizationID: "0", Pools: []iam.DeclaredWorkforcePool{declaredPeople(t, issuer, consoleClientID)}, Administrators: []string{admins},
	}
	p.bootstrap()
	pool := p.call(p.token(adminKey), http.MethodGet, workforcePoolsAPI+"/people", nil)
	p.want("the declared pool", pool, http.StatusOK, "")
	if pool.body["parent"] != "organizations/0" || pool.body["state"] != "ACTIVE" {
		t.Errorf("declared pool: %v", pool.body)
	}
	alice := consoleToken(t, p, idTokenFor(t, issuer, "alice", "admins"))
	p.createProject(alice, "first-project")
	adminStillWorks("after the first install")

	admin := p.token(adminKey)
	p.want("a pool created through the API", p.call(admin, http.MethodPost, workforcePoolsAPI+"?workforcePoolId=partners",
		map[string]any{"parent": "organizations/0"}), http.StatusOK, "")

	p.config.Federation.Pools = []iam.DeclaredWorkforcePool{declaredPeople(t, issuer, "another-client")}
	p.bootstrap()
	provider := p.call(admin, http.MethodGet, workforcePoolsAPI+"/people/providers/corp-idp", nil)
	if oidc, _ := provider.body["oidc"].(map[string]any); oidc["clientId"] != "another-client" {
		t.Errorf("the provider after its client id changed: %v", provider.body)
	}
	status, body := consoleExchange(t, p, idTokenFor(t, issuer, "alice", "admins"))
	refusedAsTheConsoleSeesIt(t, "an ID token for the former client id", status, body)
	adminStillWorks("after the declaration changed")

	p.config.Federation.Administrators = nil
	p.bootstrap()
	created := p.call(alice, http.MethodPost, crmAPI+"/projects", map[string]any{"projectId": "second-project"})
	p.want("an administrator removed from the declarations creates a project", created, http.StatusForbidden, "PERMISSION_DENIED")
	adminStillWorks("after the administrator was removed")

	p.config.Federation.Pools = nil
	p.bootstrap()
	p.want("a pool no longer declared", p.call(admin, http.MethodGet, workforcePoolsAPI+"/people", nil), http.StatusNotFound, "NOT_FOUND")
	p.want("the pool created through the API", p.call(admin, http.MethodGet, workforcePoolsAPI+"/partners", nil), http.StatusOK, "")
	adminStillWorks("after the pool was removed")
}
