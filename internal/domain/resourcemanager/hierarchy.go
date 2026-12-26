package resourcemanager

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// RefType is the kind of node of the resource hierarchy.
type RefType string

const (
	TypeOrganization RefType = "organization"
	TypeFolder       RefType = "folder"
	TypeProject      RefType = "project"
)

const (
	organizationsPrefix = "organizations/"
	foldersPrefix       = "folders/"
	projectsPrefix      = "projects/"
)

// MaxFolderDepth is how many levels of folders the organization can hold.
const MaxFolderDepth = 10

// Ref names one node of the resource hierarchy.
type Ref struct {
	Type RefType
	ID   string
}

// OrganizationRef names an organization.
func OrganizationRef(id string) Ref { return Ref{Type: TypeOrganization, ID: id} }

// FolderRef names a folder.
func FolderRef(id string) Ref { return Ref{Type: TypeFolder, ID: id} }

// ProjectRef names a project.
func ProjectRef(id string) Ref { return Ref{Type: TypeProject, ID: id} }

// IsZero reports whether the reference names nothing.
func (r Ref) IsZero() bool { return r == Ref{} }

// String formats the reference as a resource name: "organizations/1", "folders/2", "projects/p".
func (r Ref) String() string {
	switch r.Type {
	case TypeOrganization:
		return organizationsPrefix + r.ID
	case TypeFolder:
		return foldersPrefix + r.ID
	case TypeProject:
		return projectsPrefix + r.ID
	}
	return ""
}

var numericIDPattern = regexp.MustCompile(`^[0-9]{1,19}$`)

// ValidNumericID reports whether an id has the shape of an organization or folder id.
func ValidNumericID(id string) bool { return numericIDPattern.MatchString(id) }

// ParseParent reads the resource name of a parent: "organizations/<n>" or "folders/<n>".
func ParseParent(name string) (Ref, error) {
	if id, ok := strings.CutPrefix(name, organizationsPrefix); ok && ValidNumericID(id) {
		return OrganizationRef(id), nil
	}
	if id, ok := strings.CutPrefix(name, foldersPrefix); ok && ValidNumericID(id) {
		return FolderRef(id), nil
	}
	return Ref{}, apierror.New(apierror.InvalidArgument, "parent %q must be organizations/<id> or folders/<id>", name)
}

// ParseTypedParent reads a parent given as a type and an id, as Resource Manager v1 writes it.
func ParseTypedParent(kind, id string) (Ref, error) {
	switch kind {
	case string(TypeOrganization):
		return ParseParent(organizationsPrefix + id)
	case string(TypeFolder):
		return ParseParent(foldersPrefix + id)
	}
	return Ref{}, apierror.New(apierror.InvalidArgument, "parent type %q must be organization or folder", kind)
}

// Organization is the root of the resource hierarchy.
type Organization struct {
	ID          string
	DisplayName string
	CreateTime  time.Time
}

// FolderState is the lifecycle state of a folder.
type FolderState string

const FolderActive FolderState = "ACTIVE"

// Folder groups projects and other folders.
type Folder struct {
	ID          string
	DisplayName string
	Parent      Ref
	State       FolderState
	CreateTime  time.Time
	// Etag guards a rename against a concurrent change; empty means "not read before writing".
	Etag string
}

// Ref returns the reference of the folder.
func (f Folder) Ref() Ref { return FolderRef(f.ID) }

var folderNamePattern = regexp.MustCompile(`^[\p{L}\p{N}]([\p{L}\p{N} _-]{0,28}[\p{L}\p{N}])?$`)

// ValidateFolderDisplayName enforces the display name rule of folders.
func ValidateFolderDisplayName(name string) error {
	if !folderNamePattern.MatchString(name) {
		return apierror.New(apierror.InvalidArgument,
			"folder display name %q must be 1 to 30 letters, digits, spaces, hyphens and underscores, starting and ending with a letter or digit", name)
	}
	return nil
}

// Tree is a snapshot of the folders of the organization, by id.
type Tree map[string]Folder

// NewTree indexes folders by id.
func NewTree(folders []Folder) Tree {
	tree := make(Tree, len(folders))
	for _, folder := range folders {
		tree[folder.ID] = folder
	}
	return tree
}

// FolderChain returns the folders from a node up to the organization, nearest first: the node
// itself when it is a folder, then each folder above it. Called with the parent of a project or
// folder, it returns that resource's folder ancestors. The walk stops at a folder missing from
// the tree and after MaxFolderDepth folders, so a broken tree yields fewer ancestors, never a
// loop.
func (t Tree) FolderChain(parent Ref) []Ref {
	var ancestors []Ref
	for parent.Type == TypeFolder && len(ancestors) < MaxFolderDepth {
		folder, exists := t[parent.ID]
		if !exists {
			break
		}
		ancestors = append(ancestors, parent)
		parent = folder.Parent
	}
	return ancestors
}

// Children returns the folders directly under a parent.
func (t Tree) Children(parent Ref) []Folder {
	var children []Folder
	for _, folder := range t {
		if folder.Parent == parent {
			children = append(children, folder)
		}
	}
	return children
}

// depthOf returns how many folders lie between the organization and a node, the node included
// when it is a folder.
func (t Tree) depthOf(node Ref) int {
	if node.Type != TypeFolder {
		return 0
	}
	return len(t.FolderChain(node))
}

// heightOf returns how many levels of folders a folder holds, itself included.
func (t Tree) heightOf(folderID string, budget int) int {
	if budget == 0 {
		return 0
	}
	height := 1
	for _, child := range t.Children(FolderRef(folderID)) {
		height = max(height, 1+t.heightOf(child.ID, budget-1))
	}
	return height
}

// CheckPlacement verifies that a folder named displayName can sit under parent: no sibling holds
// that name, it is not placed under itself or one of its descendants, and neither it nor any of
// its descendants ends up deeper than MaxFolderDepth. folderID is the folder being moved or
// renamed, empty for a new one.
func (t Tree) CheckPlacement(folderID, displayName string, parent Ref) error {
	for _, sibling := range t.Children(parent) {
		if sibling.ID != folderID && sibling.DisplayName == displayName {
			return apierror.New(apierror.FailedPrecondition,
				"a folder named %q already exists under %s", displayName, parent)
		}
	}
	height := 1
	if folderID != "" {
		if parent == FolderRef(folderID) || slices.Contains(t.FolderChain(parent), FolderRef(folderID)) {
			return apierror.New(apierror.FailedPrecondition, "folder %s cannot be placed under itself or one of its descendants", folderID)
		}
		height = t.heightOf(folderID, MaxFolderDepth+1)
	}
	if t.depthOf(parent)+height > MaxFolderDepth {
		return apierror.New(apierror.FailedPrecondition, "folders can be nested at most %d levels deep", MaxFolderDepth)
	}
	return nil
}
