package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ComputeGlobalAddressSpec is the desired state of an internal range reserved for VPC peering.
// The object is named after the address.
// +kubebuilder:validation:XValidation:rule="self.network == oldSelf.network && self.prefixLength == oldSelf.prefixLength && (!has(oldSelf.address) || has(self.address) && self.address == oldSelf.address)",message="a global address cannot change network, prefix length or address"
type ComputeGlobalAddressSpec struct {
	// ID is the numeric id of the resource, as a decimal string.
	// +kubebuilder:validation:Pattern=`^[0-9]{1,20}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="id is immutable"
	ID string `json:"id"`
	// +kubebuilder:validation:MaxLength=2048
	// +optional
	Description string `json:"description,omitempty"`
	// Network is the name of the network the range belongs to.
	Network string `json:"network"`
	// +kubebuilder:validation:Minimum=8
	// +kubebuilder:validation:Maximum=24
	PrefixLength int32 `json:"prefixLength"`
	// Address is the first address of the block the caller asked for; empty when the platform
	// picks one.
	// +optional
	Address string `json:"address,omitempty"`
	// +kubebuilder:validation:MaxProperties=64
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
}

// ComputeGlobalAddressStatus is the observed state of a global address.
type ComputeGlobalAddressStatus struct {
	ComputeStatus `json:",inline"`
	// Address is the first address of the block held, kept once set.
	// +optional
	// +kubebuilder:validation:XValidation:rule="oldSelf == '' || self == oldSelf",message="a global address keeps its block"
	Address string `json:"address,omitempty"`
}

// ComputeGlobalAddress is a Compute Engine global internal address with purpose VPC_PEERING.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Network",type=string,JSONPath=`.spec.network`
// +kubebuilder:printcolumn:name="Address",type=string,JSONPath=`.status.address`
// +kubebuilder:printcolumn:name="Prefix",type=integer,JSONPath=`.spec.prefixLength`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type ComputeGlobalAddress struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ComputeGlobalAddressSpec   `json:"spec"`
	Status ComputeGlobalAddressStatus `json:"status,omitempty"`
}

// ComputeGlobalAddressList is a list of global addresses.
// +kubebuilder:object:root=true
type ComputeGlobalAddressList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ComputeGlobalAddress `json:"items"`
}

// ServiceNetworkingConnectionSpec is the desired state of the connection of a network to the
// service producer. The object is named after the network: a network has one connection.
type ServiceNetworkingConnectionSpec struct {
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="service is immutable"
	Service string `json:"service"`
	// ReservedPeeringRanges name the network's global addresses producers take blocks from.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	// +listType=set
	ReservedPeeringRanges []string `json:"reservedPeeringRanges"`
}

// ServiceNetworkingConnectionStatus is the observed state of a connection.
type ServiceNetworkingConnectionStatus struct {
	ComputeStatus `json:",inline"`
	// EndpointIndex is the peering link the connection holds in the installation's endpoint
	// block, once picked.
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="a connection keeps its peering link"
	EndpointIndex *int32 `json:"endpointIndex,omitempty"`
	// ProducerNetwork names the backend VPC of the producer side, once created.
	// +optional
	ProducerNetwork string `json:"producerNetwork,omitempty"`
}

// ServiceNetworkingConnection is the private services access connection of a network.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Ranges",type=string,JSONPath=`.spec.reservedPeeringRanges`
// +kubebuilder:printcolumn:name="Producer",type=string,JSONPath=`.status.producerNetwork`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type ServiceNetworkingConnection struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ServiceNetworkingConnectionSpec   `json:"spec"`
	Status ServiceNetworkingConnectionStatus `json:"status,omitempty"`
}

// ServiceNetworkingConnectionList is a list of connections.
// +kubebuilder:object:root=true
type ServiceNetworkingConnectionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ServiceNetworkingConnection `json:"items"`
}

// ProducerSubnetworkSpec is a block a managed service takes from a connection's reserved
// ranges. It is owned by the service resource that asked for it.
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="a producer subnetwork is immutable"
type ProducerSubnetworkSpec struct {
	// Connection names the ServiceNetworkingConnection, in this namespace, the block comes from.
	Connection string `json:"connection"`
	Region     string `json:"region"`
	// +kubebuilder:validation:Minimum=8
	// +kubebuilder:validation:Maximum=29
	PrefixLength int32 `json:"prefixLength"`
	// Range names the reserved range to take the block from; any of the connection's when empty.
	// +optional
	Range string `json:"range,omitempty"`
}

// ProducerSubnetworkStatus is the observed state of a producer subnetwork.
type ProducerSubnetworkStatus struct {
	ComputeStatus `json:",inline"`
	// CIDR is the block held, kept once set.
	// +optional
	// +kubebuilder:validation:XValidation:rule="oldSelf == '' || self == oldSelf",message="a producer subnetwork keeps its block"
	CIDR string `json:"cidr,omitempty"`
	// Range names the reserved range the block lies in.
	// +optional
	Range string `json:"range,omitempty"`
	// Gateway is the address of the block's gateway.
	// +optional
	Gateway string `json:"gateway,omitempty"`
	// Attachment names the NetworkAttachmentDefinition, in this namespace, producer workloads
	// attach to.
	// +optional
	Attachment string `json:"attachment,omitempty"`
}

// ProducerSubnetwork is a block of a connection's reserved ranges, attached to by the workloads
// of a managed service.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Connection",type=string,JSONPath=`.spec.connection`
// +kubebuilder:printcolumn:name="CIDR",type=string,JSONPath=`.status.cidr`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type ProducerSubnetwork struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ProducerSubnetworkSpec   `json:"spec"`
	Status ProducerSubnetworkStatus `json:"status,omitempty"`
}

// ProducerSubnetworkList is a list of producer subnetworks.
// +kubebuilder:object:root=true
type ProducerSubnetworkList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ProducerSubnetwork `json:"items"`
}

func (a *ComputeGlobalAddress) StatusRef() *ComputeStatus        { return &a.Status.ComputeStatus }
func (c *ServiceNetworkingConnection) StatusRef() *ComputeStatus { return &c.Status.ComputeStatus }
func (p *ProducerSubnetwork) StatusRef() *ComputeStatus          { return &p.Status.ComputeStatus }
