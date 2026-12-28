package sqlproxy_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/sqlproxy"
)

const loopback = "127.0.0.1:0"

// echoServer answers every byte it reads with the same byte upcased, and counts the connections
// it accepted.
func echoServer(t *testing.T) (address string, accepted *atomic.Int64) {
	t.Helper()
	server, err := net.Listen("tcp", loopback)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	accepted = &atomic.Int64{}
	go func() {
		for {
			conn, err := server.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func() {
				defer func() { _ = conn.Close() }()
				buffer, _ := io.ReadAll(conn)
				for i := range buffer {
					if buffer[i] >= 'a' && buffer[i] <= 'z' {
						buffer[i] -= 'a' - 'A'
					}
				}
				_, _ = conn.Write(buffer)
			}()
		}
	}()
	return server.Addr().String(), accepted
}

// awaitAccepted waits until the target has accepted the given number of connections, which
// tells that the proxy has accepted the client's and dialed it.
func awaitAccepted(t *testing.T, accepted *atomic.Int64, want int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for accepted.Load() < want {
		if time.Now().After(deadline) {
			t.Fatalf("the target accepted %d connections, want %d", accepted.Load(), want)
		}
		time.Sleep(time.Millisecond)
	}
}

// start runs a proxy until the test ends, and returns it.
func start(t *testing.T, config sqlproxy.Config) *sqlproxy.Proxy {
	t.Helper()
	proxy, err := sqlproxy.Listen(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = proxy.Serve(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return proxy
}

func TestForwardsWithHalfClose(t *testing.T) {
	t.Parallel()
	target, _ := echoServer(t)
	proxy := start(t, sqlproxy.Config{Listeners: []sqlproxy.Listener{{Address: loopback}}, Target: target})

	conn, err := net.Dial("tcp", proxy.ListenerAddr(0).String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte("hello, database")); err != nil {
		t.Fatal(err)
	}
	// The server answers only once the client stopped sending: the answer can come back only if
	// the end of the stream crosses the proxy while the way back stays open.
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	answer, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	if string(answer) != "HELLO, DATABASE" {
		t.Errorf("answer = %q", answer)
	}
}

func TestSourceFilter(t *testing.T) {
	t.Parallel()
	target, accepted := echoServer(t)
	other := netip.MustParsePrefix("192.0.2.0/24")
	proxy := start(t, sqlproxy.Config{
		Listeners: []sqlproxy.Listener{
			{Address: loopback, Allowed: []netip.Prefix{other}},
			{Address: loopback, Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}},
			{Address: loopback, Restricted: true},
		},
		Target: target,
	})

	t.Run("a source outside the list is closed and the target is never dialed", func(t *testing.T) {
		conn, err := net.Dial("tcp", proxy.ListenerAddr(0).String())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadAll(conn); err != nil {
			t.Errorf("the connection was not closed cleanly: %v", err)
		}
		if got := accepted.Load(); got != 0 {
			t.Errorf("the target accepted %d connections from a refused source", got)
		}
	})

	t.Run("a source in the list is forwarded", func(t *testing.T) {
		conn, err := net.Dial("tcp", proxy.ListenerAddr(1).String())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.Write([]byte("ok")); err != nil {
			t.Fatal(err)
		}
		_ = conn.(*net.TCPConn).CloseWrite()
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		answer, err := io.ReadAll(conn)
		if err != nil || string(answer) != "OK" {
			t.Errorf("answer = %q, err = %v", answer, err)
		}
	})

	t.Run("a restricted listener that allows nothing closes every source", func(t *testing.T) {
		before := accepted.Load()
		conn, err := net.Dial("tcp", proxy.ListenerAddr(2).String())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadAll(conn); err != nil {
			t.Errorf("the connection was not closed cleanly: %v", err)
		}
		if got := accepted.Load(); got != before {
			t.Errorf("the target accepted %d connections from a listener that allows no source", got-before)
		}
	})
}

func TestTargetDown(t *testing.T) {
	t.Parallel()
	// A port nothing listens on: bound, then released.
	holder, err := net.Listen("tcp", loopback)
	if err != nil {
		t.Fatal(err)
	}
	target := holder.Addr().String()
	_ = holder.Close()
	proxy := start(t, sqlproxy.Config{
		Listeners: []sqlproxy.Listener{{Address: loopback}}, Target: target, Health: loopback, DialTimeout: time.Second,
	})

	response, err := http.Get("http://" + proxy.HealthAddr().String() + "/readyz") //nolint:noctx // The test server is local and the request bounded by the test.
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("readiness with the target down = %d", response.StatusCode)
	}

	conn, err := net.Dial("tcp", proxy.ListenerAddr(0).String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(conn); err != nil {
		t.Errorf("a connection to a missing target must be closed, not left hanging: %v", err)
	}
}

func TestReadinessFollowsTheTarget(t *testing.T) {
	t.Parallel()
	target, _ := echoServer(t)
	proxy := start(t, sqlproxy.Config{Listeners: []sqlproxy.Listener{{Address: loopback}}, Target: target, Health: loopback})
	response, err := http.Get("http://" + proxy.HealthAddr().String() + "/readyz") //nolint:noctx // See above.
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Errorf("readiness with the target up = %d", response.StatusCode)
	}
}

func TestShutdownDrainsOpenConnections(t *testing.T) {
	t.Parallel()
	target, accepted := echoServer(t)
	proxy, err := sqlproxy.Listen(sqlproxy.Config{
		Listeners: []sqlproxy.Listener{{Address: loopback}}, Target: target, DrainTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = proxy.Serve(ctx)
	}()

	conn, err := net.Dial("tcp", proxy.ListenerAddr(0).String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	// The connection is open, accepted by the proxy and carrying data before it is told to stop.
	if _, err := conn.Write([]byte("before")); err != nil {
		t.Fatal(err)
	}
	awaitAccepted(t, accepted, 1)
	cancel()
	select {
	case <-served:
		t.Fatal("the proxy stopped while a connection was open")
	case <-time.After(200 * time.Millisecond):
	}
	if _, err := net.DialTimeout("tcp", proxy.ListenerAddr(0).String(), time.Second); err == nil {
		t.Error("a stopping proxy accepts new connections")
	}

	_, _ = conn.Write([]byte(" after"))
	_ = conn.(*net.TCPConn).CloseWrite()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	answer, err := io.ReadAll(conn)
	if err != nil || string(answer) != "BEFORE AFTER" {
		t.Errorf("answer = %q, err = %v", answer, err)
	}
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("the proxy did not stop once its connections ended")
	}
}

func TestShutdownClosesWhatOutlastsTheDrain(t *testing.T) {
	t.Parallel()
	target, accepted := echoServer(t)
	proxy, err := sqlproxy.Listen(sqlproxy.Config{
		Listeners: []sqlproxy.Listener{{Address: loopback}}, Target: target, DrainTimeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = proxy.Serve(ctx)
	}()
	conn, err := net.Dial("tcp", proxy.ListenerAddr(0).String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	awaitAccepted(t, accepted, 1)
	cancel()
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("a connection that never ends held the proxy past its drain timeout")
	}
}

func TestParseListener(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		value   string
		address string
		iface   string
		allowed []string
		// restricted tells that the listener names the sources it allows, even when none.
		restricted bool
		wantErr    bool
	}{
		"address only":            {value: "10.0.0.2:5432", address: "10.0.0.2:5432"},
		"ranges":                  {value: "0.0.0.0:5432=192.0.2.0/24,198.51.100.7", address: "0.0.0.0:5432", allowed: []string{"192.0.2.0/24", "198.51.100.7/32"}, restricted: true},
		"host bits unset":         {value: "0.0.0.0:5432=192.0.2.9/24", address: "0.0.0.0:5432", allowed: []string{"192.0.2.0/24"}, restricted: true},
		"interface":               {value: "10.0.0.2:5432@net1", address: "10.0.0.2:5432", iface: "net1"},
		"interface and ranges":    {value: "10.0.0.2:5432@ext0=192.0.2.0/24", address: "10.0.0.2:5432", iface: "ext0", allowed: []string{"192.0.2.0/24"}, restricted: true},
		"interface and no source": {value: "10.0.0.2:5432@ext0=", address: "10.0.0.2:5432", iface: "ext0", restricted: true},
		"no interface name":       {value: "10.0.0.2:5432@", wantErr: true},
		"no address":              {value: "=192.0.2.0/24", wantErr: true},
		"bad source":              {value: "0.0.0.0:5432=nowhere", wantErr: true},
		"empty source":            {value: "0.0.0.0:5432=", address: "0.0.0.0:5432", restricted: true},
		"empty entry":             {value: "0.0.0.0:5432=192.0.2.0/24,", wantErr: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			listener, err := sqlproxy.ParseListener(tc.value)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error: %v", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			var allowed []string
			for _, prefix := range listener.Allowed {
				allowed = append(allowed, prefix.String())
			}
			if listener.Address != tc.address || listener.Interface != tc.iface || !slices.Equal(allowed, tc.allowed) || listener.Restricted != tc.restricted {
				t.Errorf("listener = %+v", listener)
			}
		})
	}
}

func TestListenRefusesIncompleteConfigurations(t *testing.T) {
	t.Parallel()
	for name, config := range map[string]sqlproxy.Config{
		"no listener":    {Target: "127.0.0.1:5432"},
		"target no port": {Listeners: []sqlproxy.Listener{{Address: loopback}}, Target: "db"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := sqlproxy.Listen(config); err == nil {
				t.Error("an incomplete configuration was accepted")
			}
		})
	}
}
