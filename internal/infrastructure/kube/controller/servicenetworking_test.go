package controller_test

import (
	"slices"
	"strings"
	"testing"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/nad"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

func globalAddress(name, network string, prefixLength int32, address string) *v1alpha1.ComputeGlobalAddress {
	return &v1alpha1.ComputeGlobalAddress{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       v1alpha1.ComputeGlobalAddressSpec{ID: "3", Network: network, PrefixLength: prefixLength, Address: address},
	}
}

func (b backend) reservedRange(name, network string, prefixLength int32, address string) *v1alpha1.ComputeGlobalAddress {
	b.t.Helper()
	reserved := globalAddress(name, network, prefixLength, address)
	b.create(reserved)
	b.ready(reserved)
	return reserved
}

func (b backend) connection(network string, ranges ...string) *v1alpha1.ServiceNetworkingConnection {
	b.t.Helper()
	connection := &v1alpha1.ServiceNetworkingConnection{
		ObjectMeta: metav1.ObjectMeta{Name: network},
		Spec:       v1alpha1.ServiceNetworkingConnectionSpec{Service: "servicenetworking.googleapis.com", ReservedPeeringRanges: ranges},
	}
	b.create(connection)
	b.ready(connection)
	return connection
}

func producerSubnetwork(name string, prefixLength int32) *v1alpha1.ProducerSubnetwork {
	return &v1alpha1.ProducerSubnetwork{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       v1alpha1.ProducerSubnetworkSpec{Connection: "net-a", Region: kubetest.Region, PrefixLength: prefixLength},
	}
}

func (b backend) delete(object client.Object) {
	b.t.Helper()
	if err := b.env.Client.Delete(ctx, object); err != nil {
		b.t.Fatal(err)
	}
}

func TestGlobalAddressReconciler(t *testing.T) {
	b := startBackend(t, kubetest.Topology(true))
	b.network("net-a", false)
	b.ready(b.subnetwork("sub-a", "net-a", "10.0.0.0/20"))

	t.Run("a stated block is checked in creation order", func(t *testing.T) {
		first, second := globalAddress("range-a", "net-a", 16, "10.60.0.0"), globalAddress("range-b", "net-a", 20, "10.60.16.0")
		b.create(first)
		b.create(second)
		b.ready(first)
		if message := b.failed(second, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "range-a") {
			t.Errorf("failure message: %s", message)
		}
		if !b.get(first) || first.Status.Address != "10.60.0.0" || !b.get(second) || second.Status.Address != "" {
			t.Errorf("blocks: %q, %q", first.Status.Address, second.Status.Address)
		}
	})

	t.Run("a block is picked when none is stated", func(t *testing.T) {
		// 10.0.0.0/20 is a subnetwork, 10.60.0.0/16 a range: the first free /16 is 10.1.0.0/16.
		if picked := b.reservedRange("range-c", "net-a", 16, ""); picked.Status.Address != "10.1.0.0" {
			t.Errorf("picked block: %s", picked.Status.Address)
		}
		if picked := b.reservedRange("range-d", "net-a", 24, ""); picked.Status.Address != "10.0.16.0" {
			t.Errorf("picked block: %s", picked.Status.Address)
		}
	})

	t.Run("a stated block over a cluster range", func(t *testing.T) {
		reserved := globalAddress("range-e", "net-a", 16, "10.244.0.0")
		b.create(reserved)
		b.failed(reserved, v1alpha1.ReasonBackendFailed)
	})

	t.Run("a stated block over the external network", func(t *testing.T) {
		reserved := globalAddress("range-f", "net-a", 24, "203.0.113.0")
		b.create(reserved)
		if message := b.failed(reserved, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "reserves") {
			t.Errorf("failure message: %s", message)
		}
	})

	t.Run("a subnetwork over a range reserved before it", func(t *testing.T) {
		late := b.subnetwork("sub-late", "net-a", "10.60.128.0/24")
		if message := b.failed(late, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "range-a") {
			t.Errorf("failure message: %s", message)
		}
		if b.get(&kubeovn.Subnet{ObjectMeta: metav1.ObjectMeta{Name: backendName(late)}}) {
			t.Error("no subnet may be created for a subnetwork over a reserved range")
		}
	})
}

func TestConnectionReconciler(t *testing.T) {
	b := startBackend(t, kubetest.Topology(true))
	network := b.network("net-a", false)
	b.ready(b.subnetwork("sub-a", "net-a", "10.10.0.0/24"))
	b.reservedRange("sql-range", "net-a", 16, "10.60.0.0")
	connection := b.connection("net-a", "sql-range")

	consumerVPC := &kubeovn.Vpc{ObjectMeta: metav1.ObjectMeta{Name: backendName(network)}}
	producerVPC := &kubeovn.Vpc{ObjectMeta: metav1.ObjectMeta{Name: backendName(connection)}}
	if !b.get(connection) || connection.Status.EndpointIndex == nil || *connection.Status.EndpointIndex != 0 || connection.Status.ProducerNetwork != producerVPC.Name {
		t.Fatalf("connection status: %+v", connection.Status)
	}
	wantConsumer := []kubeovn.StaticRoute{{CIDR: "10.60.0.0/16", NextHopIP: "169.254.128.2", Policy: kubeovn.RoutePolicyDestination}}
	eventually(t, "the consumer side of the peering", func() bool {
		return b.get(consumerVPC) && slices.Equal(consumerVPC.Spec.StaticRoutes, wantConsumer) &&
			slices.Equal(consumerVPC.Spec.VpcPeerings, []kubeovn.VpcPeering{{RemoteVpc: producerVPC.Name, LocalConnectIP: "169.254.128.1/30"}})
	})
	if !b.get(producerVPC) || !slices.Equal(producerVPC.Spec.VpcPeerings, []kubeovn.VpcPeering{{RemoteVpc: consumerVPC.Name, LocalConnectIP: "169.254.128.2/30"}}) {
		t.Errorf("producer peering: %+v", producerVPC.Spec)
	}

	t.Run("producer routes follow the subnetworks", func(t *testing.T) {
		b.ready(b.subnetwork("sub-b", "net-a", "10.10.1.0/24"))
		want := []kubeovn.StaticRoute{
			{CIDR: "10.10.0.0/24", NextHopIP: "169.254.128.1", Policy: kubeovn.RoutePolicyDestination},
			{CIDR: "10.10.1.0/24", NextHopIP: "169.254.128.1", Policy: kubeovn.RoutePolicyDestination},
		}
		eventually(t, "routes to both subnetworks", func() bool { return b.get(producerVPC) && slices.Equal(producerVPC.Spec.StaticRoutes, want) })
	})

	t.Run("an added range is routed before the connection is ready again", func(t *testing.T) {
		b.reservedRange("more-range", "net-a", 16, "10.80.0.0")
		if !b.get(connection) {
			t.Fatal("connection gone")
		}
		connection.Spec.ReservedPeeringRanges = []string{"sql-range", "more-range"}
		if err := b.env.Client.Update(ctx, connection); err != nil {
			t.Fatal(err)
		}
		b.ready(connection)
		want := []kubeovn.StaticRoute{
			{CIDR: "10.60.0.0/16", NextHopIP: "169.254.128.2", Policy: kubeovn.RoutePolicyDestination},
			{CIDR: "10.80.0.0/16", NextHopIP: "169.254.128.2", Policy: kubeovn.RoutePolicyDestination},
		}
		if !b.get(consumerVPC) || !slices.Equal(consumerVPC.Spec.StaticRoutes, want) {
			t.Errorf("consumer routes once the connection is ready: %+v", consumerVPC.Spec.StaticRoutes)
		}
		connection.Spec.ReservedPeeringRanges = []string{"sql-range"}
		if err := b.env.Client.Update(ctx, connection); err != nil {
			t.Fatal(err)
		}
		b.ready(connection)
		eventually(t, "the dropped range to leave the consumer routes", func() bool {
			return b.get(consumerVPC) && slices.Equal(consumerVPC.Spec.StaticRoutes, wantConsumer)
		})
	})

	t.Run("a second connection gets the next link", func(t *testing.T) {
		b.network("net-b", false)
		b.reservedRange("other-range", "net-b", 16, "10.70.0.0")
		other := b.connection("net-b", "other-range")
		if !b.get(other) || other.Status.EndpointIndex == nil || *other.Status.EndpointIndex != 1 {
			t.Errorf("second link: %+v", other.Status)
		}
	})

	t.Run("a range that holds no block fails its connection", func(t *testing.T) {
		b.network("net-c", false)
		failedRange := globalAddress("bad-range", "net-c", 16, "10.244.0.0")
		b.create(failedRange)
		b.failed(failedRange, v1alpha1.ReasonBackendFailed)
		broken := &v1alpha1.ServiceNetworkingConnection{
			ObjectMeta: metav1.ObjectMeta{Name: "net-c"},
			Spec:       v1alpha1.ServiceNetworkingConnectionSpec{Service: "servicenetworking.googleapis.com", ReservedPeeringRanges: []string{"bad-range"}},
		}
		b.create(broken)
		if message := b.failed(broken, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "bad-range") {
			t.Errorf("failure: %q", message)
		}
		if !b.get(broken) {
			t.Fatal("connection gone")
		}
		broken.Spec.ReservedPeeringRanges = []string{"sql-range"}
		if err := b.env.Client.Update(ctx, broken); err != nil {
			t.Fatal(err)
		}
		if message := b.failed(broken, v1alpha1.ReasonBackendFailed); !strings.Contains(message, `belongs to network "net-a"`) {
			t.Errorf("range of another network: %q", message)
		}
		b.delete(broken)
		b.delete(failedRange)
	})

	t.Run("producer subnetworks", func(t *testing.T) {
		first := producerSubnetwork("sql-a", 24)
		b.create(first)
		b.ready(first)
		second := producerSubnetwork("sql-b", 24)
		b.create(second)
		b.ready(second)
		if first.Status.CIDR != "10.60.0.0/24" || first.Status.Gateway != "10.60.0.1" || first.Status.Range != "sql-range" || second.Status.CIDR != "10.60.1.0/24" {
			t.Errorf("blocks: %+v, %+v", first.Status, second.Status)
		}
		subnet := &kubeovn.Subnet{ObjectMeta: metav1.ObjectMeta{Name: first.Status.Attachment}}
		attachment := &nad.NetworkAttachmentDefinition{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: first.Status.Attachment}}
		if !b.get(subnet) || subnet.Spec.Vpc != producerVPC.Name || subnet.Spec.CIDRBlock != "10.60.0.0/24" || !b.get(attachment) {
			t.Errorf("subnet: %+v", subnet.Spec)
		}

		exhausted := producerSubnetwork("sql-big", 15)
		b.create(exhausted)
		if message := b.failed(exhausted, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "exhausted") {
			t.Errorf("failure message: %s", message)
		}
		if b.get(&kubeovn.Subnet{ObjectMeta: metav1.ObjectMeta{Name: backendName(exhausted)}}) ||
			b.get(&nad.NetworkAttachmentDefinition{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: backendName(exhausted)}}) {
			t.Error("a block that found no room has a subnet or an attachment")
		}

		for _, block := range []*v1alpha1.ProducerSubnetwork{first, second, exhausted} {
			b.delete(block)
		}
		eventually(t, "the blocks and their subnets to go", func() bool { return b.gone(first) && b.gone(second) && b.gone(subnet) && b.gone(attachment) })
	})

	t.Run("deletion", func(t *testing.T) {
		b.delete(connection)
		eventually(t, "the connection and its producer VPC to go, and the consumer to let go of the peering", func() bool {
			return b.gone(connection) && b.gone(producerVPC) && b.get(consumerVPC) && len(consumerVPC.Spec.VpcPeerings) == 0 && len(consumerVPC.Spec.StaticRoutes) == 0
		})
	})
}

func TestPeeringNextToAPartialNAT(t *testing.T) {
	b := startBackend(t, kubetest.Topology(true))
	network := b.network("net-a", false)
	b.ready(b.subnetwork("sub-a", "net-a", "10.10.0.0/24"))
	b.ready(b.subnetwork("sub-b", "net-a", "10.10.1.0/24"))
	natted := router("router-a", v1alpha1.RouterNAT{Name: "nat-a", Subnetworks: []string{"sub-a"}})
	b.create(natted)
	b.ready(natted)
	b.reservedRange("sql-range", "net-a", 16, "10.60.0.0")
	b.connection("net-a", "sql-range")

	vpc := &kubeovn.Vpc{ObjectMeta: metav1.ObjectMeta{Name: backendName(network)}}
	wantPolicies := []kubeovn.PolicyRoute{
		{Priority: 2000, Match: "ip4.dst == 10.10.0.0/24", Action: "allow"},
		{Priority: 2000, Match: "ip4.dst == 10.10.1.0/24", Action: "allow"},
		{Priority: 2000, Match: "ip4.dst == 10.60.0.0/16", Action: "allow"},
		{Priority: 1000, Match: "ip4.src == 10.10.1.0/24", Action: "drop"},
	}
	eventually(t, "the default route, the peering route and the policies together", func() bool {
		if !b.get(vpc) || !slices.Equal(vpc.Spec.PolicyRoutes, wantPolicies) || len(vpc.Spec.StaticRoutes) != 2 {
			return false
		}
		return slices.ContainsFunc(vpc.Spec.StaticRoutes, func(r kubeovn.StaticRoute) bool { return r.CIDR == "0.0.0.0/0" }) &&
			slices.ContainsFunc(vpc.Spec.StaticRoutes, func(r kubeovn.StaticRoute) bool { return r.CIDR == "10.60.0.0/16" && r.NextHopIP == "169.254.128.2" })
	})
}

func TestProjectDeletionReleasesPrivateServicesAccess(t *testing.T) {
	b := startBackend(t, kubetest.Topology(true))
	b.network("net-a", false)
	b.ready(b.subnetwork("sub-a", "net-a", "10.10.0.0/24"))
	b.reservedRange("sql-range", "net-a", 16, "10.60.0.0")
	b.connection("net-a", "sql-range")
	block := producerSubnetwork("sql-a", 24)
	b.create(block)
	b.ready(block)

	for _, kind := range []client.Object{
		&v1alpha1.ComputeNetwork{}, &v1alpha1.ComputeSubnetwork{}, &v1alpha1.ComputeGlobalAddress{},
		&v1alpha1.ServiceNetworkingConnection{}, &v1alpha1.ProducerSubnetwork{},
	} {
		if err := b.env.Client.DeleteAllOf(ctx, kind, client.InNamespace(netNamespace)); err != nil {
			t.Fatal(err)
		}
	}
	ofProject := client.MatchingLabels{v1alpha1.ProjectIDLabel: netProject}
	eventually(t, "every object made for the project to go", func() bool {
		for _, list := range []client.ObjectList{&v1alpha1.ServiceNetworkingConnectionList{}, &v1alpha1.ProducerSubnetworkList{}, &v1alpha1.ComputeNetworkList{}} {
			if err := b.env.Client.List(ctx, list, client.InNamespace(netNamespace)); err != nil || apimeta.LenList(list) != 0 {
				return false
			}
		}
		for _, list := range []client.ObjectList{&kubeovn.VpcList{}, &kubeovn.SubnetList{}, &nad.NetworkAttachmentDefinitionList{}} {
			if err := b.env.Client.List(ctx, list, ofProject); err != nil || apimeta.LenList(list) != 0 {
				return false
			}
		}
		return true
	})
}
