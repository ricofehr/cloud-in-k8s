package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// FolderSpec is the desired state of a folder. The folder id is the object name.
type FolderSpec struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=30
	DisplayName string `json:"displayName"`
	// Parent is "organizations/<id>" or "folders/<id>".
	// +kubebuilder:validation:Pattern=`^(organizations|folders)/[0-9]{1,19}$`
	Parent string `json:"parent"`
}

// Folder groups projects and other folders under the organization. The API writes it
// synchronously and deletes it at once, so a stored folder is always active; no controller
// reconciles it.
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Display name",type=string,JSONPath=`.spec.displayName`
// +kubebuilder:printcolumn:name="Parent",type=string,JSONPath=`.spec.parent`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[0-9]{1,19}$')",message="a folder name is its numeric id"
type Folder struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec FolderSpec `json:"spec,omitempty"`
}

// FolderList is a list of folders.
// +kubebuilder:object:root=true
type FolderList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Folder `json:"items"`
}
