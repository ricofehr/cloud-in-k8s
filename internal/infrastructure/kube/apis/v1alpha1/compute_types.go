package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// ReasonBackendConflict marks a resource whose backend object name is taken by an object
	// the platform did not create for it.
	ReasonBackendConflict = "BackendConflict"
	// ReasonBackendFailed marks a resource the network backend refused or could not serve.
	ReasonBackendFailed = "BackendFailed"
	// ReasonProvisioning marks a resource the backend is still working on.
	ReasonProvisioning = "Provisioning"
	// ReasonProvisioned marks a resource whose observed generation is in force.
	ReasonProvisioned = "Provisioned"
)

// ComputeStatus is the observed state shared by the Compute resources.
type ComputeStatus struct {
	// ObservedGeneration is the newest generation the controller has acted on.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// ComputeNetworkSpec is the desired state of a VPC network. The network name is the object name.
type ComputeNetworkSpec struct {
	// ID is the numeric id of the resource, as a decimal string.
	// +kubebuilder:validation:Pattern=`^[0-9]{1,20}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="id is immutable"
	ID string `json:"id"`
	// +kubebuilder:validation:MaxLength=2048
	// +optional
	Description string `json:"description,omitempty"`
	// +optional
	AutoCreateSubnetworks bool   `json:"autoCreateSubnetworks,omitempty"`
	RoutingMode           string `json:"routingMode"`
	MTU                   int32  `json:"mtu"`
}

// ComputeNetworkStatus is the observed state of a VPC network.
type ComputeNetworkStatus struct {
	ComputeStatus `json:",inline"`
	// SecurityGroup names the backend security group every port of the network joins.
	// +optional
	SecurityGroup string `json:"securityGroup,omitempty"`
	// TagSecurityGroups names, per network tag used by a firewall rule, the backend security
	// group the ports of instances carrying that tag join as well.
	// +optional
	TagSecurityGroups map[string]string `json:"tagSecurityGroups,omitempty"`
	// Gateway names the backend NAT gateway the network's Cloud NAT and external addresses go
	// through, while the network needs one.
	// +optional
	Gateway string `json:"gateway,omitempty"`
	// GatewaySubnetwork names the ComputeSubnetwork object ("<region>.<name>") hosting the
	// gateway, and GatewayAddress the address of the gateway in it, which the default route of
	// the network points at.
	// +optional
	GatewaySubnetwork string `json:"gatewaySubnetwork,omitempty"`
	// +optional
	GatewayAddress string `json:"gatewayAddress,omitempty"`
	// GatewayReady tells that the gateway serves traffic.
	// +optional
	GatewayReady bool `json:"gatewayReady,omitempty"`
}

// ComputeNetwork is a Compute Engine VPC network.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Auto",type=boolean,JSONPath=`.spec.autoCreateSubnetworks`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type ComputeNetwork struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ComputeNetworkSpec   `json:"spec"`
	Status ComputeNetworkStatus `json:"status,omitempty"`
}

// ComputeNetworkList is a list of networks.
// +kubebuilder:object:root=true
type ComputeNetworkList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ComputeNetwork `json:"items"`
}

// ComputeSubnetworkSpec is the desired state of a subnetwork. The object name is
// "<region>.<name>".
// +kubebuilder:validation:XValidation:rule="self.network == oldSelf.network && self.ipCidrRange == oldSelf.ipCidrRange && self.region == oldSelf.region && self.name == oldSelf.name",message="a subnetwork cannot change network, region, name or range"
type ComputeSubnetworkSpec struct {
	// +kubebuilder:validation:Pattern=`^[0-9]{1,20}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="id is immutable"
	ID     string `json:"id"`
	Name   string `json:"name"`
	Region string `json:"region"`
	// Network is the name of the network the subnetwork belongs to.
	Network     string `json:"network"`
	IPCIDRRange string `json:"ipCidrRange"`
	// +kubebuilder:validation:MaxLength=2048
	// +optional
	Description string `json:"description,omitempty"`
	// Automatic marks a subnetwork an auto mode network created for itself.
	// +optional
	Automatic bool `json:"automatic,omitempty"`
}

// ComputeSubnetworkStatus is the observed state of a subnetwork.
type ComputeSubnetworkStatus struct {
	ComputeStatus `json:",inline"`
	// Attachment names the NetworkAttachmentDefinition, in this namespace, through which a pod
	// gets an interface on the subnetwork.
	// +optional
	Attachment string `json:"attachment,omitempty"`
	// AddressesInUse counts the addresses workloads hold in the range.
	// +optional
	AddressesInUse int32 `json:"addressesInUse,omitempty"`
}

// ComputeSubnetwork is a Compute Engine subnetwork.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Network",type=string,JSONPath=`.spec.network`
// +kubebuilder:printcolumn:name="Range",type=string,JSONPath=`.spec.ipCidrRange`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type ComputeSubnetwork struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ComputeSubnetworkSpec   `json:"spec"`
	Status ComputeSubnetworkStatus `json:"status,omitempty"`
}

// ComputeSubnetworkList is a list of subnetworks.
// +kubebuilder:object:root=true
type ComputeSubnetworkList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ComputeSubnetwork `json:"items"`
}

// FirewallProtocolPorts is one protocol of a firewall rule and its ports.
type FirewallProtocolPorts struct {
	Protocol string `json:"protocol"`
	// +optional
	// +kubebuilder:validation:MaxItems=32
	// +listType=atomic
	Ports []string `json:"ports,omitempty"`
}

// ComputeFirewallSpec is the desired state of a firewall rule. The rule name is the object name.
// +kubebuilder:validation:XValidation:rule="self.network == oldSelf.network",message="a firewall rule cannot change network"
type ComputeFirewallSpec struct {
	// +kubebuilder:validation:Pattern=`^[0-9]{1,20}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="id is immutable"
	ID      string `json:"id"`
	Network string `json:"network"`
	// +kubebuilder:validation:MaxLength=2048
	// +optional
	Description string `json:"description,omitempty"`
	// +kubebuilder:validation:Enum=INGRESS;EGRESS
	Direction string `json:"direction"`
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=65535
	Priority int32 `json:"priority"`
	// +optional
	// +kubebuilder:validation:MaxItems=32
	// +listType=atomic
	Allowed []FirewallProtocolPorts `json:"allowed,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxItems=32
	// +listType=atomic
	Denied []FirewallProtocolPorts `json:"denied,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxItems=256
	// +listType=atomic
	SourceRanges []string `json:"sourceRanges,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxItems=256
	// +listType=atomic
	DestinationRanges []string `json:"destinationRanges,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxItems=30
	// +listType=atomic
	SourceTags []string `json:"sourceTags,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxItems=70
	// +listType=atomic
	TargetTags []string `json:"targetTags,omitempty"`
	// +optional
	Disabled bool `json:"disabled,omitempty"`
}

// ComputeFirewall is a Compute Engine firewall rule.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Network",type=string,JSONPath=`.spec.network`
// +kubebuilder:printcolumn:name="Direction",type=string,JSONPath=`.spec.direction`
// +kubebuilder:printcolumn:name="Priority",type=integer,JSONPath=`.spec.priority`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type ComputeFirewall struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ComputeFirewallSpec `json:"spec"`
	Status ComputeStatus       `json:"status,omitempty"`
}

// ComputeFirewallList is a list of firewall rules.
// +kubebuilder:object:root=true
type ComputeFirewallList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ComputeFirewall `json:"items"`
}

// RouterNAT is a Cloud NAT configuration of a router.
type RouterNAT struct {
	Name string `json:"name"`
	// AllSubnetworks covers every subnetwork of the router's network in its region.
	// +optional
	AllSubnetworks bool `json:"allSubnetworks,omitempty"`
	// Subnetworks names the covered subnetworks otherwise.
	// +optional
	// +kubebuilder:validation:MaxItems=100
	// +listType=atomic
	Subnetworks []string `json:"subnetworks,omitempty"`
	// PrimaryRangeOnly names, among Subnetworks, those listed with their primary range.
	// +optional
	// +kubebuilder:validation:MaxItems=100
	// +listType=atomic
	PrimaryRangeOnly []string `json:"primaryRangeOnly,omitempty"`
	// Settings holds, as a JSON object, the options stored and returned without being enforced.
	// +kubebuilder:validation:MaxLength=16384
	// +optional
	Settings string `json:"settings,omitempty"`
}

// ComputeRouterSpec is the desired state of a router. The object name is "<region>.<name>".
// +kubebuilder:validation:XValidation:rule="self.network == oldSelf.network && self.region == oldSelf.region && self.name == oldSelf.name",message="a router cannot change network, region or name"
type ComputeRouterSpec struct {
	// +kubebuilder:validation:Pattern=`^[0-9]{1,20}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="id is immutable"
	ID      string `json:"id"`
	Name    string `json:"name"`
	Region  string `json:"region"`
	Network string `json:"network"`
	// +kubebuilder:validation:MaxLength=2048
	// +optional
	Description string `json:"description,omitempty"`
	// BGP holds, as a JSON object, the BGP settings stored and returned without being acted on.
	// +kubebuilder:validation:MaxLength=16384
	// +optional
	BGP string `json:"bgp,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxItems=1
	// +listType=atomic
	NATs []RouterNAT `json:"nats,omitempty"`
}

// ComputeRouterStatus is the observed state of a router.
type ComputeRouterStatus struct {
	ComputeStatus `json:",inline"`
	// NATAddress is the address the connections of the router's NAT leave from.
	// +optional
	NATAddress string `json:"natAddress,omitempty"`
}

// ComputeRouter is a Compute Engine Cloud Router.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Network",type=string,JSONPath=`.spec.network`
// +kubebuilder:printcolumn:name="NAT address",type=string,JSONPath=`.status.natAddress`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type ComputeRouter struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ComputeRouterSpec   `json:"spec"`
	Status ComputeRouterStatus `json:"status,omitempty"`
}

// ComputeRouterList is a list of routers.
// +kubebuilder:object:root=true
type ComputeRouterList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ComputeRouter `json:"items"`
}

// DiskSourceImage names the catalogue image a disk was created from.
type DiskSourceImage struct {
	// Project is the image project that holds the image.
	Project string `json:"project"`
	Name    string `json:"name"`
	// ID is the numeric id the image had when the disk was created, as a decimal string.
	// +kubebuilder:validation:Pattern=`^[0-9]{1,20}$`
	ID string `json:"id"`
}

// ComputeDiskSpec is the desired state of a disk. The object is named <zone>.<name>.
type ComputeDiskSpec struct {
	// ID is the numeric id of the resource, as a decimal string.
	// +kubebuilder:validation:Pattern=`^[0-9]{1,20}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="id is immutable"
	ID string `json:"id"`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="name is immutable"
	Name string `json:"name"`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="zone is immutable"
	Zone string `json:"zone"`
	// +kubebuilder:validation:MaxLength=2048
	// +optional
	Description string `json:"description,omitempty"`
	// SizeGB is the size of the disk; it only ever grows.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:XValidation:rule="self >= oldSelf",message="a disk cannot shrink"
	SizeGB int64 `json:"sizeGb"`
	// Type names the disk type, which the installation maps to a storage class.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="type is immutable"
	Type string `json:"type"`
	// SourceImage is the image the disk holds the content of; absent for a blank disk.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="sourceImage is immutable"
	// +optional
	SourceImage *DiskSourceImage `json:"sourceImage,omitempty"`
	// +kubebuilder:validation:MaxProperties=64
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
}

// ComputeDiskStatus is the observed state of a disk.
type ComputeDiskStatus struct {
	ComputeStatus `json:",inline"`
	// Volume names the claim, in this namespace, that holds the content of the disk, once it
	// has been provisioned.
	// +optional
	Volume string `json:"volume,omitempty"`
	// Users names the instances the disk is attached to.
	// +optional
	// +listType=set
	Users []string `json:"users,omitempty"`
}

// ComputeDisk is a Compute Engine persistent disk.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Size",type=integer,JSONPath=`.spec.sizeGb`
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="Volume",type=string,JSONPath=`.status.volume`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type ComputeDisk struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ComputeDiskSpec   `json:"spec"`
	Status ComputeDiskStatus `json:"status,omitempty"`
}

// ComputeDiskList is a list of disks.
// +kubebuilder:object:root=true
type ComputeDiskList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ComputeDisk `json:"items"`
}

// InstanceDisk is a disk of an instance.
type InstanceDisk struct {
	// Disk is the name of a ComputeDisk of the zone of the instance.
	Disk string `json:"disk"`
	// DeviceName is the name the instance knows the disk by.
	DeviceName string `json:"deviceName"`
	// +optional
	Boot bool `json:"boot,omitempty"`
	// AutoDelete deletes the disk with the instance.
	// +optional
	AutoDelete bool `json:"autoDelete,omitempty"`
}

// InstanceAccessConfig asks for an external address.
type InstanceAccessConfig struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// +optional
	NetworkTier string `json:"networkTier,omitempty"`
	// NatIP is the IP of the static address the instance uses; empty for an ephemeral address.
	// +optional
	NatIP string `json:"natIP,omitempty"`
}

// InstanceNetworkInterface is the interface of an instance.
type InstanceNetworkInterface struct {
	// Network and Subnetwork are names; the subnetwork is one of the region of the zone.
	Network    string `json:"network"`
	Subnetwork string `json:"subnetwork"`
	// NetworkIP is the internal address the caller chose; empty when the platform chooses.
	// +optional
	NetworkIP string `json:"networkIP,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxItems=1
	// +listType=atomic
	AccessConfigs []InstanceAccessConfig `json:"accessConfigs,omitempty"`
}

// InstanceMetadataItem is one key of the metadata of an instance.
type InstanceMetadataItem struct {
	Key string `json:"key"`
	// +optional
	Value string `json:"value,omitempty"`
}

// ComputeInstanceSpec is the desired state of an instance. The object is named <zone>.<name>.
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.resetCount) || has(self.resetCount) && self.resetCount >= oldSelf.resetCount",message="resetCount cannot decrease"
type ComputeInstanceSpec struct {
	// ID is the numeric id of the resource, as a decimal string.
	// +kubebuilder:validation:Pattern=`^[0-9]{1,20}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="id is immutable"
	ID string `json:"id"`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="name is immutable"
	Name string `json:"name"`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="zone is immutable"
	Zone string `json:"zone"`
	// +kubebuilder:validation:MaxLength=2048
	// +optional
	Description string `json:"description,omitempty"`
	// MachineType names the machine type, which the installation sizes.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="machineType is immutable"
	MachineType string `json:"machineType"`
	// Disks lists the disks of the instance, the boot disk first.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	// +listType=atomic
	Disks []InstanceDisk `json:"disks"`
	// +kubebuilder:validation:XValidation:rule="self.network == oldSelf.network && self.subnetwork == oldSelf.subnetwork && (!has(oldSelf.networkIP) || has(self.networkIP) && self.networkIP == oldSelf.networkIP)",message="an instance cannot change network, subnetwork or address"
	NetworkInterface InstanceNetworkInterface `json:"networkInterface"`
	// Tags are the network tags that bind firewall rules to the instance.
	// +optional
	// +kubebuilder:validation:MaxItems=64
	// +listType=atomic
	Tags []string `json:"tags,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxItems=512
	// +listType=atomic
	Metadata []InstanceMetadataItem `json:"metadata,omitempty"`
	// +kubebuilder:validation:MaxProperties=64
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
	// ServiceAccounts and Scheduling hold the JSON the API received; they are returned as they
	// are and never interpreted.
	// +optional
	ServiceAccounts string `json:"serviceAccounts,omitempty"`
	// +optional
	Scheduling string `json:"scheduling,omitempty"`
	// Running is the power state asked for.
	// +optional
	Running bool `json:"running,omitempty"`
	// ResetCount counts the resets asked for; it only ever grows.
	// +optional
	ResetCount int64 `json:"resetCount,omitempty"`
}

// ComputeInstanceStatus is the observed state of an instance.
type ComputeInstanceStatus struct {
	ComputeStatus `json:",inline"`
	// Phase is where the virtual machine was seen last: PROVISIONING, STAGING, RUNNING,
	// STOPPING or TERMINATED.
	// +optional
	Phase string `json:"phase,omitempty"`
	// NetworkIP is the internal address of the instance, kept for its whole life.
	// +optional
	NetworkIP string `json:"networkIP,omitempty"`
	// ObservedResetCount is the last reset that was carried out.
	// +optional
	ObservedResetCount int64 `json:"observedResetCount,omitempty"`
	// Pod names the pod, in this namespace, that runs the guest of the instance, whose log holds
	// what the guest writes to its serial port; empty while the instance is off.
	// +optional
	Pod string `json:"pod,omitempty"`
	// ExternalIP is the external address the instance holds, empty while it holds none.
	// +optional
	ExternalIP string `json:"externalIP,omitempty"`
}

// ComputeInstance is a Compute Engine instance.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Machine type",type=string,JSONPath=`.spec.machineType`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Address",type=string,JSONPath=`.status.networkIP`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type ComputeInstance struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ComputeInstanceSpec   `json:"spec"`
	Status ComputeInstanceStatus `json:"status,omitempty"`
}

// ComputeInstanceList is a list of instances.
// +kubebuilder:object:root=true
type ComputeInstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ComputeInstance `json:"items"`
}

// ComputeAddressSpec is the desired state of a static external address. The object is named
// <region>.<name>.
type ComputeAddressSpec struct {
	// ID is the numeric id of the resource, as a decimal string.
	// +kubebuilder:validation:Pattern=`^[0-9]{1,20}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="id is immutable"
	ID string `json:"id"`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="name is immutable"
	Name string `json:"name"`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="region is immutable"
	Region string `json:"region"`
	// +kubebuilder:validation:MaxLength=2048
	// +optional
	Description string `json:"description,omitempty"`
	// NetworkTier is stored and returned; the platform does not act on it.
	// +optional
	NetworkTier string `json:"networkTier,omitempty"`
	// +kubebuilder:validation:MaxProperties=64
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
}

// ComputeAddressStatus is the observed state of a static external address.
type ComputeAddressStatus struct {
	ComputeStatus `json:",inline"`
	// Address is the IP held, kept for the whole life of the address once set.
	// +optional
	// +kubebuilder:validation:XValidation:rule="oldSelf == '' || self == oldSelf",message="an address keeps its IP"
	Address string `json:"address,omitempty"`
	// Users names the instance, in this namespace, that uses the address: the first to claim it.
	// +optional
	// +kubebuilder:validation:MaxItems=1
	// +listType=set
	Users []string `json:"users,omitempty"`
	// EIP names the backend external address of the gateway the IP sits on while in use.
	// +optional
	EIP string `json:"eip,omitempty"`
}

// ComputeAddress is a Compute Engine static external address.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Address",type=string,JSONPath=`.status.address`
// +kubebuilder:printcolumn:name="Users",type=string,JSONPath=`.status.users`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type ComputeAddress struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ComputeAddressSpec   `json:"spec"`
	Status ComputeAddressStatus `json:"status,omitempty"`
}

// ComputeAddressList is a list of addresses.
// +kubebuilder:object:root=true
type ComputeAddressList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ComputeAddress `json:"items"`
}

// The reconcilers reach the status every Compute resource shares through StatusRef.

func (n *ComputeNetwork) StatusRef() *ComputeStatus    { return &n.Status.ComputeStatus }
func (s *ComputeSubnetwork) StatusRef() *ComputeStatus { return &s.Status.ComputeStatus }
func (f *ComputeFirewall) StatusRef() *ComputeStatus   { return &f.Status }
func (r *ComputeRouter) StatusRef() *ComputeStatus     { return &r.Status.ComputeStatus }
func (d *ComputeDisk) StatusRef() *ComputeStatus       { return &d.Status.ComputeStatus }
func (i *ComputeInstance) StatusRef() *ComputeStatus   { return &i.Status.ComputeStatus }
func (a *ComputeAddress) StatusRef() *ComputeStatus    { return &a.Status.ComputeStatus }
