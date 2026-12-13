package iam

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const (
	// reservedIDPrefix starts no workforce pool or provider id: Google keeps it for itself.
	reservedIDPrefix = "gcp-"

	// MinSessionDuration, MaxSessionDuration and DefaultSessionDuration bound how long an access
	// token obtained through a pool lasts.
	MinSessionDuration     = 15 * time.Minute
	MaxSessionDuration     = 12 * time.Hour
	DefaultSessionDuration = time.Hour

	maxWorkforceDisplayNameLength = 32
	maxIssuerURILength            = 2048
	maxClientIDLength             = 256
	maxJWKSLength                 = 32 * 1024

	// Keys of an attribute mapping.
	MappingSubject     = "google.subject"
	MappingGroups      = "google.groups"
	MappingDisplayName = "google.display_name"
	mappingAttribute   = "attribute."
	// assertionPrefix starts every value of an attribute mapping: the claim it selects.
	assertionPrefix = "assertion."
	// providersSegment separates a pool from one of its providers in a resource name.
	providersSegment = "/providers/"

	// Web sign-in settings a provider stores as Google names them.
	ResponseTypeIDToken               = "ID_TOKEN"
	ResponseTypeCode                  = "CODE"
	AssertionClaimsOnlyIDToken        = "ONLY_ID_TOKEN_CLAIMS"
	AssertionClaimsMergeUserInfoClaim = "MERGE_USER_INFO_OVER_ID_TOKEN_CLAIMS"
)

var (
	workforceProviderIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,30}[a-z0-9]$`)
	organizationParentPattern  = regexp.MustCompile(`^organizations/[0-9]{1,19}$`)
	claimNamePattern           = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

// WorkforcePool groups the people of one identity provider, or of several, under one
// organization. Its UID tells it apart from a pool of the same id deleted before: bindings and
// tokens are pinned to it.
type WorkforcePool struct {
	ID string
	// Parent is the organization the pool belongs to, "organizations/<id>".
	Parent          string
	DisplayName     string
	Description     string
	Disabled        bool
	SessionDuration time.Duration
	// Declared marks a pool the installation declares: it is read-only through the API.
	Declared bool
	UID      string
}

// Normalize applies the default session duration and checks the caller-provided fields.
func (p *WorkforcePool) Normalize() error {
	if !ValidWorkforcePoolID(p.ID) {
		return apierror.New(apierror.InvalidArgument,
			"workforce pool id %q must be 6 to 63 lowercase letters, digits or hyphens, start with a letter, not end with a hyphen and not start with %q",
			p.ID, reservedIDPrefix)
	}
	if !organizationParentPattern.MatchString(p.Parent) {
		return apierror.New(apierror.InvalidArgument, "parent %q must be organizations/<organization id>", p.Parent)
	}
	if p.SessionDuration == 0 {
		p.SessionDuration = DefaultSessionDuration
	}
	if p.SessionDuration < MinSessionDuration || p.SessionDuration > MaxSessionDuration {
		return apierror.New(apierror.InvalidArgument, "session duration %s must be between %s and %s",
			p.SessionDuration, MinSessionDuration, MaxSessionDuration)
	}
	return validateLabels(p.DisplayName, p.Description)
}

// ValidWorkforceProviderID reports whether an id follows Google's rules for workforce pool
// providers: 4 to 32 lowercase letters, digits or hyphens, starting and ending with a letter or
// a digit, and not starting with the reserved "gcp-".
func ValidWorkforceProviderID(id string) bool {
	return workforceProviderIDPattern.MatchString(id) && !strings.HasPrefix(id, reservedIDPrefix)
}

// WorkforceProviderAudience is the audience by which a client names a provider in a token
// exchange.
func WorkforceProviderAudience(pool, provider string) string {
	return "//" + workforcePoolsPath + pool + providersSegment + provider
}

// ParseWorkforceProviderAudience splits the audience of a token exchange into the pool and the
// provider it names, provided it names a workforce pool provider.
func ParseWorkforceProviderAudience(audience string) (pool, provider string, ok bool) {
	rest, found := strings.CutPrefix(audience, "//"+workforcePoolsPath)
	if !found {
		return "", "", false
	}
	pool, provider, found = strings.Cut(rest, providersSegment)
	if !found || !ValidWorkforcePoolID(pool) || !ValidWorkforceProviderID(provider) {
		return "", "", false
	}
	return pool, provider, true
}

// WorkforcePoolProvider is an OpenID Connect identity provider whose ID tokens buy access
// tokens of its pool.
type WorkforcePoolProvider struct {
	Pool        string
	ID          string
	DisplayName string
	Description string
	Disabled    bool
	// IssuerURI is the issuer of the ID tokens, and where their keys are published.
	IssuerURI string
	// ClientID is the audience the ID tokens must carry.
	ClientID string
	// JWKS holds the provider's signing keys inline, as a JSON Web Key Set; empty when they are
	// fetched from the issuer.
	JWKS string
	// AttributeMapping maps "google.subject", "google.groups", "google.display_name" and
	// "attribute.<name>" each to one claim of the ID token, "assertion.<claim>".
	AttributeMapping map[string]string
	// WebSSOResponseType and WebSSOAssertionClaimsBehavior are the web sign-in settings, stored
	// as written.
	WebSSOResponseType            string
	WebSSOAssertionClaimsBehavior string
	// IsSAML, HasAttributeCondition and HasClientSecret record that the caller asked for what the
	// platform does not serve: a SAML provider, an attribute condition, a client secret.
	IsSAML                bool
	HasAttributeCondition bool
	HasClientSecret       bool
	// Declared marks a provider the installation declares: it is read-only through the API.
	Declared bool
	// UID tells the provider apart from a provider of the same id deleted before: tokens are
	// pinned to it.
	UID string
	// PoolUID is the UID of the pool the provider was created in.
	PoolUID string
}

// BelongsTo reports whether the provider was created in this very pool, and not in an earlier
// pool of the same id: a provider left over from a deleted pool serves no pool created again.
func (p WorkforcePoolProvider) BelongsTo(pool WorkforcePool) bool {
	return p.Pool == pool.ID && pool.UID != "" && p.PoolUID == pool.UID
}

// Normalize checks the caller-provided fields of a provider.
func (p *WorkforcePoolProvider) Normalize() error {
	if err := p.refuseUnserved(); err != nil {
		return err
	}
	if !ValidWorkforcePoolID(p.Pool) {
		return apierror.New(apierror.InvalidArgument, "workforce pool id %q is invalid", p.Pool)
	}
	if !ValidWorkforceProviderID(p.ID) {
		return apierror.New(apierror.InvalidArgument,
			"provider id %q must be 4 to 32 lowercase letters, digits or hyphens, neither starting nor ending with a hyphen, and not start with %q",
			p.ID, reservedIDPrefix)
	}
	if err := validateLabels(p.DisplayName, p.Description); err != nil {
		return err
	}
	if err := validateIssuer(p.IssuerURI); err != nil {
		return err
	}
	if p.ClientID == "" || len(p.ClientID) > maxClientIDLength {
		return apierror.New(apierror.InvalidArgument, "oidc.clientId must hold 1 to %d characters", maxClientIDLength)
	}
	if err := validateJWKS(p.JWKS); err != nil {
		return err
	}
	if err := validateWebSSO(p.WebSSOResponseType, p.WebSSOAssertionClaimsBehavior); err != nil {
		return err
	}
	return validateAttributeMapping(p.AttributeMapping)
}

func (p *WorkforcePoolProvider) refuseUnserved() error {
	switch {
	case p.IsSAML:
		return apierror.New(apierror.InvalidArgument, "saml: only OpenID Connect providers are supported")
	case p.HasAttributeCondition:
		return apierror.New(apierror.InvalidArgument, "attributeCondition: attribute conditions are not supported")
	case p.HasClientSecret:
		return apierror.New(apierror.InvalidArgument, "oidc.clientSecret: client secrets are not supported")
	}
	return nil
}

// validateAttributeMapping checks that a mapping selects one top-level claim for each of the
// keys it accepts, and that it maps the subject.
func validateAttributeMapping(mapping map[string]string) error {
	if _, mapsSubject := mapping[MappingSubject]; !mapsSubject {
		return apierror.New(apierror.InvalidArgument, "attributeMapping must map %s", MappingSubject)
	}
	attributes := 0
	for _, key := range sortedKeys(mapping) {
		if name, isAttribute := strings.CutPrefix(key, mappingAttribute); isAttribute {
			if !attributeNamePattern.MatchString(name) {
				return apierror.New(apierror.InvalidArgument,
					"attributeMapping key %q: an attribute name is 1 to 50 lowercase letters, digits or underscores", key)
			}
			attributes++
		} else if !slices.Contains([]string{MappingSubject, MappingGroups, MappingDisplayName}, key) {
			return apierror.New(apierror.InvalidArgument,
				"attributeMapping key %q is not supported: use %s, %s, %s or attribute.<name>", key, MappingSubject, MappingGroups, MappingDisplayName)
		}
		if _, ok := MappedClaim(mapping[key]); !ok {
			return apierror.New(apierror.InvalidArgument,
				"attributeMapping %q = %q: only assertion.<claim>, naming one top-level claim, is supported", key, mapping[key])
		}
	}
	if attributes > MaxAttributes {
		return apierror.New(apierror.InvalidArgument, "attributeMapping maps at most %d attributes", MaxAttributes)
	}
	return nil
}

// MappedClaim returns the claim an attribute mapping value selects.
func MappedClaim(expression string) (string, bool) {
	claim, ok := strings.CutPrefix(expression, assertionPrefix)
	return claim, ok && claimNamePattern.MatchString(claim)
}

func validateLabels(displayName, description string) error {
	if len(displayName) > maxWorkforceDisplayNameLength {
		return apierror.New(apierror.InvalidArgument, "display name must be at most %d characters", maxWorkforceDisplayNameLength)
	}
	if len(description) > maxDescriptionLength {
		return apierror.New(apierror.InvalidArgument, "description must be at most %d characters", maxDescriptionLength)
	}
	return nil
}

func validateIssuer(issuer string) error {
	parsed, err := url.Parse(issuer)
	if err != nil || len(issuer) > maxIssuerURILength || parsed.Scheme != "https" || parsed.Host == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return apierror.New(apierror.InvalidArgument,
			"oidc.issuerUri %q must be an https URL of at most %d characters, without credentials, query or fragment", issuer, maxIssuerURILength)
	}
	return nil
}

func validateJWKS(jwks string) error {
	if jwks == "" {
		return nil
	}
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if len(jwks) > maxJWKSLength || json.Unmarshal([]byte(jwks), &set) != nil || len(set.Keys) == 0 {
		return apierror.New(apierror.InvalidArgument,
			"oidc.jwksJson must be a JSON Web Key Set holding at least one key, in at most %d bytes", maxJWKSLength)
	}
	return nil
}

func validateWebSSO(responseType, assertionClaimsBehavior string) error {
	if !slices.Contains([]string{"", ResponseTypeIDToken, ResponseTypeCode}, responseType) {
		return apierror.New(apierror.InvalidArgument, "oidc.webSsoConfig.responseType %q is not supported", responseType)
	}
	if !slices.Contains([]string{"", AssertionClaimsOnlyIDToken, AssertionClaimsMergeUserInfoClaim}, assertionClaimsBehavior) {
		return apierror.New(apierror.InvalidArgument, "oidc.webSsoConfig.assertionClaimsBehavior %q is not supported", assertionClaimsBehavior)
	}
	return nil
}
