package controller

import (
	"context"
	"net/netip"
	"slices"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubeovn"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// consumerPeering is what the VPC of a network holds for the connection of the network: the
// peering with the producer VPC, and the routes to the reserved ranges through it.
type consumerPeering struct {
	peerings []kubeovn.VpcPeering
	routes   []kubeovn.StaticRoute
	// ranges are the reserved ranges routed to the producer, which the NAT policies of the
	// network must let through like its own subnetworks.
	ranges []string
}

// peeringOf reads the connection of a network: none while it has none, or while it is deleted
// or its producer VPC does not exist yet.
func (r *NetworkReconciler) peeringOf(ctx context.Context, network *v1alpha1.ComputeNetwork) (consumerPeering, error) {
	connection := &v1alpha1.ServiceNetworkingConnection{}
	if err := r.Client.Get(ctx, client.ObjectKeyFromObject(network), connection); err != nil {
		return consumerPeering{}, client.IgnoreNotFound(err)
	}
	consumerEnd, producerEnd, held := connectionLink(r.Topology, connection)
	if !connection.DeletionTimestamp.IsZero() || connection.Status.ProducerNetwork == "" || !held {
		return consumerPeering{}, nil
	}
	peering := consumerPeering{peerings: []kubeovn.VpcPeering{{RemoteVpc: connection.Status.ProducerNetwork, LocalConnectIP: consumerEnd}}}
	for _, name := range connection.Spec.ReservedPeeringRanges {
		address := &v1alpha1.ComputeGlobalAddress{}
		err := r.Client.Get(ctx, client.ObjectKey{Namespace: network.Namespace, Name: name}, address)
		if client.IgnoreNotFound(err) != nil {
			return consumerPeering{}, err
		}
		first, parseErr := netip.ParseAddr(address.Status.Address)
		if err != nil || parseErr != nil || address.Spec.Network != network.Name {
			continue
		}
		block := netip.PrefixFrom(first, int(address.Spec.PrefixLength)).String()
		peering.ranges = append(peering.ranges, block)
		peering.routes = append(peering.routes, kubeovn.StaticRoute{CIDR: block, NextHopIP: hostOf(producerEnd), Policy: kubeovn.RoutePolicyDestination})
	}
	slices.Sort(peering.ranges)
	slices.SortFunc(peering.routes, func(a, b kubeovn.StaticRoute) int { return strings.Compare(a.CIDR, b.CIDR) })
	return peering, nil
}

// linkLocal holds every block the peering links may take theirs from: the routes through it are
// the peering's, whichever block the installation used when it wrote them.
var linkLocal = netip.MustParsePrefix("169.254.0.0/16")

// writePeering brings the peering and its routes on the VPC of a network to what its
// connection asks, leaving the other routes as they are.
func (r *NetworkReconciler) writePeering(ctx context.Context, network *v1alpha1.ComputeNetwork, peering consumerPeering) error {
	return r.patchRoutes(ctx, network, func(vpc *kubeovn.Vpc) {
		routes := slices.DeleteFunc(slices.Clone(vpc.Spec.StaticRoutes), func(route kubeovn.StaticRoute) bool {
			hop, err := netip.ParseAddr(route.NextHopIP)
			return err == nil && linkLocal.Contains(hop)
		})
		vpc.Spec.StaticRoutes = append(routes, peering.routes...)
		vpc.Spec.VpcPeerings = peering.peerings
	})
}
