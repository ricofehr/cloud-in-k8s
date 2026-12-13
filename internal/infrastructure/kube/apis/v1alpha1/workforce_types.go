package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// IAMWorkforcePoolSpec is the state of a workforce pool. The pool id is the object name.
type IAMWorkforcePoolSpec struct {
	// Parent is the organization the pool belongs to, "organizations/<id>".
	// +kubebuilder:validation:Pattern=`^organizations/[0-9]{1,19}$`
	Parent string `json:"parent"`
	// +kubebuilder:validation:MaxLength=32
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// +kubebuilder:validation:MaxLength=256
	// +optional
	Description string `json:"description,omitempty"`
	// +optional
	Disabled bool `json:"disabled,omitempty"`
	// SessionDuration is how long an access token obtained through the pool lasts.
	SessionDuration metav1.Duration `json:"sessionDuration"`
	// Declared marks a pool the installation declares: the API does not change it.
	// +optional
	Declared bool `json:"declared,omitempty"`
}

// IAMWorkforcePool is a Google Cloud workforce pool. Its UID pins the bindings granted to its
// people and the tokens issued to them: a pool created again under the same id holds none.
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Disabled",type=boolean,JSONPath=`.spec.disabled`
// +kubebuilder:printcolumn:name="Declared",type=boolean,JSONPath=`.spec.declared`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z][a-z0-9-]{4,61}[a-z0-9]$') && !self.metadata.name.startsWith('gcp-')",message="invalid workforce pool id"
type IAMWorkforcePool struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec IAMWorkforcePoolSpec `json:"spec"`
}

// IAMWorkforcePoolList is a list of workforce pools.
// +kubebuilder:object:root=true
type IAMWorkforcePoolList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []IAMWorkforcePool `json:"items"`
}

// WorkforceOIDC is the OpenID Connect side of a provider.
type WorkforceOIDC struct {
	// +kubebuilder:validation:MaxLength=2048
	IssuerURI string `json:"issuerUri"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	ClientID string `json:"clientId"`
	// JWKSJSON holds the provider's signing keys inline; empty when they are fetched from the
	// issuer.
	// +kubebuilder:validation:MaxLength=32768
	// +optional
	JWKSJSON string `json:"jwksJson,omitempty"`
	// +optional
	WebSSOResponseType string `json:"webSsoResponseType,omitempty"`
	// +optional
	WebSSOAssertionClaimsBehavior string `json:"webSsoAssertionClaimsBehavior,omitempty"`
}

// IAMWorkforcePoolProviderSpec is the state of a provider of a workforce pool. The object is
// named "<pool>.<provider>".
type IAMWorkforcePoolProviderSpec struct {
	// Pool is the id of the pool the provider belongs to.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="pool is immutable"
	Pool string `json:"pool"`
	// +kubebuilder:validation:MaxLength=32
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// +kubebuilder:validation:MaxLength=256
	// +optional
	Description string `json:"description,omitempty"`
	// +optional
	Disabled bool `json:"disabled,omitempty"`
	// OIDC is where ID tokens come from and whom they are for.
	OIDC WorkforceOIDC `json:"oidc"`
	// AttributeMapping maps google.subject and the other accepted keys each to one claim of the
	// ID token, written assertion.<claim>.
	// +kubebuilder:validation:MaxProperties=53
	AttributeMapping map[string]string `json:"attributeMapping"`
	// Declared marks a provider the installation declares: the API does not change it.
	// +optional
	Declared bool `json:"declared,omitempty"`
}

// IAMWorkforcePoolProvider is an OpenID Connect provider of a workforce pool, owned by its pool.
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Pool",type=string,JSONPath=`.spec.pool`
// +kubebuilder:printcolumn:name="Issuer",type=string,JSONPath=`.spec.oidc.issuerUri`
// +kubebuilder:printcolumn:name="Disabled",type=boolean,JSONPath=`.spec.disabled`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.startsWith(self.spec.pool + '.') && self.metadata.name.matches('^[a-z][a-z0-9-]{4,61}[a-z0-9][.][a-z0-9][a-z0-9-]{2,30}[a-z0-9]$')",message="a provider is named <pool>.<provider id>"
type IAMWorkforcePoolProvider struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec IAMWorkforcePoolProviderSpec `json:"spec"`
}

// IAMWorkforcePoolProviderList is a list of workforce pool providers.
// +kubebuilder:object:root=true
type IAMWorkforcePoolProviderList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []IAMWorkforcePoolProvider `json:"items"`
}

// WorkforceProviderName returns the object name of a provider of a pool.
func WorkforceProviderName(pool, provider string) string { return pool + "." + provider }
