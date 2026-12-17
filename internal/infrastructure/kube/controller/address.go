package controller

import (
	"context"
	"slices"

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
	addressKind = "ComputeAddress"
	// staticPurpose names what the external network serves here, in the failures reported.
	staticPurpose = "a static address"
)

// AddressReconciler gives each ComputeAddress an IP of the external network for its whole life:
// held by a reservation of the network's address management while no instance uses it, and by
// an external address on the gateway of the network of the instance that does.
type AddressReconciler struct {
	Client client.Client
	// APIReader reads the reservations of a project from the cluster itself, so that an address
	// reserved by the reconcile just before is never missed.
	APIReader client.Reader
	Topology  compute.Topology
	// ExternalSubnet names the cluster network addresses come from; empty when there is none.
	ExternalSubnet string
}

// SetupWithManager registers the reconciler.
func (r *AddressReconciler) SetupWithManager(manager ctrl.Manager) error {
	owned := handler.EnqueueRequestsFromMapFunc(ownerRequest(addressKind))
	return ctrl.NewControllerManagedBy(manager).
		For(&v1alpha1.ComputeAddress{}).
		Watches(&kubeovn.Vip{}, owned).
		Watches(&kubeovn.IptablesEIP{}, owned).
		Watches(&v1alpha1.ComputeInstance{}, handler.EnqueueRequestsFromMapFunc(r.addressesIn)).
		Watches(&v1alpha1.ComputeNetwork{}, handler.EnqueueRequestsFromMapFunc(r.addressesIn)).
		Complete(r)
}

// addressesIn maps an instance or a network to the addresses of its project that are in use:
// their place follows the instance and the gateway of its network.
func (r *AddressReconciler) addressesIn(ctx context.Context, object client.Object) []reconcile.Request {
	addresses := &v1alpha1.ComputeAddressList{}
	if err := r.Client.List(ctx, addresses, client.InNamespace(object.GetNamespace())); err != nil {
		return nil
	}
	var requests []reconcile.Request
	for i := range addresses.Items {
		if len(addresses.Items[i].Status.Users) > 0 {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&addresses.Items[i])})
		}
	}
	return requests
}

// Reconcile drives one address towards its desired state.
func (r *AddressReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	address := &v1alpha1.ComputeAddress{}
	if err := r.Client.Get(ctx, request.NamespacedName, address); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !address.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, address)
	}
	if controllerutil.AddFinalizer(address, computeFinalizer) {
		if err := r.Client.Update(ctx, address); err != nil {
			return ctrl.Result{}, err
		}
	}
	waitingFor, err := r.provision(ctx, address)
	retryAfter, err := settle(address, waitingFor, err)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, address); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// provision puts the IP of the address where its use asks, and reports what it waits for.
func (r *AddressReconciler) provision(ctx context.Context, address *v1alpha1.ComputeAddress) (string, error) {
	user, err := r.userOf(ctx, address)
	if err != nil {
		return "", err
	}
	if user == nil {
		return r.reserve(ctx, address)
	}
	return r.attach(ctx, address, user)
}

// userOf returns the instance using the address, nil when there is none. A user that no longer
// exists is let go.
func (r *AddressReconciler) userOf(ctx context.Context, address *v1alpha1.ComputeAddress) (*v1alpha1.ComputeInstance, error) {
	if len(address.Status.Users) == 0 {
		return nil, nil
	}
	instance := &v1alpha1.ComputeInstance{}
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: address.Namespace, Name: address.Status.Users[0]}, instance)
	if apierrors.IsNotFound(err) {
		address.Status.Users = nil
		return nil, nil
	}
	return instance, err
}

// reserve holds the IP of an address no instance uses in the address management of the
// external network.
func (r *AddressReconciler) reserve(ctx context.Context, address *v1alpha1.ComputeAddress) (string, error) {
	address.Status.EIP = ""
	gone, err := removeOwned(ctx, r.Client, address, &kubeovn.IptablesEIPList{}, nil)
	if err != nil {
		return "", err
	}
	if !gone {
		return "the address to leave the gateway it was used on", nil
	}
	reservation := &kubeovn.Vip{ObjectMeta: metav1.ObjectMeta{Name: backendName(address)}}
	if address.Status.Address == "" {
		if err := r.admit(ctx, address, reservation); err != nil {
			return "", err
		}
	}
	err = ensure(ctx, r.Client, address, reservation, func() {
		reservation.Spec.Subnet, reservation.Spec.V4IP = r.ExternalSubnet, address.Status.Address
	})
	if err != nil {
		return "", err
	}
	if address.Status.Address == "" {
		waitingFor, err := giveBackHeldIP(ctx, r.Client, reservation, reservation.Status.V4IP, address.UID)
		if err != nil || waitingFor != "" {
			return waitingFor, err
		}
	}
	switch {
	case reservation.Status.V4IP == "":
		return "an IP of the external network", nil
	case address.Status.Address == "":
		address.Status.Address = reservation.Status.V4IP
	case reservation.Status.V4IP != address.Status.Address:
		return "", failf("the external network gave IP %s instead of %s, which the address holds", reservation.Status.V4IP, address.Status.Address)
	}
	return "", nil
}

// admit refuses a first IP to an address that takes its project past its quota of static
// addresses, counting those that hold an IP or a reservation and those created before it, or
// when the external network has none left. It lets one through that has its reservation
// already.
func (r *AddressReconciler) admit(ctx context.Context, address *v1alpha1.ComputeAddress, reservation *kubeovn.Vip) error {
	err := r.Client.Get(ctx, client.ObjectKeyFromObject(reservation), reservation)
	if err == nil || !apierrors.IsNotFound(err) {
		return err
	}
	addresses := &v1alpha1.ComputeAddressList{}
	if err := r.Client.List(ctx, addresses, client.InNamespace(address.Namespace)); err != nil {
		return err
	}
	// Reconciles of addresses run one at a time, so the reservation made by the one before is
	// in the cluster, where reservedAddresses reads them.
	reserved, err := r.reservedAddresses(ctx, address.Namespace)
	if err != nil {
		return err
	}
	var earlier []compute.Address
	for i := range addresses.Items {
		other := &addresses.Items[i]
		if other.UID == address.UID {
			continue
		}
		if other.Status.Address != "" || reserved[string(other.UID)] || addressCreatedBefore(other, address) {
			earlier = append(earlier, store.AddressFromObject(other))
		}
	}
	if err := compute.CheckStaticAddressQuota(r.Topology.EffectiveQuotas(), earlier); err != nil {
		return failf("%s", err.Error())
	}
	return checkExternalSubnet(ctx, r.Client, r.ExternalSubnet, false, staticPurpose)
}

// reservedAddresses returns the UIDs of the addresses of a project that have a reservation.
func (r *AddressReconciler) reservedAddresses(ctx context.Context, namespace string) (map[string]bool, error) {
	project, _ := v1alpha1.ProjectOfNamespace(namespace)
	reservations := &kubeovn.VipList{}
	err := r.APIReader.List(ctx, reservations, client.MatchingLabels{v1alpha1.ProjectIDLabel: project, ownerKindLabel: addressKind})
	if err != nil {
		return nil, err
	}
	reserved := make(map[string]bool, len(reservations.Items))
	for i := range reservations.Items {
		reserved[reservations.Items[i].Labels[ownerUIDLabel]] = true
	}
	return reserved, nil
}

// addressCreatedBefore orders the addresses of a project by creation, and by UID when they were
// created in the same second, so that every reconcile agrees on which came first.
func addressCreatedBefore(a, b *v1alpha1.ComputeAddress) bool {
	if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
		return a.CreationTimestamp.Before(&b.CreationTimestamp)
	}
	return a.UID < b.UID
}

// attach moves the IP of an address to the gateway of the network of the instance using it:
// the reservation is given up, and an external address with the same IP takes its place.
func (r *AddressReconciler) attach(ctx context.Context, address *v1alpha1.ComputeAddress, user *v1alpha1.ComputeInstance) (string, error) {
	gateway, waitingFor, err := networkGateway(ctx, r.Client, user.Namespace, user.Spec.NetworkInterface.Network)
	if err != nil || waitingFor != "" {
		return waitingFor, err
	}
	onGateway := &kubeovn.IptablesEIP{ObjectMeta: metav1.ObjectMeta{Name: backendName(address)}}
	err = r.Client.Get(ctx, client.ObjectKeyFromObject(onGateway), onGateway)
	if client.IgnoreNotFound(err) != nil {
		return "", err
	}
	if err == nil && onGateway.Labels[ownerUIDLabel] == string(address.UID) && onGateway.Spec.NatGwDp != gateway {
		// An external address cannot move to another gateway: it goes, and the IP is held
		// again in the meantime.
		return r.reserve(ctx, address)
	}
	gone, err := removeOwned(ctx, r.Client, address, &kubeovn.VipList{}, nil)
	if err != nil {
		return "", err
	}
	if !gone {
		return "the reservation of the IP to be given up", nil
	}
	err = ensure(ctx, r.Client, address, onGateway, func() {
		onGateway.Spec.NatGwDp, onGateway.Spec.ExternalSubnet, onGateway.Spec.V4IP = gateway, r.ExternalSubnet, address.Status.Address
	})
	if err != nil {
		return "", err
	}
	switch {
	case !onGateway.Status.Ready || onGateway.Status.IP == "":
		return "the IP on the gateway of network " + user.Spec.NetworkInterface.Network, nil
	case onGateway.Status.IP != address.Status.Address:
		return "", failf("the external network gave IP %s instead of %s, which the address holds", onGateway.Status.IP, address.Status.Address)
	}
	address.Status.EIP = onGateway.Name
	return "", nil
}

// finalize gives the IP of an address back to the external network.
func (r *AddressReconciler) finalize(ctx context.Context, address *v1alpha1.ComputeAddress) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(address, computeFinalizer) {
		return ctrl.Result{}, nil
	}
	for _, list := range []client.ObjectList{&kubeovn.IptablesEIPList{}, &kubeovn.VipList{}} {
		gone, err := removeOwned(ctx, r.Client, address, list, nil)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !gone {
			return ctrl.Result{RequeueAfter: backendRecheck}, nil
		}
	}
	controllerutil.RemoveFinalizer(address, computeFinalizer)
	return ctrl.Result{}, r.Client.Update(ctx, address)
}

// usesAddress tells whether an instance is the recorded user of an address.
func usesAddress(address *v1alpha1.ComputeAddress, instance *v1alpha1.ComputeInstance) bool {
	return slices.Contains(address.Status.Users, compute.ObjectKey(instance.Spec.Zone, instance.Spec.Name))
}
