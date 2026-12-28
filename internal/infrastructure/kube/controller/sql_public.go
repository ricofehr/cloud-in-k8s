package controller

import (
	"context"
	"fmt"
	"net/netip"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

const (
	// publicInterface is the name the proxy's interface on the external network is given.
	publicInterface = "ext0"
	// publicPurpose names what the external network serves here, in the failures reported.
	publicPurpose = "a public address"
	// ovnProviderSuffix ends a subnet provider that names an OVN attachment: "<name>.<namespace>.ovn".
	ovnProviderSuffix = "ovn"
)

// publicSide is what an instance with a public address needs from the external network, once
// the address is held.
type publicSide struct {
	address netip.Addr
	// network is the address with the prefix length of the external network.
	network netip.Prefix
	gateway netip.Addr
	// attachment is the NetworkAttachmentDefinition of the external network, "<namespace>/<name>".
	attachment string
	// authorized are the sources allowed to connect, as the caller wrote them.
	authorized []string
}

// wantsPublicAddress tells whether an instance is due a public address.
func wantsPublicAddress(instance *v1alpha1.SQLInstance) bool {
	return instance.Spec.Settings.IPConfiguration.IPv4Enabled
}

// publicSideOf gives an instance asking for one the public address it keeps while it asks: a
// reservation in the address management of the external network, which nothing else is handed.
// It says what is still to be waited for; an instance that wants none gets nil.
//
// The external attachment has no address management of its own (Cloud NAT needs it that way),
// so the proxy puts the address on its interface itself: the reservation is what keeps it
// the instance's through the replacement of the pod.
func (r *SQLInstanceReconciler) publicSideOf(ctx context.Context, instance *v1alpha1.SQLInstance) (*publicSide, string, error) {
	if !wantsPublicAddress(instance) {
		return nil, "", nil
	}
	if r.Topology.ExternalSubnet == "" {
		return nil, "", failf("this installation names no external network, which %s needs", publicPurpose)
	}
	reservation := &kubeovn.Vip{ObjectMeta: metav1.ObjectMeta{Name: backendName(instance)}}
	held, err := r.holdsReservation(ctx, instance, reservation)
	if err != nil {
		return nil, "", err
	}
	if !held {
		if err := r.admitPublicAddress(ctx, instance); err != nil {
			return nil, "", err
		}
	}
	err = ensure(ctx, r.Client, instance, reservation, func() { reservation.Spec.Subnet = r.Topology.ExternalSubnet })
	if err != nil {
		return nil, "", err
	}
	if !publicAddressPublished(instance) {
		if waitingFor, err := giveBackHeldIP(ctx, r.Client, reservation, reservation.Status.V4IP, ""); err != nil || waitingFor != "" {
			return nil, waitingFor, err
		}
	}
	if reservation.Status.V4IP == "" {
		return nil, "the public address of the instance", nil
	}
	side, err := r.externalSide(ctx, reservation.Status.V4IP)
	if err != nil {
		return nil, "", failf("%s", err.Error())
	}
	side.authorized = authorizedSources(instance)
	return side, "", nil
}

// publicAddressPublished tells whether the instance reports its public address already, which
// means that nothing else was handed it.
func publicAddressPublished(instance *v1alpha1.SQLInstance) bool {
	for _, address := range instance.Status.IPAddresses {
		if address.Type == sql.AddressPrimary {
			return true
		}
	}
	return false
}

// holdsReservation reads the reservation an instance holds, and reports whether it has one.
func (r *SQLInstanceReconciler) holdsReservation(ctx context.Context, instance *v1alpha1.SQLInstance, reservation *kubeovn.Vip) (bool, error) {
	if err := r.Client.Get(ctx, client.ObjectKeyFromObject(reservation), reservation); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return reservation.Labels[ownerUIDLabel] == string(instance.UID), nil
}

// admitPublicAddress refuses a public address to an instance that would take its project past
// its quota of external addresses in use, counting those of its instances and the public
// addresses of its other SQL instances, or when the external network has none left.
func (r *SQLInstanceReconciler) admitPublicAddress(ctx context.Context, instance *v1alpha1.SQLInstance) error {
	held, err := r.externalAddressesInUse(ctx, instance)
	if err != nil {
		return err
	}
	if err := compute.CheckQuota("external addresses in use", held, r.Topology.EffectiveQuotas().InUseAddresses); err != nil {
		return failf("%s", err.Error())
	}
	return checkExternalSubnet(ctx, r.Client, r.Topology.ExternalSubnet, false, publicPurpose)
}

// externalAddressesInUse counts the external addresses a project holds besides the one of the
// instance: those of its compute instances and the public addresses of its other SQL instances.
func (r *SQLInstanceReconciler) externalAddressesInUse(ctx context.Context, instance *v1alpha1.SQLInstance) (int, error) {
	held := 0
	if r.Topology.InstancesServed() {
		instances := &v1alpha1.ComputeInstanceList{}
		if err := r.Client.List(ctx, instances, client.InNamespace(instance.Namespace)); err != nil {
			return 0, err
		}
		for i := range instances.Items {
			if instances.Items[i].Status.ExternalIP != "" {
				held++
			}
		}
	}
	project, _ := v1alpha1.ProjectOfNamespace(instance.Namespace)
	addresses, err := sqlPublicAddresses(ctx, r.Client, project, instance.UID)
	return held + addresses, err
}

// sqlPublicAddresses counts the public addresses the SQL instances of a project hold, those of the
// instance of a UID left out: the reservations in the address management of the external network.
func sqlPublicAddresses(ctx context.Context, reader client.Reader, projectID string, except types.UID) (int, error) {
	reservations := &kubeovn.VipList{}
	err := reader.List(ctx, reservations, client.MatchingLabels{v1alpha1.ProjectIDLabel: projectID, ownerKindLabel: instanceOwnerKind})
	if err != nil {
		return 0, err
	}
	held := 0
	for i := range reservations.Items {
		if reservations.Items[i].Labels[ownerUIDLabel] != string(except) {
			held++
		}
	}
	return held, nil
}

// externalSide reads where the external network is, and puts the address of an instance in it.
func (r *SQLInstanceReconciler) externalSide(ctx context.Context, address string) (*publicSide, error) {
	external := &kubeovn.Subnet{}
	if err := r.Client.Get(ctx, client.ObjectKey{Name: r.Topology.ExternalSubnet}, external); err != nil {
		return nil, err
	}
	attachment, err := attachmentOf(external.Spec.Provider)
	if err != nil {
		return nil, fmt.Errorf("the external network %q: %w", external.Name, err)
	}
	network, err := netip.ParsePrefix(external.Spec.CIDRBlock)
	if err != nil {
		return nil, fmt.Errorf("the external network %q has no usable range: %w", external.Name, err)
	}
	gateway, err := netip.ParseAddr(external.Spec.Gateway)
	if err != nil {
		return nil, fmt.Errorf("the external network %q has no usable gateway: %w", external.Name, err)
	}
	ip, err := netip.ParseAddr(address)
	if err != nil || !network.Contains(ip) {
		return nil, fmt.Errorf("the external network %q gave address %q, which is not in its range %s", external.Name, address, network)
	}
	return &publicSide{address: ip, network: netip.PrefixFrom(ip, network.Bits()), gateway: gateway, attachment: attachment}, nil
}

// attachmentOf names the NetworkAttachmentDefinition a subnet is attached through, as Kube-OVN
// reads it from the provider of the subnet: "<name>.<namespace>", or "<name>.<namespace>.ovn".
func attachmentOf(provider string) (string, error) {
	fields := strings.Split(provider, ".")
	if len(fields) == 3 && fields[2] == ovnProviderSuffix {
		fields = fields[:2]
	}
	if len(fields) != 2 || fields[0] == "" || fields[1] == "" {
		return "", fmt.Errorf("provider %q names no attachment: it should be <name>.<namespace>", provider)
	}
	return fields[1] + "/" + fields[0], nil
}

// authorizedSources lists the sources an instance lets connect to its public address.
func authorizedSources(instance *v1alpha1.SQLInstance) []string {
	networks := instance.Spec.Settings.IPConfiguration.AuthorizedNetworks
	sources := make([]string, 0, len(networks))
	for _, network := range networks {
		sources = append(sources, network.Value)
	}
	return sources
}

// releasePublicAddress gives the public address of an instance that has none due back to the
// external network, once its proxy no longer uses it: the reservation is what keeps anything else
// from being handed the address while a pod has it on its interface.
func (r *SQLInstanceReconciler) releasePublicAddress(ctx context.Context, instance *v1alpha1.SQLInstance, proxy *appsv1.Deployment) (string, error) {
	if !proxyRolledOut(proxy) {
		return "the proxy to stop using the public address", nil
	}
	gone, err := removeOwned(ctx, r.Client, instance, &kubeovn.VipList{}, nil)
	if err != nil || !gone {
		return "the release of the public address", err
	}
	return "", nil
}

// proxyRolledOut tells whether no pod of an earlier version of the proxy is left: the Deployment
// acted on its latest version and has no pod that is not of it.
func proxyRolledOut(proxy *appsv1.Deployment) bool {
	return proxy.Status.ObservedGeneration >= proxy.Generation && proxy.Status.Replicas == proxy.Status.UpdatedReplicas
}
