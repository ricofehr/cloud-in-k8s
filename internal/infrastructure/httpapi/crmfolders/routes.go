package crmfolders

import (
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

// Routes lists the folder methods of the Cloud Resource Manager API the platform implements,
// v2 then v3.
func Routes() []httpapi.Route {
	routes := append(versionRoutes(v2), versionRoutes(v3)...)
	return append(routes, httpapi.Get("/v3/effectiveTags", "List the tags of a folder, a project or the organization: always none").
		Requiring("read access to the parent"))
}

func versionRoutes(version string) []httpapi.Route {
	collection := "/" + version + "/folders"
	folder := collection + "/{folder}"
	search := httpapi.Get(collection+":search", "Search the folders the caller may get")
	parentIn := "in the body"
	deleted := "returns a done operation"
	if version == v2 {
		search = httpapi.Post(collection+":search", "Search the folders the caller may get")
		parentIn = "in the parent query parameter"
		deleted = "returns the folder"
	}
	return []httpapi.Route{
		httpapi.Post(collection, "Create a folder, its parent "+parentIn+"; returns a done operation", domain.PermFoldersCreate),
		httpapi.Get(collection, "List the folders of a parent that the caller may get", domain.PermFoldersList),
		search,
		httpapi.Get(folder, "Get a folder", domain.PermFoldersGet),
		httpapi.Patch(folder, "Change the display name of a folder", domain.PermFoldersUpdate),
		httpapi.Delete(folder, "Delete an empty folder at once; "+deleted, domain.PermFoldersDelete),
		httpapi.Post(folder+":move", "Move a folder to another parent; returns a done operation", domain.PermFoldersMove).
			Requiring(domain.PermFoldersMove + ", and " + domain.PermFoldersCreate + " on the destination"),
		httpapi.Post(folder+":getIamPolicy", "Get the IAM policy of a folder", domain.PermFoldersGetIAMPolicy),
		httpapi.Post(folder+":setIamPolicy", "Replace the IAM policy of a folder", domain.PermFoldersSetIAMPolicy),
		httpapi.Post(folder+":testIamPermissions", "Test which permissions the caller holds on a folder"),
	}
}
