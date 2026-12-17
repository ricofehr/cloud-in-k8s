package controller

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// RouterReconciler gives the NAT of each ComputeRouter an external address on the gateway of
// its network, and source NAT rules for the subnetworks it covers. The network reconciler
// makes the gateway and routes the network's outbound traffic to it.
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
		Watches(&v1alpha1.ComputeSubnetwork{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, object client.Object) []reconcile.Request {
			return r.routersOf(ctx, object.GetNamespace(), object.(*v1alpha1.ComputeSubnetwork).Spec.Network)
		})).
		Watches(&v1alpha1.ComputeNetwork{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, object client.Object) []reconcile.Request {
			return r.routersOf(ctx, object.GetNamespace(), object.GetName())
		})).
		Complete(r)
}

// routersOf maps a network, or one of its subnetworks, to the routers of the network.
func (r *RouterReconciler) routersOf(ctx context.Context, namespace, network string) []reconcile.Request {
	routers := &v1alpha1.ComputeRouterList{}
	if err := r.Client.List(ctx, routers, client.InNamespace(namespace)); err != nil {
		return nil
	}
	var requests []reconcile.Request
	for i := range routers.Items {
		if routers.Items[i].Spec.Network == network {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&routers.Items[i])})
		}
	}
	return requests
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
		return r.withoutNAT(ctx, router)
	}
	holder, err := natRouter(ctx, r.Client, router.Namespace, router.Spec.Network)
	if err != nil {
		return "", err
	}
	if holder != nil && holder.UID != router.UID {
		return "", failf("network %q already has a NAT, on router %q", router.Spec.Network, holder.Spec.Name)
	}
	if err := checkExternalSubnet(ctx, r.Client, r.ExternalSubnet, router.Status.NATAddress != "", "Cloud NAT"); err != nil {
		return "", err
	}
	subnetworks, err := subnetworksOf(ctx, r.Client, router.Namespace, router.Spec.Network)
	if err != nil {
		return "", err
	}
	scope := scopeOf(subnetworks, router)
	if len(scope.covered) == 0 {
		if scope.pending {
			return "the subnetworks the NAT covers", nil
		}
		// Nothing to give outbound access to yet: the address comes with the first subnetwork.
		return r.withoutNAT(ctx, router)
	}
	if gone, err := r.dropOwnGateway(ctx, router, network.Status.Gateway); err != nil || !gone {
		return "the removal of the former NAT gateway of the router", err
	}
	if network.Status.Gateway == "" || !network.Status.GatewayReady {
		return "the gateway of network " + network.Name, nil
	}
	address := &kubeovn.IptablesEIP{ObjectMeta: metav1.ObjectMeta{Name: backendName(router)}}
	err = ensure(ctx, r.Client, router, address, func() {
		address.Spec.NatGwDp, address.Spec.ExternalSubnet = network.Status.Gateway, r.ExternalSubnet
	})
	if err != nil {
		return "", err
	}
	if waitingFor, err := giveBackHeldIP(ctx, r.Client, address, address.Status.IP, ""); err != nil || waitingFor != "" {
		return waitingFor, err
	}
	rulesReady, err := r.ensureSourceNAT(ctx, router, address.Name, scope.covered)
	if err != nil {
		return "", err
	}
	router.Status.NATAddress = address.Status.IP
	switch {
	case !address.Status.Ready || address.Status.IP == "":
		return "the NAT address", nil
	case !rulesReady:
		return "the source NAT rules", nil
	}
	return "", nil
}

// dropOwnGateway removes what a router made before networks owned their gateway: a gateway of
// its own, and its NAT address and rules when the address sits on another gateway than the
// network's. It reports whether nothing of it is left.
func (r *RouterReconciler) dropOwnGateway(ctx context.Context, router *v1alpha1.ComputeRouter, gateway string) (gone bool, err error) {
	address := &kubeovn.IptablesEIP{}
	err = r.Client.Get(ctx, client.ObjectKey{Name: backendName(router)}, address)
	if client.IgnoreNotFound(err) != nil {
		return false, err
	}
	if err == nil && address.Labels[ownerUIDLabel] == string(router.UID) && address.Spec.NatGwDp != gateway {
		return r.removeNAT(ctx, router)
	}
	return removeOwned(ctx, r.Client, router, &kubeovn.VpcNatGatewayList{}, nil)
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

// removeNAT deletes the backend objects of a router's NAT, rules first, and reports whether
// all are gone. Gateways are among them only for a router that made one of its own.
func (r *RouterReconciler) removeNAT(ctx context.Context, router *v1alpha1.ComputeRouter) (gone bool, err error) {
	for _, list := range []client.ObjectList{&kubeovn.IptablesSnatRuleList{}, &kubeovn.IptablesEIPList{}, &kubeovn.VpcNatGatewayList{}} {
		gone, err = removeOwned(ctx, r.Client, router, list, nil)
		if err != nil || !gone {
			return false, err
		}
	}
	return true, nil
}

// withoutNAT brings a router that has, or needs, no NAT to rest.
func (r *RouterReconciler) withoutNAT(ctx context.Context, router *v1alpha1.ComputeRouter) (waitingFor string, err error) {
	gone, err := r.removeNAT(ctx, router)
	if err != nil {
		return "", err
	}
	if !gone {
		return "the removal of the NAT", nil
	}
	router.Status.NATAddress = ""
	return "", nil
}

// finalize removes what was made for a router.
func (r *RouterReconciler) finalize(ctx context.Context, router *v1alpha1.ComputeRouter) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(router, computeFinalizer) {
		return ctrl.Result{}, nil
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
