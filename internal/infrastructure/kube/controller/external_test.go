package controller_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/controller"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

func (b backend) address(name string) *v1alpha1.ComputeAddress {
	b.t.Helper()
	address := &v1alpha1.ComputeAddress{
		ObjectMeta: metav1.ObjectMeta{Name: kubetest.Region + "." + name},
		Spec:       v1alpha1.ComputeAddressSpec{ID: "7", Name: name, Region: kubetest.Region, NetworkTier: "PREMIUM"},
	}
	b.create(address)
	return address
}

// externalInstance creates a running instance with an access configuration, ephemeral when no
// IP is given.
func (b backend) externalInstance(name, natIP string) *v1alpha1.ComputeInstance {
	b.t.Helper()
	b.disk(name, "pd-standard", 10, nil)
	instance := &v1alpha1.ComputeInstance{
		ObjectMeta: metav1.ObjectMeta{Name: kubetest.Zone + "." + name},
		Spec: v1alpha1.ComputeInstanceSpec{
			ID: "9", Name: name, Zone: kubetest.Zone, MachineType: "e2-micro", Running: true, Disks: []v1alpha1.InstanceDisk{bootDisk(name)},
			NetworkInterface: v1alpha1.InstanceNetworkInterface{
				Network: "net-a", Subnetwork: "sub-a",
				AccessConfigs: []v1alpha1.InstanceAccessConfig{{Name: "External NAT", Type: "ONE_TO_ONE_NAT", NetworkTier: "PREMIUM", NatIP: natIP}},
			},
		},
	}
	b.create(instance)
	return instance
}

func (b backend) netA() *v1alpha1.ComputeNetwork {
	b.t.Helper()
	network := &v1alpha1.ComputeNetwork{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "net-a"}}
	if !b.get(network) {
		b.t.Fatal("network net-a is gone")
	}
	return network
}

func (b backend) ownedBy(owner client.Object, list client.ObjectList) int {
	b.t.Helper()
	if err := b.env.Client.List(ctx, list, client.MatchingLabels{ownerUID: string(owner.GetUID())}); err != nil {
		b.t.Fatal(err)
	}
	switch typed := list.(type) {
	case *kubeovn.IptablesEIPList:
		return len(typed.Items)
	case *kubeovn.IptablesFIPRuleList:
		return len(typed.Items)
	case *kubeovn.VipList:
		return len(typed.Items)
	}
	b.t.Fatalf("unexpected list %T", list)
	return 0
}

func TestEphemeralExternalAddress(t *testing.T) {
	b := startInstances(t)
	network := b.netA()
	vpc := &kubeovn.Vpc{ObjectMeta: metav1.ObjectMeta{Name: backendName(network)}}
	gateway := &kubeovn.VpcNatGateway{ObjectMeta: metav1.ObjectMeta{Name: backendName(network)}}
	if b.get(gateway) {
		t.Fatal("a network with no NAT and no external address needs no gateway")
	}

	instance := b.externalInstance("vm-1", "")
	b.ready(instance)
	address := &kubeovn.IptablesEIP{ObjectMeta: metav1.ObjectMeta{Name: backendName(instance)}}
	mapping := &kubeovn.IptablesFIPRule{ObjectMeta: metav1.ObjectMeta{Name: backendName(instance)}}
	if !b.get(gateway) || !b.get(address) || !b.get(mapping) {
		t.Fatal("an instance with an access configuration needs a gateway, an address and a mapping")
	}
	if address.Spec.NatGwDp != gateway.Name || address.Spec.ExternalSubnet != kubetest.ExternalSubnet ||
		mapping.Spec.EIP != address.Name || mapping.Spec.InternalIP != instance.Status.NetworkIP {
		t.Errorf("address %+v, mapping %+v", address.Spec, mapping.Spec)
	}
	if instance.Status.ExternalIP == "" || instance.Status.ExternalIP != address.Status.IP {
		t.Errorf("external IP of the instance: %q, address %q", instance.Status.ExternalIP, address.Status.IP)
	}
	// Without a NAT, only the instance holding an external address may leave the network.
	want := []kubeovn.PolicyRoute{
		{Priority: 2000, Match: "ip4.dst == 10.10.0.0/24", Action: "allow"},
		{Priority: 1500, Match: "ip4.src == " + instance.Status.NetworkIP + "/32", Action: "allow"},
		{Priority: 1000, Match: "ip4.src == 10.10.0.0/24", Action: "drop"},
	}
	eventually(t, "the routes that let the instance out", func() bool {
		return b.get(vpc) && slices.Equal(vpc.Spec.PolicyRoutes, want) && len(vpc.Spec.StaticRoutes) == 1 &&
			vpc.Spec.StaticRoutes[0].NextHopIP == "10.10.0.254"
	})

	t.Run("released on stop", func(t *testing.T) {
		b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Running = false })
		b.ready(instance)
		if instance.Status.ExternalIP != "" || b.ownedBy(instance, &kubeovn.IptablesEIPList{}) != 0 || b.ownedBy(instance, &kubeovn.IptablesFIPRuleList{}) != 0 {
			t.Errorf("a stopped instance keeps its ephemeral address: %q", instance.Status.ExternalIP)
		}
		eventually(t, "the gateway no longer needed and its routes to go", func() bool {
			return b.gone(gateway) && b.get(vpc) && len(vpc.Spec.StaticRoutes) == 0 && len(vpc.Spec.PolicyRoutes) == 0
		})
		b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Running = true })
		b.ready(instance)
		if instance.Status.ExternalIP == "" {
			t.Error("a started instance gets an external address again")
		}
	})

	t.Run("released with its access configuration", func(t *testing.T) {
		b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.NetworkInterface.AccessConfigs = nil })
		b.ready(instance)
		if instance.Status.ExternalIP != "" || b.ownedBy(instance, &kubeovn.IptablesEIPList{}) != 0 {
			t.Errorf("an instance without access configuration keeps an address: %q", instance.Status.ExternalIP)
		}
	})

	t.Run("released when deleted", func(t *testing.T) {
		doomed := b.externalInstance("vm-2", "")
		b.ready(doomed)
		uid := doomed.UID
		if err := b.env.Client.Delete(ctx, doomed); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the instance and its address to go", func() bool {
			addresses := &kubeovn.IptablesEIPList{}
			return b.gone(doomed) && b.env.Client.List(ctx, addresses, client.MatchingLabels{ownerUID: string(uid)}) == nil && len(addresses.Items) == 0
		})
	})
}

func TestStaticExternalAddress(t *testing.T) {
	b := startInstances(t)
	// An IP of the external network held by something the platform did not make is never taken.
	foreign := &kubeovn.Vip{ObjectMeta: metav1.ObjectMeta{Name: "foreign"}, Spec: kubeovn.VipSpec{Subnet: kubetest.ExternalSubnet}}
	if err := b.env.Client.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the foreign reservation to get its IP", func() bool { return b.get(foreign) && foreign.Status.V4IP != "" })

	address := b.address("web")
	b.ready(address)
	ip := address.Status.Address
	reservation := &kubeovn.Vip{ObjectMeta: metav1.ObjectMeta{Name: backendName(address)}}
	if ip == "" || ip == foreign.Status.V4IP || !b.get(reservation) || reservation.Status.V4IP != ip || reservation.Spec.Subnet != kubetest.ExternalSubnet {
		t.Fatalf("reserved address: %q, reservation %+v", ip, reservation)
	}

	instance := b.externalInstance("vm-1", ip)
	b.ready(instance)
	onGateway := &kubeovn.IptablesEIP{ObjectMeta: metav1.ObjectMeta{Name: backendName(address)}}
	mapping := &kubeovn.IptablesFIPRule{ObjectMeta: metav1.ObjectMeta{Name: backendName(instance)}}
	if !b.get(address) || !slices.Equal(address.Status.Users, []string{instance.Name}) || address.Status.EIP != onGateway.Name {
		t.Errorf("address in use: %+v", address.Status)
	}
	if !b.gone(reservation) || !b.get(onGateway) || onGateway.Spec.V4IP != ip || onGateway.Spec.NatGwDp != b.netA().Status.Gateway {
		t.Errorf("the IP must move to the gateway: %+v", onGateway.Spec)
	}
	if !b.get(mapping) || mapping.Spec.EIP != onGateway.Name || instance.Status.ExternalIP != ip || b.ownedBy(instance, &kubeovn.IptablesEIPList{}) != 0 {
		t.Errorf("mapping %+v, external IP %q", mapping.Spec, instance.Status.ExternalIP)
	}

	t.Run("one user at a time", func(t *testing.T) {
		rival := b.externalInstance("vm-2", ip)
		if message := b.failed(rival, v1alpha1.ReasonBackendFailed); !strings.Contains(message, `in use by instance "vm-1"`) {
			t.Errorf("a second instance on the address: %s", message)
		}
		if err := b.env.Client.Delete(ctx, rival); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the rival to go", func() bool { return b.gone(rival) })
	})

	t.Run("kept while stopped", func(t *testing.T) {
		b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Running = false })
		b.ready(instance)
		if instance.Status.ExternalIP != ip || !b.get(address) || len(address.Status.Users) != 1 {
			t.Errorf("a stopped instance keeps its static address: %q, %+v", instance.Status.ExternalIP, address.Status)
		}
	})

	t.Run("released with the access configuration", func(t *testing.T) {
		b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.NetworkInterface.AccessConfigs = nil })
		b.ready(instance)
		eventually(t, "the address to be reserved again with its IP", func() bool {
			return b.get(address) && len(address.Status.Users) == 0 && address.Status.EIP == "" && address.Status.Address == ip &&
				b.gone(onGateway) && b.get(reservation) && reservation.Status.V4IP == ip
		})
		if instance.Status.ExternalIP != "" || !b.gone(mapping) {
			t.Errorf("the instance still maps the address: %q", instance.Status.ExternalIP)
		}
	})

	t.Run("deleted", func(t *testing.T) {
		if err := b.env.Client.Delete(ctx, address); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the address and its reservation to go", func() bool { return b.gone(address) && b.gone(reservation) })
		if !b.get(foreign) {
			t.Error("the foreign reservation must stay")
		}
	})
}

func TestStaticAddressesPastTheQuota(t *testing.T) {
	topology := kubetest.InstanceTopology()
	topology.Quotas = compute.Quotas{StaticAddresses: 1}
	b := startInstancesOn(t, topology)
	first, second := b.address("first"), b.address("second")
	firstCondition, secondCondition := b.waitSettled(first), b.waitSettled(second)
	ready, refused := first, second
	if firstCondition.Status != metav1.ConditionTrue {
		ready, refused = second, first
		firstCondition, secondCondition = secondCondition, firstCondition
	}
	if firstCondition.Status != metav1.ConditionTrue || !strings.Contains(secondCondition.Message, "quota exceeded") {
		t.Errorf("two addresses at once past a quota of one: %+v, %+v", firstCondition, secondCondition)
	}
	if b.get(refused) && refused.Status.Address != "" || b.get(ready) && ready.Status.Address == "" {
		t.Errorf("only the address admitted holds an IP: %q, %q", ready.Status.Address, refused.Status.Address)
	}
}

// waitSettled waits until an address is ready or failed, and returns its condition.
func (b backend) waitSettled(address *v1alpha1.ComputeAddress) metav1.Condition {
	b.t.Helper()
	var settled metav1.Condition
	eventually(b.t, address.Name+" to settle", func() bool {
		condition := b.condition(address)
		if condition == nil || condition.Reason == v1alpha1.ReasonProvisioning {
			return false
		}
		settled = *condition
		return true
	})
	return settled
}

func TestExternalAddressesOfAnExhaustedNetwork(t *testing.T) {
	b := startInstances(t)
	external := &kubeovn.Subnet{ObjectMeta: metav1.ObjectMeta{Name: kubetest.ExternalSubnet}}
	if !b.get(external) {
		t.Fatal("external subnet missing")
	}
	external.Status.V4UsingIPs, external.Status.V4AvailableIPs = 250, 0
	if err := b.env.Client.Status().Update(ctx, external); err != nil {
		t.Fatal(err)
	}
	if message := b.failed(b.address("starved"), v1alpha1.ReasonBackendFailed); !strings.Contains(message, "no free address") {
		t.Errorf("address on an exhausted network: %s", message)
	}
	if message := b.failed(b.externalInstance("vm-1", ""), v1alpha1.ReasonBackendFailed); !strings.Contains(message, "no free address") {
		t.Errorf("instance on an exhausted network: %s", message)
	}
}

func TestInstancesPastTheInUseQuota(t *testing.T) {
	topology := kubetest.InstanceTopology()
	topology.Quotas = compute.Quotas{InUseAddresses: 1}
	b := startInstancesOn(t, topology)
	first := b.externalInstance("vm-1", "")
	b.ready(first)
	second := b.externalInstance("vm-2", "")
	if message := b.failed(second, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "quota exceeded") {
		t.Errorf("instance past the in-use quota: %s", message)
	}
	if b.get(second) && second.Status.Phase != compute.InstanceRunning {
		t.Errorf("the machine runs without an external address: %s", second.Status.Phase)
	}
	// The instance refused an address stays in the network: only the first may leave it.
	vpc := &kubeovn.Vpc{ObjectMeta: metav1.ObjectMeta{Name: backendName(b.netA())}}
	eventually(t, "routes that let out only the instance holding an address", func() bool {
		if !b.get(vpc) || !b.get(first) || !b.get(second) || second.Status.NetworkIP == "" {
			return false
		}
		allowed := false
		for _, route := range vpc.Spec.PolicyRoutes {
			if route.Match == "ip4.src == "+second.Status.NetworkIP+"/32" {
				return false
			}
			allowed = allowed || route.Match == "ip4.src == "+first.Status.NetworkIP+"/32"
		}
		return allowed
	})
}

// TestInstancesCountThePublicAddressesOfSQLInstances checks that the public address an SQL instance
// holds is one of the project's addresses in use: an instance asking for one past the quota is refused.
func TestInstancesCountThePublicAddressesOfSQLInstances(t *testing.T) {
	topology := kubetest.InstanceTopology()
	topology.Quotas = compute.Quotas{InUseAddresses: 1}
	b := startInstancesOn(t, topology)
	b.create(&kubeovn.Vip{ObjectMeta: metav1.ObjectMeta{
		Name: "db-1",
		Labels: map[string]string{
			v1alpha1.ProjectIDLabel: netProject, "cloudk8s.dev/owner-kind": "SQLInstance", v1alpha1.OwnerUIDLabel: "sql-instance-uid",
		},
	}})
	refused := b.externalInstance("vm-1", "")
	if message := b.failed(refused, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "external addresses in use") {
		t.Errorf("instance past the in-use quota held by an SQL instance: %s", message)
	}
}

func TestAccessConfigurationsWithoutExternalNetwork(t *testing.T) {
	topology := kubetest.InstanceTopology()
	topology.ExternalSubnet = ""
	b := startInstancesOn(t, topology)
	instance := b.externalInstance("vm-1", "")
	b.ready(instance)
	if instance.Status.ExternalIP != "" || b.get(&kubeovn.VpcNatGateway{ObjectMeta: metav1.ObjectMeta{Name: backendName(b.netA())}}) {
		t.Errorf("an installation without external network gives no address: %q", instance.Status.ExternalIP)
	}
}

func TestIPOfAStaticAddressIsGivenBack(t *testing.T) {
	b := startInstances(t)
	address := b.address("web")
	b.ready(address)
	if !b.get(address) || address.Status.Address == "" {
		t.Fatalf("reserved address without an IP: %+v", address.Status)
	}
	taker := &kubeovn.IptablesEIP{ObjectMeta: metav1.ObjectMeta{Name: "cloud-taker"}}
	b.create(taker)
	waitingFor, err := controller.GiveBackHeldIP(ctx, b.env.Client, taker, address.Status.Address, address.UID)
	if err != nil || waitingFor != "" || !b.get(taker) {
		t.Errorf("the address's own object keeps its IP: %q %v", waitingFor, err)
	}
	waitingFor, err = controller.GiveBackHeldIP(ctx, b.env.Client, taker, address.Status.Address, "")
	if err != nil || waitingFor == "" {
		t.Fatalf("an object holding the IP of an address gives it back: %q %v", waitingFor, err)
	}
	eventually(t, "the taker to be deleted", func() bool { return b.gone(taker) })
}

func TestTwoInstancesOnOneAddressAtOnce(t *testing.T) {
	b := startInstances(t)
	address := b.address("web")
	b.ready(address)
	first, second := b.externalInstance("vm-1", address.Status.Address), b.externalInstance("vm-2", address.Status.Address)
	conditions := map[string]metav1.Condition{}
	for _, instance := range []*v1alpha1.ComputeInstance{first, second} {
		eventually(t, instance.Name+" to settle", func() bool {
			condition := b.condition(instance)
			if condition == nil || condition.Reason == v1alpha1.ReasonProvisioning {
				return false
			}
			conditions[instance.Name] = *condition
			return true
		})
	}
	winner, loser := first, second
	if conditions[first.Name].Status != metav1.ConditionTrue {
		winner, loser = second, first
	}
	if conditions[winner.Name].Status != metav1.ConditionTrue ||
		!strings.Contains(conditions[loser.Name].Message, `address "web" is in use by instance "`+winner.Spec.Name+`"`) {
		t.Errorf("exactly one instance uses the address: %+v", conditions)
	}
	if !b.get(address) || !slices.Equal(address.Status.Users, []string{winner.Name}) {
		t.Errorf("address users: %v", address.Status.Users)
	}
	if b.get(loser) && loser.Status.ExternalIP != "" {
		t.Errorf("the refused instance holds %q", loser.Status.ExternalIP)
	}
}

func TestExternalAddressNextToANAT(t *testing.T) {
	b := startInstances(t)
	natted := router("router-a", v1alpha1.RouterNAT{Name: "nat-a", AllSubnetworks: true})
	b.create(natted)
	b.ready(natted)
	natIP := natted.Status.NATAddress
	instance := b.externalInstance("vm-1", "")
	b.ready(instance)
	if !b.get(natted) || natted.Status.NATAddress != natIP || natIP == "" {
		t.Errorf("the NAT address moved from %q to %q", natIP, natted.Status.NATAddress)
	}
	if instance.Status.ExternalIP == "" || instance.Status.ExternalIP == natIP {
		t.Errorf("the instance needs an IP of its own, got %q next to the NAT's %q", instance.Status.ExternalIP, natIP)
	}
	gateways := &kubeovn.VpcNatGatewayList{}
	if err := b.env.Client.List(ctx, gateways); err != nil || len(gateways.Items) != 1 {
		t.Errorf("one gateway for the network: %d, %v", len(gateways.Items), err)
	}
}

func TestAddressesAddedBackOnceOneIsGone(t *testing.T) {
	b := startInstances(t)
	natted := router("router-a", v1alpha1.RouterNAT{Name: "nat-a", AllSubnetworks: true})
	b.create(natted)
	b.ready(natted)
	instance := b.externalInstance("vm-1", "")
	b.ready(instance)
	ip := instance.Status.ExternalIP
	address := &kubeovn.IptablesEIP{ObjectMeta: metav1.ObjectMeta{Name: backendName(instance)}}
	if !b.get(address) || address.Status.Redo != "" {
		t.Fatalf("an address nothing was taken from is not added back: %+v", address.Status)
	}
	if err := b.env.Client.Delete(ctx, natted); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the address of the instance to be added back with its IP", func() bool {
		return b.get(address) && address.Status.Redo != "" && address.Status.Ready && address.Status.IP == ip
	})
	if !b.get(instance) || instance.Status.ExternalIP != ip {
		t.Errorf("the instance changed external IP from %q to %q", ip, instance.Status.ExternalIP)
	}
	token := address.Status.Redo
	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Description = "touched" })
	b.ready(instance)
	time.Sleep(2 * time.Second)
	if !b.get(address) || address.Status.Redo != token {
		t.Errorf("an address is added back once per loss, the token moved from %q to %q", token, address.Status.Redo)
	}
}
