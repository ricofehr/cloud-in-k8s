package computev1_test

import (
	"net/http"
	"testing"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

const addresses = region + "/addresses"

func TestAddressLifecycleOverHTTP(t *testing.T) {
	h := newHarness(t)
	inserted := h.call(owner, http.MethodPost, addresses, `{"name":"ip-1","description":"web front","networkTier":"PREMIUM","addressType":"EXTERNAL","labels":{"env":"dev"}}`)
	h.want("insert", inserted, http.StatusOK, "")
	if inserted.str("operationType") != "insert" || inserted.str("targetLink") != base+"/regions/us-central1/addresses/ip-1" {
		t.Errorf("insert operation: %v", inserted.body)
	}

	reserving := h.call(viewer, http.MethodGet, addresses+"/ip-1", "")
	h.want("get", reserving, http.StatusOK, "")
	if reserving.str("kind") != "compute#address" || reserving.str("status") != "RESERVING" || reserving.str("address") != "" ||
		reserving.str("addressType") != "EXTERNAL" || reserving.str("region") != base+"/regions/us-central1" ||
		reserving.str("selfLink") != base+"/regions/us-central1/addresses/ip-1" || reserving.str("labels", "env") != "dev" ||
		reserving.str("description") != "web front" || reserving.str("id") == "" {
		t.Errorf("address: %v", reserving.body)
	}

	h.addresses.Reconcile("demo-project", "us-central1", "ip-1", func(a *domain.Address) {
		a.IP, a.Users = "203.0.113.20", []string{domain.ObjectKey(zoneName, "vm-1")}
	})
	inUse := h.ok(http.MethodGet, addresses+"/ip-1", "")
	users, _ := inUse.body["users"].([]any)
	if inUse.str("status") != "IN_USE" || inUse.str("address") != "203.0.113.20" || len(users) != 1 || users[0] != zoneBase+"/instances/vm-1" {
		t.Errorf("address in use: %v", inUse.body)
	}

	if listed := h.ok(http.MethodGet, addresses, ""); len(listed.items()) != 1 || listed.str("kind") != "compute#addressList" {
		t.Errorf("list: %v", listed.body)
	}
	aggregated := h.ok(http.MethodGet, project+"/aggregated/addresses", "")
	if found, _ := aggregated.at("items", "regions/us-central1", "addresses").([]any); len(found) != 1 || aggregated.str("kind") != "compute#addressAggregatedList" {
		t.Errorf("aggregated list: %v", aggregated.body)
	}

	labelled := h.call(owner, http.MethodPost, addresses+"/ip-1/setLabels", `{"labels":{"env":"prod"},"labelFingerprint":"`+inUse.str("labelFingerprint")+`"}`)
	h.want("set labels", labelled, http.StatusOK, "")
	h.want("stale fingerprint", h.call(owner, http.MethodPost, addresses+"/ip-1/setLabels", `{"labels":{},"labelFingerprint":"stale"}`), http.StatusPreconditionFailed, "conditionNotMet")
	h.want("delete an address in use", h.call(owner, http.MethodDelete, addresses+"/ip-1", ""), http.StatusBadRequest, "resourceInUseByAnotherResource")

	h.addresses.Reconcile("demo-project", "us-central1", "ip-1", func(a *domain.Address) { a.Users = nil })
	h.want("delete", h.call(owner, http.MethodDelete, addresses+"/ip-1", ""), http.StatusOK, "")
}

func TestAddressRefusalsOverHTTP(t *testing.T) {
	h := newHarness(t)
	unimplemented := map[string]string{
		"internal address":     `{"name":"ip-1","addressType":"INTERNAL","subnetwork":"sub-a"}`,
		"promotion":            `{"name":"ip-1","address":"203.0.113.9"}`,
		"IPv6":                 `{"name":"ip-1","ipVersion":"IPV6"}`,
		"address with purpose": `{"name":"ip-1","purpose":"VPC_PEERING"}`,
		"address range":        `{"name":"ip-1","prefixLength":16}`,
	}
	for name, body := range unimplemented {
		h.want(name, h.call(owner, http.MethodPost, addresses, body), http.StatusNotImplemented, "notImplemented")
	}
	h.want("global address", h.call(owner, http.MethodPost, project+"/global/addresses", `{"name":"ip-1"}`), http.StatusNotImplemented, "notImplemented")
	h.want("move", h.call(owner, http.MethodPost, addresses+"/ip-1/move", `{}`), http.StatusNotImplemented, "notImplemented")
	h.want("invalid name", h.call(owner, http.MethodPost, addresses, `{"name":"IP_1"}`), http.StatusBadRequest, "invalid")
	h.want("viewer reserves", h.call(viewer, http.MethodPost, addresses, `{"name":"ip-1"}`), http.StatusForbidden, "forbidden")
	h.want("unknown address", h.call(owner, http.MethodGet, addresses+"/ip-9", ""), http.StatusNotFound, "notFound")
	if listed := h.ok(http.MethodGet, addresses, ""); len(listed.items()) != 0 {
		t.Errorf("a refused address was reserved: %v", listed.body)
	}
}

func TestAccessConfigsOverHTTP(t *testing.T) {
	h := instanceHarness(t)
	h.ok(http.MethodPost, addresses, `{"name":"ip-1"}`)
	h.addresses.Reconcile("demo-project", "us-central1", "ip-1", func(a *domain.Address) { a.IP = "203.0.113.20" })
	h.ok(http.MethodPost, instances, `{"name":"vm-1","machineType":"e2-micro","disks":[{"boot":true,"initializeParams":{"sourceImage":"`+family+`"}}],
	  "networkInterfaces":[{"subnetwork":"sub-a"}]}`)
	h.run("vm-1")

	added := h.call(owner, http.MethodPost, instances+"/vm-1/addAccessConfig?networkInterface=nic0", `{"name":"external-nat","type":"ONE_TO_ONE_NAT","natIP":"203.0.113.20"}`)
	h.want("add a static address", added, http.StatusOK, "")
	got := h.ok(http.MethodGet, instances+"/vm-1", "")
	nic, _ := got.at("networkInterfaces").([]any)[0].(map[string]any)
	access, _ := nic["accessConfigs"].([]any)[0].(map[string]any)
	if access["natIP"] != "203.0.113.20" || access["name"] != "external-nat" {
		t.Errorf("static access configuration: %v", access)
	}
	h.want("second access configuration", h.call(owner, http.MethodPost, instances+"/vm-1/addAccessConfig?networkInterface=nic0", `{"type":"ONE_TO_ONE_NAT"}`), http.StatusBadRequest, "invalid")
	h.want("other interface", h.call(owner, http.MethodPost, instances+"/vm-1/addAccessConfig?networkInterface=nic1", `{"type":"ONE_TO_ONE_NAT"}`), http.StatusBadRequest, "invalid")
	h.want("public DNS", h.call(owner, http.MethodPost, instances+"/vm-1/addAccessConfig?networkInterface=nic0", `{"type":"ONE_TO_ONE_NAT","setPublicPtr":true}`), http.StatusNotImplemented, "notImplemented")
	h.want("viewer deletes", h.call(viewer, http.MethodPost, instances+"/vm-1/deleteAccessConfig?networkInterface=nic0&accessConfig=external-nat", ""), http.StatusForbidden, "forbidden")

	h.want("delete", h.call(owner, http.MethodPost, instances+"/vm-1/deleteAccessConfig?networkInterface=nic0&accessConfig=external-nat", ""), http.StatusOK, "")
	got = h.ok(http.MethodGet, instances+"/vm-1", "")
	nic, _ = got.at("networkInterfaces").([]any)[0].(map[string]any)
	if nic["accessConfigs"] != nil {
		t.Errorf("access configuration kept after its deletion: %v", nic)
	}

	h.want("add an ephemeral address", h.call(owner, http.MethodPost, instances+"/vm-1/addAccessConfig?networkInterface=nic0", `{"name":"external-nat","type":"ONE_TO_ONE_NAT"}`), http.StatusOK, "")
	h.instances.Reconcile("demo-project", zoneName, "vm-1", func(i *domain.Instance) { i.ExternalIP = "203.0.113.31" })
	got = h.ok(http.MethodGet, instances+"/vm-1", "")
	nic, _ = got.at("networkInterfaces").([]any)[0].(map[string]any)
	if access, _ := nic["accessConfigs"].([]any)[0].(map[string]any); access["natIP"] != "203.0.113.31" {
		t.Errorf("ephemeral access configuration: %v", access)
	}
}
