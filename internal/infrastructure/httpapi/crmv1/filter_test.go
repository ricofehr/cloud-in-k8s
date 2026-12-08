package crmv1

import (
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

func TestParseFilter(t *testing.T) {
	project := domain.Project{
		ID: "demo-project", DisplayName: "Demo", State: domain.StateActive, Labels: map[string]string{"env": "dev"},
	}
	cases := map[string]bool{
		"":                                     true,
		"lifecycleState:ACTIVE":                true,
		"lifecycleState:active":                true,
		"lifecycleState:DELETE_REQUESTED":      false,
		"id:demo-project":                      true,
		"projectId=demo-project":               true,
		"name:demo":                            true,
		"name:other":                           false,
		"labels.env:dev":                       true,
		"labels.env:*":                         true,
		"labels.tier:*":                        false,
		`labels.env:"dev" AND id:demo-project`: true,
		"labels.env:dev id:other-project":      false,
	}
	for filter, want := range cases {
		matches, err := parseFilter(filter)
		if err != nil {
			t.Errorf("%q: %v", filter, err)
			continue
		}
		if matches(project) != want {
			t.Errorf("%q: got %v, want %v", filter, !want, want)
		}
	}
	for _, filter := range []string{"parent.id:123", "justaword", ":value", "labels.env:dev OR id:x"} {
		if _, err := parseFilter(filter); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%q: got %v, want INVALID_ARGUMENT", filter, err)
		}
	}
}
