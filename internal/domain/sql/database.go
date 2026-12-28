package sql

import (
	"regexp"
	"slices"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

const (
	// Charset is the only character set of a database.
	Charset = "UTF8"
	// DefaultCollation is the collation of a database that states none.
	DefaultCollation = "en_US.UTF8"
	// PostgresDatabase is the database every instance is made with and the API lists.
	PostgresDatabase = "postgres"

	maxDatabaseNameLength = 63
)

// BuiltInDatabases exist in every instance and cannot be deleted.
var BuiltInDatabases = []string{PostgresDatabase, "template0", "template1", AdminRole}

var (
	databaseName  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,62}$`)
	collationName = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,64}$`)
)

// Database is a PostgreSQL database of an instance.
type Database struct {
	compute.Meta
	// Instance names the instance holding the database, and InstanceUID its incarnation.
	Instance    string
	InstanceUID string
	Charset     string
	Collation   string
}

// ValidDatabaseName reports whether a string can name a database.
func ValidDatabaseName(name string) bool { return databaseName.MatchString(name) }

// IsBuiltInDatabase reports whether a name is one of the databases every instance holds.
func IsBuiltInDatabase(name string) bool { return slices.Contains(BuiltInDatabases, name) }

// BuiltInDatabase returns one of the databases every instance holds, as the API lists it.
func BuiltInDatabase(instance, name string) Database {
	return Database{Instance: instance, Meta: compute.Meta{Name: name}, Charset: Charset, Collation: DefaultCollation}
}

// PrepareDatabase fills in the defaults of a new database and checks it.
func PrepareDatabase(database *Database) error {
	if !ValidDatabaseName(database.Name) {
		return apierror.New(apierror.InvalidArgument,
			"database name %q must be 1 to %d letters, digits, underscores or hyphens and not start with a digit or a hyphen",
			database.Name, maxDatabaseNameLength)
	}
	if IsBuiltInDatabase(database.Name) {
		return apierror.New(apierror.AlreadyExists, "database %q is built in and exists in every instance", database.Name)
	}
	if err := normalizeCharset(database); err != nil {
		return err
	}
	if database.Collation == "" {
		database.Collation = DefaultCollation
	}
	if !collationName.MatchString(database.Collation) {
		return apierror.New(apierror.InvalidArgument, "collation %q is not a valid collation name", database.Collation)
	}
	return nil
}

func normalizeCharset(database *Database) error {
	switch {
	case database.Charset == "":
		database.Charset = Charset
	case strings.EqualFold(database.Charset, Charset):
		database.Charset = Charset
	default:
		return apierror.New(apierror.InvalidArgument, "charset %q is not supported: databases use %s", database.Charset, Charset)
	}
	return nil
}

// CheckDatabaseUpdate refuses a change of the character set or the collation of a database. A
// value the update leaves empty is no change.
func CheckDatabaseUpdate(current, proposed Database) error {
	if proposed.Charset != "" && !strings.EqualFold(proposed.Charset, current.Charset) {
		return apierror.New(apierror.InvalidArgument, "the charset of database %q cannot change", current.Name)
	}
	if proposed.Collation != "" && proposed.Collation != current.Collation {
		return apierror.New(apierror.InvalidArgument, "the collation of database %q cannot change", current.Name)
	}
	return nil
}

// CheckDatabaseDelete refuses to delete a built-in database.
func CheckDatabaseDelete(name string) error {
	if IsBuiltInDatabase(name) {
		return apierror.New(apierror.InvalidArgument, "database %q is built in and cannot be deleted", name)
	}
	return nil
}
