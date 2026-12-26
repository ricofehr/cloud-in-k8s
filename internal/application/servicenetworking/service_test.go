package servicenetworking_test

import (
	"context"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/application/servicenetworking"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	computedomain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	domainiam "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	rmdomain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
)

const project = "demo-project"

var (
	ctx      = context.Background()
	owner    = principal("owner", 1)
	viewer   = principal("viewer", 2)
	netAdmin = principal("net-admin", 3)
	snAdmin  = principal("sn-admin", 4)
	stranger = principal("stranger", 5)
	roleOf   = map[string]auth.Principal{
		"roles/owner": owner, "roles/viewer": viewer, "roles/compute.networkAdmin": netAdmin,
	}
)

func principal(name string, number int) auth.Principal {
	return auth.Principal{Email: name + "@platform-system.iam.gserviceaccount.com", UniqueID: "10000000000000000000" + strconv.Itoa(number)}
}

type fixture struct {
	*servicenetworking.Service
	compute     *compute.Service
	networks    *apptest.ComputeStore[computedomain.Network]
	ranges      *apptest.ComputeStore[computedomain.GlobalAddress]
	connections *apptest.ComputeStore[domain.Connection]
	producers   *apptest.ComputeStore[domain.ProducerSubnetwork]
	network     string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	memory := apptest.NewMemory()
	policy := domainiam.Policy{MemberIDs: map[string]string{}}
	bind := func(role string, caller auth.Principal) {
		member := domainiam.ServiceAccountMember(caller.Email)
		policy.Bindings = append(policy.Bindings, domainiam.Binding{Role: role, Members: []string{member}})
		policy.MemberIDs[member] = caller.UniqueID
	}
	for role, caller := range roleOf {
		bind(role, caller)
	}
	bind("roles/servicenetworking.networksAdmin", snAdmin)
	bind("roles/compute.networkAdmin", snAdmin)
	memory.SetAdminPolicy(policy)
	if _, err := memory.Projects.Create(ctx, rmdomain.Project{ID: project}); err != nil {
		t.Fatal(err)
	}
	memory.Activate(project)
	number := must(memory.Projects.Get(ctx, project)).Number
	authorizer := &iam.Authorizer{Policies: memory.Policies, Hierarchy: memory.Hierarchy}
	f := &fixture{
		networks: apptest.NewNetworkStore(), ranges: apptest.NewGlobalAddressStore(),
		connections: apptest.NewConnectionStore(), producers: apptest.NewProducerSubnetworkStore(),
		network: "projects/" + strconv.FormatInt(number, 10) + "/global/networks/net-a",
	}
	nextID := uint64(1000)
	f.compute = &compute.Service{
		Topology: computedomain.Topology{
			Regions:        []computedomain.Region{{Name: "us-central1", Zones: []string{"us-central1-a"}, AutoSubnetRange: netip.MustParsePrefix("10.128.0.0/20")}},
			NetworkBackend: true,
		},
		Networks: f.networks, Subnetworks: apptest.NewSubnetworkStore(), GlobalAddresses: f.ranges,
		Connections: f.connections, ProducerSubnetworks: f.producers,
		Authorizer: authorizer, NewID: func() (uint64, error) { nextID++; return nextID, nil },
	}
	f.Service = &servicenetworking.Service{Compute: f.compute, Projects: memory.Projects, Authorizer: authorizer}
	must(f.compute.InsertNetwork(ctx, owner, computedomain.Network{Meta: computedomain.Meta{ProjectID: project, Name: "net-a"}}))
	f.networks.Reconcile(project, "", "net-a", nil)
	for name, block := range map[string]string{"sql-range": "10.60.0.0/16", "more-range": "10.70.0.0/16"} {
		prefix := netip.MustParsePrefix(block)
		must(f.compute.InsertGlobalAddress(ctx, netAdmin, computedomain.GlobalAddress{
			Meta: computedomain.Meta{ProjectID: project, Name: name}, Network: "net-a", PrefixLength: prefix.Bits(), Requested: prefix.Addr(),
		}))
		f.ranges.Reconcile(project, "", name, func(a *computedomain.GlobalAddress) { a.Range = prefix })
	}
	return f
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func wantStatus(t *testing.T, name string, err error, status apierror.Status) {
	t.Helper()
	if !apierror.Is(err, status) {
		t.Errorf("%s: got %v, want %s", name, err, status)
	}
}

// poll reads an operation as the API does.
func (f *fixture) poll(t *testing.T, op servicenetworking.Operation) servicenetworking.Polled {
	t.Helper()
	return must(f.GetOperation(ctx, owner, op))
}

func (f *fixture) connect(t *testing.T, ranges ...string) {
	t.Helper()
	op := must(f.CreateConnection(ctx, snAdmin, domain.ServiceName, f.network, ranges))
	if op.Failure != nil {
		t.Fatalf("connect: %v", op.Failure)
	}
	f.connections.Reconcile(project, "", "net-a", nil)
}

func TestConnectionLifecycle(t *testing.T) {
	f := newFixture(t)
	op := must(f.CreateConnection(ctx, snAdmin, domain.ServiceName, f.network, []string{"sql-range"}))
	if op.Failure != nil || op.Ref.Verb != operation.VerbCreate {
		t.Fatalf("create: %+v", op)
	}
	if polled := f.poll(t, op); polled.State.Done {
		t.Errorf("operation of a connection being set up: %+v", polled)
	}
	f.connections.Reconcile(project, "", "net-a", nil)
	polled := f.poll(t, op)
	if !polled.State.Done || polled.Connection == nil || polled.Connection.Network.String() != f.network {
		t.Errorf("operation of a connection set up: %+v", polled)
	}
	listed := must(f.ListConnections(ctx, viewer, domain.ServiceName, f.network))
	if len(listed) != 1 || listed[0].ReservedRanges[0] != "sql-range" {
		t.Errorf("list: %+v", listed)
	}

	again := must(f.CreateConnection(ctx, snAdmin, domain.ServiceName, f.network, []string{"sql-range"}))
	if again.Failure != nil || !f.poll(t, again).State.Done {
		t.Errorf("create again with the same ranges: %+v", again)
	}
	other := must(f.CreateConnection(ctx, snAdmin, domain.ServiceName, f.network, []string{"more-range"}))
	state := f.poll(t, other).State
	if !state.Done || state.Err == nil || state.Err.Status != apierror.FailedPrecondition || !strings.Contains(state.Err.Message, "Please use UpdateConnection") {
		t.Errorf("create again with other ranges: %+v", state)
	}
	if listed := must(f.ListConnections(ctx, viewer, domain.ServiceName, f.network)); len(listed[0].ReservedRanges) != 1 {
		t.Errorf("connection changed by a refused creation: %+v", listed)
	}

	updated := must(f.UpdateConnection(ctx, snAdmin, domain.ServiceName, f.network, []string{"sql-range", "more-range"}, false))
	if updated.Failure != nil || f.poll(t, updated).State.Done {
		t.Errorf("add a range: %+v", updated)
	}
	f.connections.Reconcile(project, "", "net-a", nil)
	if !f.poll(t, updated).State.Done {
		t.Error("operation of an added range")
	}

	deleted := must(f.DeleteConnection(ctx, snAdmin, domain.ServiceName, f.network))
	if deleted.Failure != nil || !f.poll(t, deleted).State.Done {
		t.Errorf("delete: %+v", deleted)
	}
	if listed := must(f.ListConnections(ctx, viewer, domain.ServiceName, f.network)); len(listed) != 0 {
		t.Errorf("list after delete: %+v", listed)
	}
}

func TestConnectionRequests(t *testing.T) {
	f := newFixture(t)
	_, err := f.CreateConnection(ctx, snAdmin, "example.googleapis.com", f.network, []string{"sql-range"})
	wantStatus(t, "unknown producer service", err, apierror.NotFound)
	_, err = f.ListConnections(ctx, viewer, domain.ServiceName, "")
	wantStatus(t, "list without a network", err, apierror.InvalidArgument)
	if listed := must(f.ListConnections(ctx, viewer, domain.ServiceName, f.network)); len(listed) != 0 {
		t.Errorf("network not connected: %+v", listed)
	}
	_, err = f.CreateConnection(ctx, snAdmin, domain.ServiceName, f.network, nil)
	wantStatus(t, "no range", err, apierror.InvalidArgument)
	for _, name := range []string{"ghost-range", "other-net-range"} {
		if name == "other-net-range" {
			must(f.compute.InsertNetwork(ctx, owner, computedomain.Network{Meta: computedomain.Meta{ProjectID: project, Name: "net-b"}}))
			must(f.compute.InsertGlobalAddress(ctx, owner, computedomain.GlobalAddress{Meta: computedomain.Meta{ProjectID: project, Name: name}, Network: "net-b", PrefixLength: 16}))
		}
		op := must(f.CreateConnection(ctx, snAdmin, domain.ServiceName, f.network, []string{name}))
		state := f.poll(t, op).State
		if state.Err == nil || !strings.Contains(state.Err.Message, name) {
			t.Errorf("range %s: %+v", name, state)
		}
	}
	if listed := must(f.ListConnections(ctx, viewer, domain.ServiceName, f.network)); len(listed) != 0 {
		t.Errorf("connection after refused ranges: %+v", listed)
	}
}

func TestConnectionPermissions(t *testing.T) {
	f := newFixture(t)
	_, err := f.CreateConnection(ctx, netAdmin, domain.ServiceName, f.network, []string{"sql-range"})
	wantStatus(t, "network administrator alone", err, apierror.PermissionDenied)
	_, err = f.CreateConnection(ctx, viewer, domain.ServiceName, f.network, []string{"sql-range"})
	wantStatus(t, "viewer", err, apierror.PermissionDenied)
	if _, err := f.ListConnections(ctx, viewer, domain.ServiceName, f.network); err != nil {
		t.Errorf("viewer lists: %v", err)
	}
	_, missing := f.ListConnections(ctx, stranger, domain.ServiceName, "projects/999/global/networks/net-a")
	_, forbidden := f.ListConnections(ctx, stranger, domain.ServiceName, f.network)
	wantStatus(t, "missing project", missing, apierror.PermissionDenied)
	wantStatus(t, "project of someone else", forbidden, apierror.PermissionDenied)
	if strings.Contains(forbidden.Error(), project) {
		t.Errorf("the refusal names the project: %v", forbidden)
	}
	f.connect(t, "sql-range")
	_, err = f.DeleteConnection(ctx, viewer, domain.ServiceName, f.network)
	wantStatus(t, "viewer deletes", err, apierror.PermissionDenied)
	_, err = f.GetOperation(ctx, stranger, servicenetworking.Operation{Ref: operation.Ref{Kind: compute.KindConnection, Namespace: project, Name: "net-a"}})
	wantStatus(t, "stranger polls", err, apierror.PermissionDenied)
}

func TestRangeChanges(t *testing.T) {
	f := newFixture(t)
	f.connect(t, "sql-range", "more-range")
	failure := func(op servicenetworking.Operation) *apierror.Error {
		t.Helper()
		return f.poll(t, op).State.Err
	}
	if err := failure(must(f.UpdateConnection(ctx, snAdmin, domain.ServiceName, f.network, []string{"sql-range"}, false))); err == nil ||
		err.Status != apierror.FailedPrecondition {
		t.Errorf("remove without force: %v", err)
	}
	block := must(f.Take(ctx, domain.ProducerSubnetwork{Meta: computedomain.Meta{ProjectID: project, Name: "sql-a"}, Connection: "net-a",
		Request: domain.BlockRequest{PrefixLength: 24, Range: "more-range"}}))
	if block.Name != "sql-a" {
		t.Errorf("taken block: %+v", block)
	}
	if err := failure(must(f.UpdateConnection(ctx, snAdmin, domain.ServiceName, f.network, []string{"sql-range"}, true))); err == nil ||
		!strings.Contains(err.Message, "more-range") {
		t.Errorf("remove a used range: %v", err)
	}
	if err := failure(must(f.DeleteConnection(ctx, snAdmin, domain.ServiceName, f.network))); err == nil || err.Status != apierror.FailedPrecondition {
		t.Errorf("delete a connection in use: %v", err)
	}
	if listed := must(f.ListConnections(ctx, viewer, domain.ServiceName, f.network)); len(listed) != 1 || len(listed[0].ReservedRanges) != 2 {
		t.Errorf("connection changed by refusals: %+v", listed)
	}
	if err := f.Release(ctx, project, "sql-a"); err != nil {
		t.Fatal(err)
	}
	if err := f.Release(ctx, project, "sql-a"); err != nil {
		t.Errorf("release twice: %v", err)
	}
	must(f.Take(ctx, domain.ProducerSubnetwork{Meta: computedomain.Meta{ProjectID: project, Name: "sql-any"}, Connection: "net-a",
		Request: domain.BlockRequest{PrefixLength: 24}}))
	if err := failure(must(f.UpdateConnection(ctx, snAdmin, domain.ServiceName, f.network, []string{"sql-range"}, true))); err == nil ||
		!strings.Contains(err.Message, "more-range") {
		t.Errorf("remove a range a block still picking from any range may land in: %v", err)
	}
	if err := f.Release(ctx, project, "sql-any"); err != nil {
		t.Fatal(err)
	}
	if op := must(f.UpdateConnection(ctx, snAdmin, domain.ServiceName, f.network, []string{"sql-range"}, true)); op.Failure != nil {
		t.Errorf("remove a free range with force: %v", op.Failure)
	}
}

func TestTake(t *testing.T) {
	f := newFixture(t)
	request := domain.ProducerSubnetwork{Meta: computedomain.Meta{ProjectID: project, Name: "sql-a"}, Connection: "net-a",
		Request: domain.BlockRequest{PrefixLength: 24}}
	_, err := f.Take(ctx, request)
	wantStatus(t, "no connection", err, apierror.FailedPrecondition)
	f.connect(t, "sql-range")
	first := must(f.Take(ctx, request))
	if again := must(f.Take(ctx, request)); again.UID != first.UID {
		t.Errorf("take twice: %+v, %+v", first, again)
	}
	request.Name, request.Request.Range = "sql-b", "more-range"
	_, err = f.Take(ctx, request)
	wantStatus(t, "range outside the connection", err, apierror.InvalidArgument)
}
