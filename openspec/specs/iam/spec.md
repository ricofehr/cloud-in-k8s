# iam Specification

## Purpose
IAM manages the identities that call the platform and decides, through roles bound in project
policies, which calls each identity may make.

## Requirements

### Requirement: Service account lifecycle
The IAM API SHALL let callers create, get, list, patch (display name and description), disable,
enable and delete service accounts in a project, identified by the email
`<account-id>@<project-id>.iam.gserviceaccount.com` and a stable numeric `uniqueId`.

#### Scenario: Create a service account
- **WHEN** a permitted caller creates account id `builder` in project `demo-project`
- **THEN** the response is a service account with email
  `builder@demo-project.iam.gserviceaccount.com` and a `uniqueId`

#### Scenario: Duplicate account id
- **WHEN** a caller creates an account id that already exists in the project
- **THEN** the API answers HTTP 409 with status `ALREADY_EXISTS`

#### Scenario: Invalid account id
- **WHEN** the account id is not 6 to 30 lowercase letters, digits or hyphens starting with a letter
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

#### Scenario: Delete a service account
- **WHEN** a permitted caller deletes a service account
- **THEN** the account and all its keys are gone and a later get answers HTTP 404

### Requirement: Service account keys
The IAM API SHALL let callers create, get, list and delete keys of a service account. Creation
SHALL return, once, a Google-format JSON key file whose `token_uri` is the platform's token
endpoint; the platform SHALL NOT retain the private key.

#### Scenario: Create a key
- **WHEN** a permitted caller creates a key
- **THEN** the response carries `privateKeyData`, a base64 JSON key file with `type`
  `service_account`, the account's `client_email`, a `private_key_id` and the platform `token_uri`

#### Scenario: Private key is not retrievable later
- **WHEN** a caller gets or lists keys after creation
- **THEN** the responses contain no private key material

#### Scenario: Key limit
- **WHEN** a caller creates an eleventh key for one service account
- **THEN** the API answers HTTP 429 with status `RESOURCE_EXHAUSTED`

### Requirement: Predefined role catalogue
The IAM API SHALL expose a read-only catalogue of predefined roles through list and get, each
with its `name`, `title` and, when requested with the full view, its `includedPermissions`. The
catalogue SHALL include at least `roles/owner`, `roles/editor`, `roles/viewer`,
`roles/iam.serviceAccountAdmin`, `roles/iam.serviceAccountKeyAdmin`,
`roles/iam.serviceAccountUser`, `roles/resourcemanager.projectIamAdmin` and
`roles/resourcemanager.projectCreator`.

#### Scenario: Get a predefined role
- **WHEN** a caller gets `roles/viewer`
- **THEN** the response lists only read permissions

#### Scenario: Custom roles are not supported
- **WHEN** a caller tries to create a project-level custom role
- **THEN** the API answers HTTP 501 with status `UNIMPLEMENTED`

### Requirement: Project IAM policy
The platform SHALL let callers read and replace the IAM policy of a project as a list of bindings
of one role to members, guarded by an `etag` so that concurrent updates are not lost.

#### Scenario: Add a binding
- **WHEN** a permitted caller reads the policy, adds `serviceAccount:<email>` to `roles/viewer`
  and writes it back with the `etag` it read
- **THEN** the policy is stored and returned with a new `etag`

#### Scenario: Stale etag
- **WHEN** a caller writes a policy with an `etag` older than the stored one
- **THEN** the API answers HTTP 409 with status `ABORTED` and the stored policy is unchanged

#### Scenario: Unknown role or conditional binding
- **WHEN** a policy names a role outside the catalogue or a binding carries a `condition`
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

#### Scenario: Member naming an account that does not exist
- **WHEN** a policy adds a `serviceAccount:` member whose account does not exist
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

#### Scenario: Non service-account members
- **WHEN** a policy binds a `user:` or `group:` member
- **THEN** the policy is stored as written and that member never matches any caller

#### Scenario: Add a federated member
- **WHEN** a permitted caller adds
  `principalSet://iam.googleapis.com/locations/global/workforcePools/people/group/admins` to
  `roles/viewer`, and the pool `people` exists
- **THEN** the policy is stored and returned with that member

#### Scenario: Federated member of a pool that does not exist
- **WHEN** a policy adds a `principal://` or `principalSet://` member naming a pool that does not
  exist
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

#### Scenario: Malformed federated member
- **WHEN** a policy adds a `principal://` or `principalSet://` member that is not a workforce
  pool subject, group, attribute or whole-pool identifier
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

### Requirement: Permission enforcement
A caller SHALL be allowed to call a method on a project only when a role bound to it, in that
project's policy or in the policy of one of its ancestors (its folders and the organization),
includes the permission the method requires. Bindings of one project SHALL NOT grant anything in
another project, nor bindings of one folder anything outside that folder.

#### Scenario: Viewer cannot create
- **WHEN** a service account bound only to `roles/viewer` creates a service account
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`

#### Scenario: Cross-project isolation
- **WHEN** a service account that is owner of project A reads a service account of project B
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`

#### Scenario: Binding removal
- **WHEN** a binding is removed from the policy
- **THEN** calls relying on it are denied from then on, including with tokens already issued

#### Scenario: Sibling folders
- **WHEN** a service account that is owner of folder A reads a service account of a project in
  folder B, a sibling of A
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`

### Requirement: Bindings belong to one account, not to its name
A binding SHALL benefit only the service account it was granted to. An account deleted and
created again under the same email SHALL hold none of the bindings of the deleted one, in any
project or platform-wide, until it is bound anew, even if a policy naming that email is saved
again unchanged.

#### Scenario: Account created again under the same email
- **WHEN** a service account bound to `roles/viewer` is deleted, then created again with the same
  account id
- **THEN** calls by the new account that need that role are answered HTTP 403 with status
  `PERMISSION_DENIED`

#### Scenario: Project created again under the same id
- **WHEN** a project is deleted and a project with the same id is created, with service accounts
  of the same names
- **THEN** those accounts hold none of the bindings the earlier accounts had in other projects

### Requirement: Permission testing
The platform SHALL answer `testIamPermissions` on a project with the subset of the submitted
permissions that the caller holds there.

#### Scenario: Partial permissions
- **WHEN** a viewer tests `iam.serviceAccounts.get` and `iam.serviceAccounts.create`
- **THEN** the response contains only `iam.serviceAccounts.get`

### Requirement: Compute networking roles
The predefined role catalogue SHALL include `roles/compute.networkAdmin` (networks, subnetworks,
routers, addresses, global addresses and the removal of peerings, firewall rules read-only),
`roles/compute.securityAdmin` (firewall rules, networks read-only) and
`roles/compute.networkViewer` (read-only on all of them), and `roles/owner`, `roles/editor` and
`roles/viewer` SHALL include the Compute networking permissions matching their level.

#### Scenario: Network administrator cannot change firewall rules
- **WHEN** a service account bound only to `roles/compute.networkAdmin` creates a network, then
  a firewall rule in it
- **THEN** the network is created and the firewall rule is answered HTTP 403

#### Scenario: Security administrator manages firewall rules only
- **WHEN** a service account bound only to `roles/compute.securityAdmin` creates a firewall rule
  in an existing network, then a subnetwork
- **THEN** the firewall rule is created and the subnetwork is answered HTTP 403

#### Scenario: Network viewer reads only
- **WHEN** a service account bound only to `roles/compute.networkViewer` lists networks, then
  deletes one
- **THEN** the list succeeds and the deletion is answered HTTP 403

#### Scenario: Network administrator reserves addresses
- **WHEN** a service account bound only to `roles/compute.networkAdmin` inserts an address, and a
  service account bound only to `roles/compute.networkViewer` deletes it
- **THEN** the address is created and the deletion is answered HTTP 403

#### Scenario: Network administrator reserves a peering range
- **WHEN** a service account bound only to `roles/compute.networkAdmin` inserts a global address
  for VPC peering, then creates a Service Networking connection
- **THEN** the global address is created and the connection is answered HTTP 403

### Requirement: Compute storage role
The predefined role catalogue SHALL include `roles/compute.storageAdmin`, holding every
permission on disks and read-only access to images, disk types, machine types, zones and zonal
operations, and `roles/owner`, `roles/editor` and `roles/viewer` SHALL include the disk, image,
disk type and machine type permissions matching their level.

#### Scenario: Storage administrator manages disks only
- **WHEN** a service account bound only to `roles/compute.storageAdmin` inserts a disk, then a
  network
- **THEN** the disk is created and the network is answered HTTP 403

#### Scenario: Viewer reads disks
- **WHEN** a service account bound only to `roles/viewer` lists disks, machine types and disk
  types, then resizes a disk
- **THEN** the lists succeed and the resize is answered HTTP 403

### Requirement: Compute instance roles
The predefined role catalogue SHALL include `roles/compute.instanceAdmin.v1` (every permission on
instances and disks, use of subnetworks, and read access to images, machine types, disk types,
networks, subnetworks, zones, zonal operations and the project as Compute describes it) and `roles/compute.networkUser` (use of
subnetworks, and read access to networks and subnetworks), and `roles/owner`, `roles/editor` and
`roles/viewer` SHALL include the instance permissions matching their level.

#### Scenario: Instance administrator
- **WHEN** a service account bound only to `roles/compute.instanceAdmin.v1` inserts an instance
  with a new boot disk and the default access configuration on an existing subnetwork, then
  inserts a firewall rule
- **THEN** the instance is created and the firewall rule is answered HTTP 403

#### Scenario: Use of a subnetwork is a permission
- **WHEN** a service account that may create instances but holds neither
  `compute.subnetworks.use` nor a role containing it inserts an instance on a subnetwork
- **THEN** the API answers HTTP 403

#### Scenario: Viewer reads the console but cannot stop
- **WHEN** a service account bound only to `roles/viewer` lists instances, then stops one
- **THEN** the list succeeds and the stop is answered HTTP 403

### Requirement: Federated members match federated callers
A binding to a `principal://…/subject/<subject>` member SHALL benefit the federated caller with
that subject in that pool. A binding to a `principalSet://` member SHALL benefit every federated
caller of the pool for `/*`, those holding the group for `/group/<group>`, and those holding the
mapped attribute value for `/attribute.<name>/<value>`.

#### Scenario: Subject binding
- **WHEN** `principal://…/workforcePools/people/subject/alice` is bound to `roles/viewer` in a
  project and `alice` of pool `people` gets that project
- **THEN** the call succeeds, and the same call by `bob` of the same pool is answered HTTP 403

#### Scenario: Group binding
- **WHEN** `principalSet://…/workforcePools/people/group/admins` is bound to `roles/owner` and a
  caller of pool `people` whose mapped groups include `admins` creates a service account
- **THEN** the call succeeds

#### Scenario: Same subject in another pool
- **WHEN** a subject is bound in pool `people` and a caller with the same subject of pool
  `partners` makes the call
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`

#### Scenario: Group membership follows the token
- **WHEN** a person leaves a group at the identity provider
- **THEN** tokens obtained afterwards no longer benefit from bindings to that group

### Requirement: Federated bindings belong to one pool, not to its name
A binding to a federated member SHALL benefit only callers of the pool that existed when it was
granted. A pool deleted and created again under the same id SHALL hold none of the bindings of
the deleted one, until bound anew.

#### Scenario: Pool created again under the same id
- **WHEN** a group of pool `people` is bound to `roles/owner`, the pool is deleted and a pool
  `people` is created again with the same provider
- **THEN** calls by members of that group that need the role are answered HTTP 403 with status
  `PERMISSION_DENIED`

### Requirement: Workforce pool roles
The role catalogue SHALL hold `roles/iam.workforcePoolAdmin`, with every permission on workforce
pools and their providers, and `roles/iam.workforcePoolViewer`, with the read permissions only.
Workforce pool calls SHALL be authorized by the organization's IAM policy.

#### Scenario: Viewer cannot create a pool
- **WHEN** a caller bound on the organization only to `roles/iam.workforcePoolViewer` creates a
  pool
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`, and listing pools succeeds

#### Scenario: Project owner is not a pool administrator
- **WHEN** a caller that is owner of a project, and holds nothing on the organization, lists
  workforce pools
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`

#### Scenario: Folder owner is not a pool administrator
- **WHEN** a caller that is owner of a folder, and holds nothing on the organization, lists
  workforce pools
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`

### Requirement: Roles that use external addresses
`roles/compute.instanceAdmin.v1` and `roles/compute.networkUser` SHALL also hold
`compute.subnetworks.useExternalIp`, `compute.addresses.use` and read access to addresses, and
`roles/owner`, `roles/editor` and `roles/viewer` SHALL include the address permissions matching
their level.

#### Scenario: Instance administrator cannot reserve an address
- **WHEN** a service account bound only to `roles/compute.instanceAdmin.v1` creates an instance on
  an existing reserved address, then inserts an address
- **THEN** the instance is created and the insert is answered HTTP 403

### Requirement: Inherited permissions
A permission SHALL be granted on a folder or a project when a binding in its own policy or in
the policy of any of its ancestors grants it, and SHALL follow the resource when it moves:
from then on only the new ancestors' bindings apply. `testIamPermissions` SHALL answer with the
inherited permissions included.

#### Scenario: Organization binding reaches every project
- **WHEN** a service account is bound to `roles/viewer` on the organization
- **THEN** it can get every project and every folder of the installation

#### Scenario: Folder binding reaches nested projects
- **WHEN** a service account is bound to `roles/editor` on folder A, and a project sits in
  folder B inside folder A
- **THEN** that account can update the project, and `testIamPermissions` on the project lists
  `resourcemanager.projects.update`

#### Scenario: Moved project loses the old inheritance
- **WHEN** a project is moved from folder A to folder C and an account is bound only on folder A
- **THEN** calls by that account on the project are answered HTTP 403

### Requirement: Resource hierarchy roles
The role catalogue SHALL hold `roles/resourcemanager.organizationAdmin` (every permission on the
organization and folders, and the organization policy), `organizationViewer`, `folderAdmin`,
`folderCreator`, `folderEditor`, `folderViewer`, `folderMover` and `projectMover`, and
`roles/owner`, `roles/editor` and `roles/viewer` SHALL include the folder and organization
permissions matching their level.

#### Scenario: Folder creator
- **WHEN** a caller bound to `roles/resourcemanager.folderCreator` on a folder creates a folder
  under it, then renames the new folder
- **THEN** the creation succeeds and the rename is answered HTTP 403

#### Scenario: Viewer reads the hierarchy
- **WHEN** a caller bound to `roles/viewer` on the organization lists folders and gets the
  organization policy
- **THEN** both succeed, and setting the organization policy is answered HTTP 403

### Requirement: Service Networking permissions and role
Creating and patching a connection SHALL require `servicenetworking.services.addPeering` and
`compute.globalAddresses.use`, listing connections `servicenetworking.services.get`, and deleting
one `servicenetworking.services.deleteConnection`, on the project of the network. The catalogue
SHALL include `roles/servicenetworking.networksAdmin` with the three Service Networking
permissions; `roles/owner` and `roles/editor` SHALL include them, `roles/viewer` the `get`.

#### Scenario: Connection by a Service Networking administrator
- **WHEN** a service account bound to `roles/servicenetworking.networksAdmin` and
  `roles/compute.networkAdmin` creates a connection on an existing global address
- **THEN** the connection is created

#### Scenario: Viewer cannot connect
- **WHEN** a service account bound only to `roles/viewer` lists connections, then creates one
- **THEN** the list succeeds and the creation is answered HTTP 403

### Requirement: Cloud SQL roles
The predefined role catalogue SHALL include `roles/cloudsql.admin` (every `cloudsql.*`
permission), `roles/cloudsql.editor` (all but deleting instances and managing users),
`roles/cloudsql.viewer` (read only) and `roles/cloudsql.client` (`cloudsql.instances.get` and
`cloudsql.instances.connect`). `roles/owner`, `roles/editor` and `roles/viewer` SHALL include
the Cloud SQL permissions matching their level.

#### Scenario: Viewer cannot change an instance
- **WHEN** a service account bound only to `roles/cloudsql.viewer` lists instances, then patches one
- **THEN** the list succeeds and the patch is answered HTTP 403

#### Scenario: Editor cannot delete
- **WHEN** a service account bound only to `roles/cloudsql.editor` creates a database, then
  deletes the instance
- **THEN** the database is created and the deletion is answered HTTP 403
