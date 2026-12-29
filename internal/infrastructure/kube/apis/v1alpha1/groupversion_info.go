// Package v1alpha1 defines the custom resources that are the platform's datastore.
// +kubebuilder:object:generate=true
// +groupName=cloudk8s.dev
package v1alpha1

import (
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion identifies the API group and version of the platform's resources.
	GroupVersion = schema.GroupVersion{Group: "cloudk8s.dev", Version: "v1alpha1"}

	schemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme registers the platform's resources in a scheme.
	AddToScheme = schemeBuilder.AddToScheme
)

func addKnownTypes(scheme *runtime.Scheme) error {
	scheme.AddKnownTypes(GroupVersion,
		&Project{}, &ProjectList{},
		&Folder{}, &FolderList{},
		&IAMServiceAccount{}, &IAMServiceAccountList{},
		&IAMServiceAccountKey{}, &IAMServiceAccountKeyList{},
		&IAMPolicy{}, &IAMPolicyList{},
		&IAMWorkforcePool{}, &IAMWorkforcePoolList{},
		&IAMWorkforcePoolProvider{}, &IAMWorkforcePoolProviderList{},
		&ComputeNetwork{}, &ComputeNetworkList{},
		&ComputeSubnetwork{}, &ComputeSubnetworkList{},
		&ComputeFirewall{}, &ComputeFirewallList{},
		&ComputeRouter{}, &ComputeRouterList{},
		&ComputeDisk{}, &ComputeDiskList{},
		&ComputeAddress{}, &ComputeAddressList{},
		&ComputeInstance{}, &ComputeInstanceList{},
		&ComputeGlobalAddress{}, &ComputeGlobalAddressList{},
		&ServiceNetworkingConnection{}, &ServiceNetworkingConnectionList{},
		&ProducerSubnetwork{}, &ProducerSubnetworkList{},
		&SQLInstance{}, &SQLInstanceList{},
		&SQLDatabase{}, &SQLDatabaseList{},
		&SQLUser{}, &SQLUserList{},
		&SQLBackupRun{}, &SQLBackupRunList{},
	)
	metav1.AddToGroupVersion(scheme, GroupVersion)
	return nil
}

const (
	// ProjectIDLabel marks a namespace with the project it belongs to.
	ProjectIDLabel = "cloudk8s.dev/project-id"
	// ServiceAccountLabel marks a key with the account id of its service account.
	ServiceAccountLabel = "cloudk8s.dev/service-account"
	// WorkforcePoolLabel marks a workforce pool provider with the id of its pool.
	WorkforcePoolLabel = "cloudk8s.dev/workforce-pool"
	// OwnerUIDLabel marks what the platform makes in the cluster for one of its resources with
	// the UID of that resource.
	OwnerUIDLabel = "cloudk8s.dev/owner-uid"
	// ProjectPolicyName is the name of the one IAMPolicy of a project namespace.
	ProjectPolicyName = "project"
	// PlatformPolicyName is the name of the IAMPolicy of the organization, which grants the
	// platform administrators their rights, in the platform namespace.
	PlatformPolicyName = "platform"
	// FolderPolicyPrefix starts the name of the IAMPolicy of a folder in the platform namespace,
	// followed by the folder id.
	FolderPolicyPrefix = "folder-"
	// PolicyOfLabel marks a policy of the platform namespace with the kind of node it belongs to.
	PolicyOfLabel = "cloudk8s.dev/policy-of"
	// PolicyOfFolder is the value of PolicyOfLabel on the policy of a folder.
	PolicyOfFolder = "folder"
	// DeclaredAdministratorsAnnotation records, on the organization policy, the federated
	// members the bootstrap last bound as administrators, as a JSON list.
	DeclaredAdministratorsAnnotation = "cloudk8s.dev/declared-administrators"
	// ConditionReady is the condition type reporting that a resource is provisioned.
	ConditionReady = "Ready"
	// ReasonNamespaceConflict marks a project that can never be provisioned because a namespace
	// of its name already exists and is not its own.
	ReasonNamespaceConflict = "NamespaceConflict"

	namespacePrefix = "cloud-"
)

// ProjectNamespace returns the name of the namespace dedicated to a project.
func ProjectNamespace(projectID string) string { return namespacePrefix + projectID }

// ProjectOfNamespace returns the project id whose namespace would be the given one, if any.
func ProjectOfNamespace(namespace string) (string, bool) {
	return strings.CutPrefix(namespace, namespacePrefix)
}
