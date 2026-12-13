package main

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify"
)

func runIssuer(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(args, &out); err != nil {
		t.Fatalf("issuer %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(out.String())
}

// TestTokensVerifyWithTheInlineKeys mints an ID token as the suite does and verifies it as the
// gateway does, with the key set the provider carries inline.
func TestTokensVerifyWithTheInlineKeys(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "issuer.pem")
	runIssuer(t, "key", keyFile)
	jwks := runIssuer(t, "jwks", keyFile)
	idToken := runIssuer(t, "token", "-key", keyFile, "-issuer", "https://idp.example.com/realms/cloud",
		"-audience", "cloud-portal", "-subject", "alice", "-groups", "admins,dev")

	provider := iam.WorkforcePoolProvider{
		Pool: "people", ID: "corp-idp", IssuerURI: "https://idp.example.com/realms/cloud", ClientID: "cloud-portal", JWKS: jwks,
		AttributeMapping: map[string]string{iam.MappingSubject: "assertion.sub", iam.MappingGroups: "assertion.groups"},
	}
	claims, err := oidcverify.New(nil).Verify(context.Background(), provider, idToken)
	if err != nil {
		t.Fatalf("the gateway refuses the token: %v", err)
	}
	mapped, err := iam.MapClaims(provider.AttributeMapping, claims)
	if err != nil || mapped.Subject != "alice" || !slices.Equal(mapped.Groups, []string{"admins", "dev"}) {
		t.Errorf("mapped identity: %+v, %v", mapped, err)
	}

	withoutGroups := runIssuer(t, "token", "-key", keyFile, "-issuer", provider.IssuerURI, "-audience", "cloud-portal", "-subject", "bob")
	claims, err = oidcverify.New(nil).Verify(context.Background(), provider, withoutGroups)
	if mapped, mapErr := iam.MapClaims(provider.AttributeMapping, claims); err != nil || mapErr != nil || len(mapped.Groups) != 0 {
		t.Errorf("a token without groups: %+v, %v, %v", mapped, err, mapErr)
	}
}

func TestIssuerRefusesIncompleteCommands(t *testing.T) {
	for name, args := range map[string][]string{
		"no command":            nil,
		"unknown command":       {"serve"},
		"key without file":      {"key"},
		"token without subject": {"token", "-key", "k.pem", "-issuer", "https://idp.example.com", "-audience", "c"},
		"missing key file":      {"jwks", filepath.Join(t.TempDir(), "missing.pem")},
	} {
		if err := run(args, &bytes.Buffer{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
