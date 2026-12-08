package compute

import (
	"context"
	"slices"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
)

// routerSurroundings is what a router is validated against: the subnetworks and the other
// routers of its project.
type routerSurroundings struct {
	subnetworks []domain.Subnetwork
	routers     []domain.Router
}

func (s *Service) routerSurroundings(ctx context.Context, projectID string) (routerSurroundings, error) {
	subnetworks, err := s.Subnetworks.List(ctx, projectID)
	if err != nil {
		return routerSurroundings{}, err
	}
	routers, err := s.Routers.List(ctx, projectID)
	return routerSurroundings{subnetworks: subnetworks, routers: routers}, err
}

// check validates a router and replaces the references its NATs hold by the names of
// subnetworks of its own network and region.
func (around routerSurroundings) check(router *domain.Router) error {
	if err := router.Validate(); err != nil {
		return err
	}
	for i, nat := range router.NATs {
		for j, reference := range nat.Subnetworks {
			parsed, err := domain.ParseReference(reference, domain.Subnetworks, router.ProjectID, router.Region)
			if err != nil {
				return err
			}
			isReferenced := func(subnetwork domain.Subnetwork) bool {
				return subnetwork.Region == parsed.Region && subnetwork.Name == parsed.Name
			}
			position := slices.IndexFunc(around.subnetworks, isReferenced)
			if position < 0 {
				return apierror.New(apierror.NotFound, "subnetwork %q not found", parsed.Name)
			}
			subnetwork := around.subnetworks[position]
			if subnetwork.Network != router.Network || subnetwork.Region != router.Region {
				return apierror.New(apierror.InvalidArgument,
					"subnetwork %q is not in network %q and region %q of router %q", subnetwork.Name, router.Network, router.Region, router.Name)
			}
			if slices.Contains(router.NATs[i].Subnetworks[:j], subnetwork.Name) {
				return apierror.New(apierror.InvalidArgument, "NAT %q lists subnetwork %q twice", nat.Name, subnetwork.Name)
			}
			if position := slices.Index(router.NATs[i].PrimaryRangeOnly, reference); position >= 0 {
				router.NATs[i].PrimaryRangeOnly[position] = subnetwork.Name
			}
			router.NATs[i].Subnetworks[j] = subnetwork.Name
		}
	}
	return domain.CheckSingleNAT(*router, around.routers)
}

// InsertRouter starts the creation of a router. Its Network field and the subnetworks of its
// NATs hold references in any accepted form.
func (s *Service) InsertRouter(ctx context.Context, caller auth.Principal, router domain.Router) (operation.Ref, error) {
	if err := s.require(ctx, caller, router.ProjectID, iam.PermRoutersCreate); err != nil {
		return operation.Ref{}, err
	}
	if _, err := s.region(router.Region); err != nil {
		return operation.Ref{}, err
	}
	network, err := s.network(ctx, router.ProjectID, router.Network)
	if err != nil {
		return operation.Ref{}, err
	}
	router.Network = network.Name
	surroundings, err := s.routerSurroundings(ctx, router.ProjectID)
	if err != nil {
		return operation.Ref{}, err
	}
	if err := domain.CheckQuota("routers", len(surroundings.routers), s.Topology.EffectiveQuotas().Routers); err != nil {
		return operation.Ref{}, err
	}
	if err := surroundings.check(&router); err != nil {
		return operation.Ref{}, err
	}
	id, err := s.NewID()
	if err != nil {
		return operation.Ref{}, err
	}
	router.ID = id
	created, err := s.Routers.Create(ctx, router)
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbCreate, KindRouter, created.Meta, created.Region), nil
}

// GetRouter returns a router.
func (s *Service) GetRouter(ctx context.Context, caller auth.Principal, projectID, region, name string) (domain.Router, error) {
	if err := s.require(ctx, caller, projectID, iam.PermRoutersGet); err != nil {
		return domain.Router{}, err
	}
	if _, err := s.region(region); err != nil {
		return domain.Router{}, err
	}
	return s.Routers.Get(ctx, projectID, region, name)
}

// ListRouters returns the routers of a project in one region, ordered by name.
func (s *Service) ListRouters(ctx context.Context, caller auth.Principal, projectID, region string) ([]domain.Router, error) {
	if err := s.require(ctx, caller, projectID, iam.PermRoutersList); err != nil {
		return nil, err
	}
	if _, err := s.region(region); err != nil {
		return nil, err
	}
	all, err := s.Routers.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	routers := []domain.Router{}
	for _, router := range all {
		if router.Region == region {
			routers = append(routers, router)
		}
	}
	sortByName(routers, func(n domain.Router) string { return n.Name })
	return routers, nil
}

// ChangeRouter applies change to a router and starts putting the result in force. The change
// may rewrite the description, the BGP settings and the NATs.
func (s *Service) ChangeRouter(ctx context.Context, caller auth.Principal, projectID, region, name string, change func(*domain.Router)) (operation.Ref, error) {
	if err := s.require(ctx, caller, projectID, iam.PermRoutersUpdate); err != nil {
		return operation.Ref{}, err
	}
	surroundings, err := s.routerSurroundings(ctx, projectID)
	if err != nil {
		return operation.Ref{}, err
	}
	updated, err := s.Routers.Update(ctx, projectID, region, name, func(router *domain.Router) error {
		before := *router
		change(router)
		description, bgp, nats := router.Description, router.BGP, router.NATs
		if router.Network != "" && router.Network != before.Network {
			reference, err := domain.ParseReference(router.Network, domain.Networks, projectID, "")
			if err != nil {
				return err
			}
			if reference.Name != before.Network {
				return apierror.New(apierror.InvalidArgument, "the network of a router cannot be changed")
			}
		}
		*router = before
		router.Description, router.BGP, router.NATs = description, bgp, nats
		return surroundings.check(router)
	})
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbUpdate, KindRouter, updated.Meta, region), nil
}

// DeleteRouter starts the deletion of a router and of its NAT.
func (s *Service) DeleteRouter(ctx context.Context, caller auth.Principal, projectID, region, name string) (operation.Ref, error) {
	if err := s.require(ctx, caller, projectID, iam.PermRoutersDelete); err != nil {
		return operation.Ref{}, err
	}
	router, err := s.Routers.Get(ctx, projectID, region, name)
	if err != nil {
		return operation.Ref{}, err
	}
	if err := s.Routers.Delete(ctx, projectID, region, name); err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbDelete, KindRouter, router.Meta, region), nil
}
