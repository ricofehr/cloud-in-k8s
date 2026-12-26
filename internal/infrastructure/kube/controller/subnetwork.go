package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/nad"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

const (
	cniVersion      = "0.3.1"
	cniType         = "kube-ovn"
	cniServerSocket = "/run/openvswitch/kube-ovn-daemon.sock"
)

func formatID(id uint64) string { return strconv.FormatUint(id, 10) }

// SubnetworkReconciler gives each ComputeSubnetwork a subnet in the VPC of its network, and
// the attachment through which pods get an interface on it.
type SubnetworkReconciler struct {
	Client client.Client
	// ExternalSubnet names the cluster network NAT addresses come from; empty when there is none.
	ExternalSubnet string
	// DNSServers are the resolvers the subnets hand to what is attached to them.
	DNSServers []netip.Addr
}

// dhcpLeaseSeconds is how long an address handed by a subnet is good for before it is asked
// for again; the address itself never changes.
const dhcpLeaseSeconds = 3600

// dhcpOptions writes the DHCP options of a subnet the way Kube-OVN reads them. The router is
// left out: Kube-OVN states the gateway of the subnet itself.
func dhcpOptions(dnsServers []netip.Addr) string {
	servers := make([]string, 0, len(dnsServers))
	for _, server := range dnsServers {
		servers = append(servers, server.String())
	}
	return fmt.Sprintf("lease_time=%d,dns_server={%s}", dhcpLeaseSeconds, strings.Join(servers, ","))
}

// SetupWithManager registers the reconciler.
func (r *SubnetworkReconciler) SetupWithManager(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).
		For(&v1alpha1.ComputeSubnetwork{}).
		Owns(&nad.NetworkAttachmentDefinition{}).
		Watches(&kubeovn.Subnet{}, handler.EnqueueRequestsFromMapFunc(ownerRequest("ComputeSubnetwork"))).
		Watches(&v1alpha1.ComputeNetwork{}, handler.EnqueueRequestsFromMapFunc(r.subnetworksOf)).
		Complete(r)
}

// subnetworksOf maps a network to its subnetworks, which wait for its VPC.
func (r *SubnetworkReconciler) subnetworksOf(ctx context.Context, network client.Object) []reconcile.Request {
	subnetworks := &v1alpha1.ComputeSubnetworkList{}
	if err := r.Client.List(ctx, subnetworks, client.InNamespace(network.GetNamespace())); err != nil {
		return nil
	}
	var requests []reconcile.Request
	for i := range subnetworks.Items {
		if subnetworks.Items[i].Spec.Network == network.GetName() {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&subnetworks.Items[i])})
		}
	}
	return requests
}

// Reconcile drives one subnetwork towards its desired state.
func (r *SubnetworkReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	subnetwork := &v1alpha1.ComputeSubnetwork{}
	if err := r.Client.Get(ctx, request.NamespacedName, subnetwork); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !subnetwork.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, subnetwork)
	}
	if controllerutil.AddFinalizer(subnetwork, computeFinalizer) {
		if err := r.Client.Update(ctx, subnetwork); err != nil {
			return ctrl.Result{}, err
		}
	}
	waitingFor, err := r.provision(ctx, subnetwork)
	retryAfter, err := settle(subnetwork, waitingFor, err)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, subnetwork); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

func attachmentConfig(provider string) string {
	// Marshalling a map of strings cannot fail.
	config, _ := json.Marshal(map[string]string{
		"cniVersion": cniVersion, "type": cniType, "server_socket": cniServerSocket, "provider": provider,
	})
	return string(config)
}

// provision creates what the subnetwork needs and reports what it is still waiting for.
func (r *SubnetworkReconciler) provision(ctx context.Context, subnetwork *v1alpha1.ComputeSubnetwork) (waitingFor string, err error) {
	network := &v1alpha1.ComputeNetwork{}
	networkKey := client.ObjectKey{Namespace: subnetwork.Namespace, Name: subnetwork.Spec.Network}
	if err := r.Client.Get(ctx, networkKey, network); err != nil {
		if apierrors.IsNotFound(err) {
			return "", failf("network %q does not exist", subnetwork.Spec.Network)
		}
		return "", err
	}
	if err := r.Client.Get(ctx, client.ObjectKey{Name: backendName(network)}, &kubeovn.Vpc{}); err != nil {
		if apierrors.IsNotFound(err) {
			return "the VPC of network " + network.Name, nil
		}
		return "", err
	}
	ipRange, err := netip.ParsePrefix(subnetwork.Spec.IPCIDRRange)
	if err != nil {
		return "", failf("range %q is not a valid CIDR block", subnetwork.Spec.IPCIDRRange)
	}
	if err := r.checkExternalOverlap(ctx, ipRange); err != nil {
		return "", err
	}
	if err := r.checkEarlierRanges(ctx, subnetwork, ipRange); err != nil {
		return "", err
	}
	subnet, err := ensureAttachedSubnet(ctx, r.Client, subnetwork, attachedSubnet{
		vpc: backendName(network), block: ipRange, dhcpOptions: dhcpOptions(r.DNSServers),
	})
	if err != nil {
		return "", err
	}
	subnetwork.Status.Attachment = subnet.Name
	subnetwork.Status.AddressesInUse = int32(subnet.Status.V4UsingIPs) //nolint:gosec // A subnetwork holds far fewer addresses than an int32.
	return subnetState(subnet)
}

// attachedSubnet is a Kube-OVN subnet in a VPC, with the attachment through which the pods of
// its owner's namespace get an interface on it. Both are named after the owner.
type attachedSubnet struct {
	vpc   string
	block netip.Prefix
	// dhcpOptions are handed to what attaches; empty for no DHCP.
	dhcpOptions string
}

// ensureAttachedSubnet creates or updates the subnet and the attachment of a resource.
func ensureAttachedSubnet(ctx context.Context, c client.Client, owner client.Object, want attachedSubnet) (*kubeovn.Subnet, error) {
	name := backendName(owner)
	provider := kubeovn.Provider(name, owner.GetNamespace())
	attachment := &nad.NetworkAttachmentDefinition{ObjectMeta: metav1.ObjectMeta{Namespace: owner.GetNamespace(), Name: name}}
	var ownershipErr error
	err := ensure(ctx, c, owner, attachment, func() {
		attachment.Spec.Config = attachmentConfig(provider)
		ownershipErr = controllerutil.SetControllerReference(owner, attachment, c.Scheme())
	})
	if err != nil || ownershipErr != nil {
		return nil, firstError(err, ownershipErr)
	}
	reserved := make([]string, 0, 3)
	for _, address := range compute.ReservedAddresses(want.block) {
		reserved = append(reserved, address.String())
	}
	subnet := &kubeovn.Subnet{ObjectMeta: metav1.ObjectMeta{Name: name}}
	err = ensure(ctx, c, owner, subnet, func() {
		subnet.Spec.Vpc, subnet.Spec.Protocol, subnet.Spec.Provider = want.vpc, kubeovn.ProtocolIPv4, provider
		subnet.Spec.CIDRBlock, subnet.Spec.Gateway = want.block.String(), reserved[0]
		subnet.Spec.EnableDHCP, subnet.Spec.DHCPv4Options = want.dhcpOptions != "", want.dhcpOptions
		// The backend rewrites this list in its own form (order, ranges): it is only touched
		// while one of the platform's addresses is missing from it.
		if !containsAll(subnet.Spec.ExcludeIPs, reserved) {
			subnet.Spec.ExcludeIPs = reserved
		}
	})
	return subnet, err
}

// subnetState reports what a subnet is still waiting for, or the backend's refusal of it.
func subnetState(subnet *kubeovn.Subnet) (waitingFor string, err error) {
	for _, condition := range subnet.Status.Conditions {
		switch {
		case condition.Type == kubeovn.ConditionValidated && condition.Status == kubeovn.ConditionFalse:
			return "", failf("the backend refused the subnet: %s", condition.Message)
		case condition.Type == kubeovn.ConditionReady && condition.Status == kubeovn.ConditionTrue:
			return "", nil
		}
	}
	return "the subnet", nil
}

// checkExternalOverlap refuses a range that overlaps the external network: a NAT gateway sits
// on both, and could no longer tell them apart.
func (r *SubnetworkReconciler) checkExternalOverlap(ctx context.Context, ipRange netip.Prefix) error {
	externalRange, found, err := externalRangeOf(ctx, r.Client, r.ExternalSubnet)
	if err != nil {
		return err
	}
	if found && externalRange.Overlaps(ipRange) {
		return failf("range %s overlaps the external network of the installation, %s", ipRange, externalRange)
	}
	return nil
}

// externalRangeOf reads the range of the installation's external network; found is false when
// the installation names none, or the cluster does not have it.
func externalRangeOf(ctx context.Context, reader client.Reader, name string) (block netip.Prefix, found bool, err error) {
	if name == "" {
		return netip.Prefix{}, false, nil
	}
	external := &kubeovn.Subnet{}
	if err := reader.Get(ctx, client.ObjectKey{Name: name}, external); err != nil {
		return netip.Prefix{}, false, client.IgnoreNotFound(err)
	}
	block, err = netip.ParsePrefix(external.Spec.CIDRBlock)
	return block, err == nil, nil
}

// checkEarlierRanges refuses a subnetwork that overlaps a range of its network reserved for
// private services access before it: the API checks that too, but a range and a subnetwork
// created at the same moment can both pass it.
func (r *SubnetworkReconciler) checkEarlierRanges(ctx context.Context, subnetwork *v1alpha1.ComputeSubnetwork, ipRange netip.Prefix) error {
	ranges := &v1alpha1.ComputeGlobalAddressList{}
	if err := r.Client.List(ctx, ranges, client.InNamespace(subnetwork.Namespace)); err != nil {
		return err
	}
	for i := range ranges.Items {
		reserved := &ranges.Items[i]
		first, err := netip.ParseAddr(reserved.Status.Address)
		if err != nil || reserved.Spec.Network != subnetwork.Spec.Network || !reservedBefore(reserved, subnetwork) {
			continue
		}
		if block := netip.PrefixFrom(first, int(reserved.Spec.PrefixLength)); block.Overlaps(ipRange) {
			return failf("range %s overlaps global address %q (%s) of the same network", ipRange, reserved.Name, block)
		}
	}
	return nil
}

func containsAll(list, wanted []string) bool {
	for _, item := range wanted {
		if !slices.Contains(list, item) {
			return false
		}
	}
	return true
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// finalize removes the subnet and the attachment of a subnetwork.
func (r *SubnetworkReconciler) finalize(ctx context.Context, subnetwork *v1alpha1.ComputeSubnetwork) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(subnetwork, computeFinalizer) {
		return ctrl.Result{}, nil
	}
	subnetGone, err := removeOwned(ctx, r.Client, subnetwork, &kubeovn.SubnetList{}, nil)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !subnetGone {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	attachments := &nad.NetworkAttachmentDefinitionList{}
	if _, err := removeOwned(ctx, r.Client, subnetwork, attachments, nil); err != nil {
		return ctrl.Result{}, err
	}
	controllerutil.RemoveFinalizer(subnetwork, computeFinalizer)
	return ctrl.Result{}, r.Client.Update(ctx, subnetwork)
}
