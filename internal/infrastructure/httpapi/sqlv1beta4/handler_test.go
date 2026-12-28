package sqlv1beta4_test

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
	appsql "github.com/ricofehr/cloud-in-k8s/internal/application/sql"
	computedomain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	domainiam "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	rmdomain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/sqlv1beta4"
)

const (
	project   = "demo-project"
	instances = "/v1beta4/projects/" + project + "/instances"
	root      = "http://gateway.example.com"
)

var (
	ctx      = context.Background()
	owner    = auth.Principal{Email: "owner@demo-project.iam.gserviceaccount.com", UniqueID: "100000000000000000001"}
	viewer   = auth.Principal{Email: "viewer@demo-project.iam.gserviceaccount.com", UniqueID: "100000000000000000002"}
	stranger = auth.Principal{Email: "stranger@demo-project.iam.gserviceaccount.com", UniqueID: "100000000000000000003"}
)

type harness struct {
	t         *testing.T
	handler   *sqlv1beta4.Handler
	instances *apptest.ComputeStore[domain.Instance]
	runs      *apptest.ComputeStore[domain.BackupRun]
	now       time.Time
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	memory := apptest.NewMemory()
	policy := domainiam.Policy{MemberIDs: map[string]string{}}
	for role, caller := range map[string]auth.Principal{"roles/owner": owner, "roles/cloudsql.viewer": viewer} {
		member := domainiam.ServiceAccountMember(caller.Email)
		policy.Bindings = append(policy.Bindings, domainiam.Binding{Role: role, Members: []string{member}})
		policy.MemberIDs[member] = caller.UniqueID
	}
	memory.SetAdminPolicy(policy)
	must(memory.Projects.Create(ctx, rmdomain.Project{ID: project}))
	memory.Activate(project)
	h := &harness{
		t: t, instances: apptest.NewSQLInstanceStore(), runs: apptest.NewSQLBackupRunStore(),
		now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
	}
	nextID := uint64(7000)
	h.handler = &sqlv1beta4.Handler{
		ExternalURL: root,
		SQL: &appsql.Service{
			Instances: h.instances, Databases: apptest.NewSQLDatabaseStore(), Users: apptest.NewSQLUserStore(), BackupRuns: h.runs,
			Now: func() time.Time { return h.now },
			Catalog: domain.Catalog{
				Versions: []string{"POSTGRES_16", "POSTGRES_17"},
				Tiers: []domain.Tier{
					{Name: "db-f1-micro", MilliCPU: 1000, RAMBytes: 645922816, DiskQuotaGB: 3070},
					{Name: "db-g1-small", MilliCPU: 1000, RAMBytes: 1745879040, DiskQuotaGB: 3070},
				},
				Flags: []domain.Flag{
					{Name: "max_connections", Type: domain.FlagInteger, Min: 14, Max: 262143, RequiresRestart: true},
					{Name: "log_connections", Type: domain.FlagBoolean},
					{Name: "io_method", Type: domain.FlagEnum, Allowed: []string{"sync", "worker"}, Versions: []string{"POSTGRES_17"}},
				},
				Capabilities: domain.Capabilities{Backups: true, PrivateIP: true, PublicIP: true},
			},
			InstanceQuota: 3,
			Topology:      computedomain.Topology{Regions: []computedomain.Region{{Name: "us-central1"}}},
			Authorizer:    &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy},
			NewID:         func() (uint64, error) { nextID++; return nextID, nil },
		},
	}
	return h
}

type response struct {
	status int
	body   map[string]any
}

func (r response) at(path ...string) any {
	var current any = r.body
	for _, key := range path {
		switch node := current.(type) {
		case map[string]any:
			current = node[key]
		default:
			return nil
		}
	}
	return current
}

func (r response) str(path ...string) string {
	value, _ := r.at(path...).(string)
	return value
}

func (h *harness) call(caller auth.Principal, method, path, body string) response {
	h.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request = request.WithContext(auth.WithPrincipal(request.Context(), caller))
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, request)
	decoded := response{status: recorder.Code}
	if err := json.Unmarshal(recorder.Body.Bytes(), &decoded.body); err != nil {
		h.t.Fatalf("%s %s: response is not a JSON object: %s", method, path, recorder.Body.String())
	}
	return decoded
}

func (h *harness) ok(method, path, body string) response {
	h.t.Helper()
	got := h.call(owner, method, path, body)
	if got.status != http.StatusOK {
		h.t.Fatalf("%s %s: HTTP %d: %v", method, path, got.status, got.body)
	}
	return got
}

func (h *harness) want(name string, got response, status int, reason string) {
	h.t.Helper()
	if got.status != status {
		h.t.Errorf("%s: got HTTP %d with %v, want HTTP %d", name, got.status, got.body, status)
	}
	if reason == "" {
		return
	}
	reported, _ := got.at("error", "errors").([]any)
	if len(reported) != 1 || reported[0].(map[string]any)["reason"] != reason {
		h.t.Errorf("%s: error %v, want the reason %s", name, got.body["error"], reason)
	}
}

// poll reads an operation the way clients do, by the link it carries.
func (h *harness) poll(op response) response {
	h.t.Helper()
	path := strings.TrimPrefix(op.str("selfLink"), root+"/sql")
	return h.ok(http.MethodGet, path, "")
}

const insertBody = `{
  "name": "db1", "region": "us-central1", "databaseVersion": "POSTGRES_17",
  "settings": {
    "tier": "db-f1-micro", "diskAutoresize": true, "maintenanceWindow": {"day": 7, "hour": 3},
    "ipConfiguration": {"ipv4Enabled": true, "enableGoogleMlIntegration": false},
    "databaseFlags": [{"name": "max_connections", "value": "200"}]
  }
}`

func (h *harness) insert() {
	h.t.Helper()
	h.ok(http.MethodPost, instances, insertBody)
	h.instances.Reconcile(project, "", "db1", func(i *domain.Instance) {
		i.State, i.GCEZone = domain.StateRunnable, "us-central1-a"
		i.IPAddresses = []domain.IPAddress{{Type: domain.AddressPrimary, Address: "203.0.113.20"}}
	})
}

func TestInstanceRoundTrip(t *testing.T) {
	h := newHarness(t)
	op := h.ok(http.MethodPost, instances, insertBody)
	if op.str("kind") != "sql#operation" || op.str("operationType") != "CREATE" || op.str("status") != "RUNNING" ||
		op.str("targetId") != "db1" || op.str("targetProject") != project || op.str("user") != owner.Email ||
		op.str("targetLink") != root+"/sql"+instances+"/db1" {
		t.Errorf("insert operation: %v", op.body)
	}

	pending := h.ok(http.MethodGet, instances+"/db1", "")
	if pending.str("state") != "PENDING_CREATE" {
		t.Errorf("state before the platform acted: %s", pending.str("state"))
	}
	if h.poll(op).str("status") != "RUNNING" {
		t.Error("the operation is done before the instance is ready")
	}
	h.instances.Reconcile(project, "", "db1", func(i *domain.Instance) {
		i.State, i.GCEZone = domain.StateRunnable, "us-central1-a"
		i.IPAddresses = []domain.IPAddress{{Type: domain.AddressPrimary, Address: "203.0.113.20"}}
		i.ServerCA = &domain.ServerCACert{Cert: "PEM", CommonName: "ca"}
	})
	if h.poll(op).str("status") != "DONE" || h.poll(op).at("error") != nil {
		t.Errorf("the operation after reconciliation: %v", h.poll(op).body)
	}

	got := h.ok(http.MethodGet, instances+"/db1", "")
	checks := map[string]string{
		"kind": "sql#instance", "state": "RUNNABLE", "name": "db1", "project": project, "region": "us-central1",
		"databaseVersion": "POSTGRES_17", "backendType": "SECOND_GEN", "instanceType": "CLOUD_SQL_INSTANCE",
		"connectionName": project + ":us-central1:db1", "gceZone": "us-central1-a", "selfLink": root + "/sql" + instances + "/db1",
	}
	for key, want := range checks {
		if got.str(key) != want {
			t.Errorf("%s = %q, want %q", key, got.str(key), want)
		}
	}
	settings := map[string]string{
		"kind": "sql#settings", "settingsVersion": "1", "tier": "db-f1-micro", "dataDiskSizeGb": "10",
		"availabilityType": "ZONAL", "activationPolicy": "ALWAYS", "pricingPlan": "PER_USE",
	}
	for key, want := range settings {
		if got.str("settings", key) != want {
			t.Errorf("settings.%s = %q, want %q", key, got.str("settings", key), want)
		}
	}
	if got.at("settings", "diskAutoresize") != true || got.at("settings", "maintenanceWindow", "hour") != float64(3) ||
		got.at("settings", "ipConfiguration", "enableGoogleMlIntegration") != false ||
		got.at("settings", "ipConfiguration", "ipv4Enabled") != true || got.at("settings", "storageAutoResize") != true ||
		got.at("settings", "deletionProtectionEnabled") != false {
		t.Errorf("settings: %v", got.at("settings"))
	}
	flags, _ := got.at("settings", "databaseFlags").([]any)
	if len(flags) != 1 || flags[0].(map[string]any)["value"] != "200" {
		t.Errorf("flags: %v", flags)
	}
	addresses, _ := got.at("ipAddresses").([]any)
	if len(addresses) != 1 || addresses[0].(map[string]any)["ipAddress"] != "203.0.113.20" || got.str("serverCaCert", "cert") != "PEM" {
		t.Errorf("addresses: %v, certificate: %v", addresses, got.at("serverCaCert"))
	}

	listed := h.ok(http.MethodGet, instances, "")
	items, _ := listed.at("items").([]any)
	if listed.str("kind") != "sql#instancesList" || len(items) != 1 {
		t.Errorf("list: %v", listed.body)
	}
	empty := h.ok(http.MethodGet, instances+"?maxResults=1", "")
	if empty.at("nextPageToken") != nil {
		t.Errorf("one instance on a page of one: %v", empty.body)
	}

	deleted := h.ok(http.MethodDelete, instances+"/db1", "")
	if deleted.str("operationType") != "DELETE" {
		t.Errorf("delete operation: %v", deleted.body)
	}
}

func TestInsertRefusals(t *testing.T) {
	h := newHarness(t)
	with := func(extra string) string {
		return strings.Replace(insertBody, `"name": "db1",`, `"name": "db1", `+extra+`,`, 1)
	}
	withSettings := func(extra string) string {
		return strings.Replace(insertBody, `"tier": "db-f1-micro",`, `"tier": "db-f1-micro", `+extra+`,`, 1)
	}
	for name, body := range map[string]string{
		"customer managed key": with(`"diskEncryptionConfiguration": {"kmsKeyName": "k"}`),
		"replica":              with(`"replicaConfiguration": {"failoverTarget": true}`),
		"root password":        with(`"rootPassword": "x"`),
		"private service connect": strings.Replace(insertBody, `"ipv4Enabled": true,`,
			`"ipv4Enabled": true, "pscConfig": {"pscEnabled": true},`, 1),
		"password policy":     withSettings(`"passwordValidationPolicy": {"enablePasswordPolicy": true}`),
		"connector required":  withSettings(`"connectorEnforcement": "REQUIRED"`),
		"data api":            withSettings(`"dataApiAccess": "ALLOW_DATA_API"`),
		"connection pooling":  withSettings(`"connectionPoolConfig": {"connectionPoolingEnabled": true}`),
		"other engine":        strings.Replace(insertBody, "POSTGRES_17", "MYSQL_8_0", 1),
		"unknown tier":        strings.Replace(insertBody, "db-f1-micro", "db-custom-1-3840", 1),
		"settings not object": strings.Replace(insertBody, `"settings": {`, `"settings": [1], "ignored": {`, 1),
	} {
		h.want(name, h.call(owner, http.MethodPost, instances, body), http.StatusBadRequest, "invalid")
	}
	if got := h.call(owner, http.MethodPost, instances, "{"); got.status != http.StatusBadRequest {
		t.Errorf("a body that is not JSON: %v", got.body)
	}

	h.ok(http.MethodPost, instances, insertBody)
	h.want("duplicate", h.call(owner, http.MethodPost, instances, insertBody), http.StatusConflict, "instanceAlreadyExists")
}

func TestPatchAndUpdate(t *testing.T) {
	h := newHarness(t)
	h.insert()

	patched := h.ok(http.MethodPatch, instances+"/db1",
		`{"settings": {"settingsVersion": "1", "tier": "db-g1-small", "ipConfiguration": {"authorizedNetworks": [{"value": "203.0.113.0/24", "name": "office"}]}}}`)
	if patched.str("operationType") != "UPDATE" {
		t.Errorf("patch operation: %v", patched.body)
	}
	got := h.ok(http.MethodGet, instances+"/db1", "")
	networks, _ := got.at("settings", "ipConfiguration", "authorizedNetworks").([]any)
	if got.str("settings", "tier") != "db-g1-small" || got.str("settings", "settingsVersion") != "2" ||
		got.at("settings", "ipConfiguration", "ipv4Enabled") != true || len(networks) != 1 ||
		got.at("settings", "ipConfiguration", "enableGoogleMlIntegration") != false || got.at("settings", "diskAutoresize") != true {
		t.Errorf("patched settings: %v", got.at("settings"))
	}
	if flags, _ := got.at("settings", "databaseFlags").([]any); len(flags) != 1 {
		t.Errorf("a patch without flags dropped them: %v", flags)
	}

	h.ok(http.MethodPatch, instances+"/db1", `{"settings": {"databaseFlags": null, "diskAutoresize": null, "dataDiskSizeGb": 20}}`)
	got = h.ok(http.MethodGet, instances+"/db1", "")
	if got.at("settings", "databaseFlags") != nil || got.str("settings", "dataDiskSizeGb") != "20" || got.at("settings", "maintenanceWindow") == nil {
		t.Errorf("settings after removing the flags: %v", got.at("settings"))
	}

	h.want("stale version", h.call(owner, http.MethodPatch, instances+"/db1", `{"settings": {"settingsVersion": "1", "tier": "db-f1-micro"}}`),
		http.StatusConflict, "conflict")
	h.want("shrink", h.call(owner, http.MethodPatch, instances+"/db1", `{"settings": {"dataDiskSizeGb": 10}}`), http.StatusBadRequest, "invalid")
	h.want("other version", h.call(owner, http.MethodPatch, instances+"/db1", `{"databaseVersion": "POSTGRES_16"}`), http.StatusBadRequest, "invalid")
	h.want("unsupported feature", h.call(owner, http.MethodPatch, instances+"/db1", `{"settings": {"connectorEnforcement": "REQUIRED"}}`),
		http.StatusBadRequest, "invalid")

	h.want("update without settings", h.call(owner, http.MethodPut, instances+"/db1", `{"name": "db1"}`), http.StatusBadRequest, "invalid")
	h.want("update without a version", h.call(owner, http.MethodPut, instances+"/db1", `{"settings": {"tier": "db-f1-micro", "dataDiskSizeGb": "20"}}`),
		http.StatusConflict, "conflict")
	h.ok(http.MethodPut, instances+"/db1", `{"settings": {"settingsVersion": "3", "tier": "db-f1-micro", "dataDiskSizeGb": "20", "deletionProtectionEnabled": true}}`)
	got = h.ok(http.MethodGet, instances+"/db1", "")
	if got.str("settings", "tier") != "db-f1-micro" || got.at("settings", "deletionProtectionEnabled") != true ||
		got.at("settings", "maintenanceWindow") != nil || got.str("settings", "settingsVersion") != "4" {
		t.Errorf("updated settings: %v", got.at("settings"))
	}
	h.want("protected", h.call(owner, http.MethodDelete, instances+"/db1", ""), http.StatusBadRequest, "invalidState")
}

func TestRestartAndConnect(t *testing.T) {
	h := newHarness(t)
	h.insert()
	if op := h.ok(http.MethodPost, instances+"/db1/restart", ""); op.str("operationType") != "RESTART" || op.str("targetId") != "db1" {
		t.Errorf("restart operation: %v", op.body)
	}
	connect := h.ok(http.MethodGet, instances+"/db1/connectSettings", "")
	addresses, _ := connect.at("ipAddresses").([]any)
	if connect.str("kind") != "sql#connectSettings" || connect.str("region") != "us-central1" || len(addresses) != 1 ||
		connect.str("databaseVersion") != "POSTGRES_17" || connect.at("pscEnabled") != false {
		t.Errorf("connect settings: %v", connect.body)
	}
	h.want("restart of a missing instance", h.call(owner, http.MethodPost, instances+"/ghost/restart", ""), http.StatusNotFound, "notFound")
}

func TestDatabases(t *testing.T) {
	h := newHarness(t)
	h.insert()
	base := instances + "/db1/databases"
	if op := h.ok(http.MethodPost, base, `{"name": "app"}`); op.str("operationType") != "CREATE_DATABASE" || op.str("targetId") != "db1" {
		t.Errorf("insert operation: %v", op.body)
	}
	got := h.ok(http.MethodGet, base+"/app", "")
	if got.str("kind") != "sql#database" || got.str("charset") != "UTF8" || got.str("collation") != "en_US.UTF8" ||
		got.str("instance") != "db1" || got.str("project") != project || got.str("selfLink") != root+"/sql"+base+"/app" {
		t.Errorf("database: %v", got.body)
	}
	listed := h.ok(http.MethodGet, base, "")
	items, _ := listed.at("items").([]any)
	if listed.str("kind") != "sql#databasesList" || len(items) != 2 || items[0].(map[string]any)["name"] != "postgres" {
		t.Errorf("list: %v", listed.body)
	}
	h.ok(http.MethodPatch, base+"/app", `{"charset": "UTF8"}`)
	h.ok(http.MethodPut, base+"/app", `{"name": "app", "collation": "en_US.UTF8"}`)
	h.want("collation", h.call(owner, http.MethodPatch, base+"/app", `{"collation": "C"}`), http.StatusBadRequest, "invalid")
	h.want("delete postgres", h.call(owner, http.MethodDelete, base+"/postgres", ""), http.StatusBadRequest, "invalid")
	h.want("duplicate", h.call(owner, http.MethodPost, base, `{"name": "app"}`), http.StatusConflict, "conflict")
	if op := h.ok(http.MethodDelete, base+"/app", ""); op.str("operationType") != "DELETE_DATABASE" {
		t.Errorf("delete operation: %v", op.body)
	}
	h.want("missing", h.call(owner, http.MethodGet, base+"/app", ""), http.StatusNotFound, "notFound")
}

func TestUsers(t *testing.T) {
	h := newHarness(t)
	h.insert()
	base := instances + "/db1/users"
	if op := h.ok(http.MethodPost, base, `{"name": "app", "password": "s3cret-passw0rd"}`); op.str("operationType") != "CREATE_USER" {
		t.Errorf("insert operation: %v", op.body)
	}
	got := h.ok(http.MethodGet, base+"/app", "")
	if got.str("kind") != "sql#user" || got.str("name") != "app" || got.str("type") != "BUILT_IN" || got.str("instance") != "db1" ||
		got.at("password") != nil {
		t.Errorf("user: %v", got.body)
	}
	listed := h.ok(http.MethodGet, base, "")
	items, _ := listed.at("items").([]any)
	if listed.str("kind") != "sql#usersList" || len(items) != 2 {
		t.Errorf("list: %v", listed.body)
	}
	for _, item := range items {
		if _, leaked := item.(map[string]any)["password"]; leaked {
			t.Errorf("a listed user carries a password: %v", item)
		}
	}
	if op := h.ok(http.MethodPut, base+"?name=app&host=", `{"name": "app", "password": "an0ther-passw0rd"}`); op.str("operationType") != "UPDATE_USER" {
		t.Errorf("update operation: %v", op.body)
	}
	h.want("update without a name", h.call(owner, http.MethodPut, base, `{"password": "x"}`), http.StatusBadRequest, "invalid")
	h.want("update postgres", h.call(owner, http.MethodPut, base+"?name=postgres", `{"password": "x"}`), http.StatusBadRequest, "invalid")
	h.want("delete without a name", h.call(owner, http.MethodDelete, base, ""), http.StatusBadRequest, "invalid")
	if op := h.ok(http.MethodDelete, base+"?name=app", ""); op.str("operationType") != "DELETE_USER" {
		t.Errorf("delete operation: %v", op.body)
	}
	h.want("missing", h.call(owner, http.MethodGet, base+"/app", ""), http.StatusNotFound, "notFound")
}

func TestTiersAndFlags(t *testing.T) {
	h := newHarness(t)
	tiers := h.ok(http.MethodGet, "/v1beta4/projects/"+project+"/tiers", "")
	items, _ := tiers.at("items").([]any)
	first, _ := items[0].(map[string]any)
	regions, _ := first["region"].([]any)
	if tiers.str("kind") != "sql#tiersList" || len(items) != 2 || first["tier"] != "db-f1-micro" || first["RAM"] != "645922816" ||
		first["DiskQuota"] != "3070000000000" || first["kind"] != "sql#tier" || len(regions) != 1 || regions[0] != "us-central1" {
		t.Errorf("tiers: %v", tiers.body)
	}

	flags := h.call(stranger, http.MethodGet, "/v1beta4/flags", "")
	listed, _ := flags.at("items").([]any)
	if flags.status != http.StatusOK || flags.str("kind") != "sql#flagsList" || len(listed) != 3 {
		t.Fatalf("flags: %v", flags.body)
	}
	byName := map[string]map[string]any{}
	for _, item := range listed {
		byName[item.(map[string]any)["name"].(string)] = item.(map[string]any)
	}
	if byName["max_connections"]["type"] != "INTEGER" || byName["max_connections"]["minValue"] != "14" || byName["max_connections"]["maxValue"] != "262143" ||
		byName["max_connections"]["requiresRestart"] != true || byName["log_connections"]["type"] != "BOOLEAN" ||
		byName["io_method"]["type"] != "STRING" || len(byName["io_method"]["allowedStringValues"].([]any)) != 2 ||
		len(byName["io_method"]["appliesTo"].([]any)) != 1 {
		t.Errorf("flags: %v", byName)
	}
	sixteen := h.ok(http.MethodGet, "/v1beta4/flags?databaseVersion=POSTGRES_16", "")
	if items, _ := sixteen.at("items").([]any); len(items) != 2 {
		t.Errorf("flags of version 16: %v", sixteen.body)
	}
}

func TestOperationsList(t *testing.T) {
	h := newHarness(t)
	h.insert()
	h.ok(http.MethodPost, instances+"/db1/databases", `{"name": "app"}`)
	listed := h.ok(http.MethodGet, "/v1beta4/projects/"+project+"/operations?instance=db1", "")
	items, _ := listed.at("items").([]any)
	if listed.str("kind") != "sql#operationsList" || len(items) != 2 {
		t.Errorf("operations: %v", listed.body)
	}
	h.want("no instance", h.call(owner, http.MethodGet, "/v1beta4/projects/"+project+"/operations", ""), http.StatusBadRequest, "invalid")
	h.want("not an operation", h.call(owner, http.MethodGet, "/v1beta4/projects/"+project+"/operations/garbage", ""), http.StatusNotFound, "notFound")
}

func TestUnsupportedCalls(t *testing.T) {
	h := newHarness(t)
	h.insert()
	for method, paths := range map[string][]string{
		http.MethodPost: {
			instances + "/db1/failover",
			instances + "/db1/import", instances + "/db1/export", instances + "/db1/promoteReplica", instances + "/db1/sslCerts",
			instances + "/db1:stop", instances + "/db1:start", instances + "/db1:generateEphemeralCert",
			"/v1beta4/projects/" + project + "/operations/x/cancel", "/v1beta4/projects/" + project + "/backups",
		},
		http.MethodGet: {instances + "/db1/sslCerts"},
	} {
		for _, path := range paths {
			h.want(method+" "+path, h.call(owner, method, path, ""), http.StatusNotImplemented, "notImplemented")
		}
	}
	for method, path := range map[string]string{
		http.MethodGet:    "/v1beta4/projects/" + project + "/unknown",
		http.MethodDelete: "/v1beta4/flags",
		http.MethodPost:   "/v2/projects/" + project + "/instances",
	} {
		h.want(method+" "+path, h.call(owner, method, path, ""), http.StatusNotFound, "")
	}
}

func TestPermissions(t *testing.T) {
	h := newHarness(t)
	h.insert()
	h.want("stranger reads", h.call(stranger, http.MethodGet, instances+"/db1", ""), http.StatusForbidden, "forbidden")
	h.want("stranger inserts", h.call(stranger, http.MethodPost, instances, insertBody), http.StatusForbidden, "forbidden")
	if got := h.call(viewer, http.MethodGet, instances+"/db1", ""); got.status != http.StatusOK {
		t.Errorf("viewer reads: %v", got.body)
	}
	h.want("viewer deletes", h.call(viewer, http.MethodDelete, instances+"/db1", ""), http.StatusForbidden, "forbidden")
	h.want("viewer lists users", h.call(viewer, http.MethodGet, instances+"/db1/users", ""), http.StatusForbidden, "forbidden")
}

func TestWithoutBackend(t *testing.T) {
	h := newHarness(t)
	h.handler.SQL.Unavailable = "this installation has no SQL backend"
	for method, path := range map[string]string{
		http.MethodPost: instances, http.MethodGet: instances + "/db1",
	} {
		got := h.call(owner, method, path, insertBody)
		h.want(method+" "+path, got, http.StatusNotImplemented, "notImplemented")
		if !strings.Contains(got.str("error", "message"), "no SQL backend") {
			t.Errorf("%s %s: the message does not name the backend: %v", method, path, got.body)
		}
	}
	h.want("flags", h.call(owner, http.MethodGet, "/v1beta4/flags", ""), http.StatusNotImplemented, "notImplemented")
}

func TestRoutesAreServed(t *testing.T) {
	h := newHarness(t)
	for _, route := range sqlv1beta4.Routes() {
		got := h.call(owner, route.Method, route.Example(), "{}")
		if got.status == http.StatusNotFound && strings.Contains(got.str("error", "message"), "no method matches") {
			t.Errorf("%s %s is listed and not served", route.Method, route.Path)
		}
	}
}
