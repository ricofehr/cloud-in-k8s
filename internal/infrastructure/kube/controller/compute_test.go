package controller_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/nad"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/controller"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

const (
	netProject   = "net-project"
	netNamespace = "cloud-" + netProject
	ownerUID     = "cloudk8s.dev/owner-uid"
)

// backend is a test API server with the backend CRDs and the networking reconcilers running.
type backend struct {
	t   *testing.T
	env *kubetest.Env
}

func startBackend(t *testing.T, topology compute.Topology) backend {
	t.Helper()
	env := kubetest.Start(t, kubetest.WithNetworkBackend())
	env.StartSimulator(t)
	env.StartControllers(t, topology)
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: netNamespace}}); err != nil {
		t.Fatal(err)
	}
	return backend{t: t, env: env}
}

func (b backend) create(object client.Object) {
	b.t.Helper()
	object.SetNamespace(netNamespace)
	if err := b.env.Client.Create(ctx, object); err != nil {
		b.t.Fatal(err)
	}
}

func (b backend) get(object client.Object) bool {
	return b.env.Client.Get(ctx, client.ObjectKeyFromObject(object), object) == nil
}

func (b backend) gone(object client.Object) bool {
	return apierrors.IsNotFound(b.env.Client.Get(ctx, client.ObjectKeyFromObject(object), object))
}

// backendName mirrors how the reconcilers name the backend objects of a resource.
func backendName(owner client.Object) string {
	return "cloud-" + strings.ReplaceAll(string(owner.GetUID()), "-", "")[:12]
}

type conditioned interface {
	client.Object
	StatusRef() *v1alpha1.ComputeStatus
}

func (b backend) condition(object conditioned) *metav1.Condition {
	if !b.get(object) {
		return nil
	}
	status := object.StatusRef()
	condition := apimeta.FindStatusCondition(status.Conditions, v1alpha1.ConditionReady)
	if condition == nil || status.ObservedGeneration != object.GetGeneration() {
		return nil
	}
	return condition
}

// ready waits until the current generation of a resource is in force.
func (b backend) ready(object conditioned) {
	b.t.Helper()
	eventually(b.t, object.GetName()+" to become ready", func() bool {
		condition := b.condition(object)
		return condition != nil && condition.Status == metav1.ConditionTrue
	})
}

// failed waits until a resource reports that the backend cannot serve it, and returns why.
func (b backend) failed(object conditioned, reason string) string {
	b.t.Helper()
	message := ""
	eventually(b.t, object.GetName()+" to report "+reason, func() bool {
		condition := b.condition(object)
		if condition == nil || condition.Reason != reason {
			return false
		}
		message = condition.Message
		return true
	})
	return message
}

func (b backend) network(name string, auto bool) *v1alpha1.ComputeNetwork {
	b.t.Helper()
	network := &v1alpha1.ComputeNetwork{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       v1alpha1.ComputeNetworkSpec{ID: "1", AutoCreateSubnetworks: auto, RoutingMode: "REGIONAL", MTU: 1460},
	}
	b.create(network)
	b.ready(network)
	return network
}

func (b backend) subnetwork(name, network, cidr string) *v1alpha1.ComputeSubnetwork {
	b.t.Helper()
	subnetwork := &v1alpha1.ComputeSubnetwork{
		ObjectMeta: metav1.ObjectMeta{Name: kubetest.Region + "." + name},
		Spec:       v1alpha1.ComputeSubnetworkSpec{ID: "2", Name: name, Region: kubetest.Region, Network: network, IPCIDRRange: cidr},
	}
	b.create(subnetwork)
	return subnetwork
}

func (b backend) securityGroup(name string) *kubeovn.SecurityGroup {
	b.t.Helper()
	group := &kubeovn.SecurityGroup{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if !b.get(group) {
		b.t.Fatalf("security group %s does not exist", name)
	}
	return group
}

func TestNetworkAndSubnetworkReconcilers(t *testing.T) {
	b := startBackend(t, kubetest.Topology(true))
	network := b.network("net-a", false)

	vpc := &kubeovn.Vpc{ObjectMeta: metav1.ObjectMeta{Name: backendName(network)}}
	if !b.get(vpc) || vpc.Labels[v1alpha1.ProjectIDLabel] != netProject || vpc.Labels[ownerUID] != string(network.UID) {
		t.Fatalf("VPC of the network: %+v", vpc.ObjectMeta)
	}
	if network.Status.SecurityGroup != backendName(network) || len(network.Status.TagSecurityGroups) != 0 {
		t.Errorf("published security groups: %+v", network.Status)
	}
	base := b.securityGroup(network.Status.SecurityGroup)
	if len(base.Spec.IngressRules) != 0 || len(base.Spec.EgressRules) != 1 || base.Spec.EgressRules[0].Priority != 200 ||
		base.Spec.EgressRules[0].Policy != "allow" || base.Spec.EgressRules[0].RemoteAddress != "0.0.0.0/0" {
		t.Errorf("a network without rules allows egress only: %+v", base.Spec)
	}

	subnetwork := b.subnetwork("sub-a", "net-a", "10.10.0.0/24")
	b.ready(subnetwork)
	name := backendName(subnetwork)
	if subnetwork.Status.Attachment != name {
		t.Errorf("published attachment: %+v", subnetwork.Status)
	}
	attachment := &nad.NetworkAttachmentDefinition{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: name}}
	provider := name + "." + netNamespace + ".ovn"
	if !b.get(attachment) || !strings.Contains(attachment.Spec.Config, `"provider":"`+provider+`"`) ||
		!strings.Contains(attachment.Spec.Config, `"type":"kube-ovn"`) || !metav1.IsControlledBy(attachment, subnetwork) {
		t.Errorf("attachment: %+v", attachment)
	}
	subnet := &kubeovn.Subnet{ObjectMeta: metav1.ObjectMeta{Name: name}}
	want := kubeovn.SubnetSpec{
		Vpc: vpc.Name, Protocol: "IPv4", CIDRBlock: "10.10.0.0/24", Gateway: "10.10.0.1",
		ExcludeIPs: []string{"10.10.0.1", "10.10.0.254", "10.10.0.255"}, Provider: provider,
	}
	if !b.get(subnet) || subnet.Spec.Vpc != want.Vpc || subnet.Spec.CIDRBlock != want.CIDRBlock || subnet.Spec.Gateway != want.Gateway ||
		subnet.Spec.Provider != want.Provider || strings.Join(subnet.Spec.ExcludeIPs, ",") != strings.Join(want.ExcludeIPs, ",") ||
		subnet.Labels[v1alpha1.ProjectIDLabel] != netProject {
		t.Errorf("subnet: %+v", subnet.Spec)
	}

	t.Run("the reconciler and the backend do not rewrite each other", func(t *testing.T) {
		settled := func(object client.Object) string {
			t.Helper()
			version := ""
			eventually(t, "the object to stop changing", func() bool {
				if !b.get(object) {
					return false
				}
				previous := version
				version = object.GetResourceVersion()
				time.Sleep(500 * time.Millisecond)
				return b.get(object) && object.GetResourceVersion() == version && previous == version
			})
			return version
		}
		firewallRule := firewall("stable", v1alpha1.ComputeFirewallSpec{
			Priority: 1000, Allowed: []v1alpha1.FirewallProtocolPorts{{Protocol: "tcp"}}, SourceRanges: []string{"0.0.0.0/0"},
		})
		b.create(firewallRule)
		b.ready(firewallRule)
		versions := []string{settled(subnet), settled(firewallRule), settled(network), settled(subnetwork)}
		time.Sleep(2 * time.Second)
		for i, object := range []client.Object{subnet, firewallRule, network, subnetwork} {
			if !b.get(object) || object.GetResourceVersion() != versions[i] {
				t.Errorf("%T %s keeps being rewritten", object, object.GetName())
			}
		}
		if err := b.env.Client.Delete(ctx, firewallRule); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the rule to go", func() bool { return b.gone(firewallRule) })
	})

	t.Run("a refused subnet fails the subnetwork", func(t *testing.T) {
		subnet.Status.Conditions = []kubeovn.SubnetCondition{{Type: "Validated", Status: "False", Message: "the range overlaps"}}
		if err := b.env.Client.Status().Update(ctx, subnet); err != nil {
			t.Fatal(err)
		}
		if message := b.failed(subnetwork, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "the range overlaps") {
			t.Errorf("failure message: %s", message)
		}
	})

	t.Run("deletion removes the backend objects", func(t *testing.T) {
		if err := b.env.Client.Delete(ctx, subnetwork); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the subnetwork, its subnet and its attachment to go", func() bool {
			return b.gone(subnetwork) && b.gone(subnet) && b.gone(attachment)
		})
		if err := b.env.Client.Delete(ctx, network); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the network, its VPC and its security group to go", func() bool {
			return b.gone(network) && b.gone(vpc) && b.gone(base)
		})
	})

	t.Run("a range overlapping the external network", func(t *testing.T) {
		b.network("net-ext", false)
		colliding := b.subnetwork("sub-ext", "net-ext", "203.0.113.128/25")
		if message := b.failed(colliding, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "external network") {
			t.Errorf("failure message: %s", message)
		}
		if b.get(&kubeovn.Subnet{ObjectMeta: metav1.ObjectMeta{Name: backendName(colliding)}}) {
			t.Error("no subnet may be created for a range that overlaps the external network")
		}
	})

	t.Run("a subnetwork without its network", func(t *testing.T) {
		orphan := b.subnetwork("sub-orphan", "net-none", "10.30.0.0/24")
		if message := b.failed(orphan, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "net-none") {
			t.Errorf("failure message: %s", message)
		}
	})
}

func TestBackendObjectsAreNeverAdopted(t *testing.T) {
	b := startBackend(t, kubetest.Topology(true))
	// The subnetwork exists before its network, so its UID, and so the name of its subnet, is
	// known while nothing has been created for it yet.
	subnetwork := b.subnetwork("sub-a", "net-late", "10.10.0.0/24")
	b.failed(subnetwork, v1alpha1.ReasonBackendFailed)
	foreign := &kubeovn.Subnet{
		ObjectMeta: metav1.ObjectMeta{Name: backendName(subnetwork)},
		Spec:       kubeovn.SubnetSpec{Vpc: "someone-else", Protocol: "IPv4", CIDRBlock: "172.16.0.0/24", Gateway: "172.16.0.1", Provider: "ovn"},
	}
	if err := b.env.Client.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	b.network("net-late", false)
	if message := b.failed(subnetwork, v1alpha1.ReasonBackendConflict); !strings.Contains(message, foreign.Name) {
		t.Errorf("conflict message: %s", message)
	}
	if !b.get(foreign) || foreign.Spec.Vpc != "someone-else" || foreign.Labels[ownerUID] != "" {
		t.Errorf("the foreign subnet must be left untouched: %+v", foreign)
	}

	if err := b.env.Client.Delete(ctx, subnetwork); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the subnetwork to go", func() bool { return b.gone(subnetwork) })
	if !b.get(foreign) {
		t.Error("deleting the subnetwork must not delete an object that was not made for it")
	}
}

func TestAutoModeNetwork(t *testing.T) {
	b := startBackend(t, kubetest.Topology(true))
	network := b.network("net-auto", true)
	automatic := &v1alpha1.ComputeSubnetwork{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: kubetest.Region + ".net-auto"}}
	b.ready(automatic)
	if !automatic.Spec.Automatic || automatic.Spec.IPCIDRRange != "10.128.0.0/20" || automatic.Spec.Name != "net-auto" ||
		automatic.Spec.Network != "net-auto" || automatic.Spec.ID == "" || !metav1.IsControlledBy(automatic, network) {
		t.Errorf("automatic subnetwork: %+v", automatic.Spec)
	}
	subnet := &kubeovn.Subnet{ObjectMeta: metav1.ObjectMeta{Name: backendName(automatic)}}
	vpc := &kubeovn.Vpc{ObjectMeta: metav1.ObjectMeta{Name: backendName(network)}}
	if err := b.env.Client.Delete(ctx, network); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the network and its automatic subnetwork to go", func() bool {
		return b.gone(network) && b.gone(automatic) && b.gone(subnet) && b.gone(vpc)
	})
}

func firewall(name string, spec v1alpha1.ComputeFirewallSpec) *v1alpha1.ComputeFirewall {
	spec.ID, spec.Network, spec.Direction = "3", "net-a", "INGRESS"
	return &v1alpha1.ComputeFirewall{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: spec}
}

func TestFirewallRulesBecomeSecurityGroups(t *testing.T) {
	b := startBackend(t, kubetest.Topology(true))
	network := b.network("net-a", false)
	tcp := func(port string) []v1alpha1.FirewallProtocolPorts {
		return []v1alpha1.FirewallProtocolPorts{{Protocol: "tcp", Ports: []string{port}}}
	}

	open := firewall("allow-web", v1alpha1.ComputeFirewallSpec{Priority: 1000, Allowed: tcp("80"), SourceRanges: []string{"0.0.0.0/0"}})
	b.create(open)
	b.ready(open)
	base := b.securityGroup(network.Status.SecurityGroup)
	if len(base.Spec.IngressRules) != 1 || base.Spec.IngressRules[0].Priority != 2 || base.Spec.IngressRules[0].Policy != "allow" ||
		base.Spec.IngressRules[0].PortRangeMin != 80 || base.Spec.IngressRules[0].RemoteType != "address" {
		t.Fatalf("base group after the first rule: %+v", base.Spec.IngressRules)
	}

	deny := firewall("deny-a", v1alpha1.ComputeFirewallSpec{Priority: 900, Denied: tcp("80"), SourceRanges: []string{"10.10.0.5/32"}})
	b.create(deny)
	b.ready(deny)
	base = b.securityGroup(base.Name)
	if len(base.Spec.IngressRules) != 2 || base.Spec.IngressRules[0].Priority != 1 || base.Spec.IngressRules[0].Policy != "drop" ||
		base.Spec.IngressRules[1].Priority != 4 {
		t.Errorf("a new priority re-ranks the rules of the network: %+v", base.Spec.IngressRules)
	}

	tagged := firewall("db-from-web", v1alpha1.ComputeFirewallSpec{
		Priority: 1000, Allowed: tcp("5432"), SourceTags: []string{"web"}, TargetTags: []string{"db"},
	})
	b.create(tagged)
	b.ready(tagged)
	if !b.get(network) || len(network.Status.TagSecurityGroups) != 2 {
		t.Fatalf("published tag groups: %+v", network.Status.TagSecurityGroups)
	}
	webGroup, dbGroup := network.Status.TagSecurityGroups["web"], network.Status.TagSecurityGroups["db"]
	db := b.securityGroup(dbGroup)
	if len(db.Spec.IngressRules) != 1 || db.Spec.IngressRules[0].RemoteType != "securityGroup" || db.Spec.IngressRules[0].RemoteSecurityGroup != webGroup ||
		db.Labels[ownerUID] != string(network.UID) {
		t.Errorf("group of the target tag: %+v", db.Spec)
	}
	if web := b.securityGroup(webGroup); len(web.Spec.IngressRules) != 0 {
		t.Errorf("a tag only used as a source gets an empty group: %+v", web.Spec)
	}

	t.Run("an update is observed once in force", func(t *testing.T) {
		if !b.get(open) {
			t.Fatal("rule vanished")
		}
		open.Spec.Disabled = true
		if err := b.env.Client.Update(ctx, open); err != nil {
			t.Fatal(err)
		}
		b.ready(open)
		if open.Status.ObservedGeneration != open.Generation || open.Generation < 2 {
			t.Errorf("observed generation: %+v", open.Status)
		}
		if rules := b.securityGroup(base.Name).Spec.IngressRules; len(rules) != 1 || rules[0].Policy != "drop" {
			t.Errorf("a disabled rule leaves the groups: %+v", rules)
		}
	})

	t.Run("an update is not in force before the backend applied it", func(t *testing.T) {
		b.env.PauseSimulator()
		if !b.get(deny) {
			t.Fatal("rule vanished")
		}
		deny.Spec.SourceRanges = []string{"10.10.0.6/32"}
		if err := b.env.Client.Update(ctx, deny); err != nil {
			t.Fatal(err)
		}
		time.Sleep(4 * kubetest.SecurityGroupSettle)
		if condition := b.condition(deny); condition != nil && condition.Status == metav1.ConditionTrue {
			t.Error("the rule is reported in force while the backend has not applied it")
		}
		b.env.ResumeSimulator()
		b.ready(deny)
	})

	t.Run("rules written past the limits at the same moment", func(t *testing.T) {
		// The API refuses a hundredth priority; two calls at once can both pass that check.
		for priority := range compute.MaxPriorities - 2 {
			b.create(firewall(fmt.Sprintf("fill-%d", priority), v1alpha1.ComputeFirewallSpec{
				Priority: int32(2000 + priority), Allowed: tcp("9000"), SourceRanges: []string{"10.99.0.0/24"},
			}))
		}
		late := firewall("one-too-many", v1alpha1.ComputeFirewallSpec{Priority: 5000, Allowed: tcp("9001"), SourceRanges: []string{"10.99.0.0/24"}})
		time.Sleep(1100 * time.Millisecond)
		b.create(late)
		if message := b.failed(late, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "99") {
			t.Errorf("failure message: %s", message)
		}
		for _, rule := range b.securityGroup(base.Name).Spec.IngressRules {
			if rule.PortRangeMin == 9001 || rule.Priority > 198 {
				t.Errorf("a rule past the limits reached the backend: %+v", rule)
			}
		}
		b.ready(deny)
		for priority := range compute.MaxPriorities - 2 {
			doomed := firewall(fmt.Sprintf("fill-%d", priority), v1alpha1.ComputeFirewallSpec{})
			doomed.Namespace = netNamespace
			if err := b.env.Client.Delete(ctx, doomed); err != nil {
				t.Fatal(err)
			}
		}
		b.ready(late)
	})

	t.Run("a deleted rule leaves the groups", func(t *testing.T) {
		if err := b.env.Client.Delete(ctx, tagged); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the rule and its tag groups to go", func() bool {
			return b.gone(tagged) && b.gone(db) && b.get(network) && len(network.Status.TagSecurityGroups) == 0
		})
	})

	t.Run("a rule without its network", func(t *testing.T) {
		orphan := firewall("orphan", v1alpha1.ComputeFirewallSpec{Priority: 1000, Allowed: tcp("22"), SourceRanges: []string{"0.0.0.0/0"}})
		orphan.Spec.Network = "net-none"
		b.create(orphan)
		if message := b.failed(orphan, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "net-none") {
			t.Errorf("failure message: %s", message)
		}
	})
}

func router(name string, nats ...v1alpha1.RouterNAT) *v1alpha1.ComputeRouter {
	return &v1alpha1.ComputeRouter{
		ObjectMeta: metav1.ObjectMeta{Name: kubetest.Region + "." + name},
		Spec:       v1alpha1.ComputeRouterSpec{ID: "4", Name: name, Region: kubetest.Region, Network: "net-a", NATs: nats},
	}
}

func TestRouterReconciler(t *testing.T) {
	b := startBackend(t, kubetest.Topology(true))
	network := b.network("net-a", false)
	first := b.subnetwork("sub-a", "net-a", "10.10.0.0/24")
	b.ready(first)
	vpc := &kubeovn.Vpc{ObjectMeta: metav1.ObjectMeta{Name: backendName(network)}}

	plain := router("router-plain")
	b.create(plain)
	b.ready(plain)
	if b.get(&kubeovn.VpcNatGateway{ObjectMeta: metav1.ObjectMeta{Name: backendName(network)}}) {
		t.Error("a router without NAT needs no gateway")
	}

	natted := router("router-a", v1alpha1.RouterNAT{Name: "nat-a", AllSubnetworks: true})
	b.create(natted)
	b.ready(natted)
	gateway := &kubeovn.VpcNatGateway{ObjectMeta: metav1.ObjectMeta{Name: backendName(network)}}
	address := &kubeovn.IptablesEIP{ObjectMeta: metav1.ObjectMeta{Name: backendName(natted)}}
	if !b.get(gateway) || gateway.Spec.Vpc != vpc.Name || gateway.Spec.Subnet != first.Status.Attachment || gateway.Spec.LanIP != "10.10.0.254" ||
		len(gateway.Spec.ExternalSubnets) != 1 || gateway.Spec.ExternalSubnets[0] != kubetest.ExternalSubnet || !gateway.Spec.NoDefaultEIP {
		t.Fatalf("gateway: %+v", gateway.Spec)
	}
	if wanted := netNamespace + "/" + first.Status.Attachment; gateway.Annotations["k8s.v1.cni.cncf.io/networks"] != wanted {
		t.Errorf("the gateway must name the attachment of its subnetwork, got %q, want %q",
			gateway.Annotations["k8s.v1.cni.cncf.io/networks"], wanted)
	}
	if !b.get(address) || address.Spec.NatGwDp != gateway.Name || address.Spec.ExternalSubnet != kubetest.ExternalSubnet {
		t.Errorf("address: %+v", address.Spec)
	}
	if natted.Status.NATAddress != address.Status.IP || natted.Status.NATAddress == "" {
		t.Errorf("published NAT state: %+v", natted.Status)
	}
	if !b.get(network) || network.Status.Gateway != gateway.Name || network.Status.GatewaySubnetwork != first.Name ||
		network.Status.GatewayAddress != "10.10.0.254" || !network.Status.GatewayReady {
		t.Errorf("published gateway of the network: %+v", network.Status)
	}
	rules := func() []kubeovn.IptablesSnatRule {
		list := &kubeovn.IptablesSnatRuleList{}
		if err := b.env.Client.List(ctx, list, client.MatchingLabels{ownerUID: string(natted.UID)}); err != nil {
			t.Fatal(err)
		}
		return list.Items
	}
	if covered := rules(); len(covered) != 1 || covered[0].Spec.InternalCIDR != "10.10.0.0/24" || covered[0].Spec.EIP != address.Name {
		t.Errorf("source NAT rules: %+v", covered)
	}
	if !b.get(vpc) || len(vpc.Spec.StaticRoutes) != 1 || vpc.Spec.StaticRoutes[0].CIDR != "0.0.0.0/0" || vpc.Spec.StaticRoutes[0].NextHopIP != "10.10.0.254" {
		t.Errorf("default route of the VPC: %+v", vpc.Spec.StaticRoutes)
	}

	t.Run("a subnetwork created later is covered", func(t *testing.T) {
		b.ready(b.subnetwork("sub-b", "net-a", "10.10.1.0/24"))
		eventually(t, "a second source NAT rule", func() bool { return len(rules()) == 2 })
		if !b.get(gateway) || gateway.Spec.Subnet != first.Status.Attachment {
			t.Error("the gateway stays in its subnetwork")
		}
	})

	t.Run("listed subnetworks only", func(t *testing.T) {
		err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
			if !b.get(natted) {
				t.Fatal("router vanished")
			}
			natted.Spec.NATs = []v1alpha1.RouterNAT{{Name: "nat-a", Subnetworks: []string{"sub-a"}}}
			return b.env.Client.Update(ctx, natted)
		})
		if err != nil {
			t.Fatal(err)
		}
		b.ready(natted)
		eventually(t, "the rule of the subnetwork no longer covered to go", func() bool {
			covered := rules()
			return len(covered) == 1 && covered[0].Spec.InternalCIDR == "10.10.0.0/24"
		})
		// Without these the default route would send the other subnetwork out without NAT.
		want := []kubeovn.PolicyRoute{
			{Priority: 2000, Match: "ip4.dst == 10.10.0.0/24", Action: "allow"},
			{Priority: 2000, Match: "ip4.dst == 10.10.1.0/24", Action: "allow"},
			{Priority: 1000, Match: "ip4.src == 10.10.1.0/24", Action: "drop"},
		}
		eventually(t, "the policies that keep the other subnetwork in", func() bool {
			return b.get(vpc) && slices.Equal(vpc.Spec.PolicyRoutes, want)
		})
	})

	t.Run("a second NAT written at the same moment", func(t *testing.T) {
		// The API refuses a second NAT on a network; two calls at once can both pass that check.
		time.Sleep(1100 * time.Millisecond)
		rival := router("router-rival", v1alpha1.RouterNAT{Name: "nat-rival", AllSubnetworks: true})
		b.create(rival)
		if message := b.failed(rival, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "router-a") {
			t.Errorf("failure message: %s", message)
		}
		if b.get(&kubeovn.IptablesEIP{ObjectMeta: metav1.ObjectMeta{Name: backendName(rival)}}) {
			t.Error("the second NAT must get no address")
		}
		if !b.get(vpc) || len(vpc.Spec.StaticRoutes) != 1 || vpc.Spec.StaticRoutes[0].NextHopIP != "10.10.0.254" {
			t.Errorf("the route of the first NAT must stand: %+v", vpc.Spec.StaticRoutes)
		}
		if err := b.env.Client.Delete(ctx, rival); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the rival to go", func() bool { return b.gone(rival) })
		if !b.get(vpc) || len(vpc.Spec.StaticRoutes) != 1 {
			t.Errorf("deleting a router that never held the route must leave it: %+v", vpc.Spec.StaticRoutes)
		}
	})

	t.Run("a NAT keeps working when the external network runs out", func(t *testing.T) {
		external := &kubeovn.Subnet{ObjectMeta: metav1.ObjectMeta{Name: kubetest.ExternalSubnet}}
		if !b.get(external) {
			t.Fatal("external subnet missing")
		}
		external.Status.V4UsingIPs, external.Status.V4AvailableIPs = 250, 0
		if err := b.env.Client.Status().Update(ctx, external); err != nil {
			t.Fatal(err)
		}
		if !b.get(natted) {
			t.Fatal("router vanished")
		}
		natted.Spec.Description = "touched"
		if err := b.env.Client.Update(ctx, natted); err != nil {
			t.Fatal(err)
		}
		b.ready(natted)
		external.Status.V4UsingIPs, external.Status.V4AvailableIPs = 1, 249
		if !b.get(external) {
			t.Fatal("external subnet missing")
		}
		external.Status.V4UsingIPs, external.Status.V4AvailableIPs = 1, 249
		if err := b.env.Client.Status().Update(ctx, external); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a gateway the router made before networks owned theirs", func(t *testing.T) {
		// The previous version gave each NAT a gateway of its own, with the address on it.
		legacy := &kubeovn.VpcNatGateway{
			ObjectMeta: metav1.ObjectMeta{
				Name: "cloud-legacy-gw",
				Labels: map[string]string{
					ownerUID: string(natted.UID), "cloudk8s.dev/owner-kind": "ComputeRouter", v1alpha1.ProjectIDLabel: netProject,
				},
				Annotations: map[string]string{"cloudk8s.dev/owner-namespace": netNamespace, "cloudk8s.dev/owner-name": natted.Name},
			},
			Spec: kubeovn.VpcNatGatewaySpec{Vpc: vpc.Name, Subnet: first.Status.Attachment, LanIP: "10.10.0.253", NoDefaultEIP: true},
		}
		if err := b.env.Client.Create(ctx, legacy); err != nil {
			t.Fatal(err)
		}
		if !b.get(address) {
			t.Fatal("NAT address missing")
		}
		address.Spec.NatGwDp = legacy.Name
		if err := b.env.Client.Update(ctx, address); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the router's own gateway to go and the address to come back on the network's", func() bool {
			return b.gone(legacy) && b.get(address) && address.Spec.NatGwDp == gateway.Name && address.Status.Ready &&
				b.get(natted) && natted.Status.NATAddress == address.Status.IP && len(rules()) == 1
		})
		b.ready(natted)
	})

	t.Run("removing the NAT removes the gateway and the route", func(t *testing.T) {
		if !b.get(natted) {
			t.Fatal("router vanished")
		}
		natted.Spec.NATs = nil
		if err := b.env.Client.Update(ctx, natted); err != nil {
			t.Fatal(err)
		}
		b.ready(natted)
		eventually(t, "the NAT objects and the default route to go", func() bool {
			return b.gone(gateway) && b.gone(address) && len(rules()) == 0 && b.get(vpc) && len(vpc.Spec.StaticRoutes) == 0 &&
				len(vpc.Spec.PolicyRoutes) == 0 &&
				b.get(natted) && natted.Status.NATAddress == "" && b.get(network) && network.Status.Gateway == "" && network.Status.GatewaySubnetwork == ""
		})
	})

	t.Run("deleting a router with a NAT", func(t *testing.T) {
		doomed := router("router-b", v1alpha1.RouterNAT{Name: "nat-b", AllSubnetworks: true})
		b.create(doomed)
		b.ready(doomed)
		doomedAddress := &kubeovn.IptablesEIP{ObjectMeta: metav1.ObjectMeta{Name: backendName(doomed)}}
		if !b.get(doomedAddress) || !b.get(gateway) {
			t.Fatal("the NAT got no address or the network no gateway")
		}
		if err := b.env.Client.Delete(ctx, doomed); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the router, its address, the gateway and the route to go", func() bool {
			return b.gone(doomed) && b.gone(doomedAddress) && b.gone(gateway) && b.get(vpc) && len(vpc.Spec.StaticRoutes) == 0
		})
	})

	t.Run("an exhausted external network", func(t *testing.T) {
		external := &kubeovn.Subnet{ObjectMeta: metav1.ObjectMeta{Name: kubetest.ExternalSubnet}}
		if !b.get(external) {
			t.Fatal("external subnet missing")
		}
		external.Status.V4UsingIPs, external.Status.V4AvailableIPs = 250, 0
		if err := b.env.Client.Status().Update(ctx, external); err != nil {
			t.Fatal(err)
		}
		starved := router("router-c", v1alpha1.RouterNAT{Name: "nat-c", AllSubnetworks: true})
		b.create(starved)
		if message := b.failed(starved, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "no free address") {
			t.Errorf("failure message: %s", message)
		}
	})
}

func TestNATWithoutExternalNetwork(t *testing.T) {
	topology := kubetest.Topology(true)
	topology.ExternalSubnet = ""
	b := startBackend(t, topology)
	network := b.network("net-a", false)
	b.ready(b.subnetwork("sub-a", "net-a", "10.10.0.0/24"))
	natted := router("router-a", v1alpha1.RouterNAT{Name: "nat-a", AllSubnetworks: true})
	b.create(natted)
	if message := b.failed(natted, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "no external network") {
		t.Errorf("failure message: %s", message)
	}
	if b.get(&kubeovn.VpcNatGateway{ObjectMeta: metav1.ObjectMeta{Name: backendName(network)}}) {
		t.Error("no gateway may be created without an external network")
	}
}

func TestProjectDeletionLeavesNoBackendObject(t *testing.T) {
	b := startBackend(t, kubetest.Topology(true))
	b.network("net-a", false)
	b.ready(b.subnetwork("sub-a", "net-a", "10.10.0.0/24"))
	rule := firewall("allow-web", v1alpha1.ComputeFirewallSpec{
		Priority: 1000, Allowed: []v1alpha1.FirewallProtocolPorts{{Protocol: "tcp"}}, SourceRanges: []string{"0.0.0.0/0"}, TargetTags: []string{"web"},
	})
	b.create(rule)
	b.ready(rule)
	natted := router("router-a", v1alpha1.RouterNAT{Name: "nat-a", AllSubnetworks: true})
	b.create(natted)
	b.ready(natted)

	// Deleting a namespace deletes everything in it at once, in no particular order.
	for _, kind := range []client.Object{
		&v1alpha1.ComputeNetwork{}, &v1alpha1.ComputeSubnetwork{}, &v1alpha1.ComputeFirewall{}, &v1alpha1.ComputeRouter{},
	} {
		if err := b.env.Client.DeleteAllOf(ctx, kind, client.InNamespace(netNamespace)); err != nil {
			t.Fatal(err)
		}
	}
	ofProject := client.MatchingLabels{v1alpha1.ProjectIDLabel: netProject}
	eventually(t, "every object made for the project to go", func() bool {
		for _, list := range []client.ObjectList{
			&v1alpha1.ComputeNetworkList{}, &v1alpha1.ComputeSubnetworkList{}, &v1alpha1.ComputeFirewallList{}, &v1alpha1.ComputeRouterList{},
		} {
			if err := b.env.Client.List(ctx, list, client.InNamespace(netNamespace)); err != nil || apimeta.LenList(list) != 0 {
				return false
			}
		}
		for _, list := range []client.ObjectList{
			&kubeovn.VpcList{}, &kubeovn.SubnetList{}, &kubeovn.SecurityGroupList{}, &kubeovn.VpcNatGatewayList{},
			&kubeovn.IptablesEIPList{}, &kubeovn.IptablesSnatRuleList{}, &nad.NetworkAttachmentDefinitionList{},
		} {
			if err := b.env.Client.List(ctx, list, ofProject); err != nil || apimeta.LenList(list) != 0 {
				return false
			}
		}
		return true
	})
}

func TestEnabledBackendNeedsItsKinds(t *testing.T) {
	env := kubetest.Start(t)
	_, err := controller.NewManager(env.Config, controller.Options{Scheme: env.Scheme, AllowDuplicateNames: true, Topology: kubetest.Topology(true)})
	if err == nil {
		t.Fatal("a manager with the backend enabled must not start on a cluster without it")
	}
	for _, kind := range []string{"kubeovn.io/v1 Vpc", "kubeovn.io/v1 SecurityGroup", "k8s.cni.cncf.io/v1 NetworkAttachmentDefinition"} {
		if !strings.Contains(err.Error(), kind) {
			t.Errorf("the error must name %s: %v", kind, err)
		}
	}
	if _, err := controller.NewManager(env.Config, controller.Options{Scheme: env.Scheme, AllowDuplicateNames: true, Topology: kubetest.Topology(false)}); err != nil {
		t.Errorf("without the backend the manager needs none of its kinds: %v", err)
	}
}
