package crmv1

import (
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const projectPath = "/v1/projects/{project}"

// Routes lists the methods of the Cloud Resource Manager API the platform implements.
func Routes() []httpapi.Route {
	return []httpapi.Route{
		httpapi.Post("/v1/projects", "Create a project; returns an operation", domain.PermProjectsCreate),
		httpapi.Get("/v1/projects", "List the projects the caller may get"),
		httpapi.Get(projectPath, "Get a project by id or number", domain.PermProjectsGet),
		httpapi.Put(projectPath, "Change the display name and labels of a project", domain.PermProjectsUpdate),
		httpapi.Delete(projectPath, "Delete a project and everything it owns", domain.PermProjectsDelete),
		httpapi.Post(projectPath+":getIamPolicy", "Get the IAM policy of a project", domain.PermProjectsGetIAMPolicy),
		httpapi.Post(projectPath+":setIamPolicy", "Replace the IAM policy of a project", domain.PermProjectsSetIAMPolicy),
		httpapi.Post(projectPath+":testIamPermissions", "Test which permissions the caller holds on a project"),
		httpapi.Get("/v1/operations/{operation}", "Poll the operation of a project creation", domain.PermProjectsGet),
	}
}
