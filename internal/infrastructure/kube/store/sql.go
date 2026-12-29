package store

import (
	"encoding/base32"
	"regexp"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

const (
	sqlInstanceKind = "SQLInstance"
	// maxChildNameLength is the longest database or user name: PostgreSQL's identifier limit.
	maxChildNameLength = 63
)

// nameEncoding writes a name with the characters an object name allows only: lower-case letters
// and digits. Unlike a hash it can be read back, so the object name keeps the real name apart
// from the spec.
var nameEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

var backupRunID = regexp.MustCompile(`^[0-9]{1,19}$`)

// instanceChildNaming names what an instance holds: its object name is the instance name, a
// dot, and the name of the database or user written with nameEncoding.
var instanceChildNaming = naming{
	validName:     func(name string) bool { return name != "" && len(name) <= maxChildNameLength },
	validLocation: sql.ValidInstanceName,
	key: func(instance, name string) string {
		return domain.ObjectKey(instance, nameEncoding.EncodeToString([]byte(name)))
	},
	split: func(key string) (string, string) {
		instance, encoded := domain.SplitObjectKey(key)
		name, err := nameEncoding.DecodeString(encoded)
		if err != nil {
			return instance, encoded
		}
		return instance, string(name)
	},
}

// backupRunNaming names a backup run <instance>.<id>.
var backupRunNaming = naming{
	validName: backupRunID.MatchString, validLocation: sql.ValidInstanceName,
	key: domain.ObjectKey, split: domain.SplitObjectKey,
}

var instanceNaming = naming{
	validName: sql.ValidInstanceName, validLocation: sql.ValidInstanceName,
	key: domain.ObjectKey, split: domain.SplitObjectKey,
}

func toSQLSpecSettings(settings sql.Settings) v1alpha1.SQLSettings {
	spec := v1alpha1.SQLSettings{
		Tier: settings.Tier, AvailabilityType: string(settings.AvailabilityType), ActivationPolicy: string(settings.ActivationPolicy),
		DataDiskSizeGB: settings.DataDiskSizeGB, DeletionProtectionEnabled: settings.DeletionProtection,
		UserLabels: settings.UserLabels, SettingsVersion: settings.SettingsVersion, Unused: settings.Unused,
		IPConfiguration: v1alpha1.SQLIPConfiguration{
			IPv4Enabled: settings.IPConfiguration.IPv4Enabled, PrivateNetwork: settings.IPConfiguration.PrivateNetwork,
			AllocatedIPRange: settings.IPConfiguration.AllocatedIPRange, SSLMode: settings.IPConfiguration.SSLMode,
			RequireSSL: settings.IPConfiguration.RequireSSL,
		},
		BackupConfiguration: v1alpha1.SQLBackupConfiguration{
			Enabled: settings.BackupConfiguration.Enabled, StartTime: settings.BackupConfiguration.StartTime,
			PointInTimeRecoveryEnabled:  settings.BackupConfiguration.PointInTimeRecoveryEnabled,
			TransactionLogRetentionDays: settings.BackupConfiguration.TransactionLogRetentionDays,
			RetainedBackups:             settings.BackupConfiguration.RetainedBackups,
		},
	}
	for _, flag := range settings.DatabaseFlags {
		spec.DatabaseFlags = append(spec.DatabaseFlags, v1alpha1.SQLDatabaseFlag{Name: flag.Name, Value: flag.Value})
	}
	for _, network := range settings.IPConfiguration.AuthorizedNetworks {
		spec.IPConfiguration.AuthorizedNetworks = append(spec.IPConfiguration.AuthorizedNetworks,
			v1alpha1.SQLAuthorizedNetwork{Name: network.Name, Value: network.Value})
	}
	return spec
}

func fromSQLSpecSettings(spec v1alpha1.SQLSettings) sql.Settings {
	settings := sql.Settings{
		Tier: spec.Tier, AvailabilityType: sql.Availability(spec.AvailabilityType), ActivationPolicy: sql.ActivationPolicy(spec.ActivationPolicy),
		DataDiskSizeGB: spec.DataDiskSizeGB, DeletionProtection: spec.DeletionProtectionEnabled,
		UserLabels: spec.UserLabels, SettingsVersion: spec.SettingsVersion, Unused: spec.Unused,
		IPConfiguration: sql.IPConfiguration{
			IPv4Enabled: spec.IPConfiguration.IPv4Enabled, PrivateNetwork: spec.IPConfiguration.PrivateNetwork,
			AllocatedIPRange: spec.IPConfiguration.AllocatedIPRange, SSLMode: spec.IPConfiguration.SSLMode,
			RequireSSL: spec.IPConfiguration.RequireSSL,
		},
		BackupConfiguration: sql.BackupConfiguration{
			Enabled: spec.BackupConfiguration.Enabled, StartTime: spec.BackupConfiguration.StartTime,
			PointInTimeRecoveryEnabled:  spec.BackupConfiguration.PointInTimeRecoveryEnabled,
			TransactionLogRetentionDays: spec.BackupConfiguration.TransactionLogRetentionDays,
			RetainedBackups:             spec.BackupConfiguration.RetainedBackups,
		},
	}
	for _, flag := range spec.DatabaseFlags {
		settings.DatabaseFlags = append(settings.DatabaseFlags, sql.DatabaseFlag{Name: flag.Name, Value: flag.Value})
	}
	for _, network := range spec.IPConfiguration.AuthorizedNetworks {
		settings.IPConfiguration.AuthorizedNetworks = append(settings.IPConfiguration.AuthorizedNetworks,
			sql.AuthorizedNetwork{Name: network.Name, Value: network.Value})
	}
	return settings
}

func timeOrZero(t *metav1.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.Time
}

func timeOrNil(t time.Time) *metav1.Time {
	if t.IsZero() {
		return nil
	}
	return &metav1.Time{Time: t}
}

func writeSQLInstance(instance sql.Instance, object *v1alpha1.SQLInstance) {
	object.Spec = v1alpha1.SQLInstanceSpec{
		ID: formatID(instance.ID), Region: instance.Region, DatabaseVersion: instance.DatabaseVersion,
		BackendName: instance.BackendName, Settings: toSQLSpecSettings(instance.Settings),
		RestartSequence: instance.RestartSequence,
	}
	if clone := instance.Clone; clone != nil {
		object.Spec.Clone = &v1alpha1.SQLCloneSource{
			SourceInstance: clone.Instance, SourceUID: clone.InstanceUID, PointInTime: timeOrNil(clone.PointInTime),
		}
	}
	if restore := instance.Restore; restore != nil {
		object.Spec.Restore = &v1alpha1.SQLRestoreRequest{
			Sequence: restore.Sequence, SourceInstance: restore.SourceInstance, SourceUID: restore.SourceInstanceUID,
			BackupRunID: strconv.FormatInt(restore.BackupRunID, 10),
		}
	}
}

// SQLInstanceFromObject builds an instance from its custom resource, metadata excepted.
func SQLInstanceFromObject(object *v1alpha1.SQLInstance) sql.Instance {
	spec, status := object.Spec, object.Status
	instance := sql.Instance{
		Meta:   domain.Meta{ID: parseID(spec.ID)},
		Region: spec.Region, DatabaseVersion: spec.DatabaseVersion, BackendName: spec.BackendName,
		Settings: fromSQLSpecSettings(spec.Settings), RestartSequence: spec.RestartSequence,
		State: status.State, GCEZone: status.GCEZone, SecondaryGCEZone: status.SecondaryGCEZone,
		RestoredSequence: status.RestoredSequence,
	}
	if refusal := status.RefusedRestore; refusal != nil {
		instance.RefusedRestore = &sql.RestoreRefusal{Sequence: refusal.Sequence, Message: refusal.Message}
	}
	if clone := spec.Clone; clone != nil {
		instance.Clone = &sql.CloneSource{Instance: clone.SourceInstance, InstanceUID: clone.SourceUID, PointInTime: timeOrZero(clone.PointInTime)}
	}
	if restore := spec.Restore; restore != nil {
		runID, _ := strconv.ParseInt(restore.BackupRunID, 10, 64)
		instance.Restore = &sql.RestoreRequest{
			Sequence: restore.Sequence, SourceInstance: restore.SourceInstance, SourceInstanceUID: restore.SourceUID, BackupRunID: runID,
		}
	}
	for _, address := range status.IPAddresses {
		instance.IPAddresses = append(instance.IPAddresses, sql.IPAddress{Type: address.Type, Address: address.IPAddress})
	}
	if ca := status.ServerCACert; ca != nil {
		instance.ServerCA = &sql.ServerCACert{
			Cert: ca.Cert, CommonName: ca.CommonName, SHA1Fingerprint: ca.SHA1Fingerprint,
			CertSerialNumber: ca.CertSerialNumber, ExpirationTime: timeOrZero(ca.ExpirationTime),
		}
	}
	return instance
}

// NewSQLInstances returns the store of Cloud SQL instances, each stored under its name.
func NewSQLInstances(kubeClient client.Client) *Compute[sql.Instance, *v1alpha1.SQLInstance] {
	return &Compute[sql.Instance, *v1alpha1.SQLInstance]{
		client: kubeClient, label: "instance", naming: &instanceNaming,
		newObject: func() *v1alpha1.SQLInstance { return &v1alpha1.SQLInstance{} },
		newList:   func() client.ObjectList { return &v1alpha1.SQLInstanceList{} },
		region:    func(sql.Instance) string { return "" },
		meta:      func(instance *sql.Instance) *domain.Meta { return &instance.Meta },
		status:    func(object *v1alpha1.SQLInstance) v1alpha1.ComputeStatus { return object.Status.ComputeStatus },
		write:     writeSQLInstance,
		read:      SQLInstanceFromObject,
	}
}

// instanceOwner makes the instance, when its UID is known, the owner of what it holds, so that
// it goes with the instance.
func instanceOwner(instanceName, instanceUID string) []metav1.OwnerReference {
	if instanceUID == "" {
		return nil
	}
	return []metav1.OwnerReference{{
		APIVersion: v1alpha1.GroupVersion.String(), Kind: sqlInstanceKind, Name: instanceName,
		UID: types.UID(instanceUID), BlockOwnerDeletion: &blockOwnerDeletion,
	}}
}

func ownerInstanceUID(object client.Object) string {
	for _, owner := range object.GetOwnerReferences() {
		if owner.Kind == sqlInstanceKind {
			return string(owner.UID)
		}
	}
	return ""
}

// NewSQLDatabases returns the store of the databases of instances. A database is addressed by
// its instance, the location, and its name.
func NewSQLDatabases(kubeClient client.Client) *Compute[sql.Database, *v1alpha1.SQLDatabase] {
	return &Compute[sql.Database, *v1alpha1.SQLDatabase]{
		client: kubeClient, label: "database", naming: &instanceChildNaming,
		newObject: func() *v1alpha1.SQLDatabase { return &v1alpha1.SQLDatabase{} },
		newList:   func() client.ObjectList { return &v1alpha1.SQLDatabaseList{} },
		region:    func(database sql.Database) string { return database.Instance },
		meta:      func(database *sql.Database) *domain.Meta { return &database.Meta },
		status:    func(object *v1alpha1.SQLDatabase) v1alpha1.ComputeStatus { return object.Status },
		write: func(database sql.Database, object *v1alpha1.SQLDatabase) {
			object.Spec = v1alpha1.SQLDatabaseSpec{
				Instance: database.Instance, Name: database.Name, Charset: database.Charset, Collation: database.Collation,
			}
			object.OwnerReferences = instanceOwner(database.Instance, database.InstanceUID)
		},
		read: func(object *v1alpha1.SQLDatabase) sql.Database {
			return sql.Database{
				Instance: object.Spec.Instance, InstanceUID: ownerInstanceUID(object),
				Charset: object.Spec.Charset, Collation: object.Spec.Collation,
			}
		},
	}
}

// NewSQLUsers returns the store of the users of instances. A user is addressed by its instance,
// the location, and its name.
func NewSQLUsers(kubeClient client.Client) *Compute[sql.User, *v1alpha1.SQLUser] {
	return &Compute[sql.User, *v1alpha1.SQLUser]{
		client: kubeClient, label: "user", naming: &instanceChildNaming,
		newObject: func() *v1alpha1.SQLUser { return &v1alpha1.SQLUser{} },
		newList:   func() client.ObjectList { return &v1alpha1.SQLUserList{} },
		region:    func(user sql.User) string { return user.Instance },
		meta:      func(user *sql.User) *domain.Meta { return &user.Meta },
		status:    func(object *v1alpha1.SQLUser) v1alpha1.ComputeStatus { return object.Status },
		write: func(user sql.User, object *v1alpha1.SQLUser) {
			object.Spec = v1alpha1.SQLUserSpec{
				Instance: user.Instance, Name: user.Name, Type: user.Type, PasswordVerifier: user.PasswordVerifier,
			}
			object.OwnerReferences = instanceOwner(user.Instance, user.InstanceUID)
		},
		read: func(object *v1alpha1.SQLUser) sql.User {
			return sql.User{
				Instance: object.Spec.Instance, InstanceUID: ownerInstanceUID(object), Type: object.Spec.Type,
				PasswordVerifier: object.Spec.PasswordVerifier,
			}
		},
	}
}

// newOnDemandBackupRuns returns the store of the on-demand backup runs of instances. A run is
// addressed by its instance, the location, and its id written in decimal.
func newOnDemandBackupRuns(kubeClient client.Client) *Compute[sql.BackupRun, *v1alpha1.SQLBackupRun] {
	return &Compute[sql.BackupRun, *v1alpha1.SQLBackupRun]{
		client: kubeClient, label: "backup run", naming: &backupRunNaming,
		newObject: func() *v1alpha1.SQLBackupRun { return &v1alpha1.SQLBackupRun{} },
		newList:   func() client.ObjectList { return &v1alpha1.SQLBackupRunList{} },
		region:    func(run sql.BackupRun) string { return run.Instance },
		meta:      func(run *sql.BackupRun) *domain.Meta { return &run.Meta },
		status:    func(object *v1alpha1.SQLBackupRun) v1alpha1.ComputeStatus { return object.Status.ComputeStatus },
		write: func(run sql.BackupRun, object *v1alpha1.SQLBackupRun) {
			object.Spec = v1alpha1.SQLBackupRunSpec{
				Instance: run.Instance, BackupID: strconv.FormatInt(run.ID, 10), Type: run.Type, Description: run.Description,
			}
			object.OwnerReferences = instanceOwner(run.Instance, run.InstanceUID)
		},
		read: func(object *v1alpha1.SQLBackupRun) sql.BackupRun {
			id, _ := strconv.ParseInt(object.Spec.BackupID, 10, 64)
			run := sql.BackupRun{
				ID: id, Instance: object.Spec.Instance, InstanceUID: ownerInstanceUID(object), Type: object.Spec.Type,
				Description: object.Spec.Description, Status: object.Status.Phase, ErrorMessage: object.Status.Error,
				StartTime: timeOrZero(object.Status.StartTime), EndTime: timeOrZero(object.Status.EndTime),
			}
			if run.Status == "" {
				run.Status = sql.BackupEnqueued
			}
			return run
		},
	}
}
