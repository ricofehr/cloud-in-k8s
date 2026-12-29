package sql

import (
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestPrepareDatabase(t *testing.T) {
	database := Database{Instance: "db1"}
	database.Name = "app"
	if err := PrepareDatabase(&database); err != nil || database.Charset != "UTF8" || database.Collation != "en_US.UTF8" {
		t.Errorf("defaults: %+v, %v", database, err)
	}
	lower := Database{Charset: "utf8", Collation: "C.UTF-8"}
	lower.Name = "app_2"
	if err := PrepareDatabase(&lower); err != nil || lower.Charset != "UTF8" || lower.Collation != "C.UTF-8" {
		t.Errorf("explicit values: %+v, %v", lower, err)
	}

	cases := map[string]struct {
		database Database
		status   apierror.Status
		fragment string
	}{
		"latin1":           {Database{Charset: "LATIN1"}, apierror.InvalidArgument, "LATIN1"},
		"bad collation":    {Database{Collation: "en US"}, apierror.InvalidArgument, "collation"},
		"quote in name":    {Database{}, apierror.InvalidArgument, "database name"},
		"digit first":      {Database{}, apierror.InvalidArgument, "database name"},
		"too long":         {Database{}, apierror.InvalidArgument, "database name"},
		"builtin postgres": {Database{}, apierror.AlreadyExists, "built in"},
		"builtin template": {Database{}, apierror.AlreadyExists, "built in"},
	}
	names := map[string]string{
		"latin1": "app", "bad collation": "app", "quote in name": `a"b`, "digit first": "1app",
		"too long": strings.Repeat("a", 64), "builtin postgres": "postgres", "builtin template": "template1", "builtin administration": "cloudsqladmin",
	}
	for name, tc := range cases {
		tc.database.Name = names[name]
		err := PrepareDatabase(&tc.database)
		wantStatus(t, name, err, tc.status)
		wantMessage(t, name, err, tc.fragment)
	}
}

func TestCheckDatabaseUpdate(t *testing.T) {
	current := Database{Charset: "UTF8", Collation: "en_US.UTF8"}
	current.Name = "app"
	for _, proposed := range []Database{{}, {Charset: "UTF8"}, {Charset: "utf8", Collation: "en_US.UTF8"}} {
		if err := CheckDatabaseUpdate(current, proposed); err != nil {
			t.Errorf("%+v: %v", proposed, err)
		}
	}
	wantStatus(t, "charset", CheckDatabaseUpdate(current, Database{Charset: "LATIN1"}), apierror.InvalidArgument)
	wantStatus(t, "collation", CheckDatabaseUpdate(current, Database{Collation: "C"}), apierror.InvalidArgument)
}

func TestBuiltInDatabases(t *testing.T) {
	for _, name := range []string{"postgres", "template0", "template1", "cloudsqladmin"} {
		wantStatus(t, name, CheckDatabaseDelete(name), apierror.InvalidArgument)
		if !IsBuiltInDatabase(name) {
			t.Errorf("%s is built in", name)
		}
	}
	if err := CheckDatabaseDelete("app"); err != nil {
		t.Errorf("app: %v", err)
	}
	listed := BuiltInDatabase("db1", "postgres")
	if listed.Name != "postgres" || listed.Charset != "UTF8" || listed.Collation != "en_US.UTF8" || listed.Instance != "db1" {
		t.Errorf("listed: %+v", listed)
	}
}
