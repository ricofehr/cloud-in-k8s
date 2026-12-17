package kubetest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
)

const (
	// ExternalSubnet is the name of the external network of the simulated backend.
	ExternalSubnet = "external"
	// Region and Zone are the locations of the test topology.
	Region = "us-central1"
	Zone   = "us-central1-a"

	simulatorInterval = 50 * time.Millisecond
	// The simulated external network hands out 203.0.113.10 to 203.0.113.250.
	externalFirstHost = 10
	externalLastHost  = 250
)

// ComputeTopology returns the topology tests of the compute backend run with: one region, no
// network backend, and the test catalogue.
func ComputeTopology() compute.Topology {
	topology := Topology(false)
	topology.Catalog = Catalog()
	return topology
}

// InstanceTopology returns the topology tests of instances run with: one region, both backends
// and the test catalogue.
func InstanceTopology() compute.Topology {
	topology := Topology(true)
	topology.Catalog = Catalog()
	topology.DNSServers = []netip.Addr{netip.MustParseAddr("192.0.2.53")}
	return topology
}

// Topology returns the topology tests run with: one region, and a network backend when asked.
func Topology(networkBackend bool) compute.Topology {
	topology := compute.Topology{
		Regions:        []compute.Region{{Name: Region, Zones: []string{Zone}, AutoSubnetRange: netip.MustParsePrefix("10.128.0.0/20")}},
		ReservedRanges: []netip.Prefix{netip.MustParsePrefix("10.244.0.0/16")},
		NetworkBackend: networkBackend,
	}
	if networkBackend {
		topology.ExternalSubnet = ExternalSubnet
	}
	return topology
}

// StartSimulator plays the part of Kube-OVN, which the test API server lacks: it creates the
// external network and reports every backend object as realised, the way Kube-OVN does once
// it has programmed the network. It moves no packet. It needs WithNetworkBackend.
func (e *Env) StartSimulator(t testing.TB) {
	t.Helper()
	external := &kubeovn.Subnet{
		ObjectMeta: metav1.ObjectMeta{Name: ExternalSubnet},
		Spec: kubeovn.SubnetSpec{
			Protocol: kubeovn.ProtocolIPv4, CIDRBlock: "203.0.113.0/24", Gateway: "203.0.113.1", Provider: ExternalSubnet + ".kube-system",
		},
	}
	if err := e.Client.Create(context.Background(), external); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(simulatorInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !e.simulatorPaused.Load() {
					e.simulate(ctx)
				}
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
}

// PauseSimulator stops the simulated backend from answering until ResumeSimulator.
func (e *Env) PauseSimulator() { e.simulatorPaused.Store(true) }

// ResumeSimulator lets the simulated backend answer again.
func (e *Env) ResumeSimulator() { e.simulatorPaused.Store(false) }

func digest(value any) string {
	// Marshalling the mirrored types cannot fail.
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// simulate makes one pass over the backend objects. Errors are left for the next pass: they
// come from racing with the reconcilers, or from the test ending.
func (e *Env) simulate(ctx context.Context) {
	vpcs := &kubeovn.VpcList{}
	_ = e.Client.List(ctx, vpcs)
	for i := range vpcs.Items {
		vpc := &vpcs.Items[i]
		if vpc.Status.Router == "" {
			vpc.Status.Router = vpc.Name
			_ = e.Client.Status().Update(ctx, vpc)
		}
	}
	subnets := &kubeovn.SubnetList{}
	_ = e.Client.List(ctx, subnets)
	for i := range subnets.Items {
		subnet := &subnets.Items[i]
		// Kube-OVN rewrites the excluded addresses of a subnet in its own form: the gateway
		// always among them, sorted.
		normalized := slices.Clone(subnet.Spec.ExcludeIPs)
		if !slices.Contains(normalized, subnet.Spec.Gateway) {
			normalized = append(normalized, subnet.Spec.Gateway)
		}
		slices.Sort(normalized)
		if !slices.Equal(normalized, subnet.Spec.ExcludeIPs) {
			subnet.Spec.ExcludeIPs = normalized
			if e.Client.Update(ctx, subnet) != nil {
				continue
			}
		}
		if len(subnet.Status.Conditions) == 0 {
			subnet.Status.Conditions = []kubeovn.SubnetCondition{{Type: kubeovn.ConditionReady, Status: kubeovn.ConditionTrue}}
			_ = e.Client.Status().Update(ctx, subnet)
		}
	}
	groups := &kubeovn.SecurityGroupList{}
	_ = e.Client.List(ctx, groups)
	for i := range groups.Items {
		group := &groups.Items[i]
		status := kubeovn.SecurityGroupStatus{
			PortGroup: "ovn.sg." + group.Name, IngressMd5: digest(group.Spec.IngressRules), EgressMd5: digest(group.Spec.EgressRules),
			IngressLastSyncSuccess: true, EgressLastSyncSuccess: true,
		}
		if group.Status != status {
			group.Status = status
			_ = e.Client.Status().Update(ctx, group)
		}
	}
	gateways := &kubeovn.VpcNatGatewayList{}
	_ = e.Client.List(ctx, gateways)
	for i := range gateways.Items {
		if gateway := &gateways.Items[i]; !gateway.Status.Ready {
			gateway.Status.Ready = true
			_ = e.Client.Status().Update(ctx, gateway)
		}
	}
	e.simulateExternalAddresses(ctx)
	rules := &kubeovn.IptablesSnatRuleList{}
	_ = e.Client.List(ctx, rules)
	for i := range rules.Items {
		if rule := &rules.Items[i]; !rule.Status.Ready {
			rule.Status.Ready = true
			_ = e.Client.Status().Update(ctx, rule)
		}
	}
}

// simulateExternalAddresses plays the address management of the external network: a
// reservation or an external address gets the IP it asks for when no other object holds it,
// else the first free one; an IP held by another object is not given twice. Floating IP rules
// are in force once their external address is.
func (e *Env) simulateExternalAddresses(ctx context.Context) {
	reservations, addresses := &kubeovn.VipList{}, &kubeovn.IptablesEIPList{}
	if e.Client.List(ctx, reservations) != nil || e.Client.List(ctx, addresses) != nil {
		return
	}
	held := map[string]string{}
	for i := range reservations.Items {
		if ip := reservations.Items[i].Status.V4IP; ip != "" {
			held[ip] = reservations.Items[i].Name
		}
	}
	for i := range addresses.Items {
		if ip := addresses.Items[i].Status.IP; ip != "" {
			held[ip] = addresses.Items[i].Name
		}
	}
	allocate := func(name, wanted string) string {
		if wanted != "" {
			if holder, taken := held[wanted]; taken && holder != name {
				return ""
			}
			held[wanted] = name
			return wanted
		}
		for host := externalFirstHost; host <= externalLastHost; host++ {
			if ip := fmt.Sprintf("203.0.113.%d", host); held[ip] == "" {
				held[ip] = name
				return ip
			}
		}
		return ""
	}
	for i := range reservations.Items {
		// The kind has no status subresource: its status is written with the object.
		if reservation := &reservations.Items[i]; reservation.Status.V4IP == "" {
			if reservation.Status.V4IP = allocate(reservation.Name, reservation.Spec.V4IP); reservation.Status.V4IP != "" {
				_ = e.Client.Update(ctx, reservation)
			}
		}
	}
	readyIPs := map[string]string{}
	for i := range addresses.Items {
		address := &addresses.Items[i]
		if !address.Status.Ready {
			wanted := address.Spec.V4IP
			if wanted == "" {
				// An address added again keeps its IP.
				wanted = address.Status.IP
			}
			if address.Status.IP = allocate(address.Name, wanted); address.Status.IP == "" {
				continue
			}
			address.Status.Ready = true
			_ = e.Client.Status().Update(ctx, address)
		}
		readyIPs[address.Name] = address.Status.IP
	}
	rules := &kubeovn.IptablesFIPRuleList{}
	_ = e.Client.List(ctx, rules)
	for i := range rules.Items {
		rule := &rules.Items[i]
		if ip, ready := readyIPs[rule.Spec.EIP]; ready && (!rule.Status.Ready || rule.Status.V4IP != ip) {
			rule.Status.Ready, rule.Status.V4IP = true, ip
			_ = e.Client.Status().Update(ctx, rule)
		}
	}
}
