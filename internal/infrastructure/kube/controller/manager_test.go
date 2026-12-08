package controller_test

import (
	"context"
	"net"
	"net/http"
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
