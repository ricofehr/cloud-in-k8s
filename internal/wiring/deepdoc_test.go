package wiring_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
	"github.com/ricofehr/cloud-in-k8s/internal/wiring"
)

// deepDocRow is the row of DEEP.md that documents a method.
func deepDocRow(service string, route httpapi.Route) string {
	return fmt.Sprintf("| `%s` | `/%s%s` | %s | %s |", route.Method, service, route.Path, route.Summary, route.Access())
}

// TestDeepDocListsEveryMethod keeps the REST tables of DEEP.md equal to what the gateway
// serves: every method has its row, and no row documents a method that is gone.
func TestDeepDocListsEveryMethod(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "DEEP.md"))
	if err != nil {
		t.Fatal(err)
	}
	document, methods := string(raw), 0
	for service, routes := range wiring.Routes() {
		for _, route := range routes {
			methods++
			if row := deepDocRow(service, route); !strings.Contains(document, row+"\n") {
				t.Errorf("DEEP.md lacks or misstates a method, expected the row:\n%s", row)
			}
		}
	}
	documented := 0
	for _, line := range strings.Split(document, "\n") {
		for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
			if strings.HasPrefix(line, "| `"+method+"` | `/") {
				documented++
			}
		}
	}
	// The endpoints outside the services (token, batch, description, health) have rows too. The
	// Security Token Service is a service: its endpoints, which take no credential, are counted
	// with the methods above.
	const outsideServices = 8
	if documented != methods+outsideServices {
		t.Errorf("DEEP.md documents %d methods, the gateway serves %d in its services and %d outside them",
			documented, methods, outsideServices)
	}
}
