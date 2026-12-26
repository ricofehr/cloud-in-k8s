package store

import (
	"net/netip"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// NewConnections returns the store of Service Networking connections, each named after its
// network.
func NewConnections(kubeClient client.Client) *Compute[servicenetworking.Connection, *v1alpha1.ServiceNetworkingConnection] {
	return &Compute[servicenetworking.Connection, *v1alpha1.ServiceNetworkingConnection]{
		client: kubeClient, label: "connection",
		newObject: func() *v1alpha1.ServiceNetworkingConnection { return &v1alpha1.ServiceNetworkingConnection{} },
		newList:   func() client.ObjectList { return &v1alpha1.ServiceNetworkingConnectionList{} },
		region:    func(servicenetworking.Connection) string { return "" },
		meta:      func(connection *servicenetworking.Connection) *domain.Meta { return &connection.Meta },
		status: func(object *v1alpha1.ServiceNetworkingConnection) v1alpha1.ComputeStatus {
			return object.Status.ComputeStatus
		},
		write: func(connection servicenetworking.Connection, object *v1alpha1.ServiceNetworkingConnection) {
			object.Spec = v1alpha1.ServiceNetworkingConnectionSpec{
				Service: servicenetworking.ServiceName, ReservedPeeringRanges: connection.ReservedRanges,
			}
		},
		read: func(object *v1alpha1.ServiceNetworkingConnection) servicenetworking.Connection {
			return servicenetworking.Connection{Network: object.Name, ReservedRanges: object.Spec.ReservedPeeringRanges}
		},
	}
}

// blockOwnerDeletion keeps an owner of a producer subnetwork until the subnetwork is gone.
var blockOwnerDeletion = true

// NewProducerSubnetworks returns the store of producer subnetworks, each owned by the platform
// resource that took it, so that it goes with that resource.
func NewProducerSubnetworks(kubeClient client.Client) *Compute[servicenetworking.ProducerSubnetwork, *v1alpha1.ProducerSubnetwork] {
	return &Compute[servicenetworking.ProducerSubnetwork, *v1alpha1.ProducerSubnetwork]{
		client: kubeClient, label: "producer subnetwork",
		newObject: func() *v1alpha1.ProducerSubnetwork { return &v1alpha1.ProducerSubnetwork{} },
		newList:   func() client.ObjectList { return &v1alpha1.ProducerSubnetworkList{} },
		region:    func(servicenetworking.ProducerSubnetwork) string { return "" },
		meta:      func(block *servicenetworking.ProducerSubnetwork) *domain.Meta { return &block.Meta },
		status:    func(object *v1alpha1.ProducerSubnetwork) v1alpha1.ComputeStatus { return object.Status.ComputeStatus },
		write: func(block servicenetworking.ProducerSubnetwork, object *v1alpha1.ProducerSubnetwork) {
			object.Spec = v1alpha1.ProducerSubnetworkSpec{
				Connection: block.Connection, Region: block.Region, Range: block.Request.Range,
				PrefixLength: int32(block.Request.PrefixLength), //nolint:gosec // The prefix length is between 8 and 29.
			}
			if block.Owner.UID != "" {
				object.OwnerReferences = []metav1.OwnerReference{{
					APIVersion: v1alpha1.GroupVersion.String(), Kind: block.Owner.Kind, Name: block.Owner.Name,
					UID: types.UID(block.Owner.UID), BlockOwnerDeletion: &blockOwnerDeletion,
				}}
			}
		},
		read: ProducerSubnetworkFromObject,
	}
}

// ProducerSubnetworkFromObject builds a producer subnetwork from its custom resource, name and
// project excepted.
func ProducerSubnetworkFromObject(object *v1alpha1.ProducerSubnetwork) servicenetworking.ProducerSubnetwork {
	block := servicenetworking.ProducerSubnetwork{
		Connection: object.Spec.Connection, Region: object.Spec.Region,
		Request: servicenetworking.BlockRequest{PrefixLength: int(object.Spec.PrefixLength), Range: object.Spec.Range},
		Range:   object.Status.Range,
	}
	if owners := object.OwnerReferences; len(owners) > 0 {
		block.Owner = servicenetworking.Owner{Kind: owners[0].Kind, Name: owners[0].Name, UID: string(owners[0].UID)}
	}
	block.Block, _ = netip.ParsePrefix(object.Status.CIDR)
	block.Gateway, _ = netip.ParseAddr(object.Status.Gateway)
	if object.Status.Attachment != "" {
		block.Attachment = object.Namespace + "/" + object.Status.Attachment
	}
	return block
}
