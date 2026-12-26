package compute

import (
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestValidateName(t *testing.T) {
	for _, name := range []string{"a", "net-a", "n1", strings.Repeat("a", 63)} {
		if err := ValidateName(name); err != nil {
			t.Errorf("%q refused: %v", name, err)
		}
	}
	for _, name := range []string{"", "Net_A", "1net", "net-", "net.a", strings.Repeat("a", 64)} {
		if err := ValidateName(name); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%q: got %v, want INVALID_ARGUMENT", name, err)
		}
	}
}

func TestParseReference(t *testing.T) {
	cases := []struct {
		raw        string
		collection Collection
		want       Reference
	}{
		{"net-a", Networks, Reference{Name: "net-a"}},
		{"global/networks/net-a", Networks, Reference{Name: "net-a"}},
		{"projects/demo-project/global/networks/net-a", Networks, Reference{Name: "net-a"}},
		{"https://cloud.example.test/compute/v1/projects/demo-project/global/networks/net-a", Networks, Reference{Name: "net-a"}},
		{"https://www.googleapis.com/compute/v1/projects/demo-project/regions/r1/subnetworks/sub-a", Subnetworks, Reference{Region: "r1", Name: "sub-a"}},
		{"regions/r2/subnetworks/sub-a", Subnetworks, Reference{Region: "r2", Name: "sub-a"}},
		{"regions/r1/addresses/web", Addresses, Reference{Region: "r1", Name: "web"}},
		{"sub-a", Subnetworks, Reference{Region: "r1", Name: "sub-a"}},
		{"disk-a", Disks, Reference{Region: "r1", Name: "disk-a"}},
		{"zones/r2-a/disks/disk-a", Disks, Reference{Region: "r2-a", Name: "disk-a"}},
		{"projects/demo-project/zones/r2-a/disks/disk-a", Disks, Reference{Region: "r2-a", Name: "disk-a"}},
		{"https://cloud.example.test/compute/v1/projects/demo-project/zones/r2-a/instances/vm-a", Instances, Reference{Region: "r2-a", Name: "vm-a"}},
	}
	for _, tc := range cases {
		got, err := ParseReference(tc.raw, tc.collection, "demo-project", "r1")
		if err != nil || got != tc.want {
			t.Errorf("%s: got %+v, %v; want %+v", tc.raw, got, err, tc.want)
		}
	}
	for _, raw := range []string{
		"", "global/firewalls/net-a", "regions/r1/networks/net-a", "global/networks/Net_A", "projects/demo-project",
		"https://cloud.example.test/networks/net-a", "global/networks/net-a/extra",
	} {
		if _, err := ParseReference(raw, Networks, "demo-project", "r1"); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%q: got %v, want INVALID_ARGUMENT", raw, err)
		}
	}
	for _, raw := range []string{"regions/r1/disks/disk-a", "global/disks/disk-a", "zones/r1-a/instances/disk-a", "zones/R1/disks/disk-a"} {
		if _, err := ParseReference(raw, Disks, "demo-project", "r1-a"); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%q: got %v, want INVALID_ARGUMENT", raw, err)
		}
	}
	if Disks.Scope() != ScopeZones || Instances.Scope() != ScopeZones || Subnetworks.Scope() != ScopeRegions || Networks.Scope() != ScopeGlobal {
		t.Error("collections report the wrong scope")
	}
	_, err := ParseReference("projects/other-project/global/networks/net-a", Networks, "demo-project", "r1")
	if !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), "another project") {
		t.Errorf("cross-project reference: got %v", err)
	}
}

const validTopology = `{"regions":[{"name":"us-central1","zones":["us-central1-a","us-central1-b"],"autoSubnetCidr":"10.128.0.0/20"},
{"name":"europe-west1","zones":["europe-west1-b"],"autoSubnetCidr":"10.132.0.0/20"}],
"reservedRanges":["10.244.0.0/16"],"networkBackend":{"enabled":true,"externalSubnet":"external"}}`

func TestParseTopology(t *testing.T) {
	topology, err := ParseTopology([]byte(validTopology))
	if err != nil {
		t.Fatal(err)
	}
	if !topology.NetworkBackend || topology.ExternalSubnet != "external" || len(topology.Regions) != 2 {
		t.Errorf("unexpected topology %+v", topology)
	}
	region, found := topology.Region("us-central1")
	if !found || region.AutoSubnetRange != netip.MustParsePrefix("10.128.0.0/20") {
		t.Errorf("region lookup: %+v, %v", region, found)
	}
	wantZones := []Zone{{"europe-west1-b", "europe-west1"}, {"us-central1-a", "us-central1"}, {"us-central1-b", "us-central1"}}
	if got := topology.Zones(); !reflect.DeepEqual(got, wantZones) {
		t.Errorf("zones: %+v", got)
	}
	if zone, found := topology.Zone("us-central1-b"); !found || zone.Region != "us-central1" {
		t.Errorf("zone lookup: %+v, %v", zone, found)
	}
	if _, found := topology.Zone("mars-1-a"); found {
		t.Error("unknown zone found")
	}
}

func TestQuotas(t *testing.T) {
	defaults, err := ParseTopology([]byte(validTopology))
	if err != nil || defaults.EffectiveQuotas() != DefaultQuotas {
		t.Errorf("quotas of a configuration that sets none: %+v, %v", defaults.EffectiveQuotas(), err)
	}
	withQuotas := strings.Replace(validTopology, `"reservedRanges"`, `"quotas":{"networks":3,"routers":1},"reservedRanges"`, 1)
	configured, err := ParseTopology([]byte(withQuotas))
	want := DefaultQuotas
	want.Networks, want.Routers = 3, 1
	if err != nil || configured.EffectiveQuotas() != want {
		t.Errorf("configured quotas: %+v, %v", configured.EffectiveQuotas(), err)
	}
	if DefaultQuotas.Instances != 20 || DefaultQuotas.CPUs != 24 {
		t.Errorf("default instance quotas: %+v", DefaultQuotas)
	}
	withInstances := strings.Replace(validTopology, `"reservedRanges"`, `"quotas":{"instances":2,"cpus":4},"reservedRanges"`, 1)
	if limited, err := ParseTopology([]byte(withInstances)); err != nil || limited.EffectiveQuotas().Instances != 2 || limited.EffectiveQuotas().CPUs != 4 {
		t.Errorf("instance quotas: %+v, %v", limited.EffectiveQuotas(), err)
	}
	if DefaultQuotas.StaticAddresses != 8 || DefaultQuotas.InUseAddresses != 8 {
		t.Errorf("default address quotas: %+v", DefaultQuotas)
	}
	withAddresses := strings.Replace(validTopology, `"reservedRanges"`, `"quotas":{"staticAddresses":2,"inUseAddresses":3},"reservedRanges"`, 1)
	if limited, err := ParseTopology([]byte(withAddresses)); err != nil || limited.EffectiveQuotas().StaticAddresses != 2 || limited.EffectiveQuotas().InUseAddresses != 3 {
		t.Errorf("address quotas: %+v, %v", limited.EffectiveQuotas(), err)
	}
	if DefaultQuotas.GlobalInternalAddresses != 10 {
		t.Errorf("default global internal address quota: %+v", DefaultQuotas)
	}
	withRanges := strings.Replace(validTopology, `"reservedRanges"`, `"quotas":{"globalInternalAddresses":2},"reservedRanges"`, 1)
	if limited, err := ParseTopology([]byte(withRanges)); err != nil || limited.EffectiveQuotas().GlobalInternalAddresses != 2 {
		t.Errorf("global internal address quota: %+v, %v", limited.EffectiveQuotas(), err)
	}
	if err := CheckQuota("networks", 2, 3); err != nil {
		t.Errorf("below the quota: %v", err)
	}
	if err := CheckQuota("networks", 3, 3); !apierror.Is(err, apierror.ResourceExhausted) || !strings.Contains(err.Error(), "3 networks") {
		t.Errorf("at the quota: got %v", err)
	}
}

func TestPeeringEndpointRange(t *testing.T) {
	defaults, err := ParseTopology([]byte(validTopology))
	if err != nil || defaults.EffectivePeeringEndpointRange() != netip.MustParsePrefix("169.254.128.0/17") {
		t.Errorf("default peering endpoint block: %v, %v", defaults.EffectivePeeringEndpointRange(), err)
	}
	with := func(block string) string {
		return strings.Replace(validTopology, `"externalSubnet":"external"`, `"externalSubnet":"external","peeringEndpointRange":"`+block+`"`, 1)
	}
	if configured, err := ParseTopology([]byte(with("169.254.10.0/24"))); err != nil ||
		configured.EffectivePeeringEndpointRange() != netip.MustParsePrefix("169.254.10.0/24") {
		t.Errorf("configured peering endpoint block: %v, %v", configured.EffectivePeeringEndpointRange(), err)
	}
	for _, block := range []string{"10.0.0.0/24", "169.254.10.0/25", "169.0.0.0/8", "169.254.10.1/24", "x"} {
		if _, err := ParseTopology([]byte(with(block))); err == nil || !strings.Contains(err.Error(), "peeringEndpointRange") {
			t.Errorf("peering endpoint block %s: got %v", block, err)
		}
	}
}

func TestParseTopologyRejects(t *testing.T) {
	region := func(name, zones, cidr string) string {
		return `{"name":"` + name + `","zones":[` + zones + `],"autoSubnetCidr":"` + cidr + `"}`
	}
	for name, raw := range map[string]string{
		"not json":           `regions:`,
		"no region":          `{"regions":[]}`,
		"region twice":       `{"regions":[` + region("r1", `"r1-a"`, "10.0.0.0/20") + `,` + region("r1", `"r1-b"`, "10.1.0.0/20") + `]}`,
		"no zone":            `{"regions":[` + region("r1", ``, "10.0.0.0/20") + `]}`,
		"zone twice":         `{"regions":[` + region("r1", `"r1-a","r1-a"`, "10.0.0.0/20") + `]}`,
		"zone of elsewhere":  `{"regions":[` + region("r1", `"r2-a"`, "10.0.0.0/20") + `]}`,
		"invalid range":      `{"regions":[` + region("r1", `"r1-a"`, "10.0.0.1/20") + `]}`,
		"ipv6 range":         `{"regions":[` + region("r1", `"r1-a"`, "fd00::/64") + `]}`,
		"range too small":    `{"regions":[` + region("r1", `"r1-a"`, "10.0.0.0/30") + `]}`,
		"shared auto range":  `{"regions":[` + region("r1", `"r1-a"`, "10.0.0.0/20") + `,` + region("r2", `"r2-a"`, "10.0.0.0/20") + `]}`,
		"auto over reserved": `{"regions":[` + region("r1", `"r1-a"`, "10.0.0.0/20") + `],"reservedRanges":["10.0.0.0/8"]}`,
		"bad reserved":       `{"regions":[` + region("r1", `"r1-a"`, "10.0.0.0/20") + `],"reservedRanges":["nope"]}`,
		"backend unreserved": `{"regions":[` + region("r1", `"r1-a"`, "10.0.0.0/20") + `],"networkBackend":{"enabled":true}}`,
		"negative quota":     `{"regions":[` + region("r1", `"r1-a"`, "10.0.0.0/20") + `],"quotas":{"routers":-1}}`,
	} {
		if _, err := ParseTopology([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestNetworkNormalize(t *testing.T) {
	network := Network{Meta: Meta{Name: "net-a"}}
	if err := network.Normalize(); err != nil || network.RoutingMode != RoutingModeRegional || network.MTU != DefaultMTU {
		t.Errorf("defaults: %+v, %v", network, err)
	}
	global := Network{Meta: Meta{Name: "net-a"}, RoutingMode: "GLOBAL"}
	if err := global.Normalize(); !apierror.Is(err, apierror.Unimplemented) {
		t.Errorf("global routing: %v", err)
	}
	tiny := Network{Meta: Meta{Name: "net-a"}, MTU: 500}
	if err := tiny.Normalize(); !apierror.Is(err, apierror.InvalidArgument) {
		t.Errorf("mtu: %v", err)
	}
}

func TestParseRange(t *testing.T) {
	for _, raw := range []string{"10.0.0.0/8", "10.10.0.0/24", "172.16.4.248/29"} {
		if _, err := ParseRange(raw); err != nil {
			t.Errorf("%s refused: %v", raw, err)
		}
	}
	for _, raw := range []string{
		"", "10.10.0.0", "10.10.0.1/24", "10.10.0.0/30", "0.0.0.0/7", "fd00::/64", "10.10.0.0/33",
		"0.0.0.0/8", "127.0.0.0/16", "169.254.169.0/24", "224.0.0.0/24", "240.0.0.0/8",
	} {
		if _, err := ParseRange(raw); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%q: got %v, want INVALID_ARGUMENT", raw, err)
		}
	}
}

func TestCheckRange(t *testing.T) {
	topology := Topology{ReservedRanges: []netip.Prefix{netip.MustParsePrefix("10.244.0.0/16")}}
	siblings := []Subnetwork{{Meta: Meta{Name: "sub-a"}, Range: netip.MustParsePrefix("10.10.0.0/24")}}
	if err := topology.CheckRange(netip.MustParsePrefix("10.10.1.0/24"), siblings); err != nil {
		t.Errorf("free range refused: %v", err)
	}
	for name, raw := range map[string]string{"sub-a": "10.10.0.128/25", "10.244.0.0/16": "10.244.3.0/24"} {
		err := topology.CheckRange(netip.MustParsePrefix(raw), siblings)
		if !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: got %v, want an error naming %s", raw, err, name)
		}
	}
}

func TestRangeAddresses(t *testing.T) {
	prefix := netip.MustParsePrefix("10.10.0.0/24")
	if got := GatewayAddress(prefix).String(); got != "10.10.0.1" {
		t.Errorf("gateway %s", got)
	}
	if got := NATAddress(prefix).String(); got != "10.10.0.254" {
		t.Errorf("nat %s", got)
	}
	want := []netip.Addr{netip.MustParseAddr("10.10.0.1"), netip.MustParseAddr("10.10.0.254"), netip.MustParseAddr("10.10.0.255")}
	if got := ReservedAddresses(prefix); !reflect.DeepEqual(got, want) {
		t.Errorf("reserved %v", got)
	}
	if got := NATAddress(netip.MustParsePrefix("10.20.0.0/29")).String(); got != "10.20.0.6" {
		t.Errorf("nat of a /29: %s", got)
	}
}

func TestRouterValidate(t *testing.T) {
	valid := Router{Meta: Meta{Name: "router-a"}, NATs: []NAT{{Name: "nat-a", AllSubnetworks: true}}}
	if err := valid.Validate(); err != nil {
		t.Errorf("valid router refused: %v", err)
	}
	for name, router := range map[string]Router{
		"two nats":       {Meta: Meta{Name: "router-a"}, NATs: []NAT{{Name: "nat-a", AllSubnetworks: true}, {Name: "nat-b", AllSubnetworks: true}}},
		"bad nat name":   {Meta: Meta{Name: "router-a"}, NATs: []NAT{{Name: "NAT", AllSubnetworks: true}}},
		"empty list":     {Meta: Meta{Name: "router-a"}, NATs: []NAT{{Name: "nat-a"}}},
		"all and listed": {Meta: Meta{Name: "router-a"}, NATs: []NAT{{Name: "nat-a", AllSubnetworks: true, Subnetworks: []string{"sub-a"}}}},
		"bad name":       {Meta: Meta{Name: "Router"}},
	} {
		if err := router.Validate(); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%s: got %v, want INVALID_ARGUMENT", name, err)
		}
	}
}

func TestCheckSingleNAT(t *testing.T) {
	nat := []NAT{{Name: "nat-a", AllSubnetworks: true}}
	existing := []Router{
		{Meta: Meta{Name: "router-a"}, Region: "r1", Network: "net-a", NATs: nat},
		{Meta: Meta{Name: "router-b"}, Region: "r1", Network: "net-b"},
	}
	if err := CheckSingleNAT(Router{Meta: Meta{Name: "router-a"}, Region: "r1", Network: "net-a", NATs: nat}, existing); err != nil {
		t.Errorf("updating the router that holds the NAT: %v", err)
	}
	if err := CheckSingleNAT(Router{Meta: Meta{Name: "router-b"}, Region: "r1", Network: "net-b", NATs: nat}, existing); err != nil {
		t.Errorf("first NAT of another network: %v", err)
	}
	if err := CheckSingleNAT(Router{Meta: Meta{Name: "router-c"}, Region: "r1", Network: "net-a"}, existing); err != nil {
		t.Errorf("router without NAT: %v", err)
	}
	err := CheckSingleNAT(Router{Meta: Meta{Name: "router-c"}, Region: "r1", Network: "net-a", NATs: nat}, existing)
	if !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), "nat-a") {
		t.Errorf("second NAT: got %v", err)
	}
}

func TestNATCovers(t *testing.T) {
	router := Router{Region: "r1", Network: "net-a"}
	subA := Subnetwork{Meta: Meta{Name: "sub-a"}, Region: "r1", Network: "net-a"}
	subB := Subnetwork{Meta: Meta{Name: "sub-b"}, Region: "r1", Network: "net-a"}
	elsewhere := Subnetwork{Meta: Meta{Name: "sub-a"}, Region: "r2", Network: "net-a"}
	foreign := Subnetwork{Meta: Meta{Name: "sub-a"}, Region: "r1", Network: "net-b"}
	all, listed := NAT{AllSubnetworks: true}, NAT{Subnetworks: []string{"sub-a"}}
	if !all.Covers(router, subA) || !all.Covers(router, subB) || all.Covers(router, elsewhere) || all.Covers(router, foreign) {
		t.Error("all subnetworks: wrong coverage")
	}
	if !listed.Covers(router, subA) || listed.Covers(router, subB) || listed.Covers(router, foreign) {
		t.Error("listed subnetworks: wrong coverage")
	}
}

func TestDNSServers(t *testing.T) {
	defaults, err := ParseTopology([]byte(validTopology))
	if err != nil || !slices.Equal(defaults.EffectiveDNSServers(), DefaultDNSServers) {
		t.Errorf("resolvers of a configuration that names none: %v, %v", defaults.EffectiveDNSServers(), err)
	}
	with := func(servers string) string {
		return strings.Replace(validTopology, `"reservedRanges"`, `"compute":{"dnsServers":`+servers+`},"reservedRanges"`, 1)
	}
	configured, err := ParseTopology([]byte(with(`["192.0.2.53"]`)))
	if err != nil || !slices.Equal(configured.EffectiveDNSServers(), []netip.Addr{netip.MustParseAddr("192.0.2.53")}) {
		t.Errorf("configured resolvers: %v, %v", configured.EffectiveDNSServers(), err)
	}
	for _, invalid := range []string{`["dns.example.test"]`, `["2001:db8::53"]`, `[""]`} {
		if _, err := ParseTopology([]byte(with(invalid))); err == nil || !strings.Contains(err.Error(), "compute.dnsServers") {
			t.Errorf("%s: got %v, want a refusal naming compute.dnsServers", invalid, err)
		}
	}
}
