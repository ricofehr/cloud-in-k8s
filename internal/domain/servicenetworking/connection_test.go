package servicenetworking

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestCheckService(t *testing.T) {
	if err := CheckService(ServiceName); err != nil {
		t.Errorf("served producer: %v", err)
	}
	if err := CheckService("example.googleapis.com"); !apierror.Is(err, apierror.NotFound) {
		t.Errorf("unknown producer: got %v, want NOT_FOUND", err)
	}
}

func TestParseNetwork(t *testing.T) {
	network, err := ParseNetwork("projects/123456/global/networks/net-a")
	if err != nil || network != (NetworkName{ProjectNumber: 123456, Network: "net-a"}) || network.String() != "projects/123456/global/networks/net-a" {
		t.Errorf("parsed %+v, %v", network, err)
	}
	for _, raw := range []string{"", "net-a", "projects/demo/global/networks/net-a", "projects/0/global/networks/net-a",
		"projects/1/regions/networks/net-a", "projects/1/global/subnetworks/net-a", "projects/1/global/networks/Net"} {
		if _, err := ParseNetwork(raw); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%q: got %v, want INVALID_ARGUMENT", raw, err)
		}
	}
}

func TestCheckRanges(t *testing.T) {
	if err := CheckRanges([]string{"a", "b"}); err != nil {
		t.Errorf("two ranges: %v", err)
	}
	for _, ranges := range [][]string{nil, {"a", "a"}} {
		if err := CheckRanges(ranges); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%v: got %v", ranges, err)
		}
	}
}

func TestCreateAgain(t *testing.T) {
	existing := Connection{ReservedRanges: []string{"sql-range", "more"}}
	if err := CheckCreateAgain(existing, []string{"more", "sql-range"}); err != nil {
		t.Errorf("same ranges: %v", err)
	}
	err := CheckCreateAgain(existing, []string{"other-range"})
	if !apierror.Is(err, apierror.FailedPrecondition) || !strings.Contains(err.Error(), "Please use UpdateConnection") {
		t.Errorf("other ranges: %v", err)
	}
}

func TestRangeChange(t *testing.T) {
	existing := Connection{ReservedRanges: []string{"sql-range"}}
	if err := CheckRangeChange(existing, []string{"sql-range", "more"}, false, nil); err != nil {
		t.Errorf("adding a range: %v", err)
	}
	if err := CheckRangeChange(existing, []string{"more"}, false, nil); !apierror.Is(err, apierror.FailedPrecondition) {
		t.Errorf("removing without force: %v", err)
	}
	if err := CheckRangeChange(existing, []string{"more"}, true, nil); err != nil {
		t.Errorf("removing a free range with force: %v", err)
	}
	if err := CheckRangeChange(existing, []string{"more"}, true, []string{"sql-range"}); !apierror.Is(err, apierror.FailedPrecondition) {
		t.Errorf("removing a used range: %v", err)
	}
}

func TestCheckDelete(t *testing.T) {
	if err := CheckDelete(nil); err != nil {
		t.Errorf("unused connection: %v", err)
	}
	if err := CheckDelete([]string{"sql-a"}); !apierror.Is(err, apierror.FailedPrecondition) || !strings.Contains(err.Error(), "Producer services") {
		t.Errorf("connection in use: %v", err)
	}
}

func TestEndpoints(t *testing.T) {
	block := netip.MustParsePrefix("169.254.128.0/17")
	tenant, producer, ok := Endpoints(block, 0)
	if !ok || tenant.String() != "169.254.128.1/30" || producer.String() != "169.254.128.2/30" {
		t.Errorf("index 0: %v %v %v", tenant, producer, ok)
	}
	tenant, producer, ok = Endpoints(block, 70)
	if !ok || tenant.String() != "169.254.129.25/30" || producer.String() != "169.254.129.26/30" {
		t.Errorf("index 70: %v %v %v", tenant, producer, ok)
	}
	if _, _, ok := Endpoints(netip.MustParsePrefix("169.254.10.0/24"), 64); ok {
		t.Error("an index past the block")
	}
	small := netip.MustParsePrefix("169.254.10.0/29")
	if index, err := FreeEndpointIndex(small, []int{0}); err != nil || index != 1 {
		t.Errorf("free index: %d, %v", index, err)
	}
	if _, err := FreeEndpointIndex(small, []int{1, 0}); !apierror.Is(err, apierror.ResourceExhausted) {
		t.Errorf("no free index: %v", err)
	}
	// 169.254.169.252/30 holds the metadata server's address: index 2687 of the default block.
	held := make([]int, 2687)
	for i := range held {
		held[i] = i
	}
	if index, err := FreeEndpointIndex(block, held); err != nil || index != 2688 {
		t.Errorf("the link of the metadata address must be skipped, got %d, %v", index, err)
	}
}

func TestPickBlock(t *testing.T) {
	ranges := []Range{{"sql-range", netip.MustParsePrefix("10.60.0.0/23")}, {"more", netip.MustParsePrefix("10.70.0.0/24")}}
	taken := []netip.Prefix{netip.MustParsePrefix("10.60.0.0/24")}
	block, from, err := PickBlock(BlockRequest{PrefixLength: 24}, ranges, taken)
	if err != nil || block.String() != "10.60.1.0/24" || from != "sql-range" {
		t.Errorf("any range: %v %s %v", block, from, err)
	}
	block, from, err = PickBlock(BlockRequest{PrefixLength: 24, Range: "more"}, ranges, taken)
	if err != nil || block.String() != "10.70.0.0/24" || from != "more" {
		t.Errorf("named range: %v %s %v", block, from, err)
	}
	full := append(taken, netip.MustParsePrefix("10.60.1.0/24"), netip.MustParsePrefix("10.70.0.0/24"))
	if _, _, err := PickBlock(BlockRequest{PrefixLength: 24}, ranges, full); !apierror.Is(err, apierror.ResourceExhausted) ||
		!strings.Contains(err.Error(), "exhausted") {
		t.Errorf("exhausted: %v", err)
	}
	if _, _, err := PickBlock(BlockRequest{PrefixLength: 24, Range: "nope"}, ranges, nil); !apierror.Is(err, apierror.InvalidArgument) {
		t.Errorf("unknown range: %v", err)
	}
	if _, _, err := PickBlock(BlockRequest{PrefixLength: 30}, ranges, nil); !apierror.Is(err, apierror.InvalidArgument) {
		t.Errorf("block too small: %v", err)
	}
}

func TestFailureTokens(t *testing.T) {
	for _, failure := range []*Failure{{Code: failureModifyRanges}, {Code: failureInUse}, UnknownRange("sql-range"),
		{Code: failureNeedsForce, Range: "a"}, {Code: failureRangeUsed, Range: "b"}} {
		parsed, ok := ParseFailure(failure.Token())
		if !ok || *parsed != *failure || !apierror.Is(parsed, apierror.FailedPrecondition) {
			t.Errorf("%+v: read back %+v, %v", failure, parsed, ok)
		}
	}
	for _, token := range []string{"", "other", "in-use~x", "unknown-range", "unknown-range~Bad_Name"} {
		if _, ok := ParseFailure(token); ok {
			t.Errorf("token %q accepted", token)
		}
	}
	if err := UnknownRange("sql-range").Err(); !strings.Contains(err.Message, "sql-range") {
		t.Errorf("unknown range message: %v", err)
	}
}
