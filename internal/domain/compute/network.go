package compute

import (
	"encoding/binary"
	"errors"
	"net/netip"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const (
	// RoutingModeRegional is the only routing mode the platform implements.
	RoutingModeRegional = "REGIONAL"
	// DefaultMTU is the MTU of a network created without one.
	DefaultMTU = 1460
	minMTU     = 1300
	maxMTU     = 8896

	minSubnetBits = 8
	maxSubnetBits = 29
)

// Network is a VPC network.
type Network struct {
	Meta
	AutoCreateSubnetworks bool
	RoutingMode           string
	MTU                   int
	// GatewaySubnetwork is the object key ("<region>.<name>") of the subnetwork hosting the
	// gateway the network's Cloud NAT and external addresses go through, while it has one.
	GatewaySubnetwork string
}

// Normalize applies the defaults of a new network and validates it.
func (n *Network) Normalize() error {
	if err := ValidateName(n.Name); err != nil {
		return err
	}
	if n.RoutingMode == "" {
		n.RoutingMode = RoutingModeRegional
	}
	if n.RoutingMode != RoutingModeRegional {
		return apierror.New(apierror.Unimplemented, "routing mode %s is not supported by this platform", n.RoutingMode)
	}
	if n.MTU == 0 {
		n.MTU = DefaultMTU
	}
	if n.MTU < minMTU || n.MTU > maxMTU {
		return apierror.New(apierror.InvalidArgument, "mtu must be between %d and %d", minMTU, maxMTU)
	}
	return nil
}

// Subnetwork is a regional range of a network.
type Subnetwork struct {
	Meta
	Region  string
	Network string
	Range   netip.Prefix
	// Automatic marks a subnetwork an auto mode network created for itself.
	Automatic bool
	// AddressesInUse counts the addresses workloads hold in the range.
	AddressesInUse int
}

// ParseRange reads the range of a subnetwork: an IPv4 block between /8 and /29, written at its
// network address.
func ParseRange(raw string) (netip.Prefix, error) {
	prefix, err := netip.ParsePrefix(raw)
	if err != nil {
		return netip.Prefix{}, apierror.New(apierror.InvalidArgument, "%q is not a valid CIDR range", raw)
	}
	if !prefix.Addr().Is4() {
		return netip.Prefix{}, apierror.New(apierror.InvalidArgument, "%s: only IPv4 ranges are supported", raw)
	}
	if prefix != prefix.Masked() {
		return netip.Prefix{}, apierror.New(apierror.InvalidArgument,
			"%s has host bits set, did you mean %s", raw, prefix.Masked())
	}
	if err := checkSubnetSize(prefix); err != nil {
		return netip.Prefix{}, apierror.New(apierror.InvalidArgument, "%s: %s", raw, err)
	}
	for _, special := range specialRanges {
		if special.Overlaps(prefix) {
			return netip.Prefix{}, apierror.New(apierror.InvalidArgument, "%s overlaps the special-purpose range %s", raw, special)
		}
	}
	return prefix, nil
}

// specialRanges are the IPv4 blocks with a meaning of their own, which no subnetwork may use.
var specialRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("224.0.0.0/4"), netip.MustParsePrefix("240.0.0.0/4"),
}

func checkSubnetSize(prefix netip.Prefix) error {
	if prefix.Bits() < minSubnetBits || prefix.Bits() > maxSubnetBits {
		return errors.New("a subnetwork range must be between /8 and /29")
	}
	return nil
}

// CheckRange refuses a subnetwork range that collides with the cluster's own ranges or with a
// sibling subnetwork of the same network.
func (t Topology) CheckRange(candidate netip.Prefix, siblings []Subnetwork) error {
	if reserved, overlaps := t.reservedOverlap(candidate); overlaps {
		return apierror.New(apierror.InvalidArgument, "range %s overlaps %s, which this installation reserves", candidate, reserved)
	}
	for _, sibling := range siblings {
		if sibling.Range.Overlaps(candidate) {
			return apierror.New(apierror.InvalidArgument,
				"range %s overlaps subnetwork %q (%s) of the same network", candidate, sibling.Name, sibling.Range)
		}
	}
	return nil
}

func addressAt(prefix netip.Prefix, offset uint32) netip.Addr {
	base := binary.BigEndian.Uint32(prefix.Addr().AsSlice())
	var raw [4]byte
	binary.BigEndian.PutUint32(raw[:], base+offset)
	return netip.AddrFrom4(raw)
}

func rangeSize(prefix netip.Prefix) uint32 { return 1 << (32 - prefix.Bits()) }

// GatewayAddress is the address of a subnetwork's gateway: the first of its range.
func GatewayAddress(prefix netip.Prefix) netip.Addr { return addressAt(prefix, 1) }

// NATAddress is the address the platform keeps in each subnetwork for a NAT gateway: the
// second-to-last of its range.
func NATAddress(prefix netip.Prefix) netip.Addr { return addressAt(prefix, rangeSize(prefix)-2) }

// ReservedAddresses are the addresses of a range workloads never get: the gateway and the last two.
func ReservedAddresses(prefix netip.Prefix) []netip.Addr {
	return []netip.Addr{GatewayAddress(prefix), NATAddress(prefix), addressAt(prefix, rangeSize(prefix)-1)}
}
