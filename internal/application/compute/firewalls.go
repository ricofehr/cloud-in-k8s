package compute

import (
	"context"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
)

// siblingRules returns, among the rules of a project, those of a network other than the one
// named except.
func siblingRules(all []domain.Firewall, network, except string) []domain.Firewall {
	var rules []domain.Firewall
	for _, rule := range all {
		if rule.Network == network && rule.Name != except {
			rules = append(rules, rule)
		}
	}
	return rules
}

// InsertFirewall starts the creation of a firewall rule. Its Network field holds a reference
// in any accepted form.
func (s *Service) InsertFirewall(ctx context.Context, caller auth.Principal, firewall domain.Firewall) (operation.Ref, error) {
	if err := s.require(ctx, caller, firewall.ProjectID, iam.PermFirewallsCreate, iam.PermNetworksUpdatePolicy); err != nil {
		return operation.Ref{}, err
	}
	if firewall.Network == "" {
		return operation.Ref{}, apierror.New(apierror.NotFound,
			"the rule names no network and project %q has no default network", firewall.ProjectID)
	}
	network, err := s.network(ctx, firewall.ProjectID, firewall.Network)
	if err != nil {
		return operation.Ref{}, err
	}
	firewall.Network = network.Name
	if err := firewall.Normalize(); err != nil {
		return operation.Ref{}, err
	}
	all, err := s.Firewalls.List(ctx, firewall.ProjectID)
	if err != nil {
		return operation.Ref{}, err
	}
	if err := domain.CheckQuota("firewall rules", len(all), s.Topology.EffectiveQuotas().Firewalls); err != nil {
		return operation.Ref{}, err
	}
	if err := domain.CheckNetworkRules(append(siblingRules(all, network.Name, firewall.Name), firewall)); err != nil {
		return operation.Ref{}, err
	}
	id, err := s.NewID()
	if err != nil {
		return operation.Ref{}, err
	}
	firewall.ID = id
	created, err := s.Firewalls.Create(ctx, firewall)
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbCreate, KindFirewall, created.Meta, ""), nil
}

// GetFirewall returns a firewall rule.
func (s *Service) GetFirewall(ctx context.Context, caller auth.Principal, projectID, name string) (domain.Firewall, error) {
	if err := s.require(ctx, caller, projectID, iam.PermFirewallsGet); err != nil {
		return domain.Firewall{}, err
	}
	return s.Firewalls.Get(ctx, projectID, "", name)
}

// ListFirewalls returns the firewall rules of a project, ordered by name.
func (s *Service) ListFirewalls(ctx context.Context, caller auth.Principal, projectID string) ([]domain.Firewall, error) {
	if err := s.require(ctx, caller, projectID, iam.PermFirewallsList); err != nil {
		return nil, err
	}
	firewalls, err := s.Firewalls.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	sortByName(firewalls, func(n domain.Firewall) string { return n.Name })
	return firewalls, nil
}

// ChangeFirewall applies change to a firewall rule and starts putting the result in force.
// The change may rewrite any field but the name and the network; when it sets the Network
// field, that reference must designate the rule's own network.
func (s *Service) ChangeFirewall(ctx context.Context, caller auth.Principal, projectID, name string, change func(*domain.Firewall)) (operation.Ref, error) {
	if err := s.require(ctx, caller, projectID, iam.PermFirewallsUpdate, iam.PermNetworksUpdatePolicy); err != nil {
		return operation.Ref{}, err
	}
	current, err := s.Firewalls.Get(ctx, projectID, "", name)
	if err != nil {
		return operation.Ref{}, err
	}
	all, err := s.Firewalls.List(ctx, projectID)
	if err != nil {
		return operation.Ref{}, err
	}
	siblings := siblingRules(all, current.Network, name)
	updated, err := s.Firewalls.Update(ctx, projectID, "", name, func(firewall *domain.Firewall) error {
		meta, network := firewall.Meta, firewall.Network
		change(firewall)
		description := firewall.Description
		firewall.Meta = meta
		firewall.Description = description
		if firewall.Network == "" {
			firewall.Network = network
		}
		if firewall.Network != network {
			reference, err := domain.ParseReference(firewall.Network, domain.Networks, projectID, "")
			if err != nil {
				return err
			}
			if reference.Name != network {
				return apierror.New(apierror.InvalidArgument, "the network of a firewall rule cannot be changed")
			}
			firewall.Network = network
		}
		if err := firewall.Normalize(); err != nil {
			return err
		}
		return domain.CheckNetworkRules(append(siblings, *firewall))
	})
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbUpdate, KindFirewall, updated.Meta, ""), nil
}

// DeleteFirewall starts the deletion of a firewall rule.
func (s *Service) DeleteFirewall(ctx context.Context, caller auth.Principal, projectID, name string) (operation.Ref, error) {
	if err := s.require(ctx, caller, projectID, iam.PermFirewallsDelete, iam.PermNetworksUpdatePolicy); err != nil {
		return operation.Ref{}, err
	}
	firewall, err := s.Firewalls.Get(ctx, projectID, "", name)
	if err != nil {
		return operation.Ref{}, err
	}
	if err := s.Firewalls.Delete(ctx, projectID, "", name); err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbDelete, KindFirewall, firewall.Meta, ""), nil
}
