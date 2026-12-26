package controller

import (
	"context"
	"net/netip"
	"slices"
	"strings"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

// GlobalAddressReconciler gives each ComputeGlobalAddress its block: the one it states, once
// checked against what came before it, or the first free one of its size. A range has no
// backend object of its own: the connections naming it route it.
type GlobalAddressReconciler struct {
	Client client.Client
	// APIReader reads the other ranges of a network from the cluster itself, so that a block
	// picked by the reconcile just before is never missed.
	APIReader client.Reader
	Topology  compute.Topology
}

// SetupWithManager registers the reconciler. One worker picks the blocks, one after the other.
func (r *GlobalAddressReconciler) SetupWithManager(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).For(&v1alpha1.ComputeGlobalAddress{}).Complete(r)
}

// Reconcile decides the block of one range, once.
func (r *GlobalAddressReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	address := &v1alpha1.ComputeGlobalAddress{}
	if err := r.Client.Get(ctx, request.NamespacedName, address); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !address.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	retryAfter, err := settle(address, "", r.decide(ctx, address))
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, address); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// decide sets the block of a range that holds none yet.
func (r *GlobalAddressReconciler) decide(ctx context.Context, address *v1alpha1.ComputeGlobalAddress) error {
	if address.Status.Address != "" {
		return nil
	}
	subnetworks, err := subnetworksOf(ctx, r.APIReader, address.Namespace, address.Spec.Network)
	if err != nil {
		return err
	}
	siblings := make([]compute.Subnetwork, 0, len(subnetworks))
	for i := range subnetworks {
		// The range of a stored subnetwork was validated.
		block, _ := netip.ParsePrefix(subnetworks[i].Spec.IPCIDRRange)
		siblings = append(siblings, compute.Subnetwork{Meta: compute.Meta{Name: subnetworks[i].Spec.Name}, Range: block})
	}
	before, err := r.rangesBefore(ctx, address)
	if err != nil {
		return err
	}
	// The external network is reserved like the cluster's own ranges: a range over it would send
	// the network's traffic to those addresses to the producer.
	topology := r.Topology
	external, found, err := externalRangeOf(ctx, r.Client, topology.ExternalSubnet)
	if err != nil {
		return err
	}
	if found {
		topology.ReservedRanges = append(slices.Clone(topology.ReservedRanges), external)
	}
	held := store.GlobalAddressFromObject(address)
	block, stated := held.Block()
	if stated {
		err = topology.CheckGlobalRange(block, address.Name, siblings, before)
	} else {
		block, err = topology.PickGlobalRange(int(address.Spec.PrefixLength), siblings, before)
	}
	if err != nil {
		return failf("%s", apierror.From(err).Message)
	}
	address.Status.Address = block.Addr().String()
	return nil
}

// rangesBefore returns the other ranges of the network a range must not overlap: those that
// hold a block, and those that state one and were reserved before it. A later range stating a
// block yields to this one.
func (r *GlobalAddressReconciler) rangesBefore(ctx context.Context, address *v1alpha1.ComputeGlobalAddress) ([]compute.GlobalAddress, error) {
	all := &v1alpha1.ComputeGlobalAddressList{}
	if err := r.APIReader.List(ctx, all, client.InNamespace(address.Namespace)); err != nil {
		return nil, err
	}
	var before []compute.GlobalAddress
	for i := range all.Items {
		other := &all.Items[i]
		if other.Name == address.Name || other.Spec.Network != address.Spec.Network || !other.DeletionTimestamp.IsZero() {
			continue
		}
		if other.Status.Address != "" || other.Spec.Address != "" && reservedBefore(other, address) {
			model := store.GlobalAddressFromObject(other)
			model.Name = other.Name
			before = append(before, model)
		}
	}
	slices.SortFunc(before, func(a, b compute.GlobalAddress) int { return strings.Compare(a.Name, b.Name) })
	return before, nil
}

// reservedBefore orders two objects by creation, then by name.
func reservedBefore(a, b client.Object) bool {
	age := a.GetCreationTimestamp().Compare(b.GetCreationTimestamp().Time)
	return age < 0 || age == 0 && a.GetName() < b.GetName()
}
