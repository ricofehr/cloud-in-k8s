package compute

import (
	"slices"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// NAT is a Cloud NAT configuration of a router.
type NAT struct {
	Name string
	// AllSubnetworks covers every subnetwork of the router's network in the router's region;
	// otherwise Subnetworks names the covered ones.
	AllSubnetworks bool
	Subnetworks    []string
	// PrimaryRangeOnly names, among Subnetworks, those the caller listed with their primary
	// range rather than all their ranges. A subnetwork has one range, so the two cover the
	// same; which one was written is kept to return it unchanged.
	PrimaryRangeOnly []string
	// Settings holds, as a JSON object, the options the platform stores and returns without
	// enforcing them, such as port counts and timeouts.
	Settings string
}

// Covers reports whether the NAT of a router applies to a subnetwork.
func (n NAT) Covers(router Router, subnetwork Subnetwork) bool {
	if subnetwork.Network != router.Network || subnetwork.Region != router.Region {
		return false
	}
	return n.AllSubnetworks || slices.Contains(n.Subnetworks, subnetwork.Name)
}

// Router is a Cloud Router: here, the holder of a network's NAT configuration.
type Router struct {
	Meta
	Region  string
	Network string
	// BGP holds, as a JSON object, the BGP settings the platform stores and returns without
	// acting on them.
	BGP  string
	NATs []NAT
	// NATAddress is the address the connections of the router's NAT leave from, once allocated.
	NATAddress string
	// NATSubnetwork names the subnetwork hosting the NAT gateway, once chosen.
	NATSubnetwork string
}

// Validate checks a router.
func (r Router) Validate() error {
	if err := ValidateName(r.Name); err != nil {
		return err
	}
	if len(r.NATs) > 1 {
		return apierror.New(apierror.InvalidArgument,
			"router %q already holds NAT %q: a network has at most one NAT on this platform", r.Name, r.NATs[0].Name)
	}
	for _, nat := range r.NATs {
		if err := ValidateName(nat.Name); err != nil {
			return err
		}
		if !nat.AllSubnetworks && len(nat.Subnetworks) == 0 {
			return apierror.New(apierror.InvalidArgument, "NAT %q lists no subnetwork", nat.Name)
		}
		if nat.AllSubnetworks && len(nat.Subnetworks) > 0 {
			return apierror.New(apierror.InvalidArgument, "NAT %q covers all subnetworks and cannot list some as well", nat.Name)
		}
	}
	return nil
}

// CheckSingleNAT refuses a router carrying a NAT when another router of the same network
// already has one.
func CheckSingleNAT(candidate Router, routers []Router) error {
	if len(candidate.NATs) == 0 {
		return nil
	}
	for _, other := range routers {
		sameRouter := other.Region == candidate.Region && other.Name == candidate.Name
		if !sameRouter && other.Network == candidate.Network && len(other.NATs) > 0 {
			return apierror.New(apierror.InvalidArgument,
				"network %q already has NAT %q on router %q: a network has at most one NAT on this platform",
				candidate.Network, other.NATs[0].Name, other.Name)
		}
	}
	return nil
}
