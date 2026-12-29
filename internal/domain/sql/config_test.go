package sql_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

const validConfig = `{
  "sqlBackend": {"enabled": true},
  "sql": {
    "instanceQuota": 7,
    "storageClass": "fast",
    "cnpgNamespace": "databases",
    "versions": [
      {"name": "POSTGRES_16", "image": "registry.example.test/postgresql:16@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
      {"name": "POSTGRES_17", "image": "registry.example.test/postgresql:17@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
    ],
    "tiers": [{"name": "db-f1-micro", "milliCpu": 1000, "ramBytes": 645922816, "diskQuotaGb": 3070}],
    "flags": [
      {"name": "max_connections", "type": "integer", "min": 14, "max": 262143, "requiresRestart": true},
      {"name": "io_method", "type": "enum", "allowed": ["sync", "worker"], "versions": ["POSTGRES_17"]}
    ]
  }
}`

func TestParseConfig(t *testing.T) {
	config, err := sql.ParseConfig([]byte(validConfig))
	if err != nil {
		t.Fatalf("valid configuration: %v", err)
	}
	if !config.Enabled || config.InstanceQuota != 7 || len(config.Catalog.Versions) != 2 || len(config.Catalog.Tiers) != 1 ||
		config.Catalog.Tiers[0].RAMBytes != 645922816 || len(config.Catalog.Flags) != 2 ||
		!config.Catalog.Flags[0].RequiresRestart || config.Catalog.Flags[1].Versions[0] != "POSTGRES_17" {
		t.Errorf("parsed: %+v", config)
	}
	if config.StorageClass != "fast" || config.CNPGNamespace != "databases" ||
		config.Images["POSTGRES_17"] != "registry.example.test/postgresql:17@"+digest {
		t.Errorf("controller settings: %+v", config)
	}

	if defaulted, err := sql.ParseConfig([]byte(strings.Replace(validConfig, `"instanceQuota": 7,`, "", 1))); err != nil ||
		defaulted.InstanceQuota != sql.DefaultInstanceQuota {
		t.Errorf("default quota: %+v, %v", defaulted, err)
	}
	if defaulted, err := sql.ParseConfig([]byte(strings.Replace(validConfig, `"cnpgNamespace": "databases",`, "", 1))); err != nil ||
		defaulted.CNPGNamespace != sql.DefaultCNPGNamespace {
		t.Errorf("default CloudNativePG namespace: %+v, %v", defaulted, err)
	}
	if disabled, err := sql.ParseConfig([]byte(`{"sqlBackend": {"enabled": false}, "sql": {"versions": [{"name": "nonsense"}]}}`)); err != nil || disabled.Enabled {
		t.Errorf("a disabled backend is not checked: %+v, %v", disabled, err)
	}
	if absent, err := sql.ParseConfig([]byte(`{}`)); err != nil || absent.Enabled {
		t.Errorf("no sql settings: %+v, %v", absent, err)
	}
}

const validBackupStore = `"backupStore": {"endpoint": "https://s3.example.com:9000", "bucket": "sql-backups", "region": "eu-1", "credentialsSecret": "backup-credentials", "egressCIDRs": ["192.0.2.0/24", "2001:db8::/32"]},`

func TestParseConfigBackupStore(t *testing.T) {
	plain, err := sql.ParseConfig([]byte(validConfig))
	if err != nil || plain.BackupStore.Configured() {
		t.Fatalf("no store: %+v, %v", plain.BackupStore, err)
	}
	withStore := strings.Replace(validConfig, `"sql": {`, `"sql": {`+validBackupStore, 1)
	config, err := sql.ParseConfig([]byte(withStore))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	want := sql.BackupStore{
		Endpoint: "https://s3.example.com:9000", Bucket: "sql-backups", Region: "eu-1", CredentialsSecret: "backup-credentials",
		EgressCIDRs: []string{"192.0.2.0/24", "2001:db8::/32"},
	}
	if !reflect.DeepEqual(config.BackupStore, want) || !config.BackupStore.Configured() {
		t.Errorf("parsed: %+v", config.BackupStore)
	}
	if got := config.BackupStore.DestinationPath("123456", "uid-1"); got != "s3://sql-backups/123456/uid-1/" {
		t.Errorf("destination: %q", got)
	}
	noEndpoint := strings.Replace(withStore, `"endpoint": "https://s3.example.com:9000", `, "", 1)
	if _, err := sql.ParseConfig([]byte(noEndpoint)); err != nil {
		t.Errorf("a store at the provider's own endpoint: %v", err)
	}
}

func TestParseConfigBackupStoreRefusals(t *testing.T) {
	withStore := strings.Replace(validConfig, `"sql": {`, `"sql": {`+validBackupStore, 1)
	replace := func(old, replacement string) string { return strings.Replace(withStore, old, replacement, 1) }
	cases := map[string]struct{ raw, message string }{
		"no bucket":      {replace(`"bucket": "sql-backups"`, `"bucket": ""`), "bucket"},
		"bad bucket":     {replace(`"sql-backups"`, `"Not_A_Bucket"`), "bucket"},
		"no credentials": {replace(`"credentialsSecret": "backup-credentials"`, `"credentialsSecret": ""`), "credentialsSecret"},
		"bad region":     {replace(`"eu-1"`, `"EU 1"`), "region"},
		"bad endpoint":   {replace(`https://s3.example.com:9000`, `ftp://s3.example.com`), "endpoint"},
		"bad egress":     {replace(`"192.0.2.0/24"`, `"192.0.2.0"`), "egressCIDRs"},
	}
	for name, tc := range cases {
		_, err := sql.ParseConfig([]byte(tc.raw))
		if err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Errorf("%s: got %v, want an error with %q", name, err, tc.message)
		}
	}
}

func TestParseConfigRefusals(t *testing.T) {
	replace := func(old, replacement string) string { return strings.Replace(validConfig, old, replacement, 1) }
	cases := map[string]struct{ raw, message string }{
		"not JSON":                    {`{`, "not valid JSON"},
		"negative quota":              {replace(`"instanceQuota": 7`, `"instanceQuota": -1`), "negative"},
		"no versions":                 {`{"sqlBackend": {"enabled": true}, "sql": {"tiers": [{"name": "db-f1-micro", "milliCpu": 1000, "ramBytes": 1, "diskQuotaGb": 10}]}}`, "at least one"},
		"image without a digest":      {replace(`@`+digest, ``), "pinned by digest"},
		"image by tag only":           {replace(`"image": "registry.example.test/postgresql:16@`+digest+`"`, `"image": "registry.example.test/postgresql:16"`), "POSTGRES_16"},
		"version without an image":    {replace(`"image": "registry.example.test/postgresql:17@`+digest+`"`, `"image": ""`), "POSTGRES_17"},
		"bad CloudNativePG namespace": {replace(`"databases"`, `"Not A Namespace"`), "cnpgNamespace"},
		"no tiers":                    {`{"sqlBackend": {"enabled": true}, "sql": {"versions": [{"name": "POSTGRES_17"}]}}`, "at least one"},
		"other engine":                {replace(`POSTGRES_16`, `MYSQL_8_0`), "MYSQL_8_0"},
		"version below 16":            {replace(`POSTGRES_16`, `POSTGRES_15`), "oldest version"},
		"duplicate version":           {replace(`POSTGRES_16`, `POSTGRES_17`), "twice"},
		"bad tier name":               {replace(`db-f1-micro`, `DB_F1`), "DB_F1"},
		"tier without ram":            {replace(`"ramBytes": 645922816`, `"ramBytes": 0`), "ramBytes"},
		"tiny disk quota":             {replace(`"diskQuotaGb": 3070`, `"diskQuotaGb": 1`), "diskQuotaGb"},
		"bad flag name":               {replace(`"max_connections"`, `"Max Connections"`), "Max Connections"},
		"duplicate flag":              {replace(`"io_method"`, `"max_connections"`), "twice"},
		"unknown type":                {replace(`"type": "integer"`, `"type": "float"`), "float"},
		"inverted bounds":             {replace(`"min": 14`, `"min": 300000`), "below its min"},
		"enum without list":           {replace(`"allowed": ["sync", "worker"], `, ``), "no allowed value"},
		"flag of a missing version":   {replace(`"versions": ["POSTGRES_17"]`, `"versions": ["POSTGRES_99"]`), "POSTGRES_99"},
	}
	for name, tc := range cases {
		_, err := sql.ParseConfig([]byte(tc.raw))
		if err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Errorf("%s: got %v, want an error with %q", name, err, tc.message)
		}
	}
}
