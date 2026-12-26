package compute

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestPrepareGlobalAddress(t *testing.T) {
	valid := func() GlobalAddress {
		return GlobalAddress{Meta: Meta{Name: "sql-range"}, Network: "net-a", PrefixLength: 16, Requested: netip.MustParseAddr("10.60.0.0")}
	}
	address := valid()
	if err := PrepareGlobalAddress(&address); err != nil {
		t.Fatalf("valid range: %v", err)
	}
	automatic := valid()
	automatic.Requested = netip.Addr{}
	if err := PrepareGlobalAddress(&automatic); err != nil {
		t.Errorf("range without an address: %v", err)
	}
	for name, change := range map[string]func(*GlobalAddress){
		"bad name":        func(a *GlobalAddress) { a.Name = "Sql" },
		"missing network": func(a *GlobalAddress) { a.Network = "" },
		"prefix 28":       func(a *GlobalAddress) { a.PrefixLength = 28 },
		"prefix 7":        func(a *GlobalAddress) { a.PrefixLength = 7 },
		"host bits":       func(a *GlobalAddress) { a.Requested = netip.MustParseAddr("10.60.0.1") },
		"special range":   func(a *GlobalAddress) { a.Requested, a.PrefixLength = netip.MustParseAddr("169.254.0.0"), 16 },
		"IPv6":            func(a *GlobalAddress) { a.Requested = netip.MustParseAddr("fd00::") },
		"bad label":       func(a *GlobalAddress) { a.Labels = map[string]string{"Bad": "x"} },
	} {
		address := valid()
		change(&address)
		if err := PrepareGlobalAddress(&address); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%s: got %v, want INVALID_ARGUMENT", name, err)
		}
	}
}

func TestCheckGlobalRange(t *testing.T) {
	topology := Topology{ReservedRanges: []netip.Prefix{netip.MustParsePrefix("10.244.0.0/16")}}
	subnetworks := []Subnetwork{{Meta: Meta{Name: "subnet-a"}, Range: netip.MustParsePrefix("10.0.0.0/24")}}
	ranges := []GlobalAddress{
		{Meta: Meta{Name: "range-a"}, PrefixLength: 16, Range: netip.MustParsePrefix("10.60.0.0/16")},
		{Meta: Meta{Name: "range-b"}, PrefixLength: 20, Requested: netip.MustParseAddr("10.70.0.0")},
	}
	for candidate, want := range map[string]string{
		"10.0.0.0/16":    `subnetwork "subnet-a"`,
		"10.60.128.0/17": `global address "range-a"`,
		"10.70.0.0/24":   `global address "range-b"`,
		"10.244.0.0/20":  "reserves",
	} {
		err := topology.CheckGlobalRange(netip.MustParsePrefix(candidate), "", subnetworks, ranges)
		if !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want a refusal naming %s", candidate, err, want)
		}
	}
	if err := topology.CheckGlobalRange(netip.MustParsePrefix("10.60.0.0/16"), "range-a", subnetworks, ranges); err != nil {
		t.Errorf("a range checked against itself: %v", err)
	}
	if err := topology.CheckGlobalRange(netip.MustParsePrefix("10.61.0.0/16"), "", subnetworks, ranges); err != nil {
		t.Errorf("a free block: %v", err)
	}
	err := topology.CheckSubnetworkRange(netip.MustParsePrefix("10.60.1.0/24"), subnetworks, ranges)
	if !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), `global address "range-a"`) {
		t.Errorf("subnetwork over a peering range: got %v", err)
	}
}

func TestPickGlobalRange(t *testing.T) {
	topology := Topology{ReservedRanges: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/16")}}
	subnetworks := []Subnetwork{{Range: netip.MustParsePrefix("10.1.0.0/24")}}
	ranges := []GlobalAddress{{PrefixLength: 20, Range: netip.MustParsePrefix("10.1.16.0/20")}}
	picked, err := topology.PickGlobalRange(20, subnetworks, ranges)
	if err != nil || picked != netip.MustParsePrefix("10.1.32.0/20") {
		t.Errorf("picked %v, %v; want 10.1.32.0/20", picked, err)
	}
	full := Topology{ReservedRanges: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}
	if picked, err := full.PickGlobalRange(12, nil, nil); err != nil || picked != netip.MustParsePrefix("172.16.0.0/12") {
		t.Errorf("second pool: %v, %v", picked, err)
	}
	full.ReservedRanges = append(full.ReservedRanges, netip.MustParsePrefix("172.16.0.0/12"))
	if _, err := full.PickGlobalRange(24, nil, nil); !apierror.Is(err, apierror.ResourceExhausted) {
		t.Errorf("no room: got %v", err)
	}
}

func TestFirstFreeBlock(t *testing.T) {
	pool := netip.MustParsePrefix("10.60.0.0/16")
	taken := []netip.Prefix{netip.MustParsePrefix("10.60.0.0/30"), netip.MustParsePrefix("10.60.0.8/29")}
	for bits, want := range map[int]string{30: "10.60.0.4/30", 29: "10.60.0.16/29", 24: "10.60.1.0/24", 16: ""} {
		got, found := FirstFreeBlock(pool, bits, taken)
		if want == "" && found || want != "" && got.String() != want {
			t.Errorf("/%d: got %v %v, want %q", bits, got, found, want)
		}
	}
	if _, found := FirstFreeBlock(pool, 8, nil); found {
		t.Error("a block larger than its pool")
	}
}

func TestGlobalAddressQuota(t *testing.T) {
	quotas := Quotas{GlobalInternalAddresses: 2}
	if err := CheckGlobalAddressQuota(quotas, make([]GlobalAddress, 1)); err != nil {
		t.Errorf("below the quota: %v", err)
	}
	if err := CheckGlobalAddressQuota(quotas, make([]GlobalAddress, 2)); !apierror.Is(err, apierror.ResourceExhausted) {
		t.Errorf("at the quota: %v", err)
	}
	if (GlobalAddress{}).Status() != AddressReserving || (GlobalAddress{Range: netip.MustParsePrefix("10.0.0.0/16")}).Status() != AddressReserved {
		t.Error("statuses of a global address")
	}
}
