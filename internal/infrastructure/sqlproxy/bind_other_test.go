//go:build !linux

package sqlproxy_test

import (
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/sqlproxy"
)

func TestListenRefusesAnInterfaceWhereItCannotBeBoundTo(t *testing.T) {
	t.Parallel()
	target, _ := echoServer(t)
	_, err := sqlproxy.Listen(sqlproxy.Config{Listeners: []sqlproxy.Listener{{Address: loopback, Interface: "lo0"}}, Target: target})
	if err == nil {
		t.Fatal("a listener that cannot be bound to its interface started, open on every interface")
	}
}
