package resourcemanager

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const orgID = "123"

var org = OrganizationRef(orgID)

func TestParseParent(t *testing.T) {
	valid := map[string]Ref{
		"organizations/123": OrganizationRef("123"),
		"folders/456":       FolderRef("456"),
	}
	for name, want := range valid {
		got, err := ParseParent(name)
		if err != nil || got != want {
			t.Errorf("ParseParent(%q) = %v, %v; want %v", name, got, err, want)
		}
		if got.String() != name {
			t.Errorf("%v formats as %q, want %q", got, got.String(), name)
		}
	}
	for _, name := range []string{"", "organizations/", "folders/abc", "projects/demo-project", "folders/1/x", "organization/1", "folders/" + strings.Repeat("1", 20)} {
		if _, err := ParseParent(name); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("ParseParent(%q): got %v, want INVALID_ARGUMENT", name, err)
		}
	}
}

func TestParseTypedParent(t *testing.T) {
	if got, err := ParseTypedParent("folder", "7"); err != nil || got != FolderRef("7") {
		t.Errorf("folder 7: %v, %v", got, err)
	}
	if got, err := ParseTypedParent("organization", "1"); err != nil || got != OrganizationRef("1") {
		t.Errorf("organization 1: %v, %v", got, err)
	}
	for _, kind := range [][2]string{{"project", "p"}, {"folder", "x"}, {"", "1"}} {
		if _, err := ParseTypedParent(kind[0], kind[1]); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%v: got %v, want INVALID_ARGUMENT", kind, err)
		}
	}
}

func TestValidateFolderDisplayName(t *testing.T) {
	cases := map[string]bool{
		"Engineering":           true,
		"a":                     true,
		"Team A_b-c 2":          true,
		"Équipe":                true,
		strings.Repeat("x", 30): true,
		strings.Repeat("x", 31): false,
		"":                      false,
		" leading":              false,
		"trailing-":             false,
		"slash/name":            false,
		"dot.name":              false,
	}
	for name, valid := range cases {
		err := ValidateFolderDisplayName(name)
		if valid && err != nil {
			t.Errorf("%q rejected: %v", name, err)
		}
		if !valid && !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%q: got %v, want INVALID_ARGUMENT", name, err)
		}
	}
}

// chain builds folders 1..n, each under the previous one, folder 1 under the organization.
func chain(n int) []Folder {
	folders := make([]Folder, 0, n)
	parent := org
	for i := 1; i <= n; i++ {
		id := fmt.Sprint(i)
		folders = append(folders, Folder{ID: id, DisplayName: "level" + id, Parent: parent})
		parent = FolderRef(id)
	}
	return folders
}

func TestFolderChain(t *testing.T) {
	tree := NewTree(chain(3))
	if got, want := tree.FolderChain(FolderRef("3")), []Ref{FolderRef("3"), FolderRef("2"), FolderRef("1")}; !slices.Equal(got, want) {
		t.Errorf("chain of folder 3 = %v, want %v", got, want)
	}
	if got := tree.FolderChain(org); len(got) != 0 {
		t.Errorf("chain of the organization = %v, want none", got)
	}
	if got := tree.FolderChain(FolderRef("404")); len(got) != 0 {
		t.Errorf("chain of a missing folder = %v, want none", got)
	}
	broken := NewTree([]Folder{{ID: "2", Parent: FolderRef("404")}})
	if got, want := broken.FolderChain(FolderRef("2")), []Ref{FolderRef("2")}; !slices.Equal(got, want) {
		t.Errorf("chain through a missing folder = %v, want %v", got, want)
	}
	loop := NewTree([]Folder{{ID: "1", Parent: FolderRef("2")}, {ID: "2", Parent: FolderRef("1")}})
	if got := loop.FolderChain(FolderRef("1")); len(got) != MaxFolderDepth {
		t.Errorf("a loop yields %d ancestors, want the bound %d", len(got), MaxFolderDepth)
	}
}

func TestCheckPlacement(t *testing.T) {
	tree := NewTree(append(chain(10), Folder{ID: "20", DisplayName: "Engineering", Parent: org},
		Folder{ID: "21", DisplayName: "Sales", Parent: org}, Folder{ID: "22", DisplayName: "Child", Parent: FolderRef("21")}))
	cases := []struct {
		name     string
		folderID string
		display  string
		parent   Ref
		refused  bool
	}{
		{"new folder under the organization", "", "Finance", org, false},
		{"duplicate name under the same parent", "", "Engineering", org, true},
		{"same name under another parent", "", "Engineering", FolderRef("21"), false},
		{"tenth level", "", "deep", FolderRef("9"), false},
		{"eleventh level", "", "deep", FolderRef("10"), true},
		{"rename to its own name", "20", "Engineering", org, false},
		{"rename to a sibling's name", "20", "Sales", org, true},
		{"move under another folder", "21", "Sales", FolderRef("20"), false},
		{"move under itself", "21", "Sales", FolderRef("21"), true},
		{"move under a descendant", "21", "Sales", FolderRef("22"), true},
		{"move a two-level folder to level nine", "21", "Sales", FolderRef("8"), false},
		{"move a two-level folder to level ten", "21", "Sales", FolderRef("9"), true},
		{"move the top of the chain under a folder", "1", "level1", FolderRef("20"), true},
	}
	for _, tc := range cases {
		err := tree.CheckPlacement(tc.folderID, tc.display, tc.parent)
		switch {
		case tc.refused && !apierror.Is(err, apierror.FailedPrecondition):
			t.Errorf("%s: got %v, want FAILED_PRECONDITION", tc.name, err)
		case !tc.refused && err != nil:
			t.Errorf("%s: refused: %v", tc.name, err)
		}
	}
}

func TestTreeChildren(t *testing.T) {
	tree := NewTree(chain(3))
	children := tree.Children(FolderRef("1"))
	if len(children) != 1 || children[0].ID != "2" {
		t.Errorf("children of folder 1 = %v, want folder 2 only", children)
	}
}

func TestQueryTerms(t *testing.T) {
	got := QueryTerms(`displayName="Example Corp"  AND parent=folders/1`)
	if want := []string{`displayName="Example Corp"`, "AND", "parent=folders/1"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
