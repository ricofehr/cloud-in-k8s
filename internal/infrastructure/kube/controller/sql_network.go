package controller

import (
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
)

const (
	// sqlProxyLabel marks, with the backend name of an instance, the pods of its front proxy.
	sqlProxyLabel = "cloudk8s.dev/sql-proxy"

	postgresPort = 5432
	// operatorPort is the port the operator of CloudNativePG reads the status of a server on.
	operatorPort = 8000
	dnsPort      = 53
	// apiPorts are the ports the cluster API answers on, 443 behind its Service and 6443 on a
	// control plane node.
	apiPort     = 443
	apiNodePort = 6443

	metadataNameLabel = "kubernetes.io/metadata.name"
	kubeDNSNamespace  = "kube-system"
	kubeDNSLabel      = "k8s-app"
	kubeDNSValue      = "kube-dns"
	everywhere        = "0.0.0.0/0"
)

func tcp(port int32) networkingv1.NetworkPolicyPort {
	protocol, value := corev1.ProtocolTCP, intstr.FromInt32(port)
	return networkingv1.NetworkPolicyPort{Protocol: &protocol, Port: &value}
}

func udp(port int32) networkingv1.NetworkPolicyPort {
	protocol, value := corev1.ProtocolUDP, intstr.FromInt32(port)
	return networkingv1.NetworkPolicyPort{Protocol: &protocol, Port: &value}
}

func podsOf(label, value string) *metav1.LabelSelector {
	return &metav1.LabelSelector{MatchLabels: map[string]string{label: value}}
}

// policyName names the NetworkPolicy of the servers of an instance.
func policyName(cluster string) string { return "sql-" + cluster }

// shapePolicy contains the servers of a database cluster: they accept connections from each
// other, from the front proxy of their instance on the PostgreSQL port, and from the operator
// of CloudNativePG, and they reach each other, the cluster DNS and the cluster API.
//
// A NetworkPolicy cannot name the API server, so the rule that lets the servers reach it opens
// its two ports towards every address: they can also reach any other address on those ports.
// The backup store, when the installation has one, is the only other place they may reach.
func (r *SQLInstanceReconciler) shapePolicy(policy *networkingv1.NetworkPolicy, cluster string) {
	own := &metav1.LabelSelector{MatchLabels: map[string]string{cnpg.ClusterLabel: cluster}}
	operator := &metav1.LabelSelector{MatchLabels: map[string]string{metadataNameLabel: r.SQL.CNPGNamespace}}
	dns := networkingv1.NetworkPolicyPeer{
		NamespaceSelector: podsOf(metadataNameLabel, kubeDNSNamespace), PodSelector: podsOf(kubeDNSLabel, kubeDNSValue),
	}
	egress := []networkingv1.NetworkPolicyEgressRule{
		{To: []networkingv1.NetworkPolicyPeer{{PodSelector: own}}},
		{To: []networkingv1.NetworkPolicyPeer{dns}, Ports: []networkingv1.NetworkPolicyPort{udp(dnsPort), tcp(dnsPort)}},
		{To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: everywhere}}}, Ports: []networkingv1.NetworkPolicyPort{tcp(apiPort), tcp(apiNodePort)}},
	}
	if rule, needed := r.storeEgress(); needed {
		egress = append(egress, rule)
	}
	policy.Spec = networkingv1.NetworkPolicySpec{
		PodSelector: *own,
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
		Ingress: []networkingv1.NetworkPolicyIngressRule{
			{From: []networkingv1.NetworkPolicyPeer{{PodSelector: own}}},
			{From: []networkingv1.NetworkPolicyPeer{{PodSelector: podsOf(sqlProxyLabel, cluster)}}, Ports: []networkingv1.NetworkPolicyPort{tcp(postgresPort)}},
			{From: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: operator}}, Ports: []networkingv1.NetworkPolicyPort{tcp(operatorPort), tcp(postgresPort)}},
		},
		Egress: egress,
	}
}
