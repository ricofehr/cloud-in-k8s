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
	// NATSubnetwork names the subnetwork hosting the NAT gateway.
	// +optional
	NATSubnetwork string `json:"natSubnetwork,omitempty"`
	// NATGatewayAddress is the address of the NAT gateway inside that subnetwork, which the
	// default route of the network points at.
	// +optional
	NATGatewayAddress string `json:"natGatewayAddress,omitempty"`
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

// The reconcilers reach the status every Compute resource shares through StatusRef.

func (n *ComputeNetwork) StatusRef() *ComputeStatus    { return &n.Status.ComputeStatus }
func (s *ComputeSubnetwork) StatusRef() *ComputeStatus { return &s.Status.ComputeStatus }
func (f *ComputeFirewall) StatusRef() *ComputeStatus   { return &f.Status }
func (r *ComputeRouter) StatusRef() *ComputeStatus     { return &r.Status.ComputeStatus }
func (d *ComputeDisk) StatusRef() *ComputeStatus       { return &d.Status.ComputeStatus }
