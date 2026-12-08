package controller_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cdi"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubevirt"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/controller"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

// startInstances starts a test API server with both backends and KubeVirt simulated, the
// reconcilers running, and network net-a with subnetwork sub-a, 10.10.0.0/24.
func startInstances(t *testing.T) backend {
	t.Helper()
	return startInstancesOn(t, kubetest.InstanceTopology())
}

func startInstancesOn(t *testing.T, topology compute.Topology) backend {
	t.Helper()
	env := kubetest.Start(t, kubetest.WithMachines())
	env.StartSimulator(t)
	env.StartVolumeSimulator(t)
	env.StartMachineSimulator(t)
	env.StartControllers(t, topology)
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: netNamespace}}); err != nil {
		t.Fatal(err)
	}
	b := backend{t: t, env: env}
	b.network("net-a", false)
	b.ready(b.subnetwork("sub-a", "net-a", "10.10.0.0/24"))
	return b
}

func (b backend) instance(name string, disks ...v1alpha1.InstanceDisk) *v1alpha1.ComputeInstance {
	b.t.Helper()
	instance := &v1alpha1.ComputeInstance{
		ObjectMeta: metav1.ObjectMeta{Name: kubetest.Zone + "." + name},
		Spec: v1alpha1.ComputeInstanceSpec{
			ID: "9", Name: name, Zone: kubetest.Zone, MachineType: "e2-micro", Running: true, Disks: disks,
			NetworkInterface: v1alpha1.InstanceNetworkInterface{Network: "net-a", Subnetwork: "sub-a"},
		},
	}
	b.create(instance)
	return instance
}

func bootDisk(name string) v1alpha1.InstanceDisk {
	return v1alpha1.InstanceDisk{Disk: name, DeviceName: "persistent-disk-0", Boot: true, AutoDelete: true}
}

// change applies a change to the spec of an instance, as the API does, again when the
// reconciler wrote the status of the instance in between.
func (b backend) change(instance *v1alpha1.ComputeInstance, mutate func(*v1alpha1.ComputeInstanceSpec)) {
	b.t.Helper()
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if !b.get(instance) {
			b.t.Fatal("the instance is gone")
		}
		mutate(&instance.Spec)
		return b.env.Client.Update(ctx, instance)
	})
	if err != nil {
		b.t.Fatal(err)
	}
}

func (b backend) machineOf(instance *v1alpha1.ComputeInstance) *kubevirt.VirtualMachine {
	b.t.Helper()
	machine := &kubevirt.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: backendName(instance)}}
	if !b.get(machine) {
		b.t.Fatalf("instance %s has no virtual machine", instance.Name)
	}
	return machine
}

// launcherOf returns the pod running the guest of an instance, nil when it has none.
func (b backend) launcherOf(instance *v1alpha1.ComputeInstance) *corev1.Pod {
	pods := &corev1.PodList{}
	if err := b.env.Client.List(ctx, pods, client.InNamespace(netNamespace), client.MatchingLabels{ownerUID: string(instance.UID)}); err != nil || len(pods.Items) != 1 {
		return nil
	}
	return &pods.Items[0]
}

func (b backend) users(disk *v1alpha1.ComputeDisk) []string {
	b.t.Helper()
	if !b.get(disk) {
		b.t.Fatalf("disk %s is gone", disk.Name)
	}
	return disk.Status.Users
}

func TestSubnetsServeDHCP(t *testing.T) {
	topology := kubetest.Topology(true)
	b := startBackend(t, topology)
	b.network("net-a", false)
	subnetwork := b.subnetwork("sub-a", "net-a", "10.10.0.0/24")
	b.ready(subnetwork)
	subnet := &kubeovn.Subnet{ObjectMeta: metav1.ObjectMeta{Name: backendName(subnetwork)}}
	const options = "lease_time=3600,dns_server={1.1.1.1,8.8.8.8}"
	if !b.get(subnet) || !subnet.Spec.EnableDHCP || subnet.Spec.DHCPv4Options != options {
		t.Fatalf("subnet of a new subnetwork: DHCP %v with %q", subnet.Spec.EnableDHCP, subnet.Spec.DHCPv4Options)
	}

	// A subnet made before subnets served DHCP gets the options when its subnetwork is next looked at.
	subnet.Spec.EnableDHCP, subnet.Spec.DHCPv4Options = false, ""
	if err := b.env.Client.Update(ctx, subnet); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the subnet of an earlier subnetwork to serve DHCP", func() bool {
		return b.get(subnet) && subnet.Spec.EnableDHCP && subnet.Spec.DHCPv4Options == options
	})
}

func TestInstanceReconciler(t *testing.T) {
	b := startInstances(t)
	rule := firewall("allow-web", v1alpha1.ComputeFirewallSpec{
		Priority: 1000, Allowed: []v1alpha1.FirewallProtocolPorts{{Protocol: "tcp", Ports: []string{"8080"}}},
		SourceRanges: []string{"10.10.0.0/24"}, TargetTags: []string{"web"},
	})
	b.create(rule)
	b.ready(rule)
	network := &v1alpha1.ComputeNetwork{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "net-a"}}
	eventually(t, "the network to publish the group of the tag", func() bool { return b.get(network) && network.Status.TagSecurityGroups["web"] != "" })
	networkGroup, webGroup := network.Status.SecurityGroup, network.Status.TagSecurityGroups["web"]
	subnetwork := &v1alpha1.ComputeSubnetwork{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: kubetest.Region + ".sub-a"}}
	if !b.get(subnetwork) {
		t.Fatal("no subnetwork")
	}
	provider := kubeovn.Provider(subnetwork.Status.Attachment, netNamespace)

	image := kubetest.Catalog().Images[1]
	boot := b.disk("vm-1", "pd-standard", 3, &image)
	data := b.disk("data-1", "pd-standard", 10, nil)
	instance := b.instance("vm-1", bootDisk("vm-1"))
	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) {
		spec.Tags = []string{"web", "unused"}
		spec.Metadata = []v1alpha1.InstanceMetadataItem{{Key: "startup-script", Value: "#!/bin/sh\necho hello\n"}}
	})
	b.ready(instance)
	b.ready(data)

	if instance.Status.Phase != compute.InstanceRunning || instance.Status.NetworkIP != "10.10.0.2" {
		t.Errorf("running instance: phase %s, address %q", instance.Status.Phase, instance.Status.NetworkIP)
	}
	if running := b.launcherOf(instance); running == nil || instance.Status.Pod != running.Name {
		t.Errorf("the instance publishes pod %q, its guest runs in %+v", instance.Status.Pod, running)
	}
	machine := b.machineOf(instance)
	spec := machine.Spec.Template.Spec
	memory := resource.MustParse("1024Mi")
	if machine.Spec.RunStrategy != kubevirt.RunStrategyAlways || spec.Domain.CPU.Cores != 2 || spec.Domain.Memory.Guest.Cmp(memory) != 0 ||
		spec.Domain.Resources.Requests.Cpu().MilliValue() != 200 || spec.Domain.Resources.Requests.Memory().Cmp(memory) != 0 {
		t.Errorf("size of the machine: strategy %s, domain %+v", machine.Spec.RunStrategy, spec.Domain)
	}
	if len(spec.Volumes) != 2 || spec.Volumes[0].PersistentVolumeClaim.ClaimName != backendName(boot) || spec.Volumes[0].PersistentVolumeClaim.Hotpluggable ||
		spec.Volumes[1].CloudInitNoCloud.UserDataSecretRef.Name != backendName(instance) ||
		len(spec.Domain.Devices.Disks) != 2 || spec.Domain.Devices.Disks[0].Disk.Bus != kubevirt.BusVirtio || spec.Domain.Devices.Disks[0].Serial != "persistent-disk-0" ||
		*spec.Domain.Devices.Disks[0].BootOrder != 1 {
		t.Errorf("disks of the machine: %+v, %+v", spec.Volumes, spec.Domain.Devices.Disks)
	}
	if len(spec.Networks) != 1 || spec.Networks[0].Multus.NetworkName != netNamespace+"/"+subnetwork.Status.Attachment ||
		len(spec.Domain.Devices.Interfaces) != 1 || spec.Domain.Devices.Interfaces[0].Bridge == nil || spec.Domain.Devices.Interfaces[0].Name != spec.Networks[0].Name {
		t.Errorf("interface of the machine: %+v, %+v", spec.Networks, spec.Domain.Devices.Interfaces)
	}
	if spec.DNSPolicy != corev1.DNSNone || !slices.Equal(spec.DNSConfig.Nameservers, []string{"192.0.2.53"}) || !*spec.Domain.Devices.LogSerialConsole {
		t.Errorf("resolvers and console of the machine: %s %+v", spec.DNSPolicy, spec.DNSConfig)
	}
	wantGroups := networkGroup + "," + webGroup
	annotations := machine.Spec.Template.ObjectMeta.Annotations
	if annotations[kubeovn.PortSecurityAnnotation(provider)] != "true" || annotations[kubeovn.SecurityGroupsAnnotation(provider)] != wantGroups ||
		annotations[kubeovn.RoutesAnnotation(provider)] != `[{"dst":"0.0.0.0/1","gw":"10.10.0.1"},{"dst":"128.0.0.0/1","gw":"10.10.0.1"}]` {
		t.Errorf("annotations of the pod of the machine: %v", annotations)
	}
	if machine.Labels[v1alpha1.ProjectIDLabel] != netProject || machine.Labels[ownerUID] != string(instance.UID) || !metav1.IsControlledBy(machine, instance) {
		t.Errorf("the machine is not tied to its instance: %v, %v", machine.Labels, machine.OwnerReferences)
	}
	eventually(t, "the address of the instance to be pinned on its machine", func() bool {
		return b.get(machine) && machine.Spec.Template.ObjectMeta.Annotations[kubeovn.IPAddressAnnotation(provider)] == "10.10.0.2"
	})
	pod := b.launcherOf(instance)
	if pod == nil || pod.Annotations[kubeovn.SecurityGroupsAnnotation(provider)] != wantGroups {
		t.Fatalf("launcher pod: %+v", pod)
	}
	if got := b.users(boot); !slices.Equal(got, []string{"vm-1"}) {
		t.Errorf("users of the boot disk: %v", got)
	}

	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: backendName(instance)}}
	wantUserData := func(items ...compute.MetadataItem) func() bool {
		return func() bool {
			return b.get(secret) && string(secret.Data[kubevirt.UserDataKey]) == compute.RenderUserData(items)
		}
	}
	if !wantUserData(compute.MetadataItem{Key: "startup-script", Value: "#!/bin/sh\necho hello\n"})() || secret.Labels[ownerUID] != string(instance.UID) {
		t.Errorf("user data of the instance: %q, labels %v", secret.Data[kubevirt.UserDataKey], secret.Labels)
	}
	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) {
		spec.Metadata = []v1alpha1.InstanceMetadataItem{{Key: "ssh-keys", Value: "alice:ssh-ed25519 AAAA alice@example"}}
	})
	eventually(t, "the user data to follow the metadata", wantUserData(compute.MetadataItem{Key: "ssh-keys", Value: "alice:ssh-ed25519 AAAA alice@example"}))
	b.ready(instance)
	if again := b.launcherOf(instance); again == nil || again.UID != pod.UID {
		t.Error("a change of metadata restarted the machine")
	}

	// A change of tags reaches the running machine, and the machine it will be at its next start.
	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Tags = nil })
	b.ready(instance)
	if again := b.launcherOf(instance); again == nil || again.UID != pod.UID || again.Annotations[kubeovn.SecurityGroupsAnnotation(provider)] != networkGroup {
		t.Errorf("security groups of the running pod after its tag was removed: %+v", again)
	}
	if again := b.machineOf(instance); again.Spec.Template.ObjectMeta.Annotations[kubeovn.SecurityGroupsAnnotation(provider)] != networkGroup {
		t.Error("the machine kept the security group of a tag the instance no longer carries")
	}
	// So does a rule that starts naming a tag the instance carries.
	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Tags = []string{"db"} })
	b.ready(instance)
	second := firewall("allow-db", v1alpha1.ComputeFirewallSpec{
		Priority: 1000, Allowed: []v1alpha1.FirewallProtocolPorts{{Protocol: "tcp", Ports: []string{"5432"}}},
		SourceRanges: []string{"10.10.0.0/24"}, TargetTags: []string{"db"},
	})
	b.create(second)
	eventually(t, "the running pod to join the group of the new rule", func() bool {
		again := b.launcherOf(instance)
		return again != nil && again.UID == pod.UID && b.get(network) && network.Status.TagSecurityGroups["db"] != "" &&
			again.Annotations[kubeovn.SecurityGroupsAnnotation(provider)] == networkGroup+","+network.Status.TagSecurityGroups["db"]
	})

	// A disk is attached to the running machine, then detached.
	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) {
		spec.Disks = append(spec.Disks, v1alpha1.InstanceDisk{Disk: "data-1", DeviceName: "scratch"})
	})
	b.ready(instance)
	attached := b.machineOf(instance).Spec.Template.Spec
	if len(attached.Volumes) != 3 || attached.Volumes[1].PersistentVolumeClaim.ClaimName != backendName(data) || !attached.Volumes[1].PersistentVolumeClaim.Hotpluggable ||
		attached.Domain.Devices.Disks[1].Disk.Bus != kubevirt.BusSCSI || attached.Domain.Devices.Disks[1].Serial != "scratch" || attached.Volumes[2].CloudInitNoCloud == nil {
		t.Errorf("machine with a data disk: %+v, %+v", attached.Volumes, attached.Domain.Devices.Disks)
	}
	if got := b.users(data); !slices.Equal(got, []string{"vm-1"}) || instance.Status.Phase != compute.InstanceRunning {
		t.Errorf("users of the attached disk: %v, phase %s", got, instance.Status.Phase)
	}
	if again := b.launcherOf(instance); again == nil || again.UID != pod.UID {
		t.Error("attaching a disk restarted the machine")
	}
	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Disks = spec.Disks[:1] })
	b.ready(instance)
	if got := b.users(data); len(got) != 0 || len(b.machineOf(instance).Spec.Template.Spec.Volumes) != 2 {
		t.Errorf("after the detachment: users %v", got)
	}

	// Stopped, the instance keeps its machine, its disks and its address; started, it has the same address.
	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Running = false })
	b.ready(instance)
	if instance.Status.Phase != compute.InstanceTerminated || instance.Status.NetworkIP != "10.10.0.2" || b.launcherOf(instance) != nil || instance.Status.Pod != "" ||
		b.machineOf(instance).Spec.RunStrategy != kubevirt.RunStrategyHalted {
		t.Errorf("stopped instance: phase %s, address %q", instance.Status.Phase, instance.Status.NetworkIP)
	}
	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Running = true })
	b.ready(instance)
	restarted := b.launcherOf(instance)
	if instance.Status.Phase != compute.InstanceRunning || restarted == nil || restarted.UID == pod.UID ||
		restarted.Annotations[kubeovn.IPAddressAnnotation(provider)] != "10.10.0.2" {
		t.Errorf("started instance: phase %s, pod %+v", instance.Status.Phase, restarted)
	}

	// A reset gives the machine a new run on the same disks.
	running := &kubevirt.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: backendName(instance)}}
	if !b.get(running) {
		t.Fatal("the machine has no running instance")
	}
	firstRun := running.UID
	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.ResetCount = 1 })
	b.ready(instance)
	if !b.get(running) || running.UID == firstRun || instance.Status.ObservedResetCount != 1 || instance.Status.Phase != compute.InstanceRunning {
		t.Errorf("after a reset: run %s (was %s), observed %d, phase %s", running.UID, firstRun, instance.Status.ObservedResetCount, instance.Status.Phase)
	}
	if got := b.users(boot); !slices.Equal(got, []string{"vm-1"}) {
		t.Errorf("users of the boot disk after a reset: %v", got)
	}

	// Deleted, the instance takes its machine, its configuration and its boot disk with it,
	// and frees the disk it does not own.
	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) {
		spec.Disks = append(spec.Disks, v1alpha1.InstanceDisk{Disk: "data-1", DeviceName: "scratch"})
	})
	b.ready(instance)
	if err := b.env.Client.Delete(ctx, instance); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the instance to go", func() bool { return b.gone(instance) })
	if !b.gone(machine) || !b.gone(running) || b.launcherOf(instance) != nil || !b.gone(secret) || !b.gone(boot) {
		t.Error("the instance is gone and something made for it, or its boot disk, is still there")
	}
	if got := b.users(data); len(got) != 0 {
		t.Errorf("users of the data disk after the deletion: %v", got)
	}
}

func TestInstanceWaitsAndFailures(t *testing.T) {
	b := startInstances(t)
	b.env.PauseSimulator()
	// A pass of the simulators that had already started when they were paused still runs to its end.
	time.Sleep(time.Second)
	boot := b.disk("vm-1", "pd-standard", 10, nil)
	instance := b.instance("vm-1", bootDisk("vm-1"))
	waiting := func(what string) func() bool {
		return func() bool {
			condition := b.condition(instance)
			return condition != nil && condition.Reason == v1alpha1.ReasonProvisioning && strings.Contains(condition.Message, what)
		}
	}
	eventually(t, "the instance to wait for its disk", waiting("disk vm-1"))
	if instance.Status.Phase != compute.InstanceProvisioning || !slices.Equal(b.users(boot), []string{"vm-1"}) {
		t.Errorf("instance waiting for its disk: phase %s, users %v", instance.Status.Phase, boot.Status.Users)
	}

	b.env.SetUnschedulable(true)
	b.env.ResumeSimulator()
	message := b.failed(instance, v1alpha1.ReasonBackendFailed)
	if !strings.Contains(message, "ErrorUnschedulable") || b.launcherOf(instance) != nil {
		t.Errorf("instance the cluster cannot start: %s", message)
	}
	// The machine starts once the cluster has room, without anything being asked again.
	b.env.SetUnschedulable(false)
	b.ready(instance)
	if instance.Status.Phase != compute.InstanceRunning {
		t.Errorf("phase once the machine could start: %s", instance.Status.Phase)
	}

	// A second instance naming the same disk does not get it.
	second := b.instance("vm-2", bootDisk("vm-1"))
	if message := b.failed(second, v1alpha1.ReasonBackendFailed); !strings.Contains(message, `in use by instance "vm-1"`) {
		t.Errorf("second user of a disk: %s", message)
	}
	missing := b.instance("vm-3", bootDisk("no-such-disk"))
	if message := b.failed(missing, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "does not exist") {
		t.Errorf("instance naming a missing disk: %s", message)
	}
	// A failed instance can be deleted, and leaves the disk to its user.
	for _, failed := range []*v1alpha1.ComputeInstance{second, missing} {
		if err := b.env.Client.Delete(ctx, failed); err != nil {
			t.Fatal(err)
		}
		eventually(t, failed.Name+" to go", func() bool { return b.gone(failed) })
	}
	if got := b.users(boot); !slices.Equal(got, []string{"vm-1"}) || b.gone(boot) {
		t.Errorf("the disk of the first instance after the others were deleted: users %v", got)
	}
}

// Calls made at the same moment all pass the quota check of the API: the reconciler takes the
// instances in the order they were created, and gives no machine to those past a quota.
func TestInstancesPastAQuotaGetNoMachine(t *testing.T) {
	topology := kubetest.InstanceTopology()
	topology.Quotas = compute.Quotas{CPUs: 2}
	b := startInstancesOn(t, topology)
	b.disk("vm-1", "pd-standard", 10, nil)
	b.disk("vm-2", "pd-standard", 10, nil)
	first := b.instance("vm-1", bootDisk("vm-1"))
	b.ready(first)
	second := b.instance("vm-2", bootDisk("vm-2"))
	if message := b.failed(second, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "quota exceeded") || !strings.Contains(message, "2 vCPUs") {
		t.Errorf("instance past the vCPU quota: %s", message)
	}
	machines := &kubevirt.VirtualMachineList{}
	if err := b.env.Client.List(ctx, machines, client.InNamespace(netNamespace)); err != nil || len(machines.Items) != 1 {
		t.Errorf("machines of the project: %d, %v", len(machines.Items), err)
	}
	// The instance that has its machine keeps it and still follows what is asked of it.
	b.change(first, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Running = false })
	b.ready(first)
	if first.Status.Phase != compute.InstanceTerminated {
		t.Errorf("phase of the first instance once stopped: %s", first.Status.Phase)
	}
	if err := b.env.Client.Delete(ctx, second); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the refused instance to go", func() bool { return b.gone(second) })
}

func TestProjectsBindWorkloadRightsWhereInstancesAreServed(t *testing.T) {
	b := startInstances(t)
	created := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "bound-project"}, Spec: v1alpha1.ProjectSpec{Creator: creator, CreatorUniqueID: creatorUniqueID}}
	if err := b.env.Client.Create(ctx, created); err != nil {
		t.Fatal(err)
	}
	project := readyProject(t, b.env, created.Name)
	binding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "cloud-" + project.Name, Name: kubetest.WorkloadRole}}
	if !b.get(binding) {
		t.Fatal("a project of an installation that serves instances has no binding of the workload role")
	}
	if binding.RoleRef.Kind != "ClusterRole" || binding.RoleRef.Name != kubetest.WorkloadRole || len(binding.Subjects) != 1 ||
		binding.Subjects[0].Kind != "ServiceAccount" || binding.Subjects[0].Namespace != kubetest.PlatformNamespace {
		t.Errorf("binding: %+v to %+v", binding.RoleRef, binding.Subjects)
	}

	first := binding.UID
	if err := b.env.Client.Delete(ctx, binding); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a binding removed from a project namespace to be made again", func() bool {
		return b.get(binding) && binding.UID != first
	})
}

// A disk an instance cannot have must not keep it from letting go of one it no longer lists.
func TestStoppedInstanceReleasesWhatItNoLongerLists(t *testing.T) {
	b := startInstances(t)
	b.disk("vm-1", "pd-standard", 10, nil)
	b.disk("vm-2", "pd-standard", 10, nil)
	kept := b.disk("data-1", "pd-standard", 10, nil)
	taken := b.disk("data-2", "pd-standard", 10, nil)
	holder := b.instance("vm-2", bootDisk("vm-2"), v1alpha1.InstanceDisk{Disk: "data-2", DeviceName: "data"})
	b.ready(holder)
	instance := b.instance("vm-1", bootDisk("vm-1"), v1alpha1.InstanceDisk{Disk: "data-1", DeviceName: "data"})
	b.ready(instance)
	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Running = false })
	b.ready(instance)

	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Disks[1].Disk = "data-2" })
	if message := b.failed(instance, v1alpha1.ReasonBackendFailed); !strings.Contains(message, `in use by instance "vm-2"`) {
		t.Errorf("attaching a disk another instance holds: %s", message)
	}
	eventually(t, "the disk the instance no longer lists to be free", func() bool { return len(b.users(kept)) == 0 })
	if got := b.users(taken); !slices.Equal(got, []string{"vm-2"}) {
		t.Errorf("users of the disk the instance could not have: %v", got)
	}
}

// An instance whose machine type left the configuration can no longer be described, and can
// still be turned off.
func TestInstanceOfARetiredMachineTypeCanBeStopped(t *testing.T) {
	b := startInstances(t)
	instance := &v1alpha1.ComputeInstance{
		ObjectMeta: metav1.ObjectMeta{Name: kubetest.Zone + ".vm-1"},
		Spec: v1alpha1.ComputeInstanceSpec{
			ID: "9", Name: "vm-1", Zone: kubetest.Zone, MachineType: "retired-type", Running: true,
			Disks:            []v1alpha1.InstanceDisk{bootDisk("vm-1")},
			NetworkInterface: v1alpha1.InstanceNetworkInterface{Network: "net-a", Subnetwork: "sub-a"},
		},
	}
	b.create(instance)
	if message := b.failed(instance, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "retired-type") {
		t.Errorf("instance of a machine type the installation lacks: %s", message)
	}
	// Its machine, as it was made while the machine type existed.
	machine := &kubevirt.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: netNamespace, Name: backendName(instance),
			Labels:      map[string]string{ownerUID: string(instance.UID), "cloudk8s.dev/owner-kind": "ComputeInstance"},
			Annotations: map[string]string{"cloudk8s.dev/owner-namespace": netNamespace, "cloudk8s.dev/owner-name": instance.Name},
		},
		Spec: kubevirt.VirtualMachineSpec{RunStrategy: kubevirt.RunStrategyAlways, Template: &kubevirt.Template{
			ObjectMeta: kubevirt.TemplateMeta{Labels: map[string]string{ownerUID: string(instance.UID), "cloudk8s.dev/owner-kind": "ComputeInstance"}},
		}},
	}
	if err := b.env.Client.Create(ctx, machine); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the machine to run", func() bool { return b.launcherOf(instance) != nil })
	if condition := b.condition(instance); condition == nil || condition.Reason != v1alpha1.ReasonBackendFailed {
		t.Errorf("a running instance of a retired machine type must stay reported as failed: %+v", condition)
	}

	b.change(instance, func(spec *v1alpha1.ComputeInstanceSpec) { spec.Running = false })
	b.ready(instance)
	if instance.Status.Phase != compute.InstanceTerminated || b.launcherOf(instance) != nil || !b.get(machine) || machine.Spec.RunStrategy != kubevirt.RunStrategyHalted {
		t.Errorf("stopped instance of a retired machine type: phase %s, strategy %s", instance.Status.Phase, machine.Spec.RunStrategy)
	}
}

func TestInstanceMachinesAreNeverAdopted(t *testing.T) {
	b := startInstances(t)
	// The instance names a disk that does not exist yet, so its UID, and so the name of its
	// machine, is known while nothing has been created for it.
	instance := b.instance("vm-1", bootDisk("vm-1"))
	b.failed(instance, v1alpha1.ReasonBackendFailed)
	foreign := &kubevirt.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: backendName(instance)},
		Spec:       kubevirt.VirtualMachineSpec{RunStrategy: kubevirt.RunStrategyHalted, Template: &kubevirt.Template{}},
	}
	if err := b.env.Client.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	b.disk("vm-1", "pd-standard", 10, nil)
	if message := b.failed(instance, v1alpha1.ReasonBackendConflict); !strings.Contains(message, foreign.Name) {
		t.Errorf("conflict message: %s", message)
	}
	if err := b.env.Client.Delete(ctx, instance); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the instance to go", func() bool { return b.gone(instance) })
	if !b.get(foreign) || foreign.Labels[ownerUID] != "" || foreign.Spec.RunStrategy != kubevirt.RunStrategyHalted {
		t.Error("deleting the instance must leave a machine that was not made for it untouched")
	}
}

func TestProjectDeletionLeavesNoMachine(t *testing.T) {
	b := startInstances(t)
	b.disk("vm-1", "pd-standard", 10, nil)
	b.disk("data-1", "pd-standard", 10, nil)
	instance := b.instance("vm-1", bootDisk("vm-1"), v1alpha1.InstanceDisk{Disk: "data-1", DeviceName: "data"})
	b.ready(instance)

	// Deleting a namespace deletes everything in it at once, in no particular order.
	for _, kind := range []client.Object{&v1alpha1.ComputeInstance{}, &v1alpha1.ComputeDisk{}} {
		if err := b.env.Client.DeleteAllOf(ctx, kind, client.InNamespace(netNamespace)); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "everything made for the instances of the project to go", func() bool {
		for _, list := range []client.ObjectList{
			&v1alpha1.ComputeInstanceList{}, &v1alpha1.ComputeDiskList{}, &kubevirt.VirtualMachineList{}, &kubevirt.VirtualMachineInstanceList{},
			&corev1.PodList{}, &corev1.SecretList{}, &cdi.DataVolumeList{}, &corev1.PersistentVolumeClaimList{},
		} {
			if err := b.env.Client.List(ctx, list, client.InNamespace(netNamespace)); err != nil || apimeta.LenList(list) != 0 {
				return false
			}
		}
		return true
	})
}

// withoutSecrets reads the cluster as the controller does in a project namespace where its
// rights are no longer bound.
type withoutSecrets struct{ client.Reader }

func (r withoutSecrets) Get(ctx context.Context, key client.ObjectKey, object client.Object, options ...client.GetOption) error {
	if _, isSecret := object.(*corev1.Secret); isSecret {
		return apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, key.Name, errors.New("not bound in this namespace"))
	}
	return r.Reader.Get(ctx, key, object, options...)
}

// startUnbound starts a test API server where no reconciler runs, and returns a reconciler of
// instances that is refused the Secrets of the project namespace.
func startUnbound(t *testing.T) (backend, *controller.InstanceReconciler) {
	t.Helper()
	env := kubetest.Start(t, kubetest.WithMachines())
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: netNamespace}}); err != nil {
		t.Fatal(err)
	}
	reconciler := &controller.InstanceReconciler{Client: env.Client, APIReader: withoutSecrets{env.Client}, Topology: kubetest.InstanceTopology(), RightsGrace: time.Minute}
	return backend{t: t, env: env}, reconciler
}

// heldDisk creates a disk as its reconciler leaves it once an instance has it.
func (b backend) heldDisk(name, user string) *v1alpha1.ComputeDisk {
	b.t.Helper()
	disk := b.disk(name, "pd-standard", 10, nil)
	disk.Status.Volume, disk.Status.Users = "claim-"+name, []string{user}
	if err := b.env.Client.Status().Update(ctx, disk); err != nil {
		b.t.Fatal(err)
	}
	return disk
}

// Deleting a project deletes its namespace, and the cluster may remove the binding of the
// controller's rights there before the instances are finalized.
func TestInstanceIsFinalizedOnceItsRightsWentWithItsNamespace(t *testing.T) {
	b, reconciler := startUnbound(t)
	disk := b.heldDisk("vm-1", "vm-1")
	instance := &v1alpha1.ComputeInstance{
		ObjectMeta: metav1.ObjectMeta{Name: kubetest.Zone + ".vm-1", Finalizers: []string{"cloudk8s.dev/compute"}},
		Spec: v1alpha1.ComputeInstanceSpec{
			ID: "9", Name: "vm-1", Zone: kubetest.Zone, MachineType: "e2-micro", Disks: []v1alpha1.InstanceDisk{bootDisk("vm-1")},
			NetworkInterface: v1alpha1.InstanceNetworkInterface{Network: "net-a", Subnetwork: "sub-a"},
		},
	}
	b.create(instance)
	if err := b.env.Client.Delete(ctx, instance); err != nil {
		t.Fatal(err)
	}
	request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(instance)}

	if _, err := reconciler.Reconcile(ctx, request); !apierrors.IsForbidden(err) {
		t.Fatalf("in a namespace that stays, a Secret that cannot be read must fail the deletion: %v", err)
	}
	// No namespace controller runs here: a deleted namespace stays, marked as being deleted.
	if err := b.env.Client.Delete(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: netNamespace}}); err != nil {
		t.Fatal(err)
	}
	if _, err := reconciler.Reconcile(ctx, request); err != nil {
		t.Fatalf("finalizing an instance whose Secret can no longer be read: %v", err)
	}
	if !b.gone(disk) {
		t.Error("the instance did not take its boot disk with it")
	}
	if _, err := reconciler.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	if !b.gone(instance) {
		t.Error("the instance kept its finalizer")
	}
}

// The API server learns of the binding of the controller's rights a moment after a project was
// made ready: an instance created in between waits, and its creation does not fail. A refusal
// that lasts has another cause, which the instance reports.
func TestInstanceWaitsForTheRightsOfItsProject(t *testing.T) {
	b, reconciler := startUnbound(t)
	network := &v1alpha1.ComputeNetwork{
		ObjectMeta: metav1.ObjectMeta{Name: "net-a"},
		Spec:       v1alpha1.ComputeNetworkSpec{ID: "1", RoutingMode: "REGIONAL", MTU: 1460},
	}
	b.create(network)
	network.Status.SecurityGroup = "group-a"
	subnetwork := b.subnetwork("sub-a", "net-a", "10.10.0.0/24")
	subnetwork.Status.Attachment = "attachment-a"
	for _, object := range []client.Object{network, subnetwork} {
		if err := b.env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
	}
	b.heldDisk("vm-1", "vm-1")
	instance := b.instance("vm-1", bootDisk("vm-1"))
	request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(instance)}

	result, err := reconciler.Reconcile(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	condition := b.condition(instance)
	if condition == nil || condition.Reason != v1alpha1.ReasonProvisioning || !strings.Contains(condition.Message, "the rights of the platform") {
		t.Errorf("a new instance refused its Secret must wait for the rights of the platform, got %+v", condition)
	}
	// Nothing reports that the API server learned of a binding: the instance must look again.
	if result.RequeueAfter <= 0 {
		t.Error("an instance waiting for the rights of the platform is not looked at again")
	}

	reconciler.RightsGrace = 0
	if _, err := reconciler.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	condition = b.condition(instance)
	if condition == nil || condition.Reason != v1alpha1.ReasonBackendFailed || !strings.Contains(condition.Message, "forbidden") {
		t.Errorf("a refusal that lasts must be reported with its cause, got %+v", condition)
	}
}

func TestInstancesNeedKubeVirt(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithNetworkBackend(), kubetest.WithComputeBackend())
	options := controller.Options{Scheme: env.Scheme, Namespace: kubetest.PlatformNamespace, AllowDuplicateNames: true, Topology: kubetest.InstanceTopology()}
	_, err := controller.NewManager(env.Config, options)
	if err == nil {
		t.Fatal("a manager serving instances must not start on a cluster without KubeVirt")
	}
	for _, kind := range []string{"kubevirt.io/v1 VirtualMachine", "kubevirt.io/v1 VirtualMachineInstance"} {
		if !strings.Contains(err.Error(), kind) {
			t.Errorf("the error must name %s: %v", kind, err)
		}
	}
	// With one backend only, instances are not served and KubeVirt is not asked for.
	for name, topology := range map[string]compute.Topology{"network": kubetest.Topology(true), "compute": kubetest.ComputeTopology()} {
		options.Topology = topology
		if _, err := controller.NewManager(env.Config, options); err != nil {
			t.Errorf("with the %s backend only, the manager needs no kind of KubeVirt: %v", name, err)
		}
	}
}
