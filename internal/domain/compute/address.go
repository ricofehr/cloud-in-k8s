package compute

import (
	"slices"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// Statuses of an address.
const (
	AddressReserving = "RESERVING"
	AddressReserved  = "RESERVED"
	AddressInUse     = "IN_USE"
)

const (
	// AddressExternal is the only type of address the platform reserves.
	AddressExternal = "EXTERNAL"
	// NetworkTierPremium is the tier of an address or access configuration that states none.
	NetworkTierPremium  = "PREMIUM"
	networkTierStandard = "STANDARD"
)

// Address is a static external IP address of a region, taken from the cluster's external
// network and kept across the instances that use it.
type Address struct {
	Meta
	Region string
	// IP is the address held, empty until the platform holds one.
	IP          string
	NetworkTier string
	Labels      map[string]string
	// Users are the object keys ("<zone>.<name>") of the instances using the address: at most one.
	Users []string
}

// Status tells where the address is in its life.
func (a Address) Status() string {
	switch {
	case a.IP == "":
		return AddressReserving
	case len(a.Users) > 0:
		return AddressInUse
	}
	return AddressReserved
}

// PrepareAddress validates an address about to be reserved and fills in what it leaves unstated.
func PrepareAddress(address *Address) error {
	if err := ValidateName(address.Name); err != nil {
		return err
	}
	if len(address.Description) > maxDescriptionLength {
		return apierror.New(apierror.InvalidArgument, "a description holds at most %d characters", maxDescriptionLength)
	}
	if err := ValidateLabels(address.Labels); err != nil {
		return err
	}
	tier, err := normalizeNetworkTier(address.NetworkTier)
	address.NetworkTier = tier
	return err
}

// normalizeNetworkTier checks a network tier, which the platform stores and does not act on.
func normalizeNetworkTier(tier string) (string, error) {
	switch tier {
	case "":
		return NetworkTierPremium, nil
	case NetworkTierPremium, networkTierStandard:
		return tier, nil
	}
	return "", apierror.New(apierror.InvalidArgument, "network tier %q is not one of PREMIUM and STANDARD", tier)
}

// CheckStaticAddressQuota refuses one more address when a project holds its quota of them.
func CheckStaticAddressQuota(quotas Quotas, held []Address) error {
	return CheckQuota("static addresses", len(held), quotas.StaticAddresses)
}

// CheckDeleteAddress refuses to delete an address an instance uses.
func CheckDeleteAddress(address Address) error {
	if len(address.Users) > 0 {
		_, instance := SplitObjectKey(address.Users[0])
		return InUse("address %q is in use by instance %q", address.Name, instance)
	}
	return nil
}

// AddressWithIP returns the address of a region holding an IP, if any.
func AddressWithIP(addresses []Address, region, ip string) (Address, bool) {
	position := slices.IndexFunc(addresses, func(a Address) bool { return a.Region == region && a.IP == ip })
	if position < 0 {
		return Address{}, false
	}
	return addresses[position], true
}
