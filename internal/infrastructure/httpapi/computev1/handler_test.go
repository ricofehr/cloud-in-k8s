package computev1_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	domainiam "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/computev1"
)

const (
	base    = "https://cloud.example.test/compute/v1/projects/demo-project"
	project = "/v1/projects/demo-project"
	region  = project + "/regions/us-central1"
)

var (
	owner    = auth.Principal{Email: "owner@demo-project.iam.gserviceaccount.com", UniqueID: "100000000000000000001"}
	viewer   = auth.Principal{Email: "viewer@demo-project.iam.gserviceaccount.com", UniqueID: "100000000000000000002"}
	stranger = auth.Principal{Email: "stranger@demo-project.iam.gserviceaccount.com", UniqueID: "100000000000000000003"}
)

type harness struct {
	t           *testing.T
	handler     *computev1.Handler
	networks    *apptest.ComputeStore[domain.Network]
	subnetworks *apptest.ComputeStore[domain.Subnetwork]
	firewalls   *apptest.ComputeStore[domain.Firewall]
	routers     *apptest.ComputeStore[domain.Router]
	addresses   *apptest.ComputeStore[domain.Address]
	ranges      *apptest.ComputeStore[domain.GlobalAddress]
	connections *apptest.ComputeStore[servicenetworking.Connection]
	producers   *apptest.ComputeStore[servicenetworking.ProducerSubnetwork]
	disks       *apptest.ComputeStore[domain.Disk]
	instances   *apptest.ComputeStore[domain.Instance]
	images      apptest.ImageStatuses
	serial      apptest.SerialOutputs
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	memory := apptest.NewMemory()
	policy := domainiam.Policy{MemberIDs: map[string]string{}}
	for role, caller := range map[string]auth.Principal{"roles/owner": owner, "roles/viewer": viewer} {
		member := domainiam.ServiceAccountMember(caller.Email)
		policy.Bindings = append(policy.Bindings, domainiam.Binding{Role: role, Members: []string{member}})
		policy.MemberIDs[member] = caller.UniqueID
	}
	memory.SetAdminPolicy(policy)
	h := &harness{
		t: t, networks: apptest.NewNetworkStore(), subnetworks: apptest.NewSubnetworkStore(),
		firewalls: apptest.NewFirewallStore(), routers: apptest.NewRouterStore(), addresses: apptest.NewAddressStore(),
		disks: apptest.NewDiskStore(), images: apptest.ImageStatuses{},
		instances: apptest.NewInstanceStore(), serial: apptest.SerialOutputs{},
		ranges: apptest.NewGlobalAddressStore(), connections: apptest.NewConnectionStore(), producers: apptest.NewProducerSubnetworkStore(),
	}
	nextID := uint64(5000)
	h.handler = &computev1.Handler{
		ExternalURL: "https://cloud.example.test", WaitTimeout: 400 * time.Millisecond, WaitInterval: 20 * time.Millisecond,
		Compute: &compute.Service{
			Topology: domain.Topology{
				Regions: []domain.Region{
					{Name: "us-central1", Zones: []string{"us-central1-a"}, AutoSubnetRange: netip.MustParsePrefix("10.128.0.0/20")},
				},
				NetworkBackend: true,
				Catalog:        testCatalog(),
			},
			Networks: h.networks, Subnetworks: h.subnetworks, Firewalls: h.firewalls, Routers: h.routers, Addresses: h.addresses,
			GlobalAddresses: h.ranges, Connections: h.connections, ProducerSubnetworks: h.producers,
			Disks: h.disks, Images: h.images, Instances: h.instances, Serial: h.serial,
			Authorizer: &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy},
			NewID:      func() (uint64, error) { nextID++; return nextID, nil },
		},
	}
	return h
}

type response struct {
	status int
	body   map[string]any
}

// str reads a string at a path of nested object keys.
func (r response) str(path ...string) string {
	value, _ := r.at(path...).(string)
	return value
}

func (r response) at(path ...string) any {
	var current any = r.body
	for _, key := range path {
		object, isObject := current.(map[string]any)
		if !isObject {
			return nil
		}
		current = object[key]
	}
	return current
}

func (r response) items() []any {
	items, _ := r.body["items"].([]any)
	return items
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

// ok performs a call that must succeed.
func (h *harness) ok(method, path, body string) response {
	h.t.Helper()
	got := h.call(owner, method, path, body)
	if got.status != http.StatusOK {
		h.t.Fatalf("%s %s: HTTP %d: %v", method, path, got.status, got.body)
	}
	return got
}

func (h *harness) wantError(name string, got response, status int, reason string) {
	h.t.Helper()
	errors, _ := got.at("error", "errors").([]any)
	gotReason := ""
	if len(errors) == 1 {
		gotReason, _ = errors[0].(map[string]any)["reason"].(string)
	}
	if got.status != status || gotReason != reason || got.at("error", "code") != float64(status) {
		h.t.Errorf("%s: got HTTP %d with %v, want HTTP %d with reason %s", name, got.status, got.body, status, reason)
	}
}

func (h *harness) network(name string, auto bool) {
	h.t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "autoCreateSubnetworks": auto})
	h.ok(http.MethodPost, project+"/global/networks", string(body))
	h.networks.Reconcile("demo-project", "", name, nil)
}

func (h *harness) subnetwork(name, network, cidr string) {
	h.t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "network": network, "ipCidrRange": cidr})
	h.ok(http.MethodPost, region+"/subnetworks", string(body))
	h.subnetworks.Reconcile("demo-project", "us-central1", name, nil)
}

func TestRoutingAndPermissions(t *testing.T) {
	h := newHarness(t)
	for _, path := range []string{
		"/v2/projects/demo-project/regions", "/v1/demo-project/regions", project + "/global/instances",
		project + "/regions/us-central1/networks", project + "/global/subnetworks", project + "/zones/us-central1-a/instanceGroups",
		project + "/regions/us-central1/instances", project + "/zones/us-central1-a/instances/vm-1/unknownRead",
		project + "/global/networks/net-a/unknownAction", project + "/global/networks:custom",
	} {
		h.wantError("GET "+path, h.call(owner, http.MethodGet, path, ""), http.StatusNotFound, "notFound")
	}
	h.wantError("method without route", h.call(owner, http.MethodDelete, project+"/regions/us-central1", ""), http.StatusNotFound, "notFound")

	for _, path := range []string{
		"/regions", "/regions/us-central1", "/zones", "/zones/us-central1-a", "/global/networks", "/global/firewalls",
		"/regions/us-central1/subnetworks", "/regions/us-central1/routers", "/aggregated/subnetworks",
		"/regions/us-central1/addresses", "/aggregated/addresses",
	} {
		if got := h.call(viewer, http.MethodGet, project+path, ""); got.status != http.StatusOK {
			t.Errorf("viewer reading %s: HTTP %d: %v", path, got.status, got.body)
		}
		h.wantError("stranger reading "+path, h.call(stranger, http.MethodGet, project+path, ""), http.StatusForbidden, "forbidden")
	}
	h.wantError("viewer creating a network", h.call(viewer, http.MethodPost, project+"/global/networks", `{"name":"net-a"}`), http.StatusForbidden, "forbidden")
	if networks, _ := h.networks.List(t.Context(), "demo-project"); len(networks) != 0 {
		t.Error("a refused call must create nothing")
	}
	h.wantError("malformed body", h.call(owner, http.MethodPost, project+"/global/networks", `{"name":`), http.StatusBadRequest, "invalid")
	h.wantError("field of the wrong type", h.call(owner, http.MethodPost, project+"/global/networks", `{"name":7}`), http.StatusBadRequest, "invalid")
}

func TestRegionsAndZones(t *testing.T) {
	h := newHarness(t)
	regions := h.ok(http.MethodGet, project+"/regions?alt=json&prettyPrint=false", "")
	if regions.str("kind") != "compute#regionList" || len(regions.items()) != 1 || regions.str("selfLink") != base+"/regions" || regions.str("id") != "projects/demo-project/regions" {
		t.Errorf("region list: %v", regions.body)
	}
	one := h.ok(http.MethodGet, project+"/regions/us-central1", "")
	zones, _ := one.body["zones"].([]any)
	if one.str("status") != "UP" || one.str("selfLink") != base+"/regions/us-central1" || len(zones) != 1 || zones[0] != base+"/zones/us-central1-a" || one.str("id") == "" {
		t.Errorf("region: %v", one.body)
	}
	zone := h.ok(http.MethodGet, project+"/zones/us-central1-a", "")
	if zone.str("status") != "UP" || zone.str("region") != base+"/regions/us-central1" || zone.str("kind") != "compute#zone" {
		t.Errorf("zone: %v", zone.body)
	}
	if list := h.ok(http.MethodGet, project+"/zones", ""); len(list.items()) != 1 || list.str("kind") != "compute#zoneList" {
		t.Errorf("zone list: %v", list.body)
	}
	h.wantError("unknown region", h.call(owner, http.MethodGet, project+"/regions/mars-1", ""), http.StatusNotFound, "notFound")
	h.wantError("unknown zone", h.call(owner, http.MethodGet, project+"/zones/mars-1-a", ""), http.StatusNotFound, "notFound")
	h.wantError("resource in an unknown region",
		h.call(owner, http.MethodPost, project+"/regions/mars-1/subnetworks", `{"name":"sub-a","network":"net-a","ipCidrRange":"10.0.0.0/24"}`),
		http.StatusNotFound, "notFound")
}

func TestNetworksAndOperations(t *testing.T) {
	h := newHarness(t)
	started := h.ok(http.MethodPost, project+"/global/networks", `{"name":"net-a","autoCreateSubnetworks":false,"description":"first","unknownField":1}`)
	name := started.str("name")
	if started.str("kind") != "compute#operation" || started.str("status") != "RUNNING" || started.str("operationType") != "insert" ||
		started.str("targetLink") != base+"/global/networks/net-a" || started.str("selfLink") != base+"/global/operations/"+name ||
		started.body["region"] != nil || started.str("user") != owner.Email || !strings.HasPrefix(name, "operation-") {
		t.Fatalf("operation: %v", started.body)
	}
	operationPath := project + "/global/operations/" + name
	if polled := h.ok(http.MethodGet, operationPath, ""); polled.str("status") != "RUNNING" || polled.at("progress") != float64(0) {
		t.Errorf("running operation: %v", polled.body)
	}

	before := time.Now()
	if waited := h.ok(http.MethodPost, operationPath+"/wait", ""); waited.str("status") != "RUNNING" || time.Since(before) < 350*time.Millisecond {
		t.Errorf("wait must hold the call until its bound: %v after %s", waited.body, time.Since(before))
	}
	go func() {
		time.Sleep(60 * time.Millisecond)
		h.networks.Reconcile("demo-project", "", "net-a", nil)
	}()
	before = time.Now()
	if waited := h.ok(http.MethodPost, operationPath+"/wait", ""); waited.str("status") != "DONE" || waited.at("progress") != float64(100) || time.Since(before) > 300*time.Millisecond {
		t.Errorf("wait must return on completion: %v after %s", waited.body, time.Since(before))
	}

	h.wantError("operation read by a stranger", h.call(stranger, http.MethodGet, operationPath, ""), http.StatusForbidden, "forbidden")
	h.wantError("global operation at a region", h.call(owner, http.MethodGet, region+"/operations/"+name, ""), http.StatusNotFound, "notFound")
	h.wantError("unknown operation", h.call(owner, http.MethodGet, project+"/global/operations/operation-nope", ""), http.StatusNotFound, "notFound")
	h.wantError("name not issued here", h.call(owner, http.MethodGet, project+"/global/operations/"+strings.TrimPrefix(name, "operation-"), ""), http.StatusNotFound, "notFound")

	got := h.ok(http.MethodGet, project+"/global/networks/net-a", "")
	if got.str("kind") != "compute#network" || got.str("selfLink") != base+"/global/networks/net-a" || got.str("description") != "first" ||
		got.at("autoCreateSubnetworks") != false || got.at("mtu") != float64(1460) || got.str("routingConfig", "routingMode") != "REGIONAL" ||
		got.str("networkFirewallPolicyEnforcementOrder") != "AFTER_CLASSIC_FIREWALL" || got.str("id") != "5001" ||
		got.str("creationTimestamp") == "" || got.body["subnetworks"] != nil {
		t.Errorf("network: %v", got.body)
	}

	h.network("net-b", false)
	h.subnetwork("sub-a", "global/networks/net-a", "10.10.0.0/24")
	withSubnetwork := h.ok(http.MethodGet, project+"/global/networks/net-a", "")
	if links, _ := withSubnetwork.body["subnetworks"].([]any); len(links) != 1 || links[0] != base+"/regions/us-central1/subnetworks/sub-a" {
		t.Errorf("network subnetworks: %v", withSubnetwork.body)
	}
	if listed := h.ok(http.MethodGet, project+"/global/networks", ""); len(listed.items()) != 2 || listed.str("kind") != "compute#networkList" {
		t.Errorf("list: %v", listed.body)
	}

	h.wantError("duplicate", h.call(owner, http.MethodPost, project+"/global/networks", `{"name":"net-a"}`), http.StatusConflict, "alreadyExists")
	h.wantError("invalid name", h.call(owner, http.MethodPost, project+"/global/networks", `{"name":"Net_A"}`), http.StatusBadRequest, "invalid")
	h.wantError("unknown network", h.call(owner, http.MethodGet, project+"/global/networks/net-none", ""), http.StatusNotFound, "notFound")
	h.wantError("in use", h.call(owner, http.MethodDelete, project+"/global/networks/net-a", ""), http.StatusBadRequest, "resourceInUseByAnotherResource")

	for name, body := range map[string]string{
		"global routing": `{"name":"net-x","routingConfig":{"routingMode":"GLOBAL"}}`,
		"ula ipv6":       `{"name":"net-x","enableUlaInternalIpv6":true}`,
		"legacy range":   `{"name":"net-x","IPv4Range":"10.0.0.0/8"}`,
		"policy order":   `{"name":"net-x","networkFirewallPolicyEnforcementOrder":"BEFORE_CLASSIC_FIREWALL"}`,
	} {
		h.wantError(name, h.call(owner, http.MethodPost, project+"/global/networks", body), http.StatusNotImplemented, "notImplemented")
	}
	accepted := `{"name":"net-ok","enableUlaInternalIpv6":false,"networkFirewallPolicyEnforcementOrder":"AFTER_CLASSIC_FIREWALL","routingConfig":{"routingMode":"REGIONAL"},"mtu":1500}`
	h.ok(http.MethodPost, project+"/global/networks", accepted)
	if got := h.ok(http.MethodGet, project+"/global/networks/net-ok", ""); got.at("autoCreateSubnetworks") != true || got.at("mtu") != float64(1500) {
		t.Errorf("a network is in auto mode unless stated otherwise: %v", got.body)
	}
	h.wantError("patch", h.call(owner, http.MethodPatch, project+"/global/networks/net-a", `{}`), http.StatusNotImplemented, "notImplemented")
	h.wantError("switch to custom mode", h.call(owner, http.MethodPost, project+"/global/networks/net-ok/switchToCustomMode", ""), http.StatusNotImplemented, "notImplemented")

	deleted := h.ok(http.MethodDelete, project+"/global/networks/net-b", "")
	if deleted.str("operationType") != "delete" {
		t.Errorf("delete operation: %v", deleted.body)
	}
	if done := h.ok(http.MethodGet, project+"/global/operations/"+deleted.str("name"), ""); done.str("status") != "DONE" || done.body["error"] != nil {
		t.Errorf("finished delete: %v", done.body)
	}
}

func TestWaitIsBoundedPerCaller(t *testing.T) {
	h := newHarness(t)
	started := h.ok(http.MethodPost, project+"/global/networks", `{"name":"net-a"}`)
	path := project + "/global/operations/" + started.str("name") + "/wait"
	const held = 8
	var waiting sync.WaitGroup
	for range held {
		waiting.Go(func() { h.call(owner, http.MethodPost, path, "") })
	}
	// Let the held calls take their places, then ask for one more.
	time.Sleep(100 * time.Millisecond)
	before := time.Now()
	extra := h.ok(http.MethodPost, path, "")
	if extra.str("status") != "RUNNING" || time.Since(before) > 150*time.Millisecond {
		t.Errorf("a caller past its share of held calls gets one look, not a held call: %v after %s", extra.body, time.Since(before))
	}
	// Another caller is not affected by the first one's share.
	before = time.Now()
	if other := h.call(viewer, http.MethodPost, path, ""); other.status != http.StatusOK || time.Since(before) < 200*time.Millisecond {
		t.Errorf("another caller's call must be held: HTTP %d after %s", other.status, time.Since(before))
	}
	waiting.Wait()
}

func TestWaitsOfOneBatchShareOneBound(t *testing.T) {
	h := newHarness(t)
	started := h.ok(http.MethodPost, project+"/global/networks", `{"name":"net-a"}`)
	path := project + "/global/operations/" + started.str("name") + "/wait"
	// A batch gives its calls one deadline; the harness holds a call for 400 ms.
	deadline := time.Now().Add(400 * time.Millisecond)
	before := time.Now()
	for range 3 {
		request := httptest.NewRequest(http.MethodPost, path, nil)
		request = request.WithContext(httpapi.WithHoldUntil(auth.WithPrincipal(request.Context(), owner), deadline))
		recorder := httptest.NewRecorder()
		h.handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"status":"RUNNING"`) {
			t.Fatalf("wait in a batch: HTTP %d %s", recorder.Code, recorder.Body.String())
		}
	}
	if elapsed := time.Since(before); elapsed < 350*time.Millisecond || elapsed > 700*time.Millisecond {
		t.Errorf("three waits of one batch must take one bound together, took %s", elapsed)
	}
}

func TestQuotaExceeded(t *testing.T) {
	h := newHarness(t)
	h.handler.Compute.Topology.Quotas.Networks = 1
	h.network("net-a", false)
	h.wantError("network past the quota", h.call(owner, http.MethodPost, project+"/global/networks", `{"name":"net-b"}`), http.StatusTooManyRequests, "quotaExceeded")
}

func TestFailedOperation(t *testing.T) {
	h := newHarness(t)
	started := h.ok(http.MethodPost, project+"/global/networks", `{"name":"net-a"}`)
	h.networks.Reconcile("demo-project", "", "net-a", func(n *domain.Network) { n.Ready, n.Failure = false, "the backend refused the network" })
	failed := h.ok(http.MethodGet, project+"/global/operations/"+started.str("name"), "")
	errors, _ := failed.at("error", "errors").([]any)
	if failed.str("status") != "DONE" || len(errors) != 1 || failed.at("httpErrorStatusCode") != float64(400) ||
		errors[0].(map[string]any)["message"] != "the backend refused the network" || errors[0].(map[string]any)["code"] != "FAILED_PRECONDITION" {
		t.Errorf("failed operation: %v", failed.body)
	}
}

func TestPagination(t *testing.T) {
	h := newHarness(t)
	for _, name := range []string{"net-c", "net-a", "net-b"} {
		h.network(name, false)
	}
	first := h.ok(http.MethodGet, project+"/global/networks?maxResults=2", "")
	token := first.str("nextPageToken")
	if len(first.items()) != 2 || token == "" || first.items()[0].(map[string]any)["name"] != "net-a" {
		t.Fatalf("first page: %v", first.body)
	}
	second := h.ok(http.MethodGet, project+"/global/networks?maxResults=2&pageToken="+token, "")
	if len(second.items()) != 1 || second.body["nextPageToken"] != nil || second.items()[0].(map[string]any)["name"] != "net-c" {
		t.Errorf("second page: %v", second.body)
	}
	h.wantError("foreign page token", h.call(owner, http.MethodGet, project+"/global/networks?pageToken=nope", ""), http.StatusBadRequest, "invalid")
	h.wantError("invalid page size", h.call(owner, http.MethodGet, project+"/global/networks?maxResults=many", ""), http.StatusBadRequest, "invalid")
	if empty := h.ok(http.MethodGet, project+"/global/firewalls", ""); empty.body["items"] != nil || empty.body["nextPageToken"] != nil || empty.str("kind") != "compute#firewallList" {
		t.Errorf("empty collection: %v", empty.body)
	}
}

func TestSubnetworks(t *testing.T) {
	h := newHarness(t)
	h.network("net-a", false)
	h.network("net-auto", true)
	started := h.ok(http.MethodPost, region+"/subnetworks", `{"name":"sub-a","network":"`+base+`/global/networks/net-a","ipCidrRange":"10.10.0.0/24","privateIpGoogleAccess":false,"purpose":"PRIVATE","stackType":"IPV4_ONLY"}`)
	if started.str("region") != base+"/regions/us-central1" || started.str("targetLink") != base+"/regions/us-central1/subnetworks/sub-a" ||
		started.str("selfLink") != base+"/regions/us-central1/operations/"+started.str("name") {
		t.Errorf("regional operation: %v", started.body)
	}
	h.wantError("regional operation asked as global", h.call(owner, http.MethodGet, project+"/global/operations/"+started.str("name"), ""), http.StatusNotFound, "notFound")
	h.subnetworks.Reconcile("demo-project", "us-central1", "sub-a", nil)
	if done := h.ok(http.MethodPost, region+"/operations/"+started.str("name")+"/wait", ""); done.str("status") != "DONE" {
		t.Errorf("finished operation: %v", done.body)
	}

	got := h.ok(http.MethodGet, region+"/subnetworks/sub-a", "")
	if got.str("kind") != "compute#subnetwork" || got.str("network") != base+"/global/networks/net-a" || got.str("ipCidrRange") != "10.10.0.0/24" ||
		got.str("gatewayAddress") != "10.10.0.1" || got.str("region") != base+"/regions/us-central1" || got.str("purpose") != "PRIVATE" ||
		got.str("stackType") != "IPV4_ONLY" || got.at("privateIpGoogleAccess") != false || got.str("selfLink") != base+"/regions/us-central1/subnetworks/sub-a" {
		t.Errorf("subnetwork: %v", got.body)
	}
	if listed := h.ok(http.MethodGet, region+"/subnetworks", ""); len(listed.items()) != 1 || listed.str("id") != "projects/demo-project/regions/us-central1/subnetworks" {
		t.Errorf("list: %v", listed.body)
	}
	aggregated := h.ok(http.MethodGet, project+"/aggregated/subnetworks", "")
	scoped, _ := aggregated.at("items", "regions/us-central1", "subnetworks").([]any)
	if aggregated.str("kind") != "compute#subnetworkAggregatedList" || len(scoped) != 1 {
		t.Errorf("aggregated list: %v", aggregated.body)
	}

	insert := func(body string) response { return h.call(owner, http.MethodPost, region+"/subnetworks", body) }
	for name, body := range map[string]string{
		"overlap":       `{"name":"sub-b","network":"net-a","ipCidrRange":"10.10.0.128/25"}`,
		"host bits":     `{"name":"sub-b","network":"net-a","ipCidrRange":"10.11.0.1/24"}`,
		"too small":     `{"name":"sub-b","network":"net-a","ipCidrRange":"10.11.0.0/30"}`,
		"ipv6":          `{"name":"sub-b","network":"net-a","ipCidrRange":"fd00::/64"}`,
		"no range":      `{"name":"sub-b","network":"net-a"}`,
		"auto network":  `{"name":"sub-b","network":"net-auto","ipCidrRange":"10.11.0.0/24"}`,
		"other project": `{"name":"sub-b","network":"projects/other-project/global/networks/net-a","ipCidrRange":"10.11.0.0/24"}`,
		"bad reference": `{"name":"sub-b","network":"regions/us-central1/networks/net-a","ipCidrRange":"10.11.0.0/24"}`,
	} {
		h.wantError(name, insert(body), http.StatusBadRequest, "invalid")
	}
	h.wantError("unknown network", insert(`{"name":"sub-b","network":"net-none","ipCidrRange":"10.11.0.0/24"}`), http.StatusNotFound, "notFound")
	for name, extra := range map[string]string{
		"secondary ranges":      `"secondaryIpRanges":[{"rangeName":"pods","ipCidrRange":"10.20.0.0/16"}]`,
		"private google access": `"privateIpGoogleAccess":true`,
		"flow logs":             `"logConfig":{"enable":true}`,
		"purpose":               `"purpose":"REGIONAL_MANAGED_PROXY"`,
		"dual stack":            `"stackType":"IPV4_IPV6"`,
	} {
		got := insert(`{"name":"sub-b","network":"net-a","ipCidrRange":"10.11.0.0/24",` + extra + `}`)
		h.wantError(name, got, http.StatusNotImplemented, "notImplemented")
	}
	refused := insert(`{"name":"sub-b","network":"net-a","ipCidrRange":"10.11.0.0/24","secondaryIpRanges":[{"rangeName":"pods"}]}`)
	if !strings.Contains(refused.str("error", "message"), "secondary ranges") {
		t.Errorf("the refusal must name the feature: %v", refused.body)
	}
	h.wantError("range expansion", h.call(owner, http.MethodPost, region+"/subnetworks/sub-a/expandIpCidrRange", `{"ipCidrRange":"10.10.0.0/23"}`), http.StatusNotImplemented, "notImplemented")
	h.wantError("patch", h.call(owner, http.MethodPatch, region+"/subnetworks/sub-a", `{}`), http.StatusNotImplemented, "notImplemented")

	if deleted := h.ok(http.MethodDelete, region+"/subnetworks/sub-a", ""); deleted.str("operationType") != "delete" || deleted.str("region") == "" {
		t.Errorf("delete operation: %v", deleted.body)
	}
}

func TestFirewalls(t *testing.T) {
	h := newHarness(t)
	h.network("net-a", false)
	collection := project + "/global/firewalls"
	started := h.ok(http.MethodPost, collection, `{"name":"allow-ssh","network":"global/networks/net-a","allowed":[{"IPProtocol":"tcp","ports":["22"]}],"sourceRanges":["10.10.0.0/24"],"logConfig":{"enable":false}}`)
	if started.str("targetLink") != base+"/global/firewalls/allow-ssh" {
		t.Errorf("operation: %v", started.body)
	}
	h.firewalls.Reconcile("demo-project", "", "allow-ssh", nil)
	got := h.ok(http.MethodGet, collection+"/allow-ssh", "")
	allowed, _ := got.body["allowed"].([]any)
	if got.str("kind") != "compute#firewall" || got.str("network") != base+"/global/networks/net-a" || got.at("priority") != float64(1000) ||
		got.str("direction") != "INGRESS" || got.at("disabled") != false || got.at("logConfig", "enable") != false || len(allowed) != 1 ||
		allowed[0].(map[string]any)["IPProtocol"] != "tcp" || got.body["denied"] != nil || got.body["targetTags"] != nil {
		t.Errorf("rule: %v", got.body)
	}

	minimal := h.ok(http.MethodPost, collection, `{"name":"minimal","network":"net-a","allowed":[{"IPProtocol":"tcp","ports":["80"]}]}`)
	_ = minimal
	if got := h.ok(http.MethodGet, collection+"/minimal", ""); got.at("sourceRanges").([]any)[0] != "0.0.0.0/0" {
		t.Errorf("defaults: %v", got.body)
	}

	patched := h.ok(http.MethodPatch, collection+"/allow-ssh", `{"sourceRanges":["10.20.0.0/24"],"priority":0}`)
	if patched.str("operationType") != "patch" || patched.str("status") != "RUNNING" {
		t.Errorf("patch operation: %v", patched.body)
	}
	if running := h.ok(http.MethodGet, project+"/global/operations/"+patched.str("name"), ""); running.str("status") != "RUNNING" {
		t.Errorf("a patch is not done before it is in force: %v", running.body)
	}
	h.firewalls.Reconcile("demo-project", "", "allow-ssh", nil)
	if done := h.ok(http.MethodGet, project+"/global/operations/"+patched.str("name"), ""); done.str("status") != "DONE" {
		t.Errorf("finished patch: %v", done.body)
	}
	afterPatch := h.ok(http.MethodGet, collection+"/allow-ssh", "")
	if afterPatch.at("sourceRanges").([]any)[0] != "10.20.0.0/24" || afterPatch.at("priority") != float64(0) || len(afterPatch.body["allowed"].([]any)) != 1 {
		t.Errorf("a patch keeps the fields it does not state: %v", afterPatch.body)
	}

	h.ok(http.MethodPut, collection+"/allow-ssh", `{"name":"allow-ssh","denied":[{"IPProtocol":"all"}],"targetTags":["db"]}`)
	afterUpdate := h.ok(http.MethodGet, collection+"/allow-ssh", "")
	if afterUpdate.body["allowed"] != nil || afterUpdate.at("priority") != float64(1000) || afterUpdate.at("sourceRanges").([]any)[0] != "0.0.0.0/0" ||
		afterUpdate.at("targetTags").([]any)[0] != "db" || afterUpdate.str("network") != base+"/global/networks/net-a" {
		t.Errorf("an update replaces the rule: %v", afterUpdate.body)
	}

	insert := func(body string) response { return h.call(owner, http.MethodPost, collection, body) }
	h.wantError("no network", insert(`{"name":"rule-x","allowed":[{"IPProtocol":"tcp"}]}`), http.StatusNotFound, "notFound")
	for name, body := range map[string]string{
		"allowed and denied": `{"name":"rule-x","network":"net-a","allowed":[{"IPProtocol":"tcp"}],"denied":[{"IPProtocol":"udp"}]}`,
		"ports on icmp":      `{"name":"rule-x","network":"net-a","allowed":[{"IPProtocol":"icmp","ports":["1"]}]}`,
		"source on egress":   `{"name":"rule-x","network":"net-a","direction":"EGRESS","allowed":[{"IPProtocol":"tcp"}],"sourceRanges":["10.0.0.0/8"]}`,
		"priority":           `{"name":"rule-x","network":"net-a","priority":70000,"allowed":[{"IPProtocol":"tcp"}]}`,
	} {
		h.wantError(name, insert(body), http.StatusBadRequest, "invalid")
	}
	for name, body := range map[string]string{
		"sctp":             `{"name":"rule-x","network":"net-a","allowed":[{"IPProtocol":"sctp"}]}`,
		"service accounts": `{"name":"rule-x","network":"net-a","allowed":[{"IPProtocol":"tcp"}],"targetServiceAccounts":["sa@demo-project.iam.gserviceaccount.com"]}`,
		"logging":          `{"name":"rule-x","network":"net-a","allowed":[{"IPProtocol":"tcp"}],"logConfig":{"enable":true}}`,
		"ipv6":             `{"name":"rule-x","network":"net-a","allowed":[{"IPProtocol":"tcp"}],"sourceRanges":["fd00::/64"]}`,
	} {
		h.wantError(name, insert(body), http.StatusNotImplemented, "notImplemented")
	}
	if refused := insert(`{"name":"rule-x","network":"net-a","allowed":[{"IPProtocol":"sctp"}]}`); !strings.Contains(refused.str("error", "message"), "sctp") {
		t.Errorf("the refusal must name the protocol: %v", refused.body)
	}
	h.wantError("patch refused before anything is read", h.call(owner, http.MethodPatch, collection+"/none", `{"logConfig":{"enable":true}}`), http.StatusNotImplemented, "notImplemented")
	h.wantError("patch of an unknown rule", h.call(owner, http.MethodPatch, collection+"/none", `{}`), http.StatusNotFound, "notFound")
	h.wantError("viewer patching", h.call(viewer, http.MethodPatch, collection+"/allow-ssh", `{}`), http.StatusForbidden, "forbidden")

	if deleted := h.ok(http.MethodDelete, collection+"/minimal", ""); deleted.str("operationType") != "delete" {
		t.Errorf("delete operation: %v", deleted.body)
	}
}

func TestRouters(t *testing.T) {
	h := newHarness(t)
	h.network("net-a", false)
	h.subnetwork("sub-a", "net-a", "10.10.0.0/24")
	collection := region + "/routers"
	started := h.ok(http.MethodPost, collection, `{"name":"router-a","network":"`+base+`/global/networks/net-a","bgp":{"asn":64514,"advertiseMode":"DEFAULT"},"encryptedInterconnectRouter":false}`)
	if started.str("region") == "" || started.str("targetLink") != base+"/regions/us-central1/routers/router-a" {
		t.Errorf("operation: %v", started.body)
	}
	h.routers.Reconcile("demo-project", "us-central1", "router-a", nil)
	got := h.ok(http.MethodGet, collection+"/router-a", "")
	if got.str("kind") != "compute#router" || got.str("network") != base+"/global/networks/net-a" || got.str("region") != base+"/regions/us-central1" ||
		got.at("bgp", "asn") != float64(64514) || got.str("bgp", "advertiseMode") != "DEFAULT" || got.body["nats"] != nil {
		t.Errorf("router: %v", got.body)
	}

	nat := `{"name":"nat-a","natIpAllocateOption":"AUTO_ONLY","sourceSubnetworkIpRangesToNat":"LIST_OF_SUBNETWORKS",` +
		`"subnetworks":[{"name":"` + base + `/regions/us-central1/subnetworks/sub-a","sourceIpRangesToNat":["ALL_IP_RANGES"]}],` +
		`"minPortsPerVm":64,"udpIdleTimeoutSec":30,"enableEndpointIndependentMapping":false,"logConfig":{"enable":false,"filter":"ALL"},"type":"PUBLIC"}`
	patched := h.ok(http.MethodPatch, collection+"/router-a", `{"nats":[`+nat+`]}`)
	if patched.str("operationType") != "patch" {
		t.Errorf("patch operation: %v", patched.body)
	}
	h.routers.Reconcile("demo-project", "us-central1", "router-a", func(r *domain.Router) { r.NATAddress = "203.0.113.7" })
	withNAT := h.ok(http.MethodGet, collection+"/router-a", "")
	nats, _ := withNAT.body["nats"].([]any)
	if len(nats) != 1 {
		t.Fatalf("router with a NAT: %v", withNAT.body)
	}
	rendered := nats[0].(map[string]any)
	listed, _ := rendered["subnetworks"].([]any)
	if rendered["name"] != "nat-a" || rendered["natIpAllocateOption"] != "AUTO_ONLY" || rendered["sourceSubnetworkIpRangesToNat"] != "LIST_OF_SUBNETWORKS" ||
		rendered["minPortsPerVm"] != float64(64) || rendered["udpIdleTimeoutSec"] != float64(30) || rendered["enableEndpointIndependentMapping"] != false ||
		rendered["type"] != "PUBLIC" || rendered["logConfig"].(map[string]any)["filter"] != "ALL" || len(listed) != 1 || listed[0].(map[string]any)["name"] != base+"/regions/us-central1/subnetworks/sub-a" ||
		withNAT.at("bgp", "asn") != float64(64514) {
		t.Errorf("a NAT is returned as written and a patch keeps the rest: %v", withNAT.body)
	}

	status := h.ok(http.MethodGet, collection+"/router-a/getRouterStatus", "")
	natStatus, _ := status.at("result", "natStatus").([]any)
	if status.str("kind") != "compute#routerStatusResponse" || len(natStatus) != 1 || natStatus[0].(map[string]any)["name"] != "nat-a" ||
		natStatus[0].(map[string]any)["autoAllocatedNatIps"].([]any)[0] != "203.0.113.7" || status.str("result", "network") != base+"/global/networks/net-a" {
		t.Errorf("router status: %v", status.body)
	}
	if listed := h.ok(http.MethodGet, collection, ""); len(listed.items()) != 1 || listed.str("kind") != "compute#routerList" {
		t.Errorf("list: %v", listed.body)
	}

	patch := func(natBody string) response {
		return h.call(owner, http.MethodPatch, collection+"/router-a", `{"nats":[`+natBody+`]}`)
	}
	all := `"sourceSubnetworkIpRangesToNat":"ALL_SUBNETWORKS_ALL_IP_RANGES"`
	for name, natBody := range map[string]string{
		"manual addresses":          `{"name":"nat-a","natIpAllocateOption":"MANUAL_ONLY",` + all + `}`,
		"nat ips":                   `{"name":"nat-a",` + all + `,"natIps":["` + base + `/regions/us-central1/addresses/a"]}`,
		"rules":                     `{"name":"nat-a",` + all + `,"rules":[{"ruleNumber":1}]}`,
		"logging":                   `{"name":"nat-a",` + all + `,"logConfig":{"enable":true}}`,
		"private nat":               `{"name":"nat-a",` + all + `,"type":"PRIVATE"}`,
		"primary ranges":            `{"name":"nat-a","sourceSubnetworkIpRangesToNat":"ALL_SUBNETWORKS_ALL_PRIMARY_IP_RANGES"}`,
		"secondary of a subnetwork": `{"name":"nat-a","sourceSubnetworkIpRangesToNat":"LIST_OF_SUBNETWORKS","subnetworks":[{"name":"sub-a","sourceIpRangesToNat":["LIST_OF_SECONDARY_IP_RANGES"]}]}`,
	} {
		h.wantError(name, patch(natBody), http.StatusNotImplemented, "notImplemented")
	}
	if refused := patch(`{"name":"nat-a","natIpAllocateOption":"MANUAL_ONLY",` + all + `}`); !strings.Contains(refused.str("error", "message"), "MANUAL_ONLY") {
		t.Errorf("the refusal must name the option: %v", refused.body)
	}
	h.wantError("two NATs", patch(`{"name":"nat-a",`+all+`},{"name":"nat-b",`+all+`}`), http.StatusBadRequest, "invalid")
	h.wantError("empty list", patch(`{"name":"nat-a","sourceSubnetworkIpRangesToNat":"LIST_OF_SUBNETWORKS"}`), http.StatusBadRequest, "invalid")
	h.wantError("bgp peers", h.call(owner, http.MethodPatch, collection+"/router-a", `{"bgpPeers":[{"name":"peer"}]}`), http.StatusNotImplemented, "notImplemented")
	h.wantError("interfaces", h.call(owner, http.MethodPost, collection, `{"name":"router-x","network":"net-a","interfaces":[{"name":"if0"}]}`), http.StatusNotImplemented, "notImplemented")
	h.wantError("malformed bgp", h.call(owner, http.MethodPatch, collection+"/router-a", `{"bgp":7}`), http.StatusBadRequest, "invalid")
	h.wantError("unknown router", h.call(owner, http.MethodGet, collection+"/router-none", ""), http.StatusNotFound, "notFound")
	h.wantError("status of an unknown router", h.call(owner, http.MethodGet, collection+"/router-none/getRouterStatus", ""), http.StatusNotFound, "notFound")

	// gcloud lists a subnetwork with its primary range, Terraform with all its ranges: both
	// are accepted, and each is returned as it was written.
	primary := `{"name":"nat-a","sourceSubnetworkIpRangesToNat":"LIST_OF_SUBNETWORKS","subnetworks":[{"name":"regions/us-central1/subnetworks/sub-a","sourceIpRangesToNat":["PRIMARY_IP_RANGE"]}]}`
	h.ok(http.MethodPatch, collection+"/router-a", `{"nats":[`+primary+`]}`)
	written := h.ok(http.MethodGet, collection+"/router-a", "").body["nats"].([]any)[0].(map[string]any)["subnetworks"].([]any)[0].(map[string]any)
	if written["name"] != base+"/regions/us-central1/subnetworks/sub-a" || written["sourceIpRangesToNat"].([]any)[0] != "PRIMARY_IP_RANGE" {
		t.Errorf("a subnetwork listed with its primary range: %v", written)
	}

	h.subnetwork("sub-b", "net-a", "10.10.1.0/24")
	mixed := `{"name":"nat-a","sourceSubnetworkIpRangesToNat":"LIST_OF_SUBNETWORKS","subnetworks":[` +
		`{"name":"sub-a","sourceIpRangesToNat":["ALL_IP_RANGES"]},{"name":"sub-b","sourceIpRangesToNat":["PRIMARY_IP_RANGE"]}]}`
	h.ok(http.MethodPatch, collection+"/router-a", `{"nats":[`+mixed+`]}`)
	both := h.ok(http.MethodGet, collection+"/router-a", "").body["nats"].([]any)[0].(map[string]any)["subnetworks"].([]any)
	if len(both) != 2 || both[0].(map[string]any)["sourceIpRangesToNat"].([]any)[0] != "ALL_IP_RANGES" ||
		both[1].(map[string]any)["sourceIpRangesToNat"].([]any)[0] != "PRIMARY_IP_RANGE" {
		t.Errorf("each listed subnetwork keeps the option it was written with: %v", both)
	}
	list := func(ranges string) string {
		return `{"name":"nat-a","sourceSubnetworkIpRangesToNat":"LIST_OF_SUBNETWORKS","subnetworks":[{"name":"sub-a","sourceIpRangesToNat":[` + ranges + `]}]}`
	}
	h.wantError("two options for one subnetwork", patch(list(`"ALL_IP_RANGES","PRIMARY_IP_RANGE"`)), http.StatusNotImplemented, "notImplemented")
	h.wantError("secondary ranges", patch(list(`"LIST_OF_SECONDARY_IP_RANGES"`)), http.StatusNotImplemented, "notImplemented")
	twice := `{"name":"nat-a","sourceSubnetworkIpRangesToNat":"LIST_OF_SUBNETWORKS","subnetworks":[` +
		`{"name":"sub-a"},{"name":"regions/us-central1/subnetworks/sub-a","sourceIpRangesToNat":["PRIMARY_IP_RANGE"]}]}`
	h.wantError("a subnetwork listed twice", patch(twice), http.StatusBadRequest, "invalid")

	// A setting the caller did not write is not invented: clients would see it as drift.
	h.ok(http.MethodPatch, collection+"/router-a", `{"nats":[{"name":"nat-a",`+all+`}]}`)
	bare := h.ok(http.MethodGet, collection+"/router-a", "").body["nats"].([]any)[0].(map[string]any)
	if bare["logConfig"] != nil || bare["minPortsPerVm"] != nil || bare["subnetworks"] != nil {
		t.Errorf("a NAT written without settings is returned without them: %v", bare)
	}

	h.ok(http.MethodPut, collection+"/router-a", `{"name":"router-a","network":"net-a"}`)
	if replaced := h.ok(http.MethodGet, collection+"/router-a", ""); replaced.body["nats"] != nil || replaced.body["bgp"] != nil {
		t.Errorf("an update replaces the router: %v", replaced.body)
	}
	if deleted := h.ok(http.MethodDelete, collection+"/router-a", ""); deleted.str("operationType") != "delete" {
		t.Errorf("delete operation: %v", deleted.body)
	}
}
