package controller

import (
	"context"
	"net/netip"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

const connectionKind = "ServiceNetworkingConnection"

// ConnectionReconciler gives each ServiceNetworkingConnection its producer network: a VPC of
// its own, peered with the VPC of the consumer network through a link of the installation's
// endpoint block, with routes to the subnetworks of the consumer network. The consumer side of
// the peering is written by the NetworkReconciler, the only writer of a network's VPC.
type ConnectionReconciler struct {
	Client client.Client
	// APIReader reads the links of every connection from the cluster itself, so that a link
	// picked by the reconcile just before is never missed.
	APIReader client.Reader
	Topology  compute.Topology
}

// SetupWithManager registers the reconciler. One worker picks the links, one after the other.
func (r *ConnectionReconciler) SetupWithManager(manager ctrl.Manager) error {
	connectionOf := func(_ context.Context, object client.Object) []reconcile.Request {
		network := object.GetName()
		switch named := object.(type) {
		case *v1alpha1.ComputeSubnetwork:
			network = named.Spec.Network
		case *v1alpha1.ComputeGlobalAddress:
			network = named.Spec.Network
		}
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: object.GetNamespace(), Name: network}}}
	}
	return ctrl.NewControllerManagedBy(manager).
		For(&v1alpha1.ServiceNetworkingConnection{}).
		Watches(&v1alpha1.ComputeNetwork{}, handler.EnqueueRequestsFromMapFunc(connectionOf)).
		Watches(&v1alpha1.ComputeSubnetwork{}, handler.EnqueueRequestsFromMapFunc(connectionOf)).
		Watches(&v1alpha1.ComputeGlobalAddress{}, handler.EnqueueRequestsFromMapFunc(connectionOf)).
		Watches(&kubeovn.Vpc{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, object client.Object) []reconcile.Request {
			// A connection is named after its network: the VPC of either side leads to it.
			return append(ownerRequest(connectionKind)(ctx, object), ownerRequest("ComputeNetwork")(ctx, object)...)
		})).
		Complete(r)
}

// Reconcile drives one connection towards its desired state.
func (r *ConnectionReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	connection := &v1alpha1.ServiceNetworkingConnection{}
	if err := r.Client.Get(ctx, request.NamespacedName, connection); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !connection.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, connection)
	}
	if controllerutil.AddFinalizer(connection, computeFinalizer) {
		if err := r.Client.Update(ctx, connection); err != nil {
			return ctrl.Result{}, err
		}
	}
	waitingFor, err := r.provision(ctx, connection)
	retryAfter, err := settle(connection, waitingFor, err)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, connection); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// connectionLink returns the two ends of the peering link of a connection, consumer then
// producer, once it holds one.
func connectionLink(topology compute.Topology, connection *v1alpha1.ServiceNetworkingConnection) (consumer, producer string, held bool) {
	if connection.Status.EndpointIndex == nil {
		return "", "", false
	}
	tenant, service, ok := servicenetworking.Endpoints(topology.EffectivePeeringEndpointRange(), int(*connection.Status.EndpointIndex))
	return tenant.String(), service.String(), ok
}

// provision creates the producer network of a connection and reports what it still waits for.
func (r *ConnectionReconciler) provision(ctx context.Context, connection *v1alpha1.ServiceNetworkingConnection) (string, error) {
	network := &v1alpha1.ComputeNetwork{}
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: connection.Namespace, Name: connection.Name}, network); err != nil {
		if apierrors.IsNotFound(err) {
			return "", failf("network %q does not exist", connection.Name)
		}
		return "", err
	}
	consumerVPC := &kubeovn.Vpc{}
	if err := r.Client.Get(ctx, client.ObjectKey{Name: backendName(network)}, consumerVPC); err != nil {
		if apierrors.IsNotFound(err) {
			return "the VPC of network " + network.Name, nil
		}
		return "", err
	}
	if err := r.pickLink(ctx, connection); err != nil {
		return "", err
	}
	consumerEnd, producerEnd, held := connectionLink(r.Topology, connection)
	if !held {
		return "", failf("the peering link of the connection lies outside the installation's endpoint block %s", r.Topology.EffectivePeeringEndpointRange())
	}
	subnetworks, err := subnetworksOf(ctx, r.Client, network.Namespace, network.Name)
	if err != nil {
		return "", err
	}
	routes := make([]kubeovn.StaticRoute, 0, len(subnetworks))
	for i := range subnetworks {
		routes = append(routes, kubeovn.StaticRoute{CIDR: subnetworks[i].Spec.IPCIDRRange, NextHopIP: hostOf(consumerEnd), Policy: kubeovn.RoutePolicyDestination})
	}
	slices.SortFunc(routes, func(a, b kubeovn.StaticRoute) int { return strings.Compare(a.CIDR, b.CIDR) })
	producerVPC := &kubeovn.Vpc{ObjectMeta: metav1.ObjectMeta{Name: backendName(connection)}}
	err = ensure(ctx, r.Client, connection, producerVPC, func() {
		producerVPC.Spec.VpcPeerings = []kubeovn.VpcPeering{{RemoteVpc: consumerVPC.Name, LocalConnectIP: producerEnd}}
		producerVPC.Spec.StaticRoutes = routes
	})
	if err != nil {
		return "", err
	}
	connection.Status.ProducerNetwork = producerVPC.Name
	switch {
	case producerVPC.Status.Router == "":
		return "the producer VPC", nil
	case !peers(consumerVPC, producerVPC.Name):
		return "the peering of network " + network.Name, nil
	}
	return r.unroutedRange(ctx, connection, consumerVPC, hostOf(producerEnd))
}

// unroutedRange reports the first reserved range of a connection that the consumer VPC does not
// route to the producer yet, so that an operation adding a range ends once traffic can reach it.
// A range that failed to get its block fails the connection.
func (r *ConnectionReconciler) unroutedRange(ctx context.Context, connection *v1alpha1.ServiceNetworkingConnection, consumerVPC *kubeovn.Vpc, nextHop string) (string, error) {
	for _, name := range connection.Spec.ReservedPeeringRanges {
		address := &v1alpha1.ComputeGlobalAddress{}
		if err := r.Client.Get(ctx, client.ObjectKey{Namespace: connection.Namespace, Name: name}, address); err != nil {
			if apierrors.IsNotFound(err) {
				return "", failf("range %q does not exist", name)
			}
			return "", err
		}
		if address.Spec.Network != connection.Name {
			return "", failf("range %q belongs to network %q", name, address.Spec.Network)
		}
		if failed := meta.FindStatusCondition(address.Status.Conditions, v1alpha1.ConditionReady); failed != nil &&
			failed.Status == metav1.ConditionFalse && failed.Reason == v1alpha1.ReasonBackendFailed {
			return "", failf("range %q holds no block: %s", name, failed.Message)
		}
		if address.Status.Address == "" {
			return "the block of range " + name, nil
		}
		first, err := netip.ParseAddr(address.Status.Address)
		if err != nil {
			return "", failf("range %q holds an invalid block %q", name, address.Status.Address)
		}
		block := netip.PrefixFrom(first, int(address.Spec.PrefixLength)).String()
		routed := slices.ContainsFunc(consumerVPC.Spec.StaticRoutes, func(route kubeovn.StaticRoute) bool {
			return route.CIDR == block && route.NextHopIP == nextHop
		})
		if !routed {
			return "the route of network " + connection.Name + " to range " + name, nil
		}
	}
	return "", nil
}

// pickLink gives a connection the lowest link of the endpoint block no other connection of the
// installation holds.
func (r *ConnectionReconciler) pickLink(ctx context.Context, connection *v1alpha1.ServiceNetworkingConnection) error {
	if connection.Status.EndpointIndex != nil {
		return nil
	}
	all := &v1alpha1.ServiceNetworkingConnectionList{}
	if err := r.APIReader.List(ctx, all); err != nil {
		return err
	}
	var held []int
	for i := range all.Items {
		if index := all.Items[i].Status.EndpointIndex; index != nil && all.Items[i].UID != connection.UID {
			held = append(held, int(*index))
		}
	}
	index, err := servicenetworking.FreeEndpointIndex(r.Topology.EffectivePeeringEndpointRange(), held)
	if err != nil {
		return failf("%s", apierror.From(err).Message)
	}
	picked := int32(index) //nolint:gosec // The block holds at most 2^14 links.
	connection.Status.EndpointIndex = &picked
	return nil
}

// peers tells whether a VPC names another in its peerings.
func peers(vpc *kubeovn.Vpc, remote string) bool {
	return slices.ContainsFunc(vpc.Spec.VpcPeerings, func(peering kubeovn.VpcPeering) bool { return peering.RemoteVpc == remote })
}

// finalize waits for the producer subnetworks to go, deleting those that never got a block, and
// for the consumer network to let go of the peering, then deletes the producer network, which
// releases the link.
func (r *ConnectionReconciler) finalize(ctx context.Context, connection *v1alpha1.ServiceNetworkingConnection) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(connection, computeFinalizer) {
		return ctrl.Result{}, nil
	}
	blocks := &v1alpha1.ProducerSubnetworkList{}
	if err := r.Client.List(ctx, blocks, client.InNamespace(connection.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	inUse := false
	for i := range blocks.Items {
		block := &blocks.Items[i]
		switch {
		case block.Spec.Connection != connection.Name:
		case block.Status.CIDR == "":
			// Taken after the deletion was checked: it holds nothing yet, and never will.
			if err := r.Client.Delete(ctx, block); client.IgnoreNotFound(err) != nil {
				return ctrl.Result{}, err
			}
			inUse = true
		default:
			inUse = true
		}
	}
	peered, err := r.consumerPeers(ctx, connection)
	if err != nil {
		return ctrl.Result{}, err
	}
	if inUse || peered {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	gone, err := removeOwned(ctx, r.Client, connection, &kubeovn.VpcList{}, nil)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !gone {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	controllerutil.RemoveFinalizer(connection, computeFinalizer)
	return ctrl.Result{}, r.Client.Update(ctx, connection)
}

// consumerPeers tells whether the VPC of the connection's network still names its producer VPC.
func (r *ConnectionReconciler) consumerPeers(ctx context.Context, connection *v1alpha1.ServiceNetworkingConnection) (bool, error) {
	network := &v1alpha1.ComputeNetwork{}
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: connection.Namespace, Name: connection.Name}, network); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	consumerVPC := &kubeovn.Vpc{}
	if err := r.Client.Get(ctx, client.ObjectKey{Name: backendName(network)}, consumerVPC); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return peers(consumerVPC, backendName(connection)), nil
}

// hostOf returns the address of an address written with its prefix length.
func hostOf(prefixed string) string {
	host, _, _ := strings.Cut(prefixed, "/")
	return host
}
