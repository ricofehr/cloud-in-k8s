// Package servicenetworking holds the rules of private services access: the connection of a
// network to a service producer, and the blocks producers take from its reserved ranges.
package servicenetworking

import (
	"encoding/binary"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

const (
	// ServiceName is the only service producer: the one Cloud SQL and other managed services use.
	ServiceName = "servicenetworking.googleapis.com"
	// PeeringName is the name of the peering a connection shows on its network.
	PeeringName = "servicenetworking-googleapis-com"

	// producerIDLength is how many characters of the connection's UID name its producer project.
	producerIDLength = 12
	// endpointBits is the size of the link each peering takes from the endpoint block.
	endpointBits = 30
)

// Connection is the connection of a network to the service producer.
type Connection struct {
	compute.Meta
	// Network is the name of the connected network; the connection bears the same name.
	Network string
	// ReservedRanges are the names of the network's global addresses producers take blocks from.
	ReservedRanges []string
}

// ProducerNetwork is the link-free name of the network on the producer side, in a synthetic
// project of its own as Google's tenant projects are: no API serves it.
func (c Connection) ProducerNetwork() string {
	uid := strings.ReplaceAll(c.UID, "-", "")
	if len(uid) > producerIDLength {
		uid = uid[:producerIDLength]
	}
	return "projects/sn-" + uid + "-tp/global/networks/servicenetworking"
}

// CheckService refuses a producer service other than the one served.
func CheckService(service string) error {
	if service != ServiceName {
		return apierror.New(apierror.NotFound, "service %q is not a service producer of this platform", service)
	}
	return nil
}

// NetworkName is a network as Service Networking names it: by project number.
type NetworkName struct {
	ProjectNumber int64
	Network       string
}

// ParseNetwork reads "projects/<number>/global/networks/<name>".
func ParseNetwork(raw string) (NetworkName, error) {
	invalid := apierror.New(apierror.InvalidArgument,
		"network %q must be written projects/<project number>/global/networks/<name>", raw)
	segments := strings.Split(raw, "/")
	if len(segments) != 5 || segments[0] != "projects" || segments[2] != compute.ScopeGlobal || segments[3] != string(compute.Networks) {
		return NetworkName{}, invalid
	}
	number, err := strconv.ParseInt(segments[1], 10, 64)
	if err != nil || number <= 0 || !compute.ValidName(segments[4]) {
		return NetworkName{}, invalid
	}
	return NetworkName{ProjectNumber: number, Network: segments[4]}, nil
}

// String writes the network back the way Service Networking names it.
func (n NetworkName) String() string {
	return "projects/" + strconv.FormatInt(n.ProjectNumber, 10) + "/global/networks/" + n.Network
}

// CheckRanges refuses a list of reserved ranges that is empty or names one twice.
func CheckRanges(ranges []string) error {
	if len(ranges) == 0 {
		return apierror.New(apierror.InvalidArgument, "reservedPeeringRanges must name at least one global address")
	}
	for i, name := range ranges {
		if slices.Contains(ranges[:i], name) {
			return apierror.New(apierror.InvalidArgument, "reservedPeeringRanges names %q twice", name)
		}
	}
	return nil
}

// CheckCreateAgain decides a creation for a network that already has a connection: the same
// ranges are a success that changes nothing, others are refused as Google refuses them.
func CheckCreateAgain(existing Connection, ranges []string) error {
	if sameSet(existing.ReservedRanges, ranges) {
		return nil
	}
	return &Failure{Code: failureModifyRanges}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, name := range a {
		if !slices.Contains(b, name) {
			return false
		}
	}
	return true
}

// CheckRangeChange decides a change of the reserved ranges. Adding a range is free; removing one
// needs force, and is refused while a producer block lies in it. usedRanges names the ranges
// holding a block.
func CheckRangeChange(existing Connection, ranges []string, force bool, usedRanges []string) error {
	for _, name := range existing.ReservedRanges {
		if slices.Contains(ranges, name) {
			continue
		}
		if !force {
			return &Failure{Code: failureNeedsForce, Range: name}
		}
		if slices.Contains(usedRanges, name) {
			return &Failure{Code: failureRangeUsed, Range: name}
		}
	}
	return nil
}

// CheckDelete refuses to delete a connection while producers hold blocks of it.
func CheckDelete(producerSubnetworks []string) error {
	if len(producerSubnetworks) > 0 {
		return &Failure{Code: failureInUse}
	}
	return nil
}

// Endpoints returns the two addresses of the peering link of an endpoint index: the tenant side
// first, then the producer side, both written with the link's prefix length. ok is false when
// the block has no link of that index.
func Endpoints(block netip.Prefix, index int) (tenant, producer netip.Prefix, ok bool) {
	links := 1 << (endpointBits - block.Bits())
	if index < 0 || index >= links {
		return netip.Prefix{}, netip.Prefix{}, false
	}
	base := binary.BigEndian.Uint32(block.Masked().Addr().AsSlice())
	base += uint32(index) << (32 - endpointBits) //nolint:gosec // index is below the number of links, at most 2^22.
	at := func(offset uint32) netip.Prefix {
		var raw [4]byte
		binary.BigEndian.PutUint32(raw[:], base+offset)
		return netip.PrefixFrom(netip.AddrFrom4(raw), endpointBits)
	}
	return at(1), at(2), true
}

// metadataAddress is the address of the metadata server of Google Cloud instances. No link may
// hold it, or the network of that connection would send it to the producer.
var metadataAddress = netip.AddrFrom4([4]byte{169, 254, 169, 254})

// FreeEndpointIndex returns the lowest index no connection holds, skipping the link that holds
// the metadata server's address.
func FreeEndpointIndex(block netip.Prefix, held []int) (int, error) {
	links := 1 << (endpointBits - block.Bits())
	for index := range links {
		tenant, _, _ := Endpoints(block, index)
		if !slices.Contains(held, index) && !tenant.Masked().Contains(metadataAddress) {
			return index, nil
		}
	}
	return 0, apierror.New(apierror.ResourceExhausted, "the installation has no free peering link left in %s", block)
}
