package sqlproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultDialTimeout bounds how long a connection waits for the target to accept it.
	DefaultDialTimeout = 5 * time.Second
	// DefaultDrainTimeout is how long open connections may go on after the proxy was told to stop.
	DefaultDrainTimeout = 25 * time.Second

	readinessPath     = "/readyz"
	readinessTimeout  = 2 * time.Second
	readHeaderTimeout = 5 * time.Second
	healthStopTimeout = time.Second
)

// Listener is an address the proxy accepts connections on.
type Listener struct {
	Address string
	// Interface, when set, binds the listener to the network interface of that name: it accepts
	// the connections that arrive through it and no other, whatever address they were sent to.
	// Without it a connection to the address is accepted from any interface of the host, which a
	// host with several networks routes it from.
	Interface string
	// Allowed lists the source ranges that may connect. Every source may when it is empty and the
	// listener is not Restricted.
	Allowed []netip.Prefix
	// Restricted makes the listener refuse every source Allowed does not list, none at all when it
	// lists none: a listener of an instance with no authorized network is closed, not open.
	Restricted bool
}

// ParseListener reads "<address>[@<interface>][=[<cidr>[,<cidr>...]]]". A source written without
// a prefix length is a single address. Nothing after the "=" is a listener that refuses every
// source.
func ParseListener(value string) (Listener, error) {
	target, sources, restricted := strings.Cut(value, "=")
	address, iface, bound := strings.Cut(target, "@")
	switch {
	case address == "":
		return Listener{}, fmt.Errorf("listener %q names no address", value)
	case bound && iface == "":
		return Listener{}, fmt.Errorf("listener %q names no interface after the @", value)
	}
	listener := Listener{Address: address, Interface: iface, Restricted: restricted}
	if !restricted || sources == "" {
		return listener, nil
	}
	for _, source := range strings.Split(sources, ",") {
		prefix, err := parseSource(source)
		if err != nil {
			return Listener{}, fmt.Errorf("listener %q: %w", value, err)
		}
		listener.Allowed = append(listener.Allowed, prefix)
	}
	return listener, nil
}

func parseSource(source string) (netip.Prefix, error) {
	if prefix, err := netip.ParsePrefix(source); err == nil {
		return prefix.Masked(), nil
	}
	address, err := netip.ParseAddr(source)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is neither an address nor a range", source)
	}
	return netip.PrefixFrom(address, address.BitLen()), nil
}

// Config says what a proxy listens on and forwards to.
type Config struct {
	Listeners []Listener
	// Target is the host:port every connection is forwarded to, resolved for each connection.
	Target string
	// Health is the address of the readiness endpoint; empty for none.
	Health string
	// DialTimeout and DrainTimeout default to DefaultDialTimeout and DefaultDrainTimeout.
	DialTimeout  time.Duration
	DrainTimeout time.Duration
	// Logger defaults to slog's default logger.
	Logger *slog.Logger
}

// Proxy forwards the connections its listeners accept to its target.
type Proxy struct {
	config    Config
	logger    *slog.Logger
	listeners []*boundListener
	health    net.Listener
	dialer    net.Dialer
	active    sync.WaitGroup

	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

type boundListener struct {
	net.Listener
	allowed []netip.Prefix
	// restricted says that only the allowed sources may connect, none when there are none.
	restricted bool
}

// Listen binds every listener of the configuration, and its health endpoint. Serve then runs
// the proxy.
func Listen(config Config) (*Proxy, error) {
	if len(config.Listeners) == 0 {
		return nil, errors.New("the proxy needs at least one listener")
	}
	if _, _, err := net.SplitHostPort(config.Target); err != nil {
		return nil, fmt.Errorf("target %q is not host:port: %w", config.Target, err)
	}
	if config.DialTimeout == 0 {
		config.DialTimeout = DefaultDialTimeout
	}
	if config.DrainTimeout == 0 {
		config.DrainTimeout = DefaultDrainTimeout
	}
	proxy := &Proxy{config: config, logger: config.Logger, conns: map[net.Conn]struct{}{}, dialer: net.Dialer{Timeout: config.DialTimeout}}
	if proxy.logger == nil {
		proxy.logger = slog.Default()
	}
	for _, listener := range config.Listeners {
		bound, err := (&net.ListenConfig{Control: bindToInterface(listener.Interface)}).Listen(context.Background(), "tcp", listener.Address)
		if err != nil {
			proxy.closeListeners()
			return nil, fmt.Errorf("listen on %s: %w", listener.Address, err)
		}
		proxy.listeners = append(proxy.listeners, &boundListener{Listener: bound, allowed: listener.Allowed, restricted: listener.Restricted || len(listener.Allowed) > 0})
	}
	if config.Health != "" {
		health, err := net.Listen("tcp", config.Health)
		if err != nil {
			proxy.closeListeners()
			return nil, fmt.Errorf("listen on %s: %w", config.Health, err)
		}
		proxy.health = health
	}
	return proxy, nil
}

// ListenerAddr returns the address the i-th listener is bound to.
func (p *Proxy) ListenerAddr(i int) net.Addr { return p.listeners[i].Addr() }

// HealthAddr returns the address of the readiness endpoint, nil when there is none.
func (p *Proxy) HealthAddr() net.Addr {
	if p.health == nil {
		return nil
	}
	return p.health.Addr()
}

func (p *Proxy) closeListeners() {
	for _, listener := range p.listeners {
		_ = listener.Close()
	}
	if p.health != nil {
		_ = p.health.Close()
	}
}

// Serve forwards connections until the context ends. It then stops accepting, lets the open
// connections go on for the drain timeout, closes what is left, and returns.
func (p *Proxy) Serve(ctx context.Context) error {
	var accepting sync.WaitGroup
	for _, listener := range p.listeners {
		accepting.Go(func() { p.accept(listener) })
	}
	var healthServer *http.Server
	if p.health != nil {
		healthServer = &http.Server{Handler: p.healthHandler(), ReadHeaderTimeout: readHeaderTimeout}
		accepting.Go(func() { _ = healthServer.Serve(p.health) })
	}
	<-ctx.Done()
	p.closeListeners()
	if healthServer != nil {
		stop, cancel := context.WithTimeout(context.Background(), healthStopTimeout)
		defer cancel()
		_ = healthServer.Shutdown(stop)
	}
	accepting.Wait()
	p.drain()
	return nil
}

func (p *Proxy) accept(listener *boundListener) {
	for {
		client, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			p.logger.Error("accept failed", "listener", listener.Addr().String(), "error", err)
			continue
		}
		p.active.Go(func() { p.forward(listener, client) })
	}
}

// drain waits for the open connections, up to the drain timeout, then closes them.
func (p *Proxy) drain() {
	finished := make(chan struct{})
	go func() {
		p.active.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(p.config.DrainTimeout):
		p.mu.Lock()
		for conn := range p.conns {
			_ = conn.Close()
		}
		p.mu.Unlock()
		<-finished
	}
}

func (p *Proxy) track(conn net.Conn, tracked bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if tracked {
		p.conns[conn] = struct{}{}
		return
	}
	delete(p.conns, conn)
}

// permitted tells whether a source may connect to a listener.
func (l *boundListener) permitted(source net.Addr) bool {
	if !l.restricted {
		return true
	}
	tcp, ok := source.(*net.TCPAddr)
	if !ok {
		return false
	}
	address, ok := netip.AddrFromSlice(tcp.IP)
	if !ok {
		return false
	}
	address = address.Unmap()
	for _, prefix := range l.allowed {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

// forward passes one connection to the target. A source the listener does not allow is closed
// before the target is dialed.
func (p *Proxy) forward(listener *boundListener, client net.Conn) {
	defer func() { _ = client.Close() }()
	if !listener.permitted(client.RemoteAddr()) {
		p.logger.Info("connection refused: source not allowed", "listener", listener.Addr().String(), "source", client.RemoteAddr().String())
		return
	}
	p.track(client, true)
	defer p.track(client, false)
	target, err := p.dialer.Dial("tcp", p.config.Target)
	if err != nil {
		p.logger.Warn("target unavailable", "target", p.config.Target, "error", err)
		return
	}
	defer func() { _ = target.Close() }()
	p.track(target, true)
	defer p.track(target, false)
	var copying sync.WaitGroup
	copying.Go(func() { pipe(target, client) })
	pipe(client, target)
	copying.Wait()
}

// pipe copies one direction of a connection, then passes the end of the stream on, so that a
// peer that only finished sending can still read the answer.
func pipe(to, from net.Conn) {
	_, err := io.Copy(to, from)
	if err != nil {
		// The connection broke: nothing more will pass either way.
		_ = to.Close()
		_ = from.Close()
		return
	}
	if half, ok := to.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
		return
	}
	_ = to.Close()
}

// healthHandler answers whether the target accepts TCP connections.
func (p *Proxy) healthHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(readinessPath, func(w http.ResponseWriter, r *http.Request) {
		dialer := net.Dialer{Timeout: readinessTimeout}
		conn, err := dialer.DialContext(r.Context(), "tcp", p.config.Target)
		if err != nil {
			http.Error(w, "the target does not accept connections", http.StatusServiceUnavailable)
			return
		}
		_ = conn.Close()
		w.WriteHeader(http.StatusOK)
	})
	return mux
}
