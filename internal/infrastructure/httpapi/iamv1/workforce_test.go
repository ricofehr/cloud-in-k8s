package iamv1_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/iamv1"
)

const (
	pools         = "/v1/locations/global/workforcePools"
	allowedIssuer = "https://idp.example.com/realms/cloud"
)

var (
	admin  = auth.Principal{Email: "platform-admin@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000001"}
	viewer = auth.Principal{Email: "pool-viewer@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000002"}
)

type fixture struct {
	t       *testing.T
	handler *iamv1.Handler
	memory  *apptest.Memory
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	memory := apptest.NewMemory()
	policy := domain.Grant(admin.Identity(), "roles/owner")
	policy.Bindings = append(policy.Bindings, domain.Binding{Role: "roles/iam.workforcePoolViewer", Members: []string{viewer.Member()}})
	policy.MemberIDs[viewer.Member()] = viewer.UniqueID
	memory.SetAdminPolicy(policy)
	authorizer := &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy}
	return &fixture{t: t, memory: memory, handler: &iamv1.Handler{
		IAM: &iam.Service{Policies: memory.Policies, Pools: memory.Pools, Authorizer: authorizer},
		Workforce: &iam.Workforce{
			Pools: memory.Pools, Providers: memory.Providers, Authorizer: authorizer,
			Federation: domain.Federation{OrganizationID: "0", AllowedIssuers: []string{allowedIssuer}},
		},
	}}
}

type reply struct {
	status int
	body   map[string]any
}

func (r reply) errorStatus() string {
	detail, _ := r.body["error"].(map[string]any)
	status, _ := detail["status"].(string)
	return status
}

// call sends a request as gcloud does, with alt=json, on behalf of a caller.
func (f *fixture) call(caller auth.Principal, method, target, body string) reply {
	f.t.Helper()
	separator := "?"
	if strings.Contains(target, "?") {
		separator = "&"
	}
	request := httptest.NewRequest(method, target+separator+"alt=json", strings.NewReader(body))
	request = request.WithContext(auth.WithPrincipal(context.Background(), caller))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	decoded := reply{status: recorder.Code}
	if err := json.Unmarshal(recorder.Body.Bytes(), &decoded.body); err != nil {
		f.t.Fatalf("%s %s: answer is not JSON: %s", method, target, recorder.Body)
	}
	return decoded
}

func (f *fixture) want(name string, got reply, status int, errorStatus string) {
	f.t.Helper()
	if got.status != status || got.errorStatus() != errorStatus {
		f.t.Errorf("%s: got %d %q %v, want %d %q", name, got.status, got.errorStatus(), got.body, status, errorStatus)
	}
}

func field(body map[string]any, path ...string) any {
	var value any = body
	for _, key := range path {
		object, _ := value.(map[string]any)
		value = object[key]
	}
	return value
}

// The requests below are those gcloud 594 sent, as design.md records them.
const (
	createPoolBody     = `{"parent": "organizations/0", "displayName": "People", "sessionDuration": "3600s", "disabled": false}`
	createProviderBody = `{"attributeMapping": {"google.subject": "assertion.sub", "google.groups": "assertion.groups"}, "disabled": false,
		"detailedAuditLogging": false, "oidc": {"issuerUri": "` + allowedIssuer + `", "clientId": "cloud-portal",
		"webSsoConfig": {"responseType": "ID_TOKEN", "assertionClaimsBehavior": "ONLY_ID_TOKEN_CLAIMS"}}}`
)

func (f *fixture) createPool() {
	f.t.Helper()
	f.want("create the pool", f.call(admin, http.MethodPost, pools+"?workforcePoolId=people", createPoolBody), http.StatusOK, "")
}

func TestGcloudManagesAPool(t *testing.T) {
	f := newFixture(t)
	created := f.call(admin, http.MethodPost, pools+"?workforcePoolId=people", createPoolBody)
	name, _ := created.body["name"].(string)
	if created.status != http.StatusOK || created.body["done"] != true || !strings.HasPrefix(name, "locations/global/workforcePools/people/operations/") ||
		field(created.body, "response", "@type") != "type.googleapis.com/google.iam.admin.v1.WorkforcePool" ||
		field(created.body, "response", "name") != "locations/global/workforcePools/people" {
		t.Fatalf("create: %d %v", created.status, created.body)
	}
	polled := f.call(admin, http.MethodGet, "/v1/"+name, "")
	if polled.status != http.StatusOK || polled.body["done"] != true || polled.body["name"] != name ||
		field(polled.body, "response", "state") != "ACTIVE" {
		t.Errorf("gcloud polls the operation of the creation: %d %v", polled.status, polled.body)
	}
	described := f.call(admin, http.MethodGet, pools+"/people", "")
	if described.body["name"] != "locations/global/workforcePools/people" || described.body["parent"] != "organizations/0" ||
		described.body["state"] != "ACTIVE" || described.body["displayName"] != "People" || described.body["sessionDuration"] != "3600s" {
		t.Errorf("describe: %d %v", described.status, described.body)
	}

	listed := f.call(admin, http.MethodGet, pools+"?parent=organizations/0&showDeleted=False", "")
	if items, _ := listed.body["workforcePools"].([]any); listed.status != http.StatusOK || len(items) != 1 {
		t.Errorf("list: %d %v", listed.status, listed.body)
	}
	f.want("list another organization", f.call(admin, http.MethodGet, pools+"?parent=organizations/42", ""), http.StatusBadRequest, "INVALID_ARGUMENT")
	f.want("create in another organization", f.call(admin, http.MethodPost, pools+"?workforcePoolId=partners",
		`{"parent": "organizations/42"}`), http.StatusBadRequest, "INVALID_ARGUMENT")
	f.want("duplicate id", f.call(admin, http.MethodPost, pools+"?workforcePoolId=people", createPoolBody), http.StatusConflict, "ALREADY_EXISTS")
	f.want("invalid id", f.call(admin, http.MethodPost, pools+"?workforcePoolId=gcp-people", createPoolBody), http.StatusBadRequest, "INVALID_ARGUMENT")

	// gcloud sends disabled and accessRestrictions with every update: only the mask applies.
	updated := f.call(admin, http.MethodPatch, pools+"/people?updateMask=description",
		`{"description": "the staff", "disabled": true, "displayName": "ignored", "accessRestrictions": {"disableProgrammaticSignin": false}}`)
	if updated.status != http.StatusOK || updated.body["done"] != true || field(updated.body, "response", "description") != "the staff" ||
		field(updated.body, "response", "disabled") != nil || field(updated.body, "response", "displayName") != "People" {
		t.Errorf("update: %d %v", updated.status, updated.body)
	}
	disabled := f.call(admin, http.MethodPatch, pools+"/people?updateMask=disabled,session_duration,accessRestrictions.disableProgrammaticSignin",
		`{"disabled": true, "sessionDuration": "7200s"}`)
	if field(disabled.body, "response", "disabled") != true || field(disabled.body, "response", "sessionDuration") != "7200s" {
		t.Errorf("update of several fields: %d %v", disabled.status, disabled.body)
	}
	f.want("update without a mask", f.call(admin, http.MethodPatch, pools+"/people", `{"description": "x"}`), http.StatusBadRequest, "INVALID_ARGUMENT")
	f.want("update of the parent", f.call(admin, http.MethodPatch, pools+"/people?updateMask=parent", `{"parent": "organizations/1"}`),
		http.StatusBadRequest, "INVALID_ARGUMENT")
	f.want("undelete", f.call(admin, http.MethodPost, pools+"/people:undelete", `{}`), http.StatusNotImplemented, "UNIMPLEMENTED")

	if _, err := f.memory.Providers.Create(context.Background(), domain.WorkforcePoolProvider{Pool: "people", ID: "corp-idp"}); err != nil {
		t.Fatal(err)
	}
	deleted := f.call(admin, http.MethodDelete, pools+"/people", "")
	if deleted.status != http.StatusOK || deleted.body["done"] != true || field(deleted.body, "response", "state") != "DELETED" {
		t.Errorf("delete: %d %v", deleted.status, deleted.body)
	}
	f.want("get after deletion", f.call(admin, http.MethodGet, pools+"/people", ""), http.StatusNotFound, "NOT_FOUND")
	f.want("provider after deletion", f.call(admin, http.MethodGet, pools+"/people/providers/corp-idp", ""), http.StatusNotFound, "NOT_FOUND")
	f.want("operation of a pool that is gone", f.call(admin, http.MethodGet, "/v1/"+name, ""), http.StatusNotFound, "NOT_FOUND")
}

func TestGcloudManagesAProvider(t *testing.T) {
	f := newFixture(t)
	f.want("provider of a pool that does not exist", f.call(admin, http.MethodPost, pools+"/people/providers?workforcePoolProviderId=corp-idp",
		createProviderBody), http.StatusNotFound, "NOT_FOUND")
	f.createPool()
	created := f.call(admin, http.MethodPost, pools+"/people/providers?workforcePoolProviderId=corp-idp", createProviderBody)
	operationName, _ := created.body["name"].(string)
	if created.status != http.StatusOK || created.body["done"] != true ||
		field(created.body, "response", "@type") != "type.googleapis.com/google.iam.admin.v1.WorkforcePoolProvider" ||
		!strings.HasPrefix(operationName, "locations/global/workforcePools/people/providers/corp-idp/operations/") {
		t.Fatalf("create: %d %v", created.status, created.body)
	}
	described := f.call(admin, http.MethodGet, pools+"/people/providers/corp-idp", "")
	if described.body["name"] != "locations/global/workforcePools/people/providers/corp-idp" || described.body["state"] != "ACTIVE" ||
		field(described.body, "oidc", "issuerUri") != allowedIssuer || field(described.body, "oidc", "clientId") != "cloud-portal" ||
		field(described.body, "attributeMapping", "google.subject") != "assertion.sub" ||
		field(described.body, "oidc", "webSsoConfig", "responseType") != "ID_TOKEN" ||
		field(described.body, "oidc", "webSsoConfig", "assertionClaimsBehavior") != "ONLY_ID_TOKEN_CLAIMS" {
		t.Errorf("describe: %d %v", described.status, described.body)
	}
	if polled := f.call(admin, http.MethodGet, "/v1/"+operationName, ""); polled.status != http.StatusOK || polled.body["done"] != true {
		t.Errorf("operation of the provider: %d %v", polled.status, polled.body)
	}
	listed := f.call(admin, http.MethodGet, pools+"/people/providers?showDeleted=False", "")
	if items, _ := listed.body["workforcePoolProviders"].([]any); listed.status != http.StatusOK || len(items) != 1 {
		t.Errorf("list: %d %v", listed.status, listed.body)
	}

	refused := map[string]string{
		"SAML provider":        `{"attributeMapping": {"google.subject": "assertion.sub"}, "saml": {"idpMetadataXml": "<xml/>"}}`,
		"attribute condition":  strings.Replace(createProviderBody, `"disabled": false`, `"attributeCondition": "true"`, 1),
		"client secret":        strings.Replace(createProviderBody, `"clientId": "cloud-portal"`, `"clientId": "cloud-portal", "clientSecret": {"value": {"plainText": "s"}}`, 1),
		"CEL expression":       strings.Replace(createProviderBody, `"assertion.groups"`, `"assertion.groups.map(g, 'x' + g)"`, 1),
		"mapping without sub":  strings.Replace(createProviderBody, `"google.subject": "assertion.sub", `, "", 1),
		"issuer not allowed":   strings.Replace(createProviderBody, allowedIssuer, "https://other.example.com", 1),
		"provider id too long": "",
	}
	for name, body := range refused {
		providerID := "other-idp"
		if name == "provider id too long" {
			providerID, body = strings.Repeat("p", 33), createProviderBody
		}
		answer := f.call(admin, http.MethodPost, pools+"/people/providers?workforcePoolProviderId="+providerID, body)
		f.want(name, answer, http.StatusBadRequest, "INVALID_ARGUMENT")
		if message, _ := field(answer.body, "error", "message").(string); name == "issuer not allowed" && !strings.Contains(message, "inline keys are required") {
			t.Errorf("an issuer that is not allowed must be refused saying inline keys are required: %q", message)
		}
	}
	for name, mask := range map[string]string{
		"SAML side": "saml", "client secret": "oidc.clientSecret", "attribute condition": "attributeCondition", "unknown field": "state",
	} {
		body := `{"saml": {"idpMetadataXml": "<xml/>"}, "attributeCondition": "true", "oidc": {"clientSecret": {"value": {"plainText": "s"}}}}`
		f.want("update of the "+name, f.call(admin, http.MethodPatch, pools+"/people/providers/corp-idp?updateMask="+mask, body),
			http.StatusBadRequest, "INVALID_ARGUMENT")
	}

	updated := f.call(admin, http.MethodPatch, pools+"/people/providers/corp-idp?updateMask=disabled,oidc.client_id,detailedAuditLogging",
		`{"disabled": true, "oidc": {"clientId": "console", "issuerUri": "https://ignored.example.com"}, "detailedAuditLogging": true}`)
	if updated.status != http.StatusOK || field(updated.body, "response", "disabled") != true ||
		field(updated.body, "response", "oidc", "clientId") != "console" || field(updated.body, "response", "oidc", "issuerUri") != allowedIssuer {
		t.Errorf("update: %d %v", updated.status, updated.body)
	}
	f.want("undelete", f.call(admin, http.MethodPost, pools+"/people/providers/corp-idp:undelete", `{}`), http.StatusNotImplemented, "UNIMPLEMENTED")
	deleted := f.call(admin, http.MethodDelete, pools+"/people/providers/corp-idp", "")
	if deleted.status != http.StatusOK || field(deleted.body, "response", "state") != "DELETED" {
		t.Errorf("delete: %d %v", deleted.status, deleted.body)
	}
	f.want("get after deletion", f.call(admin, http.MethodGet, pools+"/people/providers/corp-idp", ""), http.StatusNotFound, "NOT_FOUND")
}

func TestDeclaredPoolThroughTheAPI(t *testing.T) {
	f := newFixture(t)
	if _, err := f.handler.Workforce.EnsureDeclaredPool(context.Background(), domain.WorkforcePool{ID: "people"}); err != nil {
		t.Fatal(err)
	}
	f.want("get a declared pool", f.call(viewer, http.MethodGet, pools+"/people", ""), http.StatusOK, "")
	f.want("delete a declared pool", f.call(admin, http.MethodDelete, pools+"/people", ""), http.StatusBadRequest, "FAILED_PRECONDITION")
	f.want("provider added to a declared pool", f.call(admin, http.MethodPost, pools+"/people/providers?workforcePoolProviderId=corp-idp",
		createProviderBody), http.StatusBadRequest, "FAILED_PRECONDITION")
	f.want("the pool is unchanged", f.call(admin, http.MethodGet, pools+"/people", ""), http.StatusOK, "")
}

// TestProviderOfADeclaredPoolThroughTheAPI covers a provider that is not itself marked declared,
// in a pool marked declared, as a pool adopted before declared pools were replaced holds: the
// API refuses to change or delete it all the same.
func TestProviderOfADeclaredPoolThroughTheAPI(t *testing.T) {
	f := newFixture(t)
	f.createPool()
	f.want("create the provider", f.call(admin, http.MethodPost, pools+"/people/providers?workforcePoolProviderId=corp-idp", createProviderBody),
		http.StatusOK, "")
	if _, err := f.memory.Pools.Update(context.Background(), "people", func(p *domain.WorkforcePool) error {
		p.Declared = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.want("update a provider of a declared pool", f.call(admin, http.MethodPatch, pools+"/people/providers/corp-idp?updateMask=disabled",
		`{"disabled": true}`), http.StatusBadRequest, "FAILED_PRECONDITION")
	f.want("delete a provider of a declared pool", f.call(admin, http.MethodDelete, pools+"/people/providers/corp-idp", ""),
		http.StatusBadRequest, "FAILED_PRECONDITION")
	unchanged := f.call(admin, http.MethodGet, pools+"/people/providers/corp-idp", "")
	if unchanged.status != http.StatusOK || unchanged.body["disabled"] != nil || unchanged.body["state"] != "ACTIVE" {
		t.Errorf("a refused change changed the provider: %d %v", unchanged.status, unchanged.body)
	}
}

func TestWorkforcePoolPermissions(t *testing.T) {
	f := newFixture(t)
	f.want("viewer creates a pool", f.call(viewer, http.MethodPost, pools+"?workforcePoolId=people", createPoolBody), http.StatusForbidden, "PERMISSION_DENIED")
	f.want("viewer lists pools", f.call(viewer, http.MethodGet, pools+"?parent=organizations/0", ""), http.StatusOK, "")
	projectOwner := auth.Principal{Email: "owner@demo-project.iam.gserviceaccount.com", UniqueID: "100000000000000000003"}
	f.want("a project owner lists pools", f.call(projectOwner, http.MethodGet, pools+"?parent=organizations/0", ""), http.StatusForbidden, "PERMISSION_DENIED")
}

func TestEveryWorkforceRouteIsServed(t *testing.T) {
	f := newFixture(t)
	served := 0
	for _, route := range iamv1.Routes() {
		if !strings.Contains(route.Path, "workforcePools") {
			continue
		}
		served++
		answer := f.call(admin, route.Method, route.Example(), "{}")
		if message, _ := field(answer.body, "error", "message").(string); strings.HasPrefix(message, "no method matches") {
			t.Errorf("%s %s is listed and not served", route.Method, route.Path)
		}
	}
	if served != 12 {
		t.Errorf("%d workforce pool routes listed, want 12", served)
	}
}
