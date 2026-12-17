package compute

import (
	"context"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
)

// KindAddress is the target kind written into the operations of static addresses.
const KindAddress = "ComputeAddress"

// addressAccess checks what every call on the addresses of a region needs.
func (s *Service) addressAccess(ctx context.Context, caller auth.Principal, projectID, region string, permissions ...string) error {
	if err := s.require(ctx, caller, projectID, permissions...); err != nil {
		return err
	}
	_, err := s.region(region)
	return err
}

// InsertAddress starts the reservation of a static external address.
func (s *Service) InsertAddress(ctx context.Context, caller auth.Principal, address domain.Address) (operation.Ref, error) {
	if err := s.addressAccess(ctx, caller, address.ProjectID, address.Region, iam.PermAddressesCreate); err != nil {
		return operation.Ref{}, err
	}
	if err := domain.PrepareAddress(&address); err != nil {
		return operation.Ref{}, err
	}
	held, err := s.Addresses.List(ctx, address.ProjectID)
	if err != nil {
		return operation.Ref{}, err
	}
	if err := domain.CheckStaticAddressQuota(s.Topology.EffectiveQuotas(), held); err != nil {
		return operation.Ref{}, err
	}
	if address.ID, err = s.NewID(); err != nil {
		return operation.Ref{}, err
	}
	address.IP, address.Users = "", nil
	created, err := s.Addresses.Create(ctx, address)
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbCreate, KindAddress, created.Meta, created.Region), nil
}

// GetAddress returns a static address.
func (s *Service) GetAddress(ctx context.Context, caller auth.Principal, projectID, region, name string) (domain.Address, error) {
	if err := s.addressAccess(ctx, caller, projectID, region, iam.PermAddressesGet); err != nil {
		return domain.Address{}, err
	}
	return s.Addresses.Get(ctx, projectID, region, name)
}

// ListAddresses returns the static addresses of a project in one region, ordered by name.
func (s *Service) ListAddresses(ctx context.Context, caller auth.Principal, projectID, region string) ([]domain.Address, error) {
	if _, err := s.region(region); err != nil {
		return nil, err
	}
	byRegion, err := s.AggregatedAddresses(ctx, caller, projectID)
	return byRegion[region], err
}

// AggregatedAddresses returns the static addresses of a project per region, every region of
// the installation being present.
func (s *Service) AggregatedAddresses(ctx context.Context, caller auth.Principal, projectID string) (map[string][]domain.Address, error) {
	if err := s.require(ctx, caller, projectID, iam.PermAddressesList); err != nil {
		return nil, err
	}
	all, err := s.Addresses.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	sortByName(all, func(a domain.Address) string { return a.Name })
	byRegion := map[string][]domain.Address{}
	for _, region := range s.Topology.Regions {
		byRegion[region.Name] = []domain.Address{}
	}
	for _, address := range all {
		byRegion[address.Region] = append(byRegion[address.Region], address)
	}
	return byRegion, nil
}

// SetAddressLabels starts replacing the labels of an address. The fingerprint must be the one
// of the labels the caller last read.
func (s *Service) SetAddressLabels(ctx context.Context, caller auth.Principal, projectID, region, name string, labels map[string]string, fingerprint string) (operation.Ref, error) {
	if err := s.addressAccess(ctx, caller, projectID, region, iam.PermAddressesSetLabels); err != nil {
		return operation.Ref{}, err
	}
	if err := domain.ValidateLabels(labels); err != nil {
		return operation.Ref{}, err
	}
	updated, err := s.Addresses.Update(ctx, projectID, region, name, func(address *domain.Address) error {
		if fingerprint != domain.LabelFingerprint(address.Labels) {
			return apierror.New(apierror.PreconditionFailed,
				"the labels of address %q changed since they were read: read the address again and use its labelFingerprint", name)
		}
		address.Labels = labels
		return nil
	})
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbUpdate, KindAddress, updated.Meta, region), nil
}

// DeleteAddress starts giving the IP of an address no instance uses back to the external network.
func (s *Service) DeleteAddress(ctx context.Context, caller auth.Principal, projectID, region, name string) (operation.Ref, error) {
	if err := s.addressAccess(ctx, caller, projectID, region, iam.PermAddressesDelete); err != nil {
		return operation.Ref{}, err
	}
	address, err := s.Addresses.Get(ctx, projectID, region, name)
	if err != nil {
		return operation.Ref{}, err
	}
	if err := domain.CheckDeleteAddress(address); err != nil {
		return operation.Ref{}, err
	}
	// An instance names its address before the platform has recorded it among its users.
	if address.IP != "" {
		instances, err := s.instancesUsing(ctx, projectID)
		if err != nil {
			return operation.Ref{}, err
		}
		if user, used := domain.ExternalAddressUser(instances, address.IP); used {
			return operation.Ref{}, domain.InUse("address %q is in use by instance %q", name, user.Name)
		}
	}
	if err := s.Addresses.Delete(ctx, projectID, region, name); err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbDelete, KindAddress, address.Meta, region), nil
}

// staticAddress checks that the IP an access configuration names is the one of a static
// address of the project in the region of the instance that no other instance uses. others
// are the other instances of the project, and self the key of the instance.
func (s *Service) staticAddress(ctx context.Context, projectID, region, ip string, others []domain.Instance, self string) error {
	addresses, err := s.Addresses.List(ctx, projectID)
	if err != nil {
		return err
	}
	address, found := domain.AddressWithIP(addresses, region, ip)
	if !found {
		return apierror.New(apierror.InvalidArgument, "IP %s is the address of no static address of the project in region %q", ip, region)
	}
	if len(address.Users) > 0 && address.Users[0] != self {
		return domain.CheckDeleteAddress(address)
	}
	// An instance names its address before the platform has recorded it among its users.
	if user, used := domain.ExternalAddressUser(others, ip); used {
		return domain.InUse("address %q is in use by instance %q", address.Name, user.Name)
	}
	return nil
}
