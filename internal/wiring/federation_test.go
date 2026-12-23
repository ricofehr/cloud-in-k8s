package wiring_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	appiam "github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify/oidctest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/token"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/token/tokentest"
	"github.com/ricofehr/cloud-in-k8s/internal/wiring"
)

// federation holds what the token exchange would use to issue federated tokens: the stores of
// pools and providers and the platform's own codec.
type federation struct {
	pools     *store.WorkforcePools
	providers *store.WorkforceProviders
	codec     *token.Codec
}

func newFederation(t *testing.T, p *platform) federation {
	t.Helper()
	secrets := &store.Secrets{Client: p.env.Client, Namespace: kubetest.PlatformNamespace}
	signingKey, err := secrets.EnsureSigningKey(ctx, func() ([]byte, error) { return nil, errors.New("the gateway made no signing key") })
	if err != nil {
		t.Fatal(err)
	}
	codec, err := token.NewCodec(signingKey)
	if err != nil {
		t.Fatal(err)
	}
	return federation{pools: &store.WorkforcePools{Client: p.env.Client}, providers: &store.WorkforceProviders{Client: p.env.Client}, codec: codec}
}

func (f federation) createPool(t *testing.T, poolID string) iam.WorkforcePool {
	t.Helper()
	pool, err := f.pools.Create(ctx, iam.WorkforcePool{ID: poolID, Parent: "organizations/0", SessionDuration: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.providers.Create(ctx, iam.WorkforcePoolProvider{
		Pool: poolID, ID: "corp-idp", IssuerURI: "https://idp.example.com/realms/cloud", ClientID: "cloud-portal",
		AttributeMapping: map[string]string{iam.MappingSubject: "assertion.sub"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

func (f federation) token(t *testing.T, pool iam.WorkforcePool, subject string, groups ...string) string {
	t.Helper()
	provider, err := f.providers.Get(ctx, pool.ID, "corp-idp")
	if err != nil {
		t.Fatal(err)
	}
	issued, err := f.codec.IssueWorkforceToken(auth.WorkforceClaims{
		Pool: pool.ID, PoolUID: pool.UID, Provider: "corp-idp", ProviderUID: provider.UID, Subject: subject, Groups: groups,
	}, pool.SessionDuration, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return issued.Value
}

// TestFederatedCallers runs federated access tokens through the whole gateway: a group bound in
// a project policy, pinned to its pool, lets a person of that pool act; nobody else, and nothing
// once the pool or the provider is disabled or gone.
func TestFederatedCallers(t *testing.T) {
	p := startPlatform(t)
	admin := p.token(p.adminKey())
	p.createProject(admin, "project-a")
	f := newFederation(t, p)
	people := f.createPool(t, "people")

	policies := &store.Policies{Client: p.env.Client, PlatformNamespace: kubetest.PlatformNamespace}
	policy, err := policies.Get(ctx, "project-a")
	if err != nil {
		t.Fatal(err)
	}
	admins := iam.WorkforceGroupMember("people", "admins")
	policy.Bindings = append(policy.Bindings, iam.Binding{Role: "roles/owner", Members: []string{admins}})
	policy.MemberIDs[admins] = people.UID
	if _, err := policies.Set(ctx, "project-a", policy); err != nil {
		t.Fatal(err)
	}
	accounts := iamAPI + "/projects/project-a/serviceAccounts"

	alice := f.token(t, people, "alice", "admins")
	created := p.call(alice, http.MethodPost, accounts, map[string]any{"accountId": "federated-builder"})
	p.want("a member of a bound group creates a service account", created, http.StatusOK, "")
	p.want("a person outside the group", p.call(f.token(t, people, "bob"), http.MethodGet, accounts, nil), http.StatusForbidden, "PERMISSION_DENIED")

	partners := f.createPool(t, "partners")
	p.want("the same subject and group in another pool", p.call(f.token(t, partners, "alice", "admins"), http.MethodGet, accounts, nil),
		http.StatusForbidden, "PERMISSION_DENIED")

	idpKey, err := token.KeyGenerator{}.Generate("idp.example.com", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	idToken := tokentest.Sign(t, idpKey.PrivateKeyPEM, tokentest.JWT{
		KeyID: "idp-key-1", Issuer: "https://idp.example.com/realms/cloud", Subject: "alice", Audience: "cloud-portal",
		IssuedAt: time.Now(), Lifetime: 5 * time.Minute,
	})
	p.want("an ID token of the provider as bearer", p.call(idToken, http.MethodGet, accounts, nil), http.StatusUnauthorized, "UNAUTHENTICATED")

	if _, err := f.providers.Update(ctx, "people", "corp-idp", func(provider *iam.WorkforcePoolProvider) error {
		provider.Disabled = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p.want("provider disabled", p.call(alice, http.MethodGet, accounts, nil), http.StatusUnauthorized, "UNAUTHENTICATED")

	if err := f.pools.Delete(ctx, "people", people.UID); err != nil {
		t.Fatal(err)
	}
	recreated := f.createPool(t, "people")
	p.want("token of the deleted pool", p.call(alice, http.MethodGet, accounts, nil), http.StatusUnauthorized, "UNAUTHENTICATED")
	p.want("member of the group in the pool created again", p.call(f.token(t, recreated, "alice", "admins"), http.MethodGet, accounts, nil),
		http.StatusForbidden, "PERMISSION_DENIED")
}

func TestLoadFederation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	content := `{"regions":[],"organization":{"id":"4242"},"federation":{"allowedIssuers":["https://idp.example.com/realms/cloud"]}}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	federation, err := wiring.LoadFederation(path)
	if err != nil || federation.Organization() != "organizations/4242" || !federation.IssuerAllowed("https://idp.example.com/realms/cloud") {
		t.Errorf("valid file: %+v, %v", federation, err)
	}
	if err := os.WriteFile(path, []byte(`{"federation":{"allowedIssuers":["http://idp.example.com"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := wiring.LoadFederation(path); err == nil || !strings.Contains(err.Error(), "allowedIssuers") {
		t.Errorf("a plain HTTP issuer must be refused, naming the setting: %v", err)
	}
	if _, err := wiring.LoadFederation(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("a missing file must be an error")
	}
}

// TestBootstrapRefusesAConfigurationWithoutFederation keeps a configuration written before
// federation existed from being reconciled as one that declares nothing: the bootstrap loader
// refuses it, while the gateway reads it with its defaults.
func TestBootstrapRefusesAConfigurationWithoutFederation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"regions":[],"organization":{"id":"0"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := wiring.LoadDeclaredFederation(path); err == nil || !strings.Contains(err.Error(), "no federation section") {
		t.Errorf("the bootstrap must refuse a configuration without the federation section: %v", err)
	}
	if federation, err := wiring.LoadFederation(path); err != nil || federation.Organization() != "organizations/0" {
		t.Errorf("the gateway reads the same file with its defaults: %+v, %v", federation, err)
	}
	if err := os.WriteFile(path, []byte(`{"regions":[],"federation":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if federation, err := wiring.LoadDeclaredFederation(path); err != nil || len(federation.Pools) != 0 || len(federation.Administrators) != 0 {
		t.Errorf("an empty federation section declares nothing, explicitly: %+v, %v", federation, err)
	}
}

const (
	workforcePoolsAPI = iamAPI + "/locations/global/workforcePools"
	consoleClientID   = "cloud-portal"
)

var consoleAudience = iam.WorkforceProviderAudience("people", "corp-idp")

// consoleExchange exchanges an ID token exactly as the web console does: a form with the
// token-exchange grant, the provider as audience, the ID token, its type, the access token
// type and the cloud-platform scope, without any Authorization header.
func consoleExchange(t *testing.T, p *platform, idToken string) (int, map[string]any) {
	t.Helper()
	form := url.Values{
		"grant_type":           {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"audience":             {consoleAudience},
		"subject_token":        {idToken},
		"subject_token_type":   {"urn:ietf:params:oauth:token-type:id_token"},
		"requested_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
		"scope":                {"https://www.googleapis.com/auth/cloud-platform"},
	}
	request, err := http.NewRequest(http.MethodPost, p.url+"/sts/v1/token", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reply, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reply.Body.Close() }()
	var body map[string]any
	if err := json.NewDecoder(reply.Body).Decode(&body); err != nil {
		t.Fatalf("the token endpoint answered %d with a body that is not JSON: %v", reply.StatusCode, err)
	}
	return reply.StatusCode, body
}

// consoleToken reads what the console reads from a successful exchange.
func consoleToken(t *testing.T, p *platform, idToken string) string {
	t.Helper()
	status, body := consoleExchange(t, p, idToken)
	accessToken, _ := body["access_token"].(string)
	expiresIn, _ := body["expires_in"].(float64)
	if status != http.StatusOK || accessToken == "" || expiresIn <= 0 {
		t.Fatalf("exchange as the console does: %d %v", status, body)
	}
	return accessToken
}

// refusedAsTheConsoleSeesIt checks that an exchange is answered the way the console reads "this
// identity is not accepted": a client error other than a timeout or a rate limit.
func refusedAsTheConsoleSeesIt(t *testing.T, name string, status int, body map[string]any) {
	t.Helper()
	if status < 400 || status >= 500 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || body["access_token"] != nil {
		t.Errorf("%s: answered %d %v, which the console does not read as a refused identity", name, status, body)
	}
}

func idTokenFor(t *testing.T, issuer *oidctest.Issuer, subject string, groups ...string) string {
	t.Helper()
	claims := issuer.Claims(subject, consoleClientID)
	claims["groups"] = groups
	return issuer.Sign(t, claims)
}

// TestFederatedPersonThroughTheGateway takes a person from an identity provider to a project of
// their own: the pool and provider are made with the API as gcloud makes them, the ID token is
// exchanged as the console exchanges it, a declared administrator group creates a project, and
// its owner binds another group.
func TestFederatedPersonThroughTheGateway(t *testing.T) {
	p := startPlatform(t)
	admin := p.token(p.adminKey())
	issuer := oidctest.New(t)

	p.want("create the pool", p.call(admin, http.MethodPost, workforcePoolsAPI+"?workforcePoolId=people",
		map[string]any{"parent": "organizations/0", "displayName": "People", "sessionDuration": "3600s", "disabled": false}), http.StatusOK, "")
	provider := map[string]any{
		"attributeMapping": map[string]string{"google.subject": "assertion.sub", "google.groups": "assertion.groups"},
		"oidc":             map[string]any{"issuerUri": issuer.URL(), "clientId": consoleClientID},
	}
	keyless := p.call(admin, http.MethodPost, workforcePoolsAPI+"/people/providers?workforcePoolProviderId=corp-idp", provider)
	p.want("a provider whose issuer is not allowed, without inline keys", keyless, http.StatusBadRequest, "INVALID_ARGUMENT")
	provider["oidc"].(map[string]any)["jwksJson"] = issuer.JWKS(t)
	p.want("create the provider", p.call(admin, http.MethodPost, workforcePoolsAPI+"/people/providers?workforcePoolProviderId=corp-idp", provider),
		http.StatusOK, "")

	bob := consoleToken(t, p, idTokenFor(t, issuer, "bob", "admins"))
	p.want("a person without any binding", p.call(bob, http.MethodGet, crmAPI+"/projects/platform-system", nil), http.StatusForbidden, "PERMISSION_DENIED")
	foreign := oidctest.New(t)
	status, body := consoleExchange(t, p, idTokenFor(t, foreign, "bob", "admins"))
	refusedAsTheConsoleSeesIt(t, "an ID token signed by another key", status, body)
	if body["error"] != "invalid_grant" {
		t.Errorf("a refused identity answers invalid_grant: %v", body)
	}

	// Platform-wide administrators are members of a declared pool: the pool becomes one, as if
	// the installation had declared it.
	pools := &store.WorkforcePools{Client: p.env.Client}
	if _, err := pools.Update(ctx, "people", func(pool *iam.WorkforcePool) error {
		pool.Declared = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	policies := &store.Policies{Client: p.env.Client, PlatformNamespace: kubetest.PlatformNamespace}
	administrators := &appiam.Service{Accounts: &store.Accounts{Client: p.env.Client}, Policies: policies, Pools: pools}
	platformAdmin := iam.Identity{Email: "platform-admin@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000009"}
	if _, err := administrators.SetFederatedAdministrators(ctx, platformAdmin, []string{iam.WorkforceGroupMember("people", "admins")}); err != nil {
		t.Fatal(err)
	}

	finished := p.finishedCreation(bob, "federated-project")
	if finished["error"] != nil {
		t.Fatalf("project creation by a federated administrator: %v", finished)
	}
	bobMember := iam.WorkforceSubjectMember("people", "bob")
	policy := p.call(bob, http.MethodPost, crmAPI+"/projects/federated-project:getIamPolicy", nil)
	bindings, _ := policy.body["bindings"].([]any)
	owner, _ := bindings[0].(map[string]any)
	if len(bindings) != 1 || owner["role"] != "roles/owner" || owner["members"].([]any)[0] != bobMember {
		t.Fatalf("policy of the project a federated person created: %v", policy.body)
	}
	if _, err := administrators.SetFederatedAdministrators(ctx, platformAdmin, nil); err != nil {
		t.Fatal(err)
	}
	listed := p.call(bob, http.MethodGet, crmAPI+"/projects", nil)
	if projects, _ := listed.body["projects"].([]any); len(projects) != 1 || projects[0].(map[string]any)["projectId"] != "federated-project" {
		t.Errorf("the federated creator lists %v", listed.body)
	}

	developers := iam.WorkforceGroupMember("people", "dev")
	policy.body["bindings"] = append(bindings, map[string]any{"role": "roles/viewer", "members": []string{developers}})
	stored := p.call(bob, http.MethodPost, crmAPI+"/projects/federated-project:setIamPolicy", map[string]any{"policy": policy.body})
	raw, _ := json.Marshal(stored.body)
	if stored.status != http.StatusOK || !strings.Contains(string(raw), developers) {
		t.Errorf("add a federated member: %d %s", stored.status, raw)
	}
	ghost := map[string]any{"etag": stored.body["etag"], "bindings": append(slices.Clone(bindings),
		map[string]any{"role": "roles/viewer", "members": []string{iam.WorkforceGroupMember("partners", "dev")}})}
	p.want("a member of a pool that does not exist", p.call(bob, http.MethodPost, crmAPI+"/projects/federated-project:setIamPolicy",
		map[string]any{"policy": ghost}), http.StatusBadRequest, "INVALID_ARGUMENT")

	dave := consoleToken(t, p, idTokenFor(t, issuer, "dave", "dev"))
	p.want("a developer gets the project", p.call(dave, http.MethodGet, crmAPI+"/projects/federated-project", nil), http.StatusOK, "")
	formerDeveloper := consoleToken(t, p, idTokenFor(t, issuer, "dave"))
	p.want("the same person after leaving the group", p.call(formerDeveloper, http.MethodGet, crmAPI+"/projects/federated-project", nil),
		http.StatusForbidden, "PERMISSION_DENIED")

	introspected := p.call("", http.MethodPost, "/sts/v1/introspect", "")
	if introspected.status != http.StatusOK || introspected.body["active"] != false {
		t.Errorf("introspection of nothing: %d %v", introspected.status, introspected.body)
	}
	form := url.Values{"token": {dave}}
	reply, err := http.PostForm(p.url+"/sts/v1/introspect", form)
	if err != nil {
		t.Fatal(err)
	}
	if active := decode(t, reply); active.body["active"] != true || active.body["username"] != iam.WorkforceSubjectMember("people", "dave") {
		t.Errorf("introspection of a federated token: %v", active.body)
	}
	parts := p.batch(admin, "/batch", "POST /sts/v1/token")
	if len(parts) != 1 || parts[0].status != http.StatusNotFound {
		t.Errorf("the token exchange inside a batch: %+v", parts)
	}
}
