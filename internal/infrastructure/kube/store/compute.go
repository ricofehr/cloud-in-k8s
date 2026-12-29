package store

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// Compute stores the resources of one Compute collection as custom resources in their project
// namespace. Build one with NewNetworks, NewSubnetworks, NewFirewalls, NewRouters, NewDisks or
// NewInstances.
type Compute[T any, O client.Object] struct {
	client client.Client
	label  string
	// newObject and newList return empty values of the custom resource and of its list.
	newObject func() O
	newList   func() client.ObjectList
	// region returns the location of a resource, its region or its zone, empty for a global
	// one, and meta its metadata.
	region func(T) string
	meta   func(*T) *domain.Meta
	// write copies the desired state of a resource into its custom resource, and read builds
	// the resource from it, metadata excepted.
	write func(T, O)
	read  func(O) T
	// status returns the status every Compute custom resource shares.
	status func(O) v1alpha1.ComputeStatus
	// naming tells how names become object names; nil for the rules of Compute resources.
	naming *naming
}

// naming says how the name of a resource, and its location, become the name of its custom
// resource and back, and which names and locations a store looks up at all.
type naming struct {
	validName     func(string) bool
	validLocation func(string) bool
	key           func(location, name string) string
	split         func(key string) (location, name string)
}

var computeNaming = naming{
	validName: domain.ValidName, validLocation: domain.ValidName, key: domain.ObjectKey, split: domain.SplitObjectKey,
}

func (s *Compute[T, O]) names() naming {
	if s.naming == nil {
		return computeNaming
	}
	return *s.naming
}

func (s *Compute[T, O]) resourceLabel(name string) string { return fmt.Sprintf("%s %q", s.label, name) }

func (s *Compute[T, O]) Create(ctx context.Context, resource T) (T, error) {
	var zero T
	meta := s.meta(&resource)
	if !validNames(meta.ProjectID) {
		return zero, notFound(projectLabel(meta.ProjectID))
	}
	object := s.newObject()
	object.SetNamespace(v1alpha1.ProjectNamespace(meta.ProjectID))
	object.SetName(s.names().key(s.region(resource), meta.Name))
	s.write(resource, object)
	if err := s.client.Create(ctx, object); err != nil {
		if apierrors.IsNotFound(err) {
			// Creation only reports "not found" for the namespace, that is, for the project.
			return zero, mapError(err, projectLabel(meta.ProjectID))
		}
		return zero, mapError(err, s.resourceLabel(meta.Name))
	}
	return s.fromObject(meta.ProjectID, object), nil
}

func (s *Compute[T, O]) Get(ctx context.Context, projectID, region, name string) (T, error) {
	object, err := s.get(ctx, projectID, region, name)
	if err != nil {
		var zero T
		return zero, err
	}
	return s.fromObject(projectID, object), nil
}

func (s *Compute[T, O]) List(ctx context.Context, projectID string) ([]T, error) {
	return s.list(ctx, projectID, func(O) bool { return true })
}

// ListIn lists the resources of a project that live in one location, a region, a zone, or the
// instance holding them.
func (s *Compute[T, O]) ListIn(ctx context.Context, projectID, location string) ([]T, error) {
	return s.list(ctx, projectID, func(object O) bool {
		found, _ := s.names().split(object.GetName())
		return found == location
	})
}

func (s *Compute[T, O]) list(ctx context.Context, projectID string, keep func(O) bool) ([]T, error) {
	if !validNames(projectID) {
		return []T{}, nil
	}
	list := s.newList()
	if err := s.client.List(ctx, list, client.InNamespace(v1alpha1.ProjectNamespace(projectID))); err != nil {
		return nil, mapError(err, fmt.Sprintf("%ss of project %q", s.label, projectID))
	}
	resources := make([]T, 0, apimeta.LenList(list))
	// The callback never fails, so neither does the iteration.
	_ = apimeta.EachListItem(list, func(item runtime.Object) error {
		if object := item.(O); keep(object) {
			resources = append(resources, s.fromObject(projectID, object))
		}
		return nil
	})
	return resources, nil
}

func (s *Compute[T, O]) Update(ctx context.Context, projectID, region, name string, mutate func(*T) error) (T, error) {
	var zero T
	object, err := s.get(ctx, projectID, region, name)
	if err != nil {
		return zero, err
	}
	resource := s.fromObject(projectID, object)
	if err := mutate(&resource); err != nil {
		return zero, err
	}
	s.write(resource, object)
	if err := s.client.Update(ctx, object); err != nil {
		return zero, mapError(err, s.resourceLabel(name))
	}
	return s.fromObject(projectID, object), nil
}

func (s *Compute[T, O]) Delete(ctx context.Context, projectID, region, name string) error {
	object, err := s.get(ctx, projectID, region, name)
	if err != nil {
		return err
	}
	return mapError(s.client.Delete(ctx, object), s.resourceLabel(name))
}

func (s *Compute[T, O]) get(ctx context.Context, projectID, region, name string) (O, error) {
	object := s.newObject()
	names := s.names()
	if !validNames(projectID) || !names.validName(name) || (region != "" && !names.validLocation(region)) {
		return object, notFound(s.resourceLabel(name))
	}
	key := client.ObjectKey{Namespace: v1alpha1.ProjectNamespace(projectID), Name: names.key(region, name)}
	if err := s.client.Get(ctx, key, object); err != nil {
		return object, mapError(err, s.resourceLabel(name))
	}
	return object, nil
}

// fromObject builds a resource from its custom resource. A resource being deleted is still
// returned: it exists until its finalizer has released what it holds.
func (s *Compute[T, O]) fromObject(projectID string, object O) T {
	resource := s.read(object)
	status := s.status(object)
	meta := s.meta(&resource)
	_, meta.Name = s.names().split(object.GetName())
	meta.ProjectID = projectID
	meta.CreationTime = object.GetCreationTimestamp().Time
	meta.UID = string(object.GetUID())
	meta.Deleting = !object.GetDeletionTimestamp().IsZero()
	meta.Generation, meta.ObservedGeneration = object.GetGeneration(), status.ObservedGeneration
	if ready := apimeta.FindStatusCondition(status.Conditions, v1alpha1.ConditionReady); ready != nil {
		meta.Ready = ready.Status == metav1.ConditionTrue
		if ready.Reason == v1alpha1.ReasonBackendFailed || ready.Reason == v1alpha1.ReasonBackendConflict {
			meta.Failure = ready.Message
		}
	}
	return resource
}

func formatID(id uint64) string { return strconv.FormatUint(id, 10) }

// parseID reads an id the CRD schema guarantees to be a decimal number.
func parseID(raw string) uint64 {
	id, _ := strconv.ParseUint(raw, 10, 64)
	return id
}

// NewNetworks returns the store of VPC networks.
func NewNetworks(kubeClient client.Client) *Compute[domain.Network, *v1alpha1.ComputeNetwork] {
	return &Compute[domain.Network, *v1alpha1.ComputeNetwork]{
		client: kubeClient, label: "network",
		newObject: func() *v1alpha1.ComputeNetwork { return &v1alpha1.ComputeNetwork{} },
		newList:   func() client.ObjectList { return &v1alpha1.ComputeNetworkList{} },
		region:    func(domain.Network) string { return "" },
		meta:      func(network *domain.Network) *domain.Meta { return &network.Meta },
		status:    func(object *v1alpha1.ComputeNetwork) v1alpha1.ComputeStatus { return object.Status.ComputeStatus },
		write: func(network domain.Network, object *v1alpha1.ComputeNetwork) {
			object.Spec = v1alpha1.ComputeNetworkSpec{
				ID: formatID(network.ID), Description: network.Description, AutoCreateSubnetworks: network.AutoCreateSubnetworks,
				RoutingMode: network.RoutingMode, MTU: int32(network.MTU), //nolint:gosec // The MTU was validated to fit.
			}
		},
		read: func(object *v1alpha1.ComputeNetwork) domain.Network {
			return domain.Network{
				Meta:                  domain.Meta{ID: parseID(object.Spec.ID), Description: object.Spec.Description},
				AutoCreateSubnetworks: object.Spec.AutoCreateSubnetworks, RoutingMode: object.Spec.RoutingMode, MTU: int(object.Spec.MTU),
				GatewaySubnetwork: object.Status.GatewaySubnetwork,
			}
		},
	}
}

// NewSubnetworks returns the store of subnetworks.
func NewSubnetworks(kubeClient client.Client) *Compute[domain.Subnetwork, *v1alpha1.ComputeSubnetwork] {
	return &Compute[domain.Subnetwork, *v1alpha1.ComputeSubnetwork]{
		client: kubeClient, label: "subnetwork",
		newObject: func() *v1alpha1.ComputeSubnetwork { return &v1alpha1.ComputeSubnetwork{} },
		newList:   func() client.ObjectList { return &v1alpha1.ComputeSubnetworkList{} },
		region:    func(subnetwork domain.Subnetwork) string { return subnetwork.Region },
		meta:      func(subnetwork *domain.Subnetwork) *domain.Meta { return &subnetwork.Meta },
		status:    func(object *v1alpha1.ComputeSubnetwork) v1alpha1.ComputeStatus { return object.Status.ComputeStatus },
		write: func(subnetwork domain.Subnetwork, object *v1alpha1.ComputeSubnetwork) {
			object.Spec = v1alpha1.ComputeSubnetworkSpec{
				ID: formatID(subnetwork.ID), Name: subnetwork.Name, Region: subnetwork.Region, Network: subnetwork.Network,
				IPCIDRRange: subnetwork.Range.String(), Description: subnetwork.Description, Automatic: subnetwork.Automatic,
			}
		},
		read: func(object *v1alpha1.ComputeSubnetwork) domain.Subnetwork {
			// The range was validated before it was stored.
			ipRange, _ := netip.ParsePrefix(object.Spec.IPCIDRRange)
			return domain.Subnetwork{
				Meta:   domain.Meta{ID: parseID(object.Spec.ID), Description: object.Spec.Description},
				Region: object.Spec.Region, Network: object.Spec.Network, Range: ipRange,
				Automatic: object.Spec.Automatic, AddressesInUse: int(object.Status.AddressesInUse),
			}
		},
	}
}

func toProtocolPorts(entries []domain.ProtocolPorts) []v1alpha1.FirewallProtocolPorts {
	var converted []v1alpha1.FirewallProtocolPorts
	for _, entry := range entries {
		converted = append(converted, v1alpha1.FirewallProtocolPorts{Protocol: entry.Protocol, Ports: entry.Ports})
	}
	return converted
}

func fromProtocolPorts(entries []v1alpha1.FirewallProtocolPorts) []domain.ProtocolPorts {
	var converted []domain.ProtocolPorts
	for _, entry := range entries {
		converted = append(converted, domain.ProtocolPorts{Protocol: entry.Protocol, Ports: entry.Ports})
	}
	return converted
}

// FirewallFromObject builds a firewall rule from the desired state of its custom resource.
func FirewallFromObject(object *v1alpha1.ComputeFirewall) domain.Firewall {
	return domain.Firewall{
		Meta:    domain.Meta{Name: object.Name, ID: parseID(object.Spec.ID), Description: object.Spec.Description},
		Network: object.Spec.Network, Direction: domain.Direction(object.Spec.Direction), Priority: int(object.Spec.Priority),
		Allowed: fromProtocolPorts(object.Spec.Allowed), Denied: fromProtocolPorts(object.Spec.Denied),
		SourceRanges: object.Spec.SourceRanges, DestinationRanges: object.Spec.DestinationRanges,
		SourceTags: object.Spec.SourceTags, TargetTags: object.Spec.TargetTags, Disabled: object.Spec.Disabled,
	}
}

// NewFirewalls returns the store of firewall rules.
func NewFirewalls(kubeClient client.Client) *Compute[domain.Firewall, *v1alpha1.ComputeFirewall] {
	return &Compute[domain.Firewall, *v1alpha1.ComputeFirewall]{
		client: kubeClient, label: "firewall rule",
		newObject: func() *v1alpha1.ComputeFirewall { return &v1alpha1.ComputeFirewall{} },
		newList:   func() client.ObjectList { return &v1alpha1.ComputeFirewallList{} },
		region:    func(domain.Firewall) string { return "" },
		meta:      func(firewall *domain.Firewall) *domain.Meta { return &firewall.Meta },
		status:    func(object *v1alpha1.ComputeFirewall) v1alpha1.ComputeStatus { return object.Status },
		write: func(firewall domain.Firewall, object *v1alpha1.ComputeFirewall) {
			object.Spec = v1alpha1.ComputeFirewallSpec{
				ID: formatID(firewall.ID), Network: firewall.Network, Description: firewall.Description,
				Direction: string(firewall.Direction), Priority: int32(firewall.Priority), //nolint:gosec // The priority was validated to fit.
				Allowed: toProtocolPorts(firewall.Allowed), Denied: toProtocolPorts(firewall.Denied),
				SourceRanges: firewall.SourceRanges, DestinationRanges: firewall.DestinationRanges,
				SourceTags: firewall.SourceTags, TargetTags: firewall.TargetTags, Disabled: firewall.Disabled,
			}
		},
		read: FirewallFromObject,
	}
}

// RouterFromObject builds a router from its custom resource, metadata excepted.
func RouterFromObject(object *v1alpha1.ComputeRouter) domain.Router {
	router := domain.Router{
		Meta:   domain.Meta{Name: object.Spec.Name, ID: parseID(object.Spec.ID), Description: object.Spec.Description},
		Region: object.Spec.Region, Network: object.Spec.Network, BGP: object.Spec.BGP,
		NATAddress: object.Status.NATAddress,
	}
	for _, nat := range object.Spec.NATs {
		router.NATs = append(router.NATs, domain.NAT{
			Name: nat.Name, AllSubnetworks: nat.AllSubnetworks, Subnetworks: nat.Subnetworks,
			PrimaryRangeOnly: nat.PrimaryRangeOnly, Settings: nat.Settings,
		})
	}
	return router
}

// NewRouters returns the store of routers.
func NewRouters(kubeClient client.Client) *Compute[domain.Router, *v1alpha1.ComputeRouter] {
	return &Compute[domain.Router, *v1alpha1.ComputeRouter]{
		client: kubeClient, label: "router",
		newObject: func() *v1alpha1.ComputeRouter { return &v1alpha1.ComputeRouter{} },
		newList:   func() client.ObjectList { return &v1alpha1.ComputeRouterList{} },
		region:    func(router domain.Router) string { return router.Region },
		meta:      func(router *domain.Router) *domain.Meta { return &router.Meta },
		status:    func(object *v1alpha1.ComputeRouter) v1alpha1.ComputeStatus { return object.Status.ComputeStatus },
		write: func(router domain.Router, object *v1alpha1.ComputeRouter) {
			object.Spec = v1alpha1.ComputeRouterSpec{
				ID: formatID(router.ID), Name: router.Name, Region: router.Region, Network: router.Network,
				Description: router.Description, BGP: router.BGP,
			}
			for _, nat := range router.NATs {
				object.Spec.NATs = append(object.Spec.NATs, v1alpha1.RouterNAT{
					Name: nat.Name, AllSubnetworks: nat.AllSubnetworks, Subnetworks: nat.Subnetworks,
					PrimaryRangeOnly: nat.PrimaryRangeOnly, Settings: nat.Settings,
				})
			}
		},
		read: RouterFromObject,
	}
}

// NewDisks returns the store of disks.
func NewDisks(kubeClient client.Client) *Compute[domain.Disk, *v1alpha1.ComputeDisk] {
	return &Compute[domain.Disk, *v1alpha1.ComputeDisk]{
		client: kubeClient, label: "disk",
		newObject: func() *v1alpha1.ComputeDisk { return &v1alpha1.ComputeDisk{} },
		newList:   func() client.ObjectList { return &v1alpha1.ComputeDiskList{} },
		region:    func(disk domain.Disk) string { return disk.Zone },
		meta:      func(disk *domain.Disk) *domain.Meta { return &disk.Meta },
		status:    func(object *v1alpha1.ComputeDisk) v1alpha1.ComputeStatus { return object.Status.ComputeStatus },
		write: func(disk domain.Disk, object *v1alpha1.ComputeDisk) {
			object.Spec = v1alpha1.ComputeDiskSpec{
				ID: formatID(disk.ID), Name: disk.Name, Zone: disk.Zone, Description: disk.Description,
				SizeGB: disk.SizeGB, Type: disk.Type, Labels: disk.Labels,
			}
			if disk.SourceImage.Name != "" {
				object.Spec.SourceImage = &v1alpha1.DiskSourceImage{
					Project: disk.SourceImage.Project, Name: disk.SourceImage.Name, ID: formatID(disk.SourceImageID),
				}
			}
		},
		read: func(object *v1alpha1.ComputeDisk) domain.Disk {
			disk := domain.Disk{
				Meta: domain.Meta{ID: parseID(object.Spec.ID), Description: object.Spec.Description},
				Zone: object.Spec.Zone, SizeGB: object.Spec.SizeGB, Type: object.Spec.Type, Labels: object.Spec.Labels,
				Volume: object.Status.Volume, Users: object.Status.Users,
			}
			if from := object.Spec.SourceImage; from != nil {
				disk.SourceImage, disk.SourceImageID = domain.ImageName{Project: from.Project, Name: from.Name}, parseID(from.ID)
			}
			return disk
		},
	}
}

// NewAddresses returns the store of static external addresses.
func NewAddresses(kubeClient client.Client) *Compute[domain.Address, *v1alpha1.ComputeAddress] {
	return &Compute[domain.Address, *v1alpha1.ComputeAddress]{
		client: kubeClient, label: "address",
		newObject: func() *v1alpha1.ComputeAddress { return &v1alpha1.ComputeAddress{} },
		newList:   func() client.ObjectList { return &v1alpha1.ComputeAddressList{} },
		region:    func(address domain.Address) string { return address.Region },
		meta:      func(address *domain.Address) *domain.Meta { return &address.Meta },
		status:    func(object *v1alpha1.ComputeAddress) v1alpha1.ComputeStatus { return object.Status.ComputeStatus },
		write: func(address domain.Address, object *v1alpha1.ComputeAddress) {
			object.Spec = v1alpha1.ComputeAddressSpec{
				ID: formatID(address.ID), Name: address.Name, Region: address.Region, Description: address.Description,
				NetworkTier: address.NetworkTier, Labels: address.Labels,
			}
		},
		read: AddressFromObject,
	}
}

// AddressFromObject builds an address from its custom resource, name and project excepted.
func AddressFromObject(object *v1alpha1.ComputeAddress) domain.Address {
	return domain.Address{
		Meta:   domain.Meta{ID: parseID(object.Spec.ID), Description: object.Spec.Description},
		Region: object.Spec.Region, NetworkTier: object.Spec.NetworkTier, Labels: object.Spec.Labels,
		IP: object.Status.Address, Users: object.Status.Users,
	}
}

// NewGlobalAddresses returns the store of global internal addresses.
func NewGlobalAddresses(kubeClient client.Client) *Compute[domain.GlobalAddress, *v1alpha1.ComputeGlobalAddress] {
	return &Compute[domain.GlobalAddress, *v1alpha1.ComputeGlobalAddress]{
		client: kubeClient, label: "global address",
		newObject: func() *v1alpha1.ComputeGlobalAddress { return &v1alpha1.ComputeGlobalAddress{} },
		newList:   func() client.ObjectList { return &v1alpha1.ComputeGlobalAddressList{} },
		region:    func(domain.GlobalAddress) string { return "" },
		meta:      func(address *domain.GlobalAddress) *domain.Meta { return &address.Meta },
		status:    func(object *v1alpha1.ComputeGlobalAddress) v1alpha1.ComputeStatus { return object.Status.ComputeStatus },
		write: func(address domain.GlobalAddress, object *v1alpha1.ComputeGlobalAddress) {
			object.Spec = v1alpha1.ComputeGlobalAddressSpec{
				ID: formatID(address.ID), Description: address.Description, Network: address.Network,
				PrefixLength: int32(address.PrefixLength), Labels: address.Labels, //nolint:gosec // The prefix length is between 8 and 24.
			}
			if address.Requested.IsValid() {
				object.Spec.Address = address.Requested.String()
			}
		},
		read: GlobalAddressFromObject,
	}
}

// GlobalAddressFromObject builds a global address from its custom resource, name and project
// excepted.
func GlobalAddressFromObject(object *v1alpha1.ComputeGlobalAddress) domain.GlobalAddress {
	address := domain.GlobalAddress{
		Meta:    domain.Meta{ID: parseID(object.Spec.ID), Description: object.Spec.Description},
		Network: object.Spec.Network, PrefixLength: int(object.Spec.PrefixLength), Labels: object.Spec.Labels,
	}
	address.Requested, _ = netip.ParseAddr(object.Spec.Address)
	if held, err := netip.ParseAddr(object.Status.Address); err == nil {
		address.Range = netip.PrefixFrom(held, address.PrefixLength)
	}
	return address
}

// Unavailable is the store of a Compute collection on an installation without the backend
// that collection needs: every call answers UNIMPLEMENTED.
type Unavailable[T any] struct {
	// Reason says what is missing.
	Reason string
}

func (s Unavailable[T]) err() error {
	return unimplemented(s.Reason)
}

func (s Unavailable[T]) Create(context.Context, T) (T, error) {
	var zero T
	return zero, s.err()
}

func (s Unavailable[T]) Get(context.Context, string, string, string) (T, error) {
	var zero T
	return zero, s.err()
}

func (s Unavailable[T]) List(context.Context, string) ([]T, error) { return nil, s.err() }

func (s Unavailable[T]) Update(context.Context, string, string, string, func(*T) error) (T, error) {
	var zero T
	return zero, s.err()
}

func (s Unavailable[T]) Delete(context.Context, string, string, string) error { return s.err() }
