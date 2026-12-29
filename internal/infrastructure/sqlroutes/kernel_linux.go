//go:build linux

package sqlroutes

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"

	"github.com/vishvananda/netlink"
)

// Kernel applies a plan to the network namespace the process runs in, through netlink.
type Kernel struct{}

var _ Network = Kernel{}

func ipNet(prefix netip.Prefix) *net.IPNet {
	return &net.IPNet{IP: prefix.Addr().AsSlice(), Mask: net.CIDRMask(prefix.Bits(), prefix.Addr().BitLen())}
}

// SetUp brings an interface up.
func (Kernel) SetUp(iface string) error {
	link, err := netlink.LinkByName(iface)
	if err != nil {
		return err
	}
	return netlink.LinkSetUp(link)
}

// AddAddress gives an interface an address, replacing it when it has it already.
func (Kernel) AddAddress(iface string, address netip.Prefix) error {
	link, err := netlink.LinkByName(iface)
	if err != nil {
		return err
	}
	return netlink.AddrReplace(link, &netlink.Addr{IPNet: ipNet(address)})
}

// AddRoute sets a route of a table, replacing it when it is there.
func (Kernel) AddRoute(route Route) error {
	link, err := netlink.LinkByName(route.Interface)
	if err != nil {
		return err
	}
	kernelRoute := &netlink.Route{LinkIndex: link.Attrs().Index, Table: route.Table, Scope: netlink.SCOPE_LINK}
	if route.Destination.Bits() > 0 {
		kernelRoute.Dst = ipNet(route.Destination)
	}
	if route.Gateway.IsValid() {
		kernelRoute.Gw, kernelRoute.Scope = route.Gateway.AsSlice(), netlink.SCOPE_UNIVERSE
	}
	return netlink.RouteReplace(kernelRoute)
}

// AddRule sends what comes from a source through a table. A rule that is in place already is
// left alone: the init container may run again in the namespace of a pod it has set up.
func (Kernel) AddRule(source netip.Addr, table, priority int) error {
	rule := netlink.NewRule()
	rule.Src = ipNet(netip.PrefixFrom(source, source.BitLen()))
	rule.Table, rule.Priority = table, priority
	if err := netlink.RuleAdd(rule); err != nil && !errors.Is(err, syscall.EEXIST) {
		return err
	}
	return nil
}

// Announce broadcasts a gratuitous ARP for an address on an interface.
func (Kernel) Announce(iface string, address netip.Addr) error {
	link, err := net.InterfaceByName(iface)
	if err != nil {
		return err
	}
	if err := sendFrame(link, gratuitousARP(link.HardwareAddr, address)); err != nil {
		return fmt.Errorf("send the frame: %w", err)
	}
	return nil
}

// sendFrame writes a raw Ethernet frame to an interface, which takes a packet socket and so
// CAP_NET_RAW.
func sendFrame(link *net.Interface, frame []byte) error {
	protocol := htons(etherTypeARP)
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(protocol))
	if err != nil {
		return err
	}
	defer func() { _ = syscall.Close(fd) }()
	destination := &syscall.SockaddrLinklayer{Protocol: protocol, Ifindex: link.Index, Halen: 6}
	copy(destination.Addr[:], frame[0:6])
	return syscall.Sendto(fd, frame, 0, destination)
}

// htons converts a protocol number to the byte order of a packet socket's address.
func htons(value uint16) uint16 {
	var bytes [2]byte
	binary.BigEndian.PutUint16(bytes[:], value)
	return binary.NativeEndian.Uint16(bytes[:])
}
