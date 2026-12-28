package sql

import (
	"fmt"
	"net/netip"
	"regexp"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

// Availability says how many servers an instance runs.
type Availability string

const (
	// Zonal runs one server.
	Zonal Availability = "ZONAL"
	// Regional runs two, one of them a standby that takes over when the primary fails.
	Regional Availability = "REGIONAL"
)

// ActivationPolicy says whether the servers of an instance run.
type ActivationPolicy string

const (
	// Always keeps the servers running.
	Always ActivationPolicy = "ALWAYS"
	// Never stops the servers and keeps the data and the addresses.
	Never ActivationPolicy = "NEVER"
	// OnDemand is Google's third policy, which this platform refuses.
	OnDemand ActivationPolicy = "ON_DEMAND"
)

// SSL modes of the connections to an instance.
const (
	SSLAllowUnencrypted      = "ALLOW_UNENCRYPTED_AND_ENCRYPTED"
	SSLEncryptedOnly         = "ENCRYPTED_ONLY"
	SSLTrustedClientRequired = "TRUSTED_CLIENT_CERTIFICATE_REQUIRED"
)

const (
	// DefaultDiskSizeGB is the data disk of an instance that states none.
	DefaultDiskSizeGB = 10
	// MinDiskSizeGB is the smallest data disk, as Google's.
	MinDiskSizeGB = 10

	// DefaultRetainedBackups is how many automated backups an instance keeps.
	DefaultRetainedBackups = 7
	maxRetainedBackups     = 365
	// DefaultLogRetentionDays is how long the write-ahead log is kept for point-in-time recovery.
	DefaultLogRetentionDays = 7
	maxLogRetentionDays     = 7
	// DefaultBackupStartTime is the hour (UTC) the daily backup starts in when none is given.
	DefaultBackupStartTime = "00:00"

	maxUserLabels = 64
)

// AuthorizedNetwork is a source range allowed to connect to the public address.
type AuthorizedNetwork struct {
	Name string
	// Value is an address or a CIDR range.
	Value string
}

// IPConfiguration says how clients reach an instance.
type IPConfiguration struct {
	// IPv4Enabled gives the instance a public address.
	IPv4Enabled bool
	// PrivateNetwork is the network whose private services access connection gives the instance
	// its private address, as the caller wrote it; empty for none.
	PrivateNetwork string
	// AllocatedIPRange names the reserved range the private block comes from; any when empty.
	AllocatedIPRange   string
	AuthorizedNetworks []AuthorizedNetwork
	SSLMode            string
	RequireSSL         bool
}

// RequiresTLS tells whether clear-text connections are refused.
func (c IPConfiguration) RequiresTLS() bool {
	return c.RequireSSL || c.SSLMode == SSLEncryptedOnly
}

// Network returns the name of the private network inside the project, empty when the instance
// has none.
func (c IPConfiguration) Network(projectID string) (string, error) {
	if c.PrivateNetwork == "" {
		return "", nil
	}
	reference, err := compute.ParseReference(c.PrivateNetwork, compute.Networks, projectID, "")
	if err != nil {
		return "", apierror.New(apierror.InvalidArgument, "privateNetwork %q must name a network of the project", c.PrivateNetwork)
	}
	return reference.Name, nil
}

// BackupConfiguration says when an instance is backed up and how long its history is kept.
type BackupConfiguration struct {
	Enabled bool
	// StartTime is the hour, UTC, the daily backup starts in, written "HH:MM".
	StartTime                   string
	PointInTimeRecoveryEnabled  bool
	TransactionLogRetentionDays int64
	// RetainedBackups is how many automated backups are kept.
	RetainedBackups int64
}

// Settings are the settings of an instance, as Google's API carries them.
type Settings struct {
	Tier             string
	AvailabilityType Availability
	ActivationPolicy ActivationPolicy
	// DataDiskSizeGB is the size of the storage of each server.
	DataDiskSizeGB      int64
	DatabaseFlags       []DatabaseFlag
	DeletionProtection  bool
	IPConfiguration     IPConfiguration
	BackupConfiguration BackupConfiguration
	UserLabels          map[string]string
	SettingsVersion     int64
	// Unused holds, as the JSON the caller sent, the settings that mean nothing on this
	// platform (diskAutoresize, pricingPlan, maintenanceWindow, ...): they are returned as sent.
	Unused string
}

var backupStartTime = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Normalize fills in the defaults of the settings a caller left out.
func (s *Settings) Normalize() {
	if s.AvailabilityType == "" {
		s.AvailabilityType = Zonal
	}
	if s.ActivationPolicy == "" {
		s.ActivationPolicy = Always
	}
	if s.DataDiskSizeGB == 0 {
		s.DataDiskSizeGB = DefaultDiskSizeGB
	}
	backup := &s.BackupConfiguration
	if backup.Enabled && backup.StartTime == "" {
		backup.StartTime = DefaultBackupStartTime
	}
	if backup.Enabled && backup.RetainedBackups == 0 {
		backup.RetainedBackups = DefaultRetainedBackups
	}
	if backup.PointInTimeRecoveryEnabled && backup.TransactionLogRetentionDays == 0 {
		backup.TransactionLogRetentionDays = DefaultLogRetentionDays
	}
}

// Validate checks settings that were Normalized against what the installation offers for the
// database version.
func (s Settings) Validate(catalog Catalog, databaseVersion string) error {
	tier, err := catalog.Tier(s.Tier)
	if err != nil {
		return err
	}
	if err := s.validateShape(tier); err != nil {
		return err
	}
	if err := catalog.CheckFlags(databaseVersion, s.DatabaseFlags); err != nil {
		return err
	}
	if err := s.IPConfiguration.validate(catalog.Capabilities); err != nil {
		return err
	}
	return s.BackupConfiguration.validate(catalog.Capabilities)
}

func (s Settings) validateShape(tier Tier) error {
	switch s.AvailabilityType {
	case Zonal, Regional:
	default:
		return apierror.New(apierror.InvalidArgument, "availabilityType %q must be %s or %s", s.AvailabilityType, Zonal, Regional)
	}
	switch s.ActivationPolicy {
	case Always, Never:
	case OnDemand:
		return apierror.New(apierror.InvalidArgument, "activationPolicy %s is not supported: use %s or %s", OnDemand, Always, Never)
	default:
		return apierror.New(apierror.InvalidArgument, "activationPolicy %q must be %s or %s", s.ActivationPolicy, Always, Never)
	}
	if s.DataDiskSizeGB < MinDiskSizeGB {
		return apierror.New(apierror.InvalidArgument, "dataDiskSizeGb must be at least %d", MinDiskSizeGB)
	}
	if s.DataDiskSizeGB > tier.DiskQuotaGB {
		return apierror.New(apierror.InvalidArgument,
			"dataDiskSizeGb %d is above the %d GB the tier %s takes", s.DataDiskSizeGB, tier.DiskQuotaGB, tier.Name)
	}
	if len(s.UserLabels) > maxUserLabels {
		return apierror.New(apierror.InvalidArgument, "userLabels holds at most %d labels", maxUserLabels)
	}
	return nil
}

func (c IPConfiguration) validate(capabilities Capabilities) error {
	if !c.IPv4Enabled && c.PrivateNetwork == "" {
		return apierror.New(apierror.InvalidArgument,
			"the instance has no address: enable ipv4Enabled, name a privateNetwork, or both")
	}
	if c.IPv4Enabled && !capabilities.PublicIP {
		return apierror.New(apierror.InvalidArgument, "ipv4Enabled is not supported: this platform has no external network")
	}
	if c.PrivateNetwork != "" && !capabilities.PrivateIP {
		return apierror.New(apierror.InvalidArgument, "privateNetwork is not supported: this platform has no private services access")
	}
	if c.AllocatedIPRange != "" && c.PrivateNetwork == "" {
		return apierror.New(apierror.InvalidArgument, "allocatedIpRange needs a privateNetwork")
	}
	switch c.SSLMode {
	case "", SSLAllowUnencrypted, SSLEncryptedOnly:
	case SSLTrustedClientRequired:
		return apierror.New(apierror.InvalidArgument,
			"sslMode %s is not supported: client certificates are not checked, use %s", c.SSLMode, SSLEncryptedOnly)
	default:
		return apierror.New(apierror.InvalidArgument, "sslMode %q is not one of %s, %s",
			c.SSLMode, SSLAllowUnencrypted, SSLEncryptedOnly)
	}
	for _, network := range c.AuthorizedNetworks {
		if !validSource(network.Value) {
			return apierror.New(apierror.InvalidArgument, "authorizedNetworks value %q is not an IPv4 address or range", network.Value)
		}
	}
	return nil
}

func validSource(value string) bool {
	if prefix, err := netip.ParsePrefix(value); err == nil {
		return prefix.Addr().Is4()
	}
	address, err := netip.ParseAddr(value)
	return err == nil && address.Is4()
}

func (b BackupConfiguration) validate(capabilities Capabilities) error {
	if b.Enabled {
		if err := capabilities.CheckBackups(); err != nil {
			return err
		}
	}
	if b.PointInTimeRecoveryEnabled && !b.Enabled {
		return apierror.New(apierror.InvalidArgument, "pointInTimeRecoveryEnabled needs backupConfiguration.enabled")
	}
	if !b.Enabled {
		return nil
	}
	if !backupStartTime.MatchString(b.StartTime) {
		return apierror.New(apierror.InvalidArgument, "backupConfiguration.startTime %q must be written HH:MM, in UTC", b.StartTime)
	}
	if b.RetainedBackups < 1 || b.RetainedBackups > maxRetainedBackups {
		return apierror.New(apierror.InvalidArgument, "retainedBackups must be between 1 and %d", maxRetainedBackups)
	}
	if b.PointInTimeRecoveryEnabled && (b.TransactionLogRetentionDays < 1 || b.TransactionLogRetentionDays > maxLogRetentionDays) {
		return apierror.New(apierror.InvalidArgument, "transactionLogRetentionDays must be between 1 and %d", maxLogRetentionDays)
	}
	return nil
}

// StartHour returns the hour of the day the daily backup starts in.
func (b BackupConfiguration) StartHour() int {
	hour, err := time.Parse("15:04", b.StartTime)
	if err != nil {
		return 0
	}
	return hour.Hour()
}

// Schedule is the cron expression, with the leading seconds field CloudNativePG reads, of the
// daily backup: minute 0 of the hour the backup window starts in.
func (b BackupConfiguration) Schedule() string {
	return fmt.Sprintf("0 0 %d * * *", b.StartHour())
}

// RetentionPolicy is the recovery window the backup store keeps, the retained backups counted
// in days: Barman keeps a window of time, not a number of backups.
func (b BackupConfiguration) RetentionPolicy() string {
	return fmt.Sprintf("%dd", b.RetainedBackups)
}

// settingsVersionMismatch builds the error that refuses a change made on settings that are not
// the current ones any more.
func settingsVersionMismatch(sent, current int64) error {
	return apierror.New(apierror.Aborted,
		"the settings version %d is not the current one, %d: read the instance again and retry", sent, current)
}

// ApplySettings checks a change of the settings of an instance and returns the settings to
// store: the proposed ones, one version later. The proposed settings must carry the version
// they were made on.
func ApplySettings(catalog Catalog, current Instance, proposed Settings) (Settings, error) {
	if proposed.SettingsVersion != current.Settings.SettingsVersion {
		return Settings{}, settingsVersionMismatch(proposed.SettingsVersion, current.Settings.SettingsVersion)
	}
	proposed.Normalize()
	if err := proposed.Validate(catalog, current.DatabaseVersion); err != nil {
		return Settings{}, err
	}
	if proposed.DataDiskSizeGB < current.Settings.DataDiskSizeGB {
		return Settings{}, apierror.New(apierror.InvalidArgument,
			"dataDiskSizeGb cannot shrink from %d to %d: a disk can only grow", current.Settings.DataDiskSizeGB, proposed.DataDiskSizeGB)
	}
	if err := checkPrivateNetworkUnchanged(current, proposed.IPConfiguration); err != nil {
		return Settings{}, err
	}
	proposed.SettingsVersion = current.Settings.SettingsVersion + 1
	return proposed, nil
}

// checkPrivateNetworkUnchanged refuses a change of the private network or of the reserved range
// of an instance that has a private address: its block is taken once, from that range of that
// network, and its proxy keeps it, so a change would be reported and never made. An instance
// with no private network can be given one.
func checkPrivateNetworkUnchanged(current Instance, proposed IPConfiguration) error {
	was := current.Settings.IPConfiguration
	if was.PrivateNetwork == "" {
		return nil
	}
	wasNetwork, err := was.Network(current.ProjectID)
	if err != nil {
		return err
	}
	network, err := proposed.Network(current.ProjectID)
	if err != nil {
		return err
	}
	if network != wasNetwork || proposed.AllocatedIPRange != was.AllocatedIPRange {
		return apierror.New(apierror.InvalidArgument,
			"privateNetwork and allocatedIpRange cannot change once the instance has a private address: create a new instance to use another")
	}
	return nil
}
