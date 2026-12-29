package wiring_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	sqldomain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/token/tokentest"
	"github.com/ricofehr/cloud-in-k8s/internal/wiring"
)

const (
	iamAPI = "/iam/v1"
	crmAPI = "/cloudresourcemanager/v1"
)

var ctx = context.Background()

// platform is a gateway backed by a test API server with the controllers running.
type platform struct {
	t      *testing.T
	env    *kubetest.Env
	url    string
	config wiring.Config
}

type keyFile struct {
	PrivateKeyID string `json:"private_key_id"`
	PrivateKey   string `json:"private_key"`
	ClientEmail  string `json:"client_email"`
	TokenURI     string `json:"token_uri"`
}

type response struct {
	status int
	body   map[string]any
}

func (r response) errorStatus() string {
	detail, _ := r.body["error"].(map[string]any)
	status, _ := detail["status"].(string)
	return status
}

func startPlatform(t *testing.T) *platform {
	t.Helper()
	return startPlatformOn(t, kubetest.Start(t), kubetest.Topology(false))
}

// startPlatformOn starts the controllers and a gateway of an installation with the given
// topology on a test API server.
func startPlatformOn(t *testing.T, env *kubetest.Env, topology compute.Topology) *platform {
	t.Helper()
	return startPlatformWithSQL(t, env, topology, sqldomain.Config{})
}

// startPlatformWithSQL is startPlatformOn for an installation with the given Cloud SQL
// configuration.
func startPlatformWithSQL(t *testing.T, env *kubetest.Env, topology compute.Topology, sqlConfig sqldomain.Config) *platform {
	t.Helper()
	env.StartControllers(t, topology)
	var handler http.Handler
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	t.Cleanup(server.Close)
	p := &platform{t: t, env: env, url: server.URL, config: wiring.Config{
		ExternalURL: server.URL, Namespace: kubetest.PlatformNamespace, Topology: topology, SQL: sqlConfig,
	}}
	var err error
	if topology.InstancesServed() {
		if p.config.Console, err = store.NewSerial(env.Config, env.Client); err != nil {
			t.Fatal(err)
		}
	}
	if handler, err = wiring.NewGateway(ctx, env.Client, p.config); err != nil {
		t.Fatal(err)
	}
	p.bootstrap()
	return p
}

func (p *platform) bootstrap() {
	p.t.Helper()
	if err := wiring.NewBootstrapper(p.env.Client, p.config, 30*time.Second).Run(ctx); err != nil {
		p.t.Fatalf("bootstrap: %v", err)
	}
}

func (p *platform) adminKey() keyFile {
	p.t.Helper()
	secret := &corev1.Secret{}
	key := client.ObjectKey{Namespace: kubetest.PlatformNamespace, Name: store.AdminKeySecret}
	if err := p.env.Client.Get(ctx, key, secret); err != nil {
		p.t.Fatal(err)
	}
	return parseKeyFile(p.t, secret.Data["key.json"])
}

func parseKeyFile(t *testing.T, raw []byte) keyFile {
	t.Helper()
	var parsed keyFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	return parsed
}

func (p *platform) exchange(assertion string) response {
	p.t.Helper()
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	reply, err := http.PostForm(p.url+"/token", form)
	if err != nil {
		p.t.Fatal(err)
	}
	return decode(p.t, reply)
}

func (p *platform) assertion(key keyFile) string {
	return tokentest.Sign(p.t, []byte(key.PrivateKey), tokentest.JWT{
		KeyID: key.PrivateKeyID, Issuer: key.ClientEmail, Audience: key.TokenURI, IssuedAt: time.Now(), Lifetime: time.Hour,
	})
}

// token obtains an access token the way Google client libraries do with a key file.
func (p *platform) token(key keyFile) string {
	p.t.Helper()
	reply := p.exchange(p.assertion(key))
	accessToken, _ := reply.body["access_token"].(string)
	if reply.status != http.StatusOK || accessToken == "" || reply.body["token_type"] != "Bearer" || reply.body["expires_in"] != float64(3600) {
		p.t.Fatalf("token exchange: %d %v", reply.status, reply.body)
	}
	return accessToken
}

func (p *platform) call(bearer, method, path string, body any) response {
	p.t.Helper()
	var payload io.Reader
	if raw, isRaw := body.(string); isRaw {
		payload = strings.NewReader(raw)
	} else if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			p.t.Fatal(err)
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, p.url+path, payload)
	if err != nil {
		p.t.Fatal(err)
	}
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	reply, err := http.DefaultClient.Do(request)
	if err != nil {
		p.t.Fatal(err)
	}
	return decode(p.t, reply)
}

func decode(t *testing.T, reply *http.Response) response {
	t.Helper()
	defer func() { _ = reply.Body.Close() }()
	decoded := response{status: reply.StatusCode}
	if err := json.NewDecoder(reply.Body).Decode(&decoded.body); err != nil {
		t.Fatalf("%s: response is not JSON: %v", reply.Request.URL.Path, err)
	}
	return decoded
}

func (p *platform) want(name string, got response, status int, errorStatus string) {
	p.t.Helper()
	if got.status != status || got.errorStatus() != errorStatus {
		p.t.Errorf("%s: got %d %q %v, want %d %q", name, got.status, got.errorStatus(), got.body, status, errorStatus)
	}
}

// createProject creates a project through the API and polls its operation to completion.
func (p *platform) createProject(bearer, projectID string) map[string]any {
	p.t.Helper()
	finished := p.finishedCreation(bearer, projectID)
	if finished["error"] != nil {
		p.t.Fatalf("project creation failed: %v", finished["error"])
	}
	created, _ := finished["response"].(map[string]any)
	return created
}

// finishedCreation starts the creation of a project and returns its operation once done.
func (p *platform) finishedCreation(bearer, projectID string) map[string]any {
	p.t.Helper()
	operation := p.call(bearer, http.MethodPost, crmAPI+"/projects", map[string]any{"projectId": projectID, "name": "Demo"})
	name, _ := operation.body["name"].(string)
	if operation.status != http.StatusOK || !strings.HasPrefix(name, "operations/") {
		p.t.Fatalf("create project: %d %v", operation.status, operation.body)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		polled := p.call(bearer, http.MethodGet, crmAPI+"/"+name, nil)
		if polled.status != http.StatusOK {
			p.t.Fatalf("poll operation: %d %v", polled.status, polled.body)
		}
		if polled.body["done"] == true {
			return polled.body
		}
		if _, early := polled.body["response"]; early {
			p.t.Fatal("unfinished operation carries a response")
		}
		time.Sleep(100 * time.Millisecond)
	}
	p.t.Fatal("project creation did not finish")
	return nil
}

// newAccountKey creates a service account with one key and returns its key file.
func (p *platform) newAccountKey(bearer, projectID, accountID string) keyFile {
	p.t.Helper()
	accounts := iamAPI + "/projects/" + projectID + "/serviceAccounts"
	created := p.call(bearer, http.MethodPost, accounts, map[string]any{"accountId": accountID})
	email, _ := created.body["email"].(string)
	if created.status != http.StatusOK {
		p.t.Fatalf("create service account: %d %v", created.status, created.body)
	}
	key := p.call(bearer, http.MethodPost, accounts+"/"+email+"/keys", nil)
	data, _ := key.body["privateKeyData"].(string)
	raw, err := base64.StdEncoding.DecodeString(data)
	if key.status != http.StatusOK || err != nil {
		p.t.Fatalf("create key: %d %v %v", key.status, key.body, err)
	}
	return parseKeyFile(p.t, raw)
}

// bind adds a role binding for a service account to the policy of project-a.
func (p *platform) bind(bearer, role, email string) response {
	const projectID = "project-a"
	p.t.Helper()
	policy := p.call(bearer, http.MethodPost, crmAPI+"/projects/"+projectID+":getIamPolicy", nil)
	bindings, _ := policy.body["bindings"].([]any)
	policy.body["bindings"] = append(bindings, map[string]any{"role": role, "members": []string{"serviceAccount:" + email}})
	return p.call(bearer, http.MethodPost, crmAPI+"/projects/"+projectID+":setIamPolicy", map[string]any{"policy": policy.body})
}

func TestGateway(t *testing.T) {
	p := startPlatform(t)
	adminKey := p.adminKey()
	admin := p.token(adminKey)

	t.Run("bootstrap is idempotent", func(t *testing.T) {
		p.bootstrap()
		keys := &v1alpha1.IAMServiceAccountKeyList{}
		if err := p.env.Client.List(ctx, keys, client.InNamespace("cloud-platform-system")); err != nil || len(keys.Items) != 1 {
			t.Errorf("%d administrator keys after a second bootstrap, %v", len(keys.Items), err)
		}
		if again := p.adminKey(); again.PrivateKeyID != adminKey.PrivateKeyID {
			t.Error("the administrator key was replaced")
		}
		if adminKey.TokenURI != p.url+"/token" {
			t.Errorf("token_uri = %q", adminKey.TokenURI)
		}
	})

	t.Run("health", func(t *testing.T) {
		p.want("healthz", p.call("", http.MethodGet, "/healthz", nil), http.StatusOK, "")
		p.want("readyz", p.call("", http.MethodGet, "/readyz", nil), http.StatusOK, "")
	})

	t.Run("authentication", func(t *testing.T) {
		p.want("no credential", p.call("", http.MethodGet, iamAPI+"/roles", nil), http.StatusUnauthorized, "UNAUTHENTICATED")
		p.want("forged token", p.call(admin+"x", http.MethodGet, iamAPI+"/roles", nil), http.StatusUnauthorized, "UNAUTHENTICATED")

		selfSigned := func(audience string) string {
			return tokentest.Sign(t, []byte(adminKey.PrivateKey), tokentest.JWT{
				KeyID: adminKey.PrivateKeyID, Issuer: adminKey.ClientEmail, Subject: adminKey.ClientEmail,
				Audience: audience, IssuedAt: time.Now(), Lifetime: time.Hour,
			})
		}
		p.want("self-signed JWT", p.call(selfSigned(p.url+"/iam/"), http.MethodGet, iamAPI+"/roles", nil), http.StatusOK, "")
		p.want("self-signed JWT for another endpoint",
			p.call(selfSigned(p.url+"/cloudresourcemanager/"), http.MethodGet, iamAPI+"/roles", nil), http.StatusUnauthorized, "UNAUTHENTICATED")

		invalid := p.exchange("not-an-assertion")
		if invalid.status != http.StatusBadRequest || invalid.body["error"] != "invalid_grant" {
			t.Errorf("invalid assertion: %d %v", invalid.status, invalid.body)
		}
		// Whatever is wrong with an assertion, the answer is the same: nothing tells an
		// existing account, project or key from one that does not exist.
		with := func(change func(*keyFile)) keyFile {
			changed := adminKey
			change(&changed)
			return changed
		}
		otherKey := p.newAccountKey(admin, "platform-system", "other-account")
		refused := map[string]keyFile{
			"unknown account":            with(func(k *keyFile) { k.ClientEmail = "nobody@platform-system.iam.gserviceaccount.com" }),
			"unknown project":            with(func(k *keyFile) { k.ClientEmail = "platform-admin@ghost-project.iam.gserviceaccount.com" }),
			"unknown key":                with(func(k *keyFile) { k.PrivateKeyID = "0000000000000000000000000000000000000000" }),
			"bad signature":              with(func(k *keyFile) { k.PrivateKey = otherKey.PrivateKey }),
			"key id naming no object":    with(func(k *keyFile) { k.PrivateKeyID = ".." }),
			"account naming no object":   with(func(k *keyFile) { k.ClientEmail = "a/b@platform-system.iam.gserviceaccount.com" }),
			"project naming no object":   with(func(k *keyFile) { k.ClientEmail = "platform-admin@...iam.gserviceaccount.com" }),
			"account with an escape":     with(func(k *keyFile) { k.ClientEmail = "a%25b@platform-system.iam.gserviceaccount.com" }),
			"not a service account mail": with(func(k *keyFile) { k.ClientEmail = "someone@example.com" }),
		}
		for name, key := range refused {
			reply := p.exchange(p.assertion(key))
			if reply.status != invalid.status || reply.body["error"] != "invalid_grant" ||
				reply.body["error_description"] != invalid.body["error_description"] {
				t.Errorf("%s is distinguishable: %d %v", name, reply.status, reply.body)
			}
		}
		assertion := p.assertion(adminKey)
		p.want("assertion used as a credential", p.call(assertion, http.MethodGet, iamAPI+"/roles", nil), http.StatusUnauthorized, "UNAUTHENTICATED")
		reply, err := http.PostForm(p.url+"/token", url.Values{"grant_type": {"client_credentials"}})
		if err != nil {
			t.Fatal(err)
		}
		if unsupported := decode(t, reply); unsupported.status != http.StatusBadRequest || unsupported.body["error"] != "unsupported_grant_type" {
			t.Errorf("unsupported grant: %d %v", unsupported.status, unsupported.body)
		}
	})

	t.Run("routing and errors", func(t *testing.T) {
		p.want("unknown service", p.call(admin, http.MethodGet, "/storage/v1/b", nil), http.StatusNotFound, "NOT_FOUND")
		p.want("unknown path", p.call(admin, http.MethodGet, iamAPI+"/nothing", nil), http.StatusNotFound, "NOT_FOUND")
		p.want("unknown method", p.call(admin, http.MethodDelete, iamAPI+"/roles", nil), http.StatusNotFound, "NOT_FOUND")
		p.want("project id that cannot name an object", p.call(admin, http.MethodGet, crmAPI+"/projects/a%25b", nil), http.StatusNotFound, "NOT_FOUND")
		if listed := p.call(admin, http.MethodGet, iamAPI+"/projects/a%25b/serviceAccounts", nil); listed.status != http.StatusOK || listed.body["accounts"] != nil {
			t.Errorf("accounts of a project id that cannot name an object: %d %v", listed.status, listed.body)
		}
		p.want("client query parameters", p.call(admin, http.MethodGet, iamAPI+"/roles?alt=json&prettyPrint=false&fields=roles", nil), http.StatusOK, "")
		p.want("malformed body", p.call(admin, http.MethodPost, crmAPI+"/projects", "{not json"), http.StatusBadRequest, "INVALID_ARGUMENT")
		p.want("custom role", p.call(admin, http.MethodPost, iamAPI+"/projects/platform-system/roles", map[string]any{}), http.StatusNotImplemented, "UNIMPLEMENTED")
		p.want("undelete", p.call(admin, http.MethodPost, crmAPI+"/projects/platform-system:undelete", nil), http.StatusNotImplemented, "UNIMPLEMENTED")
		notFound := p.call(admin, http.MethodGet, iamAPI+"/projects/platform-system/serviceAccounts/ghost-sa@platform-system.iam.gserviceaccount.com", nil)
		p.want("missing resource", notFound, http.StatusNotFound, "NOT_FOUND")
		if detail, _ := notFound.body["error"].(map[string]any); detail["code"] != float64(404) || detail["message"] == "" {
			t.Errorf("error body shape: %v", notFound.body)
		}
	})

	t.Run("roles", func(t *testing.T) {
		listed := p.call(admin, http.MethodGet, iamAPI+"/roles", nil)
		roles, _ := listed.body["roles"].([]any)
		first, _ := roles[0].(map[string]any)
		if len(roles) < 8 || first["includedPermissions"] != nil {
			t.Errorf("basic list: %d roles, first %v", len(roles), first)
		}
		full := p.call(admin, http.MethodGet, iamAPI+"/roles?view=FULL&pageSize=1", nil)
		fullRoles, _ := full.body["roles"].([]any)
		firstFull, _ := fullRoles[0].(map[string]any)
		if len(fullRoles) != 1 || firstFull["includedPermissions"] == nil || full.body["nextPageToken"] == nil {
			t.Errorf("full list: %v", full.body)
		}
		viewer := p.call(admin, http.MethodGet, iamAPI+"/roles/viewer", nil)
		permissions, _ := viewer.body["includedPermissions"].([]any)
		for _, permission := range permissions {
			verb := permission.(string)[strings.LastIndex(permission.(string), ".")+1:]
			if verb != "get" && verb != "list" && verb != "getIamPolicy" && verb != "getSerialPortOutput" {
				t.Errorf("roles/viewer holds %v", permission)
			}
		}
		p.want("unknown role", p.call(admin, http.MethodGet, iamAPI+"/roles/compute.admin", nil), http.StatusNotFound, "NOT_FOUND")
	})

	created := p.createProject(admin, "project-a")
	p.createProject(admin, "project-b")

	t.Run("projects", func(t *testing.T) {
		if created["projectId"] != "project-a" || created["lifecycleState"] != "ACTIVE" || created["projectNumber"] == nil ||
			created["@type"] != "type.googleapis.com/google.cloudresourcemanager.v1.Project" {
			t.Errorf("operation response: %v", created)
		}
		byNumber := p.call(admin, http.MethodGet, crmAPI+"/projects/"+created["projectNumber"].(string), nil)
		if byNumber.body["projectId"] != "project-a" {
			t.Errorf("get by number: %v", byNumber.body)
		}
		p.want("duplicate", p.call(admin, http.MethodPost, crmAPI+"/projects", map[string]any{"projectId": "project-a"}), http.StatusConflict, "ALREADY_EXISTS")
		p.want("invalid id", p.call(admin, http.MethodPost, crmAPI+"/projects", map[string]any{"projectId": "Bad"}), http.StatusBadRequest, "INVALID_ARGUMENT")
		p.want("missing folder", p.call(admin, http.MethodPost, crmAPI+"/projects", map[string]any{"projectId": "project-c", "parent": map[string]any{"type": "folder", "id": "1"}}),
			http.StatusForbidden, "PERMISSION_DENIED")
		p.want("foreign operation", p.call(admin, http.MethodGet, crmAPI+"/operations/cp.123", nil), http.StatusNotFound, "NOT_FOUND")
		p.want("id shadowing the platform namespace", p.call(admin, http.MethodPost, crmAPI+"/projects", map[string]any{"projectId": "in-k8s"}),
			http.StatusBadRequest, "INVALID_ARGUMENT")
		p.want("deleting the system project", p.call(admin, http.MethodDelete, crmAPI+"/projects/platform-system", nil),
			http.StatusBadRequest, "FAILED_PRECONDITION")

		taken := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "cloud-project-taken"}}
		if err := p.env.Client.Create(ctx, taken); err != nil {
			t.Fatal(err)
		}
		failed := p.finishedCreation(admin, "project-taken")
		failure, _ := failed["error"].(map[string]any)
		if failure["code"] != float64(9) || failure["message"] == "" || failed["response"] != nil {
			t.Errorf("creation on a namespace that is taken: %v", failed)
		}
		p.want("deleting the failed project", p.call(admin, http.MethodDelete, crmAPI+"/projects/project-taken", nil), http.StatusOK, "")

		updated := p.call(admin, http.MethodPut, crmAPI+"/projects/project-a", map[string]any{"name": "Renamed", "labels": map[string]string{"env": "dev"}})
		labels, _ := updated.body["labels"].(map[string]any)
		if updated.status != http.StatusOK || updated.body["name"] != "Renamed" || labels["env"] != "dev" {
			t.Errorf("update: %d %v", updated.status, updated.body)
		}

		p.want("changing the project id", p.call(admin, http.MethodPut, crmAPI+"/projects/project-a", map[string]any{"projectId": "project-z"}),
			http.StatusBadRequest, "INVALID_ARGUMENT")
		p.want("restore", p.call(admin, http.MethodPut, crmAPI+"/projects/project-a", map[string]any{"name": "Renamed", "labels": map[string]string{"env": "dev"}}),
			http.StatusOK, "")

		active := p.call(admin, http.MethodGet, crmAPI+"/projects?filter=lifecycleState:ACTIVE", nil)
		if projects, _ := active.body["projects"].([]any); len(projects) != 3 {
			t.Errorf("administrator lists %d active projects, want 3: %v", len(projects), active.body)
		}
		filtered := p.call(admin, http.MethodGet, crmAPI+"/projects?filter="+url.QueryEscape("lifecycleState:ACTIVE labels.env:dev"), nil)
		if projects, _ := filtered.body["projects"].([]any); len(projects) != 1 {
			t.Errorf("filtered list: %v", filtered.body)
		}
		p.want("unsupported filter", p.call(admin, http.MethodGet, crmAPI+"/projects?filter=createTime:2026", nil), http.StatusBadRequest, "INVALID_ARGUMENT")
	})

	t.Run("folders", func(t *testing.T) {
		created := p.call(admin, http.MethodPost, "/cloudresourcemanager/v3/folders", map[string]any{"displayName": "Team", "parent": "organizations/0"})
		response, _ := created.body["response"].(map[string]any)
		name, _ := response["name"].(string)
		if created.status != http.StatusOK || !strings.HasPrefix(name, "folders/") {
			t.Fatalf("create a folder: %d %v", created.status, created.body)
		}
		inFolder := p.call(admin, http.MethodPost, crmAPI+"/projects",
			map[string]any{"projectId": "project-f", "parent": map[string]any{"type": "folder", "id": strings.TrimPrefix(name, "folders/")}})
		p.want("a project in the folder", inFolder, http.StatusOK, "")
		p.want("a non-empty folder", p.call(admin, http.MethodDelete, "/cloudresourcemanager/v3/"+name, nil), http.StatusBadRequest, "FAILED_PRECONDITION")
		p.want("delete the project", p.call(admin, http.MethodDelete, crmAPI+"/projects/project-f", nil), http.StatusOK, "")
		listed := p.call(admin, http.MethodPost, crmAPI+"/organizations:search", map[string]any{"pageSize": 100})
		if organizations, _ := listed.body["organizations"].([]any); len(organizations) != 1 {
			t.Errorf("the administrator lists the organization: %d %v", listed.status, listed.body)
		}
	})

	ownerA := p.newAccountKey(admin, "project-a", "owner-a")
	viewerKey := p.newAccountKey(admin, "project-a", "viewer")
	p.want("bind owner", p.bind(admin, "roles/owner", ownerA.ClientEmail), http.StatusOK, "")
	owner := p.token(ownerA)
	p.want("bind viewer", p.bind(owner, "roles/viewer", viewerKey.ClientEmail), http.StatusOK, "")
	viewer := p.token(viewerKey)
	accountsA := iamAPI + "/projects/project-a/serviceAccounts"

	t.Run("service accounts", func(t *testing.T) {
		p.want("duplicate", p.call(owner, http.MethodPost, accountsA, map[string]any{"accountId": "viewer"}), http.StatusConflict, "ALREADY_EXISTS")
		p.want("invalid id", p.call(owner, http.MethodPost, accountsA, map[string]any{"accountId": "x"}), http.StatusBadRequest, "INVALID_ARGUMENT")
		created := p.call(owner, http.MethodPost, accountsA, map[string]any{"accountId": "builder", "serviceAccount": map[string]any{"displayName": "Builder"}})
		if created.body["email"] != "builder@project-a.iam.gserviceaccount.com" || created.body["uniqueId"] == nil ||
			created.body["name"] != "projects/project-a/serviceAccounts/builder@project-a.iam.gserviceaccount.com" {
			t.Errorf("create: %v", created.body)
		}
		builder := accountsA + "/builder@project-a.iam.gserviceaccount.com"

		wildcard := p.call(viewer, http.MethodGet, iamAPI+"/projects/-/serviceAccounts/builder@project-a.iam.gserviceaccount.com", nil)
		if wildcard.status != http.StatusOK || wildcard.body["displayName"] != "Builder" {
			t.Errorf("get through the wildcard project: %d %v", wildcard.status, wildcard.body)
		}
		byID := p.call(viewer, http.MethodGet, accountsA+"/"+created.body["uniqueId"].(string), nil)
		p.want("get by unique id", byID, http.StatusOK, "")

		patched := p.call(owner, http.MethodPatch, builder, map[string]any{
			"serviceAccount": map[string]any{"displayName": "ignored", "description": "builds things"}, "updateMask": "description",
		})
		if patched.body["description"] != "builds things" || patched.body["displayName"] != "Builder" {
			t.Errorf("patch: %v", patched.body)
		}
		p.want("patch without mask", p.call(owner, http.MethodPatch, builder, map[string]any{}), http.StatusBadRequest, "INVALID_ARGUMENT")

		firstPage := p.call(viewer, http.MethodGet, accountsA+"?pageSize=2", nil)
		accounts, _ := firstPage.body["accounts"].([]any)
		pageToken, _ := firstPage.body["nextPageToken"].(string)
		if len(accounts) != 2 || pageToken == "" {
			t.Fatalf("first page: %v", firstPage.body)
		}
		secondPage := p.call(viewer, http.MethodGet, accountsA+"?pageSize=2&pageToken="+pageToken, nil)
		if rest, _ := secondPage.body["accounts"].([]any); len(rest) != 1 || secondPage.body["nextPageToken"] != nil {
			t.Errorf("second page: %v", secondPage.body)
		}
		p.want("invalid page token", p.call(viewer, http.MethodGet, accountsA+"?pageToken=bogus", nil), http.StatusBadRequest, "INVALID_ARGUMENT")

		p.want("delete", p.call(owner, http.MethodDelete, builder, nil), http.StatusOK, "")
		p.want("get deleted", p.call(owner, http.MethodGet, builder, nil), http.StatusNotFound, "NOT_FOUND")
	})

	t.Run("keys", func(t *testing.T) {
		keysPath := accountsA + "/" + viewerKey.ClientEmail + "/keys"
		keyPath := keysPath + "/" + viewerKey.PrivateKeyID
		listed := p.call(viewer, http.MethodGet, keysPath, nil)
		raw, _ := json.Marshal(listed.body)
		if keys, _ := listed.body["keys"].([]any); len(keys) != 1 || bytes.Contains(raw, []byte("privateKeyData")) || bytes.Contains(raw, []byte("PRIVATE KEY")) {
			t.Errorf("list keys: %s", raw)
		}
		certificate := p.call(viewer, http.MethodGet, keyPath+"?publicKeyType=TYPE_X509_PEM_FILE", nil)
		data, _ := certificate.body["publicKeyData"].(string)
		if pemBytes, _ := base64.StdEncoding.DecodeString(data); !bytes.HasPrefix(pemBytes, []byte("-----BEGIN CERTIFICATE-----")) {
			t.Errorf("certificate: %v", certificate.body)
		}
		rawKey := p.call(viewer, http.MethodGet, keyPath+"?publicKeyType=TYPE_RAW_PUBLIC_KEY", nil)
		data, _ = rawKey.body["publicKeyData"].(string)
		if pemBytes, _ := base64.StdEncoding.DecodeString(data); !bytes.HasPrefix(pemBytes, []byte("-----BEGIN PUBLIC KEY-----")) {
			t.Errorf("raw public key: %v", rawKey.body)
		}
		if plain := p.call(viewer, http.MethodGet, keyPath, nil); plain.body["publicKeyData"] != nil || plain.body["privateKeyData"] != nil {
			t.Errorf("get key leaks material: %v", plain.body)
		}
		p.want("viewer creates a key", p.call(viewer, http.MethodPost, keysPath, nil), http.StatusForbidden, "PERMISSION_DENIED")
		p.want("pkcs12", p.call(owner, http.MethodPost, keysPath, map[string]any{"privateKeyType": "TYPE_PKCS12_FILE"}), http.StatusNotImplemented, "UNIMPLEMENTED")
	})

	t.Run("policy and enforcement", func(t *testing.T) {
		policyPath := crmAPI + "/projects/project-a"
		p.want("viewer creates", p.call(viewer, http.MethodPost, accountsA, map[string]any{"accountId": "intruder"}), http.StatusForbidden, "PERMISSION_DENIED")
		p.want("the refused creation changed nothing",
			p.call(owner, http.MethodGet, accountsA+"/intruder@project-a.iam.gserviceaccount.com", nil), http.StatusNotFound, "NOT_FOUND")
		p.want("viewer sets policy", p.call(viewer, http.MethodPost, policyPath+":setIamPolicy", map[string]any{"policy": map[string]any{}}), http.StatusForbidden, "PERMISSION_DENIED")
		p.want("cross-project read", p.call(owner, http.MethodGet, iamAPI+"/projects/project-b/serviceAccounts", nil), http.StatusForbidden, "PERMISSION_DENIED")
		p.want("project without access", p.call(owner, http.MethodGet, crmAPI+"/projects/project-b", nil), http.StatusForbidden, "PERMISSION_DENIED")
		p.want("project that does not exist", p.call(owner, http.MethodGet, crmAPI+"/projects/ghost-project", nil), http.StatusForbidden, "PERMISSION_DENIED")
		p.want("owner creates a project", p.call(owner, http.MethodPost, crmAPI+"/projects", map[string]any{"projectId": "project-d"}), http.StatusForbidden, "PERMISSION_DENIED")

		visible := p.call(viewer, http.MethodGet, crmAPI+"/projects", nil)
		if projects, _ := visible.body["projects"].([]any); len(projects) != 1 || projects[0].(map[string]any)["projectId"] != "project-a" {
			t.Errorf("viewer lists %v", visible.body)
		}

		tested := p.call(viewer, http.MethodPost, policyPath+":testIamPermissions", map[string]any{
			"permissions": []string{"iam.serviceAccounts.get", "iam.serviceAccounts.create"},
		})
		if granted, _ := tested.body["permissions"].([]any); len(granted) != 1 || granted[0] != "iam.serviceAccounts.get" {
			t.Errorf("testIamPermissions: %v", tested.body)
		}

		stale := p.call(owner, http.MethodPost, policyPath+":getIamPolicy", map[string]any{"options": map[string]any{"requestedPolicyVersion": 3}})
		if stale.body["etag"] == nil || stale.body["version"] != float64(1) {
			t.Fatalf("getIamPolicy: %v", stale.body)
		}
		p.want("bind an account that does not exist", p.bind(owner, "roles/editor", "ghost-sa@project-a.iam.gserviceaccount.com"),
			http.StatusBadRequest, "INVALID_ARGUMENT")
		p.want("bind another account", p.bind(owner, "roles/iam.serviceAccountUser", viewerKey.ClientEmail), http.StatusOK, "")
		p.want("stale etag", p.call(owner, http.MethodPost, policyPath+":setIamPolicy", map[string]any{"policy": stale.body}), http.StatusConflict, "ABORTED")

		withUser := p.call(owner, http.MethodPost, policyPath+":getIamPolicy", nil)
		bindings, _ := withUser.body["bindings"].([]any)
		withUser.body["bindings"] = append(bindings, map[string]any{"role": "roles/editor", "members": []string{"user:someone@example.com"}})
		storedPolicy := p.call(owner, http.MethodPost, policyPath+":setIamPolicy", map[string]any{"policy": withUser.body})
		raw, _ := json.Marshal(storedPolicy.body)
		if storedPolicy.status != http.StatusOK || !bytes.Contains(raw, []byte(`"user:someone@example.com"`)) || bytes.Contains(raw, []byte("memberIds")) {
			t.Errorf("a user: member is not stored as written: %s", raw)
		}

		current := p.call(owner, http.MethodPost, policyPath+":getIamPolicy", nil)
		conditional := map[string]any{"etag": current.body["etag"], "bindings": []any{map[string]any{
			"role": "roles/viewer", "members": []string{"user:someone@example.com"}, "condition": map[string]any{"expression": "true"},
		}}}
		p.want("conditional binding", p.call(owner, http.MethodPost, policyPath+":setIamPolicy", map[string]any{"policy": conditional}), http.StatusBadRequest, "INVALID_ARGUMENT")
		unknownRole := map[string]any{"bindings": []any{map[string]any{"role": "roles/compute.admin", "members": []string{"user:someone@example.com"}}}}
		p.want("unknown role", p.call(owner, http.MethodPost, policyPath+":setIamPolicy", map[string]any{"policy": unknownRole}), http.StatusBadRequest, "INVALID_ARGUMENT")
	})

	t.Run("a recreated account inherits nothing", func(t *testing.T) {
		first := p.newAccountKey(owner, "project-a", "phoenix")
		p.want("bind", p.bind(owner, "roles/viewer", first.ClientEmail), http.StatusOK, "")
		firstToken := p.token(first)
		p.want("first incarnation", p.call(firstToken, http.MethodGet, accountsA, nil), http.StatusOK, "")

		// The account is removed behind the API's back, which leaves its key in place, as an
		// interrupted deletion would.
		orphaned := &v1alpha1.IAMServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: "cloud-project-a", Name: "phoenix"}}
		if err := p.env.Client.Delete(ctx, orphaned); err != nil {
			t.Fatal(err)
		}
		recreated := p.call(owner, http.MethodPost, accountsA, map[string]any{"accountId": "phoenix"})
		p.want("recreate", recreated, http.StatusOK, "")

		p.want("token of the deleted account", p.call(firstToken, http.MethodGet, accountsA, nil), http.StatusUnauthorized, "UNAUTHENTICATED")
		if reply := p.exchange(p.assertion(first)); reply.body["error"] != "invalid_grant" {
			t.Errorf("the key of the deleted account still buys a token: %v", reply.body)
		}
		second := p.call(owner, http.MethodPost, accountsA+"/"+first.ClientEmail+"/keys", nil)
		data, _ := second.body["privateKeyData"].(string)
		rawKey, _ := base64.StdEncoding.DecodeString(data)
		secondToken := p.token(parseKeyFile(t, rawKey))
		p.want("the new account does not hold the old binding", p.call(secondToken, http.MethodGet, accountsA, nil), http.StatusForbidden, "PERMISSION_DENIED")
	})

	t.Run("revocation", func(t *testing.T) {
		account := accountsA + "/" + viewerKey.ClientEmail
		p.want("disable", p.call(owner, http.MethodPost, account+":disable", nil), http.StatusOK, "")
		p.want("token of a disabled account", p.call(viewer, http.MethodGet, accountsA, nil), http.StatusUnauthorized, "UNAUTHENTICATED")
		if reply := p.exchange(p.assertion(viewerKey)); reply.body["error"] != "invalid_grant" {
			t.Errorf("exchange for a disabled account: %v", reply.body)
		}
		p.want("enable", p.call(owner, http.MethodPost, account+":enable", nil), http.StatusOK, "")
		p.want("token after enabling", p.call(viewer, http.MethodGet, accountsA, nil), http.StatusOK, "")
		p.want("delete key", p.call(owner, http.MethodDelete, account+"/keys/"+viewerKey.PrivateKeyID, nil), http.StatusOK, "")
		p.want("token of a deleted key", p.call(viewer, http.MethodGet, accountsA, nil), http.StatusUnauthorized, "UNAUTHENTICATED")
	})

	t.Run("a second replica accepts the token", func(t *testing.T) {
		replica, err := wiring.NewGateway(ctx, p.env.Client, p.config)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodGet, iamAPI+"/roles", nil)
		request.Header.Set("Authorization", "Bearer "+admin)
		recorder := httptest.NewRecorder()
		replica.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Errorf("replica answered %d: %s", recorder.Code, recorder.Body)
		}
	})

	t.Run("project deletion", func(t *testing.T) {
		p.want("viewer of nothing deletes", p.call(owner, http.MethodDelete, crmAPI+"/projects/project-b", nil), http.StatusForbidden, "PERMISSION_DENIED")
		p.want("delete", p.call(owner, http.MethodDelete, crmAPI+"/projects/project-a", nil), http.StatusOK, "")
		p.want("credential of a deleted project", p.call(owner, http.MethodGet, accountsA, nil), http.StatusUnauthorized, "UNAUTHENTICATED")
		if pending := p.call(admin, http.MethodGet, crmAPI+"/projects/project-a", nil); pending.status == http.StatusOK && pending.body["lifecycleState"] != "DELETE_REQUESTED" {
			t.Errorf("project being deleted: %v", pending.body)
		}
		if err := p.env.FinalizeNamespace(ctx, "cloud-project-a"); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if p.call(admin, http.MethodGet, crmAPI+"/projects/project-a", nil).status == http.StatusNotFound {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Error("the project still exists after its namespace is gone")
	})
}

func TestReadinessFailsWithoutTheClusterAPI(t *testing.T) {
	unreachable, err := client.New(&rest.Config{Host: "127.0.0.1:1", Timeout: time.Second}, client.Options{Scheme: kube.NewScheme()})
	if err != nil {
		t.Fatal(err)
	}
	router := &httpapi.Router{Ready: wiring.ClusterReachable(unreachable)}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "UNAVAILABLE") {
		t.Errorf("readyz answered %d: %s", recorder.Code, recorder.Body)
	}
	if strings.Contains(recorder.Body.String(), "127.0.0.1") {
		t.Errorf("readiness leaks internal detail: %s", recorder.Body)
	}
	live := httptest.NewRecorder()
	router.ServeHTTP(live, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if live.Code != http.StatusOK {
		t.Errorf("healthz answered %d", live.Code)
	}
}
