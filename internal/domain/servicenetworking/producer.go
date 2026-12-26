package servicenetworking

import (
	"net/netip"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

const (
	minBlockBits = 8
	maxBlockBits = 29
)

// Range is a reserved range of a connection, by name and block.
type Range struct {
	Name  string
	Block netip.Prefix
}

// BlockRequest is what a managed service asks a connection for: a block of a prefix length,
// from any of the connection's ranges, or from the one named Range.
type BlockRequest struct {
	PrefixLength int
	Range        string
}

// PickBlock returns the first block of the requested size in the connection's ranges (or the
// named one) that overlaps none of taken, and the name of the range it comes from.
func PickBlock(request BlockRequest, ranges []Range, taken []netip.Prefix) (netip.Prefix, string, error) {
	if request.PrefixLength < minBlockBits || request.PrefixLength > maxBlockBits {
		return netip.Prefix{}, "", apierror.New(apierror.InvalidArgument,
			"a producer block must be between /%d and /%d", minBlockBits, maxBlockBits)
	}
	named := false
	for _, candidate := range ranges {
		if request.Range != "" && candidate.Name != request.Range {
			continue
		}
		named = true
		if block, found := compute.FirstFreeBlock(candidate.Block, request.PrefixLength, taken); found {
			return block, candidate.Name, nil
		}
	}
	if request.Range != "" && !named {
		return netip.Prefix{}, "", apierror.New(apierror.InvalidArgument, "range %q is not a reserved range of the connection", request.Range)
	}
	return netip.Prefix{}, "", apierror.New(apierror.ResourceExhausted,
		"the reserved ranges of the connection are exhausted: no free /%d block", request.PrefixLength)
}

// Owner is the platform resource a producer subnetwork belongs to, released with it.
type Owner struct {
	Kind string
	Name string
	UID  string
}

// ProducerSubnetwork is a block a managed service took from a connection: its workloads attach
// to it.
type ProducerSubnetwork struct {
	compute.Meta
	// Connection is the name of the connection, which is the name of its network.
	Connection string
	Region     string
	Request    BlockRequest
	Owner      Owner
	// Block is the block held, Range the reserved range it lies in and Gateway its gateway, all
	// unset until the platform picked it.
	Block   netip.Prefix
	Range   string
	Gateway netip.Addr
	// Attachment names, as "<namespace>/<name>", what the service's workloads attach to.
	Attachment string
}
