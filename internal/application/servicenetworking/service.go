// Package servicenetworking holds the use cases of private services access: connecting a
// network to the service producer, and the blocks managed services take for their workloads.
package servicenetworking

import (
	"context"
	"errors"
	"slices"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	computedomain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	rmdomain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
)

// ProjectLookup finds a project by its number, the way Service Networking names networks, and
// by its id.
type ProjectLookup interface {
	ByNumber(ctx context.Context, number int64) (rmdomain.Project, error)
	Get(ctx context.Context, projectID string) (rmdomain.Project, error)
}

// Service implements the Service Networking use cases on top of the Compute stores, which hold
// networks, their ranges, their connections and the producer subnetworks.
type Service struct {
	Compute    *compute.Service
	Projects   ProjectLookup
	Authorizer compute.Authorizer
}

// Operation is a connection operation: the change it tracks, or the failure it ended with when
// the request was decided.
type Operation struct {
	Ref     operation.Ref
	Failure *domain.Failure
}

// Polled is the state of an operation and, once it succeeded, the connection it produced.
type Polled struct {
	State      operation.State
	Connection *Connection
}

// Connection is a connection as the API shows it: by the number of its project.
type Connection struct {
	domain.Connection
	Network domain.NetworkName
}

// resolve reads the network a request names and checks the caller's permissions on its project.
// A project the caller cannot read gets the same answer as one that does not exist.
func (s *Service) resolve(ctx context.Context, caller auth.Principal, service, network string, permissions ...string) (string, domain.NetworkName, error) {
	if err := domain.CheckService(service); err != nil {
		return "", domain.NetworkName{}, err
	}
	name, err := domain.ParseNetwork(network)
	if err != nil {
		return "", domain.NetworkName{}, err
	}
	denied := apierror.New(apierror.PermissionDenied,
		"permission denied on project number %d, or it does not exist", name.ProjectNumber)
	project, err := s.Projects.ByNumber(ctx, name.ProjectNumber)
	if apierror.Is(err, apierror.NotFound) || err == nil && project.State != rmdomain.StateActive {
		return "", domain.NetworkName{}, denied
	}
	if err != nil {
		return "", domain.NetworkName{}, err
	}
	for _, permission := range permissions {
		if err := s.Authorizer.Require(ctx, caller, project.ID, permission); err != nil {
			if apierror.Is(err, apierror.PermissionDenied) {
				return "", domain.NetworkName{}, denied
			}
			return "", domain.NetworkName{}, err
		}
	}
	return project.ID, name, nil
}

// failed returns the operation that ends with failure, for a request about a network.
func failed(projectID, network string, failure *domain.Failure) Operation {
	return Operation{Ref: operation.Ref{Verb: operation.VerbCreate, Kind: compute.KindConnection, Namespace: projectID, Name: network}, Failure: failure}
}

// outcome turns a refusal into the operation it ends, and lets other errors through.
func outcome(projectID, network string, err error) (Operation, error) {
	var failure *domain.Failure
	if errors.As(err, &failure) {
		return failed(projectID, network, failure), nil
	}
	return Operation{}, err
}

// checkRanges fails the operation when a range is no global address of the network.
func (s *Service) checkRanges(ctx context.Context, projectID, network string, ranges []string) error {
	held, err := s.Compute.GlobalRangesOf(ctx, projectID, network)
	if err != nil {
		return err
	}
	for _, name := range ranges {
		if !slices.ContainsFunc(held, func(a computedomain.GlobalAddress) bool { return a.Name == name && !a.Deleting }) {
			return domain.UnknownRange(name)
		}
	}
	return nil
}

// network reads a network a connection is about to depend on.
func (s *Service) network(ctx context.Context, projectID, name string) error {
	network, err := s.Compute.Networks.Get(ctx, projectID, "", name)
	if err == nil && network.Deleting {
		return apierror.New(apierror.FailedPrecondition, "network %q is being deleted", name)
	}
	return err
}

// CreateConnection connects a network to the service producer with the given ranges.
func (s *Service) CreateConnection(ctx context.Context, caller auth.Principal, service, network string, ranges []string) (Operation, error) {
	projectID, name, err := s.resolve(ctx, caller, service, network, iam.PermServiceNetworkingAddPeering, iam.PermGlobalAddressesUse)
	if err != nil {
		return Operation{}, err
	}
	if err := domain.CheckRanges(ranges); err != nil {
		return Operation{}, err
	}
	if err := s.network(ctx, projectID, name.Network); err != nil {
		return Operation{}, err
	}
	existing, err := s.Compute.Connections.Get(ctx, projectID, "", name.Network)
	switch {
	case err == nil && existing.Deleting:
		return Operation{}, apierror.New(apierror.FailedPrecondition, "the connection of network %q is being deleted", name.Network)
	case err == nil:
		if err := domain.CheckCreateAgain(existing, ranges); err != nil {
			return outcome(projectID, name.Network, err)
		}
		return Operation{Ref: connectionRef(operation.VerbUpdate, existing)}, nil
	case !apierror.Is(err, apierror.NotFound):
		return Operation{}, err
	}
	if err := s.checkRanges(ctx, projectID, name.Network, ranges); err != nil {
		return outcome(projectID, name.Network, err)
	}
	created, err := s.Compute.Connections.Create(ctx, domain.Connection{
		Meta: metaOf(projectID, name.Network), Network: name.Network, ReservedRanges: ranges,
	})
	if err != nil {
		return Operation{}, err
	}
	return Operation{Ref: connectionRef(operation.VerbCreate, created)}, nil
}

// ListConnections returns the connections of a network: none or one.
func (s *Service) ListConnections(ctx context.Context, caller auth.Principal, service, network string) ([]Connection, error) {
	projectID, name, err := s.resolve(ctx, caller, service, network, iam.PermServiceNetworkingGet)
	if err != nil {
		return nil, err
	}
	connection, err := s.Compute.Connections.Get(ctx, projectID, "", name.Network)
	if apierror.Is(err, apierror.NotFound) || err == nil && connection.Deleting {
		return []Connection{}, nil
	}
	if err != nil {
		return nil, err
	}
	return []Connection{{Connection: connection, Network: name}}, nil
}

// UpdateConnection replaces the ranges of the connection of a network. Removing a range needs
// force, and is refused while a producer holds a block in it.
func (s *Service) UpdateConnection(ctx context.Context, caller auth.Principal, service, network string, ranges []string, force bool) (Operation, error) {
	projectID, name, err := s.resolve(ctx, caller, service, network, iam.PermServiceNetworkingAddPeering, iam.PermGlobalAddressesUse)
	if err != nil {
		return Operation{}, err
	}
	if err := domain.CheckRanges(ranges); err != nil {
		return Operation{}, err
	}
	existing, err := s.Compute.Connections.Get(ctx, projectID, "", name.Network)
	if err != nil {
		return Operation{}, err
	}
	blocks, err := s.Compute.ProducerSubnetworksOf(ctx, projectID, name.Network)
	if err != nil {
		return Operation{}, err
	}
	used := make([]string, 0, len(blocks))
	for _, block := range blocks {
		used = append(used, block.Range, block.Request.Range)
		if block.Range == "" && block.Request.Range == "" {
			// A block still picking from any range may land in each of them.
			used = append(used, existing.ReservedRanges...)
		}
	}
	if err := domain.CheckRangeChange(existing, ranges, force, used); err != nil {
		return outcome(projectID, name.Network, err)
	}
	if err := s.checkRanges(ctx, projectID, name.Network, ranges); err != nil {
		return outcome(projectID, name.Network, err)
	}
	updated, err := s.Compute.Connections.Update(ctx, projectID, "", name.Network, func(connection *domain.Connection) error {
		connection.ReservedRanges = ranges
		return nil
	})
	if err != nil {
		return Operation{}, err
	}
	return Operation{Ref: connectionRef(operation.VerbUpdate, updated)}, nil
}

// DeleteConnection removes the connection of a network, refused while producers hold blocks of it.
func (s *Service) DeleteConnection(ctx context.Context, caller auth.Principal, service, network string) (Operation, error) {
	projectID, name, err := s.resolve(ctx, caller, service, network, iam.PermServiceNetworkingDeleteConnection)
	if err != nil {
		return Operation{}, err
	}
	ref, err := s.Compute.DeleteConnection(ctx, projectID, name.Network)
	if err != nil {
		return outcome(projectID, name.Network, err)
	}
	return Operation{Ref: ref}, nil
}

// GetOperation polls a connection operation. The caller must be allowed to read the connections
// of the project.
func (s *Service) GetOperation(ctx context.Context, caller auth.Principal, op Operation) (Polled, error) {
	notFound := apierror.New(apierror.NotFound, "operation not found")
	if op.Ref.Kind != compute.KindConnection {
		return Polled{}, notFound
	}
	if err := s.Authorizer.Require(ctx, caller, op.Ref.Namespace, iam.PermServiceNetworkingGet); err != nil {
		return Polled{}, err
	}
	if op.Failure != nil {
		return Polled{State: operation.State{Done: true, Err: op.Failure.Err()}}, nil //nolint:nilerr // The refusal is the operation's outcome, not this call's error.
	}
	connection, err := s.Compute.Connections.Get(ctx, op.Ref.Namespace, "", op.Ref.Name)
	exists := err == nil
	if err != nil && !apierror.Is(err, apierror.NotFound) {
		return Polled{}, err
	}
	snapshot := operation.Snapshot{Exists: exists, UID: connection.UID, Ready: connection.Ready, ObservedGeneration: connection.ObservedGeneration}
	if connection.Failure != "" {
		snapshot.Failure = apierror.New(apierror.FailedPrecondition, "%s", connection.Failure)
	}
	state, err := operation.Derive(op.Ref, snapshot)
	if err != nil {
		return Polled{}, err
	}
	polled := Polled{State: state}
	if state.Done && state.Err == nil && op.Ref.Verb != operation.VerbDelete {
		project, err := s.projectNumber(ctx, op.Ref.Namespace)
		if err != nil {
			return Polled{}, err
		}
		polled.Connection = &Connection{Connection: connection, Network: domain.NetworkName{ProjectNumber: project, Network: connection.Network}}
	}
	return polled, nil
}

func (s *Service) projectNumber(ctx context.Context, projectID string) (int64, error) {
	project, err := s.Projects.Get(ctx, projectID)
	return project.Number, err
}

func metaOf(projectID, network string) computedomain.Meta {
	return computedomain.Meta{ProjectID: projectID, Name: network}
}

func connectionRef(verb operation.Verb, connection domain.Connection) operation.Ref {
	ref := operation.Ref{Verb: verb, Kind: compute.KindConnection, Namespace: connection.ProjectID, Name: connection.Name, UID: connection.UID}
	if verb == operation.VerbUpdate {
		ref.Generation = connection.Generation
	}
	return ref
}
