package wiring_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify/oidctest"
	"github.com/ricofehr/cloud-in-k8s/internal/wiring"
)

// declaredAs is a declaration of a pool under another id, with the same providers.
func declaredAs(entry iam.DeclaredWorkforcePool, poolID string) iam.DeclaredWorkforcePool {
	entry.Pool.ID = poolID
	entry.Providers = append([]iam.WorkforcePoolProvider(nil), entry.Providers...)
	for i := range entry.Providers {
		entry.Providers[i].Pool = poolID
	}
	return entry
}

// bootstrapRacedBy runs the bootstrap with a client that calls race once, right after the
// bootstrap deleted the pool of that id, and returns the outcome of the run.
func (p *platform) bootstrapRacedBy(poolID string, race func()) error {
	p.t.Helper()
	direct, err := client.NewWithWatch(p.env.Config, client.Options{Scheme: p.env.Scheme})
	if err != nil {
		p.t.Fatal(err)
	}
	var once sync.Once
	racing := interceptor.NewClient(direct, interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			err := c.Delete(ctx, obj, opts...)
			if _, pool := obj.(*v1alpha1.IAMWorkforcePool); pool && obj.GetName() == poolID && err == nil {
				once.Do(race)
			}
			return err
		},
	})
	return wiring.NewBootstrapper(racing, p.config, 30*time.Second).Run(ctx)
}

// pinnedAdministrator returns the UID of the pool a member of the administrator policy is pinned
// to, empty when it is not pinned.
func (p *platform) pinnedAdministrator(member string) string {
	p.t.Helper()
	policy, err := (&store.Policies{Client: p.env.Client, PlatformNamespace: kubetest.PlatformNamespace}).GetOrganization(ctx)
	if err != nil {
		p.t.Fatal(err)
	}
	return policy.MemberIDs[member]
}

// TestBootstrapCarriesOnPastAContestedPool declares, at an upgrade, a pool whose id a pool
// created through the API holds, and creates that pool again through the API while the bootstrap
// replaces it: the bootstrap fails naming that pool, but the other declared pool is updated, the
// pool no longer declared is removed and the administrator no longer declared loses their
// rights. The next upgrade, left alone, declares the contested pool.
func TestBootstrapCarriesOnPastAContestedPool(t *testing.T) {
	p := startPlatform(t)
	issuer := oidctest.New(t)
	admin := p.token(p.adminKey())
	people := declaredPeople(t, issuer, consoleClientID)
	admins, bob := iam.WorkforceGroupMember("people", "admins"), iam.WorkforceSubjectMember("people", "bob")
	p.config.Federation = iam.Federation{
		OrganizationID: "0", Pools: []iam.DeclaredWorkforcePool{people, declaredAs(people, "contractors")},
		Administrators: []string{admins, bob},
	}
	p.bootstrap()
	p.createProject(consoleToken(t, p, idTokenFor(t, issuer, "bob")), "bob-project")

	partners := map[string]any{"parent": "organizations/0"}
	p.want("a pool created through the API", p.call(admin, http.MethodPost, workforcePoolsAPI+"?workforcePoolId=partners", partners),
		http.StatusOK, "")
	renamed := people
	renamed.Pool.DisplayName = "Staff"
	p.config.Federation.Pools = []iam.DeclaredWorkforcePool{declaredAs(people, "partners"), renamed}
	partnersAdmins := iam.WorkforceGroupMember("partners", "admins")
	p.config.Federation.Administrators = []string{admins, partnersAdmins}
	err := p.bootstrapRacedBy("partners", func() {
		p.want("the pool created again through the API during the upgrade",
			p.call(admin, http.MethodPost, workforcePoolsAPI+"?workforcePoolId=partners", partners), http.StatusOK, "")
	})
	if err == nil || !strings.Contains(err.Error(), "workforce pool partners") || !strings.Contains(err.Error(), "everything else was applied") ||
		strings.Contains(err.Error(), "workforce pool people") {
		t.Errorf("the upgrade with a contested pool: %v, want a failure naming the pool partners, saying the rest was applied", err)
	}
	if pool := p.call(admin, http.MethodGet, workforcePoolsAPI+"/people", nil); pool.body["displayName"] != "Staff" {
		t.Errorf("the other declared pool, beside a contested one: %v", pool.body)
	}
	p.want("a pool no longer declared, beside a contested one", p.call(admin, http.MethodGet, workforcePoolsAPI+"/contractors", nil),
		http.StatusNotFound, "NOT_FOUND")
	created := p.call(consoleToken(t, p, idTokenFor(t, issuer, "bob")), http.MethodPost, crmAPI+"/projects", map[string]any{"projectId": "bob-second"})
	p.want("an administrator no longer declared, beside a contested pool", created, http.StatusForbidden, "PERMISSION_DENIED")
	p.createProject(consoleToken(t, p, idTokenFor(t, issuer, "alice", "admins")), "alice-project")
	if pinned := p.pinnedAdministrator(partnersAdmins); pinned != "" {
		t.Errorf("an administrator of the contested pool is pinned to %q", pinned)
	}

	p.bootstrap()
	declared, err := (&store.WorkforcePools{Client: p.env.Client}).Get(ctx, "partners")
	if err != nil || !declared.Declared {
		t.Fatalf("the contested pool, once the upgrade is run again: %+v, %v", declared, err)
	}
	if pinned := p.pinnedAdministrator(partnersAdmins); pinned != declared.UID {
		t.Errorf("an administrator of the contested pool, once the upgrade is run again, is pinned to %q, want %q", pinned, declared.UID)
	}
}
