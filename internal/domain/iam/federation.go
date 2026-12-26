package iam

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// DefaultOrganizationID is the organization of an installation that states none.
const DefaultOrganizationID = "0"

var organizationIDPattern = regexp.MustCompile(`^[0-9]{1,19}$`)

// Federation is what an installation states about workforce identity federation: the one
// organization every workforce pool belongs to, the issuers whose signing keys the gateway may
// fetch, the pools and providers it declares and the members it makes platform administrators.
// A provider of an issuer that is neither allowed nor declared must carry its keys inline.
type Federation struct {
	OrganizationID string
	// OrganizationDisplayName is the display name the installation gives its organization;
	// empty when it states none.
	OrganizationDisplayName string
	AllowedIssuers          []string
	// Pools are the workforce pools the installation declares, each with its providers. They are
	// kept as declared at every install and upgrade, and are read-only through the API.
	Pools []DeclaredWorkforcePool
	// Administrators are the "principal://" and "principalSet://" members of declared pools that
	// hold the platform-wide administrator roles.
	Administrators []string
	// Stated says that the configuration holds the federation section, possibly empty. A
	// configuration written before federation existed states none: it declares nothing, and must
	// not be taken for one that declares no pool and no administrator.
	Stated bool
}

// DeclaredWorkforcePool is a workforce pool the installation declares, with its providers.
type DeclaredWorkforcePool struct {
	Pool      WorkforcePool
	Providers []WorkforcePoolProvider
}

// federationFile is the part of the installation's configuration file that concerns
// federation; the rest of the file is read by others.
type federationFile struct {
	Organization struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName"`
	} `json:"organization"`
	// Federation is nil when the file holds no federation section.
	Federation *federationSection `json:"federation"`
}

type federationSection struct {
	AllowedIssuers []string            `json:"allowedIssuers"`
	WorkforcePools []declaredPoolEntry `json:"workforcePools"`
	Administrators []string            `json:"administrators"`
}

type declaredPoolEntry struct {
	ID              string                  `json:"id"`
	DisplayName     string                  `json:"displayName"`
	Description     string                  `json:"description"`
	SessionDuration string                  `json:"sessionDuration"`
	Disabled        bool                    `json:"disabled"`
	Providers       []declaredProviderEntry `json:"providers"`
}

type declaredProviderEntry struct {
	ID               string            `json:"id"`
	IssuerURI        string            `json:"issuerUri"`
	ClientID         string            `json:"clientId"`
	AttributeMapping map[string]string `json:"attributeMapping"`
	JWKS             string            `json:"jwksJson"`
	Disabled         bool              `json:"disabled"`
}

// ParseFederation reads the federation settings of the installation's configuration file. A
// file without the federation section declares nothing and says so in Stated.
func ParseFederation(raw []byte) (Federation, error) {
	var file federationFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return Federation{}, fmt.Errorf("the configuration is not valid JSON: %w", err)
	}
	federation := Federation{
		OrganizationID: file.Organization.ID, OrganizationDisplayName: file.Organization.DisplayName, Stated: file.Federation != nil,
	}
	if federation.OrganizationID == "" {
		federation.OrganizationID = DefaultOrganizationID
	}
	section := file.Federation
	if section == nil {
		section = &federationSection{}
	}
	federation.AllowedIssuers, federation.Administrators = section.AllowedIssuers, section.Administrators
	for _, entry := range section.WorkforcePools {
		pool, err := entry.declared()
		if err != nil {
			return Federation{}, err
		}
		federation.Pools = append(federation.Pools, pool)
	}
	return federation, federation.Validate()
}

func (e declaredPoolEntry) declared() (DeclaredWorkforcePool, error) {
	var duration time.Duration
	if e.SessionDuration != "" {
		parsed, err := time.ParseDuration(e.SessionDuration)
		if err != nil {
			return DeclaredWorkforcePool{}, fmt.Errorf(
				"federation.workforcePools: pool %q: sessionDuration %q is not a duration such as 3600s", e.ID, e.SessionDuration)
		}
		duration = parsed
	}
	declared := DeclaredWorkforcePool{Pool: WorkforcePool{
		ID: e.ID, DisplayName: e.DisplayName, Description: e.Description, Disabled: e.Disabled,
		SessionDuration: duration, Declared: true,
	}}
	for _, provider := range e.Providers {
		declared.Providers = append(declared.Providers, WorkforcePoolProvider{
			Pool: e.ID, ID: provider.ID, IssuerURI: provider.IssuerURI, ClientID: provider.ClientID,
			AttributeMapping: provider.AttributeMapping, JWKS: provider.JWKS, Disabled: provider.Disabled, Declared: true,
		})
	}
	return declared, nil
}

// Validate checks the organization id, the allowed issuers, the declared pools and providers,
// and that every administrator is a workforce member of a declared pool.
func (f Federation) Validate() error {
	if !organizationIDPattern.MatchString(f.OrganizationID) {
		return fmt.Errorf("organization.id %q must be 1 to 19 digits", f.OrganizationID)
	}
	for _, issuer := range f.AllowedIssuers {
		if err := validateIssuer(issuer); err != nil {
			return fmt.Errorf("federation.allowedIssuers: %w", err)
		}
	}
	declared := map[string]bool{}
	for _, entry := range f.Pools {
		if err := f.validateDeclared(entry, declared); err != nil {
			return err
		}
	}
	for _, member := range f.Administrators {
		pool, federated := WorkforcePoolOfMember(member)
		if !federated {
			return fmt.Errorf("federation.administrators: %q is not a principal:// or principalSet:// workforce member", member)
		}
		if !declared[pool] {
			return fmt.Errorf("federation.administrators: %q names workforce pool %q, which federation.workforcePools does not declare", member, pool)
		}
	}
	return nil
}

// validateDeclared checks one declared pool and its providers, recording its id in declared.
// The rules are those of the API; the message names the pool and the provider at fault.
func (f Federation) validateDeclared(entry DeclaredWorkforcePool, declared map[string]bool) error {
	pool := entry.Pool
	what := fmt.Sprintf("federation.workforcePools: pool %q", pool.ID)
	if declared[pool.ID] {
		return fmt.Errorf("%s is listed twice", what)
	}
	declared[pool.ID] = true
	pool.Parent = f.Organization()
	if err := pool.Normalize(); err != nil {
		return fmt.Errorf("%s: %s", what, apierror.From(err).Message)
	}
	providers := map[string]bool{}
	for _, provider := range entry.Providers {
		what := fmt.Sprintf("%s: provider %q", what, provider.ID)
		if providers[provider.ID] {
			return fmt.Errorf("%s is listed twice", what)
		}
		providers[provider.ID] = true
		if err := provider.Normalize(); err != nil {
			return fmt.Errorf("%s: %s", what, apierror.From(err).Message)
		}
	}
	return nil
}

// OrganizationIDOrDefault is the id of the installation's organization.
func (f Federation) OrganizationIDOrDefault() string {
	if f.OrganizationID == "" {
		return DefaultOrganizationID
	}
	return f.OrganizationID
}

// Organization is the resource name of the installation's organization, the parent of every
// workforce pool.
func (f Federation) Organization() string {
	return "organizations/" + f.OrganizationIDOrDefault()
}

// IssuerAllowed reports whether the gateway may fetch the signing keys of an issuer. Issuers are
// compared exactly, as ID tokens name them.
func (f Federation) IssuerAllowed(issuer string) bool {
	return slices.Contains(f.AllowedIssuers, issuer)
}
