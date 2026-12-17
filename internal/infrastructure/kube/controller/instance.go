package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubevirt"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

const (
	instanceKind = "ComputeInstance"
	// guestInterface names the one interface of a machine, and cloudInitVolume the disk its
	// guest reads its configuration from.
	guestInterface  = "nic0"
	cloudInitVolume = "cloudinit"
	// stopGraceSeconds is how long a guest gets to shut down before it is powered off.
	stopGraceSeconds = 30
	// sharedCoreMillis is what a vCPU of a shared-core machine type asks of its node.
	sharedCoreMillis = 100
	bootOrderFirst   = 1
)

// guestRoutes cover every address between them. They are the routes of the pod interface of a
// machine: KubeVirt hands the guest the routes it finds there, and two halves leave the default
// route of the pod, which is the cluster's, alone.
var guestRoutes = []string{"0.0.0.0/1", "128.0.0.0/1"}

// InstanceReconciler gives each ComputeInstance a KubeVirt VirtualMachine in its project
// namespace, booted from its disks, attached to its subnetwork under the security groups of
// its network and of its tags, and configured from its metadata.
type InstanceReconciler struct {
	Client client.Client
	// APIReader reads the cluster itself: the Secrets of instances are not cached, and the
	// state of a machine that was just reset must not be read from a cache that predates it.
	APIReader client.Reader
	Topology  compute.Topology
	// RightsGrace is how long after its creation an instance that is refused its Secret waits
	// for the rights of the controller in its project namespace to be in force.
	RightsGrace time.Duration
	// ExternalSubnet names the cluster network external addresses come from; empty when there
	// is none, and access configurations then give no address.
	ExternalSubnet string
}

// SetupWithManager registers the reconciler.
func (r *InstanceReconciler) SetupWithManager(manager ctrl.Manager) error {
	owned := handler.EnqueueRequestsFromMapFunc(ownerRequest(instanceKind))
	return ctrl.NewControllerManagedBy(manager).
		For(&v1alpha1.ComputeInstance{}).
		Watches(&kubevirt.VirtualMachine{}, owned).
		Watches(&kubevirt.VirtualMachineInstance{}, owned).
		Watches(&corev1.Pod{}, owned).
		Watches(&kubeovn.IptablesEIP{}, owned).
		Watches(&kubeovn.IptablesFIPRule{}, owned).
		Watches(&v1alpha1.ComputeAddress{}, handler.EnqueueRequestsFromMapFunc(r.instancesUsing(
			func(instance *v1alpha1.ComputeInstance, object client.Object) bool {
				address := object.(*v1alpha1.ComputeAddress)
				config := accessConfigOf(instance)
				return config != nil && config.NatIP != "" && config.NatIP == address.Status.Address || usesAddress(address, instance)
			}))).
		Watches(&v1alpha1.ComputeDisk{}, handler.EnqueueRequestsFromMapFunc(r.instancesUsing(
			func(instance *v1alpha1.ComputeInstance, disk client.Object) bool {
				zone, name := compute.SplitObjectKey(disk.GetName())
				return instance.Spec.Zone == zone && slices.ContainsFunc(instance.Spec.Disks, func(d v1alpha1.InstanceDisk) bool { return d.Disk == name })
			}))).
		Watches(&v1alpha1.ComputeSubnetwork{}, handler.EnqueueRequestsFromMapFunc(r.instancesUsing(
			func(instance *v1alpha1.ComputeInstance, subnetwork client.Object) bool {
				_, name := compute.SplitObjectKey(subnetwork.GetName())
				return instance.Spec.NetworkInterface.Subnetwork == name
			}))).
		Watches(&v1alpha1.ComputeNetwork{}, handler.EnqueueRequestsFromMapFunc(r.instancesUsing(
			func(instance *v1alpha1.ComputeInstance, network client.Object) bool {
				return instance.Spec.NetworkInterface.Network == network.GetName()
			}))).
		Complete(r)
}

// instancesUsing maps something an instance depends on to the instances of its namespace that
// do, which wait for it or follow it.
func (r *InstanceReconciler) instancesUsing(uses func(*v1alpha1.ComputeInstance, client.Object) bool) handler.MapFunc {
	return func(ctx context.Context, dependency client.Object) []reconcile.Request {
		instances := &v1alpha1.ComputeInstanceList{}
		if err := r.Client.List(ctx, instances, client.InNamespace(dependency.GetNamespace())); err != nil {
			return nil
		}
		var requests []reconcile.Request
		for i := range instances.Items {
			if uses(&instances.Items[i], dependency) {
				requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&instances.Items[i])})
			}
		}
		return requests
	}
}

// Reconcile drives one instance towards its desired state.
func (r *InstanceReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	instance := &v1alpha1.ComputeInstance{}
	if err := r.Client.Get(ctx, request.NamespacedName, instance); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !instance.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, instance)
	}
	if controllerutil.AddFinalizer(instance, computeFinalizer) {
		if err := r.Client.Update(ctx, instance); err != nil {
			return ctrl.Result{}, err
		}
	}
	waitingFor, err := r.provision(ctx, instance)
	retryAfter, err := settle(instance, waitingFor, err)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, instance); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// attachment is how a machine joins the subnetwork of its instance.
type attachment struct {
	// name is the NetworkAttachmentDefinition of the subnetwork, and provider what Kube-OVN
	// knows its subnet by.
	name     string
	provider string
	gateway  netip.Addr
	// securityGroups are the groups the port of the machine joins: the one of the network,
	// then one per tag of the instance that a firewall rule names.
	securityGroups []string
}

// attachmentOf reads how the instance joins its subnetwork, and reports what it still waits for.
func (r *InstanceReconciler) attachmentOf(ctx context.Context, instance *v1alpha1.ComputeInstance) (attachment, string, error) {
	nic := instance.Spec.NetworkInterface
	// The caller checked that the installation still has the zone.
	zone, _ := r.Topology.Zone(instance.Spec.Zone)
	subnetwork := &v1alpha1.ComputeSubnetwork{}
	key := client.ObjectKey{Namespace: instance.Namespace, Name: compute.ObjectKey(zone.Region, nic.Subnetwork)}
	if err := r.Client.Get(ctx, key, subnetwork); err != nil {
		if apierrors.IsNotFound(err) {
			return attachment{}, "", failf("subnetwork %q does not exist", nic.Subnetwork)
		}
		return attachment{}, "", err
	}
	network := &v1alpha1.ComputeNetwork{}
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: instance.Namespace, Name: nic.Network}, network); err != nil {
		if apierrors.IsNotFound(err) {
			return attachment{}, "", failf("network %q does not exist", nic.Network)
		}
		return attachment{}, "", err
	}
	ipRange, err := netip.ParsePrefix(subnetwork.Spec.IPCIDRRange)
	if err != nil {
		return attachment{}, "", failf("range %q of subnetwork %q is not a valid CIDR block", subnetwork.Spec.IPCIDRRange, nic.Subnetwork)
	}
	switch {
	case subnetwork.Status.Attachment == "":
		return attachment{}, "subnetwork " + nic.Subnetwork, nil
	case network.Status.SecurityGroup == "":
		return attachment{}, "the firewall of network " + nic.Network, nil
	}
	joined := attachment{
		name: subnetwork.Status.Attachment, provider: kubeovn.Provider(subnetwork.Status.Attachment, instance.Namespace),
		gateway: compute.GatewayAddress(ipRange), securityGroups: []string{network.Status.SecurityGroup},
	}
	for _, tag := range instance.Spec.Tags {
		if group, published := network.Status.TagSecurityGroups[tag]; published {
			joined.securityGroups = append(joined.securityGroups, group)
		}
	}
	return joined, "", nil
}

func (r *InstanceReconciler) diskOf(ctx context.Context, instance *v1alpha1.ComputeInstance, name string) (*v1alpha1.ComputeDisk, error) {
	disk := &v1alpha1.ComputeDisk{}
	key := client.ObjectKey{Namespace: instance.Namespace, Name: compute.ObjectKey(instance.Spec.Zone, name)}
	return disk, r.Client.Get(ctx, key, disk)
}

// claimDisks records the instance as the user of each of its disks and returns them in the
// order the instance lists them. It comes first: what an instance holds, and may take with it
// when it is deleted, is what it claimed, whether or not it ever got a machine.
func (r *InstanceReconciler) claimDisks(ctx context.Context, instance *v1alpha1.ComputeInstance) ([]*v1alpha1.ComputeDisk, error) {
	disks := make([]*v1alpha1.ComputeDisk, 0, len(instance.Spec.Disks))
	for _, attached := range instance.Spec.Disks {
		disk, err := r.diskOf(ctx, instance, attached.Disk)
		if apierrors.IsNotFound(err) {
			return nil, failf("disk %q does not exist", attached.Disk)
		}
		if err != nil {
			return nil, err
		}
		// Two instances may have named one disk at the same moment: the first to claim it has it.
		if index := slices.IndexFunc(disk.Status.Users, func(user string) bool { return user != instance.Spec.Name }); index >= 0 {
			return nil, failf("disk %q is in use by instance %q", attached.Disk, disk.Status.Users[index])
		}
		if !disk.DeletionTimestamp.IsZero() {
			return nil, failf("disk %q is being deleted", attached.Disk)
		}
		if len(disk.Status.Users) == 0 {
			disk.Status.Users = []string{instance.Spec.Name}
			if err := r.Client.Status().Update(ctx, disk); err != nil {
				return nil, err
			}
		}
		disks = append(disks, disk)
	}
	return disks, nil
}

// volumesOf returns the claims that hold the disks of an instance, and the disk it still
// waits for.
func volumesOf(disks []*v1alpha1.ComputeDisk) (claims []string, waitingFor string) {
	for _, disk := range disks {
		if disk.Status.Volume == "" {
			return nil, "disk " + disk.Spec.Name
		}
		claims = append(claims, disk.Status.Volume)
	}
	return claims, ""
}

// releaseDisks removes the instance from the users of the disks of its zone it no longer
// lists, or of all of them when it is being deleted.
func (r *InstanceReconciler) releaseDisks(ctx context.Context, instance *v1alpha1.ComputeInstance, all bool) error {
	disks := &v1alpha1.ComputeDiskList{}
	if err := r.Client.List(ctx, disks, client.InNamespace(instance.Namespace)); err != nil {
		return err
	}
	for i := range disks.Items {
		disk := &disks.Items[i]
		index := slices.Index(disk.Status.Users, instance.Spec.Name)
		listed := slices.ContainsFunc(instance.Spec.Disks, func(d v1alpha1.InstanceDisk) bool { return d.Disk == disk.Spec.Name })
		if index < 0 || disk.Spec.Zone != instance.Spec.Zone || (listed && !all) {
			continue
		}
		disk.Status.Users = slices.Delete(disk.Status.Users, index, index+1)
		// A disk that went in the meantime has no user left to remove.
		if err := r.Client.Status().Update(ctx, disk); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

// ensureUserData keeps the Secret cloud-init reads the configuration of the guest from in step
// with the metadata of the instance. KubeVirt builds the disk from it when the machine starts.
func (r *InstanceReconciler) ensureUserData(ctx context.Context, instance *v1alpha1.ComputeInstance) error {
	userData := compute.RenderUserData(store.InstanceFromObject(instance).Metadata)
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: instance.Namespace, Name: backendName(instance)}}
	var ownershipErr error
	err := ensureFrom(ctx, r.APIReader, r.Client, instance, secret, func() {
		secret.Type = corev1.SecretTypeOpaque
		secret.Data = map[string][]byte{kubevirt.UserDataKey: []byte(userData)}
		ownershipErr = controllerutil.SetControllerReference(instance, secret, r.Client.Scheme())
	})
	return firstError(err, ownershipErr)
}

// podAnnotations are the annotations through which Kube-OVN attaches the pod of a machine:
// its port obeys the security groups, takes the address of the instance once it has one, and
// routes everything through the gateway of the subnetwork.
func podAnnotations(joined attachment, address string) map[string]string {
	routes := make([]kubeovn.Route, 0, len(guestRoutes))
	for _, destination := range guestRoutes {
		routes = append(routes, kubeovn.Route{Destination: destination, Gateway: joined.gateway.String()})
	}
	// Marshalling a list of strings cannot fail.
	encoded, _ := json.Marshal(routes)
	annotations := map[string]string{
		kubeovn.PortSecurityAnnotation(joined.provider):   labelTrue,
		kubeovn.SecurityGroupsAnnotation(joined.provider): strings.Join(joined.securityGroups, ","),
		kubeovn.RoutesAnnotation(joined.provider):         string(encoded),
	}
	if address != "" {
		annotations[kubeovn.IPAddressAnnotation(joined.provider)] = address
	}
	return annotations
}

// machineTemplate describes the guest of an instance: its size, its disks, its interface and
// where it reads its configuration from.
func (r *InstanceReconciler) machineTemplate(instance *v1alpha1.ComputeInstance, machineType compute.MachineType, joined attachment, claims []string) *kubevirt.Template {
	labels, annotations := ownerMarks(instance)
	address := instance.Spec.NetworkInterface.NetworkIP
	if address == "" {
		address = instance.Status.NetworkIP
	}
	for key, value := range podAnnotations(joined, address) {
		annotations[key] = value
	}
	memory := *resource.NewQuantity(int64(machineType.MemoryMB)<<20, resource.BinarySI)
	cpu := *resource.NewQuantity(int64(machineType.CPUs), resource.DecimalSI)
	if machineType.SharedCPU {
		cpu = *resource.NewMilliQuantity(int64(machineType.CPUs)*sharedCoreMillis, resource.DecimalSI)
	}
	logConsole, grace, first := true, int64(stopGraceSeconds), uint(bootOrderFirst)
	spec := kubevirt.InstanceSpec{
		Domain: kubevirt.Domain{
			CPU:       &kubevirt.CPU{Cores: uint32(machineType.CPUs)}, //nolint:gosec // The catalogue was validated: a machine type has few vCPUs.
			Memory:    &kubevirt.Memory{Guest: &memory},
			Resources: kubevirt.Resources{Requests: corev1.ResourceList{corev1.ResourceCPU: cpu, corev1.ResourceMemory: memory}},
			Devices: kubevirt.Devices{
				Interfaces: []kubevirt.Interface{{Name: guestInterface, Bridge: &kubevirt.InterfaceBridge{}}},
				Rng:        &kubevirt.Rng{}, LogSerialConsole: &logConsole,
			},
		},
		Networks:  []kubevirt.Network{{Name: guestInterface, Multus: &kubevirt.MultusNetwork{NetworkName: instance.Namespace + "/" + joined.name}}},
		DNSPolicy: corev1.DNSNone, DNSConfig: &corev1.PodDNSConfig{},
		TerminationGracePeriodSeconds: &grace,
	}
	for _, server := range r.Topology.EffectiveDNSServers() {
		spec.DNSConfig.Nameservers = append(spec.DNSConfig.Nameservers, server.String())
	}
	for index, attached := range instance.Spec.Disks {
		// A volume is named after its claim: a name of the platform's making, that no device
		// name chosen by a caller can collide with.
		disk := kubevirt.Disk{Name: claims[index], Serial: attached.DeviceName, Disk: &kubevirt.DiskTarget{Bus: kubevirt.BusSCSI}}
		volume := kubevirt.Volume{Name: claims[index], PersistentVolumeClaim: &kubevirt.ClaimSource{ClaimName: claims[index], Hotpluggable: true}}
		if attached.Boot {
			disk.Disk.Bus, disk.BootOrder, volume.PersistentVolumeClaim.Hotpluggable = kubevirt.BusVirtio, &first, false
		}
		spec.Domain.Devices.Disks, spec.Volumes = append(spec.Domain.Devices.Disks, disk), append(spec.Volumes, volume)
	}
	spec.Domain.Devices.Disks = append(spec.Domain.Devices.Disks, kubevirt.Disk{Name: cloudInitVolume, Disk: &kubevirt.DiskTarget{Bus: kubevirt.BusVirtio}})
	spec.Volumes = append(spec.Volumes, kubevirt.Volume{Name: cloudInitVolume, CloudInitNoCloud: &kubevirt.CloudInitNoCloud{
		UserDataSecretRef: &corev1.LocalObjectReference{Name: backendName(instance)},
	}})
	return &kubevirt.Template{ObjectMeta: kubevirt.TemplateMeta{Labels: labels, Annotations: annotations}, Spec: spec}
}

// launcher returns the pod that runs the guest of an instance, nil when it has none.
func (r *InstanceReconciler) launcher(ctx context.Context, instance *v1alpha1.ComputeInstance) (*corev1.Pod, error) {
	pods := &corev1.PodList{}
	selector := client.MatchingLabels{ownerUIDLabel: string(instance.UID), kubevirt.LauncherLabel: kubevirt.LauncherValue}
	if err := r.Client.List(ctx, pods, client.InNamespace(instance.Namespace), selector); err != nil {
		return nil, err
	}
	var found *corev1.Pod
	for i := range pods.Items {
		pod := &pods.Items[i]
		finished := pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
		if pod.DeletionTimestamp.IsZero() && !finished && (found == nil || found.CreationTimestamp.Before(&pod.CreationTimestamp)) {
			found = pod
		}
	}
	return found, nil
}

// machineInstance reads, from the cluster itself, the running instance of the machine of an
// instance; nil when the machine is off.
func (r *InstanceReconciler) machineInstance(ctx context.Context, instance *v1alpha1.ComputeInstance) (*kubevirt.VirtualMachineInstance, error) {
	running := &kubevirt.VirtualMachineInstance{}
	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: instance.Namespace, Name: backendName(instance)}, running)
	if apierrors.IsNotFound(err) || err == nil && running.Labels[ownerUIDLabel] != string(instance.UID) {
		return nil, nil
	}
	return running, err
}

// admit refuses to give a machine to an instance that takes its project past its quotas. The
// API checks them when an instance is created, but calls made at the same moment all see the
// project as it was before any of them: here an instance without a machine counts those that
// have one and those created before it, and gets none when that takes the project past a
// quota. An instance that has its machine keeps it, whatever the quotas have become since.
func (r *InstanceReconciler) admit(ctx context.Context, instance *v1alpha1.ComputeInstance, machineType compute.MachineType) error {
	machine := &kubevirt.VirtualMachine{}
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: instance.Namespace, Name: backendName(instance)}, machine)
	if err == nil || !apierrors.IsNotFound(err) {
		return err
	}
	instances, machines := &v1alpha1.ComputeInstanceList{}, &kubevirt.VirtualMachineList{}
	if err := r.Client.List(ctx, instances, client.InNamespace(instance.Namespace)); err != nil {
		return err
	}
	if err := r.Client.List(ctx, machines, client.InNamespace(instance.Namespace)); err != nil {
		return err
	}
	admitted := map[string]bool{}
	for i := range machines.Items {
		admitted[machines.Items[i].Labels[ownerUIDLabel]] = true
	}
	quotas := r.Topology.EffectiveQuotas()
	earlier, cpus := 0, machineType.CPUs
	for i := range instances.Items {
		other := &instances.Items[i]
		if other.UID == instance.UID || !admitted[string(other.UID)] && !createdBefore(other, instance) {
			continue
		}
		earlier++
		if otherType, offered := r.Topology.Catalog.MachineType(other.Spec.MachineType); offered {
			cpus += otherType.CPUs
		}
	}
	switch {
	case earlier >= quotas.Instances:
		return failf("quota exceeded: a project holds at most %d instances on this installation", quotas.Instances)
	case cpus > quotas.CPUs:
		return failf("quota exceeded: the instances of a project hold at most %d vCPUs in total on this installation", quotas.CPUs)
	}
	return nil
}

// createdBefore orders the instances of a project by creation, and by UID when they were
// created in the same second, so that every reconcile agrees on which came first.
func createdBefore(a, b *v1alpha1.ComputeInstance) bool {
	if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
		return a.CreationTimestamp.Before(&b.CreationTimestamp)
	}
	return a.UID < b.UID
}

// provision creates what the instance needs and reports what it is still waiting for.
func (r *InstanceReconciler) provision(ctx context.Context, instance *v1alpha1.ComputeInstance) (waitingFor string, err error) {
	if instance.Status.Phase == "" {
		instance.Status.Phase = compute.InstanceProvisioning
	}
	machineType, offered := r.Topology.Catalog.MachineType(instance.Spec.MachineType)
	_, located := r.Topology.Zone(instance.Spec.Zone)
	if !offered || !located {
		return r.powerOff(ctx, instance, failf("machine type %q or zone %q is no longer one of the installation",
			instance.Spec.MachineType, instance.Spec.Zone))
	}
	disks, err := r.claimDisks(ctx, instance)
	if err != nil {
		// A disk the instance cannot have must not keep it from letting go of those it no
		// longer lists, as long as no guest still has them.
		return "", firstError(r.releaseWhenOff(ctx, instance), err)
	}
	if err := r.admit(ctx, instance, machineType); err != nil {
		return "", err
	}
	joined, waitingFor, err := r.attachmentOf(ctx, instance)
	if err != nil || waitingFor != "" {
		return waitingFor, err
	}
	claims, waitingFor := volumesOf(disks)
	if waitingFor != "" {
		return waitingFor, nil
	}
	if err := r.ensureUserData(ctx, instance); err != nil {
		// The API server learns of the binding of the controller's rights in a project namespace
		// a moment after it stored it: a project just made ready may refuse its first Secret.
		// Past that moment a refusal has another cause, which the instance reports.
		if apierrors.IsForbidden(err) && time.Since(instance.CreationTimestamp.Time) < r.RightsGrace {
			return "the rights of the platform in the namespace of the project", nil
		}
		return "", err
	}
	pod, err := r.launcher(ctx, instance)
	if err != nil {
		return "", err
	}
	recordPod(instance, pod)
	// The address the machine got first is the address of the instance for its whole life.
	if pod != nil && instance.Status.NetworkIP == "" {
		instance.Status.NetworkIP = pod.Annotations[kubeovn.IPAddressAnnotation(joined.provider)]
	}
	machine := &kubevirt.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Namespace: instance.Namespace, Name: backendName(instance)}}
	var ownershipErr error
	err = ensure(ctx, r.Client, instance, machine, func() {
		machine.Spec.RunStrategy = kubevirt.RunStrategyHalted
		if instance.Spec.Running {
			machine.Spec.RunStrategy = kubevirt.RunStrategyAlways
		}
		machine.Spec.Template = r.machineTemplate(instance, machineType, joined, claims)
		ownershipErr = controllerutil.SetControllerReference(instance, machine, r.Client.Scheme())
	})
	if err != nil || ownershipErr != nil {
		return "", firstError(err, ownershipErr)
	}
	running, err := r.machineInstance(ctx, instance)
	if err != nil {
		return "", err
	}
	if instance.Spec.ResetCount > instance.Status.ObservedResetCount {
		carriedOut, err := r.resetCarriedOut(ctx, instance)
		if err != nil {
			return "", err
		}
		instance.Status.ObservedResetCount = instance.Spec.ResetCount
		if !carriedOut && running != nil && running.DeletionTimestamp.IsZero() && instance.Spec.Running {
			// KubeVirt powers the machine off with its instance, and boots it again.
			if err := r.Client.Delete(ctx, running); client.IgnoreNotFound(err) != nil {
				return "", err
			}
			instance.Status.Phase = compute.InstanceStaging
			return "the virtual machine to start again", nil
		}
	}
	if waitingFor, err = r.power(instance, machine, running, pod); err != nil || waitingFor != "" {
		return waitingFor, err
	}
	if running != nil {
		if waitingFor = pluggedVolumes(running, claims[1:]); waitingFor != "" {
			return waitingFor, nil
		}
		if err := r.joinSecurityGroups(ctx, pod, joined); err != nil {
			return "", err
		}
	}
	// Detached disks are let go first: an external address still awaited must not hold them.
	if err := r.releaseDisks(ctx, instance, false); err != nil {
		return "", err
	}
	return r.reconcileExternalAccess(ctx, instance)
}

// resetCarriedOut reads, from the cluster itself, whether the reset the instance asks for was
// recorded as done already: the instance being reconciled may come from a cache that predates
// it, and the machine must not be powered off twice for one reset.
func (r *InstanceReconciler) resetCarriedOut(ctx context.Context, instance *v1alpha1.ComputeInstance) (bool, error) {
	recorded := &v1alpha1.ComputeInstance{}
	if err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(instance), recorded); err != nil {
		return false, err
	}
	return recorded.Status.ObservedResetCount >= instance.Spec.ResetCount, nil
}

// recordPod publishes which pod runs the guest of the instance, which is where its serial port
// is read; none while the instance is off.
func recordPod(instance *v1alpha1.ComputeInstance, pod *corev1.Pod) {
	instance.Status.Pod = ""
	if pod != nil {
		instance.Status.Pod = pod.Name
	}
}

// releaseWhenOff lets go of the disks the instance no longer lists, when no guest runs that
// could still have them.
func (r *InstanceReconciler) releaseWhenOff(ctx context.Context, instance *v1alpha1.ComputeInstance) error {
	running, err := r.machineInstance(ctx, instance)
	if err != nil || running != nil {
		return err
	}
	return r.releaseDisks(ctx, instance, false)
}

// powerOff is what is left to do for an instance the installation no longer defines, its
// machine type or its zone having left the configuration: its machine cannot be described any
// more, and can still be turned off. The instance stays failed, with the cause given, unless
// it is asked to be off and is.
func (r *InstanceReconciler) powerOff(ctx context.Context, instance *v1alpha1.ComputeInstance, cause error) (string, error) {
	machine := &kubevirt.VirtualMachine{}
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: instance.Namespace, Name: backendName(instance)}, machine)
	if err != nil || machine.Labels[ownerUIDLabel] != string(instance.UID) || instance.Spec.Running {
		return "", firstError(client.IgnoreNotFound(err), cause)
	}
	if machine.Spec.RunStrategy != kubevirt.RunStrategyHalted {
		before := machine.DeepCopy()
		machine.Spec.RunStrategy = kubevirt.RunStrategyHalted
		if err := r.Client.Patch(ctx, machine, client.MergeFrom(before)); err != nil {
			return "", err
		}
	}
	running, err := r.machineInstance(ctx, instance)
	if err != nil {
		return "", err
	}
	pod, err := r.launcher(ctx, instance)
	if err != nil {
		return "", err
	}
	recordPod(instance, pod)
	return r.power(instance, machine, running, pod)
}

// power records where the machine is on its way to the power state the instance asks for, and
// reports what it still waits for.
func (r *InstanceReconciler) power(instance *v1alpha1.ComputeInstance, machine *kubevirt.VirtualMachine, running *kubevirt.VirtualMachineInstance, pod *corev1.Pod) (string, error) {
	if !instance.Spec.Running {
		if running == nil && pod == nil {
			instance.Status.Phase = compute.InstanceTerminated
			return "", nil
		}
		instance.Status.Phase = compute.InstanceStopping
		return "the virtual machine to stop", nil
	}
	if running != nil && running.DeletionTimestamp.IsZero() && running.Status.Phase == kubevirt.PhaseRunning && pod != nil {
		instance.Status.Phase = compute.InstanceRunning
		return "", nil
	}
	instance.Status.Phase = compute.InstanceProvisioning
	if running != nil {
		instance.Status.Phase = compute.InstanceStaging
	}
	if status := machine.Status.PrintableStatus; slices.Contains(kubevirt.FailureStatuses, status) {
		return "", failf("the cluster cannot start the virtual machine: %s", status)
	}
	return "the virtual machine to start", nil
}

// pluggedVolumes compares the data disks of a running machine with the claims the instance
// lists, and reports the plugging or unplugging it still waits for.
func pluggedVolumes(running *kubevirt.VirtualMachineInstance, claims []string) string {
	for _, claim := range claims {
		plugged := slices.ContainsFunc(running.Status.VolumeStatus, func(status kubevirt.VolumeStatus) bool {
			return status.Name == claim && status.Phase == kubevirt.VolumeReady
		})
		if !plugged {
			return "a disk to be attached to the running virtual machine"
		}
	}
	for _, status := range running.Status.VolumeStatus {
		if status.HotplugVolume != nil && !slices.Contains(claims, status.Name) {
			return "a disk to be detached from the running virtual machine"
		}
	}
	return ""
}

// joinSecurityGroups puts the port of a running machine in the security groups of its
// instance. Kube-OVN reads them from the pod, and follows a change made there.
func (r *InstanceReconciler) joinSecurityGroups(ctx context.Context, pod *corev1.Pod, joined attachment) error {
	key, wanted := kubeovn.SecurityGroupsAnnotation(joined.provider), strings.Join(joined.securityGroups, ",")
	if pod == nil || pod.Annotations[key] == wanted {
		return nil
	}
	before := pod.DeepCopy()
	if pod.Annotations == nil {
		pod.Annotations = map[string]string{}
	}
	pod.Annotations[key] = wanted
	return r.Client.Patch(ctx, pod, client.MergeFrom(before))
}

// finalize removes the machine of an instance, then what the instance held: its external
// address, its configuration, the disks it was to take with it, and its place among the users of the others.
func (r *InstanceReconciler) finalize(ctx context.Context, instance *v1alpha1.ComputeInstance) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(instance, computeFinalizer) {
		return ctrl.Result{}, nil
	}
	machineGone, err := removeOwned(ctx, r.Client, instance, &kubevirt.VirtualMachineList{}, nil)
	if err != nil {
		return ctrl.Result{}, err
	}
	running, err := r.machineInstance(ctx, instance)
	if err != nil {
		return ctrl.Result{}, err
	}
	pod, err := r.launcher(ctx, instance)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !machineGone || running != nil || pod != nil {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	if r.ExternalSubnet != "" {
		waitingFor, err := r.releaseExternalAccess(ctx, instance, "")
		if err != nil {
			return ctrl.Result{}, err
		}
		if waitingFor != "" {
			return ctrl.Result{RequeueAfter: backendRecheck}, nil
		}
	}
	if err := r.removeUserData(ctx, instance); err != nil {
		return ctrl.Result{}, err
	}
	disksGone, err := r.deleteOwnDisks(ctx, instance)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !disksGone {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	if err := r.releaseDisks(ctx, instance, true); err != nil {
		return ctrl.Result{}, err
	}
	controllerutil.RemoveFinalizer(instance, computeFinalizer)
	return ctrl.Result{}, r.Client.Update(ctx, instance)
}

// removeUserData deletes the configuration of the guest. The right to read it is bound in the
// namespace of the project and goes with it: when a project is deleted, the cluster may remove
// that binding before the instance is finalized. The Secret is then left to the cluster, which
// deletes it with its namespace. In a namespace that stays, a refusal is a failure like another.
func (r *InstanceReconciler) removeUserData(ctx context.Context, instance *v1alpha1.ComputeInstance) error {
	secret := &corev1.Secret{}
	key := client.ObjectKey{Namespace: instance.Namespace, Name: backendName(instance)}
	if err := r.APIReader.Get(ctx, key, secret); err != nil {
		if !apierrors.IsForbidden(err) {
			return client.IgnoreNotFound(err)
		}
		namespace := &corev1.Namespace{}
		if err := r.Client.Get(ctx, client.ObjectKey{Name: instance.Namespace}, namespace); err != nil {
			return err
		}
		if namespace.DeletionTimestamp.IsZero() {
			return err
		}
		return nil
	}
	if secret.Labels[ownerUIDLabel] != string(instance.UID) {
		return nil
	}
	return client.IgnoreNotFound(r.Client.Delete(ctx, secret))
}

// deleteOwnDisks deletes the disks the instance takes with it, and reports whether they are
// gone. It takes only what it holds: a disk it listed and never got, because another instance
// had it, is not its own, even once that instance let it go. The disk is read from the cluster
// itself and deleted only as it was read: an instance that claims it in between changes it, and
// the deletion is then refused and looked at again.
func (r *InstanceReconciler) deleteOwnDisks(ctx context.Context, instance *v1alpha1.ComputeInstance) (gone bool, err error) {
	gone = true
	for _, attached := range instance.Spec.Disks {
		if !attached.AutoDelete {
			continue
		}
		disk := &v1alpha1.ComputeDisk{}
		key := client.ObjectKey{Namespace: instance.Namespace, Name: compute.ObjectKey(instance.Spec.Zone, attached.Disk)}
		if err := r.APIReader.Get(ctx, key, disk); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return false, err
		}
		if !slices.Equal(disk.Status.Users, []string{instance.Spec.Name}) {
			continue
		}
		gone = false
		if !disk.DeletionTimestamp.IsZero() {
			continue
		}
		asRead := client.Preconditions{UID: &disk.UID, ResourceVersion: &disk.ResourceVersion}
		if err := r.Client.Delete(ctx, disk, asRead); client.IgnoreNotFound(err) != nil {
			return false, fmt.Errorf("delete disk %s with its instance: %w", attached.Disk, err)
		}
	}
	return gone, nil
}
