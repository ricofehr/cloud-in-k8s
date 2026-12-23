package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ProjectSpec is the desired state of a project. The project id is the object name.
type ProjectSpec struct {
	// +kubebuilder:validation:MaxLength=30
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
	// Creator is the policy member of the caller that created the project; it becomes owner.
	// Projects created before federation hold the bare email of a service account.
	// +optional
	Creator string `json:"creator,omitempty"`
	// CreatorUniqueID is the unique id of that service account, or the UID of the workforce
	// pool of that person.
	// +optional
	CreatorUniqueID string `json:"creatorUniqueId,omitempty"`
	// Parent is "organizations/<id>" or "folders/<id>"; a project without one sits directly
	// under the organization.
	// +kubebuilder:validation:Pattern=`^(organizations|folders)/[0-9]{1,19}$`
	// +optional
	Parent string `json:"parent,omitempty"`
}

// ProjectStatus is the observed state of a project.
type ProjectStatus struct {
	// +optional
	ProjectNumber int64 `json:"projectNumber,omitempty"`
	// Namespace is the namespace holding the project's resources.
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Project is a Google Cloud project.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Number",type=integer,JSONPath=`.status.projectNumber`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z][a-z0-9-]{4,28}[a-z0-9]$')",message="invalid project id"
type Project struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ProjectSpec   `json:"spec,omitempty"`
	Status ProjectStatus `json:"status,omitempty"`
}

// ProjectList is a list of projects.
// +kubebuilder:object:root=true
type ProjectList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Project `json:"items"`
}

// IAMServiceAccountSpec is the state of a service account. The account id is the object name.
type IAMServiceAccountSpec struct {
	// +kubebuilder:validation:MaxLength=100
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// +kubebuilder:validation:MaxLength=256
	// +optional
	Description string `json:"description,omitempty"`
	// +optional
	Disabled bool `json:"disabled,omitempty"`
	// +kubebuilder:validation:Pattern=`^[0-9]{21}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="uniqueId is immutable"
	UniqueID string `json:"uniqueId"`
}

// IAMServiceAccount is a Google Cloud service account.
// +kubebuilder:object:root=true
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Disabled",type=boolean,JSONPath=`.spec.disabled`
type IAMServiceAccount struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec IAMServiceAccountSpec `json:"spec"`
}

// IAMServiceAccountList is a list of service accounts.
// +kubebuilder:object:root=true
type IAMServiceAccountList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []IAMServiceAccount `json:"items"`
}

// IAMServiceAccountKeySpec is the public half of a service account key. The key id is the object name.
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="a key is immutable"
type IAMServiceAccountKeySpec struct {
	// ServiceAccount is the account id of the owning service account.
	ServiceAccount string `json:"serviceAccount"`
	// ServiceAccountUniqueID is the unique id of the account the key was issued to. The key is
	// void for any later account of the same id.
	ServiceAccountUniqueID string `json:"serviceAccountUniqueId"`
	// CertificatePEM is the self-signed X.509 certificate carrying the public key.
	CertificatePEM string      `json:"certificatePem"`
	ValidAfter     metav1.Time `json:"validAfter"`
	ValidBefore    metav1.Time `json:"validBefore"`
}

// IAMServiceAccountKey is a key of a service account. It never holds private key material.
// +kubebuilder:object:root=true
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Account",type=string,JSONPath=`.spec.serviceAccount`
type IAMServiceAccountKey struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec IAMServiceAccountKeySpec `json:"spec"`
}

// IAMServiceAccountKeyList is a list of service account keys.
// +kubebuilder:object:root=true
type IAMServiceAccountKeyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []IAMServiceAccountKey `json:"items"`
}

// PolicyBinding grants one role to a list of members.
type PolicyBinding struct {
	Role string `json:"role"`
	// +optional
	// +listType=atomic
	Members []string `json:"members,omitempty"`
}

// IAMPolicySpec is the content of an IAM policy.
type IAMPolicySpec struct {
	// +optional
	// +listType=atomic
	Bindings []PolicyBinding `json:"bindings,omitempty"`
	// MemberIDs maps each "serviceAccount:" member to the unique id of the account the bindings
	// were granted to, and each "principal://" or "principalSet://" member to the UID of its
	// workforce pool. A member without an entry matches nobody.
	// +optional
	MemberIDs map[string]string `json:"memberIds,omitempty"`
}

// IAMPolicy is the IAM policy of a project, or of the platform when it lives in the platform namespace.
// +kubebuilder:object:root=true
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
type IAMPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec IAMPolicySpec `json:"spec,omitempty"`
}

// IAMPolicyList is a list of IAM policies.
// +kubebuilder:object:root=true
type IAMPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []IAMPolicy `json:"items"`
}
