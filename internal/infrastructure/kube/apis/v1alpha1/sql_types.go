package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// SQLDatabaseFlag is a database flag set on an instance.
type SQLDatabaseFlag struct {
	// +kubebuilder:validation:MaxLength=128
	Name string `json:"name"`
	// +kubebuilder:validation:MaxLength=256
	Value string `json:"value"`
}

// SQLAuthorizedNetwork is a source range allowed to connect to the public address.
type SQLAuthorizedNetwork struct {
	// +kubebuilder:validation:MaxLength=128
	// +optional
	Name string `json:"name,omitempty"`
	// Value is an IPv4 address or range.
	// +kubebuilder:validation:MaxLength=64
	Value string `json:"value"`
}

// SQLIPConfiguration says how clients reach an instance.
type SQLIPConfiguration struct {
	// +optional
	IPv4Enabled bool `json:"ipv4Enabled,omitempty"`
	// PrivateNetwork is the network of the instance's private address, as the caller wrote it.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	PrivateNetwork string `json:"privateNetwork,omitempty"`
	// AllocatedIPRange names the reserved range the private block comes from.
	// +kubebuilder:validation:MaxLength=63
	// +optional
	AllocatedIPRange string `json:"allocatedIpRange,omitempty"`
	// +kubebuilder:validation:MaxItems=64
	// +listType=atomic
	// +optional
	AuthorizedNetworks []SQLAuthorizedNetwork `json:"authorizedNetworks,omitempty"`
	// +kubebuilder:validation:MaxLength=64
	// +optional
	SSLMode string `json:"sslMode,omitempty"`
	// +optional
	RequireSSL bool `json:"requireSsl,omitempty"`
}

// SQLBackupConfiguration says when an instance is backed up and how long its history is kept.
type SQLBackupConfiguration struct {
	// +optional
	Enabled bool `json:"enabled,omitempty"`
	// StartTime is the hour, UTC, the daily backup starts in, written HH:MM.
	// +kubebuilder:validation:MaxLength=5
	// +optional
	StartTime string `json:"startTime,omitempty"`
	// +optional
	PointInTimeRecoveryEnabled bool `json:"pointInTimeRecoveryEnabled,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	TransactionLogRetentionDays int64 `json:"transactionLogRetentionDays,omitempty"`
	// +kubebuilder:validation:Minimum=0
	// +optional
	RetainedBackups int64 `json:"retainedBackups,omitempty"`
}

// SQLSettings are the settings of an instance, as Google's API carries them.
type SQLSettings struct {
	// +kubebuilder:validation:MaxLength=64
	Tier string `json:"tier"`
	// +kubebuilder:validation:Enum=ZONAL;REGIONAL
	AvailabilityType string `json:"availabilityType"`
	// +kubebuilder:validation:Enum=ALWAYS;NEVER
	ActivationPolicy string `json:"activationPolicy"`
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:XValidation:rule="self >= oldSelf",message="dataDiskSizeGb cannot shrink"
	DataDiskSizeGB int64 `json:"dataDiskSizeGb"`
	// +kubebuilder:validation:MaxItems=64
	// +listType=map
	// +listMapKey=name
	// +optional
	DatabaseFlags []SQLDatabaseFlag `json:"databaseFlags,omitempty"`
	// +optional
	DeletionProtectionEnabled bool `json:"deletionProtectionEnabled,omitempty"`
	// +kubebuilder:validation:MaxProperties=64
	// +optional
	UserLabels map[string]string `json:"userLabels,omitempty"`
	// SettingsVersion counts the changes of the settings.
	// +kubebuilder:validation:Minimum=1
	SettingsVersion int64              `json:"settingsVersion"`
	IPConfiguration SQLIPConfiguration `json:"ipConfiguration"`
	// +optional
	BackupConfiguration SQLBackupConfiguration `json:"backupConfiguration,omitempty"`
	// Unused holds, as the JSON the caller sent, the settings that mean nothing on this
	// platform; they are returned as sent.
	// +kubebuilder:validation:MaxLength=16384
	// +optional
	Unused string `json:"unused,omitempty"`
}

// SQLCloneSource says an instance was cloned from another one of the project.
type SQLCloneSource struct {
	// +kubebuilder:validation:MaxLength=98
	SourceInstance string `json:"sourceInstance"`
	// SourceUID names the incarnation of the source instance.
	SourceUID string `json:"sourceUid"`
	// PointInTime is the time the clone is made as of; when empty the clone takes a backup of
	// the source first.
	// +optional
	PointInTime *metav1.Time `json:"pointInTime,omitempty"`
}

// SQLRestoreRequest asks an instance to replace its data with a backup run.
type SQLRestoreRequest struct {
	// Sequence counts the restores asked for, so that each is acted on once.
	// +kubebuilder:validation:Minimum=1
	Sequence int64 `json:"sequence"`
	// +kubebuilder:validation:MaxLength=98
	SourceInstance string `json:"sourceInstance"`
	SourceUID      string `json:"sourceUid"`
	// BackupRunID is the id of the backup run, as a decimal string.
	// +kubebuilder:validation:Pattern=`^[0-9]{1,19}$`
	BackupRunID string `json:"backupRunId"`
}

// SQLInstanceSpec is the desired state of a Cloud SQL instance. The instance name is the object
// name.
// +kubebuilder:validation:XValidation:rule="has(self.clone) == has(oldSelf.clone) && (!has(self.clone) || self.clone == oldSelf.clone)",message="clone is immutable"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.restore) || has(self.restore) && self.restore.sequence >= oldSelf.restore.sequence",message="restore sequence cannot decrease"
type SQLInstanceSpec struct {
	// ID is the numeric id of the resource, as a decimal string.
	// +kubebuilder:validation:Pattern=`^[0-9]{1,20}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="id is immutable"
	ID string `json:"id"`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="region is immutable"
	Region string `json:"region"`
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="databaseVersion is immutable"
	DatabaseVersion string `json:"databaseVersion"`
	// BackendName names what runs the instance in the cluster: the object names of its
	// database cluster and front proxy derive from it.
	// +kubebuilder:validation:Pattern=`^[a-z]([-a-z0-9]{0,30}[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="backendName is immutable"
	BackendName string      `json:"backendName"`
	Settings    SQLSettings `json:"settings"`
	// +optional
	Clone *SQLCloneSource `json:"clone,omitempty"`
	// +optional
	Restore *SQLRestoreRequest `json:"restore,omitempty"`
	// RestartSequence counts the restarts asked for, so that each is acted on once.
	// +kubebuilder:validation:Minimum=0
	// +optional
	RestartSequence int64 `json:"restartSequence,omitempty"`
}

// SQLIPAddress is an address an instance can be reached on.
type SQLIPAddress struct {
	// +kubebuilder:validation:Enum=PRIMARY;PRIVATE
	Type      string `json:"type"`
	IPAddress string `json:"ipAddress"`
}

// SQLServerCACert is the certificate that signs the certificate of an instance's server.
type SQLServerCACert struct {
	Cert             string `json:"cert"`
	CommonName       string `json:"commonName,omitempty"`
	SHA1Fingerprint  string `json:"sha1Fingerprint,omitempty"`
	CertSerialNumber string `json:"certSerialNumber,omitempty"`
	// +optional
	ExpirationTime *metav1.Time `json:"expirationTime,omitempty"`
}

// SQLRestoreRefusal is a restore request that was refused, with why.
type SQLRestoreRefusal struct {
	Sequence int64  `json:"sequence"`
	Message  string `json:"message"`
}

// SQLInstanceStatus is the observed state of an instance.
type SQLInstanceStatus struct {
	ComputeStatus `json:",inline"`
	// State is the Google state of the instance.
	// +optional
	State string `json:"state,omitempty"`
	// +optional
	// +listType=atomic
	IPAddresses []SQLIPAddress `json:"ipAddresses,omitempty"`
	// +optional
	ServerCACert *SQLServerCACert `json:"serverCaCert,omitempty"`
	// GCEZone and SecondaryGCEZone are the zones of the primary and of the standby.
	// +optional
	GCEZone string `json:"gceZone,omitempty"`
	// +optional
	SecondaryGCEZone string `json:"secondaryGceZone,omitempty"`
	// RestoredSequence is the newest restore, by sequence, the controller completed.
	// +optional
	RestoredSequence int64 `json:"restoredSequence,omitempty"`
	// RefusedRestore is the newest restore request the controller refused, because the backup it
	// names cannot be recovered from. The instance goes on with its data as it was, and the
	// operation of the restore ends with the message.
	// +optional
	RefusedRestore *SQLRestoreRefusal `json:"refusedRestore,omitempty"`
	// CloneMade tells that the Cluster of a clone was made once. From then on the clone is an
	// instance of its own: it inherits no users again, and is not discarded when the instance it
	// was cloned from, or its own Cluster, is gone.
	// +optional
	CloneMade bool `json:"cloneMade,omitempty"`
	// ProducerSubnetwork names the ProducerSubnetwork holding the private block, once taken.
	// +optional
	// +kubebuilder:validation:XValidation:rule="oldSelf == '' || self == oldSelf",message="an instance keeps its private block"
	ProducerSubnetwork string `json:"producerSubnetwork,omitempty"`
	// DeletedUsers names the users deleted through the API, newest last. Data recovered from a
	// backup taken before a deletion holds the role again, which the instance declares absent
	// for as long as the name is here; a user created again under the name takes it off.
	// +kubebuilder:validation:MaxItems=1000
	// +kubebuilder:validation:items:MaxLength=63
	// +listType=atomic
	// +optional
	DeletedUsers []string `json:"deletedUsers,omitempty"`
}

// SQLInstance is a Cloud SQL instance.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.spec.databaseVersion`
// +kubebuilder:printcolumn:name="Tier",type=string,JSONPath=`.spec.settings.tier`
// +kubebuilder:printcolumn:name="Availability",type=string,JSONPath=`.spec.settings.availabilityType`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type SQLInstance struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SQLInstanceSpec   `json:"spec"`
	Status SQLInstanceStatus `json:"status,omitempty"`
}

// SQLInstanceList is a list of instances.
// +kubebuilder:object:root=true
type SQLInstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SQLInstance `json:"items"`
}

// SQLDatabaseSpec is the desired state of a database of an instance. The object is owned by its
// instance and named <instance>.<encoded database name>.
type SQLDatabaseSpec struct {
	// +kubebuilder:validation:MaxLength=98
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="instance is immutable"
	Instance string `json:"instance"`
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="name is immutable"
	Name string `json:"name"`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="charset is immutable"
	Charset string `json:"charset"`
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="collation is immutable"
	Collation string `json:"collation"`
}

// SQLDatabase is a database of a Cloud SQL instance.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Instance",type=string,JSONPath=`.spec.instance`
// +kubebuilder:printcolumn:name="Database",type=string,JSONPath=`.spec.name`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type SQLDatabase struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SQLDatabaseSpec `json:"spec"`
	Status ComputeStatus   `json:"status,omitempty"`
}

// SQLDatabaseList is a list of databases.
// +kubebuilder:object:root=true
type SQLDatabaseList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SQLDatabase `json:"items"`
}

// SQLUserSpec is the desired state of a user of an instance. The object is owned by its
// instance and named <instance>.<encoded user name>.
type SQLUserSpec struct {
	// +kubebuilder:validation:MaxLength=98
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="instance is immutable"
	Instance string `json:"instance"`
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="name is immutable"
	Name string `json:"name"`
	// +kubebuilder:validation:Enum=BUILT_IN
	Type string `json:"type"`
	// PasswordVerifier is the SCRAM-SHA-256 verifier of the password, never the password.
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^SCRAM-SHA-256\$[0-9]+:[A-Za-z0-9+/=]+\$[A-Za-z0-9+/=]+:[A-Za-z0-9+/=]+$`
	// +optional
	PasswordVerifier string `json:"passwordVerifier,omitempty"`
}

// SQLUser is a user of a Cloud SQL instance.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Instance",type=string,JSONPath=`.spec.instance`
// +kubebuilder:printcolumn:name="User",type=string,JSONPath=`.spec.name`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
type SQLUser struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SQLUserSpec   `json:"spec"`
	Status ComputeStatus `json:"status,omitempty"`
}

// SQLUserList is a list of users.
// +kubebuilder:object:root=true
type SQLUserList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SQLUser `json:"items"`
}

// SQLBackupRunSpec is the desired state of an on-demand backup run of an instance. The object
// is owned by its instance and named <instance>.<run id>.
type SQLBackupRunSpec struct {
	// +kubebuilder:validation:MaxLength=98
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="instance is immutable"
	Instance string `json:"instance"`
	// BackupID is the id of the run, as a decimal string.
	// +kubebuilder:validation:Pattern=`^[0-9]{1,19}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="backupId is immutable"
	BackupID string `json:"backupId"`
	// +kubebuilder:validation:Enum=ON_DEMAND
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="type is immutable"
	Type string `json:"type"`
	// +kubebuilder:validation:MaxLength=2048
	// +optional
	Description string `json:"description,omitempty"`
}

// SQLBackupRunStatus is the observed state of a backup run.
type SQLBackupRunStatus struct {
	ComputeStatus `json:",inline"`
	// Phase is the Google status of the run: ENQUEUED, RUNNING, SUCCESSFUL or FAILED.
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`
	// +optional
	EndTime *metav1.Time `json:"endTime,omitempty"`
	// +optional
	Error string `json:"error,omitempty"`
}

// SQLBackupRun is an on-demand backup of a Cloud SQL instance. The automated runs are the
// database cluster's own backup objects, listed beside these.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:metadata:annotations="helm.sh/resource-policy=keep"
// +kubebuilder:metadata:annotations="argocd.argoproj.io/sync-options=Delete=false,Prune=false"
// +kubebuilder:printcolumn:name="Instance",type=string,JSONPath=`.spec.instance`
// +kubebuilder:printcolumn:name="Run",type=string,JSONPath=`.spec.backupId`
// +kubebuilder:printcolumn:name="Status",type=string,JSONPath=`.status.phase`
type SQLBackupRun struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SQLBackupRunSpec   `json:"spec"`
	Status SQLBackupRunStatus `json:"status,omitempty"`
}

// SQLBackupRunList is a list of backup runs.
// +kubebuilder:object:root=true
type SQLBackupRunList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SQLBackupRun `json:"items"`
}

func (i *SQLInstance) StatusRef() *ComputeStatus  { return &i.Status.ComputeStatus }
func (d *SQLDatabase) StatusRef() *ComputeStatus  { return &d.Status }
func (u *SQLUser) StatusRef() *ComputeStatus      { return &u.Status }
func (b *SQLBackupRun) StatusRef() *ComputeStatus { return &b.Status.ComputeStatus }
