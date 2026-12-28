package sql

import (
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestPrepareUser(t *testing.T) {
	user := User{Instance: "db1"}
	user.Name = "app"
	if err := PrepareUser(&user); err != nil || user.Type != "BUILT_IN" {
		t.Errorf("defaults: %+v, %v", user, err)
	}
	explicit := User{Type: "BUILT_IN"}
	explicit.Name = "app.user-2"
	if err := PrepareUser(&explicit); err != nil {
		t.Errorf("explicit type: %v", err)
	}

	cases := map[string]struct {
		name, userType, fragment string
	}{
		"postgres":             {"postgres", "", "postgres"},
		"iam user":             {"app", "CLOUD_IAM_USER", "CLOUD_IAM_USER"},
		"iam group":            {"app", "CLOUD_IAM_GROUP", "CLOUD_IAM_GROUP"},
		"reserved":             {"cloudsqlsuperuser", "", "reserved"},
		"replication":          {"streaming_replica", "", "reserved"},
		"administration":       {"cloudsqladmin", "", "reserved"},
		"replication any case": {"Streaming_Replica", "", "reserved"},
		"pg prefix":            {"pg_monitor", "", "reserved"},
		"pg prefix any":        {"PG_read_all_data", "", "reserved"},
		"digit first":          {"1app", "", "user name"},
		"space":                {"app user", "", "user name"},
		"too long":             {strings.Repeat("a", 64), "", "user name"},
		"empty":                {"", "", "user name"},
	}
	for name, tc := range cases {
		user := User{Type: tc.userType}
		user.Name = tc.name
		err := PrepareUser(&user)
		wantStatus(t, name, err, apierror.InvalidArgument)
		wantMessage(t, name, err, tc.fragment)
	}
}

func TestPostgresUserIsListedNotModifiable(t *testing.T) {
	listed := ListedPostgresUser("db1")
	if listed.Name != "postgres" || listed.Type != "BUILT_IN" || listed.Instance != "db1" || listed.PasswordVerifier != "" {
		t.Errorf("listed: %+v", listed)
	}
	err := CheckUserModifiable("postgres")
	wantStatus(t, "postgres", err, apierror.InvalidArgument)
	wantMessage(t, "postgres", err, "administrative rights to the users the caller creates")
	if err := CheckUserModifiable("app"); err != nil {
		t.Errorf("app: %v", err)
	}
}

func TestReplicationUserIsNotModifiable(t *testing.T) {
	for _, name := range []string{"streaming_replica", "STREAMING_REPLICA", "cloudsqladmin", "CloudSQLAdmin"} {
		err := CheckUserModifiable(name)
		wantStatus(t, name, err, apierror.InvalidArgument)
		wantMessage(t, name, err, "reserved")
	}
}
