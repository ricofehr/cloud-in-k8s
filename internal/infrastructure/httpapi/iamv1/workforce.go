package iamv1

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const (
	workforcePoolsName = "locations/global/workforcePools"
	poolType           = "type.googleapis.com/google.iam.admin.v1.WorkforcePool"
	providerType       = "type.googleapis.com/google.iam.admin.v1.WorkforcePoolProvider"
	stateActive        = "ACTIVE"
	stateDeleted       = "DELETED"
)

// matchWorkforcePools routes the paths below locations/global/workforcePools.
func (h *Handler) matchWorkforcePools(method string, rest []string, verb string) endpoint {
	switch {
	case len(rest) == 0 && verb == "":
		return h.matchPoolCollection(method)
	case len(rest) == 1:
		return h.matchPool(method, rest[0], verb)
	case len(rest) == 2 && rest[1] == "providers" && verb == "":
		return h.matchProviderCollection(method, rest[0])
	case len(rest) == 3 && rest[1] == "providers":
		return h.matchProvider(method, rest[0], rest[2], verb)
	case len(rest) == 3 && rest[1] == "operations" && method == http.MethodGet && verb == "":
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return h.getPoolOperation(r, rest[0], rest[2])
		}
	case len(rest) == 5 && rest[1] == "providers" && rest[3] == "operations" && method == http.MethodGet && verb == "":
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return h.getProviderOperation(r, rest[0], rest[2], rest[4])
		}
	}
	return nil
}

func (h *Handler) matchPoolCollection(method string) endpoint {
	switch method {
	case http.MethodGet:
		return h.listPools
	case http.MethodPost:
		return h.createPool
	}
	return nil
}

func (h *Handler) matchPool(method, poolID, verb string) endpoint {
	switch {
	case verb == "" && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.getPool(r, poolID) }
	case verb == "" && method == http.MethodPatch:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.patchPool(w, r, poolID) }
	case verb == "" && method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.deletePool(r, poolID) }
	case verb == "undelete" && method == http.MethodPost:
		return unimplemented("undeleting a workforce pool")
	}
	return nil
}

func (h *Handler) matchProviderCollection(method, poolID string) endpoint {
	switch method {
	case http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.listProviders(r, poolID) }
	case http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.createProvider(w, r, poolID) }
	}
	return nil
}

func (h *Handler) matchProvider(method, poolID, providerID, verb string) endpoint {
	switch {
	case verb == "" && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.getProvider(r, poolID, providerID) }
	case verb == "" && method == http.MethodPatch:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.patchProvider(w, r, poolID, providerID)
		}
	case verb == "" && method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return h.deleteProvider(r, poolID, providerID)
		}
	case verb == "undelete" && method == http.MethodPost:
		return unimplemented("undeleting a workforce pool provider")
	}
	return nil
}

// Rendering.

type workforcePool struct {
	Name            string `json:"name"`
	Parent          string `json:"parent"`
	DisplayName     string `json:"displayName,omitempty"`
	Description     string `json:"description,omitempty"`
	State           string `json:"state"`
	Disabled        bool   `json:"disabled,omitempty"`
	SessionDuration string `json:"sessionDuration,omitempty"`
}

type webSSOConfig struct {
	ResponseType            string `json:"responseType,omitempty"`
	AssertionClaimsBehavior string `json:"assertionClaimsBehavior,omitempty"`
}

type oidcConfig struct {
	IssuerURI    string        `json:"issuerUri"`
	ClientID     string        `json:"clientId"`
	JWKSJSON     string        `json:"jwksJson,omitempty"`
	WebSSOConfig *webSSOConfig `json:"webSsoConfig,omitempty"`
}

type workforceProvider struct {
	Name             string            `json:"name"`
	DisplayName      string            `json:"displayName,omitempty"`
	Description      string            `json:"description,omitempty"`
	State            string            `json:"state"`
	Disabled         bool              `json:"disabled,omitempty"`
	AttributeMapping map[string]string `json:"attributeMapping,omitempty"`
	OIDC             oidcConfig        `json:"oidc"`
}

// typedPool and typedProvider are a resource as the response of an operation, which names
// its type.
type typedPool struct {
	Type string `json:"@type"`
	workforcePool
}

type typedProvider struct {
	Type string `json:"@type"`
	workforceProvider
}

// operation is a long-running operation that is done when it is returned: pools and providers
// are stored before the call returns.
type operation struct {
	Name     string `json:"name"`
	Done     bool   `json:"done"`
	Response any    `json:"response"`
}

func poolName(poolID string) string { return workforcePoolsName + "/" + poolID }

func providerName(poolID, providerID string) string {
	return poolName(poolID) + "/providers/" + providerID
}

func formatDuration(duration time.Duration) string {
	if duration == 0 {
		return ""
	}
	return strconv.FormatFloat(duration.Seconds(), 'f', -1, 64) + "s"
}

func renderPool(pool domain.WorkforcePool, state string) workforcePool {
	return workforcePool{
		Name: poolName(pool.ID), Parent: pool.Parent, DisplayName: pool.DisplayName, Description: pool.Description,
		State: state, Disabled: pool.Disabled, SessionDuration: formatDuration(pool.SessionDuration),
	}
}

func renderProvider(provider domain.WorkforcePoolProvider, state string) workforceProvider {
	rendered := workforceProvider{
		Name: providerName(provider.Pool, provider.ID), DisplayName: provider.DisplayName, Description: provider.Description,
		State: state, Disabled: provider.Disabled, AttributeMapping: provider.AttributeMapping,
		OIDC: oidcConfig{IssuerURI: provider.IssuerURI, ClientID: provider.ClientID, JWKSJSON: provider.JWKS},
	}
	if provider.WebSSOResponseType != "" || provider.WebSSOAssertionClaimsBehavior != "" {
		rendered.OIDC.WebSSOConfig = &webSSOConfig{
			ResponseType: provider.WebSSOResponseType, AssertionClaimsBehavior: provider.WebSSOAssertionClaimsBehavior,
		}
	}
	return rendered
}

// newOperationID names an operation. Operations are not stored: their path answers for any
// id, from the resource it is below.
func newOperationID() string { return strings.ToLower(rand.Text()) }

func poolOperation(pool domain.WorkforcePool, state string) operation {
	return operation{
		Name: poolName(pool.ID) + "/operations/" + newOperationID(), Done: true,
		Response: typedPool{Type: poolType, workforcePool: renderPool(pool, state)},
	}
}

func providerOperation(provider domain.WorkforcePoolProvider, state string) operation {
	return operation{
		Name: providerName(provider.Pool, provider.ID) + "/operations/" + newOperationID(), Done: true,
		Response: typedProvider{Type: providerType, workforceProvider: renderProvider(provider, state)},
	}
}

// Pools.

// poolBody is a pool as clients send it. Settings the platform does not model, such as
// accessRestrictions, are accepted and ignored.
type poolBody struct {
	Parent          string `json:"parent"`
	DisplayName     string `json:"displayName"`
	Description     string `json:"description"`
	Disabled        bool   `json:"disabled"`
	SessionDuration string `json:"sessionDuration"`
}

func parseDuration(field, value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil || duration <= 0 {
		return 0, invalidArgument("%s %q is not a duration such as 3600s", field, value)
	}
	return duration, nil
}

func (h *Handler) createPool(w http.ResponseWriter, r *http.Request) (any, error) {
	var body poolBody
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	sessionDuration, err := parseDuration("sessionDuration", body.SessionDuration)
	if err != nil {
		return nil, err
	}
	pool, err := h.Workforce.CreatePool(r.Context(), httpapi.Caller(r), domain.WorkforcePool{
		ID: r.URL.Query().Get("workforcePoolId"), Parent: body.Parent, DisplayName: body.DisplayName,
		Description: body.Description, Disabled: body.Disabled, SessionDuration: sessionDuration,
	})
	if err != nil {
		return nil, err
	}
	return poolOperation(pool, stateActive), nil
}

func (h *Handler) getPool(r *http.Request, poolID string) (any, error) {
	pool, err := h.Workforce.GetPool(r.Context(), httpapi.Caller(r), poolID)
	if err != nil {
		return nil, err
	}
	return renderPool(pool, stateActive), nil
}

// listPools lists the pools of the organization named by parent; showDeleted is accepted and
// changes nothing, since deletion is immediate.
func (h *Handler) listPools(_ http.ResponseWriter, r *http.Request) (any, error) {
	pools, err := h.Workforce.ListPools(r.Context(), httpapi.Caller(r), r.URL.Query().Get("parent"))
	if err != nil {
		return nil, err
	}
	page, next, err := httpapi.Paginate(pools, r.URL.Query())
	if err != nil {
		return nil, err
	}
	response := struct {
		WorkforcePools []workforcePool `json:"workforcePools,omitempty"`
		NextPageToken  string          `json:"nextPageToken,omitempty"`
	}{NextPageToken: next}
	for _, pool := range page {
		response.WorkforcePools = append(response.WorkforcePools, renderPool(pool, stateActive))
	}
	return response, nil
}

// updateMask returns the fields an update names, in camelCase whatever the client wrote.
func updateMask(r *http.Request) ([]string, error) {
	mask := r.URL.Query().Get("updateMask")
	if strings.TrimSpace(mask) == "" {
		return nil, invalidArgument("updateMask is required")
	}
	var fields []string
	for _, field := range strings.Split(mask, ",") {
		fields = append(fields, camelCase(strings.TrimSpace(field)))
	}
	return fields, nil
}

// camelCase writes each dotted segment of a field path in camelCase: "oidc.issuer_uri" gives
// "oidc.issuerUri".
func camelCase(path string) string {
	segments := strings.Split(path, ".")
	for i, segment := range segments {
		words := strings.Split(segment, "_")
		for j := 1; j < len(words); j++ {
			if words[j] != "" {
				words[j] = strings.ToUpper(words[j][:1]) + words[j][1:]
			}
		}
		segments[i] = strings.Join(words, "")
	}
	return strings.Join(segments, ".")
}

func ignoredField(field, prefix string) bool {
	return field == prefix || strings.HasPrefix(field, prefix+".")
}

// patchPool applies the fields updateMask names, whatever else the body holds: gcloud sends
// disabled and accessRestrictions with every update.
func (h *Handler) patchPool(w http.ResponseWriter, r *http.Request, poolID string) (any, error) {
	fields, err := updateMask(r)
	if err != nil {
		return nil, err
	}
	var body poolBody
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	var patch iam.WorkforcePoolPatch
	for _, field := range fields {
		switch {
		case field == "displayName":
			patch.DisplayName = &body.DisplayName
		case field == "description":
			patch.Description = &body.Description
		case field == "disabled":
			patch.Disabled = &body.Disabled
		case field == "sessionDuration":
			duration, err := parseDuration("sessionDuration", body.SessionDuration)
			if err != nil {
				return nil, err
			}
			patch.SessionDuration = &duration
		case ignoredField(field, "accessRestrictions"):
		default:
			return nil, invalidArgument("updateMask field %q cannot be updated", field)
		}
	}
	pool, err := h.Workforce.UpdatePool(r.Context(), httpapi.Caller(r), poolID, patch)
	if err != nil {
		return nil, err
	}
	return poolOperation(pool, stateActive), nil
}

func (h *Handler) deletePool(r *http.Request, poolID string) (any, error) {
	pool, err := h.Workforce.DeletePool(r.Context(), httpapi.Caller(r), poolID)
	if err != nil {
		return nil, err
	}
	return poolOperation(pool, stateDeleted), nil
}

// getPoolOperation answers the operation of a mutation of a pool, done as every operation is,
// as long as the pool exists.
func (h *Handler) getPoolOperation(r *http.Request, poolID, operationID string) (any, error) {
	pool, err := h.Workforce.GetPool(r.Context(), httpapi.Caller(r), poolID)
	if err != nil {
		return nil, err
	}
	answer := poolOperation(pool, stateActive)
	answer.Name = poolName(poolID) + "/operations/" + operationID
	return answer, nil
}

// Providers.

// providerBody is a provider as clients send it. detailedAuditLogging and the settings of an
// OAuth client for extra attributes are accepted and ignored; a SAML side, an attribute
// condition and a client secret are refused by the use case.
type providerBody struct {
	DisplayName        string            `json:"displayName"`
	Description        string            `json:"description"`
	Disabled           bool              `json:"disabled"`
	AttributeMapping   map[string]string `json:"attributeMapping"`
	AttributeCondition string            `json:"attributeCondition"`
	OIDC               struct {
		IssuerURI    string          `json:"issuerUri"`
		ClientID     string          `json:"clientId"`
		JWKSJSON     string          `json:"jwksJson"`
		ClientSecret json.RawMessage `json:"clientSecret"`
		WebSSOConfig webSSOConfig    `json:"webSsoConfig"`
	} `json:"oidc"`
	SAML json.RawMessage `json:"saml"`
}

func present(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

func (h *Handler) createProvider(w http.ResponseWriter, r *http.Request, poolID string) (any, error) {
	var body providerBody
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	provider, err := h.Workforce.CreateProvider(r.Context(), httpapi.Caller(r), domain.WorkforcePoolProvider{
		Pool: poolID, ID: r.URL.Query().Get("workforcePoolProviderId"),
		DisplayName: body.DisplayName, Description: body.Description, Disabled: body.Disabled,
		IssuerURI: body.OIDC.IssuerURI, ClientID: body.OIDC.ClientID, JWKS: body.OIDC.JWKSJSON,
		AttributeMapping:              body.AttributeMapping,
		WebSSOResponseType:            body.OIDC.WebSSOConfig.ResponseType,
		WebSSOAssertionClaimsBehavior: body.OIDC.WebSSOConfig.AssertionClaimsBehavior,
		IsSAML:                        present(body.SAML), HasAttributeCondition: body.AttributeCondition != "",
		HasClientSecret: present(body.OIDC.ClientSecret),
	})
	if err != nil {
		return nil, err
	}
	return providerOperation(provider, stateActive), nil
}

func (h *Handler) getProvider(r *http.Request, poolID, providerID string) (any, error) {
	provider, err := h.Workforce.GetProvider(r.Context(), httpapi.Caller(r), poolID, providerID)
	if err != nil {
		return nil, err
	}
	return renderProvider(provider, stateActive), nil
}

func (h *Handler) listProviders(r *http.Request, poolID string) (any, error) {
	providers, err := h.Workforce.ListProviders(r.Context(), httpapi.Caller(r), poolID)
	if err != nil {
		return nil, err
	}
	page, next, err := httpapi.Paginate(providers, r.URL.Query())
	if err != nil {
		return nil, err
	}
	response := struct {
		WorkforcePoolProviders []workforceProvider `json:"workforcePoolProviders,omitempty"`
		NextPageToken          string              `json:"nextPageToken,omitempty"`
	}{NextPageToken: next}
	for _, provider := range page {
		response.WorkforcePoolProviders = append(response.WorkforcePoolProviders, renderProvider(provider, stateActive))
	}
	return response, nil
}

// providerPatch reads the fields updateMask names from the body of an update.
func providerPatch(fields []string, body providerBody) (iam.WorkforceProviderPatch, error) {
	var patch iam.WorkforceProviderPatch
	oidc := body.OIDC
	for _, field := range fields {
		switch {
		case field == "displayName":
			patch.DisplayName = &body.DisplayName
		case field == "description":
			patch.Description = &body.Description
		case field == "disabled":
			patch.Disabled = &body.Disabled
		case field == "attributeMapping":
			patch.AttributeMapping = body.AttributeMapping
			if patch.AttributeMapping == nil {
				patch.AttributeMapping = map[string]string{}
			}
		case field == "attributeCondition":
			patch.HasAttributeCondition = body.AttributeCondition != ""
		case field == "oidc":
			patch.IssuerURI, patch.ClientID, patch.JWKS = &oidc.IssuerURI, &oidc.ClientID, &oidc.JWKSJSON
			patch.WebSSOResponseType, patch.WebSSOAssertionClaimsBehavior = &oidc.WebSSOConfig.ResponseType, &oidc.WebSSOConfig.AssertionClaimsBehavior
			patch.HasClientSecret = present(oidc.ClientSecret)
		case field == "oidc.issuerUri":
			patch.IssuerURI = &oidc.IssuerURI
		case field == "oidc.clientId":
			patch.ClientID = &oidc.ClientID
		case field == "oidc.jwksJson":
			patch.JWKS = &oidc.JWKSJSON
		case field == "oidc.webSsoConfig":
			patch.WebSSOResponseType, patch.WebSSOAssertionClaimsBehavior = &oidc.WebSSOConfig.ResponseType, &oidc.WebSSOConfig.AssertionClaimsBehavior
		case field == "oidc.webSsoConfig.responseType":
			patch.WebSSOResponseType = &oidc.WebSSOConfig.ResponseType
		case field == "oidc.webSsoConfig.assertionClaimsBehavior":
			patch.WebSSOAssertionClaimsBehavior = &oidc.WebSSOConfig.AssertionClaimsBehavior
		case ignoredField(field, "oidc.clientSecret"):
			patch.HasClientSecret = present(oidc.ClientSecret)
		case ignoredField(field, "saml"):
			patch.IsSAML = true
		case ignoredField(field, "detailedAuditLogging"), ignoredField(field, "oidc.webSsoConfig.additionalScopes"),
			ignoredField(field, "extraAttributesOauth2Client"):
		default:
			return iam.WorkforceProviderPatch{}, invalidArgument("updateMask field %q cannot be updated", field)
		}
	}
	return patch, nil
}

func (h *Handler) patchProvider(w http.ResponseWriter, r *http.Request, poolID, providerID string) (any, error) {
	fields, err := updateMask(r)
	if err != nil {
		return nil, err
	}
	var body providerBody
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	patch, err := providerPatch(fields, body)
	if err != nil {
		return nil, err
	}
	provider, err := h.Workforce.UpdateProvider(r.Context(), httpapi.Caller(r), poolID, providerID, patch)
	if err != nil {
		return nil, err
	}
	return providerOperation(provider, stateActive), nil
}

func (h *Handler) deleteProvider(r *http.Request, poolID, providerID string) (any, error) {
	provider, err := h.Workforce.DeleteProvider(r.Context(), httpapi.Caller(r), poolID, providerID)
	if err != nil {
		return nil, err
	}
	return providerOperation(provider, stateDeleted), nil
}

// getProviderOperation answers the operation of a mutation of a provider, done as every
// operation is, as long as the provider exists.
func (h *Handler) getProviderOperation(r *http.Request, poolID, providerID, operationID string) (any, error) {
	provider, err := h.Workforce.GetProvider(r.Context(), httpapi.Caller(r), poolID, providerID)
	if err != nil {
		return nil, err
	}
	answer := providerOperation(provider, stateActive)
	answer.Name = providerName(poolID, providerID) + "/operations/" + operationID
	return answer, nil
}
