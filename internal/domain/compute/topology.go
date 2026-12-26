package compute

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// Region is a region of the installation.
type Region struct {
	Name  string
	Zones []string
	// AutoSubnetRange is the range an auto mode network gets in this region.
	AutoSubnetRange netip.Prefix
}

// Zone is a zone and the region it belongs to.
type Zone struct {
	Name   string
	Region string
}

// Quotas bound how many resources of each kind one project may hold. Every network is a
// router in the cluster's shared network, and every NAT takes an address from a shared pool.
type Quotas struct {
	Networks    int
	Subnetworks int
	Firewalls   int
	Routers     int
	Disks       int
	// DiskSizeGB bounds the total size of the disks of a project.
	DiskSizeGB int
	Instances  int
	// CPUs bounds the total of the vCPUs of the instances of a project, stopped ones included.
	CPUs int
	// StaticAddresses bounds the external addresses a project reserves, and InUseAddresses the
	// external addresses its instances hold: both come from the cluster's external network.
	StaticAddresses int
	InUseAddresses  int
	// GlobalInternalAddresses bounds the internal ranges a project reserves for VPC peering.
	GlobalInternalAddresses int
}

// DefaultQuotas are the quotas of an installation that sets none.
var DefaultQuotas = Quotas{Networks: 15, Subnetworks: 100, Firewalls: 200, Routers: 10, Disks: 100, DiskSizeGB: 500, Instances: 20, CPUs: 24,
	StaticAddresses: 8, InUseAddresses: 8, GlobalInternalAddresses: 10,
}

// orDefaults replaces the quotas left at zero by their defaults.
func (q Quotas) orDefaults() Quotas {
	pick := func(configured, fallback int) int {
		if configured == 0 {
			return fallback
		}
		return configured
	}
	return Quotas{
		Networks: pick(q.Networks, DefaultQuotas.Networks), Subnetworks: pick(q.Subnetworks, DefaultQuotas.Subnetworks),
		Firewalls: pick(q.Firewalls, DefaultQuotas.Firewalls), Routers: pick(q.Routers, DefaultQuotas.Routers),
		Disks: pick(q.Disks, DefaultQuotas.Disks), DiskSizeGB: pick(q.DiskSizeGB, DefaultQuotas.DiskSizeGB),
		Instances: pick(q.Instances, DefaultQuotas.Instances), CPUs: pick(q.CPUs, DefaultQuotas.CPUs),
		StaticAddresses:         pick(q.StaticAddresses, DefaultQuotas.StaticAddresses),
		InUseAddresses:          pick(q.InUseAddresses, DefaultQuotas.InUseAddresses),
		GlobalInternalAddresses: pick(q.GlobalInternalAddresses, DefaultQuotas.GlobalInternalAddresses),
	}
}

// CheckQuota refuses one more resource of a kind when a project holds its quota of them.
func CheckQuota(kind string, held, quota int) error {
	if held >= quota {
		return apierror.New(apierror.ResourceExhausted, "quota exceeded: a project holds at most %d %s on this installation", quota, kind)
	}
	return nil
}

// Topology is what an installation says about itself: the locations it exposes and how its
// networks are backed.
type Topology struct {
	Regions []Region
	// ReservedRanges are ranges the cluster uses itself; no subnetwork may overlap them.
	ReservedRanges []netip.Prefix
	// NetworkBackend reports whether the cluster can back networks at all.
	NetworkBackend bool
	// ExternalSubnet names the cluster network NAT and external addresses come from; empty when
	// there is none.
	ExternalSubnet string
	// PeeringEndpointRange is the link-local block the peerings of private services access take
	// their /30 endpoints from; read it through EffectivePeeringEndpointRange.
	PeeringEndpointRange netip.Prefix
	// Quotas are the per-project quotas as configured; read them through EffectiveQuotas.
	Quotas Quotas
	// Catalog holds the machine types, disk types and images, and the compute backend switch.
	Catalog Catalog
	// DNSServers are the resolvers handed to instances; read them through EffectiveDNSServers.
	DNSServers []netip.Addr
}

// DefaultDNSServers are the resolvers of an installation that names none: instances sit outside
// the cluster network and cannot use the cluster's own.
var DefaultDNSServers = []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("8.8.8.8")}

// EffectiveDNSServers returns the resolvers handed to instances, default applied.
func (t Topology) EffectiveDNSServers() []netip.Addr {
	if len(t.DNSServers) == 0 {
		return DefaultDNSServers
	}
	return t.DNSServers
}

// InstancesServed reports whether the installation can run instances, which need a disk from
// the compute backend and an interface from the network backend.
func (t Topology) InstancesServed() bool { return t.Catalog.Enabled && t.NetworkBackend }

// DefaultPeeringEndpointRange is the peering endpoint block of an installation that sets none.
var DefaultPeeringEndpointRange = netip.MustParsePrefix("169.254.128.0/17")

// linkLocal holds every peering endpoint block.
var linkLocal = netip.MustParsePrefix("169.254.0.0/16")

// maxPeeringEndpointBits is the smallest peering endpoint block, as a prefix length.
const maxPeeringEndpointBits = 24

// EffectivePeeringEndpointRange returns the peering endpoint block, default applied.
func (t Topology) EffectivePeeringEndpointRange() netip.Prefix {
	if !t.PeeringEndpointRange.IsValid() {
		return DefaultPeeringEndpointRange
	}
	return t.PeeringEndpointRange
}

// EffectiveQuotas returns the per-project quotas, defaults applied.
func (t Topology) EffectiveQuotas() Quotas { return t.Quotas.orDefaults() }

type topologyFile struct {
	Regions []struct {
		Name            string   `json:"name"`
		Zones           []string `json:"zones"`
		AutoSubnetRange string   `json:"autoSubnetCidr"`
	} `json:"regions"`
	ReservedRanges []string `json:"reservedRanges"`
	NetworkBackend struct {
		Enabled              bool   `json:"enabled"`
		ExternalSubnet       string `json:"externalSubnet"`
		PeeringEndpointRange string `json:"peeringEndpointRange"`
	} `json:"networkBackend"`
	Quotas struct {
		Networks    int `json:"networks"`
		Subnetworks int `json:"subnetworks"`
		Firewalls   int `json:"firewalls"`
		Routers     int `json:"routers"`
		Disks       int `json:"disks"`
		DiskSizeGB  int `json:"totalDiskSizeGb"`
		Instances   int `json:"instances"`
		CPUs        int `json:"cpus"`
		Static      int `json:"staticAddresses"`
		InUse       int `json:"inUseAddresses"`
		GlobalInt   int `json:"globalInternalAddresses"`
	} `json:"quotas"`
	Compute struct {
		DNSServers []string `json:"dnsServers"`
	} `json:"compute"`
	ComputeBackend struct {
		Enabled bool `json:"enabled"`
	} `json:"computeBackend"`
	MachineTypes []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		CPUs        int    `json:"guestCpus"`
		MemoryMB    int    `json:"memoryMb"`
		SharedCPU   bool   `json:"sharedCpu"`
	} `json:"machineTypes"`
	DiskTypes []struct {
		Name         string `json:"name"`
		Description  string `json:"description"`
		StorageClass string `json:"storageClass"`
		Expandable   bool   `json:"expandable"`
	} `json:"diskTypes"`
	Images []struct {
		Project      string `json:"project"`
		Name         string `json:"name"`
		Family       string `json:"family"`
		Description  string `json:"description"`
		Architecture string `json:"architecture"`
		SizeGB       int64  `json:"diskSizeGb"`
		URL          string `json:"url"`
		Checksum     string `json:"checksum"`
	} `json:"images"`
	MaxDiskSizeGB int64 `json:"maxDiskSizeGb"`
}

func (f topologyFile) catalog() Catalog {
	catalog := Catalog{Enabled: f.ComputeBackend.Enabled, MaxDiskSizeGB: f.MaxDiskSizeGB}
	for _, m := range f.MachineTypes {
		catalog.MachineTypes = append(catalog.MachineTypes, MachineType{
			Name: m.Name, Description: m.Description, CPUs: m.CPUs, MemoryMB: m.MemoryMB, SharedCPU: m.SharedCPU,
		})
	}
	for _, d := range f.DiskTypes {
		catalog.DiskTypes = append(catalog.DiskTypes, DiskType{
			Name: d.Name, Description: d.Description, StorageClass: d.StorageClass, Expandable: d.Expandable,
		})
	}
	for _, i := range f.Images {
		architecture := i.Architecture
		if architecture == "" {
			architecture = ArchitectureX86
		}
		catalog.Images = append(catalog.Images, Image{
			Project: i.Project, Name: i.Name, Family: i.Family, Description: i.Description,
			Architecture: architecture, SizeGB: i.SizeGB, URL: i.URL, Checksum: i.Checksum,
		})
	}
	return catalog
}

// ParseTopology reads and validates the JSON configuration of an installation.
func ParseTopology(raw []byte) (Topology, error) {
	var file topologyFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return Topology{}, fmt.Errorf("the configuration is not valid JSON: %w", err)
	}
	topology := Topology{
		NetworkBackend: file.NetworkBackend.Enabled, ExternalSubnet: file.NetworkBackend.ExternalSubnet,
		Quotas: Quotas{
			Networks: file.Quotas.Networks, Subnetworks: file.Quotas.Subnetworks,
			Firewalls: file.Quotas.Firewalls, Routers: file.Quotas.Routers,
			Disks: file.Quotas.Disks, DiskSizeGB: file.Quotas.DiskSizeGB,
			Instances: file.Quotas.Instances, CPUs: file.Quotas.CPUs,
			StaticAddresses: file.Quotas.Static, InUseAddresses: file.Quotas.InUse,
			GlobalInternalAddresses: file.Quotas.GlobalInt,
		},
		Catalog: file.catalog(),
	}
	if raw := file.NetworkBackend.PeeringEndpointRange; raw != "" {
		endpoints, err := parseConfiguredRange(raw)
		if err != nil {
			return Topology{}, fmt.Errorf("networkBackend.peeringEndpointRange: %w", err)
		}
		topology.PeeringEndpointRange = endpoints
	}
	for _, raw := range file.Compute.DNSServers {
		server, err := netip.ParseAddr(raw)
		if err != nil || !server.Is4() {
			return Topology{}, fmt.Errorf("compute.dnsServers: %q is not an IPv4 address", raw)
		}
		topology.DNSServers = append(topology.DNSServers, server)
	}
	for _, region := range file.Regions {
		autoRange, err := parseConfiguredRange(region.AutoSubnetRange)
		if err != nil {
			return Topology{}, fmt.Errorf("region %q: autoSubnetCidr: %w", region.Name, err)
		}
		topology.Regions = append(topology.Regions, Region{Name: region.Name, Zones: region.Zones, AutoSubnetRange: autoRange})
	}
	for _, reserved := range file.ReservedRanges {
		prefix, err := parseConfiguredRange(reserved)
		if err != nil {
			return Topology{}, fmt.Errorf("reservedRanges: %w", err)
		}
		topology.ReservedRanges = append(topology.ReservedRanges, prefix)
	}
	return topology, topology.Validate()
}

func parseConfiguredRange(raw string) (netip.Prefix, error) {
	prefix, err := netip.ParsePrefix(raw)
	if err != nil || !prefix.Addr().Is4() || prefix != prefix.Masked() {
		return netip.Prefix{}, fmt.Errorf("%q is not an IPv4 range written at its network address", raw)
	}
	return prefix, nil
}

// Validate checks that the topology is usable.
func (t Topology) Validate() error {
	if len(t.Regions) == 0 {
		return errors.New("the configuration names no region")
	}
	if t.NetworkBackend && len(t.ReservedRanges) == 0 {
		return errors.New("with the network backend enabled, reservedRanges must name the ranges of the cluster (pods, services, external network)")
	}
	if min(t.Quotas.Networks, t.Quotas.Subnetworks, t.Quotas.Firewalls, t.Quotas.Routers, t.Quotas.Disks, t.Quotas.DiskSizeGB,
		t.Quotas.Instances, t.Quotas.CPUs, t.Quotas.StaticAddresses, t.Quotas.InUseAddresses, t.Quotas.GlobalInternalAddresses) < 0 {
		return errors.New("a quota cannot be negative")
	}
	if endpoints := t.EffectivePeeringEndpointRange(); !linkLocal.Contains(endpoints.Addr()) || endpoints.Bits() < linkLocal.Bits() ||
		endpoints.Bits() > maxPeeringEndpointBits {
		return fmt.Errorf("networkBackend.peeringEndpointRange %s must be a block of %s, /%d or larger", endpoints, linkLocal, maxPeeringEndpointBits)
	}
	if err := t.Catalog.Validate(); err != nil {
		return err
	}
	seenZones := map[string]bool{}
	for i, region := range t.Regions {
		if !ValidName(region.Name) {
			return fmt.Errorf("region name %q is invalid", region.Name)
		}
		if slices.ContainsFunc(t.Regions[:i], func(other Region) bool { return other.Name == region.Name }) {
			return fmt.Errorf("region %q is listed twice", region.Name)
		}
		if len(region.Zones) == 0 {
			return fmt.Errorf("region %q has no zone", region.Name)
		}
		for _, zone := range region.Zones {
			if !ValidName(zone) || !strings.HasPrefix(zone, region.Name+"-") {
				return fmt.Errorf("zone %q must be named %s-<suffix>", zone, region.Name)
			}
			if seenZones[zone] {
				return fmt.Errorf("zone %q is listed twice", zone)
			}
			seenZones[zone] = true
		}
		if err := checkSubnetSize(region.AutoSubnetRange); err != nil {
			return fmt.Errorf("region %q: auto mode range %s: %w", region.Name, region.AutoSubnetRange, err)
		}
		for _, other := range t.Regions[:i] {
			if other.AutoSubnetRange.Overlaps(region.AutoSubnetRange) {
				return fmt.Errorf("auto mode range %s of region %q overlaps the one of region %q",
					region.AutoSubnetRange, region.Name, other.Name)
			}
		}
		if reserved, overlaps := t.reservedOverlap(region.AutoSubnetRange); overlaps {
			return fmt.Errorf("auto mode range %s of region %q overlaps the reserved range %s",
				region.AutoSubnetRange, region.Name, reserved)
		}
	}
	return nil
}

func (t Topology) reservedOverlap(prefix netip.Prefix) (netip.Prefix, bool) {
	for _, reserved := range t.ReservedRanges {
		if reserved.Overlaps(prefix) {
			return reserved, true
		}
	}
	return netip.Prefix{}, false
}

// Region finds a region by name.
func (t Topology) Region(name string) (Region, bool) {
	for _, region := range t.Regions {
		if region.Name == name {
			return region, true
		}
	}
	return Region{}, false
}

// Zones returns every zone, ordered by name.
func (t Topology) Zones() []Zone {
	var zones []Zone
	for _, region := range t.Regions {
		for _, zone := range region.Zones {
			zones = append(zones, Zone{Name: zone, Region: region.Name})
		}
	}
	slices.SortFunc(zones, func(a, b Zone) int { return strings.Compare(a.Name, b.Name) })
	return zones
}

// Zone finds a zone by name.
func (t Topology) Zone(name string) (Zone, bool) {
	for _, zone := range t.Zones() {
		if zone.Name == name {
			return zone, true
		}
	}
	return Zone{}, false
}
