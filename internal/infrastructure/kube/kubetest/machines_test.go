package kubetest_test

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubevirt"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

const namespace = "machines"

var ctx = context.Background()

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestMachineSimulator(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithMachines())
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}); err != nil {
		t.Fatal(err)
	}
	provider := kubeovn.Provider("attachment", namespace)
	subnet := &kubeovn.Subnet{
		ObjectMeta: metav1.ObjectMeta{Name: "machines-subnet"},
		Spec: kubeovn.SubnetSpec{
			Vpc: "vpc", Protocol: kubeovn.ProtocolIPv4, CIDRBlock: "10.20.0.0/24", Gateway: "10.20.0.1",
			ExcludeIPs: []string{"10.20.0.1", "10.20.0.2"}, Provider: provider,
		},
	}
	if err := env.Client.Create(ctx, subnet); err != nil {
		t.Fatal(err)
	}
	env.StartMachineSimulator(t)

	volume := func(name string, hotpluggable bool) kubevirt.Volume {
		return kubevirt.Volume{Name: name, PersistentVolumeClaim: &kubevirt.ClaimSource{ClaimName: "claim-" + name, Hotpluggable: hotpluggable}}
	}
	machine := &kubevirt.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "vm"},
		Spec: kubevirt.VirtualMachineSpec{
			RunStrategy: kubevirt.RunStrategyAlways,
			Template: &kubevirt.Template{
				ObjectMeta: kubevirt.TemplateMeta{Labels: map[string]string{"owner": "test"}, Annotations: map[string]string{"note": "kept"}},
				Spec: kubevirt.InstanceSpec{
					Networks: []kubevirt.Network{{Name: "nic0", Multus: &kubevirt.MultusNetwork{NetworkName: namespace + "/attachment"}}},
					Volumes:  []kubevirt.Volume{volume("boot", false)},
				},
			},
		},
	}
	if err := env.Client.Create(ctx, machine); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKeyFromObject(machine)
	instance := &kubevirt.VirtualMachineInstance{}
	launcher := func() *corev1.Pod {
		pods := &corev1.PodList{}
		if err := env.Client.List(ctx, pods, client.InNamespace(namespace), client.MatchingLabels{"owner": "test"}); err != nil || len(pods.Items) != 1 {
			return nil
		}
		return &pods.Items[0]
	}
	running := func() bool {
		return env.Client.Get(ctx, key, machine) == nil && machine.Status.PrintableStatus == "Running" &&
			env.Client.Get(ctx, key, instance) == nil && instance.Status.Phase == kubevirt.PhaseRunning && launcher() != nil
	}
	eventually(t, "the machine to run", running)
	pod := launcher()
	address := pod.Annotations[kubeovn.IPAddressAnnotation(provider)]
	if address != "10.20.0.3" || pod.Annotations["note"] != "kept" || pod.Status.Phase != corev1.PodRunning {
		t.Errorf("launcher pod: address %q, annotations %v, phase %s", address, pod.Annotations, pod.Status.Phase)
	}

	// A volume added to the template of a running machine is plugged, and unplugged when removed.
	plugged := func(want bool) func() bool {
		return func() bool {
			if env.Client.Get(ctx, key, instance) != nil {
				return false
			}
			for _, status := range instance.Status.VolumeStatus {
				if status.Name == "data" {
					return want && status.Phase == kubevirt.VolumeReady && status.HotplugVolume != nil
				}
			}
			return !want
		}
	}
	setVolumes := func(volumes ...kubevirt.Volume) {
		t.Helper()
		if err := env.Client.Get(ctx, key, machine); err != nil {
			t.Fatal(err)
		}
		machine.Spec.Template.Spec.Volumes = volumes
		if err := env.Client.Update(ctx, machine); err != nil {
			t.Fatal(err)
		}
	}
	setVolumes(volume("boot", false), volume("data", true))
	eventually(t, "the volume to be plugged", plugged(true))
	setVolumes(volume("boot", false))
	eventually(t, "the volume to be unplugged", plugged(false))

	// A machine pinned to the address it got keeps it across a stop and a start.
	setStrategy := func(strategy string) {
		t.Helper()
		if err := env.Client.Get(ctx, key, machine); err != nil {
			t.Fatal(err)
		}
		machine.Spec.RunStrategy = strategy
		machine.Spec.Template.ObjectMeta.Annotations[kubeovn.IPAddressAnnotation(provider)] = address
		if err := env.Client.Update(ctx, machine); err != nil {
			t.Fatal(err)
		}
	}
	setStrategy(kubevirt.RunStrategyHalted)
	eventually(t, "the machine to stop", func() bool {
		return env.Client.Get(ctx, key, machine) == nil && machine.Status.PrintableStatus == kubevirt.StatusStopped &&
			apierrors.IsNotFound(env.Client.Get(ctx, key, instance)) && launcher() == nil
	})

	// While the cluster has no room, a machine told to run reports it and gets no pod.
	env.SetUnschedulable(true)
	setStrategy(kubevirt.RunStrategyAlways)
	eventually(t, "the machine to be reported unschedulable", func() bool {
		return env.Client.Get(ctx, key, machine) == nil && machine.Status.PrintableStatus == "ErrorUnschedulable"
	})
	if launcher() != nil {
		t.Error("an unschedulable machine got a pod")
	}
	env.SetUnschedulable(false)
	eventually(t, "the machine to run again", running)
	if again := launcher().Annotations[kubeovn.IPAddressAnnotation(provider)]; again != address {
		t.Errorf("address after a restart: %q, want %q", again, address)
	}

	// Deleting the instance of a running machine, which is how it is reset, gives it a new one.
	first := instance.UID
	if err := env.Client.Delete(ctx, instance); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the machine to run after a reset", func() bool { return running() && instance.UID != first })

	if err := env.Client.Delete(ctx, machine); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the instance and the pod to go with the machine", func() bool {
		return apierrors.IsNotFound(env.Client.Get(ctx, key, instance)) && launcher() == nil
	})
}
