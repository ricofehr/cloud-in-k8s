package sql

import (
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestCatalogVersionsAndTiers(t *testing.T) {
	catalog := testCatalog()
	if err := catalog.CheckVersion("POSTGRES_16"); err != nil {
		t.Error(err)
	}
	err := catalog.CheckVersion("MYSQL_8_0")
	wantStatus(t, "engine", err, apierror.InvalidArgument)
	wantMessage(t, "engine", err, "MYSQL_8_0", "POSTGRES_16")

	tier, err := catalog.Tier("db-g1-small")
	if err != nil || tier.DiskQuotaGB != 100 {
		t.Errorf("tier: %+v, %v", tier, err)
	}
	_, err = catalog.Tier("db-custom-4-16384")
	wantStatus(t, "tier", err, apierror.InvalidArgument)
	wantMessage(t, "tier", err, "db-custom-4-16384", "db-f1-micro")
}

func TestCheckFlags(t *testing.T) {
	catalog := testCatalog()
	valid := []DatabaseFlag{
		{"max_connections", "200"}, {"log_connections", "on"}, {"timezone", "Europe/Paris"}, {"log_error_verbosity", "verbose"},
	}
	if err := catalog.CheckFlags("POSTGRES_17", valid); err != nil {
		t.Errorf("valid flags: %v", err)
	}
	if err := catalog.CheckFlags("POSTGRES_17", nil); err != nil {
		t.Errorf("no flags: %v", err)
	}

	cases := map[string]struct {
		version  string
		flag     DatabaseFlag
		fragment string
	}{
		"unknown":               {"POSTGRES_17", DatabaseFlag{"shared_preload_libraries", "pg_cron"}, "shared_preload_libraries"},
		"integer text":          {"POSTGRES_17", DatabaseFlag{"max_connections", "many"}, "not an integer"},
		"integer below range":   {"POSTGRES_17", DatabaseFlag{"max_connections", "13"}, "14 to 262143"},
		"integer above range":   {"POSTGRES_17", DatabaseFlag{"max_connections", "262144"}, "14 to 262143"},
		"boolean":               {"POSTGRES_17", DatabaseFlag{"log_connections", "maybe"}, "on or off"},
		"enum":                  {"POSTGRES_17", DatabaseFlag{"log_error_verbosity", "loud"}, "terse, default, verbose"},
		"string with quote":     {"POSTGRES_17", DatabaseFlag{"timezone", "UTC'; DROP"}, "characters"},
		"string with newline":   {"POSTGRES_17", DatabaseFlag{"timezone", "UTC\nshared_preload_libraries=x"}, "characters"},
		"flag of another major": {"POSTGRES_16", DatabaseFlag{"io_method", "sync"}, "not supported for POSTGRES_16"},
	}
	for name, tc := range cases {
		err := catalog.CheckFlags(tc.version, []DatabaseFlag{tc.flag})
		wantStatus(t, name, err, apierror.InvalidArgument)
		wantMessage(t, name, err, tc.fragment)
	}
	if err := catalog.CheckFlags("POSTGRES_17", []DatabaseFlag{{"io_method", "worker"}}); err != nil {
		t.Errorf("flag of its own version: %v", err)
	}
	twice := []DatabaseFlag{{"max_connections", "100"}, {"max_connections", "200"}}
	wantMessage(t, "twice", catalog.CheckFlags("POSTGRES_17", twice), "set twice")

	if got := catalog.FlagsFor("POSTGRES_16"); len(got) != 4 {
		t.Errorf("flags of POSTGRES_16: %d, want 4", len(got))
	}
}

func TestUnboundedIntegerFlag(t *testing.T) {
	catalog := Catalog{Flags: []Flag{{Name: "statement_timeout", Type: FlagInteger, Min: 0}}}
	if err := catalog.CheckFlags("POSTGRES_17", []DatabaseFlag{{"statement_timeout", "99999999"}}); err != nil {
		t.Errorf("no upper bound: %v", err)
	}
	wantMessage(t, "negative", catalog.CheckFlags("POSTGRES_17", []DatabaseFlag{{"statement_timeout", "-1"}}), "from 0")
}
