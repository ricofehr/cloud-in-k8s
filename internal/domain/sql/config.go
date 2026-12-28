package sql

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
)

const (
	// DefaultInstanceQuota is how many instances a project may hold when the configuration
	// states no quota.
	DefaultInstanceQuota = 4
	// DefaultCNPGNamespace is where the CloudNativePG operator runs when the configuration
	// does not say.
	DefaultCNPGNamespace = "cnpg-system"
)

var (
	versionName = regexp.MustCompile(`^POSTGRES_([0-9]{1,3})$`)
	// pinnedImage is a container image reference that carries a digest.
	pinnedImage   = regexp.MustCompile(`^[^\s@]+@sha256:[0-9a-f]{64}$`)
	namespaceName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	tierName      = regexp.MustCompile(`^[a-z][-a-z0-9]{0,62}$`)
	flagName      = regexp.MustCompile(`^[a-z_][a-z0-9_.]{0,127}$`)
	bucketName    = regexp.MustCompile(`^[a-z0-9][-a-z0-9.]{1,61}[a-z0-9]$`)
	secretName    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)
	regionName    = regexp.MustCompile(`^[a-z0-9-]{0,63}$`)
)

// MinimumPostgresMajor is the oldest PostgreSQL major version an instance may run. The roles of
// users hold CREATEROLE, which only PostgreSQL 16 and later bounds: a role that has it cannot grant
// a membership it holds no ADMIN OPTION on.
const MinimumPostgresMajor = 16

// Keys of the Secret that holds the credentials of the backup store.
const (
	// AccessKeyIDKey and SecretAccessKeyKey hold the access key and its secret, and RegionKey the
	// region the controller adds to the copy of the Secret it makes for each instance.
	AccessKeyIDKey     = "ACCESS_KEY_ID"
	SecretAccessKeyKey = "ACCESS_SECRET_KEY"
	RegionKey          = "REGION"
)

// BackupStore is the S3-compatible store the backups and the archived write-ahead log of the
// instances go to. Its zero value is no store: instances cannot be backed up.
type BackupStore struct {
	// Endpoint is the URL of the store; empty for the provider's own endpoint.
	Endpoint string
	Bucket   string
	Region   string
	// CredentialsSecret names the Secret of the platform's namespace holding the access key of
	// the store under AccessKeyIDKey and SecretAccessKeyKey.
	CredentialsSecret string
	// EgressCIDRs are the address ranges the servers of an instance may reach the store at. When
	// none is given, the servers may reach the port of the store at the address of its endpoint
	// if that is an IP address, and at every address if it is a name.
	EgressCIDRs []string
}

// Configured tells whether the installation has a backup store: egress ranges alone are not one.
func (s BackupStore) Configured() bool {
	return s.Endpoint != "" || s.Bucket != "" || s.Region != "" || s.CredentialsSecret != ""
}

// DestinationPath is where one instance keeps its backups and its archived log: below the
// number of its project and its own UID, so that an instance created again under the same name
// never meets the files of the one before.
func (s BackupStore) DestinationPath(projectNumber, instanceUID string) string {
	return "s3://" + s.Bucket + "/" + projectNumber + "/" + instanceUID + "/"
}

func (s BackupStore) validate() error {
	if !bucketName.MatchString(s.Bucket) {
		return errors.New("sql.backupStore needs a bucket, written as an S3 bucket name")
	}
	if !secretName.MatchString(s.CredentialsSecret) {
		return errors.New("sql.backupStore needs a credentialsSecret, the name of a Secret")
	}
	if !regionName.MatchString(s.Region) {
		return fmt.Errorf("sql.backupStore.region %q is not a region name", s.Region)
	}
	if s.Endpoint != "" {
		endpoint, err := url.Parse(s.Endpoint)
		if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Host == "" {
			return fmt.Errorf("sql.backupStore.endpoint %q must be an http or https URL", s.Endpoint)
		}
	}
	for _, cidr := range s.EgressCIDRs {
		if _, err := netip.ParsePrefix(cidr); err != nil {
			return fmt.Errorf("sql.backupStore.egressCIDRs: %q is not a CIDR range", cidr)
		}
	}
	return nil
}

// Config is the part of an installation's configuration that concerns Cloud SQL.
type Config struct {
	// Enabled tells whether the installation has the SQL backend. Without it the API answers
	// UNIMPLEMENTED.
	Enabled bool
	// InstanceQuota is how many instances one project may hold, the default applied.
	InstanceQuota int
	// Catalog holds what the configuration offers; its Capabilities depend on the other
	// backends and are set by the caller.
	Catalog Catalog
	// Images maps each database version of the catalogue to the container image that runs it,
	// pinned by digest.
	Images map[string]string
	// StorageClass is the class of the volumes of the instances; empty for the cluster's
	// default one.
	StorageClass string
	// CNPGNamespace is the namespace the CloudNativePG operator runs in, the default applied.
	CNPGNamespace string
	// BackupStore is where backups go; none when it is not configured.
	BackupStore BackupStore
}

type configFile struct {
	SQLBackend struct {
		Enabled bool `json:"enabled"`
	} `json:"sqlBackend"`
	SQL struct {
		InstanceQuota int    `json:"instanceQuota"`
		StorageClass  string `json:"storageClass"`
		CNPGNamespace string `json:"cnpgNamespace"`
		BackupStore   struct {
			Endpoint          string   `json:"endpoint"`
			Bucket            string   `json:"bucket"`
			Region            string   `json:"region"`
			CredentialsSecret string   `json:"credentialsSecret"`
			EgressCIDRs       []string `json:"egressCIDRs"`
		} `json:"backupStore"`
		Versions []struct {
			Name  string `json:"name"`
			Image string `json:"image"`
		} `json:"versions"`
		Tiers []struct {
			Name        string `json:"name"`
			MilliCPU    int64  `json:"milliCpu"`
			RAMBytes    int64  `json:"ramBytes"`
			DiskQuotaGB int64  `json:"diskQuotaGb"`
		} `json:"tiers"`
		Flags []struct {
			Name            string   `json:"name"`
			Type            FlagType `json:"type"`
			Min             int64    `json:"min"`
			Max             int64    `json:"max"`
			Allowed         []string `json:"allowed"`
			RequiresRestart bool     `json:"requiresRestart"`
			Versions        []string `json:"versions"`
		} `json:"flags"`
	} `json:"sql"`
}

// ParseConfig reads the Cloud SQL settings of the JSON configuration of an installation. An
// installation that does not enable the backend is not checked further, whatever it lists.
func ParseConfig(raw []byte) (Config, error) {
	var file configFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return Config{}, fmt.Errorf("the configuration is not valid JSON: %w", err)
	}
	config := Config{
		Enabled: file.SQLBackend.Enabled, InstanceQuota: file.SQL.InstanceQuota,
		StorageClass: file.SQL.StorageClass, CNPGNamespace: file.SQL.CNPGNamespace, Images: map[string]string{},
		BackupStore: BackupStore(file.SQL.BackupStore),
	}
	if config.InstanceQuota == 0 {
		config.InstanceQuota = DefaultInstanceQuota
	}
	if config.CNPGNamespace == "" {
		config.CNPGNamespace = DefaultCNPGNamespace
	}
	for _, version := range file.SQL.Versions {
		config.Catalog.Versions = append(config.Catalog.Versions, version.Name)
		config.Images[version.Name] = version.Image
	}
	for _, tier := range file.SQL.Tiers {
		config.Catalog.Tiers = append(config.Catalog.Tiers, Tier{
			Name: tier.Name, MilliCPU: tier.MilliCPU, RAMBytes: tier.RAMBytes, DiskQuotaGB: tier.DiskQuotaGB,
		})
	}
	for _, flag := range file.SQL.Flags {
		config.Catalog.Flags = append(config.Catalog.Flags, Flag{
			Name: flag.Name, Type: flag.Type, Min: flag.Min, Max: flag.Max, Allowed: flag.Allowed,
			RequiresRestart: flag.RequiresRestart, Versions: flag.Versions,
		})
	}
	if !config.Enabled {
		return config, nil
	}
	return config, config.validate()
}

func (c Config) validate() error {
	if c.InstanceQuota < 0 {
		return errors.New("sql.instanceQuota cannot be negative")
	}
	if len(c.Catalog.Versions) == 0 || len(c.Catalog.Tiers) == 0 {
		return errors.New("with the SQL backend enabled, sql.versions and sql.tiers must name at least one each")
	}
	if !namespaceName.MatchString(c.CNPGNamespace) {
		return fmt.Errorf("sql.cnpgNamespace %q is not a namespace name", c.CNPGNamespace)
	}
	if c.BackupStore.Configured() {
		if err := c.BackupStore.validate(); err != nil {
			return err
		}
	}
	for i, version := range c.Catalog.Versions {
		match := versionName.FindStringSubmatch(version)
		if match == nil {
			return fmt.Errorf("sql.versions: %q is not a PostgreSQL version written POSTGRES_<major>", version)
		}
		if major, _ := strconv.Atoi(match[1]); major < MinimumPostgresMajor {
			return fmt.Errorf("sql.versions: %q is older than POSTGRES_%d, the oldest version the platform supports", version, MinimumPostgresMajor)
		}
		if slices.Contains(c.Catalog.Versions[:i], version) {
			return fmt.Errorf("sql.versions: %q is listed twice", version)
		}
		if !pinnedImage.MatchString(c.Images[version]) {
			return fmt.Errorf("sql.versions: the image of %q must be pinned by digest, written <repository>:<tag>@sha256:<hex>", version)
		}
	}
	for i, tier := range c.Catalog.Tiers {
		if err := tier.validate(); err != nil {
			return err
		}
		if slices.ContainsFunc(c.Catalog.Tiers[:i], func(other Tier) bool { return other.Name == tier.Name }) {
			return fmt.Errorf("sql.tiers: tier %q is listed twice", tier.Name)
		}
	}
	for i, flag := range c.Catalog.Flags {
		if err := flag.validate(c.Catalog.Versions); err != nil {
			return err
		}
		if slices.ContainsFunc(c.Catalog.Flags[:i], func(other Flag) bool { return other.Name == flag.Name }) {
			return fmt.Errorf("sql.flags: flag %q is listed twice", flag.Name)
		}
	}
	return nil
}

func (t Tier) validate() error {
	switch {
	case !tierName.MatchString(t.Name):
		return fmt.Errorf("sql.tiers: %q is not a valid tier name", t.Name)
	case t.MilliCPU < 1 || t.RAMBytes < 1:
		return fmt.Errorf("sql.tiers: tier %q needs a positive milliCpu and ramBytes", t.Name)
	case t.DiskQuotaGB < MinDiskSizeGB:
		return fmt.Errorf("sql.tiers: tier %q needs a diskQuotaGb of at least %d", t.Name, MinDiskSizeGB)
	}
	return nil
}

func (f Flag) validate(versions []string) error {
	if !flagName.MatchString(f.Name) {
		return fmt.Errorf("sql.flags: %q is not a valid flag name", f.Name)
	}
	switch f.Type {
	case FlagInteger:
		if f.Max != 0 && f.Max < f.Min {
			return fmt.Errorf("sql.flags: flag %q has a max below its min", f.Name)
		}
	case FlagEnum:
		if len(f.Allowed) == 0 {
			return fmt.Errorf("sql.flags: enum flag %q lists no allowed value", f.Name)
		}
	case FlagString, FlagBoolean:
	default:
		return fmt.Errorf("sql.flags: flag %q has type %q, not integer, string, boolean or enum", f.Name, f.Type)
	}
	for _, version := range f.Versions {
		if !slices.Contains(versions, version) {
			return fmt.Errorf("sql.flags: flag %q names the version %q, which sql.versions does not offer", f.Name, version)
		}
	}
	return nil
}
