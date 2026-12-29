package sql

import (
	"cmp"
	"context"
	"slices"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

// Tier is a tier of the catalogue with the regions it is offered in.
type Tier struct {
	domain.Tier
	Regions []string
}

// Flag is a database flag of the catalogue with the versions it applies to.
type Flag struct {
	domain.Flag
	AppliesTo []string
}

// ListTiers returns the tiers instances can take, ordered by name. Every tier is offered in
// every region.
func (s *Service) ListTiers(ctx context.Context, caller auth.Principal, projectID string) ([]Tier, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLInstancesList); err != nil {
		return nil, err
	}
	regions := make([]string, len(s.Topology.Regions))
	for i, region := range s.Topology.Regions {
		regions[i] = region.Name
	}
	slices.Sort(regions)
	tiers := make([]Tier, len(s.Catalog.Tiers))
	for i, tier := range s.Catalog.Tiers {
		tiers[i] = Tier{Tier: tier, Regions: regions}
	}
	slices.SortFunc(tiers, func(a, b Tier) int { return cmp.Compare(a.Name, b.Name) })
	return tiers, nil
}

// ListFlags returns the database flags callers may set, ordered by name: those of one database
// version, or every flag when none is named. The catalogue is the same for every project, so
// any authenticated caller reads it.
func (s *Service) ListFlags(_ context.Context, _ auth.Principal, databaseVersion string) ([]Flag, error) {
	if err := s.backend(); err != nil {
		return nil, err
	}
	known := s.Catalog.Flags
	if databaseVersion != "" {
		known = nil
		if slices.Contains(s.Catalog.Versions, databaseVersion) {
			known = s.Catalog.FlagsFor(databaseVersion)
		}
	}
	flags := make([]Flag, len(known))
	for i, flag := range known {
		appliesTo := flag.Versions
		if len(appliesTo) == 0 {
			appliesTo = s.Catalog.Versions
		}
		flags[i] = Flag{Flag: flag, AppliesTo: appliesTo}
	}
	slices.SortFunc(flags, func(a, b Flag) int { return cmp.Compare(a.Name, b.Name) })
	return flags, nil
}
