package kubetest

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubevirt"
)

const (
	// launcherLabel marks, with the UID of its instance, the pod that runs a guest.
	launcherLabel = "kubevirt.io/created-by"
	// firstWorkloadOffset is the first address of a range the simulated backend gives out: the
	// one after the gateway.
	firstWorkloadOffset = 2
)

// StartMachineSimulator plays the part of KubeVirt, of the kubelet and of the address
// allocation of Kube-OVN, which the test API server lacks. For every VirtualMachine that is to
// run it creates the instance and a launcher pod carrying the labels and annotations of the
// template and an address on the network the machine is attached to, and reports hot-plugged
// volumes as usable; for one that is to be off it removes them. It boots no guest. It needs
// WithMachines.
func (e *Env) StartMachineSimulator(t testing.TB) {
	t.Helper()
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
					e.simulateMachines(ctx)
				}
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
}

// SetUnschedulable makes the simulated cluster unable, or able again, to place the pod of a
// machine that is not running yet.
func (e *Env) SetUnschedulable(unschedulable bool) { e.unschedulable.Store(unschedulable) }

// simulateMachines makes one pass over the machines, their instances and their pods. Errors
// are left for the next pass: they come from racing with the reconcilers, or from the test ending.
func (e *Env) simulateMachines(ctx context.Context) {
	machines := &kubevirt.VirtualMachineList{}
	_ = e.Client.List(ctx, machines)
	for i := range machines.Items {
		machine := &machines.Items[i]
		if machine.DeletionTimestamp.IsZero() && machine.Spec.Template != nil {
			e.simulateMachine(ctx, machine)
		}
	}
	e.collectOrphans(ctx)
}

func (e *Env) setMachineStatus(ctx context.Context, machine *kubevirt.VirtualMachine, status kubevirt.VirtualMachineStatus) {
	if machine.Status != status {
		machine.Status = status
		_ = e.Client.Status().Update(ctx, machine)
	}
}

func (e *Env) simulateMachine(ctx context.Context, machine *kubevirt.VirtualMachine) {
	instance := &kubevirt.VirtualMachineInstance{}
	err := e.Client.Get(ctx, client.ObjectKeyFromObject(machine), instance)
	exists := err == nil
	if err != nil && !apierrors.IsNotFound(err) {
		return
	}
	if machine.Spec.RunStrategy != kubevirt.RunStrategyAlways {
		if exists {
			_ = e.Client.Delete(ctx, instance)
		}
		e.setMachineStatus(ctx, machine, kubevirt.VirtualMachineStatus{PrintableStatus: kubevirt.StatusStopped})
		return
	}
	template := machine.Spec.Template
	if !exists {
		if e.unschedulable.Load() {
			e.setMachineStatus(ctx, machine, kubevirt.VirtualMachineStatus{PrintableStatus: "ErrorUnschedulable"})
			return
		}
		instance = &kubevirt.VirtualMachineInstance{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: machine.Namespace, Name: machine.Name,
				Labels: template.ObjectMeta.Labels, Annotations: template.ObjectMeta.Annotations,
			},
			Spec: *template.Spec.DeepCopy(),
		}
		if controllerutil.SetControllerReference(machine, instance, e.Scheme) != nil || e.Client.Create(ctx, instance) != nil {
			return
		}
	}
	if !e.ensureLauncher(ctx, instance) {
		return
	}
	// A machine follows the volumes of its template while it runs: that is how a volume is
	// plugged and unplugged.
	wanted := kubevirt.VirtualMachineInstanceStatus{Phase: kubevirt.PhaseRunning}
	for _, volume := range template.Spec.Volumes {
		if claim := volume.PersistentVolumeClaim; claim != nil {
			status := kubevirt.VolumeStatus{Name: volume.Name, Target: "vd-" + volume.Name}
			if claim.Hotpluggable {
				status.Phase, status.HotplugVolume = kubevirt.VolumeReady, &kubevirt.HotplugVolumeStatus{AttachPodName: "hp-volume-" + volume.Name}
			}
			wanted.VolumeStatus = append(wanted.VolumeStatus, status)
		}
	}
	if !slices.EqualFunc(instance.Spec.Volumes, template.Spec.Volumes, sameVolume) || !sameStatus(instance.Status, wanted) {
		instance.Spec.Volumes, instance.Spec.Domain.Devices.Disks = template.Spec.Volumes, template.Spec.Domain.Devices.Disks
		instance.Status = wanted
		if e.Client.Update(ctx, instance) != nil {
			return
		}
	}
	e.setMachineStatus(ctx, machine, kubevirt.VirtualMachineStatus{PrintableStatus: "Running"})
}

func sameVolume(a, b kubevirt.Volume) bool {
	return a.Name == b.Name && (a.PersistentVolumeClaim == nil) == (b.PersistentVolumeClaim == nil) &&
		(a.PersistentVolumeClaim == nil || *a.PersistentVolumeClaim == *b.PersistentVolumeClaim)
}

func sameStatus(a, b kubevirt.VirtualMachineInstanceStatus) bool {
	return a.Phase == b.Phase && slices.EqualFunc(a.VolumeStatus, b.VolumeStatus, func(x, y kubevirt.VolumeStatus) bool {
		return x.Name == y.Name && x.Phase == y.Phase && (x.HotplugVolume == nil) == (y.HotplugVolume == nil)
	})
}

// ensureLauncher gives a running instance its pod, and reports whether the pod runs.
func (e *Env) ensureLauncher(ctx context.Context, instance *kubevirt.VirtualMachineInstance) bool {
	pods := &corev1.PodList{}
	selector := client.MatchingLabels{launcherLabel: string(instance.UID)}
	if e.Client.List(ctx, pods, client.InNamespace(instance.Namespace), selector) != nil {
		return false
	}
	if len(pods.Items) > 0 {
		return pods.Items[0].Status.Phase == corev1.PodRunning
	}
	labels := map[string]string{launcherLabel: string(instance.UID), kubevirt.LauncherLabel: kubevirt.LauncherValue}
	for key, value := range instance.Labels {
		labels[key] = value
	}
	annotations := map[string]string{}
	for key, value := range instance.Annotations {
		annotations[key] = value
	}
	for _, network := range instance.Spec.Networks {
		if network.Multus == nil {
			continue
		}
		_, attachment, _ := strings.Cut(network.Multus.NetworkName, "/")
		provider := kubeovn.Provider(attachment, instance.Namespace)
		key := kubeovn.IPAddressAnnotation(provider)
		if annotations[key] == "" {
			address, found := e.freeAddress(ctx, provider, key)
			if !found {
				return false
			}
			annotations[key] = address
		}
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: instance.Namespace, GenerateName: "virt-launcher-" + instance.Name + "-", Labels: labels, Annotations: annotations,
		},
		Spec: corev1.PodSpec{Containers: []corev1.Container{
			{Name: "compute", Image: "simulated.test/virt-launcher"},
			{Name: kubevirt.ConsoleLogContainer, Image: "simulated.test/virt-launcher"},
		}},
	}
	if controllerutil.SetControllerReference(instance, pod, e.Scheme) != nil || e.Client.Create(ctx, pod) != nil {
		return false
	}
	pod.Status.Phase = corev1.PodRunning
	return e.Client.Status().Update(ctx, pod) == nil
}

// freeAddress picks, in the subnet of a provider, the first address no pod holds and the
// subnet does not exclude.
func (e *Env) freeAddress(ctx context.Context, provider, annotation string) (string, bool) {
	subnets := &kubeovn.SubnetList{}
	if e.Client.List(ctx, subnets) != nil {
		return "", false
	}
	index := slices.IndexFunc(subnets.Items, func(subnet kubeovn.Subnet) bool { return subnet.Spec.Provider == provider })
	if index < 0 {
		return "", false
	}
	subnet := subnets.Items[index]
	block, err := netip.ParsePrefix(subnet.Spec.CIDRBlock)
	pods := &corev1.PodList{}
	if err != nil || e.Client.List(ctx, pods) != nil {
		return "", false
	}
	taken := slices.Clone(subnet.Spec.ExcludeIPs)
	for _, pod := range pods.Items {
		taken = append(taken, pod.Annotations[annotation])
	}
	candidate := block.Addr()
	for range firstWorkloadOffset {
		candidate = candidate.Next()
	}
	for ; block.Contains(candidate); candidate = candidate.Next() {
		if !slices.Contains(taken, candidate.String()) {
			return candidate.String(), true
		}
	}
	return "", false
}

// collectOrphans removes the instances whose machine is gone or no longer theirs and the
// launcher pods whose instance is gone, as the garbage collector of a cluster and KubeVirt do.
func (e *Env) collectOrphans(ctx context.Context) {
	instances := &kubevirt.VirtualMachineInstanceList{}
	_ = e.Client.List(ctx, instances)
	live := map[string]bool{}
	for i := range instances.Items {
		instance := &instances.Items[i]
		owner := metav1.GetControllerOf(instance)
		if owner == nil {
			live[string(instance.UID)] = true
			continue
		}
		machine := &kubevirt.VirtualMachine{}
		err := e.Client.Get(ctx, client.ObjectKey{Namespace: instance.Namespace, Name: owner.Name}, machine)
		if apierrors.IsNotFound(err) || err == nil && machine.UID != owner.UID {
			_ = e.Client.Delete(ctx, instance)
			continue
		}
		live[string(instance.UID)] = true
	}
	pods := &corev1.PodList{}
	_ = e.Client.List(ctx, pods, client.HasLabels{launcherLabel})
	for i := range pods.Items {
		if pod := &pods.Items[i]; !live[pod.Labels[launcherLabel]] {
			_ = e.Client.Delete(ctx, pod, client.GracePeriodSeconds(0))
		}
	}
}
