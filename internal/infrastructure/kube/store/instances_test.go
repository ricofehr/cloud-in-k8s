package store_test

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubevirt"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

func TestInstanceStore(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithMachines())
	namespaceName := v1alpha1.ProjectNamespace(computeProject)
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespaceName}}); err != nil {
		t.Fatal(err)
	}
	const zone = "us-central1-a"

	t.Run("instances", func(t *testing.T) {
		instances := store.NewInstances(env.Client)
		wanted := domain.Instance{
			Meta: computeMeta("vm-1", 80), Zone: zone, MachineType: "e2-micro", Running: true,
			Disks: []domain.AttachedDisk{
				{Disk: "vm-1", DeviceName: "persistent-disk-0", Boot: true, AutoDelete: true}, {Disk: "data-1", DeviceName: "data"},
			},
			Interface: domain.NetworkInterface{
				Network: "net-a", Subnetwork: "sub-a", RequestedIP: netip.MustParseAddr("10.10.0.50"),
				AccessConfigs: []domain.AccessConfig{{Name: "External NAT", Type: domain.AccessConfigNAT, NetworkTier: "PREMIUM", NatIP: "203.0.113.30"}},
			},
			Tags: []string{"web"}, Labels: map[string]string{"env": "dev"},
			Metadata:        []domain.MetadataItem{{Key: "startup-script", Value: "#!/bin/sh\necho hello\n"}, {Key: "empty"}},
			ServiceAccounts: `[{"email":"default"}]`, Scheduling: `{"automaticRestart":true}`,
		}
		created, err := instances.Create(ctx, wanted)
		if err != nil || created.UID == "" || created.Generation != 1 || created.Status() != domain.InstanceProvisioning {
			t.Fatalf("create: %+v, %v", created, err)
		}
		got, err := instances.Get(ctx, computeProject, zone, "vm-1")
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "vm-1" || got.Zone != zone || got.ID != 80 || got.MachineType != "e2-micro" || !got.Running || got.Description != "described" ||
			len(got.Disks) != 2 || got.Disks[0] != wanted.Disks[0] || got.Disks[1] != wanted.Disks[1] ||
			got.Interface.Network != "net-a" || got.Interface.Subnetwork != "sub-a" || got.Interface.RequestedIP != wanted.Interface.RequestedIP ||
			len(got.Interface.AccessConfigs) != 1 || got.Interface.AccessConfigs[0] != wanted.Interface.AccessConfigs[0] ||
			len(got.Tags) != 1 || got.Labels["env"] != "dev" || len(got.Metadata) != 2 || got.Metadata[0] != wanted.Metadata[0] || got.Metadata[1].Key != "empty" ||
			got.ServiceAccounts != wanted.ServiceAccounts || got.Scheduling != wanted.Scheduling {
			t.Errorf("get: %+v", got)
		}
		_, err = instances.Get(ctx, computeProject, "us-central1-b", "vm-1")
		wantStatus(t, "get in another zone", err, apierror.NotFound)

		stopped, err := instances.Update(ctx, computeProject, zone, "vm-1", func(i *domain.Instance) error {
			i.Running, i.ResetCount, i.Tags = false, 1, []string{"web", "db"}
			return nil
		})
		if err != nil || stopped.Running || stopped.ResetCount != 1 || stopped.Generation != 2 || len(stopped.Tags) != 2 {
			t.Errorf("update: %+v, %v", stopped, err)
		}
		for name, mutate := range map[string]func(*domain.Instance){
			"machine type": func(i *domain.Instance) { i.MachineType = "e2-small" },
			"subnetwork":   func(i *domain.Instance) { i.Interface.Subnetwork = "sub-b" },
			"address":      func(i *domain.Instance) { i.Interface.RequestedIP = netip.MustParseAddr("10.10.0.51") },
			"reset count":  func(i *domain.Instance) { i.ResetCount = 0 },
		} {
			_, err := instances.Update(ctx, computeProject, zone, "vm-1", func(i *domain.Instance) error { mutate(i); return nil })
			wantStatus(t, name+" change refused by the API server", err, apierror.InvalidArgument)
		}
		object := &v1alpha1.ComputeInstance{}
		key := client.ObjectKey{Namespace: namespaceName, Name: zone + ".vm-1"}
		for field, change := range map[string]func(){
			"id": func() { object.Spec.ID = "81" }, "name": func() { object.Spec.Name = "vm-2" }, "zone": func() { object.Spec.Zone = "us-central1-b" },
		} {
			if err := env.Client.Get(ctx, key, object); err != nil {
				t.Fatal(err)
			}
			change()
			if err := env.Client.Update(ctx, object); !apierrors.IsInvalid(err) {
				t.Errorf("changing the %s must be refused by the API server, got %v", field, err)
			}
		}
		if err := env.Client.Get(ctx, key, object); err != nil {
			t.Fatal(err)
		}
		object.Status.Phase, object.Status.NetworkIP, object.Status.ObservedResetCount = domain.InstanceTerminated, "10.10.0.50", 1
		object.Status.ExternalIP = "203.0.113.30"
		if err := env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
		observed, err := instances.Get(ctx, computeProject, zone, "vm-1")
		if err != nil || observed.Status() != domain.InstanceTerminated || observed.NetworkIP != "10.10.0.50" || observed.ExternalIP != "203.0.113.30" {
			t.Errorf("observed instance: %+v, %v", observed, err)
		}
		if listed, err := instances.List(ctx, computeProject); err != nil || len(listed) != 1 {
			t.Errorf("list: %+v, %v", listed, err)
		}
		if err := instances.Delete(ctx, computeProject, zone, "vm-1"); err != nil {
			t.Errorf("delete: %v", err)
		}
	})

	// The mirrored types must name fields the way KubeVirt's own CRDs do: the API server prunes
	// what they do not define, so a field that comes back was understood.
	t.Run("virtual machine mirrors", func(t *testing.T) {
		logConsole, grace, memory := true, int64(30), resource.MustParse("1024Mi")
		spec := kubevirt.InstanceSpec{
			Domain: kubevirt.Domain{
				CPU: &kubevirt.CPU{Cores: 2}, Memory: &kubevirt.Memory{Guest: &memory},
				Resources: kubevirt.Resources{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m"), corev1.ResourceMemory: memory}},
				Devices: kubevirt.Devices{
					Disks: []kubevirt.Disk{
						{Name: "disk-0", Disk: &kubevirt.DiskTarget{Bus: kubevirt.BusVirtio}, Serial: "persistent-disk-0"},
						{Name: "disk-1", Disk: &kubevirt.DiskTarget{Bus: kubevirt.BusSCSI}, Serial: "data"},
						{Name: "cloudinit", Disk: &kubevirt.DiskTarget{Bus: kubevirt.BusVirtio}},
					},
					Interfaces: []kubevirt.Interface{{Name: "nic0", Bridge: &kubevirt.InterfaceBridge{}}},
					Rng:        &kubevirt.Rng{}, LogSerialConsole: &logConsole,
				},
			},
			Networks: []kubevirt.Network{{Name: "nic0", Multus: &kubevirt.MultusNetwork{NetworkName: namespaceName + "/cloud-attachment"}}},
			Volumes: []kubevirt.Volume{
				{Name: "disk-0", PersistentVolumeClaim: &kubevirt.ClaimSource{ClaimName: "cloud-boot"}},
				{Name: "disk-1", PersistentVolumeClaim: &kubevirt.ClaimSource{ClaimName: "cloud-data", Hotpluggable: true}},
				{Name: "cloudinit", CloudInitNoCloud: &kubevirt.CloudInitNoCloud{UserDataSecretRef: &corev1.LocalObjectReference{Name: "cloud-userdata"}}},
			},
			DNSPolicy: corev1.DNSNone, DNSConfig: &corev1.PodDNSConfig{Nameservers: []string{"192.0.2.53"}},
			TerminationGracePeriodSeconds: &grace,
		}
		machine := &kubevirt.VirtualMachine{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespaceName, Name: "cloud-machine"},
			Spec: kubevirt.VirtualMachineSpec{
				RunStrategy: kubevirt.RunStrategyAlways,
				Template: &kubevirt.Template{
					ObjectMeta: kubevirt.TemplateMeta{Labels: map[string]string{"a": "b"}, Annotations: map[string]string{"c": "d"}},
					Spec:       spec,
				},
			},
		}
		if err := env.Client.Create(ctx, machine); err != nil {
			t.Fatal(err)
		}
		machine.Status = kubevirt.VirtualMachineStatus{PrintableStatus: "Running"}
		if err := env.Client.Status().Update(ctx, machine); err != nil {
			t.Fatal(err)
		}
		stored := &kubevirt.VirtualMachine{}
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
			t.Fatal(err)
		}
		if diff := mirrorDiff(machine.Spec, stored.Spec); diff != "" {
			t.Errorf("the API server did not keep the machine as written: %s", diff)
		}
		if stored.Status != machine.Status {
			t.Errorf("machine status: %+v", stored.Status)
		}

		instance := &kubevirt.VirtualMachineInstance{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespaceName, Name: "cloud-machine"},
			Spec:       spec,
			Status: kubevirt.VirtualMachineInstanceStatus{
				Phase: kubevirt.PhaseRunning,
				VolumeStatus: []kubevirt.VolumeStatus{
					{Name: "disk-0", Target: "vda"},
					{Name: "disk-1", Target: "sda", Phase: kubevirt.VolumeReady, HotplugVolume: &kubevirt.HotplugVolumeStatus{AttachPodName: "hp-volume-x"}},
				},
			},
		}
		if err := env.Client.Create(ctx, instance); err != nil {
			t.Fatal(err)
		}
		storedInstance := &kubevirt.VirtualMachineInstance{}
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(instance), storedInstance); err != nil {
			t.Fatal(err)
		}
		if diff := mirrorDiff(instance.Spec, storedInstance.Spec); diff != "" {
			t.Errorf("the API server did not keep the instance as written: %s", diff)
		}
		if diff := mirrorDiff(instance.Status, storedInstance.Status); diff != "" {
			t.Errorf("the API server did not keep the status of the instance: %s", diff)
		}
	})
}

// mirrorDiff describes how what the API server returned differs from what was written; it is
// empty when they are the same.
func mirrorDiff(written, stored any) string {
	if equality.Semantic.DeepEqual(written, stored) {
		return ""
	}
	// Marshalling the mirrored types cannot fail.
	writtenJSON, _ := json.Marshal(written)
	storedJSON, _ := json.Marshal(stored)
	return fmt.Sprintf("written %s, stored %s", writtenJSON, storedJSON)
}
