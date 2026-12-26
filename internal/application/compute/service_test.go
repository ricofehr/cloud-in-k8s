package compute_test

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	domainiam "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
)

const project = "demo-project"

var (
	ctx      = context.Background()
	owner    = principal("owner", 1)
	viewer   = principal("viewer", 2)
	netAdmin = principal("net-admin", 3)
	secAdmin = principal("sec-admin", 4)
	stranger = principal("stranger", 5)

	storageAdmin = principal("storage-admin", 6)

	instanceAdmin = principal("instance-admin", 7)
	networkUser   = principal("network-user", 8)
)

func principal(name string, number int) auth.Principal {
	return auth.Principal{
		Email:    name + "@platform-system.iam.gserviceaccount.com",
		UniqueID: "10000000000000000000" + string(rune('0'+number)),
	}
}

type fixture struct {
	*compute.Service
	networks    *apptest.ComputeStore[domain.Network]
	subnetworks *apptest.ComputeStore[domain.Subnetwork]
	firewalls   *apptest.ComputeStore[domain.Firewall]
	routers     *apptest.ComputeStore[domain.Router]
	disks       *apptest.ComputeStore[domain.Disk]
	instances   *apptest.ComputeStore[domain.Instance]
	addresses   *apptest.ComputeStore[domain.Address]
	ranges      *apptest.ComputeStore[domain.GlobalAddress]
	connections *apptest.ComputeStore[servicenetworking.Connection]
	producers   *apptest.ComputeStore[servicenetworking.ProducerSubnetwork]
	images      apptest.ImageStatuses
	serial      apptest.SerialOutputs
}

func newFixture() *fixture {
	memory := apptest.NewMemory()
	policy := domainiam.Policy{MemberIDs: map[string]string{}}
	for role, caller := range map[string]auth.Principal{
		"roles/owner": owner, "roles/viewer": viewer, "roles/compute.networkAdmin": netAdmin, "roles/compute.securityAdmin": secAdmin,
		"roles/compute.storageAdmin": storageAdmin, "roles/compute.instanceAdmin.v1": instanceAdmin,
		"roles/compute.networkUser": networkUser,
	} {
		member := domainiam.ServiceAccountMember(caller.Email)
		policy.Bindings = append(policy.Bindings, domainiam.Binding{Role: role, Members: []string{member}})
		policy.MemberIDs[member] = caller.UniqueID
	}
	memory.SetAdminPolicy(policy)
	f := &fixture{
		networks: apptest.NewNetworkStore(), subnetworks: apptest.NewSubnetworkStore(),
		firewalls: apptest.NewFirewallStore(), routers: apptest.NewRouterStore(),
		disks: apptest.NewDiskStore(), images: apptest.ImageStatuses{},
		instances: apptest.NewInstanceStore(), serial: apptest.SerialOutputs{}, addresses: apptest.NewAddressStore(),
		ranges: apptest.NewGlobalAddressStore(), connections: apptest.NewConnectionStore(), producers: apptest.NewProducerSubnetworkStore(),
	}
	nextID := uint64(1000)
	f.Service = &compute.Service{
		Topology: domain.Topology{
			Regions: []domain.Region{
				{Name: "us-central1", Zones: []string{"us-central1-b", "us-central1-a"}, AutoSubnetRange: netip.MustParsePrefix("10.128.0.0/20")},
				{Name: "europe-west1", Zones: []string{"europe-west1-b"}, AutoSubnetRange: netip.MustParsePrefix("10.132.0.0/20")},
			},
			ReservedRanges: []netip.Prefix{netip.MustParsePrefix("10.244.0.0/16")},
			NetworkBackend: true,
			Catalog:        testCatalog(),
		},
		Networks: f.networks, Subnetworks: f.subnetworks, Firewalls: f.firewalls, Routers: f.routers,
		Disks: f.disks, Images: f.images, Instances: f.instances, Serial: f.serial, Addresses: f.addresses,
		GlobalAddresses: f.ranges, Connections: f.connections, ProducerSubnetworks: f.producers,
		Authorizer: &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy},
		NewID:      func() (uint64, error) { nextID++; return nextID, nil },
	}
	return f
}

func wantStatus(t *testing.T, name string, err error, status apierror.Status) {
	t.Helper()
	if !apierror.Is(err, status) {
		t.Errorf("%s: got %v, want %s", name, err, status)
	}
}

// must unwraps the result of a call the test expects to succeed.
func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func meta(name string) domain.Meta { return domain.Meta{ProjectID: project, Name: name} }

func (f *fixture) network(t *testing.T, name string, auto bool) {
	t.Helper()
	must(f.InsertNetwork(ctx, owner, domain.Network{Meta: meta(name), AutoCreateSubnetworks: auto}))
	f.networks.Reconcile(project, "", name, nil)
}

func (f *fixture) subnetwork(t *testing.T, name, network, cidr string) operation.Ref {
	t.Helper()
	ref := must(f.InsertSubnetwork(ctx, owner, domain.Subnetwork{
		Meta: meta(name), Region: "us-central1", Network: network, Range: netip.MustParsePrefix(cidr),
	}))
	f.subnetworks.Reconcile(project, "us-central1", name, nil)
	return ref
}

func allowWeb(name, network string) domain.Firewall {
	firewall := domain.NewFirewall()
	firewall.Meta, firewall.Network = meta(name), network
	firewall.Allowed = []domain.ProtocolPorts{{Protocol: "tcp", Ports: []string{"80"}}}
	return firewall
}

func TestLocations(t *testing.T) {
	f := newFixture()
	regions := must(f.ListRegions(ctx, viewer, project))
	if len(regions) != 2 || regions[0].Name != "europe-west1" {
		t.Errorf("regions must be ordered by name: %+v", regions)
	}
	zones := must(f.ListZones(ctx, viewer, project))
	if len(zones) != 3 || zones[1].Name != "us-central1-a" || zones[1].Region != "us-central1" {
		t.Errorf("zones: %+v", zones)
	}
	if region := must(f.GetRegion(ctx, viewer, project, "us-central1")); len(region.Zones) != 2 {
		t.Errorf("region: %+v", region)
	}
	if zone := must(f.GetZone(ctx, viewer, project, "europe-west1-b")); zone.Region != "europe-west1" {
		t.Errorf("zone: %+v", zone)
	}
	_, err := f.GetRegion(ctx, viewer, project, "mars-1")
	wantStatus(t, "unknown region", err, apierror.NotFound)
	_, err = f.GetZone(ctx, viewer, project, "mars-1-a")
	wantStatus(t, "unknown zone", err, apierror.NotFound)

	_, err = f.ListRegions(ctx, stranger, project)
	wantStatus(t, "regions listed by a stranger", err, apierror.PermissionDenied)
	_, err = f.GetRegion(ctx, stranger, project, "us-central1")
	wantStatus(t, "region read by a stranger", err, apierror.PermissionDenied)
	_, err = f.ListZones(ctx, stranger, project)
	wantStatus(t, "zones listed by a stranger", err, apierror.PermissionDenied)
	_, err = f.GetZone(ctx, stranger, project, "us-central1-a")
	wantStatus(t, "zone read by a stranger", err, apierror.PermissionDenied)
}

func TestNetworkLifecycleAndOperations(t *testing.T) {
	f := newFixture()
	ref := must(f.InsertNetwork(ctx, owner, domain.Network{Meta: meta("net-a")}))
	if ref.Verb != operation.VerbCreate || ref.Kind != compute.KindNetwork || ref.Namespace != project || ref.Name != "net-a" {
		t.Fatalf("unexpected reference %+v", ref)
	}
	pending := must(f.GetOperation(ctx, owner, project, domain.ScopeGlobal, "", ref.Encode()))
	if pending.State.Done || pending.Collection != domain.Networks || pending.Name != "net-a" {
		t.Errorf("pending operation: %+v", pending)
	}
	f.networks.Reconcile(project, "", "net-a", nil)
	if done := must(f.GetOperation(ctx, viewer, project, domain.ScopeGlobal, "", ref.Encode())); !done.State.Done || done.State.Err != nil {
		t.Errorf("finished operation: %+v", done)
	}

	network := must(f.GetNetwork(ctx, viewer, project, "net-a"))
	if network.RoutingMode != "REGIONAL" || network.MTU != 1460 || network.ID == 0 {
		t.Errorf("defaults: %+v", network)
	}
	_, err := f.InsertNetwork(ctx, owner, domain.Network{Meta: meta("net-a")})
	wantStatus(t, "duplicate network", err, apierror.AlreadyExists)
	_, err = f.InsertNetwork(ctx, owner, domain.Network{Meta: meta("Net_A")})
	wantStatus(t, "invalid name", err, apierror.InvalidArgument)
	_, err = f.InsertNetwork(ctx, viewer, domain.Network{Meta: meta("net-b")})
	wantStatus(t, "network created by a viewer", err, apierror.PermissionDenied)
	_, err = f.InsertNetwork(ctx, secAdmin, domain.Network{Meta: meta("net-b")})
	wantStatus(t, "network created by a security admin", err, apierror.PermissionDenied)

	f.network(t, "net-0", false)
	listed := must(f.ListNetworks(ctx, viewer, project))
	if len(listed) != 2 || listed[0].Name != "net-0" {
		t.Errorf("networks must be ordered by name: %+v", listed)
	}
	_, err = f.ListNetworks(ctx, stranger, project)
	wantStatus(t, "networks listed by a stranger", err, apierror.PermissionDenied)
	_, err = f.GetNetwork(ctx, stranger, project, "net-a")
	wantStatus(t, "network read by a stranger", err, apierror.PermissionDenied)

	_, err = f.DeleteNetwork(ctx, viewer, project, "net-a")
	wantStatus(t, "network deleted by a viewer", err, apierror.PermissionDenied)
	removal := must(f.DeleteNetwork(ctx, netAdmin, project, "net-a"))
	if gone := must(f.GetOperation(ctx, owner, project, domain.ScopeGlobal, "", removal.Encode())); !gone.State.Done {
		t.Errorf("delete operation: %+v", gone)
	}
	_, err = f.GetNetwork(ctx, owner, project, "net-a")
	wantStatus(t, "deleted network", err, apierror.NotFound)
	_, err = f.GetOperation(ctx, owner, project, domain.ScopeGlobal, "", ref.Encode())
	wantStatus(t, "create operation of a deleted network", err, apierror.NotFound)
}

func TestOperationScopeAndAccess(t *testing.T) {
	f := newFixture()
	f.network(t, "net-a", false)
	global := must(f.InsertNetwork(ctx, owner, domain.Network{Meta: meta("net-b")}))
	regional := f.subnetwork(t, "sub-a", "net-a", "10.10.0.0/24")

	if polled := must(f.GetOperation(ctx, owner, project, domain.ScopeRegions, "us-central1", regional.Encode())); !polled.State.Done || polled.Region != "us-central1" || polled.Name != "sub-a" {
		t.Errorf("regional operation: %+v", polled)
	}
	for name, attempt := range map[string]struct{ projectID, region, id string }{
		"regional operation asked as global":   {project, "", regional.Encode()},
		"regional operation in another region": {project, "europe-west1", regional.Encode()},
		"global operation asked as regional":   {project, "us-central1", global.Encode()},
		"operation of another project":         {"other-project", "", global.Encode()},
		"foreign name":                         {project, "", "operation-123"},
		"operation of another service":         {project, "", operation.Ref{Verb: operation.VerbCreate, Kind: "Project", Name: project, UID: "u"}.Encode()},
	} {
		scope := domain.ScopeGlobal
		if attempt.region != "" {
			scope = domain.ScopeRegions
		}
		_, err := f.GetOperation(ctx, owner, attempt.projectID, scope, attempt.region, attempt.id)
		wantStatus(t, name, err, apierror.NotFound)
	}
	_, err := f.GetOperation(ctx, owner, project, domain.ScopeZones, "us-central1", regional.Encode())
	wantStatus(t, "regional operation asked as zonal", err, apierror.NotFound)
	_, err = f.GetOperation(ctx, stranger, project, domain.ScopeGlobal, "", global.Encode())
	wantStatus(t, "operation polled by a stranger", err, apierror.PermissionDenied)
	_, err = f.GetOperation(ctx, secAdmin, project, domain.ScopeRegions, "us-central1", regional.Encode())
	wantStatus(t, "subnetwork operation polled without subnetwork access", err, apierror.PermissionDenied)

	f.networks.Reconcile(project, "", "net-b", func(n *domain.Network) { n.Ready, n.Failure = false, "the backend refused the network" })
	failed := must(f.GetOperation(ctx, owner, project, domain.ScopeGlobal, "", global.Encode()))
	if !failed.State.Done || failed.State.Err == nil || failed.State.Err.Status != apierror.FailedPrecondition {
		t.Errorf("failed operation: %+v", failed.State)
	}
}

func TestSubnetworks(t *testing.T) {
	f := newFixture()
	f.network(t, "net-a", false)
	f.network(t, "net-b", false)
	f.network(t, "net-auto", true)
	f.subnetwork(t, "sub-a", "global/networks/net-a", "10.10.0.0/24")

	subnetwork := must(f.GetSubnetwork(ctx, viewer, project, "us-central1", "sub-a"))
	if subnetwork.Network != "net-a" || subnetwork.Automatic || subnetwork.ID == 0 {
		t.Errorf("subnetwork: %+v", subnetwork)
	}
	// The same range is free in another network.
	f.subnetwork(t, "sub-b", "net-b", "10.10.0.0/24")

	insert := func(caller auth.Principal, name, region, network, cidr string) error {
		_, err := f.InsertSubnetwork(ctx, caller, domain.Subnetwork{
			Meta: meta(name), Region: region, Network: network, Range: netip.MustParsePrefix(cidr),
		})
		return err
	}
	wantStatus(t, "overlap in the network", insert(owner, "sub-c", "us-central1", "net-a", "10.10.0.128/25"), apierror.InvalidArgument)
	wantStatus(t, "overlap across regions of the network", insert(owner, "sub-c", "europe-west1", "net-a", "10.10.0.0/24"), apierror.InvalidArgument)
	wantStatus(t, "reserved range", insert(owner, "sub-c", "us-central1", "net-a", "10.244.8.0/24"), apierror.InvalidArgument)
	wantStatus(t, "auto mode network", insert(owner, "sub-c", "us-central1", "net-auto", "10.20.0.0/24"), apierror.InvalidArgument)
	wantStatus(t, "unknown network", insert(owner, "sub-c", "us-central1", "net-none", "10.20.0.0/24"), apierror.NotFound)
	wantStatus(t, "unknown region", insert(owner, "sub-c", "mars-1", "net-a", "10.20.0.0/24"), apierror.NotFound)
	wantStatus(t, "network of another project", insert(owner, "sub-c", "us-central1", "projects/other-project/global/networks/net-a", "10.20.0.0/24"), apierror.InvalidArgument)
	wantStatus(t, "invalid name", insert(owner, "Sub_C", "us-central1", "net-a", "10.20.0.0/24"), apierror.InvalidArgument)
	wantStatus(t, "duplicate", insert(owner, "sub-a", "us-central1", "net-a", "10.20.0.0/24"), apierror.AlreadyExists)
	wantStatus(t, "viewer", insert(viewer, "sub-c", "us-central1", "net-a", "10.20.0.0/24"), apierror.PermissionDenied)
	wantStatus(t, "security admin", insert(secAdmin, "sub-c", "us-central1", "net-a", "10.20.0.0/24"), apierror.PermissionDenied)

	listed := must(f.ListSubnetworks(ctx, viewer, project, "us-central1"))
	if len(listed) != 2 || listed[0].Name != "sub-a" {
		t.Errorf("subnetworks of the region: %+v", listed)
	}
	aggregated := must(f.AggregatedSubnetworks(ctx, viewer, project))
	if len(aggregated) != 2 || len(aggregated["us-central1"]) != 2 || aggregated["europe-west1"] == nil || len(aggregated["europe-west1"]) != 0 {
		t.Errorf("aggregated list must hold every region: %+v", aggregated)
	}
	_, err := f.ListSubnetworks(ctx, viewer, project, "mars-1")
	wantStatus(t, "list in an unknown region", err, apierror.NotFound)
	_, err = f.ListSubnetworks(ctx, stranger, project, "us-central1")
	wantStatus(t, "list by a stranger", err, apierror.PermissionDenied)
	_, err = f.GetSubnetwork(ctx, stranger, project, "us-central1", "sub-a")
	wantStatus(t, "get by a stranger", err, apierror.PermissionDenied)

	byNetwork := must(f.SubnetworksByNetwork(ctx, project))
	if len(byNetwork) != 2 || len(byNetwork["net-a"]) != 1 || byNetwork["net-a"][0].Name != "sub-a" || byNetwork["net-b"][0].Name != "sub-b" {
		t.Errorf("subnetworks by network: %+v", byNetwork)
	}
}

func TestDeletionIsRefusedWhileInUse(t *testing.T) {
	inUse := func(t *testing.T, name string, err error, dependent string) {
		t.Helper()
		var apiErr *apierror.Error
		if !apierror.Is(err, apierror.FailedPrecondition) || !asError(err, &apiErr) || apiErr.Reason != domain.ReasonInUse || !strings.Contains(err.Error(), dependent) {
			t.Errorf("%s: got %v, want a refusal with reason %s naming %s", name, err, domain.ReasonInUse, dependent)
		}
	}

	t.Run("network with a subnetwork", func(t *testing.T) {
		f := newFixture()
		f.network(t, "net-a", false)
		f.subnetwork(t, "sub-a", "net-a", "10.10.0.0/24")
		_, err := f.DeleteNetwork(ctx, owner, project, "net-a")
		inUse(t, "network", err, "sub-a")
		must(f.DeleteSubnetwork(ctx, owner, project, "us-central1", "sub-a"))
		must(f.DeleteNetwork(ctx, owner, project, "net-a"))
	})
	t.Run("network with a firewall rule", func(t *testing.T) {
		f := newFixture()
		f.network(t, "net-a", false)
		must(f.InsertFirewall(ctx, owner, allowWeb("allow-web", "net-a")))
		_, err := f.DeleteNetwork(ctx, owner, project, "net-a")
		inUse(t, "network", err, "allow-web")
		if _, err := f.GetNetwork(ctx, owner, project, "net-a"); err != nil {
			t.Errorf("the network must remain: %v", err)
		}
	})
	t.Run("network with a router", func(t *testing.T) {
		f := newFixture()
		f.network(t, "net-a", false)
		must(f.InsertRouter(ctx, owner, domain.Router{Meta: meta("router-a"), Region: "us-central1", Network: "net-a"}))
		_, err := f.DeleteNetwork(ctx, owner, project, "net-a")
		inUse(t, "network", err, "router-a")
	})
	t.Run("auto mode network with its own subnetworks", func(t *testing.T) {
		f := newFixture()
		f.network(t, "net-auto", true)
		must(f.subnetworks.Create(ctx, domain.Subnetwork{Meta: meta("net-auto"), Region: "us-central1", Network: "net-auto", Automatic: true}))
		_, err := f.DeleteSubnetwork(ctx, owner, project, "us-central1", "net-auto")
		wantStatus(t, "automatic subnetwork deleted directly", err, apierror.InvalidArgument)
		must(f.DeleteNetwork(ctx, owner, project, "net-auto"))
	})
	t.Run("subnetwork named by a NAT", func(t *testing.T) {
		f := newFixture()
		f.network(t, "net-a", false)
		f.subnetwork(t, "sub-a", "net-a", "10.10.0.0/24")
		must(f.InsertRouter(ctx, owner, domain.Router{
			Meta: meta("router-a"), Region: "us-central1", Network: "net-a",
			NATs: []domain.NAT{{Name: "nat-a", Subnetworks: []string{"sub-a"}}},
		}))
		_, err := f.DeleteSubnetwork(ctx, owner, project, "us-central1", "sub-a")
		inUse(t, "subnetwork", err, "nat-a")
	})
	t.Run("subnetwork hosting the external gateway", func(t *testing.T) {
		f := newFixture()
		f.network(t, "net-a", false)
		f.subnetwork(t, "sub-a", "net-a", "10.10.0.0/24")
		f.subnetwork(t, "sub-b", "net-a", "10.10.1.0/24")
		must(f.InsertRouter(ctx, owner, domain.Router{
			Meta: meta("router-a"), Region: "us-central1", Network: "net-a", NATs: []domain.NAT{{Name: "nat-a", AllSubnetworks: true}},
		}))
		f.networks.Reconcile(project, "", "net-a", func(n *domain.Network) { n.GatewaySubnetwork = "us-central1.sub-a" })
		_, err := f.DeleteSubnetwork(ctx, owner, project, "us-central1", "sub-a")
		inUse(t, "subnetwork", err, "external gateway")
		must(f.DeleteSubnetwork(ctx, owner, project, "us-central1", "sub-b"))
	})
	t.Run("subnetwork with attached workloads", func(t *testing.T) {
		f := newFixture()
		f.network(t, "net-a", false)
		f.subnetwork(t, "sub-a", "net-a", "10.10.0.0/24")
		f.subnetworks.Reconcile(project, "us-central1", "sub-a", func(s *domain.Subnetwork) { s.AddressesInUse = 2 })
		_, err := f.DeleteSubnetwork(ctx, owner, project, "us-central1", "sub-a")
		inUse(t, "subnetwork", err, "2 addresses")
		_, err = f.DeleteSubnetwork(ctx, viewer, project, "us-central1", "sub-a")
		wantStatus(t, "viewer", err, apierror.PermissionDenied)
	})
}

func asError(err error, target **apierror.Error) bool {
	apiErr := apierror.From(err)
	*target = apiErr
	return apiErr != nil
}

func TestFirewalls(t *testing.T) {
	f := newFixture()
	f.network(t, "net-a", false)
	f.network(t, "net-b", false)

	ref := must(f.InsertFirewall(ctx, secAdmin, allowWeb("allow-web", "projects/demo-project/global/networks/net-a")))
	if ref.Verb != operation.VerbCreate || ref.Kind != compute.KindFirewall {
		t.Errorf("reference %+v", ref)
	}
	stored := must(f.GetFirewall(ctx, viewer, project, "allow-web"))
	if stored.Network != "net-a" || stored.Priority != 1000 || stored.SourceRanges[0] != "0.0.0.0/0" || stored.ID == 0 {
		t.Errorf("stored rule: %+v", stored)
	}

	_, err := f.InsertFirewall(ctx, netAdmin, allowWeb("other", "net-a"))
	wantStatus(t, "rule created by a network admin", err, apierror.PermissionDenied)
	_, err = f.InsertFirewall(ctx, viewer, allowWeb("other", "net-a"))
	wantStatus(t, "rule created by a viewer", err, apierror.PermissionDenied)
	_, err = f.InsertFirewall(ctx, owner, allowWeb("other", ""))
	wantStatus(t, "rule without a network", err, apierror.NotFound)
	_, err = f.InsertFirewall(ctx, owner, allowWeb("other", "net-none"))
	wantStatus(t, "rule in an unknown network", err, apierror.NotFound)
	_, err = f.InsertFirewall(ctx, owner, allowWeb("allow-web", "net-a"))
	wantStatus(t, "duplicate rule", err, apierror.AlreadyExists)
	sctp := allowWeb("other", "net-a")
	sctp.Allowed = []domain.ProtocolPorts{{Protocol: "sctp"}}
	_, err = f.InsertFirewall(ctx, owner, sctp)
	wantStatus(t, "unsupported protocol", err, apierror.Unimplemented)

	f.firewalls.Reconcile(project, "", "allow-web", nil)
	change := must(f.ChangeFirewall(ctx, secAdmin, project, "allow-web", func(firewall *domain.Firewall) {
		firewall.SourceRanges = []string{"10.10.0.0/24"}
		firewall.Name, firewall.ID = "renamed", 1
	}))
	if change.Verb != operation.VerbUpdate || change.Generation != 2 {
		t.Errorf("update reference %+v", change)
	}
	if running := must(f.GetOperation(ctx, owner, project, domain.ScopeGlobal, "", change.Encode())); running.State.Done {
		t.Error("an update is not done before the new version is in force")
	}
	f.firewalls.Reconcile(project, "", "allow-web", nil)
	if done := must(f.GetOperation(ctx, owner, project, domain.ScopeGlobal, "", change.Encode())); !done.State.Done {
		t.Error("the update must be done once observed")
	}
	changed := must(f.GetFirewall(ctx, owner, project, "allow-web"))
	if changed.SourceRanges[0] != "10.10.0.0/24" || changed.Allowed[0].Ports[0] != "80" || changed.Name != "allow-web" || changed.ID == 1 {
		t.Errorf("a change keeps what it does not rewrite, and the identity: %+v", changed)
	}

	keepsNetwork := func(reference string) error {
		_, err := f.ChangeFirewall(ctx, owner, project, "allow-web", func(firewall *domain.Firewall) { firewall.Network = reference })
		return err
	}
	if err := keepsNetwork("global/networks/net-a"); err != nil {
		t.Errorf("restating the network: %v", err)
	}
	if err := keepsNetwork(""); err != nil {
		t.Errorf("omitting the network: %v", err)
	}
	wantStatus(t, "moving a rule to another network", keepsNetwork("net-b"), apierror.InvalidArgument)
	_, err = f.ChangeFirewall(ctx, owner, project, "allow-web", func(firewall *domain.Firewall) { firewall.Priority = 70000 })
	wantStatus(t, "invalid change", err, apierror.InvalidArgument)
	_, err = f.ChangeFirewall(ctx, netAdmin, project, "allow-web", func(*domain.Firewall) {})
	wantStatus(t, "change by a network admin", err, apierror.PermissionDenied)
	_, err = f.ChangeFirewall(ctx, owner, project, "none", func(*domain.Firewall) {})
	wantStatus(t, "change of an unknown rule", err, apierror.NotFound)

	_, err = f.ListFirewalls(ctx, stranger, project)
	wantStatus(t, "list by a stranger", err, apierror.PermissionDenied)
	_, err = f.GetFirewall(ctx, stranger, project, "allow-web")
	wantStatus(t, "get by a stranger", err, apierror.PermissionDenied)
	if listed := must(f.ListFirewalls(ctx, netAdmin, project)); len(listed) != 1 {
		t.Errorf("list: %+v", listed)
	}

	_, err = f.DeleteFirewall(ctx, netAdmin, project, "allow-web")
	wantStatus(t, "delete by a network admin", err, apierror.PermissionDenied)
	removal := must(f.DeleteFirewall(ctx, secAdmin, project, "allow-web"))
	if removal.Verb != operation.VerbDelete {
		t.Errorf("delete reference %+v", removal)
	}
}

func TestFirewallPriorityBudgetIsPerNetwork(t *testing.T) {
	f := newFixture()
	f.network(t, "net-a", false)
	f.network(t, "net-b", false)
	for priority := range domain.MaxPriorities {
		firewall := allowWeb("rule-"+string(rune('a'+priority/26))+string(rune('a'+priority%26)), "net-a")
		firewall.Priority = priority
		must(f.InsertFirewall(ctx, owner, firewall))
	}
	extra := allowWeb("extra", "net-a")
	extra.Priority = 5000
	_, err := f.InsertFirewall(ctx, owner, extra)
	wantStatus(t, "hundredth priority", err, apierror.InvalidArgument)

	extra.Network = "net-b"
	must(f.InsertFirewall(ctx, owner, extra))
	shared := allowWeb("shared", "net-a")
	shared.Priority = 7
	must(f.InsertFirewall(ctx, owner, shared))

	_, err = f.ChangeFirewall(ctx, owner, project, "shared", func(firewall *domain.Firewall) { firewall.Priority = 6000 })
	wantStatus(t, "change to a hundredth priority", err, apierror.InvalidArgument)
	// The rule holding priority 0 alone may move: its old priority is freed.
	must(f.ChangeFirewall(ctx, owner, project, "rule-aa", func(firewall *domain.Firewall) { firewall.Priority = 6000 }))
}

func TestNothingNewDependsOnANetworkBeingDeleted(t *testing.T) {
	f := newFixture()
	f.network(t, "net-a", false)
	f.networks.Reconcile(project, "", "net-a", func(n *domain.Network) { n.Deleting = true })

	_, err := f.InsertSubnetwork(ctx, owner, domain.Subnetwork{
		Meta: meta("sub-a"), Region: "us-central1", Network: "net-a", Range: netip.MustParsePrefix("10.10.0.0/24"),
	})
	wantStatus(t, "subnetwork", err, apierror.FailedPrecondition)
	_, err = f.InsertFirewall(ctx, owner, allowWeb("rule-a", "net-a"))
	wantStatus(t, "firewall rule", err, apierror.FailedPrecondition)
	_, err = f.InsertRouter(ctx, owner, domain.Router{Meta: meta("router-a"), Region: "us-central1", Network: "net-a"})
	wantStatus(t, "router", err, apierror.FailedPrecondition)
	// It is still there to be read until it is gone.
	must(f.GetNetwork(ctx, owner, project, "net-a"))
}

func TestQuotas(t *testing.T) {
	f := newFixture()
	f.Topology.Quotas = domain.Quotas{Networks: 2, Subnetworks: 1, Firewalls: 1, Routers: 1}
	f.network(t, "net-a", false)
	f.network(t, "net-b", false)
	_, err := f.InsertNetwork(ctx, owner, domain.Network{Meta: meta("net-c")})
	wantStatus(t, "third network", err, apierror.ResourceExhausted)

	f.subnetwork(t, "sub-a", "net-a", "10.10.0.0/24")
	_, err = f.InsertSubnetwork(ctx, owner, domain.Subnetwork{
		Meta: meta("sub-b"), Region: "us-central1", Network: "net-b", Range: netip.MustParsePrefix("10.20.0.0/24"),
	})
	wantStatus(t, "second subnetwork", err, apierror.ResourceExhausted)

	must(f.InsertFirewall(ctx, owner, allowWeb("rule-a", "net-a")))
	_, err = f.InsertFirewall(ctx, owner, allowWeb("rule-b", "net-b"))
	wantStatus(t, "second firewall rule", err, apierror.ResourceExhausted)
	// Changing a rule that exists is not one more rule.
	must(f.ChangeFirewall(ctx, owner, project, "rule-a", func(firewall *domain.Firewall) { firewall.Priority = 10 }))

	must(f.InsertRouter(ctx, owner, domain.Router{Meta: meta("router-a"), Region: "us-central1", Network: "net-a"}))
	_, err = f.InsertRouter(ctx, owner, domain.Router{Meta: meta("router-b"), Region: "us-central1", Network: "net-b"})
	wantStatus(t, "second router", err, apierror.ResourceExhausted)

	// A quota is per project.
	must(f.networks.Create(ctx, domain.Network{Meta: domain.Meta{ProjectID: "other-project", Name: "net-x"}}))
	must(f.DeleteNetwork(ctx, owner, project, "net-b"))
	must(f.InsertNetwork(ctx, owner, domain.Network{Meta: meta("net-c")}))
}

func TestRouters(t *testing.T) {
	f := newFixture()
	f.network(t, "net-a", false)
	f.network(t, "net-b", false)
	f.subnetwork(t, "sub-a", "net-a", "10.10.0.0/24")
	f.subnetwork(t, "sub-b", "net-b", "10.10.0.0/24")
	router := func(name, network string, nats ...domain.NAT) domain.Router {
		return domain.Router{Meta: meta(name), Region: "us-central1", Network: network, NATs: nats}
	}

	ref := must(f.InsertRouter(ctx, netAdmin, router("router-a", "global/networks/net-a")))
	if ref.Kind != compute.KindRouter || ref.Name != "us-central1.router-a" {
		t.Errorf("reference %+v", ref)
	}
	f.routers.Reconcile(project, "us-central1", "router-a", nil)

	_, err := f.InsertRouter(ctx, secAdmin, router("router-x", "net-a"))
	wantStatus(t, "router created by a security admin", err, apierror.PermissionDenied)
	_, err = f.InsertRouter(ctx, owner, router("router-x", "net-none"))
	wantStatus(t, "unknown network", err, apierror.NotFound)
	_, err = f.InsertRouter(ctx, owner, domain.Router{Meta: meta("router-x"), Region: "mars-1", Network: "net-a"})
	wantStatus(t, "unknown region", err, apierror.NotFound)
	_, err = f.InsertRouter(ctx, owner, router("router-x", "net-a", domain.NAT{Name: "nat-x", Subnetworks: []string{"sub-none"}}))
	wantStatus(t, "NAT listing an unknown subnetwork", err, apierror.NotFound)
	_, err = f.InsertRouter(ctx, owner, router("router-x", "net-a", domain.NAT{Name: "nat-x", Subnetworks: []string{"sub-b"}}))
	wantStatus(t, "NAT listing a subnetwork of another network", err, apierror.InvalidArgument)

	settings := `{"minPortsPerVm":64,"udpIdleTimeoutSec":30}`
	change := must(f.ChangeRouter(ctx, netAdmin, project, "us-central1", "router-a", func(r *domain.Router) {
		r.NATs = []domain.NAT{{Name: "nat-a", Subnetworks: []string{"regions/us-central1/subnetworks/sub-a"}, Settings: settings}}
		r.Region, r.Name = "elsewhere", "renamed"
	}))
	if change.Verb != operation.VerbUpdate || change.Generation != 2 {
		t.Errorf("update reference %+v", change)
	}
	if running := must(f.GetOperation(ctx, owner, project, domain.ScopeRegions, "us-central1", change.Encode())); running.State.Done {
		t.Error("adding a NAT is not done before it is in force")
	}
	stored := must(f.GetRouter(ctx, viewer, project, "us-central1", "router-a"))
	if len(stored.NATs) != 1 || stored.NATs[0].Subnetworks[0] != "sub-a" || stored.NATs[0].Settings != settings || stored.Network != "net-a" {
		t.Errorf("stored router: %+v", stored)
	}

	_, err = f.InsertRouter(ctx, owner, router("router-b", "net-a", domain.NAT{Name: "nat-b", AllSubnetworks: true}))
	wantStatus(t, "second NAT on the network", err, apierror.InvalidArgument)
	if err == nil || !strings.Contains(err.Error(), "nat-a") {
		t.Errorf("the refusal must name the existing NAT: %v", err)
	}
	must(f.InsertRouter(ctx, owner, router("router-b", "net-a")))
	_, err = f.ChangeRouter(ctx, owner, project, "us-central1", "router-b", func(r *domain.Router) {
		r.NATs = []domain.NAT{{Name: "nat-b", AllSubnetworks: true}}
	})
	wantStatus(t, "second NAT added by a change", err, apierror.InvalidArgument)
	must(f.InsertRouter(ctx, owner, router("router-c", "net-b", domain.NAT{Name: "nat-c", AllSubnetworks: true})))

	_, err = f.ChangeRouter(ctx, owner, project, "us-central1", "router-a", func(r *domain.Router) { r.Network = "net-b" })
	wantStatus(t, "moving a router to another network", err, apierror.InvalidArgument)
	_, err = f.ChangeRouter(ctx, secAdmin, project, "us-central1", "router-a", func(*domain.Router) {})
	wantStatus(t, "change by a security admin", err, apierror.PermissionDenied)

	if listed := must(f.ListRouters(ctx, viewer, project, "us-central1")); len(listed) != 3 || listed[0].Name != "router-a" {
		t.Errorf("list: %+v", listed)
	}
	if elsewhere := must(f.ListRouters(ctx, viewer, project, "europe-west1")); len(elsewhere) != 0 {
		t.Errorf("list of another region: %+v", elsewhere)
	}
	_, err = f.ListRouters(ctx, stranger, project, "us-central1")
	wantStatus(t, "list by a stranger", err, apierror.PermissionDenied)
	_, err = f.GetRouter(ctx, stranger, project, "us-central1", "router-a")
	wantStatus(t, "get by a stranger", err, apierror.PermissionDenied)
	_, err = f.GetRouter(ctx, owner, project, "mars-1", "router-a")
	wantStatus(t, "get in an unknown region", err, apierror.NotFound)

	_, err = f.DeleteRouter(ctx, viewer, project, "us-central1", "router-a")
	wantStatus(t, "delete by a viewer", err, apierror.PermissionDenied)
	removal := must(f.DeleteRouter(ctx, netAdmin, project, "us-central1", "router-a"))
	if removal.Verb != operation.VerbDelete {
		t.Errorf("delete reference %+v", removal)
	}
}
