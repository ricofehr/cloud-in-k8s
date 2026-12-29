//go:build e2e

// Package e2e runs the end-to-end suite without a cluster: the gateway and the controllers run
// in this process against a local test API server, with simulated network, compute and SQL
// backends and a simulated KubeVirt, and run.sh drives them with the real gcloud and Terraform. Run it with
// `make e2e-local`.
package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify/oidctest"
	"github.com/ricofehr/cloud-in-k8s/internal/wiring"
)

const namespaceSweepInterval = 500 * time.Millisecond

func TestWithRealClients(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	workDir := t.TempDir()

	logPath := filepath.Join(workDir, "gateway.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logFile.Close() }()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logFile, nil)))

	// E2E_LOCAL_NETWORK_BACKEND=false runs the suite as on an installation without a network
	// backend, which is how the chart installs by default.
	networkBackend := os.Getenv("E2E_LOCAL_NETWORK_BACKEND") != "false"
	// E2E_LOCAL_COMPUTE_BACKEND=false does the same for the compute backend.
	computeBackend := os.Getenv("E2E_LOCAL_COMPUTE_BACKEND") != "false"
	// E2E_LOCAL_SQL_BACKEND=false does the same for the SQL backend, which needs the network
	// backend for the public address of its instances.
	sqlBackend := networkBackend && os.Getenv("E2E_LOCAL_SQL_BACKEND") != "false"
	var options []kubetest.Option
	if networkBackend {
		options = append(options, kubetest.WithNetworkBackend())
	}
	if computeBackend {
		options = append(options, kubetest.WithComputeBackend())
	}
	if networkBackend && computeBackend {
		options = append(options, kubetest.WithMachines())
	}
	if sqlBackend {
		// The gateway lists the backups the schedule of a database cluster made, which are
		// CloudNativePG's objects; nothing makes any here.
		options = append(options, kubetest.WithSQLBackend())
	}
	env := kubetest.Start(t, options...)
	topology := kubetest.Topology(networkBackend)
	if networkBackend {
		env.StartSimulator(t)
	}
	if computeBackend {
		env.StartVolumeSimulator(t)
		topology.Catalog = kubetest.Catalog()
	}
	if topology.InstancesServed() {
		env.StartMachineSimulator(t)
	}
	if sqlBackend {
		env.StartSQLSimulator(t)
	}
	env.StartControllers(t, topology)
	go finalizeNamespaces(ctx, env)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gatewayURL := "http://" + listener.Addr().String()
	issuerKeyPath, federation := declaredFederation(t, workDir)
	config := wiring.Config{
		ExternalURL: gatewayURL, Namespace: kubetest.PlatformNamespace, Topology: topology, Console: simulatedConsole{},
		Federation: federation,
	}
	if sqlBackend {
		config.SQL = kubetest.SQLBackupConfig()
	}
	handler, err := wiring.NewGateway(ctx, env.Client, config)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()

	if err := wiring.NewBootstrapper(env.Client, config, time.Minute).Run(ctx); err != nil {
		t.Fatal(err)
	}
	secret := &corev1.Secret{}
	secretKey := client.ObjectKey{Namespace: kubetest.PlatformNamespace, Name: store.AdminKeySecret}
	if err := env.Client.Get(ctx, secretKey, secret); err != nil {
		t.Fatal(err)
	}
	adminKeyPath := filepath.Join(workDir, "admin.json")
	if err := os.WriteFile(adminKeyPath, secret.Data["key.json"], 0o600); err != nil {
		t.Fatal(err)
	}

	suite := exec.CommandContext(ctx, "./run.sh", gatewayURL, adminKeyPath)
	suite.Env = append(os.Environ(), "GATEWAY_LOG_CMD=cat "+logPath, "E2E_REGION="+kubetest.Region,
		"E2E_NETWORK_BACKEND="+strconv.FormatBool(networkBackend), "E2E_COMPUTE_BACKEND="+strconv.FormatBool(computeBackend),
		"E2E_SQL_BACKEND="+strconv.FormatBool(sqlBackend), "E2E_SQL_BACKUPS="+strconv.FormatBool(sqlBackend),
		"E2E_IMAGE_PROJECT=debian-cloud", "E2E_IMAGE_FAMILY=debian-12", "E2E_EXPANDABLE_DISK_TYPE=pd-ssd",
		"E2E_ISSUER_KEY="+issuerKeyPath, "E2E_ISSUER_URI="+issuerURI, "E2E_ORGANIZATION_DISPLAY_NAME="+organizationDisplayName)
	suite.Stdout, suite.Stderr = os.Stdout, os.Stderr
	if err := suite.Run(); err != nil {
		gatewayLog, _ := os.ReadFile(logPath)
		t.Fatalf("end-to-end suite failed: %v\n--- gateway log ---\n%s", err, gatewayLog)
	}
	for _, call := range undescribedCalls(t, logPath) {
		t.Errorf("the clients made a call the gateway served and the API description does not list: %s", call)
	}
	checkAdministratorRemoved(ctx, t, env, config)
}

// checkAdministratorRemoved upgrades the installation without its declared administrator: the
// bootstrap takes the administrator roles back, and leaves the binding run.sh made on the
// organization through the API.
func checkAdministratorRemoved(ctx context.Context, t *testing.T, env *kubetest.Env, config wiring.Config) {
	t.Helper()
	config.Federation.Administrators = nil
	if err := wiring.NewBootstrapper(env.Client, config, time.Minute).Run(ctx); err != nil {
		t.Fatal(err)
	}
	policy, err := (&store.Policies{Client: env.Client, PlatformNamespace: kubetest.PlatformNamespace}).GetOrganization(ctx)
	if err != nil {
		t.Fatal(err)
	}
	removed, bound := iam.WorkforceGroupMember("people", "admins"), iam.WorkforceSubjectMember("people", "dave")
	kept := false
	for _, binding := range policy.Bindings {
		if slices.Contains(binding.Members, removed) {
			t.Errorf("the removed administrator %s still holds %s", removed, binding.Role)
		}
		kept = kept || (binding.Role == "roles/resourcemanager.organizationViewer" && slices.Contains(binding.Members, bound))
	}
	if !kept {
		t.Errorf("the bootstrap removed the binding of %s made through the API: %v", bound, policy.Bindings)
	}
}

// organizationDisplayName is the display name the installation gives its organization.
const organizationDisplayName = "Example Corp"

// issuerURI names the test identity provider. The gateway never calls it: the declared provider
// carries its keys inline.
const issuerURI = "https://idp.example.com/realms/cloud"

// declaredFederation makes the signing key of the test identity provider and declares, as the
// chart values do, the pool and provider run.sh signs people in with and the administrator group
// it uses. It returns the path of the key file and the declarations.
func declaredFederation(t *testing.T, workDir string) (string, iam.Federation) {
	t.Helper()
	key, err := oidctest.GenerateKey("e2e-1")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := key.PEM()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(workDir, "issuer.pem")
	if err := os.WriteFile(keyPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	jwks, err := oidctest.JWKS(key)
	if err != nil {
		t.Fatal(err)
	}
	return keyPath, iam.Federation{
		OrganizationID: iam.DefaultOrganizationID, OrganizationDisplayName: organizationDisplayName,
		Pools: []iam.DeclaredWorkforcePool{{
			Pool: iam.WorkforcePool{ID: "people", DisplayName: "People"},
			Providers: []iam.WorkforcePoolProvider{{
				ID: "corp-idp", IssuerURI: issuerURI, ClientID: "cloud-portal", JWKS: jwks,
				AttributeMapping: map[string]string{iam.MappingSubject: "assertion.sub", iam.MappingGroups: "assertion.groups"},
			}},
		}},
		Administrators: []string{iam.WorkforceGroupMember("people", "admins")},
	}
}

// simulatedConsole stands for the serial port of the guests the simulated cluster never boots.
type simulatedConsole struct{}

func (simulatedConsole) Output(_ context.Context, instance compute.Instance, start int64) (string, int64, error) {
	output := ""
	if instance.Status() == compute.InstanceRunning {
		output = "simulated boot of " + instance.Name + "\n"
	}
	begin := min(start, int64(len(output)))
	return output[begin:], int64(len(output)), nil
}

// undescribedCalls returns the API calls the gateway served during the suite that match no
// method of the description. The real clients are the best enumeration there is of what the
// gateway serves: this is what keeps the description from falling behind the handlers.
func undescribedCalls(t *testing.T, logPath string) []string {
	t.Helper()
	logFile, err := os.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logFile.Close() }()
	routes := wiring.Routes()
	seen := map[string]bool{}
	var undescribed []string
	scanner := bufio.NewScanner(logFile)
	scanner.Buffer(make([]byte, 0, 1<<20), 1<<20)
	for scanner.Scan() {
		var record struct {
			Message string `json:"msg"`
			Method  string `json:"method"`
			Path    string `json:"path"`
			Status  int    `json:"status"`
		}
		if json.Unmarshal(scanner.Bytes(), &record) != nil || record.Message != "request" {
			continue
		}
		service, _, _ := strings.Cut(strings.TrimPrefix(record.Path, "/"), "/")
		// Paths outside the services (the token endpoint, batch requests, whose calls are
		// logged one by one) are not methods of an API; an unknown method is reported by the
		// suite itself, and a method the platform names but does not implement is not listed.
		if routes[service] == nil || record.Status == http.StatusNotFound || record.Status == http.StatusNotImplemented {
			continue
		}
		call := record.Method + " " + record.Path
		if _, _, described := httpapi.MatchRoute(routes, record.Method, record.Path); !described && !seen[call] {
			seen[call] = true
			undescribed = append(undescribed, call)
		}
	}
	return undescribed
}

// finalizeNamespaces plays the part of the namespace controller, which the test API server
// lacks, so that project deletion completes as it does on a real cluster.
func finalizeNamespaces(ctx context.Context, env *kubetest.Env) {
	ticker := time.NewTicker(namespaceSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		namespaces := &corev1.NamespaceList{}
		if err := env.Client.List(ctx, namespaces); err != nil {
			continue
		}
		for i := range namespaces.Items {
			if !namespaces.Items[i].DeletionTimestamp.IsZero() {
				_ = env.FinalizeNamespace(ctx, namespaces.Items[i].Name)
			}
		}
	}
}
