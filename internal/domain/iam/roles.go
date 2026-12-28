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
	PermProjectsMove         = "resourcemanager.projects.move"

	PermOrganizationsGet          = "resourcemanager.organizations.get"
	PermOrganizationsGetIAMPolicy = "resourcemanager.organizations.getIamPolicy"
	PermOrganizationsSetIAMPolicy = "resourcemanager.organizations.setIamPolicy"

	PermFoldersCreate       = "resourcemanager.folders.create"
	PermFoldersGet          = "resourcemanager.folders.get"
	PermFoldersList         = "resourcemanager.folders.list"
	PermFoldersUpdate       = "resourcemanager.folders.update"
	PermFoldersMove         = "resourcemanager.folders.move"
	PermFoldersDelete       = "resourcemanager.folders.delete"
	PermFoldersGetIAMPolicy = "resourcemanager.folders.getIamPolicy"
	PermFoldersSetIAMPolicy = "resourcemanager.folders.setIamPolicy"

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

	PermWorkforcePoolsCreate = "iam.workforcePools.create"
	PermWorkforcePoolsGet    = "iam.workforcePools.get"
	PermWorkforcePoolsList   = "iam.workforcePools.list"
	PermWorkforcePoolsUpdate = "iam.workforcePools.update"
	PermWorkforcePoolsDelete = "iam.workforcePools.delete"

	PermWorkforcePoolProvidersCreate = "iam.workforcePoolProviders.create"
	PermWorkforcePoolProvidersGet    = "iam.workforcePoolProviders.get"
	PermWorkforcePoolProvidersList   = "iam.workforcePoolProviders.list"
	PermWorkforcePoolProvidersUpdate = "iam.workforcePoolProviders.update"
	PermWorkforcePoolProvidersDelete = "iam.workforcePoolProviders.delete"

	// PermComputeProjectsGet reads what Compute keeps about a project, which clients ask for
	// before they create an instance.
	PermComputeProjectsGet = "compute.projects.get"

	PermRegionsGet  = "compute.regions.get"
	PermRegionsList = "compute.regions.list"
	PermZonesGet    = "compute.zones.get"
	PermZonesList   = "compute.zones.list"

	PermNetworksCreate        = "compute.networks.create"
	PermNetworksGet           = "compute.networks.get"
	PermNetworksList          = "compute.networks.list"
	PermNetworksDelete        = "compute.networks.delete"
	PermNetworksUpdatePolicy  = "compute.networks.updatePolicy"
	PermNetworksAddPeering    = "compute.networks.addPeering"
	PermNetworksRemovePeering = "compute.networks.removePeering"
	PermNetworksUpdatePeering = "compute.networks.updatePeering"

	PermSubnetworksCreate = "compute.subnetworks.create"
	PermSubnetworksGet    = "compute.subnetworks.get"
	PermSubnetworksList   = "compute.subnetworks.list"
	PermSubnetworksDelete = "compute.subnetworks.delete"
	PermSubnetworksUse    = "compute.subnetworks.use"
	// PermSubnetworksUseExternalIP lets a workload of a subnetwork hold an external address.
	PermSubnetworksUseExternalIP = "compute.subnetworks.useExternalIp"

	PermAddressesCreate    = "compute.addresses.create"
	PermAddressesGet       = "compute.addresses.get"
	PermAddressesList      = "compute.addresses.list"
	PermAddressesDelete    = "compute.addresses.delete"
	PermAddressesSetLabels = "compute.addresses.setLabels"
	PermAddressesUse       = "compute.addresses.use"

	PermGlobalAddressesCreate    = "compute.globalAddresses.create"
	PermGlobalAddressesGet       = "compute.globalAddresses.get"
	PermGlobalAddressesList      = "compute.globalAddresses.list"
	PermGlobalAddressesDelete    = "compute.globalAddresses.delete"
	PermGlobalAddressesSetLabels = "compute.globalAddresses.setLabels"
	PermGlobalAddressesUse       = "compute.globalAddresses.use"

	PermServiceNetworkingAddPeering       = "servicenetworking.services.addPeering"
	PermServiceNetworkingGet              = "servicenetworking.services.get"
	PermServiceNetworkingDeleteConnection = "servicenetworking.services.deleteConnection"

	PermFirewallsCreate = "compute.firewalls.create"
	PermFirewallsGet    = "compute.firewalls.get"
	PermFirewallsList   = "compute.firewalls.list"
	PermFirewallsUpdate = "compute.firewalls.update"
	PermFirewallsDelete = "compute.firewalls.delete"

	PermRoutersCreate = "compute.routers.create"
	PermRoutersGet    = "compute.routers.get"
	PermRoutersList   = "compute.routers.list"
	PermRoutersUpdate = "compute.routers.update"
	PermRoutersDelete = "compute.routers.delete"

	PermDisksCreate    = "compute.disks.create"
	PermDisksGet       = "compute.disks.get"
	PermDisksList      = "compute.disks.list"
	PermDisksDelete    = "compute.disks.delete"
	PermDisksResize    = "compute.disks.resize"
	PermDisksSetLabels = "compute.disks.setLabels"
	PermDisksUse       = "compute.disks.use"

	PermImagesGet         = "compute.images.get"
	PermImagesList        = "compute.images.list"
	PermImagesUseReadOnly = "compute.images.useReadOnly"

	PermMachineTypesGet  = "compute.machineTypes.get"
	PermMachineTypesList = "compute.machineTypes.list"
	PermDiskTypesGet     = "compute.diskTypes.get"
	PermDiskTypesList    = "compute.diskTypes.list"

	PermInstancesCreate              = "compute.instances.create"
	PermInstancesGet                 = "compute.instances.get"
	PermInstancesList                = "compute.instances.list"
	PermInstancesDelete              = "compute.instances.delete"
	PermInstancesStart               = "compute.instances.start"
	PermInstancesStop                = "compute.instances.stop"
	PermInstancesReset               = "compute.instances.reset"
	PermInstancesSetMetadata         = "compute.instances.setMetadata"
	PermInstancesSetLabels           = "compute.instances.setLabels"
	PermInstancesSetTags             = "compute.instances.setTags"
	PermInstancesGetSerialPortOutput = "compute.instances.getSerialPortOutput"
	PermInstancesAttachDisk          = "compute.instances.attachDisk"
	PermInstancesDetachDisk          = "compute.instances.detachDisk"
	PermInstancesAddAccessConfig     = "compute.instances.addAccessConfig"
	PermInstancesDeleteAccessConfig  = "compute.instances.deleteAccessConfig"

	PermSQLInstancesCreate        = "cloudsql.instances.create"
	PermSQLInstancesGet           = "cloudsql.instances.get"
	PermSQLInstancesList          = "cloudsql.instances.list"
	PermSQLInstancesUpdate        = "cloudsql.instances.update"
	PermSQLInstancesDelete        = "cloudsql.instances.delete"
	PermSQLInstancesRestart       = "cloudsql.instances.restart"
	PermSQLInstancesClone         = "cloudsql.instances.clone"
	PermSQLInstancesRestoreBackup = "cloudsql.instances.restoreBackup"
	PermSQLInstancesConnect       = "cloudsql.instances.connect"

	PermSQLDatabasesCreate = "cloudsql.databases.create"
	PermSQLDatabasesGet    = "cloudsql.databases.get"
	PermSQLDatabasesList   = "cloudsql.databases.list"
	PermSQLDatabasesUpdate = "cloudsql.databases.update"
	PermSQLDatabasesDelete = "cloudsql.databases.delete"

	PermSQLUsersCreate = "cloudsql.users.create"
	PermSQLUsersList   = "cloudsql.users.list"
	PermSQLUsersUpdate = "cloudsql.users.update"
	PermSQLUsersDelete = "cloudsql.users.delete"

	PermSQLBackupRunsCreate = "cloudsql.backupRuns.create"
	PermSQLBackupRunsGet    = "cloudsql.backupRuns.get"
	PermSQLBackupRunsList   = "cloudsql.backupRuns.list"
	PermSQLBackupRunsDelete = "cloudsql.backupRuns.delete"
)

var computeLocationRead = []string{PermRegionsGet, PermRegionsList, PermZonesGet, PermZonesList}

var computeNetworkRead = []string{
	PermNetworksGet, PermNetworksList, PermSubnetworksGet, PermSubnetworksList,
	PermFirewallsGet, PermFirewallsList, PermRoutersGet, PermRoutersList, PermAddressesGet, PermAddressesList,
	PermGlobalAddressesGet, PermGlobalAddressesList,
}

var serviceNetworking = []string{
	PermServiceNetworkingAddPeering, PermServiceNetworkingGet, PermServiceNetworkingDeleteConnection,
}

var computeAddressUse = []string{
	PermSubnetworksUseExternalIP, PermAddressesUse, PermAddressesGet, PermAddressesList,
}

var computeCatalogRead = []string{
	PermImagesGet, PermImagesList, PermMachineTypesGet, PermMachineTypesList, PermDiskTypesGet, PermDiskTypesList,
}

var computeDisks = []string{
	PermDisksCreate, PermDisksGet, PermDisksList, PermDisksDelete, PermDisksResize, PermDisksSetLabels, PermDisksUse,
}

var computeInstances = []string{
	PermInstancesCreate, PermInstancesGet, PermInstancesList, PermInstancesDelete, PermInstancesStart, PermInstancesStop,
	PermInstancesReset, PermInstancesSetMetadata, PermInstancesSetLabels, PermInstancesSetTags,
	PermInstancesGetSerialPortOutput, PermInstancesAttachDisk, PermInstancesDetachDisk,
	PermInstancesAddAccessConfig, PermInstancesDeleteAccessConfig,
}

var sqlInstances = []string{
	PermSQLInstancesCreate, PermSQLInstancesGet, PermSQLInstancesList, PermSQLInstancesUpdate, PermSQLInstancesDelete,
	PermSQLInstancesRestart, PermSQLInstancesClone, PermSQLInstancesRestoreBackup, PermSQLInstancesConnect,
}

var sqlDatabases = []string{
	PermSQLDatabasesCreate, PermSQLDatabasesGet, PermSQLDatabasesList, PermSQLDatabasesUpdate, PermSQLDatabasesDelete,
}

var sqlUsers = []string{PermSQLUsersCreate, PermSQLUsersList, PermSQLUsersUpdate, PermSQLUsersDelete}

var sqlBackupRuns = []string{
	PermSQLBackupRunsCreate, PermSQLBackupRunsGet, PermSQLBackupRunsList, PermSQLBackupRunsDelete,
}

var organizationPermissions = []string{PermOrganizationsGet, PermOrganizationsGetIAMPolicy, PermOrganizationsSetIAMPolicy}

var folderPermissions = []string{
	PermFoldersCreate, PermFoldersGet, PermFoldersList, PermFoldersUpdate, PermFoldersMove, PermFoldersDelete,
	PermFoldersGetIAMPolicy, PermFoldersSetIAMPolicy,
}

var projectPolicyAccess = []string{PermProjectsGet, PermProjectsList, PermProjectsGetIAMPolicy, PermProjectsSetIAMPolicy}

// editorExcluded are the permissions roles/editor leaves to owners: deleting projects, access
// management, and changing the shape of the hierarchy.
var editorExcluded = []string{
	PermProjectsCreate, PermProjectsSetIAMPolicy, PermProjectsDelete, PermProjectsMove,
	PermOrganizationsSetIAMPolicy,
	PermFoldersCreate, PermFoldersMove, PermFoldersDelete, PermFoldersSetIAMPolicy,
}

var workforcePoolRead = []string{
	PermWorkforcePoolsGet, PermWorkforcePoolsList, PermWorkforcePoolProvidersGet, PermWorkforcePoolProvidersList,
}

var workforcePoolWrite = []string{
	PermWorkforcePoolsCreate, PermWorkforcePoolsUpdate, PermWorkforcePoolsDelete,
	PermWorkforcePoolProvidersCreate, PermWorkforcePoolProvidersUpdate, PermWorkforcePoolProvidersDelete,
}

var allPermissions = []string{
	PermProjectsCreate, PermProjectsGet, PermProjectsList, PermProjectsUpdate, PermProjectsDelete,
	PermProjectsGetIAMPolicy, PermProjectsSetIAMPolicy, PermProjectsMove,
	PermOrganizationsGet, PermOrganizationsGetIAMPolicy, PermOrganizationsSetIAMPolicy,
	PermFoldersCreate, PermFoldersGet, PermFoldersList, PermFoldersUpdate, PermFoldersMove, PermFoldersDelete,
	PermFoldersGetIAMPolicy, PermFoldersSetIAMPolicy,
	PermServiceAccountsCreate, PermServiceAccountsGet, PermServiceAccountsList, PermServiceAccountsUpdate,
	PermServiceAccountsDelete, PermServiceAccountsEnable, PermServiceAccountsDisable, PermServiceAccountsActAs,
	PermServiceAccountKeysCreate, PermServiceAccountKeysGet, PermServiceAccountKeysList, PermServiceAccountKeysDelete,
	PermWorkforcePoolsCreate, PermWorkforcePoolsGet, PermWorkforcePoolsList, PermWorkforcePoolsUpdate, PermWorkforcePoolsDelete,
	PermWorkforcePoolProvidersCreate, PermWorkforcePoolProvidersGet, PermWorkforcePoolProvidersList,
	PermWorkforcePoolProvidersUpdate, PermWorkforcePoolProvidersDelete,
	PermComputeProjectsGet, PermRegionsGet, PermRegionsList, PermZonesGet, PermZonesList,
	PermNetworksCreate, PermNetworksGet, PermNetworksList, PermNetworksDelete, PermNetworksUpdatePolicy,
	PermSubnetworksCreate, PermSubnetworksGet, PermSubnetworksList, PermSubnetworksDelete, PermSubnetworksUse,
	PermSubnetworksUseExternalIP,
	PermAddressesCreate, PermAddressesGet, PermAddressesList, PermAddressesDelete, PermAddressesSetLabels, PermAddressesUse,
	PermNetworksAddPeering, PermNetworksRemovePeering, PermNetworksUpdatePeering,
	PermGlobalAddressesCreate, PermGlobalAddressesGet, PermGlobalAddressesList, PermGlobalAddressesDelete,
	PermGlobalAddressesSetLabels, PermGlobalAddressesUse,
	PermServiceNetworkingAddPeering, PermServiceNetworkingGet, PermServiceNetworkingDeleteConnection,
	PermFirewallsCreate, PermFirewallsGet, PermFirewallsList, PermFirewallsUpdate, PermFirewallsDelete,
	PermRoutersCreate, PermRoutersGet, PermRoutersList, PermRoutersUpdate, PermRoutersDelete,
	PermDisksCreate, PermDisksGet, PermDisksList, PermDisksDelete, PermDisksResize, PermDisksSetLabels, PermDisksUse,
	PermImagesGet, PermImagesList, PermImagesUseReadOnly,
	PermMachineTypesGet, PermMachineTypesList, PermDiskTypesGet, PermDiskTypesList,
	PermInstancesCreate, PermInstancesGet, PermInstancesList, PermInstancesDelete, PermInstancesStart, PermInstancesStop,
	PermInstancesReset, PermInstancesSetMetadata, PermInstancesSetLabels, PermInstancesSetTags,
	PermInstancesGetSerialPortOutput, PermInstancesAttachDisk, PermInstancesDetachDisk,
	PermInstancesAddAccessConfig, PermInstancesDeleteAccessConfig,
	PermSQLInstancesCreate, PermSQLInstancesGet, PermSQLInstancesList, PermSQLInstancesUpdate, PermSQLInstancesDelete,
	PermSQLInstancesRestart, PermSQLInstancesClone, PermSQLInstancesRestoreBackup, PermSQLInstancesConnect,
	PermSQLDatabasesCreate, PermSQLDatabasesGet, PermSQLDatabasesList, PermSQLDatabasesUpdate, PermSQLDatabasesDelete,
	PermSQLUsersCreate, PermSQLUsersList, PermSQLUsersUpdate, PermSQLUsersDelete,
	PermSQLBackupRunsCreate, PermSQLBackupRunsGet, PermSQLBackupRunsList, PermSQLBackupRunsDelete,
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
	return verb == "get" || verb == "list" || verb == "getIamPolicy" || verb == "getSerialPortOutput"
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
		Name: "roles/owner", Title: "Owner", Description: "Full access to all resources below where it is bound.",
		Permissions: permissionsWhere(func(p string) bool { return p != PermProjectsCreate }),
	},
	{
		Name: "roles/editor", Title: "Editor", Description: "Edit access to all resources, without access management.",
		Permissions: permissionsWhere(func(p string) bool {
			return !slices.Contains(editorExcluded, p) && !slices.Contains(workforcePoolWrite, p)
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
		Name: "roles/iam.workforcePoolAdmin", Title: "IAM Workforce Pool Admin",
		Description: "Create and manage workforce pools and their providers.",
		Permissions: slices.Concat(workforcePoolRead, workforcePoolWrite),
	},
	{
		Name: "roles/iam.workforcePoolViewer", Title: "IAM Workforce Pool Viewer",
		Description: "Read workforce pools and their providers.",
		Permissions: workforcePoolRead,
	},
	{
		Name: "roles/resourcemanager.projectIamAdmin", Title: "Project IAM Admin", Description: "Administer the IAM policy of a project.",
		Permissions: []string{PermProjectsGet, PermProjectsGetIAMPolicy, PermProjectsSetIAMPolicy},
	},
	{
		Name: "roles/resourcemanager.projectCreator", Title: "Project Creator",
		Description: "Create projects under the organization or folder where it is bound.",
		Permissions: []string{PermProjectsCreate},
	},
	{
		Name: "roles/resourcemanager.organizationAdmin", Title: "Organization Administrator",
		Description: "Administer the organization, its folders and the IAM policies of its projects.",
		Permissions: slices.Concat(organizationPermissions, folderPermissions, projectPolicyAccess),
	},
	{
		Name: "roles/resourcemanager.organizationViewer", Title: "Organization Viewer",
		Description: "Read the organization.",
		Permissions: []string{PermOrganizationsGet},
	},
	{
		Name: "roles/resourcemanager.folderAdmin", Title: "Folder Admin",
		Description: "Administer folders, and move and administer the IAM policies of the projects under them.",
		Permissions: slices.Concat(folderPermissions, projectPolicyAccess, []string{PermProjectsMove, PermOrganizationsGet}),
	},
	{
		Name: "roles/resourcemanager.folderCreator", Title: "Folder Creator", Description: "Create folders and read them.",
		Permissions: []string{PermFoldersCreate, PermFoldersGet, PermFoldersList},
	},
	{
		Name: "roles/resourcemanager.folderEditor", Title: "Folder Editor",
		Description: "Rename folders and read them and their IAM policies.",
		Permissions: []string{PermFoldersGet, PermFoldersList, PermFoldersUpdate, PermFoldersGetIAMPolicy},
	},
	{
		Name: "roles/resourcemanager.folderViewer", Title: "Folder Viewer", Description: "Read folders.",
		Permissions: []string{PermFoldersGet, PermFoldersList},
	},
	{
		Name: "roles/resourcemanager.folderMover", Title: "Folder Mover", Description: "Move folders and read them.",
		Permissions: []string{PermFoldersMove, PermFoldersGet, PermFoldersList},
	},
	{
		Name: "roles/resourcemanager.projectMover", Title: "Project Mover",
		Description: "Move and update projects, and read the folders they move between.",
		Permissions: []string{PermProjectsGet, PermProjectsUpdate, PermProjectsMove, PermFoldersGet, PermFoldersList},
	},
	{
		Name: "roles/compute.networkAdmin", Title: "Compute Network Admin",
		Description: "Create and manage networks, subnetworks, routers, addresses and global addresses; remove peerings; read firewall rules.",
		Permissions: slices.Concat(computeLocationRead, computeNetworkRead, []string{
			PermProjectsGet, PermNetworksCreate, PermNetworksDelete, PermNetworksUpdatePolicy,
			PermSubnetworksCreate, PermSubnetworksDelete, PermSubnetworksUse,
			PermRoutersCreate, PermRoutersUpdate, PermRoutersDelete,
			PermAddressesCreate, PermAddressesDelete, PermAddressesSetLabels, PermAddressesUse, PermSubnetworksUseExternalIP,
			PermGlobalAddressesCreate, PermGlobalAddressesDelete, PermGlobalAddressesSetLabels, PermGlobalAddressesUse,
			PermNetworksAddPeering, PermNetworksRemovePeering, PermNetworksUpdatePeering,
		}),
	},
	{
		Name: "roles/compute.securityAdmin", Title: "Compute Security Admin",
		Description: "Create and manage firewall rules; read networks.",
		Permissions: slices.Concat(computeLocationRead, []string{
			PermProjectsGet, PermNetworksGet, PermNetworksList, PermNetworksUpdatePolicy,
			PermFirewallsCreate, PermFirewallsGet, PermFirewallsList, PermFirewallsUpdate, PermFirewallsDelete,
		}),
	},
	{
		Name: "roles/compute.networkViewer", Title: "Compute Network Viewer",
		Description: "Read networks, subnetworks, firewall rules, routers, addresses and global addresses.",
		Permissions: slices.Concat(computeLocationRead, computeNetworkRead, []string{PermProjectsGet}),
	},
	{
		Name: "roles/servicenetworking.networksAdmin", Title: "Service Networking Admin",
		Description: "Connect networks to service producers through private services access, and remove those connections.",
		Permissions: slices.Concat(serviceNetworking, []string{PermProjectsGet}),
	},
	{
		Name: "roles/compute.storageAdmin", Title: "Compute Storage Admin",
		Description: "Create and manage disks; read images, machine types and disk types.",
		Permissions: slices.Concat(computeLocationRead, computeCatalogRead, computeDisks,
			[]string{PermProjectsGet, PermImagesUseReadOnly}),
	},
	{
		Name: "roles/compute.instanceAdmin.v1", Title: "Compute Instance Admin (v1)",
		Description: "Create and manage instances and disks, and use subnetworks and external addresses; read images, machine types, disk types, networks and addresses.",
		Permissions: slices.Concat(computeLocationRead, computeCatalogRead, computeDisks, computeInstances, computeAddressUse, []string{
			PermProjectsGet, PermComputeProjectsGet, PermImagesUseReadOnly, PermSubnetworksUse,
			PermNetworksGet, PermNetworksList, PermSubnetworksGet, PermSubnetworksList,
		}),
	},
	{
		Name: "roles/cloudsql.admin", Title: "Cloud SQL Admin",
		Description: "Create and manage Cloud SQL instances, databases, users and backups.",
		Permissions: slices.Concat(sqlInstances, sqlDatabases, sqlUsers, sqlBackupRuns),
	},
	{
		Name: "roles/cloudsql.editor", Title: "Cloud SQL Editor",
		Description: "Create and manage Cloud SQL instances, databases and backups, without deleting instances or managing users.",
		Permissions: slices.Concat(
			slices.DeleteFunc(slices.Clone(sqlInstances), func(p string) bool { return p == PermSQLInstancesDelete }),
			sqlDatabases, sqlBackupRuns),
	},
	{
		Name: "roles/cloudsql.viewer", Title: "Cloud SQL Viewer",
		Description: "Read Cloud SQL instances, databases and backup runs.",
		Permissions: []string{
			PermSQLInstancesGet, PermSQLInstancesList, PermSQLDatabasesGet, PermSQLDatabasesList,
			PermSQLBackupRunsGet, PermSQLBackupRunsList,
		},
	},
	{
		Name: "roles/cloudsql.client", Title: "Cloud SQL Client",
		Description: "Connect to Cloud SQL instances.",
		Permissions: []string{PermSQLInstancesGet, PermSQLInstancesConnect},
	},
	{
		Name: "roles/compute.networkUser", Title: "Compute Network User",
		Description: "Use subnetworks and external addresses; read networks, subnetworks and addresses.",
		Permissions: slices.Concat(computeAddressUse, []string{
			PermProjectsGet, PermSubnetworksUse, PermNetworksGet, PermNetworksList, PermSubnetworksGet, PermSubnetworksList,
		}),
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
