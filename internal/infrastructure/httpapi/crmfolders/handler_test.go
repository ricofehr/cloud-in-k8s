package crmfolders_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/application/resourcemanager"
	domainiam "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/crmfolders"
)

var (
	admin    = auth.Principal{Email: "platform-admin@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000001"}
	stranger = auth.Principal{Email: "stranger@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000002"}
	nobody   = auth.Principal{Email: "nobody@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000003"}
)

type fixture struct {
	t       *testing.T
	handler *crmfolders.Handler
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	memory := apptest.NewMemory()
	policy := domainiam.Grant(admin.Identity(), "roles/resourcemanager.organizationAdmin")
	memory.SetAdminPolicy(policy)
	if _, err := memory.Projects.Create(context.Background(), domain.Project{ID: "platform-system"}); err != nil {
		t.Fatal(err)
	}
	memory.Activate("platform-system")
	if _, err := memory.Accounts.Create(context.Background(), domainiam.ServiceAccount{
		ProjectID: "platform-system", AccountID: "stranger", UniqueID: stranger.UniqueID,
	}); err != nil {
		t.Fatal(err)
	}
	authorizer := &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy}
	iamService := &iam.Service{Accounts: memory.Accounts, Policies: memory.Policies, Pools: memory.Pools, Authorizer: authorizer, Now: time.Now}
	return &fixture{t: t, handler: &crmfolders.Handler{Folders: &resourcemanager.Service{
		Projects: memory.Projects, Folders: memory.Folders, Lock: memory.Lock, Policies: iamService,
		Authorizer: authorizer, Organization: domain.Organization{ID: "123"},
	}}}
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

func (f *fixture) call(caller auth.Principal, method, target, body string) reply {
	f.t.Helper()
	request := httptest.NewRequest(method, target, strings.NewReader(body))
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

func names(body map[string]any) []string {
	listed, _ := body["folders"].([]any)
	var result []string
	for _, item := range listed {
		result = append(result, item.(map[string]any)["displayName"].(string))
	}
	return result
}

// TestGcloudManagesFolders sends what gcloud resource-manager folders sends: v2, the parent of a
// new folder in the query, the search query in the body.
func TestGcloudManagesFolders(t *testing.T) {
	f := newFixture(t)
	created := f.call(admin, http.MethodPost, "/v2/folders?parent=organizations%2F123&alt=json", `{"displayName": "Engineering"}`)
	name, _ := field(created.body, "response", "name").(string)
	if created.status != http.StatusOK || created.body["done"] != true ||
		field(created.body, "response", "@type") != "type.googleapis.com/google.cloud.resourcemanager.v2.Folder" ||
		field(created.body, "response", "parent") != "organizations/123" ||
		field(created.body, "response", "lifecycleState") != "ACTIVE" || field(created.body, "response", "state") != nil ||
		!strings.HasPrefix(name, "folders/") {
		t.Fatalf("create: %d %v", created.status, created.body)
	}
	child := f.call(admin, http.MethodPost, "/v2/folders?parent="+name+"&alt=json", `{"displayName": "Platform team"}`)
	childName, _ := field(child.body, "response", "name").(string)

	described := f.call(admin, http.MethodGet, "/v2/"+name+"?alt=json", "")
	if described.body["displayName"] != "Engineering" || described.body["etag"] != nil {
		t.Errorf("describe: %v", described.body)
	}
	if listed := names(f.call(admin, http.MethodGet, "/v2/folders?parent=organizations%2F123&alt=json", "").body); len(listed) != 1 || listed[0] != "Engineering" {
		t.Errorf("list under the organization: %v", listed)
	}
	searched := f.call(admin, http.MethodPost, "/v2/folders:search?alt=json", `{"query": "displayName=\"Platform team\""}`)
	if listed := names(searched.body); len(listed) != 1 || listed[0] != "Platform team" {
		t.Errorf("search: %v", searched.body)
	}
	f.want("unsupported query", f.call(admin, http.MethodPost, "/v2/folders:search?alt=json", `{"query": "createTime>2026"}`),
		http.StatusBadRequest, "INVALID_ARGUMENT")

	renamed := f.call(admin, http.MethodPatch, "/v2/"+name+"?updateMask=displayName&alt=json", `{"displayName": "Research"}`)
	if renamed.status != http.StatusOK || renamed.body["displayName"] != "Research" {
		t.Errorf("rename: %d %v", renamed.status, renamed.body)
	}
	f.want("updating the parent", f.call(admin, http.MethodPatch, "/v2/"+name+"?updateMask=parent&alt=json", `{"parent": "organizations/123"}`),
		http.StatusBadRequest, "INVALID_ARGUMENT")

	moved := f.call(admin, http.MethodPost, "/v2/"+childName+":move?alt=json", `{"destinationParent": "organizations/123"}`)
	if moved.status != http.StatusOK || field(moved.body, "response", "parent") != "organizations/123" {
		t.Errorf("move: %d %v", moved.status, moved.body)
	}
	f.want("moving under itself", f.call(admin, http.MethodPost, "/v2/"+name+":move?alt=json", `{"destinationParent": "`+name+`"}`),
		http.StatusBadRequest, "FAILED_PRECONDITION")
	f.want("undelete", f.call(admin, http.MethodPost, "/v2/"+name+":undelete?alt=json", `{}`), http.StatusNotImplemented, "UNIMPLEMENTED")

	deleted := f.call(admin, http.MethodDelete, "/v2/"+childName+"?alt=json", "")
	if deleted.status != http.StatusOK || deleted.body["lifecycleState"] != "DELETE_REQUESTED" {
		t.Errorf("delete: %d %v", deleted.status, deleted.body)
	}
	f.want("describe a deleted folder", f.call(admin, http.MethodGet, "/v2/"+childName+"?alt=json", ""), http.StatusForbidden, "PERMISSION_DENIED")
	f.want("a stranger", f.call(stranger, http.MethodGet, "/v2/"+name+"?alt=json", ""), http.StatusForbidden, "PERMISSION_DENIED")
}

// TestTerraformManagesFolders sends what google_folder and google_folder_iam_member send: v3, the
// parent in the body, operations for every change, and a read-modify-write of the policy.
func TestTerraformManagesFolders(t *testing.T) {
	f := newFixture(t)
	created := f.call(admin, http.MethodPost, "/v3/folders?alt=json", `{"displayName": "Engineering", "parent": "organizations/123"}`)
	name, _ := field(created.body, "response", "name").(string)
	if created.status != http.StatusOK || created.body["done"] != true ||
		field(created.body, "response", "@type") != "type.googleapis.com/google.cloud.resourcemanager.v3.Folder" ||
		field(created.body, "response", "state") != "ACTIVE" || field(created.body, "response", "lifecycleState") != nil {
		t.Fatalf("create: %d %v", created.status, created.body)
	}
	read := f.call(admin, http.MethodGet, "/v3/"+name+"?alt=json", "")
	etag, _ := read.body["etag"].(string)
	if read.body["parent"] != "organizations/123" || etag == "" {
		t.Errorf("read: %v", read.body)
	}
	searched := f.call(admin, http.MethodGet, "/v3/folders:search?alt=json&query="+`displayName%3D%22Engineering%22%20AND%20parent%3Dorganizations%2F123`, "")
	if listed := names(searched.body); len(listed) != 1 {
		t.Errorf("search: %v", searched.body)
	}

	renamed := f.call(admin, http.MethodPatch, "/v3/"+name+"?updateMask=display_name&alt=json", `{"displayName": "Research", "etag": "`+etag+`"}`)
	if renamed.status != http.StatusOK || renamed.body["done"] != true || field(renamed.body, "response", "displayName") != "Research" {
		t.Errorf("rename: %d %v", renamed.status, renamed.body)
	}
	f.want("rename with a stale etag", f.call(admin, http.MethodPatch, "/v3/"+name+"?updateMask=display_name&alt=json",
		`{"displayName": "Again", "etag": "`+etag+`"}`), http.StatusConflict, "ABORTED")

	policy := f.call(admin, http.MethodPost, "/v3/"+name+":getIamPolicy?alt=json", `{"options": {"requestedPolicyVersion": 3}}`)
	policyEtag, _ := policy.body["etag"].(string)
	if policy.status != http.StatusOK || policyEtag == "" {
		t.Fatalf("get policy: %d %v", policy.status, policy.body)
	}
	member := domainiam.ServiceAccountMember(stranger.Email)
	set := f.call(admin, http.MethodPost, "/v3/"+name+":setIamPolicy?alt=json",
		`{"policy": {"etag": "`+policyEtag+`", "bindings": [{"role": "roles/resourcemanager.folderViewer", "members": ["`+member+`"]}]}}`)
	if set.status != http.StatusOK {
		t.Fatalf("set policy: %d %v", set.status, set.body)
	}
	tested := f.call(stranger, http.MethodPost, "/v3/"+name+":testIamPermissions?alt=json",
		`{"permissions": ["resourcemanager.folders.get", "resourcemanager.folders.delete"]}`)
	if granted, _ := tested.body["permissions"].([]any); len(granted) != 1 || granted[0] != "resourcemanager.folders.get" {
		t.Errorf("test permissions as the folder viewer: %v", tested.body)
	}
	if got := f.call(stranger, http.MethodGet, "/v3/"+name+"?alt=json", ""); got.status != http.StatusOK {
		t.Errorf("the folder viewer reads the folder: %d %v", got.status, got.body)
	}

	tags := "/v3/effectiveTags?alt=json&parent=%2F%2Fcloudresourcemanager.googleapis.com%2F"
	if got := f.call(admin, http.MethodGet, tags+strings.ReplaceAll(name, "/", "%2F"), ""); got.status != http.StatusOK || len(got.body) != 0 {
		t.Errorf("effective tags of a folder: %d %v", got.status, got.body)
	}
	f.want("effective tags of a folder hidden from the caller", f.call(nobody, http.MethodGet, tags+strings.ReplaceAll(name, "/", "%2F"), ""),
		http.StatusForbidden, "PERMISSION_DENIED")
	f.want("effective tags of a bare id", f.call(admin, http.MethodGet, "/v3/effectiveTags?alt=json&parent=folders%2F1", ""),
		http.StatusBadRequest, "INVALID_ARGUMENT")

	deleted := f.call(admin, http.MethodDelete, "/v3/"+name+"?alt=json", "")
	if deleted.status != http.StatusOK || deleted.body["done"] != true || field(deleted.body, "response", "name") != name {
		t.Errorf("delete: %d %v", deleted.status, deleted.body)
	}
	f.want("read after delete", f.call(admin, http.MethodGet, "/v3/"+name+"?alt=json", ""), http.StatusForbidden, "PERMISSION_DENIED")
	f.want("create without a parent", f.call(admin, http.MethodPost, "/v3/folders?alt=json", `{"displayName": "Orphan"}`),
		http.StatusBadRequest, "INVALID_ARGUMENT")
	f.want("create under another organization", f.call(admin, http.MethodPost, "/v3/folders?alt=json",
		`{"displayName": "Elsewhere", "parent": "organizations/999"}`), http.StatusForbidden, "PERMISSION_DENIED")
}
