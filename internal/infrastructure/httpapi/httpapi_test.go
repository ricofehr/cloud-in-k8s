package httpapi

import (
	"net/url"
	"slices"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestSplitPath(t *testing.T) {
	cases := []struct {
		path     string
		segments []string
		verb     string
	}{
		{"/v1/roles", []string{"v1", "roles"}, ""},
		{"/v1/projects/demo-project:getIamPolicy", []string{"v1", "projects", "demo-project"}, "getIamPolicy"},
		{
			"/v1/projects/-/serviceAccounts/a@p.iam.gserviceaccount.com:disable",
			[]string{"v1", "projects", "-", "serviceAccounts", "a@p.iam.gserviceaccount.com"}, "disable",
		},
		{"/", []string{""}, ""},
	}
	for _, tc := range cases {
		segments, verb := SplitPath(tc.path)
		if !slices.Equal(segments, tc.segments) || verb != tc.verb {
			t.Errorf("%s: got %v %q", tc.path, segments, verb)
		}
	}
}

func TestPaginate(t *testing.T) {
	items := []int{1, 2, 3}
	page, next, err := Paginate(items, url.Values{"pageSize": {"2"}})
	if err != nil || !slices.Equal(page, []int{1, 2}) || next == "" {
		t.Fatalf("first page: %v %q %v", page, next, err)
	}
	page, next, err = Paginate(items, url.Values{"pageSize": {"2"}, "pageToken": {next}})
	if err != nil || !slices.Equal(page, []int{3}) || next != "" {
		t.Fatalf("second page: %v %q %v", page, next, err)
	}
	if page, next, err := Paginate(items, url.Values{}); err != nil || len(page) != 3 || next != "" {
		t.Errorf("default page: %v %q %v", page, next, err)
	}
	if page, _, err := Paginate([]int{}, url.Values{}); err != nil || len(page) != 0 {
		t.Errorf("empty collection: %v %v", page, err)
	}
	for name, query := range map[string]url.Values{
		"foreign token":     {"pageToken": {"bogus"}},
		"token past end":    {"pageToken": {"b2Zmc2V0Ojk5"}},
		"negative offset":   {"pageToken": {"b2Zmc2V0Oi0x"}},
		"undecodable token": {"pageToken": {"!!!"}},
		"negative size":     {"pageSize": {"-1"}},
		"non-numeric size":  {"pageSize": {"many"}},
	} {
		if _, _, err := Paginate(items, query); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%s: got %v, want INVALID_ARGUMENT", name, err)
		}
	}
}
