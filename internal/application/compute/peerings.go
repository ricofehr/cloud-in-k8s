package compute

import (
	"context"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
)

// KindConnection is the target kind written into the operations that remove a peering.
const KindConnection = "ServiceNetworkingConnection"

// ConnectionsByNetwork returns the Service Networking connections of a project by network. It
// is for callers already allowed to read those networks, whose representation lists their
// peerings.
func (s *Service) ConnectionsByNetwork(ctx context.Context, projectID string) (map[string]servicenetworking.Connection, error) {
	connections, err := s.Connections.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	byNetwork := make(map[string]servicenetworking.Connection, len(connections))
	for _, connection := range connections {
		if !connection.Deleting {
			byNetwork[connection.Network] = connection
		}
	}
	return byNetwork, nil
}

// ProducerSubnetworksOf returns the names of the producer subnetworks of a connection.
func (s *Service) ProducerSubnetworksOf(ctx context.Context, projectID, connection string) ([]servicenetworking.ProducerSubnetwork, error) {
	all, err := s.ProducerSubnetworks.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	var blocks []servicenetworking.ProducerSubnetwork
	for _, block := range all {
		if block.Connection == connection {
			blocks = append(blocks, block)
		}
	}
	return blocks, nil
}

// DeleteConnection starts the removal of the connection of a network, refused while producers
// hold blocks of it. The caller's permission is checked by the caller of this method.
func (s *Service) DeleteConnection(ctx context.Context, projectID, network string) (operation.Ref, error) {
	connection, err := s.Connections.Get(ctx, projectID, "", network)
	if err != nil {
		return operation.Ref{}, err
	}
	blocks, err := s.ProducerSubnetworksOf(ctx, projectID, network)
	if err != nil {
		return operation.Ref{}, err
	}
	names := make([]string, 0, len(blocks))
	for _, block := range blocks {
		names = append(names, block.Name)
	}
	if err := servicenetworking.CheckDelete(names); err != nil {
		return operation.Ref{}, err
	}
	if err := s.Connections.Delete(ctx, projectID, "", network); err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbDelete, KindConnection, connection.Meta, ""), nil
}

// RemovePeering starts the removal of a peering of a network: the only one is the peering of
// its Service Networking connection, which goes with it.
func (s *Service) RemovePeering(ctx context.Context, caller auth.Principal, projectID, network, peering string) (operation.Ref, error) {
	if err := s.require(ctx, caller, projectID, iam.PermNetworksRemovePeering); err != nil {
		return operation.Ref{}, err
	}
	if _, err := s.Networks.Get(ctx, projectID, "", network); err != nil {
		return operation.Ref{}, err
	}
	unknown := apierror.New(apierror.InvalidArgument, "network %q has no peering %q", network, peering)
	if peering != servicenetworking.PeeringName {
		return operation.Ref{}, unknown
	}
	connection, err := s.Connections.Get(ctx, projectID, "", network)
	if apierror.Is(err, apierror.NotFound) || err == nil && connection.Deleting {
		return operation.Ref{}, unknown
	}
	if err != nil {
		return operation.Ref{}, err
	}
	return s.DeleteConnection(ctx, projectID, network)
}

// AddPeering answers that peering between networks is not implemented.
func (s *Service) AddPeering(ctx context.Context, caller auth.Principal, projectID string) error {
	if err := s.require(ctx, caller, projectID, iam.PermNetworksAddPeering); err != nil {
		return err
	}
	return apierror.New(apierror.Unimplemented, "VPC peering between networks is not supported by this platform: only private services access peers a network")
}

// UpdatePeering answers that changing a peering, its custom route exchange included, is not
// implemented.
func (s *Service) UpdatePeering(ctx context.Context, caller auth.Principal, projectID string) error {
	if err := s.require(ctx, caller, projectID, iam.PermNetworksUpdatePeering); err != nil {
		return err
	}
	return apierror.New(apierror.Unimplemented, "custom route exchange and other changes to a peering are not supported by this platform")
}
