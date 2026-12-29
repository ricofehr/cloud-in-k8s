//go:build linux

package sqlproxy_test

import (
	"io"
	"net"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/sqlproxy"
)

func TestListenBindsToItsInterface(t *testing.T) {
	t.Parallel()
	target, _ := echoServer(t)
	proxy := start(t, sqlproxy.Config{Listeners: []sqlproxy.Listener{{Address: loopback, Interface: "lo"}}, Target: target})

	conn, err := net.Dial("tcp", proxy.ListenerAddr(0).String())
	if err != nil {
		t.Fatalf("a client that arrives through the interface: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if answer, err := io.ReadAll(conn); err != nil || string(answer) != "PING" {
		t.Errorf("answer = %q, %v", answer, err)
	}
}

func TestListenRefusesAnInterfaceThatIsNotThere(t *testing.T) {
	t.Parallel()
	target, _ := echoServer(t)
	_, err := sqlproxy.Listen(sqlproxy.Config{Listeners: []sqlproxy.Listener{{Address: loopback, Interface: "no-such-if0"}}, Target: target})
	if err == nil {
		t.Fatal("a listener that cannot be bound to its interface started, open on every interface")
	}
}
