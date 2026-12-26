// Package kubeovn mirrors the Kube-OVN kinds the platform drives, with only the fields it
// reads or writes. The CRDs themselves belong to Kube-OVN; the version the mirror was written
// against is the one vendored under test/crds.
// +kubebuilder:object:generate=true
package kubeovn

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion identifies the Kube-OVN API.
	GroupVersion = schema.GroupVersion{Group: "kubeovn.io", Version: "v1"}

	schemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme registers the mirrored kinds in a scheme.
	AddToScheme = schemeBuilder.AddToScheme
)

func addKnownTypes(scheme *runtime.Scheme) error {
	scheme.AddKnownTypes(GroupVersion,
		&Vpc{}, &VpcList{}, &Subnet{}, &SubnetList{}, &SecurityGroup{}, &SecurityGroupList{},
		&VpcNatGateway{}, &VpcNatGatewayList{}, &IptablesEIP{}, &IptablesEIPList{},
		&IptablesSnatRule{}, &IptablesSnatRuleList{}, &IptablesFIPRule{}, &IptablesFIPRuleList{},
		&Vip{}, &VipList{},
	)
	metav1.AddToGroupVersion(scheme, GroupVersion)
	return nil
}

const (
	// ConditionReady is the condition type Kube-OVN sets on a subnet it has realised, and
	// ConditionValidated the one it sets to False on a subnet it refuses.
	ConditionReady     = "Ready"
	ConditionValidated = "Validated"
	ConditionTrue      = "True"
	ConditionFalse     = "False"

	RemoteTypeAddress       = "address"
	RemoteTypeSecurityGroup = "securityGroup"
	PolicyAllow             = "allow"
	PolicyDrop              = "drop"
	IPVersion4              = "ipv4"
	ProtocolIPv4            = "IPv4"
	// RoutePolicyDestination routes on the destination of a packet.
	RoutePolicyDestination = "policyDst"
	PolicyActionAllow      = "allow"
	PolicyActionDrop       = "drop"
)

// StaticRoute is a route of a VPC's logical router.
type StaticRoute struct {
	CIDR      string `json:"cidr"`
	NextHopIP string `json:"nextHopIP"`
	// +optional
	Policy string `json:"policy,omitempty"`
}

// PolicyRoute is a policy of a VPC's logical router: what matches is allowed on its way or
// dropped, whatever the routes say.
type PolicyRoute struct {
	Priority int    `json:"priority"`
	Match    string `json:"match"`
	Action   string `json:"action"`
}

// VpcSpec is the desired state of a VPC.
type VpcSpec struct {
	// +optional
	StaticRoutes []StaticRoute `json:"staticRoutes,omitempty"`
	// +optional
	PolicyRoutes []PolicyRoute `json:"policyRoutes,omitempty"`
	// VpcPeerings join the VPC to other custom VPCs, each side naming the other.
	// +optional
	VpcPeerings []VpcPeering `json:"vpcPeerings,omitempty"`
}

// VpcPeering joins a VPC to a remote one through a link of its own, LocalConnectIP being this
// side's address on it, written with the link's prefix length ("169.254.128.1/30").
type VpcPeering struct {
	RemoteVpc      string `json:"remoteVpc"`
	LocalConnectIP string `json:"localConnectIP"`
}

// VpcStatus is the observed state of a VPC.
type VpcStatus struct {
	// Router names the logical router, once Kube-OVN created it.
	// +optional
	Router string `json:"router,omitempty"`
}

// Vpc is an isolated virtual network with its own logical router.
// +kubebuilder:object:root=true
type Vpc struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   VpcSpec   `json:"spec,omitempty"`
	Status VpcStatus `json:"status,omitempty"`
}

// VpcList is a list of VPCs.
// +kubebuilder:object:root=true
type VpcList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Vpc `json:"items"`
}

// SubnetSpec is the desired state of a subnet.
type SubnetSpec struct {
	Vpc        string   `json:"vpc"`
	Protocol   string   `json:"protocol"`
	CIDRBlock  string   `json:"cidrBlock"`
	Gateway    string   `json:"gateway"`
	ExcludeIPs []string `json:"excludeIps,omitempty"`
	// Provider ties the subnet to a NetworkAttachmentDefinition: "<name>.<namespace>.ovn".
	Provider string `json:"provider"`
	// EnableDHCP makes the subnet answer the DHCP requests of what is attached to it, with the
	// options of DHCPv4Options, written "<option>=<value>,..."; Kube-OVN adds the router, the
	// server and the lease time that are not stated.
	// +optional
	EnableDHCP bool `json:"enableDHCP,omitempty"`
	// +optional
	DHCPv4Options string `json:"dhcpV4Options,omitempty"`
}

// SubnetCondition is a condition of a subnet.
type SubnetCondition struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	// +optional
	Reason string `json:"reason,omitempty"`
	// +optional
	Message string `json:"message,omitempty"`
}

// SubnetStatus is the observed state of a subnet.
type SubnetStatus struct {
	// +optional
	Conditions []SubnetCondition `json:"conditions,omitempty"`
	// +optional
	V4UsingIPs float64 `json:"v4usingIPs,omitempty"`
	// +optional
	V4AvailableIPs float64 `json:"v4availableIPs,omitempty"`
}

// Subnet is a range of a VPC.
// +kubebuilder:object:root=true
type Subnet struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SubnetSpec   `json:"spec,omitempty"`
	Status SubnetStatus `json:"status,omitempty"`
}

// SubnetList is a list of subnets.
// +kubebuilder:object:root=true
type SubnetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Subnet `json:"items"`
}

// SecurityGroupRule is one rule of a security group.
type SecurityGroupRule struct {
	IPVersion string `json:"ipVersion"`
	Protocol  string `json:"protocol"`
	Priority  int    `json:"priority"`
	// +optional
	RemoteType string `json:"remoteType,omitempty"`
	// +optional
	RemoteAddress string `json:"remoteAddress,omitempty"`
	// +optional
	RemoteSecurityGroup string `json:"remoteSecurityGroup,omitempty"`
	// +optional
	PortRangeMin int `json:"portRangeMin,omitempty"`
	// +optional
	PortRangeMax int    `json:"portRangeMax,omitempty"`
	Policy       string `json:"policy"`
}

// SecurityGroupSpec is the desired state of a security group.
type SecurityGroupSpec struct {
	// +optional
	IngressRules []SecurityGroupRule `json:"ingressRules,omitempty"`
	// +optional
	EgressRules []SecurityGroupRule `json:"egressRules,omitempty"`
	// +optional
	AllowSameGroupTraffic bool `json:"allowSameGroupTraffic,omitempty"`
}

// SecurityGroupStatus is the observed state of a security group.
type SecurityGroupStatus struct {
	// +optional
	PortGroup string `json:"portGroup,omitempty"`
	// +optional
	IngressMd5 string `json:"ingressMd5,omitempty"`
	// +optional
	EgressMd5 string `json:"egressMd5,omitempty"`
	// +optional
	IngressLastSyncSuccess bool `json:"ingressLastSyncSuccess,omitempty"`
	// +optional
	EgressLastSyncSuccess bool `json:"egressLastSyncSuccess,omitempty"`
}

// SecurityGroup is a set of rules applied to the ports that join it.
// +kubebuilder:object:root=true
type SecurityGroup struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SecurityGroupSpec   `json:"spec,omitempty"`
	Status SecurityGroupStatus `json:"status,omitempty"`
}

// SecurityGroupList is a list of security groups.
// +kubebuilder:object:root=true
type SecurityGroupList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SecurityGroup `json:"items"`
}

// VpcNatGatewaySpec is the desired state of a NAT gateway.
type VpcNatGatewaySpec struct {
	Vpc    string `json:"vpc"`
	Subnet string `json:"subnet"`
	LanIP  string `json:"lanIp"`
	// +optional
	ExternalSubnets []string `json:"externalSubnets,omitempty"`
	// +optional
	NoDefaultEIP bool `json:"noDefaultEIP,omitempty"`
}

// VpcNatGatewayStatus is the observed state of a NAT gateway.
type VpcNatGatewayStatus struct {
	// +optional
	Ready bool `json:"ready,omitempty"`
}

// VpcNatGateway is a gateway pod giving a VPC outbound access.
// +kubebuilder:object:root=true
type VpcNatGateway struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   VpcNatGatewaySpec   `json:"spec,omitempty"`
	Status VpcNatGatewayStatus `json:"status,omitempty"`
}

// VpcNatGatewayList is a list of NAT gateways.
// +kubebuilder:object:root=true
type VpcNatGatewayList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []VpcNatGateway `json:"items"`
}

// IptablesEIPSpec is the desired state of an external address of a NAT gateway.
type IptablesEIPSpec struct {
	NatGwDp string `json:"natGwDp"`
	// +optional
	ExternalSubnet string `json:"externalSubnet,omitempty"`
	// V4IP asks for a given address of the external subnet; Kube-OVN chooses one when empty.
	// +optional
	V4IP string `json:"v4ip,omitempty"`
}

// IptablesEIPStatus is the observed state of an external address.
type IptablesEIPStatus struct {
	// +optional
	Ready bool `json:"ready,omitempty"`
	// +optional
	IP string `json:"ip,omitempty"`
	// Redo, changed while ready is false, has Kube-OVN add the address to its gateway again.
	// +optional
	Redo string `json:"redo,omitempty"`
}

// IptablesEIP is an external address allocated to a NAT gateway.
// +kubebuilder:object:root=true
type IptablesEIP struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   IptablesEIPSpec   `json:"spec,omitempty"`
	Status IptablesEIPStatus `json:"status,omitempty"`
}

// IptablesEIPList is a list of external addresses.
// +kubebuilder:object:root=true
type IptablesEIPList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []IptablesEIP `json:"items"`
}

// IptablesSnatRuleSpec is the desired state of a source NAT rule.
type IptablesSnatRuleSpec struct {
	EIP          string `json:"eip"`
	InternalCIDR string `json:"internalCIDR"`
}

// IptablesSnatRuleStatus is the observed state of a source NAT rule.
type IptablesSnatRuleStatus struct {
	// +optional
	Ready bool `json:"ready,omitempty"`
}

// IptablesSnatRule sends the connections of a range out through an external address.
// +kubebuilder:object:root=true
type IptablesSnatRule struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   IptablesSnatRuleSpec   `json:"spec,omitempty"`
	Status IptablesSnatRuleStatus `json:"status,omitempty"`
}

// IptablesSnatRuleList is a list of source NAT rules.
// +kubebuilder:object:root=true
type IptablesSnatRuleList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []IptablesSnatRule `json:"items"`
}

// IptablesFIPRuleSpec is the desired state of a floating address: all traffic to the external
// address goes to the internal one, and the internal one leaves from the external one.
type IptablesFIPRuleSpec struct {
	EIP        string `json:"eip"`
	InternalIP string `json:"internalIp"`
}

// IptablesFIPRuleStatus is the observed state of a floating address.
type IptablesFIPRuleStatus struct {
	// +optional
	Ready bool `json:"ready,omitempty"`
	// +optional
	V4IP string `json:"v4ip,omitempty"`
}

// IptablesFIPRule maps an external address of a NAT gateway to one internal address.
// +kubebuilder:object:root=true
type IptablesFIPRule struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   IptablesFIPRuleSpec   `json:"spec,omitempty"`
	Status IptablesFIPRuleStatus `json:"status,omitempty"`
}

// IptablesFIPRuleList is a list of floating addresses.
// +kubebuilder:object:root=true
type IptablesFIPRuleList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []IptablesFIPRule `json:"items"`
}

// VipSpec is the desired state of a reserved address of a subnet.
type VipSpec struct {
	Subnet string `json:"subnet"`
	// Type empty reserves the address in the subnet's IPAM and does nothing else with it.
	// +optional
	Type string `json:"type,omitempty"`
	// V4IP asks for a given address; Kube-OVN chooses one when empty.
	// +optional
	V4IP string `json:"v4ip,omitempty"`
}

// VipStatus is the observed state of a reserved address.
type VipStatus struct {
	// +optional
	Conditions []SubnetCondition `json:"conditions,omitempty"`
	// +optional
	V4IP string `json:"v4ip,omitempty"`
}

// Vip holds an address of a subnet for no workload.
// +kubebuilder:object:root=true
type Vip struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   VipSpec   `json:"spec,omitempty"`
	Status VipStatus `json:"status,omitempty"`
}

// VipList is a list of reserved addresses.
// +kubebuilder:object:root=true
type VipList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Vip `json:"items"`
}

// providerSuffix ends the provider name that ties a subnet to its attachment.
const providerSuffix = ".ovn"

// Provider names the provider of the subnet behind a NetworkAttachmentDefinition. Kube-OVN
// reads what a pod asks of that subnet from annotations prefixed with it.
func Provider(attachment, namespace string) string {
	return attachment + "." + namespace + providerSuffix
}

func providerAnnotation(provider, name string) string { return provider + ".kubernetes.io/" + name }

// IPAddressAnnotation is the pod annotation that asks for an address on a provider's subnet,
// and in which Kube-OVN writes the one the pod got.
func IPAddressAnnotation(provider string) string { return providerAnnotation(provider, "ip_address") }

// PortSecurityAnnotation is the pod annotation that, set to "true", makes the port of the pod
// obey its security groups.
func PortSecurityAnnotation(provider string) string {
	return providerAnnotation(provider, "port_security")
}

// SecurityGroupsAnnotation is the pod annotation listing, separated by commas, the security
// groups of the port of the pod.
func SecurityGroupsAnnotation(provider string) string {
	return providerAnnotation(provider, "security_groups")
}

// RoutesAnnotation is the pod annotation holding, as a JSON list of Route, the routes Kube-OVN
// adds on the interface of the pod.
func RoutesAnnotation(provider string) string { return providerAnnotation(provider, "routes") }

// Route is a route of a pod interface, as RoutesAnnotation lists them.
type Route struct {
	Destination string `json:"dst"`
	Gateway     string `json:"gw"`
}
