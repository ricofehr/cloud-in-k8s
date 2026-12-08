package iamv1

import (
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const (
	accountsPath = "/v1/projects/{project}/serviceAccounts"
	accountPath  = accountsPath + "/{account}"
	keysPath     = accountPath + "/keys"
	keyPath      = keysPath + "/{key}"
)

// Routes lists the methods of the IAM API the platform implements.
func Routes() []httpapi.Route {
	return []httpapi.Route{
		httpapi.Post(accountsPath, "Create a service account", domain.PermServiceAccountsCreate),
		httpapi.Get(accountsPath, "List the service accounts of a project", domain.PermServiceAccountsList),
		httpapi.Get(accountPath, "Get a service account", domain.PermServiceAccountsGet),
		httpapi.Patch(accountPath, "Change the display name or description of a service account", domain.PermServiceAccountsUpdate),
		httpapi.Put(accountPath, "Replace the display name and description of a service account", domain.PermServiceAccountsUpdate),
		httpapi.Delete(accountPath, "Delete a service account and its keys", domain.PermServiceAccountsDelete),
		httpapi.Post(accountPath+":enable", "Enable a service account", domain.PermServiceAccountsEnable),
		httpapi.Post(accountPath+":disable", "Disable a service account", domain.PermServiceAccountsDisable),
		httpapi.Post(keysPath, "Create a key; the key file is returned once", domain.PermServiceAccountKeysCreate),
		httpapi.Get(keysPath, "List the keys of a service account", domain.PermServiceAccountKeysList),
		httpapi.Get(keyPath, "Get a key, without private material", domain.PermServiceAccountKeysGet),
		httpapi.Delete(keyPath, "Delete a key; it stops working at once", domain.PermServiceAccountKeysDelete),
		httpapi.Get("/v1/roles", "List the predefined roles"),
		httpapi.Get("/v1/roles/{role}", "Get a predefined role"),
	}
}
