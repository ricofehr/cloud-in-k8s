package controller

import (
	"context"
	"net/netip"
	"slices"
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
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

const (
	defaultRoute = "0.0.0.0/0"
	// attachmentsAnnotation is the Multus annotation naming the attachments of a pod.
	attachmentsAnnotation = "k8s.v1.cni.cncf.io/networks"
	// A NAT that covers only some subnetworks adds policies to the router of the VPC: traffic
	// between subnetworks passes first, then what comes from a subnetwork the NAT does not
	// cover is dropped before the default route can send it out.
	internalPolicyPriority  = 2000
	uncoveredPolicyPriority = 1000
)

// RouterReconciler gives the NAT of each ComputeRouter a gateway in the VPC of its network,
// an external address, source NAT rules for the subnetworks it covers, and the default route
// that sends the VPC's outbound traffic to the gateway.
type RouterReconciler struct {
	Client client.Client
	// ExternalSubnet names the cluster network NAT addresses come from; empty when there is none.
	ExternalSubnet string
}

// SetupWithManager registers the reconciler.
func (r *RouterReconciler) SetupWithManager(manager ctrl.Manager) error {
	owned := handler.EnqueueRequestsFromMapFunc(ownerRequest("ComputeRouter"))
	return ctrl.NewControllerManagedBy(manager).
		For(&v1alpha1.ComputeRouter{}).
		Watches(&kubeovn.VpcNatGateway{}, owned).
		Watches(&kubeovn.IptablesEIP{}, owned).
		Watches(&kubeovn.IptablesSnatRule{}, owned).
		Watches(&v1alpha1.ComputeSubnetwork{}, handler.EnqueueRequestsFromMapFunc(r.routersOf)).
		Watches(&kubeovn.Vpc{}, handler.EnqueueRequestsFromMapFunc(r.routersOfVpc)).
		Complete(r)
}

// routersOfVpc maps the VPC of a network to the routers of that network, which own its routes.
func (r *RouterReconciler) routersOfVpc(ctx context.Context, vpc client.Object) []reconcile.Request {
	owners := ownerRequest("ComputeNetwork")(ctx, vpc)
	if len(owners) == 0 {
		return nil
	}
	return r.routersIn(ctx, owners[0].Namespace, func(router *v1alpha1.ComputeRouter) bool {
		return router.Spec.Network == owners[0].Name
	})
}

func (r *RouterReconciler) routersIn(ctx context.Context, namespace string, selected func(*v1alpha1.ComputeRouter) bool) []reconcile.Request {
	routers := &v1alpha1.ComputeRouterList{}
	if err := r.Client.List(ctx, routers, client.InNamespace(namespace)); err != nil {
		return nil
	}
	var requests []reconcile.Request
	for i := range routers.Items {
		if selected(&routers.Items[i]) {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&routers.Items[i])})
		}
	}
	return requests
}

// routersOf maps a subnetwork to the routers of its network: the NAT of one of them may cover
// it, or have to keep it from leaving the network.
func (r *RouterReconciler) routersOf(ctx context.Context, object client.Object) []reconcile.Request {
	subnetwork := object.(*v1alpha1.ComputeSubnetwork)
	return r.routersIn(ctx, subnetwork.Namespace, func(router *v1alpha1.ComputeRouter) bool {
		return router.Spec.Network == subnetwork.Spec.Network
	})
}

// Reconcile drives one router towards its desired state.
func (r *RouterReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	router := &v1alpha1.ComputeRouter{}
	if err := r.Client.Get(ctx, request.NamespacedName, router); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !router.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, router)
	}
	if controllerutil.AddFinalizer(router, computeFinalizer) {
		if err := r.Client.Update(ctx, router); err != nil {
			return ctrl.Result{}, err
		}
	}
	waitingFor, err := r.provision(ctx, router)
	retryAfter, err := settle(router, waitingFor, err)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, router); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// natScope is how the subnetworks of a router's network stand to its NAT.
type natScope struct {
	// covered are the ready subnetworks the NAT covers, ordered by name.
	covered []v1alpha1.ComputeSubnetwork
	// pending tells that a covered subnetwork is not ready yet.
	pending bool
	// internal are the ranges of every subnetwork of the network, and uncovered those of the
	// subnetworks the NAT does not cover.
	internal  []string
	uncovered []string
}

func (r *RouterReconciler) natScope(ctx context.Context, router *v1alpha1.ComputeRouter) (natScope, error) {
	all := &v1alpha1.ComputeSubnetworkList{}
	if err := r.Client.List(ctx, all, client.InNamespace(router.Namespace)); err != nil {
		return natScope{}, err
	}
	model := store.RouterFromObject(router)
	scope := natScope{}
	for i := range all.Items {
		subnetwork := &all.Items[i]
		if subnetwork.Spec.Network != router.Spec.Network || !subnetwork.DeletionTimestamp.IsZero() {
			continue
		}
		scope.internal = append(scope.internal, subnetwork.Spec.IPCIDRRange)
		candidate := compute.Subnetwork{
			Meta: compute.Meta{Name: subnetwork.Spec.Name}, Region: subnetwork.Spec.Region, Network: subnetwork.Spec.Network,
		}
		switch {
		case !model.NATs[0].Covers(model, candidate):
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
	return scope, nil
}

// olderNAT returns the name of another router of the same network that holds a NAT and was
// created first, if any. The API refuses a second NAT on a network; this decides between two
// written at the same moment.
func (r *RouterReconciler) olderNAT(ctx context.Context, router *v1alpha1.ComputeRouter) (string, error) {
	routers := &v1alpha1.ComputeRouterList{}
	if err := r.Client.List(ctx, routers, client.InNamespace(router.Namespace)); err != nil {
		return "", err
	}
	for i := range routers.Items {
		other := &routers.Items[i]
		if other.UID == router.UID || other.Spec.Network != router.Spec.Network || len(other.Spec.NATs) == 0 || !other.DeletionTimestamp.IsZero() {
			continue
		}
		age := other.CreationTimestamp.Compare(router.CreationTimestamp.Time)
		if age < 0 || (age == 0 && other.Name < router.Name) {
			return other.Spec.Name, nil
		}
	}
	return "", nil
}

// provision creates what the router needs and reports what it is still waiting for.
func (r *RouterReconciler) provision(ctx context.Context, router *v1alpha1.ComputeRouter) (waitingFor string, err error) {
	network := &v1alpha1.ComputeNetwork{}
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: router.Namespace, Name: router.Spec.Network}, network); err != nil {
		if apierrors.IsNotFound(err) {
			return "", failf("network %q does not exist", router.Spec.Network)
		}
		return "", err
	}
	if len(router.Spec.NATs) == 0 {
		return r.withoutNAT(ctx, router, network)
	}
	if holder, err := r.olderNAT(ctx, router); err != nil || holder != "" {
		return "", firstError(err, failf("network %q already has a NAT, on router %q", router.Spec.Network, holder))
	}
	if err := r.checkExternalSubnet(ctx, router.Status.NATAddress != ""); err != nil {
		return "", err
	}
	scope, err := r.natScope(ctx, router)
	if err != nil {
		return "", err
	}
	if len(scope.covered) == 0 {
		if scope.pending {
			return "the subnetworks the NAT covers", nil
		}
		// Nothing to give outbound access to yet: the gateway comes with the first subnetwork.
		return r.withoutNAT(ctx, router, network)
	}
	host := scope.covered[0]
	hosting := func(s v1alpha1.ComputeSubnetwork) bool { return s.Spec.Name == router.Status.NATSubnetwork }
	if position := slices.IndexFunc(scope.covered, hosting); position >= 0 {
		// The gateway stays where it is as long as its subnetwork is covered.
		host = scope.covered[position]
	}
	// The range was validated before the subnetwork was stored.
	hostRange, _ := netip.ParsePrefix(host.Spec.IPCIDRRange)
	lanIP := compute.NATAddress(hostRange).String()

	gateway := &kubeovn.VpcNatGateway{ObjectMeta: metav1.ObjectMeta{Name: backendName(router)}}
	err = ensure(ctx, r.Client, router, gateway, func() {
		// Next to another CNI, Kube-OVN leaves the first interface of the gateway pod to that
		// CNI and attaches the pod to the tenant subnetwork only when told through which
		// attachment, here. Where Kube-OVN is the cluster's own CNI the annotation is not read.
		gateway.Annotations[attachmentsAnnotation] = router.Namespace + "/" + host.Status.Attachment
		gateway.Spec.Vpc, gateway.Spec.Subnet, gateway.Spec.LanIP = backendName(network), host.Status.Attachment, lanIP
		gateway.Spec.ExternalSubnets, gateway.Spec.NoDefaultEIP = []string{r.ExternalSubnet}, true
	})
	if err != nil {
		return "", err
	}
	router.Status.NATSubnetwork, router.Status.NATGatewayAddress = host.Spec.Name, lanIP
	address := &kubeovn.IptablesEIP{ObjectMeta: metav1.ObjectMeta{Name: backendName(router)}}
	err = ensure(ctx, r.Client, router, address, func() {
		address.Spec.NatGwDp, address.Spec.ExternalSubnet = gateway.Name, r.ExternalSubnet
	})
	if err != nil {
		return "", err
	}
	rulesReady, err := r.ensureSourceNAT(ctx, router, address.Name, scope.covered)
	if err != nil {
		return "", err
	}
	if err := r.routeThrough(ctx, network, lanIP, scope); err != nil {
		return "", err
	}
	router.Status.NATAddress = address.Status.IP
	switch {
	case !gateway.Status.Ready:
		return "the NAT gateway", nil
	case !address.Status.Ready || address.Status.IP == "":
		return "the NAT address", nil
	case !rulesReady:
		return "the source NAT rules", nil
	}
	return "", nil
}

// checkExternalSubnet refuses a NAT the cluster cannot serve. A NAT that holds its address
// already is not affected by the external network running out of addresses.
func (r *RouterReconciler) checkExternalSubnet(ctx context.Context, allocated bool) error {
	if r.ExternalSubnet == "" {
		return failf("this installation names no external network, which Cloud NAT needs")
	}
	external := &kubeovn.Subnet{}
	if err := r.Client.Get(ctx, client.ObjectKey{Name: r.ExternalSubnet}, external); err != nil {
		if apierrors.IsNotFound(err) {
			return failf("the external network %q that Cloud NAT needs does not exist on the cluster", r.ExternalSubnet)
		}
		return err
	}
	if !allocated && external.Status.V4AvailableIPs < 1 && external.Status.V4UsingIPs > 0 {
		return failf("the external network %q has no free address left", r.ExternalSubnet)
	}
	return nil
}

// ensureSourceNAT writes one rule per covered subnetwork, removes the others, and reports
// whether every rule is in force.
func (r *RouterReconciler) ensureSourceNAT(ctx context.Context, router *v1alpha1.ComputeRouter, address string, covered []v1alpha1.ComputeSubnetwork) (ready bool, err error) {
	ready = true
	desired := map[string]bool{}
	for i := range covered {
		internalRange := covered[i].Spec.IPCIDRRange
		rule := &kubeovn.IptablesSnatRule{ObjectMeta: metav1.ObjectMeta{Name: suffixedName(router, internalRange)}}
		desired[rule.Name] = true
		err := ensure(ctx, r.Client, router, rule, func() {
			rule.Spec.EIP, rule.Spec.InternalCIDR = address, internalRange
		})
		if err != nil {
			return false, err
		}
		ready = ready && rule.Status.Ready
	}
	keep := func(object client.Object) bool { return desired[object.GetName()] }
	_, err = removeOwned(ctx, r.Client, router, &kubeovn.IptablesSnatRuleList{}, keep)
	return ready, err
}

// routeThrough sends the outbound traffic of a network to a NAT gateway: a default route on
// the router of its VPC and, when the NAT leaves some subnetworks out, policies that keep
// their traffic inside the network. A VPC has one router, hence one default route: the
// platform allows one NAT per network.
func (r *RouterReconciler) routeThrough(ctx context.Context, network *v1alpha1.ComputeNetwork, gatewayAddress string, scope natScope) error {
	var policies []kubeovn.PolicyRoute
	if len(scope.uncovered) > 0 {
		for _, internal := range scope.internal {
			policies = append(policies, kubeovn.PolicyRoute{
				Priority: internalPolicyPriority, Match: "ip4.dst == " + internal, Action: kubeovn.PolicyActionAllow,
			})
		}
		for _, uncovered := range scope.uncovered {
			policies = append(policies, kubeovn.PolicyRoute{
				Priority: uncoveredPolicyPriority, Match: "ip4.src == " + uncovered, Action: kubeovn.PolicyActionDrop,
			})
		}
	}
	return r.patchRoutes(ctx, network, func(vpc *kubeovn.Vpc) {
		vpc.Spec.StaticRoutes = append(withoutDefaultRoute(vpc.Spec.StaticRoutes),
			kubeovn.StaticRoute{CIDR: defaultRoute, NextHopIP: gatewayAddress, Policy: kubeovn.RoutePolicyDestination})
		vpc.Spec.PolicyRoutes = policies
	})
}

// unroute removes the routes that lead to a NAT gateway, and only those: after a NAT moved
// from one router to another, the routes of the VPC belong to the other one.
func (r *RouterReconciler) unroute(ctx context.Context, network *v1alpha1.ComputeNetwork, gatewayAddress string) error {
	return r.patchRoutes(ctx, network, func(vpc *kubeovn.Vpc) {
		leadsToGateway := func(route kubeovn.StaticRoute) bool {
			return route.CIDR == defaultRoute && route.NextHopIP == gatewayAddress
		}
		if !slices.ContainsFunc(vpc.Spec.StaticRoutes, leadsToGateway) {
			return
		}
		vpc.Spec.StaticRoutes = withoutDefaultRoute(vpc.Spec.StaticRoutes)
		vpc.Spec.PolicyRoutes = nil
	})
}

func withoutDefaultRoute(routes []kubeovn.StaticRoute) []kubeovn.StaticRoute {
	return slices.DeleteFunc(slices.Clone(routes), func(route kubeovn.StaticRoute) bool { return route.CIDR == defaultRoute })
}

// patchRoutes applies a change to the routes of a network's VPC, when it changes anything.
func (r *RouterReconciler) patchRoutes(ctx context.Context, network *v1alpha1.ComputeNetwork, change func(*kubeovn.Vpc)) error {
	vpc := &kubeovn.Vpc{}
	if err := r.Client.Get(ctx, client.ObjectKey{Name: backendName(network)}, vpc); err != nil {
		return client.IgnoreNotFound(err)
	}
	before := vpc.DeepCopy()
	change(vpc)
	if slices.Equal(before.Spec.StaticRoutes, vpc.Spec.StaticRoutes) && slices.Equal(before.Spec.PolicyRoutes, vpc.Spec.PolicyRoutes) {
		return nil
	}
	return r.Client.Patch(ctx, vpc, client.MergeFrom(before))
}

// removeNAT deletes the backend objects of a router's NAT, rules first, and reports whether
// all are gone.
func (r *RouterReconciler) removeNAT(ctx context.Context, router *v1alpha1.ComputeRouter) (gone bool, err error) {
	for _, list := range []client.ObjectList{&kubeovn.IptablesSnatRuleList{}, &kubeovn.IptablesEIPList{}, &kubeovn.VpcNatGatewayList{}} {
		gone, err = removeOwned(ctx, r.Client, router, list, nil)
		if err != nil || !gone {
			return false, err
		}
	}
	return true, nil
}

// withoutNAT brings a router that has, or needs, no NAT gateway to rest.
func (r *RouterReconciler) withoutNAT(ctx context.Context, router *v1alpha1.ComputeRouter, network *v1alpha1.ComputeNetwork) (waitingFor string, err error) {
	if router.Status.NATGatewayAddress != "" {
		if err := r.unroute(ctx, network, router.Status.NATGatewayAddress); err != nil {
			return "", err
		}
	}
	gone, err := r.removeNAT(ctx, router)
	if err != nil {
		return "", err
	}
	if !gone {
		return "the removal of the NAT gateway", nil
	}
	router.Status.NATAddress, router.Status.NATSubnetwork, router.Status.NATGatewayAddress = "", "", ""
	return "", nil
}

// finalize removes what was made for a router.
func (r *RouterReconciler) finalize(ctx context.Context, router *v1alpha1.ComputeRouter) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(router, computeFinalizer) {
		return ctrl.Result{}, nil
	}
	network := &v1alpha1.ComputeNetwork{}
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: router.Namespace, Name: router.Spec.Network}, network)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return ctrl.Result{}, err
	case router.Status.NATGatewayAddress != "":
		if err := r.unroute(ctx, network, router.Status.NATGatewayAddress); err != nil {
			return ctrl.Result{}, err
		}
	}
	gone, err := r.removeNAT(ctx, router)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !gone {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	controllerutil.RemoveFinalizer(router, computeFinalizer)
	return ctrl.Result{}, r.Client.Update(ctx, router)
}
