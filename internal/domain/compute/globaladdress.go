package compute

import (
	"encoding/binary"
	"net/netip"
	"slices"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const (
	// AddressInternal is the type of a global address: a range of the network it names.
	AddressInternal = "INTERNAL"
	// PurposeVPCPeering is the only purpose of a global address: a range reserved for the
	// producers of private services access.
	PurposeVPCPeering = "VPC_PEERING"

	minGlobalAddressBits = 8
	maxGlobalAddressBits = 24
)

// rangePools are where a global address stated without an address takes its block, in order.
var rangePools = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12")}

// GlobalAddress is an internal range of a network, reserved for VPC peering: the producers of
// private services access take their blocks from it.
type GlobalAddress struct {
	Meta
	// Network is the name of the network the range belongs to.
	Network      string
	PrefixLength int
	// Requested is the first address the caller stated; invalid when it stated none.
	Requested netip.Addr
	// Range is the block held, invalid until the platform checked or picked it.
	Range  netip.Prefix
	Labels map[string]string
}

// Status tells where the global address is in its life.
func (a GlobalAddress) Status() string {
	if !a.Range.IsValid() {
		return AddressReserving
	}
	return AddressReserved
}

// Block returns the block the address asks for, when it states one.
func (a GlobalAddress) Block() (netip.Prefix, bool) {
	if !a.Requested.IsValid() {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(a.Requested, a.PrefixLength), true
}

// PrepareGlobalAddress validates a global address about to be reserved.
func PrepareGlobalAddress(address *GlobalAddress) error {
	if err := ValidateName(address.Name); err != nil {
		return err
	}
	if len(address.Description) > maxDescriptionLength {
		return apierror.New(apierror.InvalidArgument, "a description holds at most %d characters", maxDescriptionLength)
	}
	if err := ValidateLabels(address.Labels); err != nil {
		return err
	}
	if address.Network == "" {
		return apierror.New(apierror.InvalidArgument, "a global address with purpose %s must name a network", PurposeVPCPeering)
	}
	if address.PrefixLength < minGlobalAddressBits || address.PrefixLength > maxGlobalAddressBits {
		return apierror.New(apierror.InvalidArgument, "prefixLength must be between %d and %d", minGlobalAddressBits, maxGlobalAddressBits)
	}
	block, stated := address.Block()
	if !stated {
		return nil
	}
	if !address.Requested.Is4() {
		return apierror.New(apierror.InvalidArgument, "%s: only IPv4 ranges are supported", address.Requested)
	}
	if block.Masked() != block {
		return apierror.New(apierror.InvalidArgument, "%s has host bits set, did you mean %s", block, block.Masked())
	}
	for _, special := range specialRanges {
		if special.Overlaps(block) {
			return apierror.New(apierror.InvalidArgument, "%s overlaps the special-purpose range %s", block, special)
		}
	}
	return nil
}

// CheckGlobalRange refuses a block that collides with the cluster's own ranges, a subnetwork of
// the network, or another range of the network (other than the one named skip).
func (t Topology) CheckGlobalRange(candidate netip.Prefix, skip string, subnetworks []Subnetwork, ranges []GlobalAddress) error {
	if err := t.CheckRange(candidate, subnetworks); err != nil {
		return err
	}
	return checkAgainstRanges(candidate, skip, ranges)
}

// CheckSubnetworkRange refuses a subnetwork range that collides with the cluster's own ranges, a
// sibling subnetwork, or a range of the network reserved for VPC peering.
func (t Topology) CheckSubnetworkRange(candidate netip.Prefix, siblings []Subnetwork, ranges []GlobalAddress) error {
	if err := t.CheckRange(candidate, siblings); err != nil {
		return err
	}
	return checkAgainstRanges(candidate, "", ranges)
}

func checkAgainstRanges(candidate netip.Prefix, skip string, ranges []GlobalAddress) error {
	for _, other := range ranges {
		block, known := other.held()
		if other.Name == skip || !known || !block.Overlaps(candidate) {
			continue
		}
		return apierror.New(apierror.InvalidArgument,
			"range %s overlaps global address %q (%s) of the same network", candidate, other.Name, block)
	}
	return nil
}

// held returns the block a range holds, or the one it asks for while it holds none yet.
func (a GlobalAddress) held() (netip.Prefix, bool) {
	if a.Range.IsValid() {
		return a.Range, true
	}
	return a.Block()
}

// PickGlobalRange returns the first block of the given size, in 10.0.0.0/8 then 172.16.0.0/12,
// that collides with nothing CheckGlobalRange checks.
func (t Topology) PickGlobalRange(bits int, subnetworks []Subnetwork, ranges []GlobalAddress) (netip.Prefix, error) {
	taken := append([]netip.Prefix{}, t.ReservedRanges...)
	for _, subnetwork := range subnetworks {
		taken = append(taken, subnetwork.Range)
	}
	for _, other := range ranges {
		if block, known := other.held(); known {
			taken = append(taken, block)
		}
	}
	for _, pool := range rangePools {
		if block, found := FirstFreeBlock(pool, bits, taken); found {
			return block, nil
		}
	}
	return netip.Prefix{}, apierror.New(apierror.ResourceExhausted, "the network has no free /%d block for a global address", bits)
}

// FirstFreeBlock returns the first block of the given size inside pool that overlaps none of
// taken.
func FirstFreeBlock(pool netip.Prefix, bits int, taken []netip.Prefix) (netip.Prefix, bool) {
	if bits < pool.Bits() || bits > 32 {
		return netip.Prefix{}, false
	}
	step := uint64(1) << (32 - bits)
	first, last := blockStart(pool), blockEnd(pool)
	for start := first; start+step <= last; start += step {
		candidate := netip.PrefixFrom(addressAt(pool, uint32(start-first)), bits) //nolint:gosec // An offset inside an IPv4 pool fits 32 bits.
		blocker := slices.IndexFunc(taken, candidate.Overlaps)
		if blocker < 0 {
			return candidate, true
		}
		// Jump past the blocker: the next candidate starts at the first aligned address after it.
		start = first + alignUp(blockEnd(taken[blocker])-first, step) - step
	}
	return netip.Prefix{}, false
}

func blockStart(prefix netip.Prefix) uint64 {
	raw := prefix.Masked().Addr().As4()
	return uint64(binary.BigEndian.Uint32(raw[:]))
}

func blockEnd(prefix netip.Prefix) uint64 { return blockStart(prefix) + uint64(rangeSize(prefix)) }

func alignUp(value, step uint64) uint64 { return (value + step - 1) / step * step }

// CheckGlobalAddressQuota refuses one more global address when a project holds its quota of them.
func CheckGlobalAddressQuota(quotas Quotas, held []GlobalAddress) error {
	return CheckQuota("global internal addresses", len(held), quotas.GlobalInternalAddresses)
}
