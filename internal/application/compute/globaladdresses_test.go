package compute_test

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
)

// peeringRange inserts a global address with a stated block and plays the part of the
// controller, which confirms it.
func (f *fixture) peeringRange(t *testing.T, name, network, block string) {
	t.Helper()
	prefix := netip.MustParsePrefix(block)
	must(f.InsertGlobalAddress(ctx, owner, domain.GlobalAddress{Meta: meta(name), Network: network, PrefixLength: prefix.Bits(), Requested: prefix.Addr()}))
	f.ranges.Reconcile(project, "", name, func(a *domain.GlobalAddress) { a.Range = prefix })
}

// connect stores a connection of a network, as the Service Networking use cases do.
func (f *fixture) connect(t *testing.T, network string, ranges ...string) {
	t.Helper()
	must(f.connections.Create(ctx, servicenetworking.Connection{Meta: meta(network), Network: network, ReservedRanges: ranges}))
}

func TestGlobalAddressLifecycle(t *testing.T) {
	f := newFixture()
	f.network(t, "net-a", false)
	ref := must(f.InsertGlobalAddress(ctx, netAdmin, domain.GlobalAddress{
		Meta: meta("sql-range"), Network: "projects/" + project + "/global/networks/net-a", PrefixLength: 16,
		Requested: netip.MustParseAddr("10.60.0.0"), Labels: map[string]string{"env": "dev"},
	}))
	if ref.Verb != operation.VerbCreate || ref.Kind != "ComputeGlobalAddress" {
		t.Errorf("insert operation: %+v", ref)
	}
	polled := must(f.GetOperation(ctx, owner, project, domain.ScopeGlobal, "", ref.Encode()))
	if polled.State.Done || polled.Collection != domain.GlobalAddresses {
		t.Errorf("operation of a range being reserved: %+v", polled)
	}
	f.ranges.Reconcile(project, "", "sql-range", func(a *domain.GlobalAddress) { a.Range = netip.MustParsePrefix("10.60.0.0/16") })
	got := must(f.GetGlobalAddress(ctx, viewer, project, "sql-range"))
	if got.Network != "net-a" || got.Status() != domain.AddressReserved || got.ID == 0 {
		t.Errorf("reserved range: %+v", got)
	}
	if polled := must(f.GetOperation(ctx, owner, project, domain.ScopeGlobal, "", ref.Encode())); !polled.State.Done {
		t.Errorf("operation of a reserved range: %+v", polled)
	}
	must(f.InsertGlobalAddress(ctx, owner, domain.GlobalAddress{Meta: meta("auto-range"), Network: "net-a", PrefixLength: 20}))
	if listed := must(f.ListGlobalAddresses(ctx, viewer, project)); len(listed) != 2 || listed[0].Name != "auto-range" {
		t.Errorf("list: %+v", listed)
	}

	_, err := f.SetGlobalAddressLabels(ctx, netAdmin, project, "sql-range", map[string]string{"env": "prod"}, "stale")
	wantStatus(t, "labels with a stale fingerprint", err, apierror.PreconditionFailed)
	must(f.SetGlobalAddressLabels(ctx, netAdmin, project, "sql-range", map[string]string{"env": "prod"}, domain.LabelFingerprint(map[string]string{"env": "dev"})))
	if got := must(f.GetGlobalAddress(ctx, viewer, project, "sql-range")); got.Labels["env"] != "prod" {
		t.Errorf("labels: %+v", got.Labels)
	}

	_, err = f.DeleteGlobalAddress(ctx, viewer, project, "sql-range")
	wantStatus(t, "viewer deletes", err, apierror.PermissionDenied)
	must(f.DeleteGlobalAddress(ctx, netAdmin, project, "sql-range"))
	_, err = f.GetGlobalAddress(ctx, viewer, project, "sql-range")
	wantStatus(t, "get after delete", err, apierror.NotFound)
}

func TestGlobalAddressValidation(t *testing.T) {
	f := newFixture()
	f.network(t, "net-a", false)
	f.network(t, "net-b", false)
	f.subnetwork(t, "subnet-a", "net-a", "10.0.0.0/24")
	f.peeringRange(t, "sql-range", "net-a", "10.60.0.0/16")
	insert := func(name, network, block string) error {
		prefix := netip.MustParsePrefix(block)
		_, err := f.InsertGlobalAddress(ctx, owner, domain.GlobalAddress{Meta: meta(name), Network: network, PrefixLength: prefix.Bits(), Requested: prefix.Addr()})
		return err
	}
	for name, test := range map[string]struct {
		network, block, want string
	}{
		"overlap with a subnetwork": {"net-a", "10.0.0.0/16", `subnetwork "subnet-a"`},
		"overlap with a range":      {"net-a", "10.60.0.0/20", `global address "sql-range"`},
		"reserved range":            {"net-a", "10.244.0.0/16", "reserves"},
		"prefix out of bounds":      {"net-a", "10.70.0.0/28", "prefixLength"},
	} {
		if err := insert("other", test.network, test.block); !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got %v, want a refusal naming %s", name, err, test.want)
		}
	}
	if err := insert("same-block", "net-b", "10.60.0.0/16"); err != nil {
		t.Errorf("same block on another network: %v", err)
	}
	_, err := f.InsertGlobalAddress(ctx, owner, domain.GlobalAddress{Meta: meta("no-network"), PrefixLength: 16})
	wantStatus(t, "missing network", err, apierror.InvalidArgument)
	err = insert("ghost", "net-none", "10.80.0.0/16")
	wantStatus(t, "unknown network", err, apierror.NotFound)

	_, err = f.InsertSubnetwork(ctx, owner, domain.Subnetwork{Meta: meta("over-range"), Region: region, Network: "net-a", Range: netip.MustParsePrefix("10.60.1.0/24")})
	if !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), `global address "sql-range"`) {
		t.Errorf("subnetwork over a peering range: %v", err)
	}
}

func TestGlobalAddressQuota(t *testing.T) {
	f := newFixture()
	f.Topology.Quotas.GlobalInternalAddresses = 2
	f.network(t, "net-a", false)
	for _, name := range []string{"range-a", "range-b"} {
		must(f.InsertGlobalAddress(ctx, owner, domain.GlobalAddress{Meta: meta(name), Network: "net-a", PrefixLength: 20}))
	}
	_, err := f.InsertGlobalAddress(ctx, owner, domain.GlobalAddress{Meta: meta("range-c"), Network: "net-a", PrefixLength: 20})
	wantStatus(t, "past the quota", err, apierror.ResourceExhausted)
	otherNetwork := domain.Network{Meta: meta("net-a")}
	otherNetwork.ProjectID = "other-project"
	must(f.InsertNetwork(ctx, owner, otherNetwork))
	f.networks.Reconcile("other-project", "", "net-a", nil)
	other := domain.GlobalAddress{Meta: meta("range-a"), Network: "net-a", PrefixLength: 20}
	other.ProjectID = "other-project"
	if _, err := f.InsertGlobalAddress(ctx, owner, other); err != nil {
		t.Errorf("the quota of another project: %v", err)
	}
}

func TestRangeOfAConnectionCannotBeDeleted(t *testing.T) {
	f := newFixture()
	f.network(t, "net-a", false)
	f.peeringRange(t, "sql-range", "net-a", "10.60.0.0/16")
	f.connect(t, "net-a", "sql-range")
	_, err := f.DeleteGlobalAddress(ctx, owner, project, "sql-range")
	if apierror.From(err) == nil || apierror.From(err).Reason != domain.ReasonInUse {
		t.Errorf("delete a range in use: %v", err)
	}
}

func TestNetworkPeering(t *testing.T) {
	f := newFixture()
	f.network(t, "net-a", false)
	f.peeringRange(t, "sql-range", "net-a", "10.60.0.0/16")
	_, err := f.DeleteNetwork(ctx, owner, project, "net-a")
	if !apierror.Is(err, apierror.FailedPrecondition) || !strings.Contains(err.Error(), `global address "sql-range"`) {
		t.Errorf("delete a network holding a range: %v", err)
	}
	f.connect(t, "net-a", "sql-range")
	_, err = f.DeleteNetwork(ctx, owner, project, "net-a")
	if !apierror.Is(err, apierror.FailedPrecondition) || !strings.Contains(err.Error(), servicenetworking.PeeringName) {
		t.Errorf("delete a connected network: %v", err)
	}
	if byNetwork := must(f.ConnectionsByNetwork(ctx, project)); byNetwork["net-a"].ReservedRanges[0] != "sql-range" {
		t.Errorf("peerings: %+v", byNetwork)
	}

	_, err = f.RemovePeering(ctx, owner, project, "net-a", "other-peering")
	wantStatus(t, "unknown peering", err, apierror.InvalidArgument)
	_, err = f.RemovePeering(ctx, viewer, project, "net-a", servicenetworking.PeeringName)
	wantStatus(t, "viewer removes the peering", err, apierror.PermissionDenied)
	must(f.producers.Create(ctx, servicenetworking.ProducerSubnetwork{Meta: meta("sql-a"), Connection: "net-a"}))
	_, err = f.RemovePeering(ctx, netAdmin, project, "net-a", servicenetworking.PeeringName)
	if !apierror.Is(err, apierror.FailedPrecondition) || !strings.Contains(err.Error(), "Producer services") {
		t.Errorf("remove the peering of a connection in use: %v", err)
	}
	if err := f.producers.Delete(ctx, project, "", "sql-a"); err != nil {
		t.Fatal(err)
	}
	ref := must(f.RemovePeering(ctx, netAdmin, project, "net-a", servicenetworking.PeeringName))
	if ref.Verb != operation.VerbDelete || ref.Kind != "ServiceNetworkingConnection" {
		t.Errorf("remove operation: %+v", ref)
	}
	if polled := must(f.GetOperation(ctx, owner, project, domain.ScopeGlobal, "", ref.Encode())); !polled.State.Done || polled.Collection != domain.Networks {
		t.Errorf("operation of a removed peering: %+v", polled)
	}
	if byNetwork := must(f.ConnectionsByNetwork(ctx, project)); len(byNetwork) != 0 {
		t.Errorf("peerings after removal: %+v", byNetwork)
	}
	_, err = f.RemovePeering(ctx, owner, project, "net-a", servicenetworking.PeeringName)
	wantStatus(t, "peering already removed", err, apierror.InvalidArgument)

	wantStatus(t, "add a peering", f.AddPeering(ctx, owner, project), apierror.Unimplemented)
	wantStatus(t, "update a peering", f.UpdatePeering(ctx, owner, project), apierror.Unimplemented)
	wantStatus(t, "viewer adds a peering", f.AddPeering(ctx, viewer, project), apierror.PermissionDenied)
}
