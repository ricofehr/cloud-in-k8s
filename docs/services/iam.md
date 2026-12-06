# IAM

The gateway serves a subset of the Google **IAM v1** REST API under `/iam/`, so a client
configured with the endpoint override `https://<host>/iam/` works unchanged.

## Supported methods

| Method | Path (after `/iam`) | Permission |
|---|---|---|
| `projects.serviceAccounts.create` | `POST /v1/projects/{project}/serviceAccounts` | `iam.serviceAccounts.create` |
| `projects.serviceAccounts.get` | `GET /v1/projects/{project}/serviceAccounts/{account}` | `iam.serviceAccounts.get` |
| `projects.serviceAccounts.list` | `GET /v1/projects/{project}/serviceAccounts` | `iam.serviceAccounts.list` |
| `projects.serviceAccounts.patch` | `PATCH /v1/projects/{project}/serviceAccounts/{account}` | `iam.serviceAccounts.update` |
| `projects.serviceAccounts.update` | `PUT /v1/projects/{project}/serviceAccounts/{account}` | `iam.serviceAccounts.update` |
| `projects.serviceAccounts.delete` | `DELETE /v1/projects/{project}/serviceAccounts/{account}` | `iam.serviceAccounts.delete` |
| `projects.serviceAccounts.enable` | `POST …/serviceAccounts/{account}:enable` | `iam.serviceAccounts.enable` |
| `projects.serviceAccounts.disable` | `POST …/serviceAccounts/{account}:disable` | `iam.serviceAccounts.disable` |
| `projects.serviceAccounts.keys.create` | `POST …/serviceAccounts/{account}/keys` | `iam.serviceAccountKeys.create` |
| `projects.serviceAccounts.keys.get` | `GET …/serviceAccounts/{account}/keys/{key}` | `iam.serviceAccountKeys.get` |
| `projects.serviceAccounts.keys.list` | `GET …/serviceAccounts/{account}/keys` | `iam.serviceAccountKeys.list` |
| `projects.serviceAccounts.keys.delete` | `DELETE …/serviceAccounts/{account}/keys/{key}` | `iam.serviceAccountKeys.delete` |
| `roles.list` | `GET /v1/roles` | any authenticated caller |
| `roles.get` | `GET /v1/roles/{role}` | any authenticated caller |

`{account}` is the service account email or its numeric unique id. `{project}` may be `-` when
the account is addressed by email, as Google clients do.

Project IAM policies (`getIamPolicy`, `setIamPolicy`, `testIamPermissions`) belong to the
[Resource Manager API](resource-manager.md), as at Google.

## Predefined roles

Roles are compiled into the platform; this table is checked against the code by a test.

| Role | Title | Permissions |
|---|---|---|
| `roles/compute.instanceAdmin.v1` | Compute Instance Admin (v1) | `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.images.get`, `compute.images.list`, `compute.machineTypes.get`, `compute.machineTypes.list`, `compute.diskTypes.get`, `compute.diskTypes.list`, `compute.disks.create`, `compute.disks.get`, `compute.disks.list`, `compute.disks.delete`, `compute.disks.resize`, `compute.disks.setLabels`, `compute.disks.use`, `compute.instances.create`, `compute.instances.get`, `compute.instances.list`, `compute.instances.delete`, `compute.instances.start`, `compute.instances.stop`, `compute.instances.reset`, `compute.instances.setMetadata`, `compute.instances.setLabels`, `compute.instances.setTags`, `compute.instances.getSerialPortOutput`, `compute.instances.attachDisk`, `compute.instances.detachDisk`, `resourcemanager.projects.get`, `compute.projects.get`, `compute.images.useReadOnly`, `compute.subnetworks.use`, `compute.networks.get`, `compute.networks.list`, `compute.subnetworks.get`, `compute.subnetworks.list` |
| `roles/compute.networkAdmin` | Compute Network Admin | `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.networks.get`, `compute.networks.list`, `compute.subnetworks.get`, `compute.subnetworks.list`, `compute.firewalls.get`, `compute.firewalls.list`, `compute.routers.get`, `compute.routers.list`, `resourcemanager.projects.get`, `compute.networks.create`, `compute.networks.delete`, `compute.networks.updatePolicy`, `compute.subnetworks.create`, `compute.subnetworks.delete`, `compute.subnetworks.use`, `compute.routers.create`, `compute.routers.update`, `compute.routers.delete` |
| `roles/compute.networkUser` | Compute Network User | `resourcemanager.projects.get`, `compute.subnetworks.use`, `compute.networks.get`, `compute.networks.list`, `compute.subnetworks.get`, `compute.subnetworks.list` |
| `roles/compute.networkViewer` | Compute Network Viewer | `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.networks.get`, `compute.networks.list`, `compute.subnetworks.get`, `compute.subnetworks.list`, `compute.firewalls.get`, `compute.firewalls.list`, `compute.routers.get`, `compute.routers.list`, `resourcemanager.projects.get` |
| `roles/compute.securityAdmin` | Compute Security Admin | `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `resourcemanager.projects.get`, `compute.networks.get`, `compute.networks.list`, `compute.networks.updatePolicy`, `compute.firewalls.create`, `compute.firewalls.get`, `compute.firewalls.list`, `compute.firewalls.update`, `compute.firewalls.delete` |
| `roles/compute.storageAdmin` | Compute Storage Admin | `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.images.get`, `compute.images.list`, `compute.machineTypes.get`, `compute.machineTypes.list`, `compute.diskTypes.get`, `compute.diskTypes.list`, `compute.disks.create`, `compute.disks.get`, `compute.disks.list`, `compute.disks.delete`, `compute.disks.resize`, `compute.disks.setLabels`, `compute.disks.use`, `resourcemanager.projects.get`, `compute.images.useReadOnly` |
| `roles/editor` | Editor | `resourcemanager.projects.get`, `resourcemanager.projects.list`, `resourcemanager.projects.update`, `resourcemanager.projects.getIamPolicy`, `iam.serviceAccounts.create`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccounts.update`, `iam.serviceAccounts.delete`, `iam.serviceAccounts.enable`, `iam.serviceAccounts.disable`, `iam.serviceAccounts.actAs`, `iam.serviceAccountKeys.create`, `iam.serviceAccountKeys.get`, `iam.serviceAccountKeys.list`, `iam.serviceAccountKeys.delete`, `compute.projects.get`, `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.networks.create`, `compute.networks.get`, `compute.networks.list`, `compute.networks.delete`, `compute.networks.updatePolicy`, `compute.subnetworks.create`, `compute.subnetworks.get`, `compute.subnetworks.list`, `compute.subnetworks.delete`, `compute.subnetworks.use`, `compute.firewalls.create`, `compute.firewalls.get`, `compute.firewalls.list`, `compute.firewalls.update`, `compute.firewalls.delete`, `compute.routers.create`, `compute.routers.get`, `compute.routers.list`, `compute.routers.update`, `compute.routers.delete`, `compute.disks.create`, `compute.disks.get`, `compute.disks.list`, `compute.disks.delete`, `compute.disks.resize`, `compute.disks.setLabels`, `compute.disks.use`, `compute.images.get`, `compute.images.list`, `compute.images.useReadOnly`, `compute.machineTypes.get`, `compute.machineTypes.list`, `compute.diskTypes.get`, `compute.diskTypes.list`, `compute.instances.create`, `compute.instances.get`, `compute.instances.list`, `compute.instances.delete`, `compute.instances.start`, `compute.instances.stop`, `compute.instances.reset`, `compute.instances.setMetadata`, `compute.instances.setLabels`, `compute.instances.setTags`, `compute.instances.getSerialPortOutput`, `compute.instances.attachDisk`, `compute.instances.detachDisk` |
| `roles/iam.serviceAccountAdmin` | Service Account Admin | `resourcemanager.projects.get`, `iam.serviceAccounts.create`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccounts.update`, `iam.serviceAccounts.delete`, `iam.serviceAccounts.enable`, `iam.serviceAccounts.disable` |
| `roles/iam.serviceAccountKeyAdmin` | Service Account Key Admin | `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccountKeys.create`, `iam.serviceAccountKeys.get`, `iam.serviceAccountKeys.list`, `iam.serviceAccountKeys.delete` |
| `roles/iam.serviceAccountUser` | Service Account User | `iam.serviceAccounts.actAs`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list` |
| `roles/owner` | Owner | `resourcemanager.projects.get`, `resourcemanager.projects.list`, `resourcemanager.projects.update`, `resourcemanager.projects.delete`, `resourcemanager.projects.getIamPolicy`, `resourcemanager.projects.setIamPolicy`, `iam.serviceAccounts.create`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccounts.update`, `iam.serviceAccounts.delete`, `iam.serviceAccounts.enable`, `iam.serviceAccounts.disable`, `iam.serviceAccounts.actAs`, `iam.serviceAccountKeys.create`, `iam.serviceAccountKeys.get`, `iam.serviceAccountKeys.list`, `iam.serviceAccountKeys.delete`, `compute.projects.get`, `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.networks.create`, `compute.networks.get`, `compute.networks.list`, `compute.networks.delete`, `compute.networks.updatePolicy`, `compute.subnetworks.create`, `compute.subnetworks.get`, `compute.subnetworks.list`, `compute.subnetworks.delete`, `compute.subnetworks.use`, `compute.firewalls.create`, `compute.firewalls.get`, `compute.firewalls.list`, `compute.firewalls.update`, `compute.firewalls.delete`, `compute.routers.create`, `compute.routers.get`, `compute.routers.list`, `compute.routers.update`, `compute.routers.delete`, `compute.disks.create`, `compute.disks.get`, `compute.disks.list`, `compute.disks.delete`, `compute.disks.resize`, `compute.disks.setLabels`, `compute.disks.use`, `compute.images.get`, `compute.images.list`, `compute.images.useReadOnly`, `compute.machineTypes.get`, `compute.machineTypes.list`, `compute.diskTypes.get`, `compute.diskTypes.list`, `compute.instances.create`, `compute.instances.get`, `compute.instances.list`, `compute.instances.delete`, `compute.instances.start`, `compute.instances.stop`, `compute.instances.reset`, `compute.instances.setMetadata`, `compute.instances.setLabels`, `compute.instances.setTags`, `compute.instances.getSerialPortOutput`, `compute.instances.attachDisk`, `compute.instances.detachDisk` |
| `roles/resourcemanager.projectCreator` | Project Creator | `resourcemanager.projects.create` |
| `roles/resourcemanager.projectIamAdmin` | Project IAM Admin | `resourcemanager.projects.get`, `resourcemanager.projects.getIamPolicy`, `resourcemanager.projects.setIamPolicy` |
| `roles/viewer` | Viewer | `resourcemanager.projects.get`, `resourcemanager.projects.list`, `resourcemanager.projects.getIamPolicy`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccountKeys.get`, `iam.serviceAccountKeys.list`, `compute.projects.get`, `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.networks.get`, `compute.networks.list`, `compute.subnetworks.get`, `compute.subnetworks.list`, `compute.firewalls.get`, `compute.firewalls.list`, `compute.routers.get`, `compute.routers.list`, `compute.disks.get`, `compute.disks.list`, `compute.images.get`, `compute.images.list`, `compute.machineTypes.get`, `compute.machineTypes.list`, `compute.diskTypes.get`, `compute.diskTypes.list`, `compute.instances.get`, `compute.instances.list`, `compute.instances.getSerialPortOutput` |

`roles/owner` does not include `resourcemanager.projects.create`: creating projects is granted
platform-wide through `roles/resourcemanager.projectCreator`, which only the platform
administrator policy can bind.

## How authorization works

A call on a project is allowed when a role bound to the caller, in that project's policy or in
the platform administrator policy, contains the method's permission. Only `serviceAccount:`
members can match a caller; `user:`, `group:`, `domain:`, `allUsers` and
`allAuthenticatedUsers` are stored as written and never match.

## Differences from Google Cloud

- **Custom roles** (`projects.roles.*`, `organizations.roles.*`) answer `501 UNIMPLEMENTED`.
- **Bindings follow the account, not its email.** A policy remembers which account each
  `serviceAccount:` member was granted to. An account that is deleted and created again under
  the same email starts with no role anywhere, even where a policy still lists that email;
  remove the member and add it again to grant the new account. Binding an account that does
  not exist answers `400 INVALID_ARGUMENT`.
- **IAM conditions** are refused: a binding carrying a `condition` answers `400 INVALID_ARGUMENT`.
- **Policies on service accounts**, `undelete`, `signBlob`, `signJwt`, key `upload`, and
  disabling a single key answer `501 UNIMPLEMENTED`.
- **Keys**: RSA 2048 with the `TYPE_GOOGLE_CREDENTIALS_FILE` format only, at most ten per
  account. The key file's `token_uri` is this platform's token endpoint.
- **Deleting a service account is final**; there is no 30-day recovery.
- A role, account or key change takes effect on the next call, including for tokens already
  issued.
