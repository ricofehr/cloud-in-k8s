package compute

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/ricofehr/gcp-in-k8s/internal/domain/apierror"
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
}

// DefaultQuotas are the quotas of an installation that sets none.
var DefaultQuotas = Quotas{Networks: 15, Subnetworks: 100, Firewalls: 200, Routers: 10}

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
	// ExternalSubnet names the cluster network NAT addresses come from; empty when there is none.
	ExternalSubnet string
	// Quotas are the per-project quotas as configured; read them through EffectiveQuotas.
	Quotas Quotas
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
		Enabled        bool   `json:"enabled"`
		ExternalSubnet string `json:"externalSubnet"`
	} `json:"networkBackend"`
	Quotas struct {
		Networks    int `json:"networks"`
		Subnetworks int `json:"subnetworks"`
		Firewalls   int `json:"firewalls"`
		Routers     int `json:"routers"`
	} `json:"quotas"`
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
		},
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
	if min(t.Quotas.Networks, t.Quotas.Subnetworks, t.Quotas.Firewalls, t.Quotas.Routers) < 0 {
		return errors.New("a quota cannot be negative")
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
