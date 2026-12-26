// Package compute holds the Compute Engine use cases: locations, VPC networks, subnetworks,
// firewall rules, routers, static addresses, disks, instances, the catalogues of images, machine types and disk
// types, and the operations that track changes.
package compute

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"slices"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
)

// Target kinds written into Compute operations.
const (
	KindNetwork    = "ComputeNetwork"
	KindSubnetwork = "ComputeSubnetwork"
	KindFirewall   = "ComputeFirewall"
	KindRouter     = "ComputeRouter"
)

// Store persists the resources of one Compute collection. Region is empty for global ones.
type Store[T any] interface {
	Create(ctx context.Context, resource T) (T, error)
	Get(ctx context.Context, projectID, region, name string) (T, error)
	List(ctx context.Context, projectID string) ([]T, error)
	// Update applies mutate to the stored resource and writes it back, failing with ABORTED
	// if the resource changed in between.
	Update(ctx context.Context, projectID, region, name string, mutate func(*T) error) (T, error)
	Delete(ctx context.Context, projectID, region, name string) error
}

// Authorizer checks that a caller holds a permission on a project.
type Authorizer interface {
	Require(ctx context.Context, caller auth.Principal, projectID, permission string) error
}

// Service implements the Compute use cases. Every method checks the caller's permission first.
type Service struct {
	Topology    domain.Topology
	Networks    Store[domain.Network]
	Subnetworks Store[domain.Subnetwork]
	Firewalls   Store[domain.Firewall]
	Routers     Store[domain.Router]
	Disks       Store[domain.Disk]
	Instances   Store[domain.Instance]
	Addresses   Store[domain.Address]
	// GlobalAddresses are the internal ranges reserved for VPC peering, Connections the private
	// services access connections of networks, and ProducerSubnetworks the blocks producers took
	// from them.
	GlobalAddresses     Store[domain.GlobalAddress]
	Connections         Store[servicenetworking.Connection]
	ProducerSubnetworks Store[servicenetworking.ProducerSubnetwork]
	// Images reports the state of the import of the catalogue's images.
	Images ImageStatus
	// Serial reads the serial port of instances.
	Serial     SerialConsole
	Authorizer Authorizer
	// NewID draws the numeric id of a new resource.
	NewID func() (uint64, error)
}

// RandomID draws a positive 63-bit identifier.
func RandomID() (uint64, error) {
	var raw [8]byte
	for {
		if _, err := rand.Read(raw[:]); err != nil {
			return 0, apierror.Wrap(apierror.Internal, err, "could not allocate a resource id")
		}
		if id := binary.BigEndian.Uint64(raw[:]) >> 1; id != 0 {
			return id, nil
		}
	}
}

func (s *Service) require(ctx context.Context, caller auth.Principal, projectID string, permissions ...string) error {
	for _, permission := range permissions {
		if err := s.Authorizer.Require(ctx, caller, projectID, permission); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) region(name string) (domain.Region, error) {
	region, found := s.Topology.Region(name)
	if !found {
		return domain.Region{}, apierror.New(apierror.NotFound, "region %q not found", name)
	}
	return region, nil
}

// CheckProjectRead checks that a caller may read what Compute keeps about a project. The
// platform keeps nothing there of its own: clients read it before they create an instance.
func (s *Service) CheckProjectRead(ctx context.Context, caller auth.Principal, projectID string) error {
	return s.require(ctx, caller, projectID, iam.PermComputeProjectsGet)
}

// ListRegions returns the regions of the installation.
func (s *Service) ListRegions(ctx context.Context, caller auth.Principal, projectID string) ([]domain.Region, error) {
	if err := s.require(ctx, caller, projectID, iam.PermRegionsList); err != nil {
		return nil, err
	}
	regions := slices.Clone(s.Topology.Regions)
	slices.SortFunc(regions, func(a, b domain.Region) int { return strings.Compare(a.Name, b.Name) })
	return regions, nil
}

// GetRegion returns one region.
func (s *Service) GetRegion(ctx context.Context, caller auth.Principal, projectID, name string) (domain.Region, error) {
	if err := s.require(ctx, caller, projectID, iam.PermRegionsGet); err != nil {
		return domain.Region{}, err
	}
	return s.region(name)
}

// ListZones returns the zones of the installation.
func (s *Service) ListZones(ctx context.Context, caller auth.Principal, projectID string) ([]domain.Zone, error) {
	if err := s.require(ctx, caller, projectID, iam.PermZonesList); err != nil {
		return nil, err
	}
	return s.Topology.Zones(), nil
}

// GetZone returns one zone.
func (s *Service) GetZone(ctx context.Context, caller auth.Principal, projectID, name string) (domain.Zone, error) {
	if err := s.require(ctx, caller, projectID, iam.PermZonesGet); err != nil {
		return domain.Zone{}, err
	}
	zone, found := s.Topology.Zone(name)
	if !found {
		return domain.Zone{}, apierror.New(apierror.NotFound, "zone %q not found", name)
	}
	return zone, nil
}

func operationRef(verb operation.Verb, kind string, meta domain.Meta, region string) operation.Ref {
	ref := operation.Ref{Verb: verb, Kind: kind, Namespace: meta.ProjectID, Name: domain.ObjectKey(region, meta.Name), UID: meta.UID}
	if verb == operation.VerbUpdate {
		ref.Generation = meta.Generation
	}
	return ref
}

// Operation is a polled Compute operation and what it targets. Region holds the location of
// the target, a region or a zone.
type Operation struct {
	Ref        operation.Ref
	State      operation.State
	Collection domain.Collection
	Region     string
	Name       string
}

type operationTarget struct {
	collection domain.Collection
	permission string
	// meta reads the target; found is false when it does not exist.
	meta func(ctx context.Context, s *Service, projectID, region, name string) (domain.Meta, error)
}

func metaOf[T any](store func(*Service) Store[T], meta func(T) domain.Meta) func(context.Context, *Service, string, string, string) (domain.Meta, error) {
	return func(ctx context.Context, s *Service, projectID, region, name string) (domain.Meta, error) {
		resource, err := store(s).Get(ctx, projectID, region, name)
		return meta(resource), err
	}
}

var operationTargets = map[string]operationTarget{
	KindNetwork: {domain.Networks, iam.PermNetworksGet,
		metaOf(func(s *Service) Store[domain.Network] { return s.Networks }, func(n domain.Network) domain.Meta { return n.Meta })},
	KindSubnetwork: {domain.Subnetworks, iam.PermSubnetworksGet,
		metaOf(func(s *Service) Store[domain.Subnetwork] { return s.Subnetworks }, func(n domain.Subnetwork) domain.Meta { return n.Meta })},
	KindFirewall: {domain.Firewalls, iam.PermFirewallsGet,
		metaOf(func(s *Service) Store[domain.Firewall] { return s.Firewalls }, func(n domain.Firewall) domain.Meta { return n.Meta })},
	KindRouter: {domain.Routers, iam.PermRoutersGet,
		metaOf(func(s *Service) Store[domain.Router] { return s.Routers }, func(n domain.Router) domain.Meta { return n.Meta })},
	KindDisk: {domain.Disks, iam.PermDisksGet,
		metaOf(func(s *Service) Store[domain.Disk] { return s.Disks }, func(n domain.Disk) domain.Meta { return n.Meta })},
	KindInstance: {domain.Instances, iam.PermInstancesGet,
		metaOf(func(s *Service) Store[domain.Instance] { return s.Instances }, func(n domain.Instance) domain.Meta { return n.Meta })},
	KindAddress: {domain.Addresses, iam.PermAddressesGet,
		metaOf(func(s *Service) Store[domain.Address] { return s.Addresses }, func(n domain.Address) domain.Meta { return n.Meta })},
	KindGlobalAddress: {domain.GlobalAddresses, iam.PermGlobalAddressesGet,
		metaOf(func(s *Service) Store[domain.GlobalAddress] { return s.GlobalAddresses }, func(n domain.GlobalAddress) domain.Meta { return n.Meta })},
	// Removing the peering of a network deletes its connection, which bears the network's name.
	KindConnection: {domain.Networks, iam.PermNetworksGet,
		metaOf(func(s *Service) Store[servicenetworking.Connection] { return s.Connections }, func(n servicenetworking.Connection) domain.Meta { return n.Meta })},
}

// CollectionOf returns the collection of the resources an operation of the given kind targets.
func CollectionOf(kind string) domain.Collection { return operationTargets[kind].collection }

// GetOperation polls an operation issued in the given project, scope (global, regions or zones)
// and location (the region or zone, "" for global). The caller must be allowed to read the
// resource the operation targets.
func (s *Service) GetOperation(ctx context.Context, caller auth.Principal, projectID, scope, region, id string) (Operation, error) {
	notFound := apierror.New(apierror.NotFound, "operation not found")
	ref, err := operation.Decode(id)
	if err != nil {
		return Operation{}, err
	}
	target, known := operationTargets[ref.Kind]
	targetRegion, name := domain.SplitObjectKey(ref.Name)
	if !known || ref.Namespace != projectID || targetRegion != region || target.collection.Scope() != scope {
		return Operation{}, notFound
	}
	if err := s.require(ctx, caller, projectID, target.permission); err != nil {
		return Operation{}, err
	}
	meta, err := target.meta(ctx, s, projectID, region, name)
	exists := err == nil
	if err != nil && !apierror.Is(err, apierror.NotFound) {
		return Operation{}, err
	}
	snapshot := operation.Snapshot{Exists: exists, UID: meta.UID, Ready: meta.Ready, ObservedGeneration: meta.ObservedGeneration}
	if meta.Failure != "" {
		snapshot.Failure = apierror.New(apierror.FailedPrecondition, "%s", meta.Failure)
	}
	state, err := operation.Derive(ref, snapshot)
	if err != nil {
		return Operation{}, err
	}
	return Operation{Ref: ref, State: state, Collection: target.collection, Region: region, Name: name}, nil
}

func sortByName[T any](items []T, name func(T) string) {
	slices.SortFunc(items, func(a, b T) int { return strings.Compare(name(a), name(b)) })
}
