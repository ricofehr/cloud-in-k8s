package resourcemanager

import (
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestValidateProjectID(t *testing.T) {
	cases := map[string]bool{
		"demo-project":                true,
		"abc123":                      true,
		"a" + strings.Repeat("b", 29): true,
		"short":                       false,
		"a" + strings.Repeat("b", 30): false,
		"1starts-with-digit":          false,
		"ends-with-hyphen-":           false,
		"Upper-Case":                  false,
		"under_score":                 false,
		"":                            false,
	}
	for id, valid := range cases {
		err := ValidateProjectID(id)
		if valid && err != nil {
			t.Errorf("%q rejected: %v", id, err)
		}
		if !valid && !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%q: got %v, want INVALID_ARGUMENT", id, err)
		}
	}
}

func TestProjectValidate(t *testing.T) {
	valid := Project{ID: "demo-project", DisplayName: "Demo", Labels: map[string]string{"env": "dev", "empty": ""}}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid project rejected: %v", err)
	}
	invalid := []Project{
		{ID: "demo-project", DisplayName: strings.Repeat("x", 31)},
		{ID: "demo-project", Labels: map[string]string{"Env": "dev"}},
		{ID: "demo-project", Labels: map[string]string{"env": "Dev Value"}},
	}
	for _, project := range invalid {
		if err := project.Validate(); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%+v: got %v, want INVALID_ARGUMENT", project, err)
		}
	}
}
