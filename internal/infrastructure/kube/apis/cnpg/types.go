// Package cnpg mirrors the CloudNativePG kinds the platform makes for Cloud SQL instances (the
// Cluster, Database, Backup and ScheduledBackup of postgresql.cnpg.io/v1) and the ObjectStore of
// the Barman Cloud plugin (barmancloud.cnpg.io/v1), with only the fields it uses. The CRDs
// belong to CloudNativePG and to its plugin; field names and JSON names follow theirs.
// +kubebuilder:object:generate=true
package cnpg

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion identifies the CloudNativePG API.
	GroupVersion = schema.GroupVersion{Group: "postgresql.cnpg.io", Version: "v1"}
	// BarmanGroupVersion identifies the API of the Barman Cloud plugin.
	BarmanGroupVersion = schema.GroupVersion{Group: "barmancloud.cnpg.io", Version: "v1"}

	schemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme registers the mirrored kinds in a scheme.
	AddToScheme = schemeBuilder.AddToScheme
)

func addKnownTypes(scheme *runtime.Scheme) error {
	scheme.AddKnownTypes(GroupVersion,
		&Cluster{}, &ClusterList{},
		&Database{}, &DatabaseList{},
		&Backup{}, &BackupList{},
		&ScheduledBackup{}, &ScheduledBackupList{},
	)
	scheme.AddKnownTypes(BarmanGroupVersion, &ObjectStore{}, &ObjectStoreList{})
	metav1.AddToGroupVersion(scheme, GroupVersion)
	metav1.AddToGroupVersion(scheme, BarmanGroupVersion)
	return nil
}

const (
	// HibernationAnnotation, set to HibernationOn on a Cluster, stops its pods and keeps its
	// volumes.
	HibernationAnnotation = "cnpg.io/hibernation"
	HibernationOn         = "on"
	HibernationOff        = "off"

	// BarmanPluginName names the Barman Cloud plugin, in a Cluster's plugins, an external
	// cluster and a backup.
	BarmanPluginName = "barman-cloud.cloudnative-pg.io"
	// BarmanObjectNameParameter and BarmanServerNameParameter are the parameters the plugin
	// takes: the ObjectStore to use, and the name of the server inside its archive.
	BarmanObjectNameParameter = "barmanObjectName"
	BarmanServerNameParameter = "serverName"

	// EnsurePresent and EnsureAbsent are the values of the ensure field of roles and databases.
	EnsurePresent = "present"
	EnsureAbsent  = "absent"

	// BackupMethodPlugin takes a backup through a plugin.
	BackupMethodPlugin = "plugin"

	// BackupOwnerCluster makes the Cluster the owner of the backups a ScheduledBackup creates.
	BackupOwnerCluster = "cluster"
	// PodAntiAffinityPreferred only prefers pods on other nodes, so that a cluster of several
	// pods still runs on one node.
	PodAntiAffinityPreferred = "preferred"

	// ReclaimRetain keeps a database when its Database object is deleted, ReclaimDelete drops it.
	ReclaimRetain = "retain"
	ReclaimDelete = "delete"

	// PhaseHealthy is the phase of a Cluster that runs as asked.
	PhaseHealthy = "Cluster in healthy state"

	// Phases of a Backup.
	BackupPhasePending   = "pending"
	BackupPhaseStarted   = "started"
	BackupPhaseRunning   = "running"
	BackupPhaseCompleted = "completed"
	BackupPhaseFailed    = "failed"

	// ClusterLabel marks what CloudNativePG makes for a cluster with its name.
	ClusterLabel = "cnpg.io/cluster"
	// PodRoleLabel and PodRoleInstance mark the pods that run a server of a cluster.
	PodRoleLabel    = "cnpg.io/podRole"
	PodRoleInstance = "instance"
	// PostgresContainer is the container of those pods that runs PostgreSQL.
	PostgresContainer = "postgres"
	// PVCRoleLabel and PVCRoleData mark the volume that holds the data of a server.
	PVCRoleLabel = "cnpg.io/pvcRole"
	PVCRoleData  = "PG_DATA"

	// RestartAnnotation, set on a Cluster, restarts its servers one after the other when its
	// value changes; the servers carry the value they were started under.
	RestartAnnotation = "kubectl.kubernetes.io/restartedAt"
	// ReloadLabel, set on a Secret, makes CloudNativePG apply a change of it without a restart.
	ReloadLabel = "cnpg.io/reload"
	// HibernationCondition is the condition of a Cluster that reports it stopped.
	HibernationCondition = "cnpg.io/hibernation"
	// RoleReconciled is the status of a managed role that is as declared.
	RoleReconciled = "reconciled"
)

// ReadWriteService names the Service that always points at the primary of a cluster.
func ReadWriteService(cluster string) string { return cluster + "-rw" }

// ServerCASecret names the Secret holding the certificate that signs the server certificate of
// a cluster whose certificates CloudNativePG issues.
func ServerCASecret(cluster string) string { return cluster + "-ca" }

// LocalObjectReference names an object of the namespace.
type LocalObjectReference struct {
	Name string `json:"name"`
}

// SecretKeySelector names a key of a Secret of the namespace.
type SecretKeySelector struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// EmbeddedObjectMetadata is the metadata that CloudNativePG gives to what it makes.
type EmbeddedObjectMetadata struct {
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
}

// PostgresConfiguration is the configuration of the PostgreSQL servers.
type PostgresConfiguration struct {
	// +optional
	Parameters map[string]string `json:"parameters,omitempty"`
	// PgHBA are the lines of pg_hba.conf placed before CloudNativePG's own.
	// +optional
	PgHBA []string `json:"pg_hba,omitempty"`
}

// StorageConfiguration is the volume of each server.
type StorageConfiguration struct {
	// +optional
	StorageClass *string `json:"storageClass,omitempty"`
	Size         string  `json:"size,omitempty"`
	// +optional
	ResizeInUseVolumes *bool `json:"resizeInUseVolumes,omitempty"`
}

// AffinityConfiguration says where the pods of a cluster run.
type AffinityConfiguration struct {
	// +optional
	EnablePodAntiAffinity *bool `json:"enablePodAntiAffinity,omitempty"`
	// +optional
	TopologyKey string `json:"topologyKey,omitempty"`
	// PodAntiAffinityType is "preferred" or "required".
	// +optional
	PodAntiAffinityType string `json:"podAntiAffinityType,omitempty"`
	// AdditionalPodAntiAffinity adds terms to the anti-affinity of the pods, which the topology
	// key above alone cannot spread over a second one.
	// +optional
	AdditionalPodAntiAffinity *corev1.PodAntiAffinity `json:"additionalPodAntiAffinity,omitempty"`
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
}

// RoleConfiguration is a PostgreSQL role CloudNativePG keeps in place.
type RoleConfiguration struct {
	Name string `json:"name"`
	// Ensure is "present", the default, or "absent".
	// +optional
	Ensure string `json:"ensure,omitempty"`
	// PasswordSecret names a Secret in the basic-auth format whose password is the role's;
	// PostgreSQL stores a password given as a SCRAM verifier as it is.
	// +optional
	PasswordSecret *LocalObjectReference `json:"passwordSecret,omitempty"`
	// ConnectionLimit is the number of concurrent connections the role may make, -1 for no limit.
	// +optional
	ConnectionLimit int64 `json:"connectionLimit,omitempty"`
	// +optional
	InRoles []string `json:"inRoles,omitempty"`
	// +optional
	Superuser bool `json:"superuser,omitempty"`
	// +optional
	CreateDB bool `json:"createdb,omitempty"`
	// +optional
	CreateRole bool `json:"createrole,omitempty"`
	// +optional
	Login bool `json:"login,omitempty"`
}

// ManagedConfiguration holds what CloudNativePG keeps in place inside PostgreSQL.
type ManagedConfiguration struct {
	// +optional
	Roles []RoleConfiguration `json:"roles,omitempty"`
}

// PluginConfiguration enables a plugin on a cluster, or names the plugin that serves an
// external cluster.
type PluginConfiguration struct {
	Name string `json:"name"`
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
	// IsWALArchiver makes the plugin archive the write-ahead log.
	// +optional
	IsWALArchiver *bool `json:"isWALArchiver,omitempty"`
	// +optional
	Parameters map[string]string `json:"parameters,omitempty"`
}

// BootstrapInitDB creates a new database cluster.
type BootstrapInitDB struct {
	// +optional
	Database string `json:"database,omitempty"`
	// +optional
	Owner string `json:"owner,omitempty"`
	// +optional
	Secret *LocalObjectReference `json:"secret,omitempty"`
	// +optional
	Encoding string `json:"encoding,omitempty"`
	// +optional
	LocaleCollate string `json:"localeCollate,omitempty"`
	// +optional
	LocaleCType string `json:"localeCType,omitempty"`
	// PostInitSQL runs as the superuser, in the postgres database, once the cluster exists.
	// +optional
	PostInitSQL []string `json:"postInitSQL,omitempty"`
}

// BackupSource names a Backup object to recover from.
type BackupSource struct {
	Name string `json:"name"`
}

// RecoveryTarget says where recovery stops. At most one of the targets is set.
type RecoveryTarget struct {
	// BackupID names the base backup to start from; the closest one before the target time when
	// empty.
	// +optional
	BackupID string `json:"backupID,omitempty"`
	// TargetTime is written in RFC 3339.
	// +optional
	TargetTime string `json:"targetTime,omitempty"`
	// +optional
	TargetImmediate *bool `json:"targetImmediate,omitempty"`
}

// BootstrapRecovery recovers a cluster from the backups and the write-ahead log of another.
type BootstrapRecovery struct {
	// Source names an external cluster.
	// +optional
	Source string `json:"source,omitempty"`
	// Backup names a Backup object of the namespace.
	// +optional
	Backup *BackupSource `json:"backup,omitempty"`
	// +optional
	RecoveryTarget *RecoveryTarget `json:"recoveryTarget,omitempty"`
	// Database and Owner name the application database of the recovered cluster and its owner,
	// as they do for an initdb.
	// +optional
	Database string `json:"database,omitempty"`
	// +optional
	Owner string `json:"owner,omitempty"`
}

// BootstrapConfiguration says how a cluster starts; exactly one field is set.
type BootstrapConfiguration struct {
	// +optional
	InitDB *BootstrapInitDB `json:"initdb,omitempty"`
	// +optional
	Recovery *BootstrapRecovery `json:"recovery,omitempty"`
}

// ExternalCluster is a cluster outside the one being defined, to recover from.
type ExternalCluster struct {
	Name string `json:"name"`
	// Plugin names the plugin that serves the cluster's backups and write-ahead log.
	// +optional
	Plugin *PluginConfiguration `json:"plugin,omitempty"`
}

// ClusterSpec is the desired state of a cluster of PostgreSQL servers.
type ClusterSpec struct {
	// +optional
	InheritedMetadata *EmbeddedObjectMetadata `json:"inheritedMetadata,omitempty"`
	// +optional
	ImageName string `json:"imageName,omitempty"`
	Instances int    `json:"instances"`
	// +optional
	PostgresConfiguration PostgresConfiguration `json:"postgresql,omitempty"`
	// +optional
	Bootstrap *BootstrapConfiguration `json:"bootstrap,omitempty"`
	// EnableSuperuserAccess is a pointer so that false is sent: CloudNativePG defaults to true.
	// +optional
	EnableSuperuserAccess *bool `json:"enableSuperuserAccess,omitempty"`
	// +optional
	StorageConfiguration StorageConfiguration `json:"storage,omitempty"`
	// +optional
	Affinity AffinityConfiguration `json:"affinity,omitempty"`
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
	// +optional
	Managed *ManagedConfiguration `json:"managed,omitempty"`
	// +optional
	Plugins []PluginConfiguration `json:"plugins,omitempty"`
	// +optional
	ExternalClusters []ExternalCluster `json:"externalClusters,omitempty"`
}

// CertificatesStatus names the Secrets of a cluster's certificates.
type CertificatesStatus struct {
	// +optional
	ServerCASecret string `json:"serverCASecret,omitempty"`
	// +optional
	ServerTLSSecret string `json:"serverTLSSecret,omitempty"`
	// +optional
	ClientCASecret string `json:"clientCASecret,omitempty"`
	// +optional
	ReplicationTLSSecret string `json:"replicationTLSSecret,omitempty"`
	// Expirations are the expiry dates of the certificates, by Secret name.
	// +optional
	Expirations map[string]string `json:"expirations,omitempty"`
}

// PasswordState tells which password of a managed role was applied.
type PasswordState struct {
	// ResourceVersion is the version of the password Secret that was applied.
	// +optional
	ResourceVersion string `json:"resourceVersion,omitempty"`
	// +optional
	TransactionID int64 `json:"transactionID,omitempty"`
}

// ManagedRolesStatus tells where the declared roles stand.
type ManagedRolesStatus struct {
	// ByStatus lists the role names by their status: reconciled, pending-reconciliation, ...
	// +optional
	ByStatus map[string][]string `json:"byStatus,omitempty"`
	// CannotReconcile lists, by role name, why a role could not be put in place.
	// +optional
	CannotReconcile map[string][]string `json:"cannotReconcile,omitempty"`
	// PasswordStatus tells, by role name, which version of its password Secret was applied.
	// +optional
	PasswordStatus map[string]PasswordState `json:"passwordStatus,omitempty"`
}

// ClusterStatus is the observed state of a cluster.
type ClusterStatus struct {
	// +optional
	Instances int `json:"instances,omitempty"`
	// +optional
	ReadyInstances int `json:"readyInstances,omitempty"`
	// +optional
	CurrentPrimary string `json:"currentPrimary,omitempty"`
	// +optional
	TargetPrimary string `json:"targetPrimary,omitempty"`
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	PhaseReason string `json:"phaseReason,omitempty"`
	// +optional
	WriteService string `json:"writeService,omitempty"`
	// +optional
	Certificates CertificatesStatus `json:"certificates,omitempty"`
	// +optional
	ManagedRolesStatus ManagedRolesStatus `json:"managedRolesStatus,omitempty"`
	// +optional
	FirstRecoverabilityPoint string `json:"firstRecoverabilityPoint,omitempty"`
	// +optional
	LastSuccessfulBackup string `json:"lastSuccessfulBackup,omitempty"`
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Cluster is a cluster of PostgreSQL servers: one primary and its replicas.
// +kubebuilder:object:root=true
type Cluster struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   ClusterSpec   `json:"spec"`
	Status ClusterStatus `json:"status,omitempty"`
}

// ClusterList is a list of clusters.
// +kubebuilder:object:root=true
type ClusterList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Cluster `json:"items"`
}

// DatabaseSpec is the desired state of a database of a cluster.
type DatabaseSpec struct {
	ClusterRef LocalObjectReference `json:"cluster"`
	// Ensure is "present", the default, or "absent".
	// +optional
	Ensure string `json:"ensure,omitempty"`
	Name   string `json:"name"`
	Owner  string `json:"owner"`
	// +optional
	Template string `json:"template,omitempty"`
	// +optional
	Encoding string `json:"encoding,omitempty"`
	// +optional
	LocaleCollate string `json:"localeCollate,omitempty"`
	// +optional
	LocaleCType string `json:"localeCType,omitempty"`
	// ReclaimPolicy is "retain", the default, or "delete": whether deleting the object drops
	// the database.
	// +optional
	ReclaimPolicy string `json:"databaseReclaimPolicy,omitempty"`
}

// DatabaseStatus is the observed state of a database.
type DatabaseStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Applied is true once the database is as declared.
	// +optional
	Applied *bool `json:"applied,omitempty"`
	// +optional
	Message string `json:"message,omitempty"`
}

// Database is a database of a cluster, declared apart from it.
// +kubebuilder:object:root=true
type Database struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   DatabaseSpec   `json:"spec"`
	Status DatabaseStatus `json:"status,omitempty"`
}

// DatabaseList is a list of databases.
// +kubebuilder:object:root=true
type DatabaseList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Database `json:"items"`
}

// BackupPluginConfiguration names the plugin that takes a backup.
type BackupPluginConfiguration struct {
	Name string `json:"name"`
	// +optional
	Parameters map[string]string `json:"parameters,omitempty"`
}

// BackupSpec is the desired state of a backup.
type BackupSpec struct {
	Cluster LocalObjectReference `json:"cluster"`
	// Method is "barmanObjectStore", "volumeSnapshot" or "plugin".
	// +optional
	Method string `json:"method,omitempty"`
	// +optional
	PluginConfiguration *BackupPluginConfiguration `json:"pluginConfiguration,omitempty"`
}

// BackupStatus is the observed state of a backup.
type BackupStatus struct {
	// BackupID is the identifier of the backup in the archive.
	// +optional
	BackupID string `json:"backupId,omitempty"`
	// +optional
	BackupName string `json:"backupName,omitempty"`
	// +optional
	ServerName string `json:"serverName,omitempty"`
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// +optional
	StoppedAt *metav1.Time `json:"stoppedAt,omitempty"`
	// +optional
	Error string `json:"error,omitempty"`
	// +optional
	Method string `json:"method,omitempty"`
}

// Backup is one backup of a cluster.
// +kubebuilder:object:root=true
type Backup struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   BackupSpec   `json:"spec"`
	Status BackupStatus `json:"status,omitempty"`
}

// BackupList is a list of backups.
// +kubebuilder:object:root=true
type BackupList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Backup `json:"items"`
}

// ScheduledBackupSpec is the desired state of a backup schedule.
type ScheduledBackupSpec struct {
	// Schedule is a cron expression with a leading seconds field: "0 0 3 * * *" is 03:00 every
	// day.
	Schedule string               `json:"schedule"`
	Cluster  LocalObjectReference `json:"cluster"`
	// +optional
	Suspend *bool `json:"suspend,omitempty"`
	// Immediate takes the first backup when the schedule is created.
	// +optional
	Immediate *bool `json:"immediate,omitempty"`
	// BackupOwnerReference is "none", "self" or "cluster": who owns the backups it makes.
	// +optional
	BackupOwnerReference string `json:"backupOwnerReference,omitempty"`
	// +optional
	Method string `json:"method,omitempty"`
	// +optional
	PluginConfiguration *BackupPluginConfiguration `json:"pluginConfiguration,omitempty"`
}

// ScheduledBackupStatus is the observed state of a backup schedule.
type ScheduledBackupStatus struct {
	// +optional
	LastCheckTime *metav1.Time `json:"lastCheckTime,omitempty"`
	// +optional
	LastScheduleTime *metav1.Time `json:"lastScheduleTime,omitempty"`
	// +optional
	NextScheduleTime *metav1.Time `json:"nextScheduleTime,omitempty"`
}

// ScheduledBackup makes backups of a cluster on a schedule.
// +kubebuilder:object:root=true
type ScheduledBackup struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   ScheduledBackupSpec   `json:"spec"`
	Status ScheduledBackupStatus `json:"status,omitempty"`
}

// ScheduledBackupList is a list of backup schedules.
// +kubebuilder:object:root=true
type ScheduledBackupList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ScheduledBackup `json:"items"`
}
