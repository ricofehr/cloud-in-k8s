package sql

import (
	"regexp"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

const (
	// BackendType and InstanceType are what every instance reports.
	BackendType  = "SECOND_GEN"
	InstanceType = "CLOUD_SQL_INSTANCE"

	maxInstanceNameLength = 98
)

// States of an instance, as Google names them.
const (
	StatePendingCreate = "PENDING_CREATE"
	StateRunnable      = "RUNNABLE"
	StateFailed        = "FAILED"
)

// Types of the addresses of an instance.
const (
	// AddressPrimary is the public address.
	AddressPrimary = "PRIMARY"
	// AddressPrivate is the address in the private network.
	AddressPrivate = "PRIVATE"
)

// IPAddress is an address an instance can be reached on.
type IPAddress struct {
	Type    string
	Address string
}

// ServerCACert is the certificate that signs the certificate of an instance's server.
type ServerCACert struct {
	Cert             string
	CommonName       string
	SHA1Fingerprint  string
	CertSerialNumber string
	ExpirationTime   time.Time
}

// CloneSource says an instance was cloned: from the data of another instance of the project,
// as it was at PointInTime, or from a backup the clone took first when that is zero.
type CloneSource struct {
	Instance string
	// InstanceUID names the incarnation of the source instance, since a name can be reused.
	InstanceUID string
	PointInTime time.Time
}

// RestoreRequest asks an instance to replace its data with a backup. Sequence counts the
// restores asked for, so that each one is acted on once.
type RestoreRequest struct {
	Sequence int64
	// SourceInstance and SourceInstanceUID name the instance that took the backup, SourceBackupRunID
	// the run.
	SourceInstance    string
	SourceInstanceUID string
	BackupRunID       int64
}

// RestoreRefusal is a restore request the platform refused to act on, and why.
type RestoreRefusal struct {
	Sequence int64
	Message  string
}

// Instance is a Cloud SQL instance.
type Instance struct {
	compute.Meta
	Region          string
	DatabaseVersion string
	Settings        Settings
	// BackendName names, in the cluster, what runs the instance; it is chosen when the instance
	// is created and never changes, whatever the instance is renamed after.
	BackendName string
	// Clone is set on an instance made by a clone.
	Clone *CloneSource
	// Restore is the latest restore asked for, if any.
	Restore *RestoreRequest
	// RestartSequence counts the restarts asked for, so that each one is acted on once.
	RestartSequence int64

	// The rest is what the platform observed.

	// State is the Google state of the instance; empty until the platform has acted.
	State       string
	IPAddresses []IPAddress
	ServerCA    *ServerCACert
	// GCEZone and SecondaryGCEZone are the zones of the primary and of the standby.
	GCEZone, SecondaryGCEZone string
	// RestoredSequence is the newest restore the platform completed.
	RestoredSequence int64
	// RefusedRestore is the newest restore request the platform refused to act on.
	RefusedRestore *RestoreRefusal
}

var instanceName = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,96}[a-z0-9])?$`)

// ValidInstanceName reports whether a string can name an instance.
func ValidInstanceName(name string) bool { return instanceName.MatchString(name) }

// ValidateInstanceName enforces Google's rules for an instance name: lower-case letters, digits
// and hyphens, a letter first, at most 98 characters. A name does not end with a hyphen, which
// Kubernetes would not take as an object name.
func ValidateInstanceName(name string) error {
	if !ValidInstanceName(name) {
		return apierror.New(apierror.InvalidArgument,
			"instance name %q must be 1 to %d characters of lower-case letters, digits and hyphens, start with a letter and not end with a hyphen",
			name, maxInstanceNameLength)
	}
	return nil
}

// StatePendingDelete is the state of an instance on its way out.
const StatePendingDelete = "PENDING_DELETE"

// ReportedState is the state the API reports: the one the platform observed, PENDING_CREATE
// until it has acted, FAILED when it gave up, and PENDING_DELETE while the instance goes away.
func (i Instance) ReportedState() string {
	switch {
	case i.Deleting:
		return StatePendingDelete
	case i.Failure != "" && i.State == "":
		return StateFailed
	case i.State == "":
		return StatePendingCreate
	}
	return i.State
}

// ConnectionName is the name clients use to connect to an instance: "<project>:<region>:<name>".
func (i Instance) ConnectionName() string {
	return i.ProjectID + ":" + i.Region + ":" + i.Name
}

// InsertRequest is what an instances.insert call asks for, before it is checked. The fields
// the platform refuses, and so never stores, travel beside the instance.
type InsertRequest struct {
	Instance Instance
	// RootPassword, MasterInstanceName, ReplicaNames and FailoverReplica are refused when set.
	RootPassword       string
	MasterInstanceName string
	ReplicaNames       []string
	FailoverReplica    string
}

// RootPasswordMessage explains why a password for the postgres user is refused.
const RootPasswordMessage = "the postgres user cannot be given a password or log in: " +
	"the platform gives administrative rights to the users the caller creates instead"

// PrepareInsert fills in the defaults of a new instance and checks it against the catalogue.
// The new instance starts at settings version 1.
func PrepareInsert(catalog Catalog, request *InsertRequest) error {
	instance := &request.Instance
	if err := ValidateInstanceName(instance.Name); err != nil {
		return err
	}
	if err := request.checkSupported(); err != nil {
		return err
	}
	if !compute.ValidName(instance.Region) {
		return apierror.New(apierror.InvalidArgument, "region %q is not a valid region name", instance.Region)
	}
	if err := catalog.CheckVersion(instance.DatabaseVersion); err != nil {
		return err
	}
	instance.Settings.Normalize()
	if err := instance.Settings.Validate(catalog, instance.DatabaseVersion); err != nil {
		return err
	}
	instance.Settings.SettingsVersion = 1
	return nil
}

func (r InsertRequest) checkSupported() error {
	switch {
	case r.RootPassword != "":
		return apierror.New(apierror.InvalidArgument, "rootPassword is not supported: %s", RootPasswordMessage)
	case r.MasterInstanceName != "":
		return apierror.New(apierror.InvalidArgument, "masterInstanceName is not supported: read replicas are not available")
	case len(r.ReplicaNames) > 0 || r.FailoverReplica != "":
		return apierror.New(apierror.InvalidArgument, "replicas are not supported: use availabilityType %s for a standby", Regional)
	}
	return nil
}

// CheckVersionUnchanged refuses a change of the database version of an instance; a version left
// empty is no change.
func CheckVersionUnchanged(current Instance, sent string) error {
	if sent != "" && sent != current.DatabaseVersion {
		return apierror.New(apierror.InvalidArgument,
			"databaseVersion cannot change from %s to %s after the instance is created", current.DatabaseVersion, sent)
	}
	return nil
}

// CheckDelete refuses to delete an instance that has deletion protection on.
func CheckDelete(instance Instance) error {
	if instance.Settings.DeletionProtection {
		return apierror.New(apierror.FailedPrecondition,
			"the instance %s has deletion protection enabled: turn settings.deletionProtectionEnabled off before deleting it", instance.Name)
	}
	return nil
}

// CheckRunning refuses a change of what an instance holds while its servers are stopped.
func CheckRunning(instance Instance) error {
	if instance.Settings.ActivationPolicy == Never {
		return apierror.New(apierror.FailedPrecondition,
			"the instance %s is stopped: set settings.activationPolicy to %s first", instance.Name, Always)
	}
	return nil
}
