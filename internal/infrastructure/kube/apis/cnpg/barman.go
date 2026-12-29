package cnpg

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// S3Credentials names the keys of Secrets that hold the credentials of an S3-compatible store.
type S3Credentials struct {
	// +optional
	AccessKeyID *SecretKeySelector `json:"accessKeyId,omitempty"`
	// +optional
	SecretAccessKey *SecretKeySelector `json:"secretAccessKey,omitempty"`
	// Region is read from a Secret key, as the plugin has it.
	// +optional
	Region *SecretKeySelector `json:"region,omitempty"`
}

// BarmanObjectStoreConfiguration says where backups and the write-ahead log are archived.
type BarmanObjectStoreConfiguration struct {
	// DestinationPath is the location in the store, "s3://<bucket>/<path>/".
	DestinationPath string `json:"destinationPath"`
	// +optional
	EndpointURL string `json:"endpointURL,omitempty"`
	// EndpointCA names a Secret key holding the CA that signs the endpoint's certificate.
	// +optional
	EndpointCA *SecretKeySelector `json:"endpointCA,omitempty"`
	// S3AddressingStyle is "auto", "path" or "virtual".
	// +optional
	S3AddressingStyle string `json:"s3AddressingStyle,omitempty"`
	// +optional
	S3Credentials *S3Credentials `json:"s3Credentials,omitempty"`
}

// ObjectStoreSpec is the desired state of an object store of the Barman Cloud plugin.
type ObjectStoreSpec struct {
	Configuration BarmanObjectStoreConfiguration `json:"configuration"`
	// RetentionPolicy is how long backups are kept, "<number><unit>" with unit d, w or m.
	// +optional
	RetentionPolicy string `json:"retentionPolicy,omitempty"`
}

// RecoveryWindow is the span of time an archive can recover to.
type RecoveryWindow struct {
	// +optional
	FirstRecoverabilityPoint *metav1.Time `json:"firstRecoverabilityPoint,omitempty"`
	// +optional
	LastSuccessfulBackupTime *metav1.Time `json:"lastSuccessfulBackupTime,omitempty"`
	// +optional
	LastFailedBackupTime *metav1.Time `json:"lastFailedBackupTime,omitempty"`
}

// ObjectStoreStatus is the observed state of an object store.
type ObjectStoreStatus struct {
	// ServerRecoveryWindow is the recovery window of each server name in the archive.
	// +optional
	ServerRecoveryWindow map[string]RecoveryWindow `json:"serverRecoveryWindow,omitempty"`
}

// ObjectStore is a place in an object store the Barman Cloud plugin archives to and recovers
// from.
// +kubebuilder:object:root=true
type ObjectStore struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   ObjectStoreSpec   `json:"spec"`
	Status ObjectStoreStatus `json:"status,omitempty"`
}

// ObjectStoreList is a list of object stores.
// +kubebuilder:object:root=true
type ObjectStoreList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ObjectStore `json:"items"`
}
