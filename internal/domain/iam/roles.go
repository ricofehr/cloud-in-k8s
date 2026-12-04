package iam

import (
	"slices"
	"strings"
)

// Permissions known to the platform. A new service adds its permissions here.
const (
	PermProjectsCreate       = "resourcemanager.projects.create"
	PermProjectsGet          = "resourcemanager.projects.get"
	PermProjectsList         = "resourcemanager.projects.list"
	PermProjectsUpdate       = "resourcemanager.projects.update"
	PermProjectsDelete       = "resourcemanager.projects.delete"
	PermProjectsGetIAMPolicy = "resourcemanager.projects.getIamPolicy"
	PermProjectsSetIAMPolicy = "resourcemanager.projects.setIamPolicy"

	PermServiceAccountsCreate  = "iam.serviceAccounts.create"
	PermServiceAccountsGet     = "iam.serviceAccounts.get"
	PermServiceAccountsList    = "iam.serviceAccounts.list"
	PermServiceAccountsUpdate  = "iam.serviceAccounts.update"
	PermServiceAccountsDelete  = "iam.serviceAccounts.delete"
	PermServiceAccountsEnable  = "iam.serviceAccounts.enable"
	PermServiceAccountsDisable = "iam.serviceAccounts.disable"
	PermServiceAccountsActAs   = "iam.serviceAccounts.actAs"

	PermServiceAccountKeysCreate = "iam.serviceAccountKeys.create"
	PermServiceAccountKeysGet    = "iam.serviceAccountKeys.get"
	PermServiceAccountKeysList   = "iam.serviceAccountKeys.list"
	PermServiceAccountKeysDelete = "iam.serviceAccountKeys.delete"
)

var allPermissions = []string{
	PermProjectsCreate, PermProjectsGet, PermProjectsList, PermProjectsUpdate, PermProjectsDelete,
	PermProjectsGetIAMPolicy, PermProjectsSetIAMPolicy,
	PermServiceAccountsCreate, PermServiceAccountsGet, PermServiceAccountsList, PermServiceAccountsUpdate,
	PermServiceAccountsDelete, PermServiceAccountsEnable, PermServiceAccountsDisable, PermServiceAccountsActAs,
	PermServiceAccountKeysCreate, PermServiceAccountKeysGet, PermServiceAccountKeysList, PermServiceAccountKeysDelete,
}

// Role is a named set of permissions.
type Role struct {
	Name        string
	Title       string
	Description string
	Permissions []string
}

func isRead(permission string) bool {
	verb := permission[strings.LastIndex(permission, ".")+1:]
	return verb == "get" || verb == "list" || verb == "getIamPolicy"
}

func permissionsWhere(keep func(string) bool) []string {
	var kept []string
	for _, permission := range allPermissions {
		if keep(permission) {
			kept = append(kept, permission)
		}
	}
	return kept
}

var roles = []Role{
	{
		Name: "roles/owner", Title: "Owner", Description: "Full access to all resources of a project.",
		Permissions: permissionsWhere(func(p string) bool { return p != PermProjectsCreate }),
	},
	{
		Name: "roles/editor", Title: "Editor", Description: "Edit access to all resources, without access management.",
		Permissions: permissionsWhere(func(p string) bool {
			return p != PermProjectsCreate && p != PermProjectsSetIAMPolicy && p != PermProjectsDelete
		}),
	},
	{
		Name: "roles/viewer", Title: "Viewer", Description: "Read access to all resources.",
		Permissions: permissionsWhere(isRead),
	},
	{
		Name: "roles/iam.serviceAccountAdmin", Title: "Service Account Admin", Description: "Create and manage service accounts.",
		Permissions: []string{
			PermProjectsGet, PermServiceAccountsCreate, PermServiceAccountsGet, PermServiceAccountsList,
			PermServiceAccountsUpdate, PermServiceAccountsDelete, PermServiceAccountsEnable, PermServiceAccountsDisable,
		},
	},
	{
		Name: "roles/iam.serviceAccountKeyAdmin", Title: "Service Account Key Admin", Description: "Create and manage service account keys.",
		Permissions: []string{
			PermServiceAccountsGet, PermServiceAccountsList, PermServiceAccountKeysCreate,
			PermServiceAccountKeysGet, PermServiceAccountKeysList, PermServiceAccountKeysDelete,
		},
	},
	{
		Name: "roles/iam.serviceAccountUser", Title: "Service Account User", Description: "Run operations as a service account.",
		Permissions: []string{PermServiceAccountsActAs, PermServiceAccountsGet, PermServiceAccountsList},
	},
	{
		Name: "roles/resourcemanager.projectIamAdmin", Title: "Project IAM Admin", Description: "Administer the IAM policy of a project.",
		Permissions: []string{PermProjectsGet, PermProjectsGetIAMPolicy, PermProjectsSetIAMPolicy},
	},
	{
		Name: "roles/resourcemanager.projectCreator", Title: "Project Creator", Description: "Create new projects.",
		Permissions: []string{PermProjectsCreate},
	},
}

// Roles returns the predefined role catalogue, ordered by name.
func Roles() []Role {
	catalogue := slices.Clone(roles)
	slices.SortFunc(catalogue, func(a, b Role) int { return strings.Compare(a.Name, b.Name) })
	return catalogue
}

// LookupRole finds a predefined role by its name ("roles/viewer").
func LookupRole(name string) (Role, bool) {
	for _, role := range roles {
		if role.Name == name {
			return role, true
		}
	}
	return Role{}, false
}
