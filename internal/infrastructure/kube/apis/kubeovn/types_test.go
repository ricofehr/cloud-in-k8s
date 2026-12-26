package kubeovn_test

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

// TestExternalAddressKindsRoundTrip proves that every mirrored field of the kinds that carry
// external addresses exists in the vendored CRDs: a field they do not define is pruned.
func TestExternalAddressKindsRoundTrip(t *testing.T) {
	ctx := context.Background()
	env := kubetest.Start(t, kubetest.WithNetworkBackend())

	address := &kubeovn.IptablesEIP{
		ObjectMeta: metav1.ObjectMeta{Name: "eip-a"},
		Spec:       kubeovn.IptablesEIPSpec{NatGwDp: "gw-a", ExternalSubnet: "external", V4IP: "203.0.113.10"},
	}
	rule := &kubeovn.IptablesFIPRule{
		ObjectMeta: metav1.ObjectMeta{Name: "fip-a"},
		Spec:       kubeovn.IptablesFIPRuleSpec{EIP: "eip-a", InternalIP: "10.0.0.5"},
	}
	reserved := &kubeovn.Vip{
		ObjectMeta: metav1.ObjectMeta{Name: "vip-a"},
		Spec:       kubeovn.VipSpec{Subnet: "external", V4IP: "203.0.113.11"},
		Status:     kubeovn.VipStatus{V4IP: "203.0.113.11"},
	}
	for _, object := range []client.Object{address, rule, reserved} {
		if err := env.Client.Create(ctx, object); err != nil {
			t.Fatalf("create %s: %v", object.GetName(), err)
		}
	}
	rule.Status = kubeovn.IptablesFIPRuleStatus{Ready: true, V4IP: "203.0.113.10"}
	if err := env.Client.Status().Update(ctx, rule); err != nil {
		t.Fatal(err)
	}

	readAddress, readRule, readReserved := &kubeovn.IptablesEIP{}, &kubeovn.IptablesFIPRule{}, &kubeovn.Vip{}
	for object, read := range map[client.Object]client.Object{address: readAddress, rule: readRule, reserved: readReserved} {
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(object), read); err != nil {
			t.Fatal(err)
		}
	}
	if readAddress.Spec != address.Spec {
		t.Errorf("EIP spec: got %+v, want %+v", readAddress.Spec, address.Spec)
	}
	if readRule.Spec != rule.Spec || readRule.Status != rule.Status {
		t.Errorf("FIP rule: got %+v %+v, want %+v %+v", readRule.Spec, readRule.Status, rule.Spec, rule.Status)
	}
	if readReserved.Spec != reserved.Spec || readReserved.Status.V4IP != reserved.Status.V4IP {
		t.Errorf("Vip: got %+v %+v, want %+v %+v", readReserved.Spec, readReserved.Status, reserved.Spec, reserved.Status)
	}
}

// TestVpcPeeringRoundTrip proves that the peering fields of the Vpc mirror exist in the vendored
// CRD.
func TestVpcPeeringRoundTrip(t *testing.T) {
	ctx := context.Background()
	env := kubetest.Start(t, kubetest.WithNetworkBackend())
	vpc := &kubeovn.Vpc{
		ObjectMeta: metav1.ObjectMeta{Name: "vpc-a"},
		Spec: kubeovn.VpcSpec{
			StaticRoutes: []kubeovn.StaticRoute{{CIDR: "10.20.0.0/16", NextHopIP: "169.254.128.2", Policy: kubeovn.RoutePolicyDestination}},
			VpcPeerings:  []kubeovn.VpcPeering{{RemoteVpc: "vpc-b", LocalConnectIP: "169.254.128.1/30"}},
		},
	}
	if err := env.Client.Create(ctx, vpc); err != nil {
		t.Fatal(err)
	}
	read := &kubeovn.Vpc{}
	if err := env.Client.Get(ctx, client.ObjectKeyFromObject(vpc), read); err != nil {
		t.Fatal(err)
	}
	if len(read.Spec.VpcPeerings) != 1 || read.Spec.VpcPeerings[0] != vpc.Spec.VpcPeerings[0] {
		t.Errorf("peerings: got %+v, want %+v", read.Spec.VpcPeerings, vpc.Spec.VpcPeerings)
	}
}
