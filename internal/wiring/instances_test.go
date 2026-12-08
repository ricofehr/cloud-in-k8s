package wiring_test

import (
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

func instanceBody(name string, extra map[string]any) map[string]any {
	body := map[string]any{
		"name": name, "machineType": "zones/" + kubetest.Zone + "/machineTypes/e2-micro",
		"disks": []any{map[string]any{"boot": true, "autoDelete": true, "initializeParams": map[string]any{
			"sourceImage": "projects/debian-cloud/global/images/family/debian-12",
		}}},
		"networkInterfaces": []any{map[string]any{
			"subnetwork":    "regions/" + kubetest.Region + "/subnetworks/sub-a",
			"accessConfigs": []any{map[string]any{"name": "external-nat", "type": "ONE_TO_ONE_NAT"}},
		}},
		"metadata":        map[string]any{"items": []any{map[string]any{"key": "startup-script", "value": "#!/bin/sh\necho hello\n"}}},
		"serviceAccounts": []any{map[string]any{"email": "default", "scopes": []string{"https://www.googleapis.com/auth/cloud-platform"}}},
		"scheduling":      map[string]any{"automaticRestart": true},
	}
	for key, value := range extra {
		body[key] = value
	}
	return body
}

func (p *platform) wantMissingBackend(name string, got response, backend string) {
	p.t.Helper()
	p.want(name, got, http.StatusNotImplemented, "UNIMPLEMENTED")
	detail, _ := got.body["error"].(map[string]any)
	if message, _ := detail["message"].(string); !strings.Contains(message, "no "+backend+" backend") {
		p.t.Errorf("%s: the answer must name the missing %s backend: %v", name, backend, got.body)
	}
}

// TestInstances drives instances through the gateway, the stores and the reconcilers, against
// the simulated backends and a simulated KubeVirt.
func TestInstances(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithMachines())
	env.StartSimulator(t)
	env.StartVolumeSimulator(t)
	env.StartMachineSimulator(t)
	p := startPlatformOn(t, env, kubetest.InstanceTopology())
	admin := p.token(p.adminKey())
	p.createProject(admin, "project-a")
	projectAPI := computeAPI + "/projects/project-a"
	zoneAPI := projectAPI + "/zones/" + kubetest.Zone
	instancesAPI := zoneAPI + "/instances"
	base := p.url + projectAPI

	p.finished(admin, p.call(admin, http.MethodPost, projectAPI+"/global/networks", map[string]any{"name": "net-a", "autoCreateSubnetworks": false}))
	subnetwork := map[string]any{"name": "sub-a", "network": "net-a", "ipCidrRange": "10.10.0.0/24"}
	p.finished(admin, p.call(admin, http.MethodPost, projectAPI+"/regions/"+kubetest.Region+"/subnetworks", subnetwork))
	p.finished(admin, p.call(admin, http.MethodPost, zoneAPI+"/disks", map[string]any{"name": "data-1", "sizeGb": "5"}))

	operatorKey := p.newAccountKey(admin, "project-a", "vm-operator")
	p.want("bind the instance role", p.bind(admin, "roles/compute.instanceAdmin.v1", operatorKey.ClientEmail), http.StatusOK, "")
	operator := p.token(operatorKey)
	viewerKey := p.newAccountKey(admin, "project-a", "vm-viewer")
	p.want("bind the viewer role", p.bind(admin, "roles/viewer", viewerKey.ClientEmail), http.StatusOK, "")
	viewer := p.token(viewerKey)
	networkKey := p.newAccountKey(admin, "project-a", "net-user")
	p.want("bind the network user role", p.bind(admin, "roles/compute.networkUser", networkKey.ClientEmail), http.StatusOK, "")
	networkUser := p.token(networkKey)

	p.want("a network user creates no instance", p.call(networkUser, http.MethodPost, instancesAPI, instanceBody("vm-0", nil)), http.StatusForbidden, "PERMISSION_DENIED")
	p.want("a viewer creates no instance", p.call(viewer, http.MethodPost, instancesAPI, instanceBody("vm-0", nil)), http.StatusForbidden, "PERMISSION_DENIED")
	if subnets := p.call(networkUser, http.MethodGet, projectAPI+"/regions/"+kubetest.Region+"/subnetworks/sub-a", nil); subnets.status != http.StatusOK {
		t.Errorf("a network user reads subnetworks: %d %v", subnets.status, subnets.body)
	}

	inserted := p.call(operator, http.MethodPost, instancesAPI, instanceBody("vm-1", map[string]any{"tags": map[string]any{"items": []string{"web"}}}))
	if inserted.body["operationType"] != "insert" || inserted.body["targetLink"] != base+"/zones/"+kubetest.Zone+"/instances/vm-1" {
		t.Errorf("insert operation: %d %v", inserted.status, inserted.body)
	}
	p.finished(operator, inserted)
	rule := map[string]any{"name": "allow-web", "network": "net-a", "allowed": []any{map[string]any{"IPProtocol": "tcp"}}}
	p.want("an instance administrator creates no firewall rule", p.call(operator, http.MethodPost, projectAPI+"/global/firewalls", rule), http.StatusForbidden, "PERMISSION_DENIED")

	read := func() response { return p.call(viewer, http.MethodGet, instancesAPI+"/vm-1", nil) }
	address := func(instance response) string {
		interfaces, _ := instance.body["networkInterfaces"].([]any)
		if len(interfaces) != 1 {
			t.Fatalf("interfaces: %v", instance.body)
		}
		value, _ := interfaces[0].(map[string]any)["networkIP"].(string)
		return value
	}
	running := read()
	first := address(running)
	parsed, err := netip.ParseAddr(first)
	if running.status != http.StatusOK || running.body["status"] != "RUNNING" || err != nil || !netip.MustParsePrefix("10.10.0.0/24").Contains(parsed) {
		t.Fatalf("running instance: %d %v", running.status, running.body)
	}
	if disks, _ := running.body["disks"].([]any); len(disks) != 1 || disks[0].(map[string]any)["source"] != base+"/zones/"+kubetest.Zone+"/disks/vm-1" {
		t.Errorf("disks: %v", running.body["disks"])
	}
	bootDisk := p.call(viewer, http.MethodGet, zoneAPI+"/disks/vm-1", nil)
	if users, _ := bootDisk.body["users"].([]any); len(users) != 1 || users[0] != base+"/zones/"+kubetest.Zone+"/instances/vm-1" {
		t.Errorf("users of the boot disk: %v", bootDisk.body)
	}
	p.want("delete a disk in use", p.call(admin, http.MethodDelete, zoneAPI+"/disks/vm-1", nil), http.StatusBadRequest, "FAILED_PRECONDITION")

	taken := instanceBody("vm-2", nil)
	taken["networkInterfaces"] = []any{map[string]any{"subnetwork": "sub-a", "networkIP": first}}
	p.want("address held by another instance", p.call(operator, http.MethodPost, instancesAPI, taken), http.StatusBadRequest, "INVALID_ARGUMENT")
	if _, leftover := p.call(viewer, http.MethodGet, zoneAPI+"/disks/vm-2", nil).body["name"]; leftover {
		t.Error("a refused instance left its boot disk")
	}

	if listed := p.call(viewer, http.MethodGet, instancesAPI, nil); listed.status != http.StatusOK || len(listed.body["items"].([]any)) != 1 {
		t.Errorf("a viewer lists instances: %d %v", listed.status, listed.body)
	}
	if console := p.call(viewer, http.MethodGet, instancesAPI+"/vm-1/serialPort", nil); console.status != http.StatusOK || console.body["kind"] != "compute#serialPortOutput" {
		t.Errorf("a viewer reads the serial port: %d %v", console.status, console.body)
	}
	p.want("a viewer stops nothing", p.call(viewer, http.MethodPost, instancesAPI+"/vm-1/stop", nil), http.StatusForbidden, "PERMISSION_DENIED")

	p.finished(operator, p.call(operator, http.MethodPost, instancesAPI+"/vm-1/stop", nil))
	if stopped := read(); stopped.body["status"] != "TERMINATED" || address(stopped) != first {
		t.Errorf("stopped instance: %v", stopped.body)
	}
	p.want("reset of a stopped instance", p.call(operator, http.MethodPost, instancesAPI+"/vm-1/reset", nil), http.StatusBadRequest, "FAILED_PRECONDITION")
	p.finished(operator, p.call(operator, http.MethodPost, instancesAPI+"/vm-1/stop", nil))
	p.finished(operator, p.call(operator, http.MethodPost, instancesAPI+"/vm-1/start", nil))
	if started := read(); started.body["status"] != "RUNNING" || address(started) != first {
		t.Errorf("started instance: %v", started.body)
	}
	p.finished(operator, p.call(operator, http.MethodPost, instancesAPI+"/vm-1/reset", nil))

	tags, _ := read().body["tags"].(map[string]any)
	p.finished(operator, p.call(operator, http.MethodPost, instancesAPI+"/vm-1/setTags", map[string]any{"items": []string{"web", "db"}, "fingerprint": tags["fingerprint"]}))
	stale := p.call(operator, http.MethodPost, instancesAPI+"/vm-1/setTags", map[string]any{"items": []string{}, "fingerprint": tags["fingerprint"]})
	if stale.status != http.StatusPreconditionFailed {
		t.Errorf("stale fingerprint: %d %v", stale.status, stale.body)
	}

	attach := map[string]any{"source": base + "/zones/" + kubetest.Zone + "/disks/data-1", "deviceName": "scratch"}
	p.finished(operator, p.call(operator, http.MethodPost, instancesAPI+"/vm-1/attachDisk", attach))
	if attached := read(); len(attached.body["disks"].([]any)) != 2 || attached.body["status"] != "RUNNING" {
		t.Errorf("instance with an attached disk: %v", attached.body)
	}
	if users, _ := p.call(viewer, http.MethodGet, zoneAPI+"/disks/data-1", nil).body["users"].([]any); len(users) != 1 {
		t.Errorf("users of the attached disk: %v", users)
	}
	p.finished(operator, p.call(operator, http.MethodPost, instancesAPI+"/vm-1/detachDisk?deviceName=scratch", nil))
	if users := p.call(viewer, http.MethodGet, zoneAPI+"/disks/data-1", nil).body["users"]; users != nil {
		t.Errorf("users of the detached disk: %v", users)
	}
	p.finished(operator, p.call(operator, http.MethodPost, instancesAPI+"/vm-1/attachDisk", attach))

	aggregated := p.call(viewer, http.MethodGet, projectAPI+"/aggregated/instances", nil)
	scoped, _ := aggregated.body["items"].(map[string]any)["zones/"+kubetest.Zone].(map[string]any)
	if found, _ := scoped["instances"].([]any); len(found) != 1 {
		t.Errorf("aggregated list: %v", aggregated.body)
	}
	p.want("the subnetwork of an instance cannot be deleted",
		p.call(admin, http.MethodDelete, projectAPI+"/regions/"+kubetest.Region+"/subnetworks/sub-a", nil), http.StatusBadRequest, "FAILED_PRECONDITION")

	deleted := p.call(operator, http.MethodDelete, instancesAPI+"/vm-1", nil)
	p.finished(operator, deleted)
	p.want("deleted instance", read(), http.StatusNotFound, "NOT_FOUND")
	p.want("boot disk of a deleted instance", p.call(viewer, http.MethodGet, zoneAPI+"/disks/vm-1", nil), http.StatusNotFound, "NOT_FOUND")
	if kept := p.call(viewer, http.MethodGet, zoneAPI+"/disks/data-1", nil); kept.status != http.StatusOK || kept.body["users"] != nil {
		t.Errorf("data disk of a deleted instance: %d %v", kept.status, kept.body)
	}
	p.finished(admin, p.call(admin, http.MethodDelete, zoneAPI+"/disks/data-1", nil))
}

func TestInstancesWithoutComputeBackend(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithNetworkBackend())
	env.StartSimulator(t)
	p := startPlatformOn(t, env, kubetest.Topology(true))
	admin := p.token(p.adminKey())
	p.createProject(admin, "net-only")
	projectAPI := computeAPI + "/projects/net-only"
	instancesAPI := projectAPI + "/zones/" + kubetest.Zone + "/instances"
	p.wantMissingBackend("insert an instance", p.call(admin, http.MethodPost, instancesAPI, instanceBody("vm-1", nil)), "compute")
	p.wantMissingBackend("list instances", p.call(admin, http.MethodGet, instancesAPI, nil), "compute")
	p.wantMissingBackend("aggregated instances", p.call(admin, http.MethodGet, projectAPI+"/aggregated/instances", nil), "compute")
	p.finished(admin, p.call(admin, http.MethodPost, projectAPI+"/global/networks", map[string]any{"name": "net-a", "autoCreateSubnetworks": false}))
	p.finished(admin, p.call(admin, http.MethodDelete, projectAPI+"/global/networks/net-a", nil))
}

func TestInstancesWithoutNetworkBackend(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithComputeBackend())
	env.StartVolumeSimulator(t)
	p := startPlatformOn(t, env, kubetest.ComputeTopology())
	admin := p.token(p.adminKey())
	p.createProject(admin, "disks-only")
	zoneAPI := computeAPI + "/projects/disks-only/zones/" + kubetest.Zone
	p.wantMissingBackend("insert an instance", p.call(admin, http.MethodPost, zoneAPI+"/instances", instanceBody("vm-1", nil)), "network")
	p.wantMissingBackend("get an instance", p.call(admin, http.MethodGet, zoneAPI+"/instances/vm-1", nil), "network")
	p.wantMissingBackend("serial port", p.call(admin, http.MethodGet, zoneAPI+"/instances/vm-1/serialPort", nil), "network")
	p.finished(admin, p.call(admin, http.MethodPost, zoneAPI+"/disks", map[string]any{"name": "data-1"}))
	p.finished(admin, p.call(admin, http.MethodDelete, zoneAPI+"/disks/data-1", nil))
}
