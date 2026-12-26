package compute

import (
	"context"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
)

// InsertNetwork starts the creation of a network.
func (s *Service) InsertNetwork(ctx context.Context, caller auth.Principal, network domain.Network) (operation.Ref, error) {
	if err := s.require(ctx, caller, network.ProjectID, iam.PermNetworksCreate); err != nil {
		return operation.Ref{}, err
	}
	if err := network.Normalize(); err != nil {
		return operation.Ref{}, err
	}
	held, err := s.Networks.List(ctx, network.ProjectID)
	if err != nil {
		return operation.Ref{}, err
	}
	if err := domain.CheckQuota("networks", len(held), s.Topology.EffectiveQuotas().Networks); err != nil {
		return operation.Ref{}, err
	}
	id, err := s.NewID()
	if err != nil {
		return operation.Ref{}, err
	}
	network.ID = id
	created, err := s.Networks.Create(ctx, network)
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbCreate, KindNetwork, created.Meta, ""), nil
}

// GetNetwork returns a network.
func (s *Service) GetNetwork(ctx context.Context, caller auth.Principal, projectID, name string) (domain.Network, error) {
	if err := s.require(ctx, caller, projectID, iam.PermNetworksGet); err != nil {
		return domain.Network{}, err
	}
	return s.Networks.Get(ctx, projectID, "", name)
}

// ListNetworks returns the networks of a project, ordered by name.
func (s *Service) ListNetworks(ctx context.Context, caller auth.Principal, projectID string) ([]domain.Network, error) {
	if err := s.require(ctx, caller, projectID, iam.PermNetworksList); err != nil {
		return nil, err
	}
	networks, err := s.Networks.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	sortByName(networks, func(n domain.Network) string { return n.Name })
	return networks, nil
}

// SubnetworksByNetwork returns the subnetworks of a project grouped by network, each group
// ordered by region and name. It is for callers already allowed to read those networks, whose
// representation names their subnetworks.
func (s *Service) SubnetworksByNetwork(ctx context.Context, projectID string) (map[string][]domain.Subnetwork, error) {
	all, err := s.Subnetworks.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	sortByName(all, func(n domain.Subnetwork) string { return domain.ObjectKey(n.Region, n.Name) })
	byNetwork := map[string][]domain.Subnetwork{}
	for _, subnetwork := range all {
		byNetwork[subnetwork.Network] = append(byNetwork[subnetwork.Network], subnetwork)
	}
	return byNetwork, nil
}

func (s *Service) subnetworksOf(ctx context.Context, network domain.Network) ([]domain.Subnetwork, error) {
	byNetwork, err := s.SubnetworksByNetwork(ctx, network.ProjectID)
	return byNetwork[network.Name], err
}

// DeleteNetwork starts the deletion of a network nothing depends on. The subnetworks an auto
// mode network created for itself go with it.
func (s *Service) DeleteNetwork(ctx context.Context, caller auth.Principal, projectID, name string) (operation.Ref, error) {
	if err := s.require(ctx, caller, projectID, iam.PermNetworksDelete); err != nil {
		return operation.Ref{}, err
	}
	network, err := s.Networks.Get(ctx, projectID, "", name)
	if err != nil {
		return operation.Ref{}, err
	}
	if err := s.networkDependents(ctx, network); err != nil {
		return operation.Ref{}, err
	}
	if err := s.Networks.Delete(ctx, projectID, "", name); err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbDelete, KindNetwork, network.Meta, ""), nil
}

func (s *Service) networkDependents(ctx context.Context, network domain.Network) error {
	subnetworks, err := s.subnetworksOf(ctx, network)
	if err != nil {
		return err
	}
	for _, subnetwork := range subnetworks {
		if !subnetwork.Automatic {
			return domain.InUse("network %q is in use by subnetwork %q", network.Name, subnetwork.Name)
		}
	}
	firewalls, err := s.Firewalls.List(ctx, network.ProjectID)
	if err != nil {
		return err
	}
	for _, firewall := range firewalls {
		if firewall.Network == network.Name {
			return domain.InUse("network %q is in use by firewall rule %q", network.Name, firewall.Name)
		}
	}
	routers, err := s.Routers.List(ctx, network.ProjectID)
	if err != nil {
		return err
	}
	for _, router := range routers {
		if router.Network == network.Name {
			return domain.InUse("network %q is in use by router %q", network.Name, router.Name)
		}
	}
	if _, err := s.Connections.Get(ctx, network.ProjectID, "", network.Name); err == nil {
		return domain.InUse("network %q is in use by peering %q", network.Name, servicenetworking.PeeringName)
	} else if !apierror.Is(err, apierror.NotFound) {
		return err
	}
	ranges, err := s.GlobalRangesOf(ctx, network.ProjectID, network.Name)
	if err != nil {
		return err
	}
	if len(ranges) > 0 {
		return domain.InUse("network %q is in use by global address %q", network.Name, ranges[0].Name)
	}
	// The subnetworks of an auto mode network go with it: its instances are what holds it.
	instances, err := s.instancesUsing(ctx, network.ProjectID)
	if err != nil {
		return err
	}
	for _, instance := range instances {
		if instance.Interface.Network == network.Name {
			return domain.InUse("network %q is in use by instance %q", network.Name, instance.Name)
		}
	}
	return nil
}

// network resolves a reference to a network of the project and reads it, for something that
// is about to depend on it: a network being deleted is refused.
func (s *Service) network(ctx context.Context, projectID, reference string) (domain.Network, error) {
	parsed, err := domain.ParseReference(reference, domain.Networks, projectID, "")
	if err != nil {
		return domain.Network{}, err
	}
	network, err := s.Networks.Get(ctx, projectID, "", parsed.Name)
	if err == nil && network.Deleting {
		return domain.Network{}, apierror.New(apierror.FailedPrecondition, "network %q is being deleted", network.Name)
	}
	return network, err
}

// InsertSubnetwork starts the creation of a subnetwork. Its Network field holds a reference
// in any accepted form.
func (s *Service) InsertSubnetwork(ctx context.Context, caller auth.Principal, subnetwork domain.Subnetwork) (operation.Ref, error) {
	if err := s.require(ctx, caller, subnetwork.ProjectID, iam.PermSubnetworksCreate); err != nil {
		return operation.Ref{}, err
	}
	if _, err := s.region(subnetwork.Region); err != nil {
		return operation.Ref{}, err
	}
	if err := domain.ValidateName(subnetwork.Name); err != nil {
		return operation.Ref{}, err
	}
	network, err := s.network(ctx, subnetwork.ProjectID, subnetwork.Network)
	if err != nil {
		return operation.Ref{}, err
	}
	if network.AutoCreateSubnetworks {
		return operation.Ref{}, apierror.New(apierror.InvalidArgument,
			"network %q is in auto mode: its subnetworks are created for it", network.Name)
	}
	byNetwork, err := s.SubnetworksByNetwork(ctx, subnetwork.ProjectID)
	if err != nil {
		return operation.Ref{}, err
	}
	held := 0
	for _, members := range byNetwork {
		held += len(members)
	}
	if err := domain.CheckQuota("subnetworks", held, s.Topology.EffectiveQuotas().Subnetworks); err != nil {
		return operation.Ref{}, err
	}
	ranges, err := s.GlobalRangesOf(ctx, subnetwork.ProjectID, network.Name)
	if err != nil {
		return operation.Ref{}, err
	}
	if err := s.Topology.CheckSubnetworkRange(subnetwork.Range, byNetwork[network.Name], ranges); err != nil {
		return operation.Ref{}, err
	}
	id, err := s.NewID()
	if err != nil {
		return operation.Ref{}, err
	}
	subnetwork.ID, subnetwork.Network, subnetwork.Automatic = id, network.Name, false
	created, err := s.Subnetworks.Create(ctx, subnetwork)
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbCreate, KindSubnetwork, created.Meta, created.Region), nil
}

// GetSubnetwork returns a subnetwork.
func (s *Service) GetSubnetwork(ctx context.Context, caller auth.Principal, projectID, region, name string) (domain.Subnetwork, error) {
	if err := s.require(ctx, caller, projectID, iam.PermSubnetworksGet); err != nil {
		return domain.Subnetwork{}, err
	}
	if _, err := s.region(region); err != nil {
		return domain.Subnetwork{}, err
	}
	return s.Subnetworks.Get(ctx, projectID, region, name)
}

// ListSubnetworks returns the subnetworks of a project in one region, ordered by name.
func (s *Service) ListSubnetworks(ctx context.Context, caller auth.Principal, projectID, region string) ([]domain.Subnetwork, error) {
	if _, err := s.region(region); err != nil {
		return nil, err
	}
	byRegion, err := s.AggregatedSubnetworks(ctx, caller, projectID)
	return byRegion[region], err
}

// AggregatedSubnetworks returns the subnetworks of a project per region, every region of the
// installation being present.
func (s *Service) AggregatedSubnetworks(ctx context.Context, caller auth.Principal, projectID string) (map[string][]domain.Subnetwork, error) {
	if err := s.require(ctx, caller, projectID, iam.PermSubnetworksList); err != nil {
		return nil, err
	}
	all, err := s.Subnetworks.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	sortByName(all, func(n domain.Subnetwork) string { return n.Name })
	byRegion := make(map[string][]domain.Subnetwork, len(s.Topology.Regions))
	for _, region := range s.Topology.Regions {
		byRegion[region.Name] = []domain.Subnetwork{}
	}
	for _, subnetwork := range all {
		byRegion[subnetwork.Region] = append(byRegion[subnetwork.Region], subnetwork)
	}
	return byRegion, nil
}

// DeleteSubnetwork starts the deletion of a subnetwork nothing is attached to.
func (s *Service) DeleteSubnetwork(ctx context.Context, caller auth.Principal, projectID, region, name string) (operation.Ref, error) {
	if err := s.require(ctx, caller, projectID, iam.PermSubnetworksDelete); err != nil {
		return operation.Ref{}, err
	}
	subnetwork, err := s.Subnetworks.Get(ctx, projectID, region, name)
	if err != nil {
		return operation.Ref{}, err
	}
	if subnetwork.Automatic {
		return operation.Ref{}, apierror.New(apierror.InvalidArgument,
			"subnetwork %q belongs to auto mode network %q and is deleted with it", name, subnetwork.Network)
	}
	routers, err := s.Routers.List(ctx, projectID)
	if err != nil {
		return operation.Ref{}, err
	}
	for _, router := range routers {
		if router.Network != subnetwork.Network || router.Region != region {
			continue
		}
		for _, nat := range router.NATs {
			if !nat.AllSubnetworks && nat.Covers(router, subnetwork) {
				return operation.Ref{}, domain.InUse("subnetwork %q is in use by NAT %q of router %q", name, nat.Name, router.Name)
			}
		}
	}
	network, err := s.Networks.Get(ctx, projectID, "", subnetwork.Network)
	if err != nil {
		return operation.Ref{}, err
	}
	if network.GatewaySubnetwork == domain.ObjectKey(region, name) {
		return operation.Ref{}, domain.InUse("subnetwork %q hosts the external gateway of network %q, which its Cloud NAT and external addresses go through",
			name, network.Name)
	}
	// A stopped instance holds no address in the range, and is still attached to it.
	instances, err := s.instancesUsing(ctx, projectID)
	if err != nil {
		return operation.Ref{}, err
	}
	for _, instance := range instances {
		zone, _ := s.Topology.Zone(instance.Zone)
		if zone.Region == region && instance.Interface.Network == subnetwork.Network && instance.Interface.Subnetwork == name {
			return operation.Ref{}, domain.InUse("subnetwork %q is in use by instance %q", name, instance.Name)
		}
	}
	if subnetwork.AddressesInUse > 0 {
		return operation.Ref{}, domain.InUse("subnetwork %q still has %d addresses in use", name, subnetwork.AddressesInUse)
	}
	if err := s.Subnetworks.Delete(ctx, projectID, region, name); err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbDelete, KindSubnetwork, subnetwork.Meta, region), nil
}
