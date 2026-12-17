package kubetest_test

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

func TestSimulatedExternalAddresses(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithNetworkBackend())
	env.StartSimulator(t)
	get := func(object client.Object) bool {
		return env.Client.Get(ctx, client.ObjectKeyFromObject(object), object) == nil
	}
	create := func(object client.Object) {
		if err := env.Client.Create(ctx, object); err != nil {
			t.Fatal(err)
		}
	}

	free := &kubeovn.Vip{ObjectMeta: metav1.ObjectMeta{Name: "free"}, Spec: kubeovn.VipSpec{Subnet: kubetest.ExternalSubnet}}
	asked := &kubeovn.Vip{ObjectMeta: metav1.ObjectMeta{Name: "asked"}, Spec: kubeovn.VipSpec{Subnet: kubetest.ExternalSubnet, V4IP: "203.0.113.77"}}
	create(free)
	create(asked)
	eventually(t, "both reservations to get an IP", func() bool {
		return get(free) && free.Status.V4IP != "" && get(asked) && asked.Status.V4IP == "203.0.113.77"
	})
	if free.Status.V4IP == asked.Status.V4IP {
		t.Errorf("one IP given twice: %s", free.Status.V4IP)
	}

	taken := &kubeovn.IptablesEIP{
		ObjectMeta: metav1.ObjectMeta{Name: "taken"},
		Spec:       kubeovn.IptablesEIPSpec{NatGwDp: "gw", ExternalSubnet: kubetest.ExternalSubnet, V4IP: "203.0.113.77"},
	}
	create(taken)
	time.Sleep(300 * time.Millisecond)
	if !get(taken) || taken.Status.Ready {
		t.Errorf("an address asking for an IP held elsewhere must not be ready: %+v", taken.Status)
	}
	if err := env.Client.Delete(ctx, asked); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the address to get the IP once released", func() bool {
		return get(taken) && taken.Status.Ready && taken.Status.IP == "203.0.113.77"
	})

	rule := &kubeovn.IptablesFIPRule{
		ObjectMeta: metav1.ObjectMeta{Name: "rule"}, Spec: kubeovn.IptablesFIPRuleSpec{EIP: taken.Name, InternalIP: "10.10.0.2"},
	}
	create(rule)
	eventually(t, "the mapping to be in force", func() bool {
		return get(rule) && rule.Status.Ready && rule.Status.V4IP == "203.0.113.77"
	})
}
