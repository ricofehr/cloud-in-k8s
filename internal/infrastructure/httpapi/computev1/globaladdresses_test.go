package computev1_test

import (
	"context"
	"net/http"
	"net/netip"
	"testing"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
)

const globalAddresses = project + "/global/addresses"

// connect stores the Service Networking connection of a network, as the Service Networking
// API does, and plays its controller.
func (h *harness) connect(network string, ranges ...string) {
	h.t.Helper()
	connection := servicenetworking.Connection{
		Meta: domain.Meta{ProjectID: "demo-project", Name: network}, Network: network, ReservedRanges: ranges,
	}
	if _, err := h.connections.Create(context.Background(), connection); err != nil {
		h.t.Fatal(err)
	}
}

func TestGlobalAddressLifecycleOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.network("net-a", false)
	// The shape gcloud compute addresses create --global --purpose=VPC_PEERING sends.
	inserted := h.call(owner, http.MethodPost, globalAddresses, `{"name":"psa-range","purpose":"VPC_PEERING","addressType":"INTERNAL",`+
		`"prefixLength":16,"network":"`+base+`/global/networks/net-a","description":"for managed services"}`)
	h.want("insert", inserted, http.StatusOK, "")
	if inserted.str("operationType") != "insert" || inserted.str("targetLink") != base+"/global/addresses/psa-range" {
		t.Errorf("insert operation: %v", inserted.body)
	}

	reserving := h.call(viewer, http.MethodGet, globalAddresses+"/psa-range", "")
	h.want("get", reserving, http.StatusOK, "")
	if reserving.str("kind") != "compute#address" || reserving.str("status") != "RESERVING" || reserving.str("address") != "" ||
		reserving.str("addressType") != "INTERNAL" || reserving.str("purpose") != "VPC_PEERING" ||
		reserving.at("prefixLength") != float64(16) || reserving.str("network") != base+"/global/networks/net-a" ||
		reserving.str("selfLink") != base+"/global/addresses/psa-range" || reserving.str("description") != "for managed services" {
		t.Errorf("global address: %v", reserving.body)
	}

	h.ranges.Reconcile("demo-project", "", "psa-range", func(a *domain.GlobalAddress) { a.Range = netip.MustParsePrefix("10.60.0.0/16") })
	reserved := h.ok(http.MethodGet, globalAddresses+"/psa-range", "")
	if reserved.str("status") != "RESERVED" || reserved.str("address") != "10.60.0.0" {
		t.Errorf("reserved global address: %v", reserved.body)
	}
	if listed := h.ok(http.MethodGet, globalAddresses, ""); len(listed.items()) != 1 || listed.str("kind") != "compute#addressList" {
		t.Errorf("list: %v", listed.body)
	}
	labelled := h.call(owner, http.MethodPost, globalAddresses+"/psa-range/setLabels", `{"labels":{"env":"prod"},"labelFingerprint":"`+reserved.str("labelFingerprint")+`"}`)
	h.want("set labels", labelled, http.StatusOK, "")

	h.connect("net-a", "psa-range")
	h.want("delete a range a connection names", h.call(owner, http.MethodDelete, globalAddresses+"/psa-range", ""), http.StatusBadRequest, "resourceInUseByAnotherResource")
	if err := h.connections.Delete(context.Background(), "demo-project", "", "net-a"); err != nil {
		t.Fatal(err)
	}
	h.want("delete", h.call(owner, http.MethodDelete, globalAddresses+"/psa-range", ""), http.StatusOK, "")
}

func TestGlobalAddressTerraformShapeOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.network("net-a", false)
	// The shape google_compute_global_address sends: a relative network and a stated address.
	h.ok(http.MethodPost, globalAddresses, `{"name":"psa-range","purpose":"VPC_PEERING","addressType":"INTERNAL",`+
		`"prefixLength":20,"address":"10.70.0.0","network":"projects/demo-project/global/networks/net-a","labels":{"team":"data"}}`)
	got := h.ok(http.MethodGet, globalAddresses+"/psa-range", "")
	if got.str("network") != base+"/global/networks/net-a" || got.at("prefixLength") != float64(20) || got.str("labels", "team") != "data" {
		t.Errorf("global address: %v", got.body)
	}
}

func TestGlobalAddressRefusalsOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.network("net-a", false)
	const network = `"network":"projects/demo-project/global/networks/net-a"`
	unimplemented := map[string]string{
		"external":                `{"name":"r-1"}`,
		"external stated":         `{"name":"r-1","addressType":"EXTERNAL"}`,
		"Private Service Connect": `{"name":"r-1","addressType":"INTERNAL","purpose":"PRIVATE_SERVICE_CONNECT",` + network + `}`,
		"no purpose":              `{"name":"r-1","addressType":"INTERNAL","prefixLength":16,` + network + `}`,
		"IPv6":                    `{"name":"r-1","addressType":"INTERNAL","purpose":"VPC_PEERING","ipVersion":"IPV6","prefixLength":16,` + network + `}`,
		"in a subnetwork":         `{"name":"r-1","addressType":"INTERNAL","purpose":"VPC_PEERING","subnetwork":"sub-a","prefixLength":16,` + network + `}`,
	}
	for name, body := range unimplemented {
		h.want(name, h.call(owner, http.MethodPost, globalAddresses, body), http.StatusNotImplemented, "notImplemented")
	}
	invalid := map[string]string{
		"no network":      `{"name":"r-1","addressType":"INTERNAL","purpose":"VPC_PEERING","prefixLength":16}`,
		"prefix too long": `{"name":"r-1","addressType":"INTERNAL","purpose":"VPC_PEERING","prefixLength":25,` + network + `}`,
		"host bits":       `{"name":"r-1","addressType":"INTERNAL","purpose":"VPC_PEERING","prefixLength":16,"address":"10.70.1.0",` + network + `}`,
		"bad address":     `{"name":"r-1","addressType":"INTERNAL","purpose":"VPC_PEERING","prefixLength":16,"address":"ten",` + network + `}`,
	}
	for name, body := range invalid {
		h.want(name, h.call(owner, http.MethodPost, globalAddresses, body), http.StatusBadRequest, "invalid")
	}
	h.want("unknown network", h.call(owner, http.MethodPost, globalAddresses,
		`{"name":"r-1","addressType":"INTERNAL","purpose":"VPC_PEERING","prefixLength":16,"network":"projects/demo-project/global/networks/net-z"}`),
		http.StatusNotFound, "notFound")
	h.want("viewer reserves", h.call(viewer, http.MethodPost, globalAddresses,
		`{"name":"r-1","addressType":"INTERNAL","purpose":"VPC_PEERING","prefixLength":16,`+network+`}`), http.StatusForbidden, "forbidden")
	h.want("move", h.call(owner, http.MethodPost, globalAddresses+"/r-1/move", `{}`), http.StatusNotImplemented, "notImplemented")
	h.want("unknown range", h.call(owner, http.MethodGet, globalAddresses+"/r-9", ""), http.StatusNotFound, "notFound")
	if listed := h.ok(http.MethodGet, globalAddresses, ""); len(listed.items()) != 0 {
		t.Errorf("a refused range was reserved: %v", listed.body)
	}
}

func TestNetworkPeeringsOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.network("net-a", false)
	networkPath := project + "/global/networks/net-a"
	if got := h.ok(http.MethodGet, networkPath, ""); got.at("peerings") != nil {
		t.Errorf("a network without a connection lists peerings: %v", got.body)
	}

	h.connect("net-a", "psa-range")
	peeringOf := func(got response) map[string]any {
		peerings, _ := got.at("peerings").([]any)
		if len(peerings) != 1 {
			t.Fatalf("peerings: %v", got.body)
		}
		return peerings[0].(map[string]any)
	}
	waiting := peeringOf(h.ok(http.MethodGet, networkPath, ""))
	if waiting["name"] != servicenetworking.PeeringName || waiting["state"] != "INACTIVE" || waiting["exportCustomRoutes"] != false ||
		waiting["importCustomRoutes"] != false {
		t.Errorf("peering before the producer network: %v", waiting)
	}
	h.connections.Reconcile("demo-project", "", "net-a", nil)
	listed := h.ok(http.MethodGet, project+"/global/networks", "")
	active := peeringOf(response{body: listed.items()[0].(map[string]any)})
	if active["state"] != "ACTIVE" || active["exchangeSubnetRoutes"] != true ||
		active["network"] != "https://cloud.example.test/compute/v1/projects/sn-"+connectionUID(h)+"-tp/global/networks/servicenetworking" {
		t.Errorf("active peering: %v", active)
	}

	h.want("viewer removes", h.call(viewer, http.MethodPost, networkPath+"/removePeering", `{"name":"`+servicenetworking.PeeringName+`"}`), http.StatusForbidden, "forbidden")
	h.want("unknown peering", h.call(owner, http.MethodPost, networkPath+"/removePeering", `{"name":"other"}`), http.StatusBadRequest, "invalid")
	h.want("add peering", h.call(owner, http.MethodPost, networkPath+"/addPeering", `{"name":"p","peerNetwork":"x"}`), http.StatusNotImplemented, "notImplemented")
	h.want("update peering", h.call(owner, http.MethodPatch, networkPath+"/updatePeering", `{"networkPeering":{}}`), http.StatusNotImplemented, "notImplemented")
	h.want("delete a peered network", h.call(owner, http.MethodDelete, networkPath, ""), http.StatusBadRequest, "resourceInUseByAnotherResource")

	removed := h.call(owner, http.MethodPost, networkPath+"/removePeering", `{"name":"`+servicenetworking.PeeringName+`"}`)
	h.want("remove peering", removed, http.StatusOK, "")
	if got := h.ok(http.MethodGet, networkPath, ""); got.at("peerings") != nil {
		t.Errorf("the removed peering is still listed: %v", got.body)
	}
}

func connectionUID(h *harness) string {
	connection, err := h.connections.Get(context.Background(), "demo-project", "", "net-a")
	if err != nil {
		h.t.Fatal(err)
	}
	return connection.ProducerNetwork()[len("projects/sn-") : len("projects/sn-")+12]
}
