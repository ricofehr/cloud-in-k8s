package iam

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRoleTableInDocs keeps the role table of the IAM documentation equal to the catalogue.
func TestRoleTableInDocs(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "services", "iam.md"))
	if err != nil {
		t.Fatal(err)
	}
	documented := string(raw)
	for _, role := range Roles() {
		row := fmt.Sprintf("| `%s` | %s | `%s` |", role.Name, role.Title, strings.Join(role.Permissions, "`, `"))
		if !strings.Contains(documented, row+"\n") {
			t.Errorf("docs/services/iam.md lacks or misstates the row of %s, expected:\n%s", role.Name, row)
		}
	}
	if rows := strings.Count(documented, "| `roles/"); rows != len(roles) {
		t.Errorf("docs/services/iam.md documents %d roles, the catalogue holds %d", rows, len(roles))
	}
}
