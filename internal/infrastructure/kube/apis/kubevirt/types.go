// Package kubevirt mirrors the VirtualMachine and VirtualMachineInstance kinds of KubeVirt,
// which run the instances of the platform, with only the fields it uses. The CRDs themselves
// belong to KubeVirt.
// +kubebuilder:object:generate=true
package kubevirt

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion identifies the virtual machine API.
	GroupVersion = schema.GroupVersion{Group: "kubevirt.io", Version: "v1"}

	schemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme registers the mirrored kinds in a scheme.
	AddToScheme = schemeBuilder.AddToScheme
)

func addKnownTypes(scheme *runtime.Scheme) error {
	scheme.AddKnownTypes(GroupVersion,
		&VirtualMachine{}, &VirtualMachineList{}, &VirtualMachineInstance{}, &VirtualMachineInstanceList{})
	metav1.AddToGroupVersion(scheme, GroupVersion)
	return nil
}

const (
	// RunStrategyAlways keeps a machine running, and RunStrategyHalted keeps it off.
	RunStrategyAlways = "Always"
	RunStrategyHalted = "Halted"

	// BusVirtio is the bus of a boot disk, and BusSCSI the one a disk can be plugged on and
	// unplugged from while the machine runs.
	BusVirtio = "virtio"
	BusSCSI   = "scsi"

	// PhaseRunning is the phase of an instance whose guest runs.
	PhaseRunning = "Running"
	// VolumeReady is the phase of a hot-plugged volume the guest can use.
	VolumeReady = "Ready"

	// StatusStopped is the printable status of a machine that is off.
	StatusStopped = "Stopped"

	// UserDataKey is the key of the Secret a cloud-init disk reads its user data from.
	UserDataKey = "userdata"
	// ConsoleLogContainer is the container of a launcher pod whose log is what the guest writes
	// to its serial console.
	ConsoleLogContainer = "guest-console-log"
)

// FailureStatuses are the printable statuses of a machine KubeVirt cannot start.
var FailureStatuses = []string{
	"ErrorUnschedulable", "ErrorPvcNotFound", "ErrorDataVolumeNotFound", "DataVolumeError",
	"CrashLoopBackOff", "ErrImagePull", "ImagePullBackOff",
}

// CPU is the processor topology of a guest.
type CPU struct {
	Cores uint32 `json:"cores,omitempty"`
}

// Memory is the memory of a guest.
type Memory struct {
	// +optional
	Guest *resource.Quantity `json:"guest,omitempty"`
}

// Resources is what the pod running a guest asks of its node.
type Resources struct {
	// +optional
	Requests corev1.ResourceList `json:"requests,omitempty"`
}

// DiskTarget presents a volume to the guest as a disk on a bus.
type DiskTarget struct {
	Bus string `json:"bus,omitempty"`
}

// Disk is a disk of the guest, backed by the volume of the same name.
type Disk struct {
	Name string `json:"name"`
	// +optional
	Disk *DiskTarget `json:"disk,omitempty"`
	// Serial is the serial number the guest reads on the disk.
	// +optional
	Serial string `json:"serial,omitempty"`
	// +optional
	BootOrder *uint `json:"bootOrder,omitempty"`
}

// InterfaceBridge binds a guest interface to its network by a bridge: the guest holds the
// address of the pod interface.
type InterfaceBridge struct{}

// Interface is a network interface of the guest, on the network of the same name.
type Interface struct {
	Name string `json:"name"`
	// +optional
	Bridge *InterfaceBridge `json:"bridge,omitempty"`
}

// Rng gives the guest a source of random numbers.
type Rng struct{}

// Devices are the devices of a guest.
type Devices struct {
	// +optional
	Disks []Disk `json:"disks,omitempty"`
	// +optional
	Interfaces []Interface `json:"interfaces,omitempty"`
	// +optional
	Rng *Rng `json:"rng,omitempty"`
	// LogSerialConsole copies the serial console of the guest to the log of the
	// ConsoleLogContainer of its pod.
	// +optional
	LogSerialConsole *bool `json:"logSerialConsole,omitempty"`
}

// Domain is the virtual hardware of a guest.
type Domain struct {
	// +optional
	CPU *CPU `json:"cpu,omitempty"`
	// +optional
	Memory *Memory `json:"memory,omitempty"`
	// +optional
	Resources Resources `json:"resources,omitempty"`
	Devices   Devices   `json:"devices"`
}

// MultusNetwork names a NetworkAttachmentDefinition, as "<namespace>/<name>".
type MultusNetwork struct {
	NetworkName string `json:"networkName"`
}

// Network is a network the pod of a guest is attached to.
type Network struct {
	Name string `json:"name"`
	// +optional
	Multus *MultusNetwork `json:"multus,omitempty"`
}

// ClaimSource backs a volume with a claim of the namespace of the machine.
type ClaimSource struct {
	ClaimName string `json:"claimName"`
	// Hotpluggable lets the volume be added to and removed from a running machine.
	// +optional
	Hotpluggable bool `json:"hotpluggable,omitempty"`
}

// CloudInitNoCloud is a disk cloud-init reads its configuration from at boot.
type CloudInitNoCloud struct {
	// UserDataSecretRef names the Secret holding the user data under UserDataKey.
	// +optional
	UserDataSecretRef *corev1.LocalObjectReference `json:"secretRef,omitempty"`
}

// Volume is a source of data for a disk of the guest.
type Volume struct {
	Name string `json:"name"`
	// +optional
	PersistentVolumeClaim *ClaimSource `json:"persistentVolumeClaim,omitempty"`
	// +optional
	CloudInitNoCloud *CloudInitNoCloud `json:"cloudInitNoCloud,omitempty"`
}

// InstanceSpec describes a guest and what it is connected to.
type InstanceSpec struct {
	Domain Domain `json:"domain"`
	// +optional
	Networks []Network `json:"networks,omitempty"`
	// +optional
	Volumes []Volume `json:"volumes,omitempty"`
	// DNSPolicy and DNSConfig set the resolvers of the pod, which are also those KubeVirt
	// hands to the guest.
	// +optional
	DNSPolicy corev1.DNSPolicy `json:"dnsPolicy,omitempty"`
	// +optional
	DNSConfig *corev1.PodDNSConfig `json:"dnsConfig,omitempty"`
	// +optional
	TerminationGracePeriodSeconds *int64 `json:"terminationGracePeriodSeconds,omitempty"`
}

// TemplateMeta holds the labels and annotations given to the instance of a machine and to the
// pod that runs it.
type TemplateMeta struct {
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
}

// Template is what the instances of a machine are made from.
type Template struct {
	// +optional
	ObjectMeta TemplateMeta `json:"metadata,omitempty"`
	Spec       InstanceSpec `json:"spec"`
}

// VirtualMachineSpec is the desired state of a machine.
type VirtualMachineSpec struct {
	// RunStrategy is RunStrategyAlways or RunStrategyHalted.
	// +optional
	RunStrategy string    `json:"runStrategy,omitempty"`
	Template    *Template `json:"template"`
}

// VirtualMachineStatus is the observed state of a machine.
type VirtualMachineStatus struct {
	// PrintableStatus summarises the state of the machine: Stopped, Provisioning, Starting,
	// Running, Stopping, or one of FailureStatuses.
	// +optional
	PrintableStatus string `json:"printableStatus,omitempty"`
}

// VirtualMachine is a machine that keeps its definition while it is off.
// +kubebuilder:object:root=true
type VirtualMachine struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   VirtualMachineSpec   `json:"spec"`
	Status VirtualMachineStatus `json:"status,omitempty"`
}

// VirtualMachineList is a list of machines.
// +kubebuilder:object:root=true
type VirtualMachineList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []VirtualMachine `json:"items"`
}

// HotplugVolumeStatus marks a volume as plugged while the machine ran.
type HotplugVolumeStatus struct {
	// +optional
	AttachPodName string `json:"attachPodName,omitempty"`
}

// VolumeStatus is the state of a volume of a running instance.
type VolumeStatus struct {
	Name   string `json:"name"`
	Target string `json:"target"`
	// Phase is VolumeReady once a hot-plugged volume is usable by the guest.
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	HotplugVolume *HotplugVolumeStatus `json:"hotplugVolume,omitempty"`
}

// VirtualMachineInstanceStatus is the observed state of a running instance.
type VirtualMachineInstanceStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	VolumeStatus []VolumeStatus `json:"volumeStatus,omitempty"`
}

// VirtualMachineInstance is one run of a machine: it exists while the guest does.
// +kubebuilder:object:root=true
type VirtualMachineInstance struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   InstanceSpec                 `json:"spec"`
	Status VirtualMachineInstanceStatus `json:"status,omitempty"`
}

// VirtualMachineInstanceList is a list of instances.
// +kubebuilder:object:root=true
type VirtualMachineInstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []VirtualMachineInstance `json:"items"`
}

const (
	// LauncherLabel and LauncherValue mark the pod that runs a guest, among the pods KubeVirt
	// makes for an instance.
	LauncherLabel = "kubevirt.io"
	LauncherValue = "virt-launcher"
)
