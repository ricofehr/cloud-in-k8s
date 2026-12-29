package sql

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// plainFlagValue is what a string flag may hold: nothing PostgreSQL's configuration syntax
// would read as quoting or as a new line.
var plainFlagValue = regexp.MustCompile(`^[A-Za-z0-9_./:+ -]{0,128}$`)

// FlagType is the type of the value of a database flag.
type FlagType string

const (
	FlagInteger FlagType = "integer"
	FlagString  FlagType = "string"
	FlagBoolean FlagType = "boolean"
	FlagEnum    FlagType = "enum"
)

// Tier is a machine size an instance can run with.
type Tier struct {
	Name string
	// MilliCPU is the processor time the instance's servers get, in thousandths of a core.
	MilliCPU int64
	// RAMBytes is the memory of each server.
	RAMBytes int64
	// DiskQuotaGB is the largest data disk the tier takes.
	DiskQuotaGB int64
}

// Flag is a database flag callers may set, with the values it takes. The values of the catalogue
// come from the installation's configuration.
type Flag struct {
	Name string
	Type FlagType
	// Min and Max bound an integer flag; Max 0 leaves it unbounded above.
	Min, Max int64
	// Allowed lists the values of an enum flag.
	Allowed []string
	// RequiresRestart tells that the server restarts to apply the flag.
	RequiresRestart bool
	// Versions names the database versions the flag exists in; all of them when empty.
	Versions []string
}

// Capabilities tell what the installation can back an instance with. An instance asking for
// more is refused when it is created or changed.
type Capabilities struct {
	// Backups is true when a backup store is configured.
	Backups bool
	// PrivateIP is true when the network backend serves private services access.
	PrivateIP bool
	// PublicIP is true when the installation has an external network.
	PublicIP bool
}

// Catalog is what an installation offers: database versions, tiers and flags.
type Catalog struct {
	// Versions are the database versions by Google's name, "POSTGRES_17".
	Versions []string
	Tiers    []Tier
	Flags    []Flag
	Capabilities
}

// CheckVersion refuses a database version the installation does not offer.
func (c Catalog) CheckVersion(version string) error {
	if !slices.Contains(c.Versions, version) {
		return apierror.New(apierror.InvalidArgument,
			"databaseVersion %q is not supported: this platform offers %s", version, strings.Join(c.Versions, ", "))
	}
	return nil
}

// Tier returns the tier of the given name.
func (c Catalog) Tier(name string) (Tier, error) {
	for _, tier := range c.Tiers {
		if tier.Name == name {
			return tier, nil
		}
	}
	names := make([]string, len(c.Tiers))
	for i, tier := range c.Tiers {
		names[i] = tier.Name
	}
	return Tier{}, apierror.New(apierror.InvalidArgument,
		"tier %q is not supported: this platform offers %s", name, strings.Join(names, ", "))
}

// FlagsFor returns the flags that exist in a database version.
func (c Catalog) FlagsFor(version string) []Flag {
	var flags []Flag
	for _, flag := range c.Flags {
		if len(flag.Versions) == 0 || slices.Contains(flag.Versions, version) {
			flags = append(flags, flag)
		}
	}
	return flags
}

// DatabaseFlag is a flag set on an instance, with its value as a string as Google carries it.
type DatabaseFlag struct {
	Name  string
	Value string
}

// CheckFlags refuses a flag that is not published for the version, one set twice, and a value
// of another type or outside the published range.
func (c Catalog) CheckFlags(version string, flags []DatabaseFlag) error {
	known := c.FlagsFor(version)
	for i, set := range flags {
		if slices.ContainsFunc(flags[:i], func(earlier DatabaseFlag) bool { return earlier.Name == set.Name }) {
			return apierror.New(apierror.InvalidArgument, "database flag %q is set twice", set.Name)
		}
		index := slices.IndexFunc(known, func(flag Flag) bool { return flag.Name == set.Name })
		if index < 0 {
			return apierror.New(apierror.InvalidArgument, "database flag %q is not supported for %s", set.Name, version)
		}
		if err := known[index].check(set.Value); err != nil {
			return err
		}
	}
	return nil
}

func (f Flag) check(value string) error {
	invalid := func(format string, args ...any) error {
		return apierror.New(apierror.InvalidArgument, "database flag %q: "+format, append([]any{f.Name}, args...)...)
	}
	switch f.Type {
	case FlagInteger:
		number, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return invalid("value %q is not an integer", value)
		}
		if number < f.Min || (f.Max != 0 && number > f.Max) {
			return invalid("value %d is outside the range %s", number, f.rangeText())
		}
	case FlagBoolean:
		if value != "on" && value != "off" {
			return invalid("value %q must be on or off", value)
		}
	case FlagEnum:
		if !slices.Contains(f.Allowed, value) {
			return invalid("value %q must be one of %s", value, strings.Join(f.Allowed, ", "))
		}
	case FlagString:
		if len(f.Allowed) > 0 && !slices.Contains(f.Allowed, value) {
			return invalid("value %q must be one of %s", value, strings.Join(f.Allowed, ", "))
		}
		if !plainFlagValue.MatchString(value) {
			return invalid("value %q holds characters a string flag cannot", value)
		}
	}
	return nil
}

func (f Flag) rangeText() string {
	if f.Max == 0 {
		return "from " + strconv.FormatInt(f.Min, 10)
	}
	return strconv.FormatInt(f.Min, 10) + " to " + strconv.FormatInt(f.Max, 10)
}

// CheckBackups refuses what needs the backup store on an installation that has none.
func (c Capabilities) CheckBackups() error {
	if !c.Backups {
		return apierror.New(apierror.InvalidArgument, "backups are not supported: this platform has no backup store")
	}
	return nil
}
