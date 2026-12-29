package sql

import (
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

func testCatalog() Catalog {
	return Catalog{
		Versions: []string{"POSTGRES_16", "POSTGRES_17"},
		Tiers: []Tier{
			{Name: "db-f1-micro", MilliCPU: 250, RAMBytes: 614 << 20, DiskQuotaGB: 3000},
			{Name: "db-g1-small", MilliCPU: 500, RAMBytes: 1700 << 20, DiskQuotaGB: 100},
		},
		Flags: []Flag{
			{Name: "max_connections", Type: FlagInteger, Min: 14, Max: 262143, RequiresRestart: true},
			{Name: "log_connections", Type: FlagBoolean},
			{Name: "timezone", Type: FlagString},
			{Name: "log_error_verbosity", Type: FlagEnum, Allowed: []string{"terse", "default", "verbose"}},
			{Name: "io_method", Type: FlagEnum, Allowed: []string{"sync", "worker"}, Versions: []string{"POSTGRES_17"}},
		},
		Capabilities: Capabilities{Backups: true, PrivateIP: true, PublicIP: true},
	}
}

func testSettings() Settings {
	return Settings{
		Tier:            "db-f1-micro",
		IPConfiguration: IPConfiguration{IPv4Enabled: true},
	}
}

func testInstance() Instance {
	settings := testSettings()
	settings.Normalize()
	settings.SettingsVersion = 4
	return Instance{
		Meta: compute.Meta{ProjectID: "demo-project", Name: "db1"}, Region: "europe-west1",
		DatabaseVersion: "POSTGRES_17", Settings: settings,
	}
}

func wantStatus(t *testing.T, name string, err error, status apierror.Status) {
	t.Helper()
	if !apierror.Is(err, status) {
		t.Errorf("%s: got %v, want %s", name, err, status)
	}
}

func wantMessage(t *testing.T, name string, err error, fragments ...string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error", name)
		return
	}
	for _, fragment := range fragments {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("%s: error %q lacks %q", name, err, fragment)
		}
	}
}
