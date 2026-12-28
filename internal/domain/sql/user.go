package sql

import (
	"regexp"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

const (
	// UserTypeBuiltIn is the only type of user: a PostgreSQL role with a password.
	UserTypeBuiltIn = "BUILT_IN"
	// PostgresUser is listed among the users of every instance and cannot be used or changed.
	PostgresUser = "postgres"
	// SuperuserRole is the role every user created through the API belongs to.
	SuperuserRole = "cloudsqlsuperuser"
	// ReplicationUser is the role CloudNativePG replicates the servers of an instance with.
	ReplicationUser = "streaming_replica"
	// AdminRole owns the database the servers of an instance are initialised with, as Google's
	// internal role of that name does. It cannot log in.
	AdminRole = "cloudsqladmin"

	maxUserNameLength = 63
)

var userName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,62}$`)

// User is a PostgreSQL user of an instance.
type User struct {
	compute.Meta
	// Instance names the instance holding the user, and InstanceUID its incarnation.
	Instance    string
	InstanceUID string
	Type        string
	// PasswordVerifier is the SCRAM-SHA-256 verifier of the password; the password itself is
	// never kept. Empty for a user without a password.
	PasswordVerifier string
}

// ValidUserName reports whether a string can name a user.
func ValidUserName(name string) bool { return userName.MatchString(name) }

// ListedPostgresUser returns the postgres user as the API lists it.
func ListedPostgresUser(instance string) User {
	return User{Instance: instance, Meta: compute.Meta{Name: PostgresUser}, Type: UserTypeBuiltIn}
}

// PrepareUser fills in the defaults of a new user and checks it. The verifier is made by the
// caller from the password it received.
func PrepareUser(user *User) error {
	if err := CheckUserModifiable(user.Name); err != nil {
		return err
	}
	if !ValidUserName(user.Name) {
		return apierror.New(apierror.InvalidArgument,
			"user name %q must be 1 to %d letters, digits, underscores, dots or hyphens and not start with a digit or a hyphen",
			user.Name, maxUserNameLength)
	}
	if strings.HasPrefix(strings.ToLower(user.Name), "pg_") || strings.EqualFold(user.Name, SuperuserRole) {
		return apierror.New(apierror.InvalidArgument, "user name %q is reserved", user.Name)
	}
	return NormalizeUserType(user)
}

// NormalizeUserType refuses a type of user other than BUILT_IN; an empty type is BUILT_IN.
func NormalizeUserType(user *User) error {
	switch user.Type {
	case "", UserTypeBuiltIn:
		user.Type = UserTypeBuiltIn
		return nil
	}
	return apierror.New(apierror.InvalidArgument, "user type %q is not supported: users are %s", user.Type, UserTypeBuiltIn)
}

// CheckUserModifiable refuses to create, change or delete the postgres user and the role the
// servers replicate with, which PostgreSQL matches in any case here as it does for the others
// reserved.
func CheckUserModifiable(name string) error {
	switch {
	case name == PostgresUser:
		return apierror.New(apierror.InvalidArgument, "user %q cannot be changed: %s", PostgresUser, RootPasswordMessage)
	case strings.EqualFold(name, ReplicationUser):
		return apierror.New(apierror.InvalidArgument, "user name %q is reserved: the servers of an instance replicate with it", name)
	case strings.EqualFold(name, AdminRole):
		return apierror.New(apierror.InvalidArgument, "user name %q is reserved: the platform administers the instance with it", name)
	}
	return nil
}
