package crmv1

import (
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const (
	projectPath      = "/v1/projects/{project}"
	organizationPath = "/v1/organizations/{organization}"
)

// Routes lists the methods of the Cloud Resource Manager v1 API the platform implements.
func Routes() []httpapi.Route {
	return []httpapi.Route{
		httpapi.Post("/v1/projects", "Create a project under the organization or a folder; returns an operation", domain.PermProjectsCreate),
		httpapi.Get("/v1/projects", "List the projects the caller may get"),
		httpapi.Get(projectPath, "Get a project by id or number", domain.PermProjectsGet),
		httpapi.Put(projectPath, "Change the display name and labels of a project, or move it to another parent",
			domain.PermProjectsUpdate).
			Requiring(domain.PermProjectsUpdate + "; to move it, " + domain.PermProjectsMove + " and " +
				domain.PermProjectsCreate + " on the destination"),
		httpapi.Delete(projectPath, "Delete a project and everything it owns", domain.PermProjectsDelete),
		httpapi.Post(projectPath+":getIamPolicy", "Get the IAM policy of a project", domain.PermProjectsGetIAMPolicy),
		httpapi.Post(projectPath+":setIamPolicy", "Replace the IAM policy of a project", domain.PermProjectsSetIAMPolicy),
		httpapi.Post(projectPath+":testIamPermissions", "Test which permissions the caller holds on a project"),
		httpapi.Post(projectPath+":getAncestry", "List the project, the folders above it and the organization", domain.PermProjectsGet),
		httpapi.Get("/v1/operations/{operation}", "Poll the operation of a project creation or of a folder change").
			Requiring(domain.PermProjectsGet + " on the project, or " + domain.PermFoldersGet + " on the folder"),
		httpapi.Get(organizationPath, "Get the organization of the installation", domain.PermOrganizationsGet),
		httpapi.Post("/v1/organizations:search", "List the organization when the caller may get it"),
		httpapi.Post(organizationPath+":getIamPolicy", "Get the IAM policy of the organization", domain.PermOrganizationsGetIAMPolicy),
		httpapi.Post(organizationPath+":setIamPolicy", "Replace the IAM policy of the organization", domain.PermOrganizationsSetIAMPolicy),
		httpapi.Post(organizationPath+":testIamPermissions", "Test which permissions the caller holds on the organization"),
	}
}
