package sqlroutes

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// recorder is a Network that notes what it is asked, and fails the call that is named.
type recorder struct {
	calls  []string
	failOn string
}

func (r *recorder) note(call string) error {
	r.calls = append(r.calls, call)
	if strings.HasPrefix(call, r.failOn) && r.failOn != "" {
		return errors.New("refused")
	}
	return nil
}

func (r *recorder) SetUp(iface string) error { return r.note("up " + iface) }
func (r *recorder) AddAddress(iface string, address netip.Prefix) error {
	return r.note(fmt.Sprintf("address %s %s", iface, address))
}

func (r *recorder) AddRoute(route Route) error {
	return r.note(fmt.Sprintf("route table %d dev %s %s via %s", route.Table, route.Interface, route.Destination, route.Gateway))
}

func (r *recorder) AddRule(source netip.Addr, table, priority int) error {
	return r.note(fmt.Sprintf("rule from %s table %d priority %d", source, table, priority))
}

func (r *recorder) Announce(iface string, address netip.Addr) error {
	return r.note(fmt.Sprintf("announce %s %s", iface, address))
}

func examplePlan() Plan {
	return Plan{Interface: "ext0", Address: netip.MustParsePrefix("203.0.113.20/24"), Gateway: netip.MustParseAddr("203.0.113.1")}
}

func TestApplySetsUpTheAddressTheRoutesAndTheRuleThenAnnounces(t *testing.T) {
	network := &recorder{}
	if err := Apply(network, examplePlan()); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"up ext0",
		"address ext0 203.0.113.20/24",
		// The network of the address is reached directly, whatever the client's address is in it.
		"route table 100 dev ext0 203.0.113.0/24 via invalid IP",
		"route table 100 dev ext0 0.0.0.0/0 via 203.0.113.1",
		"rule from 203.0.113.20 table 100 priority 100",
		"announce ext0 203.0.113.20",
	}
	if !slices.Equal(network.calls, want) {
		t.Errorf("calls = %q, want %q", network.calls, want)
	}
}

func TestApplyStopsAtTheFirstRefusalAndSaysWhatItWasDoing(t *testing.T) {
	for _, step := range []string{"up", "address", "route", "rule", "announce"} {
		t.Run(step, func(t *testing.T) {
			network := &recorder{failOn: step}
			err := Apply(network, examplePlan())
			if err == nil || !strings.Contains(err.Error(), "refused") {
				t.Fatalf("err = %v", err)
			}
			if last := network.calls[len(network.calls)-1]; !strings.HasPrefix(last, step) {
				t.Errorf("went on after the refusal of %q: %q", step, network.calls)
			}
		})
	}
}

func TestPlanValidation(t *testing.T) {
	tests := map[string]struct {
		mutate func(*Plan)
		want   string
	}{
		"no interface":         {func(p *Plan) { p.Interface = "" }, "no interface"},
		"no prefix length":     {func(p *Plan) { p.Address = netip.Prefix{} }, "IPv4 address with a prefix length"},
		"IPv6":                 {func(p *Plan) { p.Address = netip.MustParsePrefix("2001:db8::20/64") }, "IPv4 address"},
		"no gateway":           {func(p *Plan) { p.Gateway = netip.Addr{} }, "gateway"},
		"gateway elsewhere":    {func(p *Plan) { p.Gateway = netip.MustParseAddr("198.51.100.1") }, "not in the network 203.0.113.0/24"},
		"the reservation fits": {func(*Plan) {}, ""},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			plan := examplePlan()
			test.mutate(&plan)
			network := &recorder{}
			err := Apply(network, plan)
			if test.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("err = %v, want one saying %q", err, test.want)
			}
			if len(network.calls) != 0 {
				t.Errorf("a plan that is refused changed the network: %q", network.calls)
			}
		})
	}
}

func TestGratuitousARPAnnouncesTheAddressAsSenderAndTarget(t *testing.T) {
	hardware := net.HardwareAddr{0x02, 0x00, 0x00, 0xaa, 0xbb, 0xcc}
	frame := gratuitousARP(hardware, netip.MustParseAddr("203.0.113.20"))
	want := []byte{
		0xff, 0xff, 0xff, 0xff, 0xff, 0xff, // to everyone
		0x02, 0x00, 0x00, 0xaa, 0xbb, 0xcc, // from the pod
		0x08, 0x06, // ARP
		0x00, 0x01, 0x08, 0x00, 0x06, 0x04, 0x00, 0x01, // Ethernet, IPv4, request
		0x02, 0x00, 0x00, 0xaa, 0xbb, 0xcc, 203, 0, 113, 20, // sender
		0, 0, 0, 0, 0, 0, 203, 0, 113, 20, // target
	}
	if !bytes.Equal(frame, want) {
		t.Errorf("frame = % x\nwant    % x", frame, want)
	}
}
