//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestUndescribedCallsAreFound checks the check: a call the gateway served that the API
// description does not list must be reported, and nothing else.
func TestUndescribedCallsAreFound(t *testing.T) {
	log := `{"msg":"request","method":"POST","path":"/token","status":200}
{"msg":"request","method":"GET","path":"/compute/v1/projects/demo/global/networks","status":200}
{"msg":"request","method":"GET","path":"/compute/v1/projects/demo/global/networks/net-a","status":404}
{"msg":"request","method":"POST","path":"/batch/compute/v1","status":200}
{"msg":"request","method":"DELETE","path":"/compute/v1/projects/demo/global/firewalls/rule-a","status":200}
{"msg":"request","method":"GET","path":"/compute/v1/projects/demo/global/instances","status":404}
{"msg":"request","method":"POST","path":"/compute/v1/projects/demo/global/networks/net-a/switchToCustomMode","status":501}
{"msg":"request","method":"GET","path":"/compute/v1/projects/demo/global/forwardingRules","status":200}
{"msg":"request","method":"GET","path":"/compute/v1/projects/demo/global/forwardingRules","status":200}
{"msg":"request","method":"POST","path":"/iam/v1/projects/demo/serviceAccounts/a@demo.iam.gserviceaccount.com:sign","status":403}
{"msg":"unmatched route","method":"GET","path":"/compute/v1/nothing"}
not json at all
`
	path := filepath.Join(t.TempDir(), "gateway.log")
	if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /compute/v1/projects/demo/global/forwardingRules",
		"POST /iam/v1/projects/demo/serviceAccounts/a@demo.iam.gserviceaccount.com:sign",
	}
	if got := undescribedCalls(t, path); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
