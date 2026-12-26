package controller

import (
	"context"
	"net/netip"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/nad"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// ProducerSubnetworkReconciler gives each ProducerSubnetwork a block of its connection's
// reserved ranges, as a subnet of the connection's producer VPC with the attachment the
// workloads of the managed service use.
type ProducerSubnetworkReconciler struct {
	Client client.Client
	// APIReader reads the blocks of a connection from the cluster itself, so that a block picked
	// by the reconcile just before is never missed.
	APIReader client.Reader
}

// SetupWithManager registers the reconciler. One worker picks the blocks, one after the other.
func (r *ProducerSubnetworkReconciler) SetupWithManager(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).
		For(&v1alpha1.ProducerSubnetwork{}).
		Owns(&nad.NetworkAttachmentDefinition{}).
		Watches(&kubeovn.Subnet{}, handler.EnqueueRequestsFromMapFunc(ownerRequest("ProducerSubnetwork"))).
		Watches(&v1alpha1.ServiceNetworkingConnection{}, handler.EnqueueRequestsFromMapFunc(r.blocksOf)).
		Complete(r)
}

// blocksOf maps a connection to its producer subnetworks, which wait for its producer VPC.
func (r *ProducerSubnetworkReconciler) blocksOf(ctx context.Context, connection client.Object) []reconcile.Request {
	blocks := &v1alpha1.ProducerSubnetworkList{}
	if err := r.Client.List(ctx, blocks, client.InNamespace(connection.GetNamespace())); err != nil {
		return nil
	}
	var requests []reconcile.Request
	for i := range blocks.Items {
		if blocks.Items[i].Spec.Connection == connection.GetName() {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&blocks.Items[i])})
		}
	}
	return requests
}

// Reconcile drives one producer subnetwork towards its desired state.
func (r *ProducerSubnetworkReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	block := &v1alpha1.ProducerSubnetwork{}
	if err := r.Client.Get(ctx, request.NamespacedName, block); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !block.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, block)
	}
	if controllerutil.AddFinalizer(block, computeFinalizer) {
		if err := r.Client.Update(ctx, block); err != nil {
			return ctrl.Result{}, err
		}
	}
	waitingFor, err := r.provision(ctx, block)
	retryAfter, err := settle(block, waitingFor, err)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, block); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// provision takes the block and creates its subnet and attachment, and reports what it waits for.
func (r *ProducerSubnetworkReconciler) provision(ctx context.Context, block *v1alpha1.ProducerSubnetwork) (string, error) {
	connection := &v1alpha1.ServiceNetworkingConnection{}
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: block.Namespace, Name: block.Spec.Connection}, connection); err != nil {
		if apierrors.IsNotFound(err) {
			return "", failf("connection %q does not exist", block.Spec.Connection)
		}
		return "", err
	}
	if !connection.DeletionTimestamp.IsZero() {
		return "", failf("connection %q is being deleted", block.Spec.Connection)
	}
	waiting := "the producer network of connection " + connection.Name
	if connection.Status.ProducerNetwork == "" {
		return waiting, nil
	}
	if err := r.Client.Get(ctx, client.ObjectKey{Name: connection.Status.ProducerNetwork}, &kubeovn.Vpc{}); err != nil {
		if apierrors.IsNotFound(err) {
			return waiting, nil
		}
		return "", err
	}
	if err := r.take(ctx, block, connection); err != nil {
		return "", err
	}
	if !slices.Contains(connection.Spec.ReservedPeeringRanges, block.Status.Range) {
		return "", failf("range %q of the block is no longer a range of connection %q", block.Status.Range, connection.Name)
	}
	// The block was written by take.
	cidr, _ := netip.ParsePrefix(block.Status.CIDR)
	subnet, err := ensureAttachedSubnet(ctx, r.Client, block, attachedSubnet{vpc: connection.Status.ProducerNetwork, block: cidr})
	if err != nil {
		return "", err
	}
	block.Status.Gateway, block.Status.Attachment = compute.GatewayAddress(cidr).String(), subnet.Name
	return subnetState(subnet)
}

// take gives a producer subnetwork the first free block of its size in the connection's ranges,
// away from the connection's other blocks.
func (r *ProducerSubnetworkReconciler) take(ctx context.Context, block *v1alpha1.ProducerSubnetwork, connection *v1alpha1.ServiceNetworkingConnection) error {
	if block.Status.CIDR != "" {
		return nil
	}
	ranges, err := r.rangesOf(ctx, connection)
	if err != nil {
		return err
	}
	all := &v1alpha1.ProducerSubnetworkList{}
	if err := r.APIReader.List(ctx, all, client.InNamespace(block.Namespace)); err != nil {
		return err
	}
	var taken []netip.Prefix
	for i := range all.Items {
		other := &all.Items[i]
		if held, err := netip.ParsePrefix(other.Status.CIDR); err == nil && other.UID != block.UID && other.Spec.Connection == connection.Name {
			taken = append(taken, held)
		}
	}
	request := servicenetworking.BlockRequest{PrefixLength: int(block.Spec.PrefixLength), Range: block.Spec.Range}
	picked, rangeName, err := servicenetworking.PickBlock(request, ranges, taken)
	if err != nil {
		return failf("%s", apierror.From(err).Message)
	}
	block.Status.CIDR, block.Status.Range = picked.String(), rangeName
	return nil
}

// rangesOf returns the reserved ranges of a connection that hold a block, in the connection's
// order.
func (r *ProducerSubnetworkReconciler) rangesOf(ctx context.Context, connection *v1alpha1.ServiceNetworkingConnection) ([]servicenetworking.Range, error) {
	var ranges []servicenetworking.Range
	for _, name := range connection.Spec.ReservedPeeringRanges {
		address := &v1alpha1.ComputeGlobalAddress{}
		if err := r.Client.Get(ctx, client.ObjectKey{Namespace: connection.Namespace, Name: name}, address); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return nil, err
		}
		first, err := netip.ParseAddr(address.Status.Address)
		if err != nil || !address.DeletionTimestamp.IsZero() || address.Spec.Network != connection.Name {
			continue
		}
		ranges = append(ranges, servicenetworking.Range{Name: name, Block: netip.PrefixFrom(first, int(address.Spec.PrefixLength))})
	}
	return ranges, nil
}

// finalize removes the subnet and the attachment of a producer subnetwork.
func (r *ProducerSubnetworkReconciler) finalize(ctx context.Context, block *v1alpha1.ProducerSubnetwork) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(block, computeFinalizer) {
		return ctrl.Result{}, nil
	}
	subnetGone, err := removeOwned(ctx, r.Client, block, &kubeovn.SubnetList{}, nil)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !subnetGone {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	if _, err := removeOwned(ctx, r.Client, block, &nad.NetworkAttachmentDefinitionList{}, nil); err != nil {
		return ctrl.Result{}, err
	}
	controllerutil.RemoveFinalizer(block, computeFinalizer)
	return ctrl.Result{}, r.Client.Update(ctx, block)
}
