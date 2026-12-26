package wiring_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/wiring"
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

// renderedConfiguration renders the chart with one of its CI values files and writes the
// configuration file it holds; it skips the test where helm is not installed.
func renderedConfiguration(t *testing.T, values string) string {
	t.Helper()
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	chart := filepath.Join("..", "..", "deploy", "chart", "cloud-in-k8s")
	rendered, err := exec.Command("helm", "template", "check", chart, "--namespace", "cloud-in-k8s",
		"--values", filepath.Join(chart, "ci", values), "--show-only", "templates/config.yaml").Output()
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
	return path
}

// TestChartConfigurationIsReadable keeps the configuration file the chart renders and the one
// the binary reads the same format.
func TestChartConfigurationIsReadable(t *testing.T) {
	path := renderedConfiguration(t, "network-values.yaml")
	topology, err := wiring.LoadTopology(path)
	if err != nil {
		t.Fatalf("the binary refuses the configuration the chart renders: %v", err)
	}
	if len(topology.Regions) != 2 || len(topology.Regions[0].Zones) != 2 || len(topology.ReservedRanges) != 2 ||
		!topology.NetworkBackend || topology.ExternalSubnet != "ovn-vpc-external-network" {
		t.Errorf("configuration read from the chart: %+v", topology)
	}
	catalog, quotas := topology.Catalog, topology.EffectiveQuotas()
	if catalog.Enabled || len(catalog.MachineTypes) != 4 || len(catalog.DiskTypes) != 1 || len(catalog.Images) != 2 ||
		catalog.EffectiveMaxDiskSizeGB() != 100 || quotas.Disks != 100 || quotas.DiskSizeGB != 500 {
		t.Errorf("catalogue read from the chart: %+v, quotas %+v", catalog, quotas)
	}
	if quotas.Instances != 20 || quotas.CPUs != 24 || quotas.StaticAddresses != 8 || quotas.InUseAddresses != 8 || quotas.GlobalInternalAddresses != 10 ||
		topology.EffectivePeeringEndpointRange().String() != "169.254.128.0/17" || len(topology.DNSServers) != 2 || topology.DNSServers[0].String() != "1.1.1.1" {
		t.Errorf("instance configuration read from the chart: quotas %+v, DNS servers %v", quotas, topology.DNSServers)
	}
	if members := catalog.Family("debian-cloud", "debian-12"); len(members) != 1 || members[0].SizeGB != 3 || !strings.HasPrefix(members[0].Checksum, "sha512:") {
		t.Errorf("default Debian image: %+v", members)
	}
	federation, err := wiring.LoadFederation(path)
	if err != nil || federation.Organization() != "organizations/0" {
		t.Errorf("federation settings read from the chart: %+v, %v", federation, err)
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
	project := p.call(admin, http.MethodGet, crmAPI+"/projects/plain-project", nil)
	number, _ := project.body["projectNumber"].(string)
	connectionsAPI := "/servicenetworking/v1/services/servicenetworking.googleapis.com/connections"
	network := "projects/" + number + "/global/networks/net-a"
	for name, attempt := range map[string]response{
		"reserve a peering range": p.call(admin, http.MethodPost, projectAPI+"/global/addresses", map[string]any{
			"name": "psa", "purpose": "VPC_PEERING", "addressType": "INTERNAL", "prefixLength": 16, "network": "global/networks/net-a",
		}),
		"list global addresses": p.call(admin, http.MethodGet, projectAPI+"/global/addresses", nil),
		"connect a network": p.call(admin, http.MethodPost, connectionsAPI, map[string]any{
			"network": network, "reservedPeeringRanges": []string{"psa"},
		}),
		"list connections":   p.call(admin, http.MethodGet, connectionsAPI+"?network="+network, nil),
		"insert a network":   p.call(admin, http.MethodPost, projectAPI+"/global/networks", map[string]any{"name": "net-a"}),
		"list networks":      p.call(admin, http.MethodGet, projectAPI+"/global/networks", nil),
		"list subnetworks":   p.call(admin, http.MethodGet, projectAPI+"/regions/"+kubetest.Region+"/subnetworks", nil),
		"list firewalls":     p.call(admin, http.MethodGet, projectAPI+"/global/firewalls", nil),
		"list routers":       p.call(admin, http.MethodGet, projectAPI+"/regions/"+kubetest.Region+"/routers", nil),
		"list addresses":     p.call(admin, http.MethodGet, projectAPI+"/regions/"+kubetest.Region+"/addresses", nil),
		"reserve an address": p.call(admin, http.MethodPost, projectAPI+"/regions/"+kubetest.Region+"/addresses", map[string]any{"name": "ip-1"}),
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

// batchPart is the answer to one call of a batch.
type batchPart struct {
	status int
	body   map[string]any
}

// batch sends API calls in one batch request and returns the answer to each.
func (p *platform) batch(bearer, path string, calls ...string) []batchPart {
	p.t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	for i, call := range calls {
		part, err := writer.CreatePart(textproto.MIMEHeader{
			"Content-Type": {"application/http"}, "Content-ID": {fmt.Sprintf("<call-%d>", i)},
		})
		if err != nil {
			p.t.Fatal(err)
		}
		_, _ = part.Write([]byte(call + " HTTP/1.1\r\n\r\n"))
	}
	_ = writer.Close()
	request, err := http.NewRequest(http.MethodPost, p.url+path, body)
	if err != nil {
		p.t.Fatal(err)
	}
	request.Header.Set("Content-Type", "multipart/mixed; boundary="+writer.Boundary())
	request.Header.Set("Authorization", "Bearer "+bearer)
	reply, err := http.DefaultClient.Do(request)
	if err != nil {
		p.t.Fatal(err)
	}
	defer func() { _ = reply.Body.Close() }()
	_, parameters, err := mime.ParseMediaType(reply.Header.Get("Content-Type"))
	if reply.StatusCode != http.StatusOK || err != nil {
		p.t.Fatalf("batch: HTTP %d, content type %q", reply.StatusCode, reply.Header.Get("Content-Type"))
	}
	var parts []batchPart
	reader := multipart.NewReader(reply.Body, parameters["boundary"])
	for {
		part, err := reader.NextPart()
		if err != nil {
			break
		}
		if want := fmt.Sprintf("<response-call-%d>", len(parts)); part.Header.Get("Content-ID") != want {
			p.t.Errorf("part %d answers %q, want %q", len(parts), part.Header.Get("Content-ID"), want)
		}
		response, err := http.ReadResponse(bufio.NewReader(part), nil)
		if err != nil {
			p.t.Fatalf("part %d is not an HTTP response: %v", len(parts), err)
		}
		answer := batchPart{status: response.StatusCode}
		if err := json.NewDecoder(response.Body).Decode(&answer.body); err != nil {
			p.t.Fatalf("part %d does not hold JSON: %v", len(parts), err)
		}
		parts = append(parts, answer)
	}
	return parts
}

// TestAPIDescription checks the description against the gateway it describes: it is served
// without a credential, and every method it lists is one the gateway serves.
func TestAPIDescription(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithNetworkBackend())
	env.StartSimulator(t)
	p := startPlatformOn(t, env, kubetest.Topology(true))
	admin := p.token(p.adminKey())

	document := p.call("", http.MethodGet, "/openapi.json", nil)
	paths, _ := document.body["paths"].(map[string]any)
	networks, _ := paths["/compute/v1/projects/{project}/global/networks"].(map[string]any)
	create, _ := networks["post"].(map[string]any)
	firewalls, _ := paths["/compute/v1/projects/{project}/global/firewalls"].(map[string]any)
	createRule, _ := firewalls["post"].(map[string]any)
	if document.status != http.StatusOK || len(networks) != 2 || fmt.Sprint(create["x-required-permissions"]) != "[compute.networks.create]" ||
		fmt.Sprint(createRule["x-required-permissions"]) != "[compute.firewalls.create compute.networks.updatePolicy]" {
		t.Fatalf("description: HTTP %d, networks %v, firewall creation %v", document.status, networks, createRule)
	}
	page, err := http.Get(p.url + "/swagger")
	if err != nil || page.StatusCode != http.StatusOK || page.Header.Get("Content-Security-Policy") == "" {
		t.Errorf("Swagger page: %v", err)
	}
	if page != nil {
		_ = page.Body.Close()
	}

	listed := 0
	for service, routes := range wiring.Routes() {
		for _, route := range routes {
			listed++
			path := "/" + service + route.Example()
			if got, _ := paths["/"+service+route.Path].(map[string]any); got[strings.ToLower(route.Method)] == nil {
				t.Errorf("%s %s is missing from the description", route.Method, path)
			}
			var body any
			if route.Method != http.MethodGet && route.Method != http.MethodDelete {
				body = map[string]any{}
			}
			answer := p.call(admin, route.Method, path, body)
			detail, _ := answer.body["error"].(map[string]any)
			if message, _ := detail["message"].(string); strings.HasPrefix(message, "no method matches") {
				t.Errorf("the description lists %s %s, which the gateway does not serve", route.Method, path)
			}
		}
	}
	if listed < 50 {
		t.Errorf("only %d methods listed", listed)
	}
}

func TestBatchRequests(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithNetworkBackend())
	env.StartSimulator(t)
	p := startPlatformOn(t, env, kubetest.Topology(true))
	admin := p.token(p.adminKey())
	p.createProject(admin, "batch-project")
	projectAPI := computeAPI + "/projects/batch-project"
	for _, name := range []string{"net-a", "net-b", "net-c"} {
		p.finished(admin, p.call(admin, http.MethodPost, projectAPI+"/global/networks", map[string]any{"name": name, "autoCreateSubnetworks": false}))
	}

	t.Run("a failing call among others", func(t *testing.T) {
		parts := p.batch(admin, "/batch/compute/v1", "GET "+projectAPI+"/global/networks/net-a", "GET "+projectAPI+"/global/networks/net-none")
		if len(parts) != 2 || parts[0].status != http.StatusOK || parts[0].body["name"] != "net-a" || parts[1].status != http.StatusNotFound {
			t.Errorf("parts: %+v", parts)
		}
	})

	t.Run("a batch gives no access a direct call would not give", func(t *testing.T) {
		viewerKey := p.newAccountKey(admin, "batch-project", "viewer")
		policyAPI := crmAPI + "/projects/batch-project"
		policy := p.call(admin, http.MethodPost, policyAPI+":getIamPolicy", nil)
		bindings, _ := policy.body["bindings"].([]any)
		policy.body["bindings"] = append(bindings, map[string]any{"role": "roles/viewer", "members": []string{"serviceAccount:" + viewerKey.ClientEmail}})
		if bound := p.call(admin, http.MethodPost, policyAPI+":setIamPolicy", map[string]any{"policy": policy.body}); bound.status != http.StatusOK {
			t.Fatalf("bind: %d %v", bound.status, bound.body)
		}
		viewer := p.token(viewerKey)
		parts := p.batch(viewer, "/batch", "GET "+projectAPI+"/global/networks", "DELETE "+projectAPI+"/global/networks/net-a")
		if len(parts) != 2 || parts[0].status != http.StatusOK || parts[1].status != http.StatusForbidden {
			t.Errorf("parts: %+v", parts)
		}
		if still := p.call(admin, http.MethodGet, projectAPI+"/global/networks/net-a", nil); still.status != http.StatusOK {
			t.Errorf("a refused call of a batch deleted the network: %d", still.status)
		}
	})

	t.Run("several deletions", func(t *testing.T) {
		parts := p.batch(admin, "/batch/compute/v1", "DELETE "+projectAPI+"/global/networks/net-b", "DELETE "+projectAPI+"/global/networks/net-c")
		if len(parts) != 2 {
			t.Fatalf("parts: %+v", parts)
		}
		for _, part := range parts {
			if part.status != http.StatusOK || part.body["operationType"] != "delete" {
				t.Errorf("part: %+v", part)
			}
			p.finished(admin, response(part))
		}
		for _, name := range []string{"net-b", "net-c"} {
			p.want(name+" after the batch", p.call(admin, http.MethodGet, projectAPI+"/global/networks/"+name, nil), http.StatusNotFound, "NOT_FOUND")
		}
	})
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

	p.finished(admin, p.call(admin, http.MethodPost, regionAPI+"/addresses", map[string]any{"name": "ip-a"}))
	address := p.call(admin, http.MethodGet, regionAPI+"/addresses/ip-a", nil)
	if address.body["status"] != "RESERVED" || address.body["address"] == nil {
		t.Errorf("a static address must hold an IP of the external network once reserved: %v", address.body)
	}
	p.finished(admin, p.call(admin, http.MethodDelete, regionAPI+"/addresses/ip-a", nil))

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
