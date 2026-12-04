// Package kubetest starts a local Kubernetes API server with the platform's CRDs for tests.
package kubetest

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube/controller"
)

// PlatformNamespace is the namespace the tests use as the platform's own.
const PlatformNamespace = "gcp-in-k8s"

// Env is a running test API server.
type Env struct {
	Config *rest.Config
	Client client.Client
	Scheme *k8sruntime.Scheme
}

// Start launches an API server with the CRDs installed and the platform namespace created.
// It needs KUBEBUILDER_ASSETS, which `make test` sets.
func Start(t testing.TB) *Env {
	t.Helper()
	_, thisFile, _, _ := runtime.Caller(0)
	repoRoot := filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "..")
	environment := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join(repoRoot, "deploy", "chart", "gcp-in-k8s", "templates", "crds")},
		ErrorIfCRDPathMissing: true,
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

// StartControllers runs the platform's reconcilers against the test API server until the test ends.
func (e *Env) StartControllers(t testing.TB) {
	t.Helper()
	manager, err := controller.NewManager(e.Config, controller.Options{Scheme: e.Scheme, AllowDuplicateNames: true})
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
