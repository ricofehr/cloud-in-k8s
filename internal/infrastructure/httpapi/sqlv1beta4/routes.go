package sqlv1beta4

import (
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const (
	instancesPath  = "/v1beta4/projects/{project}/instances"
	instancePath   = instancesPath + "/{instance}"
	databasesPath  = instancePath + "/databases"
	usersPath      = instancePath + "/users"
	backupRunsPath = instancePath + "/backupRuns"
)

// Routes lists the Cloud SQL Admin methods the platform implements. The others of the API
// answer 501, and so do these when the installation has no SQL backend.
func Routes() []httpapi.Route {
	return []httpapi.Route{
		httpapi.Post(instancesPath, "Create a PostgreSQL instance; returns an operation", iam.PermSQLInstancesCreate),
		httpapi.Get(instancesPath, "List the instances of the project", iam.PermSQLInstancesList),
		httpapi.Get(instancePath, "Get an instance", iam.PermSQLInstancesGet),
		httpapi.Patch(instancePath, "Merge settings onto the current ones of an instance, "+
			"checked against the settings version; returns an operation", iam.PermSQLInstancesUpdate),
		httpapi.Put(instancePath, "Replace the settings of an instance, checked against the settings version; returns an operation",
			iam.PermSQLInstancesUpdate),
		httpapi.Delete(instancePath, "Delete an instance, refused while deletion protection is on; returns an operation",
			iam.PermSQLInstancesDelete),
		httpapi.Post(instancePath+"/restart", "Restart the servers of an instance; returns an operation", iam.PermSQLInstancesRestart),
		httpapi.Get(instancePath+"/connectSettings", "Get what a client needs to connect to an instance: addresses and server certificate",
			iam.PermSQLInstancesConnect),
		httpapi.Post(instancePath+"/restoreBackup", "Replace the data of an instance with a backup run of an instance of the project; "+
			"returns an operation", iam.PermSQLInstancesRestoreBackup),
		httpapi.Post(instancePath+"/clone", "Create an instance from the backups of another, as it was at a point in time; "+
			"returns an operation", iam.PermSQLInstancesClone),
		httpapi.Post(backupRunsPath, "Take an on-demand backup of an instance; returns an operation", iam.PermSQLBackupRunsCreate),
		httpapi.Get(backupRunsPath, "List the backup runs of an instance, the newest first", iam.PermSQLBackupRunsList),
		httpapi.Get(backupRunsPath+"/{id}", "Get a backup run", iam.PermSQLBackupRunsGet),
		httpapi.Delete(backupRunsPath+"/{id}", "Delete a backup run, which can then no longer be restored; returns an operation",
			iam.PermSQLBackupRunsDelete),
		httpapi.Post(databasesPath, "Create a database in an instance; returns an operation", iam.PermSQLDatabasesCreate),
		httpapi.Get(databasesPath, "List the databases of an instance, the built-in ones included", iam.PermSQLDatabasesList),
		httpapi.Get(databasesPath+"/{database}", "Get a database", iam.PermSQLDatabasesGet),
		httpapi.Patch(databasesPath+"/{database}", "Patch a database; its charset and collation cannot change; returns an operation",
			iam.PermSQLDatabasesUpdate),
		httpapi.Put(databasesPath+"/{database}", "Update a database; its charset and collation cannot change; returns an operation",
			iam.PermSQLDatabasesUpdate),
		httpapi.Delete(databasesPath+"/{database}", "Delete a database; returns an operation", iam.PermSQLDatabasesDelete),
		httpapi.Post(usersPath, "Create a user with an optional password; returns an operation", iam.PermSQLUsersCreate),
		httpapi.Get(usersPath, "List the users of an instance, without passwords", iam.PermSQLUsersList),
		httpapi.Get(usersPath+"/{name}", "Get a user, without its password", iam.PermSQLUsersList),
		httpapi.Put(usersPath, "Update the password of the user named by the name query parameter; returns an operation",
			iam.PermSQLUsersUpdate),
		httpapi.Delete(usersPath, "Delete the user named by the name query parameter; returns an operation", iam.PermSQLUsersDelete),
		httpapi.Get("/v1beta4/projects/{project}/operations", "List the operations of the instance named by the instance query parameter",
			iam.PermSQLInstancesList),
		httpapi.Get("/v1beta4/projects/{project}/operations/{operation}", "Get an operation", iam.PermSQLInstancesGet),
		httpapi.Get("/v1beta4/projects/{project}/tiers", "List the machine tiers instances can take", iam.PermSQLInstancesList),
		httpapi.Get("/v1beta4/flags", "List the database flags callers may set, of one database version with databaseVersion"),
	}
}
