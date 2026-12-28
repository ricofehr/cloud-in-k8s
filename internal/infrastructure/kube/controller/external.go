package controller

import (
	"context"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

// externalPurpose names what the external network serves here, in the failures reported.
const externalPurpose = "an external address"

// reconcileExternalAccess gives an instance the external IP its access configuration asks
// for, through a floating IP rule on the gateway of its network: an address of its own for an
// ephemeral configuration, the static address it names otherwise. An instance that is due
// none lets go of what it held.
func (r *InstanceReconciler) reconcileExternalAccess(ctx context.Context, instance *v1alpha1.ComputeInstance) (waitingFor string, err error) {
	if r.ExternalSubnet == "" {
		return "", nil
	}
	config := accessConfigOf(instance)
	if !wantsExternalIP(instance) {
		return r.releaseExternalAccess(ctx, instance, "")
	}
	if config.NatIP == "" {
		return r.ephemeralAccess(ctx, instance)
	}
	return r.staticAccess(ctx, instance, config.NatIP)
}

// ephemeralAccess gives an instance an external IP of its own.
func (r *InstanceReconciler) ephemeralAccess(ctx context.Context, instance *v1alpha1.ComputeInstance) (string, error) {
	if waitingFor, err := r.releaseExternalAccess(ctx, instance, backendName(instance)); err != nil || waitingFor != "" {
		return waitingFor, err
	}
	address := &kubeovn.IptablesEIP{ObjectMeta: metav1.ObjectMeta{Name: backendName(instance)}}
	allocated, err := r.holds(ctx, instance, address)
	if err != nil {
		return "", err
	}
	if !allocated {
		if err := r.admitExternalIP(ctx, instance); err != nil {
			return "", err
		}
	}
	gateway, waitingFor, err := networkGateway(ctx, r.Client, instance.Namespace, instance.Spec.NetworkInterface.Network)
	if err != nil || waitingFor != "" {
		return waitingFor, err
	}
	if allocated && address.Spec.NatGwDp != gateway {
		// An address cannot move to another gateway: it is given up, and another one taken.
		if _, err := r.releaseExternalAccess(ctx, instance, ""); err != nil {
			return "", err
		}
		return "the release of the external address on a former gateway", nil
	}
	err = ensure(ctx, r.Client, instance, address, func() {
		address.Spec.NatGwDp, address.Spec.ExternalSubnet = gateway, r.ExternalSubnet
	})
	if err != nil {
		return "", err
	}
	if waitingFor, err := giveBackHeldIP(ctx, r.Client, address, address.Status.IP, ""); err != nil || waitingFor != "" {
		return waitingFor, err
	}
	if !address.Status.Ready || address.Status.IP == "" {
		return "the external address", nil
	}
	return r.floatingIP(ctx, instance, address.Name, address.Status.IP)
}

// holds reads the backend address an instance owns, and reports whether it has one.
func (r *InstanceReconciler) holds(ctx context.Context, instance *v1alpha1.ComputeInstance, address *kubeovn.IptablesEIP) (bool, error) {
	err := r.Client.Get(ctx, client.ObjectKeyFromObject(address), address)
	if err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return address.Labels[ownerUIDLabel] == string(instance.UID), nil
}

// admitExternalIP refuses an external IP to an instance that would take its project past its
// quota of addresses in use, counting the instances that hold one and those created before it,
// and the public addresses of its SQL instances, or when the external network has none left.
func (r *InstanceReconciler) admitExternalIP(ctx context.Context, instance *v1alpha1.ComputeInstance) error {
	instances := &v1alpha1.ComputeInstanceList{}
	if err := r.Client.List(ctx, instances, client.InNamespace(instance.Namespace)); err != nil {
		return err
	}
	var others []compute.Instance
	for i := range instances.Items {
		other := &instances.Items[i]
		if other.UID != instance.UID && (other.Status.ExternalIP != "" || createdBefore(other, instance)) {
			others = append(others, store.InstanceFromObject(other))
		}
	}
	project, _ := v1alpha1.ProjectOfNamespace(instance.Namespace)
	sqlAddresses, err := sqlPublicAddresses(ctx, r.Client, project, "")
	if err != nil {
		return err
	}
	if err := compute.CheckInUseAddressQuota(r.Topology.EffectiveQuotas(), others, sqlAddresses); err != nil {
		return failf("%s", err.Error())
	}
	return checkExternalSubnet(ctx, r.Client, r.ExternalSubnet, false, externalPurpose)
}

// staticAccess gives an instance the static address holding an IP: it claims the address, the
// first instance to do so has it, then waits for the address to sit on the gateway of its
// network.
func (r *InstanceReconciler) staticAccess(ctx context.Context, instance *v1alpha1.ComputeInstance, ip string) (string, error) {
	address, err := r.claimAddress(ctx, instance, ip)
	if err != nil {
		return "", err
	}
	if address.Status.EIP == "" {
		return "static address " + address.Spec.Name, nil
	}
	if waitingFor, err := r.releaseExternalAccess(ctx, instance, address.Status.EIP); err != nil || waitingFor != "" {
		return waitingFor, err
	}
	return r.floatingIP(ctx, instance, address.Status.EIP, address.Status.Address)
}

// claimAddress records the instance as the user of the address of its region holding an IP.
func (r *InstanceReconciler) claimAddress(ctx context.Context, instance *v1alpha1.ComputeInstance, ip string) (*v1alpha1.ComputeAddress, error) {
	// The caller checked that the installation still has the zone.
	zone, _ := r.Topology.Zone(instance.Spec.Zone)
	addresses := &v1alpha1.ComputeAddressList{}
	if err := r.Client.List(ctx, addresses, client.InNamespace(instance.Namespace)); err != nil {
		return nil, err
	}
	position := slices.IndexFunc(addresses.Items, func(a v1alpha1.ComputeAddress) bool {
		return a.Spec.Region == zone.Region && a.Status.Address == ip
	})
	if position < 0 {
		return nil, failf("no static address of region %q holds IP %s", zone.Region, ip)
	}
	address := &addresses.Items[position]
	user := compute.ObjectKey(instance.Spec.Zone, instance.Spec.Name)
	if index := slices.IndexFunc(address.Status.Users, func(u string) bool { return u != user }); index >= 0 {
		_, holder := compute.SplitObjectKey(address.Status.Users[index])
		return nil, failf("address %q is in use by instance %q", address.Spec.Name, holder)
	}
	if !address.DeletionTimestamp.IsZero() {
		return nil, failf("address %q is being deleted", address.Spec.Name)
	}
	if len(address.Status.Users) == 0 {
		address.Status.Users = []string{user}
		if err := r.Client.Status().Update(ctx, address); err != nil {
			return nil, err
		}
	}
	return address, nil
}

// floatingIP maps an external address to the internal address of an instance, and publishes
// the external IP once the mapping is in force.
func (r *InstanceReconciler) floatingIP(ctx context.Context, instance *v1alpha1.ComputeInstance, address, ip string) (string, error) {
	if instance.Status.NetworkIP == "" {
		// An instance that never ran has no internal address to map yet.
		return "", nil
	}
	rule := &kubeovn.IptablesFIPRule{ObjectMeta: metav1.ObjectMeta{Name: backendName(instance)}}
	err := ensure(ctx, r.Client, instance, rule, func() {
		rule.Spec.EIP, rule.Spec.InternalIP = address, instance.Status.NetworkIP
	})
	if err != nil {
		return "", err
	}
	if !rule.Status.Ready {
		instance.Status.ExternalIP = ""
		return "the external address to be mapped to the instance", nil
	}
	instance.Status.ExternalIP = ip
	return "", nil
}

// releaseExternalAccess lets go of what the instance holds besides the backend address it
// keeps, if any: the floating IP rule when it maps another address, the ephemeral address when
// it is not the one kept, and the static addresses it no longer names. It reports what it
// still waits for.
func (r *InstanceReconciler) releaseExternalAccess(ctx context.Context, instance *v1alpha1.ComputeInstance, keep string) (string, error) {
	mapsKept := func(object client.Object) bool {
		return keep != "" && object.(*kubeovn.IptablesFIPRule).Spec.EIP == keep
	}
	rulesGone, err := removeOwned(ctx, r.Client, instance, &kubeovn.IptablesFIPRuleList{}, mapsKept)
	if err != nil {
		return "", err
	}
	if !rulesGone {
		return "the removal of the external address mapping", nil
	}
	if keep == "" {
		instance.Status.ExternalIP = ""
	}
	addressesGone, err := removeOwned(ctx, r.Client, instance, &kubeovn.IptablesEIPList{}, func(object client.Object) bool {
		return object.GetName() == keep
	})
	if err != nil {
		return "", err
	}
	if !addressesGone {
		return "the release of the external address", nil
	}
	named := ""
	if config := accessConfigOf(instance); config != nil && instance.DeletionTimestamp.IsZero() {
		named = config.NatIP
	}
	return "", r.releaseAddresses(ctx, instance, named)
}

// releaseAddresses removes the instance from the users of the static addresses of its project
// that do not hold the IP it names, if any.
func (r *InstanceReconciler) releaseAddresses(ctx context.Context, instance *v1alpha1.ComputeInstance, named string) error {
	addresses := &v1alpha1.ComputeAddressList{}
	if err := r.Client.List(ctx, addresses, client.InNamespace(instance.Namespace)); err != nil {
		return err
	}
	user := compute.ObjectKey(instance.Spec.Zone, instance.Spec.Name)
	for i := range addresses.Items {
		address := &addresses.Items[i]
		index := slices.Index(address.Status.Users, user)
		if index < 0 || named != "" && address.Status.Address == named {
			continue
		}
		address.Status.Users = slices.Delete(address.Status.Users, index, index+1)
		// An address that went in the meantime has no user left to remove.
		if err := r.Client.Status().Update(ctx, address); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}
