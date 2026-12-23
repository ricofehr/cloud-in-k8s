package crmv1_test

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
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/crmv1"
)

const organizationID = "123"

var (
	ctx      = context.Background()
	admin    = auth.Principal{Email: "platform-admin@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000001"}
	stranger = auth.Principal{Email: "stranger@platform-system.iam.gserviceaccount.com", UniqueID: "100000000000000000002"}
)

type fixture struct {
	t        *testing.T
	handler  *crmv1.Handler
	memory   *apptest.Memory
	projects *resourcemanager.Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	memory := apptest.NewMemory()
	policy := domainiam.Grant(admin.Identity(), "roles/resourcemanager.organizationAdmin")
	creator := domainiam.Grant(admin.Identity(), "roles/resourcemanager.projectCreator")
	policy.Bindings = append(policy.Bindings, creator.Bindings...)
	if _, err := memory.Policies.SetOrganization(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if _, err := memory.Projects.Create(ctx, domain.Project{ID: "platform-system"}); err != nil {
		t.Fatal(err)
	}
	memory.Activate("platform-system")
	if _, err := memory.Accounts.Create(ctx, domainiam.ServiceAccount{ProjectID: "platform-system", AccountID: "stranger", UniqueID: stranger.UniqueID}); err != nil {
		t.Fatal(err)
	}
	authorizer := &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy}
	iamService := &iam.Service{Accounts: memory.Accounts, Policies: memory.Policies, Pools: memory.Pools, Authorizer: authorizer, Now: time.Now}
	projects := &resourcemanager.Service{
		Projects: memory.Projects, Folders: memory.Folders, Lock: memory.Lock, Policies: iamService, Authorizer: authorizer,
		Organization: domain.Organization{ID: organizationID, DisplayName: "Example Corp"},
		ProtectedIDs: []string{"platform-system"},
	}
	return &fixture{t: t, memory: memory, projects: projects, handler: &crmv1.Handler{Projects: projects, IAM: iamService}}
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
	request = request.WithContext(auth.WithPrincipal(ctx, caller))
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

func (f *fixture) folder(name string, parent domain.Ref) domain.Folder {
	f.t.Helper()
	created, err := f.projects.CreateFolder(ctx, admin, domain.Folder{DisplayName: name, Parent: parent})
	if err != nil {
		f.t.Fatal(err)
	}
	return created
}

func parentOf(body map[string]any) string {
	parent, _ := body["parent"].(map[string]any)
	kind, _ := parent["type"].(string)
	id, _ := parent["id"].(string)
	return kind + "/" + id
}

// TestGcloudReadsTheOrganization sends what gcloud organizations list, describe and
// add-iam-policy-binding send.
func TestGcloudReadsTheOrganization(t *testing.T) {
	f := newFixture(t)
	described := f.call(admin, http.MethodGet, "/v1/organizations/"+organizationID+"?alt=json", "")
	if described.status != http.StatusOK || described.body["name"] != "organizations/123" ||
		described.body["displayName"] != "Example Corp" || described.body["lifecycleState"] != "ACTIVE" {
		t.Errorf("describe: %d %v", described.status, described.body)
	}
	f.want("another organization", f.call(admin, http.MethodGet, "/v1/organizations/999?alt=json", ""), http.StatusForbidden, "PERMISSION_DENIED")
	f.want("a stranger", f.call(stranger, http.MethodGet, "/v1/organizations/"+organizationID+"?alt=json", ""), http.StatusForbidden, "PERMISSION_DENIED")

	listed := f.call(admin, http.MethodPost, "/v1/organizations:search?alt=json", `{"filter": "", "pageSize": 500}`)
	if organizations, _ := listed.body["organizations"].([]any); listed.status != http.StatusOK || len(organizations) != 1 {
		t.Errorf("list: %d %v", listed.status, listed.body)
	}
	if hidden := f.call(stranger, http.MethodPost, "/v1/organizations:search?alt=json", `{}`); hidden.body["organizations"] != nil {
		t.Errorf("a stranger lists the organization: %v", hidden.body)
	}
}

// TestTerraformBindsOnTheOrganization sends what google_organization_iam_member sends: a
// read-modify-write of the organization policy, then the member's rights hold below it.
func TestTerraformBindsOnTheOrganization(t *testing.T) {
	f := newFixture(t)
	read := f.call(admin, http.MethodPost, "/v1/organizations/"+organizationID+":getIamPolicy?alt=json", `{"options": {"requestedPolicyVersion": 3}}`)
	etag, _ := read.body["etag"].(string)
	if read.status != http.StatusOK || etag == "" {
		t.Fatalf("get policy: %d %v", read.status, read.body)
	}
	bindings, _ := read.body["bindings"].([]any)
	bindings = append(bindings, map[string]any{"role": "roles/resourcemanager.folderViewer", "members": []string{domainiam.ServiceAccountMember(stranger.Email)}})
	body, _ := json.Marshal(map[string]any{"policy": map[string]any{"etag": etag, "version": 1, "bindings": bindings}, "updateMask": "bindings,etag"})
	if set := f.call(admin, http.MethodPost, "/v1/organizations/"+organizationID+":setIamPolicy?alt=json", string(body)); set.status != http.StatusOK {
		t.Fatalf("set policy: %d %v", set.status, set.body)
	}
	f.want("a stale etag", f.call(admin, http.MethodPost, "/v1/organizations/"+organizationID+":setIamPolicy?alt=json", string(body)),
		http.StatusConflict, "ABORTED")

	tested := f.call(stranger, http.MethodPost, "/v1/organizations/"+organizationID+":testIamPermissions?alt=json",
		`{"permissions": ["resourcemanager.folders.list", "resourcemanager.organizations.setIamPolicy"]}`)
	if granted, _ := tested.body["permissions"].([]any); len(granted) != 1 || granted[0] != "resourcemanager.folders.list" {
		t.Errorf("test permissions: %v", tested.body)
	}
	if _, err := f.projects.GetFolder(ctx, stranger, f.folder("Team", domain.OrganizationRef(organizationID)).ID); err != nil {
		t.Errorf("a folder viewer on the organization reads a folder below it: %v", err)
	}
}

// TestGcloudPlacesProjects sends what gcloud projects create --folder, projects move and
// projects get-ancestors send.
func TestGcloudPlacesProjects(t *testing.T) {
	f := newFixture(t)
	team := f.folder("Team", domain.OrganizationRef(organizationID))
	other := f.folder("Other", domain.OrganizationRef(organizationID))

	created := f.call(admin, http.MethodPost, "/v1/projects?alt=json",
		`{"projectId": "demo-project", "name": "Demo", "parent": {"type": "folder", "id": "`+team.ID+`"}}`)
	if created.status != http.StatusOK {
		t.Fatalf("create in a folder: %d %v", created.status, created.body)
	}
	f.memory.Activate("demo-project")
	described := f.call(admin, http.MethodGet, "/v1/projects/demo-project?alt=json", "")
	if parentOf(described.body) != "folder/"+team.ID {
		t.Errorf("describe: %v", described.body)
	}
	f.want("create in a missing folder", f.call(admin, http.MethodPost, "/v1/projects?alt=json",
		`{"projectId": "lost-project", "parent": {"type": "folder", "id": "999999999999"}}`), http.StatusForbidden, "PERMISSION_DENIED")
	f.want("create under an unknown parent type", f.call(admin, http.MethodPost, "/v1/projects?alt=json",
		`{"projectId": "lost-project", "parent": {"type": "billingAccount", "id": "1"}}`), http.StatusBadRequest, "INVALID_ARGUMENT")

	described.body["parent"] = map[string]any{"type": "folder", "id": other.ID}
	body, _ := json.Marshal(described.body)
	moved := f.call(admin, http.MethodPut, "/v1/projects/demo-project?alt=json", string(body))
	if moved.status != http.StatusOK || parentOf(moved.body) != "folder/"+other.ID {
		t.Errorf("move: %d %v", moved.status, moved.body)
	}
	f.want("a stranger moves it", f.call(stranger, http.MethodPut, "/v1/projects/demo-project?alt=json",
		`{"projectId": "demo-project", "name": "Demo", "parent": {"type": "organization", "id": "123"}}`), http.StatusForbidden, "PERMISSION_DENIED")

	polled := f.call(admin, http.MethodGet, "/v1/operations/folders.v3."+team.ID+"?alt=json", "")
	response, _ := polled.body["response"].(map[string]any)
	if polled.status != http.StatusOK || polled.body["done"] != true || response["name"] != "folders/"+team.ID ||
		response["@type"] != "type.googleapis.com/google.cloud.resourcemanager.v3.Folder" {
		t.Errorf("poll a folder operation as Terraform does: %d %v", polled.status, polled.body)
	}
	f.want("a stranger polls a folder operation", f.call(stranger, http.MethodGet, "/v1/operations/folders.v3."+team.ID+"?alt=json", ""),
		http.StatusForbidden, "PERMISSION_DENIED")

	ancestry := f.call(admin, http.MethodPost, "/v1/projects/demo-project:getAncestry?alt=json", `{}`)
	ancestors, _ := ancestry.body["ancestor"].([]any)
	var chain []string
	for _, ancestor := range ancestors {
		id, _ := ancestor.(map[string]any)["resourceId"].(map[string]any)
		chain = append(chain, id["type"].(string)+"/"+id["id"].(string))
	}
	if want := []string{"project/demo-project", "folder/" + other.ID, "organization/123"}; strings.Join(chain, " ") != strings.Join(want, " ") {
		t.Errorf("ancestry: got %v, want %v", chain, want)
	}
}
