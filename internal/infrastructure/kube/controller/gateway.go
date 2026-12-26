package controller

import (
	"context"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

const (
	defaultRoute = "0.0.0.0/0"
	// attachmentsAnnotation is the Multus annotation naming the attachments of a pod.
	attachmentsAnnotation = "k8s.v1.cni.cncf.io/networks"
	// When the NAT of a network leaves some subnetworks out, or there is no NAT, the router of
	// the VPC gets policies: traffic between subnetworks passes first, then what an instance
	// holding an external address sends, and what comes from the other subnetworks is dropped
	// before the default route can send it out.
	internalPolicyPriority  = 2000
	externalPolicyPriority  = 1500
	uncoveredPolicyPriority = 1000
	// carriedAnnotation records, on a gateway, the external addresses it carried when its
	// network was last reconciled.
	carriedAnnotation = "cloudk8s.dev/external-addresses"
)

// natScope is how the subnetworks of a network stand to its NAT.
type natScope struct {
	// covered are the ready subnetworks the NAT covers, ordered by name.
	covered []v1alpha1.ComputeSubnetwork
	// pending tells that a covered subnetwork is not ready yet.
	pending bool
	// internal are the ranges of every subnetwork of the network, and uncovered those of the
	// subnetworks the NAT does not cover: all of them when there is no NAT.
	internal  []string
	uncovered []string
}

// subnetworksOf returns the subnetworks of a network that are not being deleted.
func subnetworksOf(ctx context.Context, reader client.Reader, namespace, network string) ([]v1alpha1.ComputeSubnetwork, error) {
	all := &v1alpha1.ComputeSubnetworkList{}
	if err := reader.List(ctx, all, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all.Items, func(s v1alpha1.ComputeSubnetwork) bool {
		return s.Spec.Network != network || !s.DeletionTimestamp.IsZero()
	}), nil
}

// scopeOf tells how the subnetworks of a network stand to the NAT of a router, nil when the
// network has no NAT.
func scopeOf(subnetworks []v1alpha1.ComputeSubnetwork, router *v1alpha1.ComputeRouter) natScope {
	scope := natScope{}
	var model compute.Router
	if router != nil {
		model = store.RouterFromObject(router)
	}
	for i := range subnetworks {
		subnetwork := &subnetworks[i]
		scope.internal = append(scope.internal, subnetwork.Spec.IPCIDRRange)
		candidate := compute.Subnetwork{
			Meta: compute.Meta{Name: subnetwork.Spec.Name}, Region: subnetwork.Spec.Region, Network: subnetwork.Spec.Network,
		}
		switch {
		case router == nil || !model.NATs[0].Covers(model, candidate):
			scope.uncovered = append(scope.uncovered, subnetwork.Spec.IPCIDRRange)
		case subnetwork.Status.Attachment == "":
			scope.pending = true
		default:
			scope.covered = append(scope.covered, *subnetwork)
		}
	}
	slices.Sort(scope.internal)
	slices.Sort(scope.uncovered)
	slices.SortFunc(scope.covered, func(a, b v1alpha1.ComputeSubnetwork) int { return strings.Compare(a.Spec.Name, b.Spec.Name) })
	return scope
}

// natRouter returns the router holding the NAT of a network, nil when there is none. The API
// refuses a second NAT on a network; between two written at the same moment the oldest holds it.
func natRouter(ctx context.Context, reader client.Reader, namespace, network string) (*v1alpha1.ComputeRouter, error) {
	routers := &v1alpha1.ComputeRouterList{}
	if err := reader.List(ctx, routers, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	var holder *v1alpha1.ComputeRouter
	for i := range routers.Items {
		router := &routers.Items[i]
		if router.Spec.Network != network || len(router.Spec.NATs) == 0 || !router.DeletionTimestamp.IsZero() {
			continue
		}
		if holder == nil {
			holder = router
			continue
		}
		age := router.CreationTimestamp.Compare(holder.CreationTimestamp.Time)
		if age < 0 || (age == 0 && router.Name < holder.Name) {
			holder = router
		}
	}
	return holder, nil
}

// accessConfigOf returns the access configuration of an instance, nil when it has none.
func accessConfigOf(instance *v1alpha1.ComputeInstance) *v1alpha1.InstanceAccessConfig {
	if len(instance.Spec.NetworkInterface.AccessConfigs) == 0 {
		return nil
	}
	return &instance.Spec.NetworkInterface.AccessConfigs[0]
}

// wantsExternalIP tells whether an instance is due an external IP: it has an access
// configuration and runs, or names a static address, which it keeps while stopped.
func wantsExternalIP(instance *v1alpha1.ComputeInstance) bool {
	config := accessConfigOf(instance)
	return instance.DeletionTimestamp.IsZero() && config != nil && (instance.Spec.Running || config.NatIP != "")
}

// externalSources returns the internal addresses of the instances of a network that hold an
// external IP, and tells whether any instance holds or is due one. An instance refused an IP
// (past a quota, on an exhausted network) is no source: its traffic stays in the network.
func externalSources(ctx context.Context, reader client.Reader, namespace, network string) (sources []string, needed bool, err error) {
	instances := &v1alpha1.ComputeInstanceList{}
	if err := reader.List(ctx, instances, client.InNamespace(namespace)); err != nil {
		return nil, false, err
	}
	for i := range instances.Items {
		instance := &instances.Items[i]
		if instance.Spec.NetworkInterface.Network != network || !wantsExternalIP(instance) && instance.Status.ExternalIP == "" {
			continue
		}
		needed = true
		if instance.Status.ExternalIP != "" && instance.Status.NetworkIP != "" {
			sources = append(sources, instance.Status.NetworkIP+"/32")
		}
	}
	slices.Sort(sources)
	return slices.Compact(sources), needed, nil
}

// reconcileGateway gives a network the NAT gateway its Cloud NAT and the external addresses of
// its instances go through, while it needs one, and writes the routes of its VPC.
func (r *NetworkReconciler) reconcileGateway(ctx context.Context, network *v1alpha1.ComputeNetwork, peered []string) error {
	if r.ExternalSubnet == "" {
		return nil
	}
	subnetworks, err := subnetworksOf(ctx, r.Client, network.Namespace, network.Name)
	if err != nil {
		return err
	}
	router, err := natRouter(ctx, r.Client, network.Namespace, network.Name)
	if err != nil {
		return err
	}
	scope := scopeOf(subnetworks, router)
	// Traffic to the ranges of the network's connection stays inside, like that between its
	// subnetworks: the producer reaches it only through the peering.
	scope.internal = append(scope.internal, peered...)
	slices.Sort(scope.internal)
	sources, instancesNeedIt, err := externalSources(ctx, r.Client, network.Namespace, network.Name)
	if err != nil {
		return err
	}
	host, found := gatewayHost(subnetworks, network.Status.GatewaySubnetwork)
	if !found || len(scope.covered) == 0 && !instancesNeedIt {
		return r.removeGateway(ctx, network)
	}
	// The range was validated before the subnetwork was stored.
	hostRange, _ := netip.ParsePrefix(host.Spec.IPCIDRRange)
	lanIP := compute.NATAddress(hostRange).String()
	gateway := &kubeovn.VpcNatGateway{ObjectMeta: metav1.ObjectMeta{Name: backendName(network)}}
	carried, err := r.replayAddresses(ctx, network, gateway.Name)
	if err != nil {
		return err
	}
	err = ensure(ctx, r.Client, network, gateway, func() {
		gateway.Annotations[carriedAnnotation] = strings.Join(carried, ",")
		// Next to another CNI, Kube-OVN leaves the first interface of the gateway pod to that
		// CNI and attaches the pod to the tenant subnetwork only when told through which
		// attachment, here. Where Kube-OVN is the cluster's own CNI the annotation is not read.
		gateway.Annotations[attachmentsAnnotation] = network.Namespace + "/" + host.Status.Attachment
		gateway.Spec.Vpc, gateway.Spec.Subnet, gateway.Spec.LanIP = backendName(network), host.Status.Attachment, lanIP
		gateway.Spec.ExternalSubnets, gateway.Spec.NoDefaultEIP = []string{r.ExternalSubnet}, true
	})
	if err != nil {
		return err
	}
	network.Status.Gateway, network.Status.GatewaySubnetwork = gateway.Name, host.Name
	network.Status.GatewayAddress, network.Status.GatewayReady = lanIP, gateway.Status.Ready
	return r.patchRoutes(ctx, network, func(vpc *kubeovn.Vpc) {
		vpc.Spec.StaticRoutes = append(withoutDefaultRoute(vpc.Spec.StaticRoutes),
			kubeovn.StaticRoute{CIDR: defaultRoute, NextHopIP: lanIP, Policy: kubeovn.RoutePolicyDestination})
		vpc.Spec.PolicyRoutes = routePolicies(scope, sources)
	})
}

// replayAddresses has Kube-OVN add back the external addresses the platform made on the gateway
// of a network once one it carried before is gone. They all sit on one interface of the gateway
// pod, where removing the first address added removes every other one with it. It returns the
// addresses carried now.
func (r *NetworkReconciler) replayAddresses(ctx context.Context, network *v1alpha1.ComputeNetwork, gatewayName string) ([]string, error) {
	project, _ := v1alpha1.ProjectOfNamespace(network.Namespace)
	addresses := &kubeovn.IptablesEIPList{}
	if err := r.Client.List(ctx, addresses, client.MatchingLabels{v1alpha1.ProjectIDLabel: project}); err != nil {
		return nil, err
	}
	addresses.Items = slices.DeleteFunc(addresses.Items, func(a kubeovn.IptablesEIP) bool { return a.Spec.NatGwDp != gatewayName })
	// An address is known by its name and its UID: one removed then made again under the same
	// name was lost all the same.
	carried := make([]string, 0, len(addresses.Items))
	for i := range addresses.Items {
		carried = append(carried, addresses.Items[i].Name+"/"+string(addresses.Items[i].UID))
	}
	slices.Sort(carried)
	// Read from the cluster itself: the record written by the reconcile just before must be seen,
	// or the addresses would be replayed twice.
	gateway := &kubeovn.VpcNatGateway{}
	if err := r.APIReader.Get(ctx, client.ObjectKey{Name: gatewayName}, gateway); err != nil {
		return carried, client.IgnoreNotFound(err)
	}
	if gateway.Labels[ownerUIDLabel] != string(network.UID) {
		// Not the network's own: ensure reports the conflict.
		return carried, nil
	}
	recorded := gateway.Annotations[carriedAnnotation]
	lost := recorded != "" && slices.ContainsFunc(strings.Split(recorded, ","), func(address string) bool {
		return !slices.Contains(carried, address)
	})
	if !lost {
		return carried, nil
	}
	token := "cloudk8s-" + strconv.FormatInt(r.Now().UnixNano(), 36)
	for i := range addresses.Items {
		address := &addresses.Items[i]
		if address.Status.IP == "" || !address.DeletionTimestamp.IsZero() {
			continue
		}
		before := address.DeepCopy()
		address.Status.Ready, address.Status.Redo = false, token
		if err := r.Client.Status().Patch(ctx, address, client.MergeFrom(before)); client.IgnoreNotFound(err) != nil {
			return nil, err
		}
	}
	return carried, nil
}

// gatewayHost returns the subnetwork that hosts the gateway of a network: the one it is in
// already, as long as it is ready, else the first ready one by name.
func gatewayHost(subnetworks []v1alpha1.ComputeSubnetwork, current string) (v1alpha1.ComputeSubnetwork, bool) {
	ready := slices.DeleteFunc(slices.Clone(subnetworks), func(s v1alpha1.ComputeSubnetwork) bool { return s.Status.Attachment == "" })
	if len(ready) == 0 {
		return v1alpha1.ComputeSubnetwork{}, false
	}
	if position := slices.IndexFunc(ready, func(s v1alpha1.ComputeSubnetwork) bool { return s.Name == current }); position >= 0 {
		return ready[position], true
	}
	return slices.MinFunc(ready, func(a, b v1alpha1.ComputeSubnetwork) int { return strings.Compare(a.Name, b.Name) }), true
}

// routePolicies keeps inside the network the traffic of the subnetworks the NAT does not
// cover, except what instances holding an external address send.
func routePolicies(scope natScope, sources []string) []kubeovn.PolicyRoute {
	if len(scope.uncovered) == 0 {
		return nil
	}
	var policies []kubeovn.PolicyRoute
	for _, internal := range scope.internal {
		policies = append(policies, kubeovn.PolicyRoute{
			Priority: internalPolicyPriority, Match: "ip4.dst == " + internal, Action: kubeovn.PolicyActionAllow,
		})
	}
	for _, source := range sources {
		policies = append(policies, kubeovn.PolicyRoute{
			Priority: externalPolicyPriority, Match: "ip4.src == " + source, Action: kubeovn.PolicyActionAllow,
		})
	}
	for _, uncovered := range scope.uncovered {
		policies = append(policies, kubeovn.PolicyRoute{
			Priority: uncoveredPolicyPriority, Match: "ip4.src == " + uncovered, Action: kubeovn.PolicyActionDrop,
		})
	}
	return policies
}

// removeGateway clears the routes of a network that needs no gateway, then deletes its gateway.
func (r *NetworkReconciler) removeGateway(ctx context.Context, network *v1alpha1.ComputeNetwork) error {
	err := r.patchRoutes(ctx, network, func(vpc *kubeovn.Vpc) {
		vpc.Spec.StaticRoutes = withoutDefaultRoute(vpc.Spec.StaticRoutes)
		vpc.Spec.PolicyRoutes = nil
	})
	if err != nil {
		return err
	}
	if _, err := removeOwned(ctx, r.Client, network, &kubeovn.VpcNatGatewayList{}, nil); err != nil {
		return err
	}
	network.Status.Gateway, network.Status.GatewaySubnetwork, network.Status.GatewayAddress, network.Status.GatewayReady = "", "", "", false
	return nil
}

func withoutDefaultRoute(routes []kubeovn.StaticRoute) []kubeovn.StaticRoute {
	return slices.DeleteFunc(slices.Clone(routes), func(route kubeovn.StaticRoute) bool { return route.CIDR == defaultRoute })
}

// patchRoutes applies a change to the routes and peerings of a network's VPC, when it changes
// anything.
func (r *NetworkReconciler) patchRoutes(ctx context.Context, network *v1alpha1.ComputeNetwork, change func(*kubeovn.Vpc)) error {
	vpc := &kubeovn.Vpc{}
	if err := r.Client.Get(ctx, client.ObjectKey{Name: backendName(network)}, vpc); err != nil {
		return client.IgnoreNotFound(err)
	}
	before := vpc.DeepCopy()
	change(vpc)
	if slices.Equal(before.Spec.StaticRoutes, vpc.Spec.StaticRoutes) && slices.Equal(before.Spec.PolicyRoutes, vpc.Spec.PolicyRoutes) &&
		slices.Equal(before.Spec.VpcPeerings, vpc.Spec.VpcPeerings) {
		return nil
	}
	// Two steps of one reconcile patch the routes, each from the cache: the lock makes a patch
	// built from a stale copy fail with a conflict, retried, instead of dropping the other's routes.
	return r.Client.Patch(ctx, vpc, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

// networkGateway reads the gateway of a network once it serves traffic: empty, with what is
// waited for, until then.
func networkGateway(ctx context.Context, reader client.Reader, namespace, name string) (gateway, waitingFor string, err error) {
	network := &v1alpha1.ComputeNetwork{}
	if err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, network); err != nil {
		if apierrors.IsNotFound(err) {
			return "", "", failf("network %q does not exist", name)
		}
		return "", "", err
	}
	if network.Status.Gateway == "" || !network.Status.GatewayReady {
		return "", "the gateway of network " + name, nil
	}
	return network.Status.Gateway, "", nil
}

// checkExternalSubnet refuses what needs the external network when the cluster cannot serve
// it. What holds its address already is not affected by the network running out of them.
func checkExternalSubnet(ctx context.Context, reader client.Reader, name string, allocated bool, purpose string) error {
	if name == "" {
		return failf("this installation names no external network, which %s needs", purpose)
	}
	external := &kubeovn.Subnet{}
	if err := reader.Get(ctx, client.ObjectKey{Name: name}, external); err != nil {
		if apierrors.IsNotFound(err) {
			return failf("the external network %q that %s needs does not exist on the cluster", name, purpose)
		}
		return err
	}
	if !allocated && external.Status.V4AvailableIPs < 1 && external.Status.V4UsingIPs > 0 {
		return failf("the external network %q has no free address left", name)
	}
	return nil
}

// giveBackHeldIP deletes a backend object the external network gave the IP of a static address
// other than self: an address lets its IP go for the moment it moves between its reservation
// and a gateway, and whatever took it then gives it back, so that the address gets it again.
func giveBackHeldIP(ctx context.Context, c client.Client, object client.Object, ip string, self types.UID) (waitingFor string, err error) {
	if ip == "" {
		return "", nil
	}
	addresses := &v1alpha1.ComputeAddressList{}
	if err := c.List(ctx, addresses); err != nil {
		return "", err
	}
	held := slices.ContainsFunc(addresses.Items, func(address v1alpha1.ComputeAddress) bool {
		return address.UID != self && address.Status.Address == ip
	})
	if !held {
		return "", nil
	}
	if err := c.Delete(ctx, object); client.IgnoreNotFound(err) != nil {
		return "", err
	}
	return "an IP of the external network that no static address holds", nil
}
