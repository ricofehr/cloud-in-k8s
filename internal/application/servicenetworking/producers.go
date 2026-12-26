package servicenetworking

import (
	"context"
	"slices"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
)

// Producers is what a managed service of the platform uses to place its workloads on the
// producer side of a connection, without knowing how the platform peers it.
type Producers interface {
	// Take asks for a block of a connection, or returns the one already taken under that name.
	// The block is held once its Block is set; its Failure says why it cannot be.
	Take(ctx context.Context, block domain.ProducerSubnetwork) (domain.ProducerSubnetwork, error)
	// Release gives a block back; releasing a block that is already gone succeeds.
	Release(ctx context.Context, projectID, name string) error
}

var _ Producers = (*Service)(nil)

// Take asks for a block of the connection named by block.Connection, in block.ProjectID.
func (s *Service) Take(ctx context.Context, block domain.ProducerSubnetwork) (domain.ProducerSubnetwork, error) {
	connection, err := s.Compute.Connections.Get(ctx, block.ProjectID, "", block.Connection)
	if apierror.Is(err, apierror.NotFound) || err == nil && connection.Deleting {
		return domain.ProducerSubnetwork{}, apierror.New(apierror.FailedPrecondition,
			"network %q has no private services access connection", block.Connection)
	}
	if err != nil {
		return domain.ProducerSubnetwork{}, err
	}
	if block.Request.Range != "" && !slices.Contains(connection.ReservedRanges, block.Request.Range) {
		return domain.ProducerSubnetwork{}, apierror.New(apierror.InvalidArgument,
			"range %q is not a reserved range of the connection of network %q", block.Request.Range, block.Connection)
	}
	taken, err := s.Compute.ProducerSubnetworks.Create(ctx, block)
	if apierror.Is(err, apierror.AlreadyExists) {
		return s.Compute.ProducerSubnetworks.Get(ctx, block.ProjectID, "", block.Name)
	}
	return taken, err
}

// Release gives a block back.
func (s *Service) Release(ctx context.Context, projectID, name string) error {
	err := s.Compute.ProducerSubnetworks.Delete(ctx, projectID, "", name)
	if apierror.Is(err, apierror.NotFound) {
		return nil
	}
	return err
}
