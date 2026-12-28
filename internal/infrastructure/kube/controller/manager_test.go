package controller_test

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/controller"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

func freeAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	return listener.Addr().String()
}

func TestManagerHealthEndpoints(t *testing.T) {
	env := kubetest.Start(t)
	address := freeAddress(t)
	manager, err := controller.NewManager(env.Config, controller.Options{
		Scheme: env.Scheme, Namespace: kubetest.PlatformNamespace, HealthAddress: address, AllowDuplicateNames: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	runCtx, stop := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- manager.Start(runCtx) }()
	defer func() {
		stop()
		if err := <-stopped; err != nil {
			t.Errorf("manager: %v", err)
		}
	}()

	for _, path := range []string{"/healthz", "/readyz"} {
		eventually(t, path+" to answer 200", func() bool {
			reply, err := http.Get("http://" + address + path)
			if err != nil {
				return false
			}
			defer func() { _ = reply.Body.Close() }()
			return reply.StatusCode == http.StatusOK
		})
	}
}

// TestManagerSQLGate checks that a controller told to serve Cloud SQL refuses to start, naming
// the kinds, on a cluster where CloudNativePG is not installed, and starts where it is.
func TestManagerSQLGate(t *testing.T) {
	options := func(env *kubetest.Env) controller.Options {
		return controller.Options{
			Scheme: env.Scheme, Namespace: kubetest.PlatformNamespace, AllowDuplicateNames: true, SQL: kubetest.SQLConfig(),
			SelfImage: kubetest.PlatformImage,
		}
	}
	t.Run("kinds missing", func(t *testing.T) {
		env := kubetest.Start(t)
		_, err := controller.NewManager(env.Config, options(env))
		if err == nil {
			t.Fatal("the manager started without the kinds of CloudNativePG")
		}
		for _, kind := range []string{"Cluster", "Database", "Backup", "ScheduledBackup"} {
			if !strings.Contains(err.Error(), "postgresql.cnpg.io/v1 "+kind) {
				t.Errorf("the error does not name %s: %v", kind, err)
			}
		}
	})
	t.Run("kinds served", func(t *testing.T) {
		env := kubetest.Start(t, kubetest.WithSQLBackend())
		if _, err := controller.NewManager(env.Config, options(env)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("backup store without the plugin", func(t *testing.T) {
		env := kubetest.Start(t, kubetest.WithSQLBackend())
		withStore := options(env)
		withStore.SQL = kubetest.SQLBackupConfig()
		_, err := controller.NewManager(env.Config, withStore)
		if err == nil || !strings.Contains(err.Error(), "barmancloud.cnpg.io/v1 ObjectStore") {
			t.Fatalf("the manager started without the kind of the Barman Cloud plugin, or did not name it: %v", err)
		}
	})
	t.Run("backup store with the plugin", func(t *testing.T) {
		env := kubetest.Start(t, kubetest.WithSQLBackend(), kubetest.WithBackupPlugin())
		withStore := options(env)
		withStore.SQL = kubetest.SQLBackupConfig()
		if _, err := controller.NewManager(env.Config, withStore); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("image of the front ends missing", func(t *testing.T) {
		env := kubetest.Start(t, kubetest.WithSQLBackend())
		withoutImage := options(env)
		withoutImage.SelfImage = ""
		if _, err := controller.NewManager(env.Config, withoutImage); err == nil {
			t.Fatal("the manager started without the image of the front ends")
		}
	})
	t.Run("backend off", func(t *testing.T) {
		env := kubetest.Start(t)
		disabled := options(env)
		disabled.SQL.Enabled = false
		if _, err := controller.NewManager(env.Config, disabled); err != nil {
			t.Fatalf("a manager that serves no SQL looked for its kinds: %v", err)
		}
	})
}
