package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestBootstrapConfigRequiresTheFederationSection keeps the bootstrap command on the loader
// that refuses a configuration without the federation section, which the gateway reads as
// declaring nothing.
func TestBootstrapConfigRequiresTheFederationSection(t *testing.T) {
	_, err := bootstrapConfig("cloud-in-k8s", "https://cloud.example.test", writeConfig(t, `{"regions":[],"organization":{"id":"0"}}`))
	if err == nil || !strings.Contains(err.Error(), "no federation section") {
		t.Errorf("a configuration without the federation section: %v, want it refused", err)
	}

	config, err := bootstrapConfig("cloud-in-k8s", "https://cloud.example.test",
		writeConfig(t, `{"regions":[],"organization":{"id":"0"},"federation":{"administrators":[],"allowedIssuers":[],"workforcePools":[]}}`))
	if err != nil || !config.Federation.Stated || config.Namespace != "cloud-in-k8s" || config.ExternalURL != "https://cloud.example.test" {
		t.Errorf("a configuration with an empty federation section: %+v, %v", config, err)
	}
}
