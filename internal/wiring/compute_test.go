package wiring_test

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube/apis/v1alpha1"

	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/gcp-in-k8s/internal/wiring"
)

const computeAPI = "/compute/v1"

func TestLoadTopology(t *testing.T) {
	write := func(content string) string {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	valid := `{"regions":[{"name":"us-central1","zones":["us-central1-a"],"autoSubnetCidr":"10.128.0.0/20"}],
		"reservedRanges":["10.244.0.0/16"],"networkBackend":{"enabled":true,"externalSubnet":"external"}}`
	topology, err := wiring.LoadTopology(write(valid))
	if err != nil || len(topology.Regions) != 1 || !topology.NetworkBackend || topology.ExternalSubnet != "external" || len(topology.ReservedRanges) != 1 {
		t.Errorf("valid file: %+v, %v", topology, err)
	}
	if _, err := wiring.LoadTopology(filepath.Join(t.TempDir(), "missing.json")); err == nil || !strings.Contains(err.Error(), "missing.json") {
		t.Errorf("a missing file must be named: %v", err)
	}
	_, err = wiring.LoadTopology(write(`{"regions":[{"name":"us-central1","zones":[],"autoSubnetCidr":"10.128.0.0/20"}]}`))
	if err == nil || !strings.Contains(err.Error(), "has no zone") {
		t.Errorf("an invalid file must say what is wrong: %v", err)
	}
}

// TestChartConfigurationIsReadable keeps the configuration file the chart renders and the one
// the binary reads the same format.
func TestChartConfigurationIsReadable(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	chart := filepath.Join("..", "..", "deploy", "chart", "gcp-in-k8s")
	rendered, err := exec.Command("helm", "template", "check", chart, "--namespace", "gcp-in-k8s",
		"--values", filepath.Join(chart, "ci", "network-values.yaml"), "--show-only", "templates/config.yaml").Output()
	if err != nil {
		t.Fatalf("render the chart: %v", err)
	}
	var configMap struct {
		Data map[string]string `json:"data"`
	}
	if err := yaml.Unmarshal(rendered, &configMap); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(configMap.Data["config.json"]), 0o600); err != nil {
		t.Fatal(err)
	}
	topology, err := wiring.LoadTopology(path)
	if err != nil {
		t.Fatalf("the binary refuses the configuration the chart renders: %v", err)
	}
	if len(topology.Regions) != 2 || len(topology.Regions[0].Zones) != 2 || len(topology.ReservedRanges) != 2 ||
		!topology.NetworkBackend || topology.ExternalSubnet != "ovn-vpc-external-network" {
		t.Errorf("configuration read from the chart: %+v", topology)
	}
}

func TestComputeWithoutNetworkBackend(t *testing.T) {
	p := startPlatform(t)
	admin := p.token(p.adminKey())
	p.createProject(admin, "plain-project")
	projectAPI := computeAPI + "/projects/plain-project"

	regions := p.call(admin, http.MethodGet, projectAPI+"/regions", nil)
	if items, _ := regions.body["items"].([]any); regions.status != http.StatusOK || len(items) != 1 {
		t.Errorf("regions: %d %v", regions.status, regions.body)
	}
	if zone := p.call(admin, http.MethodGet, projectAPI+"/zones/"+kubetest.Zone, nil); zone.status != http.StatusOK || zone.body["status"] != "UP" {
		t.Errorf("zone: %d %v", zone.status, zone.body)
	}
	for name, attempt := range map[string]response{
		"insert a network": p.call(admin, http.MethodPost, projectAPI+"/global/networks", map[string]any{"name": "net-a"}),
		"list networks":    p.call(admin, http.MethodGet, projectAPI+"/global/networks", nil),
		"list subnetworks": p.call(admin, http.MethodGet, projectAPI+"/regions/"+kubetest.Region+"/subnetworks", nil),
		"list firewalls":   p.call(admin, http.MethodGet, projectAPI+"/global/firewalls", nil),
		"list routers":     p.call(admin, http.MethodGet, projectAPI+"/regions/"+kubetest.Region+"/routers", nil),
	} {
		p.want(name, attempt, http.StatusNotImplemented, "UNIMPLEMENTED")
		detail, _ := attempt.body["error"].(map[string]any)
		if message, _ := detail["message"].(string); !strings.Contains(message, "no network backend") {
			t.Errorf("%s: the answer must name the missing backend: %v", name, attempt.body)
		}
	}
	p.want("no credential", p.call("", http.MethodGet, projectAPI+"/regions", nil), http.StatusUnauthorized, "UNAUTHENTICATED")
}

// finished waits on a Compute operation until it is done, and fails the test on an error.
func (p *platform) finished(bearer string, started response) {
	p.t.Helper()
	selfLink, _ := started.body["selfLink"].(string)
	if started.status != http.StatusOK || selfLink == "" {
		p.t.Fatalf("not an operation: %d %v", started.status, started.body)
	}
	path := strings.TrimPrefix(selfLink, p.url)
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		waited := p.call(bearer, http.MethodPost, path+"/wait", nil)
		if waited.status != http.StatusOK {
			p.t.Fatalf("wait: %d %v", waited.status, waited.body)
		}
		if waited.body["status"] == "DONE" {
			if waited.body["error"] != nil {
				p.t.Fatalf("operation failed: %v", waited.body)
			}
			return
		}
	}
	p.t.Fatalf("operation %s did not finish", path)
}

// backendOf returns the name of the VPC made for a network, as its status publishes it.
func (p *platform) backendOf(projectID, network string) string {
	p.t.Helper()
	object := &v1alpha1.ComputeNetwork{}
	key := client.ObjectKey{Namespace: v1alpha1.ProjectNamespace(projectID), Name: network}
	if err := p.env.Client.Get(ctx, key, object); err != nil || object.Status.SecurityGroup == "" {
		p.t.Fatalf("network %s publishes no backend: %v", network, err)
	}
	// The VPC and the base security group of a network share one name.
	return object.Status.SecurityGroup
}

func TestComputeNetworking(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithNetworkBackend())
	env.StartSimulator(t)
	p := startPlatformOn(t, env, kubetest.Topology(true))
	admin := p.token(p.adminKey())
	p.createProject(admin, "net-project")
	projectAPI := computeAPI + "/projects/net-project"
	regionAPI := projectAPI + "/regions/" + kubetest.Region
	base := p.url + projectAPI

	if networks := p.call(admin, http.MethodGet, projectAPI+"/global/networks", nil); networks.status != http.StatusOK || networks.body["items"] != nil {
		t.Errorf("a new project has no network: %d %v", networks.status, networks.body)
	}

	p.finished(admin, p.call(admin, http.MethodPost, projectAPI+"/global/networks", map[string]any{"name": "net-auto"}))
	automatic := p.call(admin, http.MethodGet, regionAPI+"/subnetworks/net-auto", nil)
	if automatic.status != http.StatusOK || automatic.body["ipCidrRange"] != "10.128.0.0/20" || automatic.body["network"] != base+"/global/networks/net-auto" {
		t.Errorf("automatic subnetwork: %d %v", automatic.status, automatic.body)
	}
	autoNetwork := p.call(admin, http.MethodGet, projectAPI+"/global/networks/net-auto", nil)
	if links, _ := autoNetwork.body["subnetworks"].([]any); len(links) != 1 || links[0] != base+"/regions/"+kubetest.Region+"/subnetworks/net-auto" {
		t.Errorf("auto mode network: %v", autoNetwork.body)
	}

	p.finished(admin, p.call(admin, http.MethodPost, projectAPI+"/global/networks", map[string]any{"name": "net-a", "autoCreateSubnetworks": false}))
	subnetwork := map[string]any{"name": "sub-a", "network": base + "/global/networks/net-a", "ipCidrRange": "10.10.0.0/24"}
	p.finished(admin, p.call(admin, http.MethodPost, regionAPI+"/subnetworks", subnetwork))
	reserved := map[string]any{"name": "sub-pods", "network": "net-a", "ipCidrRange": "10.244.4.0/24"}
	p.want("range reserved by the cluster", p.call(admin, http.MethodPost, regionAPI+"/subnetworks", reserved), http.StatusBadRequest, "INVALID_ARGUMENT")

	rule := map[string]any{"name": "allow-ssh", "network": "net-a", "allowed": []any{map[string]any{"IPProtocol": "tcp", "ports": []string{"22"}}}}
	p.finished(admin, p.call(admin, http.MethodPost, projectAPI+"/global/firewalls", rule))
	patched := p.call(admin, http.MethodPatch, projectAPI+"/global/firewalls/allow-ssh", map[string]any{"sourceRanges": []string{"10.10.0.0/24"}})
	if patched.body["operationType"] != "patch" {
		t.Errorf("patch operation: %v", patched.body)
	}
	p.finished(admin, patched)

	router := map[string]any{"name": "router-a", "network": "net-a", "nats": []any{map[string]any{
		"name": "nat-a", "natIpAllocateOption": "AUTO_ONLY", "sourceSubnetworkIpRangesToNat": "ALL_SUBNETWORKS_ALL_IP_RANGES",
	}}}
	p.finished(admin, p.call(admin, http.MethodPost, regionAPI+"/routers", router))
	status := p.call(admin, http.MethodGet, regionAPI+"/routers/router-a/getRouterStatus", nil)
	result, _ := status.body["result"].(map[string]any)
	natStatus, _ := result["natStatus"].([]any)
	if len(natStatus) != 1 || natStatus[0].(map[string]any)["autoAllocatedNatIps"] == nil {
		t.Errorf("the status of the router must report the address of its NAT: %v", status.body)
	}

	inUse := p.call(admin, http.MethodDelete, projectAPI+"/global/networks/net-a", nil)
	p.want("network in use", inUse, http.StatusBadRequest, "FAILED_PRECONDITION")
	p.want("subnetwork hosting the NAT gateway", p.call(admin, http.MethodDelete, regionAPI+"/subnetworks/sub-a", nil), http.StatusBadRequest, "FAILED_PRECONDITION")

	firstID, _ := p.call(admin, http.MethodGet, projectAPI+"/global/networks/net-a", nil).body["id"].(string)
	firstBackend := p.backendOf("net-project", "net-a")
	p.finished(admin, p.call(admin, http.MethodDelete, regionAPI+"/routers/router-a", nil))
	p.finished(admin, p.call(admin, http.MethodDelete, projectAPI+"/global/firewalls/allow-ssh", nil))
	p.finished(admin, p.call(admin, http.MethodDelete, regionAPI+"/subnetworks/sub-a", nil))
	p.finished(admin, p.call(admin, http.MethodDelete, projectAPI+"/global/networks/net-a", nil))
	p.finished(admin, p.call(admin, http.MethodDelete, projectAPI+"/global/networks/net-auto", nil))
	p.want("deleted network", p.call(admin, http.MethodGet, projectAPI+"/global/networks/net-a", nil), http.StatusNotFound, "NOT_FOUND")
	p.want("automatic subnetwork of a deleted network", p.call(admin, http.MethodGet, regionAPI+"/subnetworks/net-auto", nil), http.StatusNotFound, "NOT_FOUND")

	p.finished(admin, p.call(admin, http.MethodPost, projectAPI+"/global/networks", map[string]any{"name": "net-a", "autoCreateSubnetworks": false}))
	if secondID, _ := p.call(admin, http.MethodGet, projectAPI+"/global/networks/net-a", nil).body["id"].(string); secondID == "" || secondID == firstID {
		t.Errorf("a network created again under the same name gets a new id: %q then %q", firstID, secondID)
	}
	secondBackend := p.backendOf("net-project", "net-a")
	if secondBackend == firstBackend {
		t.Errorf("a network created again under the same name must get backend objects of its own, got %s twice", firstBackend)
	}
	if err := env.Client.Get(ctx, client.ObjectKey{Name: firstBackend}, &kubeovn.Vpc{}); !apierrors.IsNotFound(err) {
		t.Errorf("the VPC of the deleted network must be gone, got %v", err)
	}
}
