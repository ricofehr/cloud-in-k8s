package compute

import (
	"context"
	"net/netip"
	"slices"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
)

// KindGlobalAddress is the target kind written into the operations of global addresses.
const KindGlobalAddress = "ComputeGlobalAddress"

// InsertGlobalAddress starts the reservation of an internal range for VPC peering. Its Network
// field holds a reference in any accepted form.
func (s *Service) InsertGlobalAddress(ctx context.Context, caller auth.Principal, address domain.GlobalAddress) (operation.Ref, error) {
	if err := s.require(ctx, caller, address.ProjectID, iam.PermGlobalAddressesCreate); err != nil {
		return operation.Ref{}, err
	}
	if err := domain.PrepareGlobalAddress(&address); err != nil {
		return operation.Ref{}, err
	}
	held, err := s.GlobalAddresses.List(ctx, address.ProjectID)
	if err != nil {
		return operation.Ref{}, err
	}
	if err := domain.CheckGlobalAddressQuota(s.Topology.EffectiveQuotas(), held); err != nil {
		return operation.Ref{}, err
	}
	network, err := s.network(ctx, address.ProjectID, address.Network)
	if err != nil {
		return operation.Ref{}, err
	}
	if block, stated := address.Block(); stated {
		subnetworks, err := s.subnetworksOf(ctx, network)
		if err != nil {
			return operation.Ref{}, err
		}
		if err := s.Topology.CheckGlobalRange(block, "", subnetworks, rangesOf(held, network.Name)); err != nil {
			return operation.Ref{}, err
		}
	}
	if address.ID, err = s.NewID(); err != nil {
		return operation.Ref{}, err
	}
	address.Network, address.Range = network.Name, netip.Prefix{}
	created, err := s.GlobalAddresses.Create(ctx, address)
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbCreate, KindGlobalAddress, created.Meta, ""), nil
}

// rangesOf returns the global addresses of one network.
func rangesOf(all []domain.GlobalAddress, network string) []domain.GlobalAddress {
	return slices.DeleteFunc(slices.Clone(all), func(a domain.GlobalAddress) bool { return a.Network != network })
}

// GlobalRangesOf returns the global addresses of a network. It is for callers already allowed
// to read that network.
func (s *Service) GlobalRangesOf(ctx context.Context, projectID, network string) ([]domain.GlobalAddress, error) {
	all, err := s.GlobalAddresses.List(ctx, projectID)
	return rangesOf(all, network), err
}

// GetGlobalAddress returns a global address.
func (s *Service) GetGlobalAddress(ctx context.Context, caller auth.Principal, projectID, name string) (domain.GlobalAddress, error) {
	if err := s.require(ctx, caller, projectID, iam.PermGlobalAddressesGet); err != nil {
		return domain.GlobalAddress{}, err
	}
	return s.GlobalAddresses.Get(ctx, projectID, "", name)
}

// ListGlobalAddresses returns the global addresses of a project, ordered by name.
func (s *Service) ListGlobalAddresses(ctx context.Context, caller auth.Principal, projectID string) ([]domain.GlobalAddress, error) {
	if err := s.require(ctx, caller, projectID, iam.PermGlobalAddressesList); err != nil {
		return nil, err
	}
	all, err := s.GlobalAddresses.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	sortByName(all, func(a domain.GlobalAddress) string { return a.Name })
	return all, nil
}

// SetGlobalAddressLabels starts replacing the labels of a global address. The fingerprint must
// be the one of the labels the caller last read.
func (s *Service) SetGlobalAddressLabels(ctx context.Context, caller auth.Principal, projectID, name string, labels map[string]string, fingerprint string) (operation.Ref, error) {
	if err := s.require(ctx, caller, projectID, iam.PermGlobalAddressesSetLabels); err != nil {
		return operation.Ref{}, err
	}
	if err := domain.ValidateLabels(labels); err != nil {
		return operation.Ref{}, err
	}
	updated, err := s.GlobalAddresses.Update(ctx, projectID, "", name, func(address *domain.GlobalAddress) error {
		if fingerprint != domain.LabelFingerprint(address.Labels) {
			return apierror.New(apierror.PreconditionFailed,
				"the labels of global address %q changed since they were read: read the address again and use its labelFingerprint", name)
		}
		address.Labels = labels
		return nil
	})
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbUpdate, KindGlobalAddress, updated.Meta, ""), nil
}

// DeleteGlobalAddress starts the release of a global address no connection names.
func (s *Service) DeleteGlobalAddress(ctx context.Context, caller auth.Principal, projectID, name string) (operation.Ref, error) {
	if err := s.require(ctx, caller, projectID, iam.PermGlobalAddressesDelete); err != nil {
		return operation.Ref{}, err
	}
	address, err := s.GlobalAddresses.Get(ctx, projectID, "", name)
	if err != nil {
		return operation.Ref{}, err
	}
	connections, err := s.Connections.List(ctx, projectID)
	if err != nil {
		return operation.Ref{}, err
	}
	for _, connection := range connections {
		if connection.Network == address.Network && slices.Contains(connection.ReservedRanges, name) {
			return operation.Ref{}, domain.InUse("global address %q is a reserved peering range of the connection of network %q", name, connection.Network)
		}
	}
	if err := s.GlobalAddresses.Delete(ctx, projectID, "", name); err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbDelete, KindGlobalAddress, address.Meta, ""), nil
}
