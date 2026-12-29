// Package kubetest starts a local Kubernetes API server with the platform's CRDs for tests.
package kubetest

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/controller"
)

const (
	// PlatformNamespace is the namespace the tests use as the platform's own.
	PlatformNamespace = "cloud-in-k8s"
	// SecurityGroupSettle is how long the test controllers wait for a security group's report
	// to settle: long enough to see the simulator answer, short enough for tests.
	SecurityGroupSettle = 300 * time.Millisecond
	// WorkloadRole is the role the test controllers bind to themselves in project namespaces
	// when the topology serves instances.
	WorkloadRole = "test-instance-workloads"
	// PlatformImage is the image the test controllers run the platform's own workloads with, such
	// as the front proxies of SQL instances.
	PlatformImage = "registry.example.test/cloud-in-k8s:test"
	// ImageSyncInterval is how often the test controllers compare the image catalogue with
	// the cluster.
	ImageSyncInterval = 200 * time.Millisecond
)

// Env is a running test API server.
type Env struct {
	Config *rest.Config
	Client client.Client
	Scheme *k8sruntime.Scheme

	// simulatorPaused stops the simulated backend from answering, as a backend that is slow
	// or down would.
	simulatorPaused atomic.Bool
	// cnpgPaused stops the simulated CloudNativePG from acting.
	cnpgPaused atomic.Bool
	// backupsPaused stops the simulated CloudNativePG from running the backups it was asked for,
	// and backupsFail makes it end them in failure.
	backupsPaused atomic.Bool
	backupsFail   atomic.Bool
	// proxiesPaused stops the simulated Deployment controller from reporting the front proxies of
	// SQL instances as available.
	proxiesPaused atomic.Bool
	// unschedulable makes the simulated cluster unable to place the pod of a machine.
	unschedulable atomic.Bool
}

// Option adjusts the test API server.
type Option func(*envtest.Environment)

func repoPath(elements ...string) string {
	_, thisFile, _, _ := runtime.Caller(0)
	return filepath.Join(append([]string{filepath.Dir(thisFile), "..", "..", "..", ".."}, elements...)...)
}

// WithNetworkBackend installs the CRDs of the network backend as well, as a cluster running
// Kube-OVN and Multus has them. Nothing acts on them unless the test starts the Simulator.
func WithNetworkBackend() Option { return withBackendCRDs }

// WithComputeBackend installs the CRDs of the compute backend as well, as a cluster running
// CDI has them. Nothing acts on them unless the test starts the volume simulator.
func WithComputeBackend() Option { return withBackendCRDs }

// WithMachines installs the CRDs of KubeVirt as well, which instances need on top of both
// backends. Nothing acts on them unless the test starts the machine simulator.
func WithMachines() Option {
	return func(environment *envtest.Environment) {
		withBackendCRDs(environment)
		environment.CRDDirectoryPaths = append(environment.CRDDirectoryPaths, repoPath("test", "crds", "kubevirt"))
	}
}

// WithSQLBackend installs the CRDs of CloudNativePG as well, as a cluster running its operator
// has them: the real ones, so that the API server prunes whatever the platform's mirror of them
// names wrongly. Nothing acts on them unless the test starts the CNPG simulator.
func WithSQLBackend() Option {
	return func(environment *envtest.Environment) {
		environment.CRDDirectoryPaths = append(environment.CRDDirectoryPaths, repoPath("test", "crds", "cnpg"))
	}
}

// WithBackupPlugin installs the CRD of the Barman Cloud plugin as well, as a cluster that has the
// plugin does: the real one, as for CloudNativePG. It needs WithSQLBackend.
func WithBackupPlugin() Option {
	return func(environment *envtest.Environment) {
		environment.CRDDirectoryPaths = append(environment.CRDDirectoryPaths, repoPath("test", "crds", "barman"))
	}
}

// withBackendCRDs installs the third-party CRDs of both backends, which share one directory.
func withBackendCRDs(environment *envtest.Environment) {
	crds := repoPath("test", "crds")
	if !slices.Contains(environment.CRDDirectoryPaths, crds) {
		environment.CRDDirectoryPaths = append(environment.CRDDirectoryPaths, crds)
	}
}

// Start launches an API server with the CRDs installed and the platform namespace created.
// It needs KUBEBUILDER_ASSETS, which `make test` sets.
func Start(t testing.TB, options ...Option) *Env {
	t.Helper()
	environment := &envtest.Environment{
		CRDDirectoryPaths:     []string{repoPath("deploy", "chart", "cloud-in-k8s", "templates", "crds")},
		ErrorIfCRDPathMissing: true,
	}
	for _, option := range options {
		option(environment)
	}
	config, err := environment.Start()
	if err != nil {
		t.Fatalf("start the test API server (run through `make test`): %v", err)
	}
	t.Cleanup(func() { _ = environment.Stop() })

	scheme := kube.NewScheme()
	kubeClient, err := client.New(config, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: PlatformNamespace}}
	if err := kubeClient.Create(context.Background(), namespace); err != nil {
		t.Fatal(err)
	}
	return &Env{Config: config, Client: kubeClient, Scheme: scheme}
}

// StartControllers runs the platform's reconcilers against the test API server until the test
// ends. The networking reconcilers run when the topology says the installation has a backend.
func (e *Env) StartControllers(t testing.TB, topology compute.Topology) {
	t.Helper()
	e.StartControllersFor(t, topology, sql.Config{})
}

// StartControllersFor is StartControllers for an installation that may also serve Cloud SQL:
// the SQL reconcilers run when the configuration enables the backend, and need WithSQLBackend.
func (e *Env) StartControllersFor(t testing.TB, topology compute.Topology, config sql.Config) {
	t.Helper()
	manager, err := controller.NewManager(e.Config, controller.Options{
		Scheme: e.Scheme, AllowDuplicateNames: true, Topology: topology, SQL: config, SecurityGroupSettle: SecurityGroupSettle,
		Namespace: PlatformNamespace, ImageSyncInterval: ImageSyncInterval,
		SelfImage: PlatformImage, SelfImagePullPolicy: corev1.PullIfNotPresent,
		ProjectGrants: []controller.RoleGrant{{Role: WorkloadRole, ServiceAccount: "controller", Namespace: PlatformNamespace}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if err := manager.Start(ctx); err != nil {
			t.Errorf("controller manager: %v", err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
}

// FinalizeNamespace plays the part of the namespace controller, which the test API server
// lacks: it lets a namespace that is being deleted disappear.
func (e *Env) FinalizeNamespace(ctx context.Context, name string) error {
	namespace := &corev1.Namespace{}
	if err := e.Client.Get(ctx, client.ObjectKey{Name: name}, namespace); err != nil {
		return client.IgnoreNotFound(err)
	}
	namespace.Spec.Finalizers = nil
	return e.Client.SubResource("finalize").Update(ctx, namespace)
}
