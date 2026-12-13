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

	poolsPath             = "/v1/locations/global/workforcePools"
	poolPath              = poolsPath + "/{pool}"
	providersPath         = poolPath + "/providers"
	providerPath          = providersPath + "/{provider}"
	poolOperationPath     = poolPath + "/operations/{operation}"
	providerOperationPath = providerPath + "/operations/{operation}"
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
		httpapi.Post(poolsPath, "Create a workforce pool in the organization of the installation; returns a done operation", domain.PermWorkforcePoolsCreate),
		httpapi.Get(poolsPath, "List the workforce pools of the organization", domain.PermWorkforcePoolsList),
		httpapi.Get(poolPath, "Get a workforce pool", domain.PermWorkforcePoolsGet),
		httpapi.Patch(poolPath, "Change the fields of a workforce pool named by updateMask; returns a done operation", domain.PermWorkforcePoolsUpdate),
		httpapi.Delete(poolPath, "Delete a workforce pool and its providers at once; returns a done operation", domain.PermWorkforcePoolsDelete),
		httpapi.Get(poolOperationPath, "Get the operation of a change of a workforce pool, done as long as the pool exists", domain.PermWorkforcePoolsGet),
		httpapi.Post(providersPath, "Add an OpenID Connect provider to a workforce pool; returns a done operation", domain.PermWorkforcePoolProvidersCreate),
		httpapi.Get(providersPath, "List the providers of a workforce pool", domain.PermWorkforcePoolProvidersList),
		httpapi.Get(providerPath, "Get a provider of a workforce pool", domain.PermWorkforcePoolProvidersGet),
		httpapi.Patch(providerPath, "Change the fields of a provider named by updateMask; returns a done operation", domain.PermWorkforcePoolProvidersUpdate),
		httpapi.Delete(providerPath, "Delete a provider of a workforce pool; returns a done operation", domain.PermWorkforcePoolProvidersDelete),
		httpapi.Get(providerOperationPath, "Get the operation of a change of a provider, done as long as the provider exists", domain.PermWorkforcePoolProvidersGet),
	}
}
