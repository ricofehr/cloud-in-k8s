package servicenetworkingv1_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/application/servicenetworking"
	computedomain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	domainiam "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	rmdomain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/servicenetworkingv1"
)

const (
	project     = "demo-project"
	connections = "/v1/services/servicenetworking.googleapis.com/connections"
	modifyError = "Cannot modify allocated ranges in CreateConnection. Please use UpdateConnection."
)

var (
	ctx      = context.Background()
	owner    = auth.Principal{Email: "owner@demo-project.iam.gserviceaccount.com", UniqueID: "100000000000000000001"}
	stranger = auth.Principal{Email: "stranger@demo-project.iam.gserviceaccount.com", UniqueID: "100000000000000000003"}
)

type harness struct {
	t           *testing.T
	handler     *servicenetworkingv1.Handler
	connections *apptest.ComputeStore[domain.Connection]
	producers   *apptest.ComputeStore[domain.ProducerSubnetwork]
	network     string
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
	member := domainiam.ServiceAccountMember(owner.Email)
	memory.SetAdminPolicy(domainiam.Policy{
		Bindings: []domainiam.Binding{{Role: "roles/owner", Members: []string{member}}}, MemberIDs: map[string]string{member: owner.UniqueID},
	})
	must(memory.Projects.Create(ctx, rmdomain.Project{ID: project}))
	memory.Activate(project)
	number := must(memory.Projects.Get(ctx, project)).Number
	authorizer := &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy}
	networks, ranges := apptest.NewNetworkStore(), apptest.NewGlobalAddressStore()
	h := &harness{
		t: t, connections: apptest.NewConnectionStore(), producers: apptest.NewProducerSubnetworkStore(),
		network: "projects/" + strconv.FormatInt(number, 10) + "/global/networks/net-a",
	}
	nextID := uint64(1000)
	computeService := &compute.Service{
		Topology: computedomain.Topology{
			Regions:        []computedomain.Region{{Name: "us-central1", Zones: []string{"us-central1-a"}, AutoSubnetRange: netip.MustParsePrefix("10.128.0.0/20")}},
			NetworkBackend: true,
		},
		Networks: networks, Subnetworks: apptest.NewSubnetworkStore(), GlobalAddresses: ranges,
		Connections: h.connections, ProducerSubnetworks: h.producers,
		Authorizer: authorizer, NewID: func() (uint64, error) { nextID++; return nextID, nil },
	}
	must(computeService.InsertNetwork(ctx, owner, computedomain.Network{Meta: computedomain.Meta{ProjectID: project, Name: "net-a"}}))
	networks.Reconcile(project, "", "net-a", nil)
	for name, block := range map[string]string{"sql-range": "10.60.0.0/16", "more-range": "10.70.0.0/16"} {
		prefix := netip.MustParsePrefix(block)
		must(computeService.InsertGlobalAddress(ctx, owner, computedomain.GlobalAddress{
			Meta: computedomain.Meta{ProjectID: project, Name: name}, Network: "net-a", PrefixLength: prefix.Bits(), Requested: prefix.Addr(),
		}))
		ranges.Reconcile(project, "", name, func(a *computedomain.GlobalAddress) { a.Range = prefix })
	}
	h.handler = &servicenetworkingv1.Handler{ServiceNetworking: &servicenetworking.Service{
		Compute: computeService, Projects: memory.Projects, Authorizer: authorizer,
	}}
	return h
}

type response struct {
	status int
	body   map[string]any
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

// poll reads an operation the way clients do, by its name under /v1/.
func (h *harness) poll(op response) response {
	h.t.Helper()
	return h.ok(http.MethodGet, "/v1/"+op.str("name"), "")
}

func (h *harness) want(name string, got response, status int, rpcStatus string) {
	h.t.Helper()
	if got.status != status || got.str("error", "status") != rpcStatus {
		h.t.Errorf("%s: got HTTP %d with %v, want HTTP %d %s", name, got.status, got.body, status, rpcStatus)
	}
}

func (h *harness) wantFailed(name string, op response, message string) {
	h.t.Helper()
	for _, got := range []response{op, h.poll(op)} {
		if got.at("done") != true || got.at("error", "code") != float64(9) || !strings.Contains(got.str("error", "message"), message) || got.at("response") != nil {
			h.t.Errorf("%s: want a failed operation with %q, got %v", name, message, got.body)
		}
	}
}

func (h *harness) connectBody(ranges ...string) string {
	body, _ := json.Marshal(map[string]any{"network": h.network, "reservedPeeringRanges": ranges})
	return string(body)
}

func TestConnectionLifecycleOverHTTP(t *testing.T) {
	h := newHarness(t)
	if listed := h.ok(http.MethodGet, connections+"?network="+h.network, ""); listed.at("connections") == nil || len(listed.at("connections").([]any)) != 0 {
		t.Errorf("list before connecting: %v", listed.body)
	}

	// The body google_service_networking_connection and gcloud services vpc-peerings connect send.
	created := h.ok(http.MethodPost, connections, h.connectBody("sql-range"))
	if !strings.HasPrefix(created.str("name"), "operations/sn.") || created.at("done") == true {
		t.Errorf("create operation: %v", created.body)
	}
	if pending := h.poll(created); pending.at("done") == true {
		t.Errorf("an operation is done before the connection is ready: %v", pending.body)
	}
	h.connections.Reconcile(project, "", "net-a", nil)
	done := h.poll(created)
	if done.at("done") != true || done.str("response", "@type") != "type.googleapis.com/google.cloud.servicenetworking.v1.Connection" ||
		done.str("response", "network") != h.network || done.str("response", "peering") != domain.PeeringName ||
		done.str("response", "service") != "services/servicenetworking.googleapis.com" {
		t.Errorf("done operation: %v", done.body)
	}

	listed := h.ok(http.MethodGet, connections+"?network="+h.network, "")
	found, _ := listed.at("connections").([]any)
	if len(found) != 1 || found[0].(map[string]any)["reservedPeeringRanges"].([]any)[0] != "sql-range" {
		t.Errorf("list: %v", listed.body)
	}

	h.wantFailed("create again with other ranges", h.ok(http.MethodPost, connections, h.connectBody("sql-range", "more-range")), modifyError)
	again := h.ok(http.MethodPost, connections, h.connectBody("sql-range"))
	if h.poll(again).at("done") != true {
		t.Errorf("creating the same connection again is not done: %v", again.body)
	}

	// The update Terraform sends: any connection name, the network in the body.
	updated := h.ok(http.MethodPatch, connections+"/-?updateMask=reservedPeeringRanges&force=true", h.connectBody("sql-range", "more-range"))
	h.connections.Reconcile(project, "", "net-a", nil)
	if got := h.poll(updated); got.at("done") != true || len(got.at("response", "reservedPeeringRanges").([]any)) != 2 {
		t.Errorf("update: %v", got.body)
	}
	h.wantFailed("remove a range without force", h.ok(http.MethodPatch, connections+"/-", h.connectBody("sql-range")), "needs force")

	deleted := h.ok(http.MethodPost, connections+"/"+domain.PeeringName, `{"consumerNetwork":"`+h.network+`"}`)
	if got := h.poll(deleted); got.at("done") != true || got.str("response", "@type") != "type.googleapis.com/google.protobuf.Empty" || got.at("error") != nil {
		t.Errorf("delete: %v", got.body)
	}
}

func TestConnectionRefusalsOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.wantFailed("unknown range", h.ok(http.MethodPost, connections, h.connectBody("no-range")), `"no-range"`)
	h.want("unknown service", h.call(owner, http.MethodPost, "/v1/services/other.googleapis.com/connections", h.connectBody("sql-range")), http.StatusNotFound, "NOT_FOUND")
	h.want("stranger", h.call(stranger, http.MethodPost, connections, h.connectBody("sql-range")), http.StatusForbidden, "PERMISSION_DENIED")
	h.want("network by project id", h.call(owner, http.MethodGet, connections+"?network=projects/demo-project/global/networks/net-a", ""), http.StatusBadRequest, "INVALID_ARGUMENT")
	h.want("unknown project number", h.call(owner, http.MethodGet, connections+"?network=projects/999/global/networks/net-a", ""), http.StatusForbidden, "PERMISSION_DENIED")
	h.want("bad update mask", h.call(owner, http.MethodPatch, connections+"/-?updateMask=network", h.connectBody("sql-range")), http.StatusBadRequest, "INVALID_ARGUMENT")
	h.want("bad force", h.call(owner, http.MethodPatch, connections+"/-?force=maybe", h.connectBody("sql-range")), http.StatusBadRequest, "INVALID_ARGUMENT")
	h.want("update without a connection", h.call(owner, http.MethodPatch, connections+"/-", h.connectBody("sql-range")), http.StatusNotFound, "NOT_FOUND")

	created := h.ok(http.MethodPost, connections, h.connectBody("sql-range"))
	h.connections.Reconcile(project, "", "net-a", nil)
	h.want("stranger polls", h.call(stranger, http.MethodGet, "/v1/"+created.str("name"), ""), http.StatusForbidden, "PERMISSION_DENIED")
	must(h.producers.Create(ctx, domain.ProducerSubnetwork{
		Meta: computedomain.Meta{ProjectID: project, Name: "sql-a"}, Connection: "net-a", Region: "us-central1",
		Request: domain.BlockRequest{PrefixLength: 24},
	}))
	h.wantFailed("delete a connection in use", h.ok(http.MethodPost, connections+"/-:deleteConnection", `{"consumerNetwork":"`+h.network+`"}`), "Producer services")

	id := strings.TrimPrefix(created.str("name"), "operations/")
	encoded, _, _ := strings.Cut(strings.TrimPrefix(id, "sn."), ".")
	var ref map[string]any
	raw, _ := base64.RawURLEncoding.DecodeString(encoded)
	if err := json.Unmarshal(raw, &ref); err != nil {
		t.Fatal(err)
	}
	ref["u"] = "-"
	forged, _ := json.Marshal(ref)
	for name, path := range map[string]string{
		"garbage":                 "/v1/operations/sn.garbage",
		"other API":               "/v1/operations/folders.v3.123",
		"failure without a token": "/v1/operations/sn." + base64.RawURLEncoding.EncodeToString(forged),
		"unknown failure":         "/v1/operations/sn." + base64.RawURLEncoding.EncodeToString(forged) + ".nope",
		"token on a real target":  "/v1/operations/" + id + ".in-use",
	} {
		h.want(name, h.call(owner, http.MethodGet, path, ""), http.StatusNotFound, "NOT_FOUND")
	}
	h.want("unmatched", h.call(owner, http.MethodDelete, connections+"/-", ""), http.StatusNotFound, "NOT_FOUND")
}
