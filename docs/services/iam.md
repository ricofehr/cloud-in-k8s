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

### Workforce pools and providers

| Method | Path (after `/iam`) | Permission |
|---|---|---|
| `locations.workforcePools.create` | `POST /v1/locations/global/workforcePools?workforcePoolId={pool}` | `iam.workforcePools.create` |
| `locations.workforcePools.get` | `GET /v1/locations/global/workforcePools/{pool}` | `iam.workforcePools.get` |
| `locations.workforcePools.list` | `GET /v1/locations/global/workforcePools?parent=organizations/{id}` | `iam.workforcePools.list` |
| `locations.workforcePools.patch` | `PATCH /v1/locations/global/workforcePools/{pool}?updateMask=…` | `iam.workforcePools.update` |
| `locations.workforcePools.delete` | `DELETE /v1/locations/global/workforcePools/{pool}` | `iam.workforcePools.delete` |
| `locations.workforcePools.operations.get` | `GET …/workforcePools/{pool}/operations/{operation}` | `iam.workforcePools.get` |
| `locations.workforcePools.providers.create` | `POST …/workforcePools/{pool}/providers?workforcePoolProviderId={provider}` | `iam.workforcePoolProviders.create` |
| `locations.workforcePools.providers.get` | `GET …/workforcePools/{pool}/providers/{provider}` | `iam.workforcePoolProviders.get` |
| `locations.workforcePools.providers.list` | `GET …/workforcePools/{pool}/providers` | `iam.workforcePoolProviders.list` |
| `locations.workforcePools.providers.patch` | `PATCH …/workforcePools/{pool}/providers/{provider}?updateMask=…` | `iam.workforcePoolProviders.update` |
| `locations.workforcePools.providers.delete` | `DELETE …/workforcePools/{pool}/providers/{provider}` | `iam.workforcePoolProviders.delete` |
| `locations.workforcePools.providers.operations.get` | `GET …/providers/{provider}/operations/{operation}` | `iam.workforcePoolProviders.get` |

Workforce pools belong to the organization: these methods are authorized by the **organization
policy only**. A role bound on a folder or a project, `roles/owner` included, gives no right on
them.

These are the commands the end-to-end suite runs, as the platform administrator, against an
installation whose organization id is `0`:

```sh
gcloud iam workforce-pools create partners --location=global --organization=0 \
  --display-name="Partners" --session-duration=3600s
gcloud iam workforce-pools describe partners --location=global
gcloud iam workforce-pools list --location=global --organization=0
gcloud iam workforce-pools update partners --location=global --description="Partners of the suite"
gcloud iam workforce-pools providers create-oidc corp-idp --workforce-pool=partners --location=global \
  --issuer-uri=https://idp.example.com/realms/cloud --client-id=cloud-portal \
  --attribute-mapping=google.subject=assertion.sub,google.groups=assertion.groups \
  --jwk-json-path=jwks.json \
  --web-sso-response-type=id-token --web-sso-assertion-claims-behavior=only-id-token-claims
gcloud iam workforce-pools providers describe corp-idp --workforce-pool=partners --location=global
gcloud iam workforce-pools providers list --workforce-pool=partners --location=global
gcloud iam workforce-pools providers update-oidc corp-idp --workforce-pool=partners --location=global --disabled
gcloud iam workforce-pools providers delete corp-idp --workforce-pool=partners --location=global
gcloud iam workforce-pools delete partners --location=global
```

`jwks.json` holds the provider's signing keys inline, as a JSON Web Key Set. It may be left out
when the issuer is listed in `federation.allowedIssuers`, in which case the gateway fetches the keys the
issuer publishes; see [authentication](../authentication.md#where-the-signing-keys-come-from).
`gcloud` requires the two `--web-sso-*` flags; the platform stores them as written.

A pool declared in the chart values, and every provider of it, reads like any other and answers
`400 FAILED_PRECONDITION` to an update, a delete, or a provider added to it.

A delete removes the pool or the provider it read, by its UID: if another one took its id in
between (the installation replacing a pool created through the API by the declared one, for
instance), the delete answers `409 ABORTED` and removes nothing; read it again and retry.

Project IAM policies (`getIamPolicy`, `setIamPolicy`, `testIamPermissions`) belong to the
[Resource Manager API](resource-manager.md), as at Google.

## Predefined roles

Roles are compiled into the platform; this table is checked against the code by a test.

| Role | Title | Permissions |
|---|---|---|
| `roles/cloudsql.admin` | Cloud SQL Admin | `cloudsql.instances.create`, `cloudsql.instances.get`, `cloudsql.instances.list`, `cloudsql.instances.update`, `cloudsql.instances.delete`, `cloudsql.instances.restart`, `cloudsql.instances.clone`, `cloudsql.instances.restoreBackup`, `cloudsql.instances.connect`, `cloudsql.databases.create`, `cloudsql.databases.get`, `cloudsql.databases.list`, `cloudsql.databases.update`, `cloudsql.databases.delete`, `cloudsql.users.create`, `cloudsql.users.list`, `cloudsql.users.update`, `cloudsql.users.delete`, `cloudsql.backupRuns.create`, `cloudsql.backupRuns.get`, `cloudsql.backupRuns.list`, `cloudsql.backupRuns.delete` |
| `roles/cloudsql.client` | Cloud SQL Client | `cloudsql.instances.get`, `cloudsql.instances.connect` |
| `roles/cloudsql.editor` | Cloud SQL Editor | `cloudsql.instances.create`, `cloudsql.instances.get`, `cloudsql.instances.list`, `cloudsql.instances.update`, `cloudsql.instances.restart`, `cloudsql.instances.clone`, `cloudsql.instances.restoreBackup`, `cloudsql.instances.connect`, `cloudsql.databases.create`, `cloudsql.databases.get`, `cloudsql.databases.list`, `cloudsql.databases.update`, `cloudsql.databases.delete`, `cloudsql.backupRuns.create`, `cloudsql.backupRuns.get`, `cloudsql.backupRuns.list`, `cloudsql.backupRuns.delete` |
| `roles/cloudsql.viewer` | Cloud SQL Viewer | `cloudsql.instances.get`, `cloudsql.instances.list`, `cloudsql.databases.get`, `cloudsql.databases.list`, `cloudsql.backupRuns.get`, `cloudsql.backupRuns.list` |
| `roles/compute.instanceAdmin.v1` | Compute Instance Admin (v1) | `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.images.get`, `compute.images.list`, `compute.machineTypes.get`, `compute.machineTypes.list`, `compute.diskTypes.get`, `compute.diskTypes.list`, `compute.disks.create`, `compute.disks.get`, `compute.disks.list`, `compute.disks.delete`, `compute.disks.resize`, `compute.disks.setLabels`, `compute.disks.use`, `compute.instances.create`, `compute.instances.get`, `compute.instances.list`, `compute.instances.delete`, `compute.instances.start`, `compute.instances.stop`, `compute.instances.reset`, `compute.instances.setMetadata`, `compute.instances.setLabels`, `compute.instances.setTags`, `compute.instances.getSerialPortOutput`, `compute.instances.attachDisk`, `compute.instances.detachDisk`, `compute.instances.addAccessConfig`, `compute.instances.deleteAccessConfig`, `compute.subnetworks.useExternalIp`, `compute.addresses.use`, `compute.addresses.get`, `compute.addresses.list`, `resourcemanager.projects.get`, `compute.projects.get`, `compute.images.useReadOnly`, `compute.subnetworks.use`, `compute.networks.get`, `compute.networks.list`, `compute.subnetworks.get`, `compute.subnetworks.list` |
| `roles/compute.networkAdmin` | Compute Network Admin | `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.networks.get`, `compute.networks.list`, `compute.subnetworks.get`, `compute.subnetworks.list`, `compute.firewalls.get`, `compute.firewalls.list`, `compute.routers.get`, `compute.routers.list`, `compute.addresses.get`, `compute.addresses.list`, `compute.globalAddresses.get`, `compute.globalAddresses.list`, `resourcemanager.projects.get`, `compute.networks.create`, `compute.networks.delete`, `compute.networks.updatePolicy`, `compute.subnetworks.create`, `compute.subnetworks.delete`, `compute.subnetworks.use`, `compute.routers.create`, `compute.routers.update`, `compute.routers.delete`, `compute.addresses.create`, `compute.addresses.delete`, `compute.addresses.setLabels`, `compute.addresses.use`, `compute.subnetworks.useExternalIp`, `compute.globalAddresses.create`, `compute.globalAddresses.delete`, `compute.globalAddresses.setLabels`, `compute.globalAddresses.use`, `compute.networks.addPeering`, `compute.networks.removePeering`, `compute.networks.updatePeering` |
| `roles/compute.networkUser` | Compute Network User | `compute.subnetworks.useExternalIp`, `compute.addresses.use`, `compute.addresses.get`, `compute.addresses.list`, `resourcemanager.projects.get`, `compute.subnetworks.use`, `compute.networks.get`, `compute.networks.list`, `compute.subnetworks.get`, `compute.subnetworks.list` |
| `roles/compute.networkViewer` | Compute Network Viewer | `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.networks.get`, `compute.networks.list`, `compute.subnetworks.get`, `compute.subnetworks.list`, `compute.firewalls.get`, `compute.firewalls.list`, `compute.routers.get`, `compute.routers.list`, `compute.addresses.get`, `compute.addresses.list`, `compute.globalAddresses.get`, `compute.globalAddresses.list`, `resourcemanager.projects.get` |
| `roles/compute.securityAdmin` | Compute Security Admin | `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `resourcemanager.projects.get`, `compute.networks.get`, `compute.networks.list`, `compute.networks.updatePolicy`, `compute.firewalls.create`, `compute.firewalls.get`, `compute.firewalls.list`, `compute.firewalls.update`, `compute.firewalls.delete` |
| `roles/compute.storageAdmin` | Compute Storage Admin | `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.images.get`, `compute.images.list`, `compute.machineTypes.get`, `compute.machineTypes.list`, `compute.diskTypes.get`, `compute.diskTypes.list`, `compute.disks.create`, `compute.disks.get`, `compute.disks.list`, `compute.disks.delete`, `compute.disks.resize`, `compute.disks.setLabels`, `compute.disks.use`, `resourcemanager.projects.get`, `compute.images.useReadOnly` |
| `roles/editor` | Editor | `resourcemanager.projects.get`, `resourcemanager.projects.list`, `resourcemanager.projects.update`, `resourcemanager.projects.getIamPolicy`, `resourcemanager.organizations.get`, `resourcemanager.organizations.getIamPolicy`, `resourcemanager.folders.get`, `resourcemanager.folders.list`, `resourcemanager.folders.update`, `resourcemanager.folders.getIamPolicy`, `iam.serviceAccounts.create`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccounts.update`, `iam.serviceAccounts.delete`, `iam.serviceAccounts.enable`, `iam.serviceAccounts.disable`, `iam.serviceAccounts.actAs`, `iam.serviceAccountKeys.create`, `iam.serviceAccountKeys.get`, `iam.serviceAccountKeys.list`, `iam.serviceAccountKeys.delete`, `iam.workforcePools.get`, `iam.workforcePools.list`, `iam.workforcePoolProviders.get`, `iam.workforcePoolProviders.list`, `compute.projects.get`, `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.networks.create`, `compute.networks.get`, `compute.networks.list`, `compute.networks.delete`, `compute.networks.updatePolicy`, `compute.subnetworks.create`, `compute.subnetworks.get`, `compute.subnetworks.list`, `compute.subnetworks.delete`, `compute.subnetworks.use`, `compute.subnetworks.useExternalIp`, `compute.addresses.create`, `compute.addresses.get`, `compute.addresses.list`, `compute.addresses.delete`, `compute.addresses.setLabels`, `compute.addresses.use`, `compute.networks.addPeering`, `compute.networks.removePeering`, `compute.networks.updatePeering`, `compute.globalAddresses.create`, `compute.globalAddresses.get`, `compute.globalAddresses.list`, `compute.globalAddresses.delete`, `compute.globalAddresses.setLabels`, `compute.globalAddresses.use`, `servicenetworking.services.addPeering`, `servicenetworking.services.get`, `servicenetworking.services.deleteConnection`, `compute.firewalls.create`, `compute.firewalls.get`, `compute.firewalls.list`, `compute.firewalls.update`, `compute.firewalls.delete`, `compute.routers.create`, `compute.routers.get`, `compute.routers.list`, `compute.routers.update`, `compute.routers.delete`, `compute.disks.create`, `compute.disks.get`, `compute.disks.list`, `compute.disks.delete`, `compute.disks.resize`, `compute.disks.setLabels`, `compute.disks.use`, `compute.images.get`, `compute.images.list`, `compute.images.useReadOnly`, `compute.machineTypes.get`, `compute.machineTypes.list`, `compute.diskTypes.get`, `compute.diskTypes.list`, `compute.instances.create`, `compute.instances.get`, `compute.instances.list`, `compute.instances.delete`, `compute.instances.start`, `compute.instances.stop`, `compute.instances.reset`, `compute.instances.setMetadata`, `compute.instances.setLabels`, `compute.instances.setTags`, `compute.instances.getSerialPortOutput`, `compute.instances.attachDisk`, `compute.instances.detachDisk`, `compute.instances.addAccessConfig`, `compute.instances.deleteAccessConfig`, `cloudsql.instances.create`, `cloudsql.instances.get`, `cloudsql.instances.list`, `cloudsql.instances.update`, `cloudsql.instances.delete`, `cloudsql.instances.restart`, `cloudsql.instances.clone`, `cloudsql.instances.restoreBackup`, `cloudsql.instances.connect`, `cloudsql.databases.create`, `cloudsql.databases.get`, `cloudsql.databases.list`, `cloudsql.databases.update`, `cloudsql.databases.delete`, `cloudsql.users.create`, `cloudsql.users.list`, `cloudsql.users.update`, `cloudsql.users.delete`, `cloudsql.backupRuns.create`, `cloudsql.backupRuns.get`, `cloudsql.backupRuns.list`, `cloudsql.backupRuns.delete` |
| `roles/iam.serviceAccountAdmin` | Service Account Admin | `resourcemanager.projects.get`, `iam.serviceAccounts.create`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccounts.update`, `iam.serviceAccounts.delete`, `iam.serviceAccounts.enable`, `iam.serviceAccounts.disable` |
| `roles/iam.serviceAccountKeyAdmin` | Service Account Key Admin | `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccountKeys.create`, `iam.serviceAccountKeys.get`, `iam.serviceAccountKeys.list`, `iam.serviceAccountKeys.delete` |
| `roles/iam.serviceAccountUser` | Service Account User | `iam.serviceAccounts.actAs`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list` |
| `roles/iam.workforcePoolAdmin` | IAM Workforce Pool Admin | `iam.workforcePools.get`, `iam.workforcePools.list`, `iam.workforcePoolProviders.get`, `iam.workforcePoolProviders.list`, `iam.workforcePools.create`, `iam.workforcePools.update`, `iam.workforcePools.delete`, `iam.workforcePoolProviders.create`, `iam.workforcePoolProviders.update`, `iam.workforcePoolProviders.delete` |
| `roles/iam.workforcePoolViewer` | IAM Workforce Pool Viewer | `iam.workforcePools.get`, `iam.workforcePools.list`, `iam.workforcePoolProviders.get`, `iam.workforcePoolProviders.list` |
| `roles/owner` | Owner | `resourcemanager.projects.get`, `resourcemanager.projects.list`, `resourcemanager.projects.update`, `resourcemanager.projects.delete`, `resourcemanager.projects.getIamPolicy`, `resourcemanager.projects.setIamPolicy`, `resourcemanager.projects.move`, `resourcemanager.organizations.get`, `resourcemanager.organizations.getIamPolicy`, `resourcemanager.organizations.setIamPolicy`, `resourcemanager.folders.create`, `resourcemanager.folders.get`, `resourcemanager.folders.list`, `resourcemanager.folders.update`, `resourcemanager.folders.move`, `resourcemanager.folders.delete`, `resourcemanager.folders.getIamPolicy`, `resourcemanager.folders.setIamPolicy`, `iam.serviceAccounts.create`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccounts.update`, `iam.serviceAccounts.delete`, `iam.serviceAccounts.enable`, `iam.serviceAccounts.disable`, `iam.serviceAccounts.actAs`, `iam.serviceAccountKeys.create`, `iam.serviceAccountKeys.get`, `iam.serviceAccountKeys.list`, `iam.serviceAccountKeys.delete`, `iam.workforcePools.create`, `iam.workforcePools.get`, `iam.workforcePools.list`, `iam.workforcePools.update`, `iam.workforcePools.delete`, `iam.workforcePoolProviders.create`, `iam.workforcePoolProviders.get`, `iam.workforcePoolProviders.list`, `iam.workforcePoolProviders.update`, `iam.workforcePoolProviders.delete`, `compute.projects.get`, `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.networks.create`, `compute.networks.get`, `compute.networks.list`, `compute.networks.delete`, `compute.networks.updatePolicy`, `compute.subnetworks.create`, `compute.subnetworks.get`, `compute.subnetworks.list`, `compute.subnetworks.delete`, `compute.subnetworks.use`, `compute.subnetworks.useExternalIp`, `compute.addresses.create`, `compute.addresses.get`, `compute.addresses.list`, `compute.addresses.delete`, `compute.addresses.setLabels`, `compute.addresses.use`, `compute.networks.addPeering`, `compute.networks.removePeering`, `compute.networks.updatePeering`, `compute.globalAddresses.create`, `compute.globalAddresses.get`, `compute.globalAddresses.list`, `compute.globalAddresses.delete`, `compute.globalAddresses.setLabels`, `compute.globalAddresses.use`, `servicenetworking.services.addPeering`, `servicenetworking.services.get`, `servicenetworking.services.deleteConnection`, `compute.firewalls.create`, `compute.firewalls.get`, `compute.firewalls.list`, `compute.firewalls.update`, `compute.firewalls.delete`, `compute.routers.create`, `compute.routers.get`, `compute.routers.list`, `compute.routers.update`, `compute.routers.delete`, `compute.disks.create`, `compute.disks.get`, `compute.disks.list`, `compute.disks.delete`, `compute.disks.resize`, `compute.disks.setLabels`, `compute.disks.use`, `compute.images.get`, `compute.images.list`, `compute.images.useReadOnly`, `compute.machineTypes.get`, `compute.machineTypes.list`, `compute.diskTypes.get`, `compute.diskTypes.list`, `compute.instances.create`, `compute.instances.get`, `compute.instances.list`, `compute.instances.delete`, `compute.instances.start`, `compute.instances.stop`, `compute.instances.reset`, `compute.instances.setMetadata`, `compute.instances.setLabels`, `compute.instances.setTags`, `compute.instances.getSerialPortOutput`, `compute.instances.attachDisk`, `compute.instances.detachDisk`, `compute.instances.addAccessConfig`, `compute.instances.deleteAccessConfig`, `cloudsql.instances.create`, `cloudsql.instances.get`, `cloudsql.instances.list`, `cloudsql.instances.update`, `cloudsql.instances.delete`, `cloudsql.instances.restart`, `cloudsql.instances.clone`, `cloudsql.instances.restoreBackup`, `cloudsql.instances.connect`, `cloudsql.databases.create`, `cloudsql.databases.get`, `cloudsql.databases.list`, `cloudsql.databases.update`, `cloudsql.databases.delete`, `cloudsql.users.create`, `cloudsql.users.list`, `cloudsql.users.update`, `cloudsql.users.delete`, `cloudsql.backupRuns.create`, `cloudsql.backupRuns.get`, `cloudsql.backupRuns.list`, `cloudsql.backupRuns.delete` |
| `roles/resourcemanager.folderAdmin` | Folder Admin | `resourcemanager.folders.create`, `resourcemanager.folders.get`, `resourcemanager.folders.list`, `resourcemanager.folders.update`, `resourcemanager.folders.move`, `resourcemanager.folders.delete`, `resourcemanager.folders.getIamPolicy`, `resourcemanager.folders.setIamPolicy`, `resourcemanager.projects.get`, `resourcemanager.projects.list`, `resourcemanager.projects.getIamPolicy`, `resourcemanager.projects.setIamPolicy`, `resourcemanager.projects.move`, `resourcemanager.organizations.get` |
| `roles/resourcemanager.folderCreator` | Folder Creator | `resourcemanager.folders.create`, `resourcemanager.folders.get`, `resourcemanager.folders.list` |
| `roles/resourcemanager.folderEditor` | Folder Editor | `resourcemanager.folders.get`, `resourcemanager.folders.list`, `resourcemanager.folders.update`, `resourcemanager.folders.getIamPolicy` |
| `roles/resourcemanager.folderMover` | Folder Mover | `resourcemanager.folders.move`, `resourcemanager.folders.get`, `resourcemanager.folders.list` |
| `roles/resourcemanager.folderViewer` | Folder Viewer | `resourcemanager.folders.get`, `resourcemanager.folders.list` |
| `roles/resourcemanager.organizationAdmin` | Organization Administrator | `resourcemanager.organizations.get`, `resourcemanager.organizations.getIamPolicy`, `resourcemanager.organizations.setIamPolicy`, `resourcemanager.folders.create`, `resourcemanager.folders.get`, `resourcemanager.folders.list`, `resourcemanager.folders.update`, `resourcemanager.folders.move`, `resourcemanager.folders.delete`, `resourcemanager.folders.getIamPolicy`, `resourcemanager.folders.setIamPolicy`, `resourcemanager.projects.get`, `resourcemanager.projects.list`, `resourcemanager.projects.getIamPolicy`, `resourcemanager.projects.setIamPolicy` |
| `roles/resourcemanager.organizationViewer` | Organization Viewer | `resourcemanager.organizations.get` |
| `roles/resourcemanager.projectCreator` | Project Creator | `resourcemanager.projects.create` |
| `roles/resourcemanager.projectIamAdmin` | Project IAM Admin | `resourcemanager.projects.get`, `resourcemanager.projects.getIamPolicy`, `resourcemanager.projects.setIamPolicy` |
| `roles/resourcemanager.projectMover` | Project Mover | `resourcemanager.projects.get`, `resourcemanager.projects.update`, `resourcemanager.projects.move`, `resourcemanager.folders.get`, `resourcemanager.folders.list` |
| `roles/servicenetworking.networksAdmin` | Service Networking Admin | `servicenetworking.services.addPeering`, `servicenetworking.services.get`, `servicenetworking.services.deleteConnection`, `resourcemanager.projects.get` |
| `roles/viewer` | Viewer | `resourcemanager.projects.get`, `resourcemanager.projects.list`, `resourcemanager.projects.getIamPolicy`, `resourcemanager.organizations.get`, `resourcemanager.organizations.getIamPolicy`, `resourcemanager.folders.get`, `resourcemanager.folders.list`, `resourcemanager.folders.getIamPolicy`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccountKeys.get`, `iam.serviceAccountKeys.list`, `iam.workforcePools.get`, `iam.workforcePools.list`, `iam.workforcePoolProviders.get`, `iam.workforcePoolProviders.list`, `compute.projects.get`, `compute.regions.get`, `compute.regions.list`, `compute.zones.get`, `compute.zones.list`, `compute.networks.get`, `compute.networks.list`, `compute.subnetworks.get`, `compute.subnetworks.list`, `compute.addresses.get`, `compute.addresses.list`, `compute.globalAddresses.get`, `compute.globalAddresses.list`, `servicenetworking.services.get`, `compute.firewalls.get`, `compute.firewalls.list`, `compute.routers.get`, `compute.routers.list`, `compute.disks.get`, `compute.disks.list`, `compute.images.get`, `compute.images.list`, `compute.machineTypes.get`, `compute.machineTypes.list`, `compute.diskTypes.get`, `compute.diskTypes.list`, `compute.instances.get`, `compute.instances.list`, `compute.instances.getSerialPortOutput`, `cloudsql.instances.get`, `cloudsql.instances.list`, `cloudsql.databases.get`, `cloudsql.databases.list`, `cloudsql.users.list`, `cloudsql.backupRuns.get`, `cloudsql.backupRuns.list` |

`roles/owner` does not include `resourcemanager.projects.create`: creating projects is granted
through `roles/resourcemanager.projectCreator`, bound on the organization or on a folder, where
the new project goes. The workforce pool permissions in `roles/owner`, `roles/editor` and
`roles/viewer` take effect only when the role is bound on the organization, since pools belong
to it. The folder roles (`folderAdmin`, `folderCreator`, `folderEditor`, `folderMover`,
`folderViewer`) and `projectMover` are meant to be bound on the organization or on a folder.

The Cloud SQL roles follow Google's: `roles/cloudsql.admin` holds every `cloudsql.*` permission,
`roles/cloudsql.editor` all but `cloudsql.instances.delete` and `cloudsql.users.*`,
`roles/cloudsql.viewer` the read permissions of instances, databases and backup runs, and
`roles/cloudsql.client` only `cloudsql.instances.get` and `cloudsql.instances.connect`.
`roles/owner` and `roles/editor` hold every Cloud SQL permission, as they do for Compute, and
`roles/viewer` the read ones.

## How authorization works

A call is allowed when a role bound to the caller contains the method's permission in the
policy of the resource or of any of its ancestors: for a project, the project's own policy, the
policy of every folder above it and the organization policy; for a folder, its own policy, those
of the folders above it and the organization policy. Moving a project or a folder changes what
it inherits on the next call. A call on workforce pools looks at the organization policy only.

The organization policy is the platform policy (`IAMPolicy` `platform` in the platform
namespace), served as `organizations/{id}:getIamPolicy`. A folder's policy is the `IAMPolicy`
`folder-<id>` in the same namespace, deleted with the folder.

These members match a caller:

| Member | Matches |
|---|---|
| `serviceAccount:<email>` | that service account |
| `principal://iam.googleapis.com/locations/global/workforcePools/<pool>/subject/<subject>` | the person of that pool with that subject |
| `principalSet://iam.googleapis.com/locations/global/workforcePools/<pool>/group/<group>` | the people of that pool whose mapped groups hold that group |
| `principalSet://iam.googleapis.com/locations/global/workforcePools/<pool>/attribute.<name>/<value>` | the people of that pool whose mapped attribute `<name>` is `<value>` |
| `principalSet://iam.googleapis.com/locations/global/workforcePools/<pool>/*` | every person of that pool |

`user:`, `group:`, `domain:`, `allUsers` and `allAuthenticatedUsers` are stored as written and
never match. A `principal://` or `principalSet://` member naming a pool that does not exist, or
written in any other form, answers `400 INVALID_ARGUMENT`.

A person's groups and attributes are those the provider's attribute mapping produced when they
exchanged their ID token: a person who leaves a group at the identity provider keeps the group's
bindings until their access token expires, and loses them at their next exchange.

The bootstrap binds the administrator roles on the organization to the administrator service
account and to the `federation.administrators` of the chart values; an installation gives its
first person organization-wide rights that way (see
[install](../install.md#workforce-identity-federation)). An upgrade takes the administrator
roles back from the members removed from that list and leaves every other binding of the
organization policy, those made through the API included, as it is.

## Differences from Google Cloud

- **Custom roles** (`projects.roles.*`, `organizations.roles.*`) answer `501 UNIMPLEMENTED`.
- **Bindings follow the account, not its email.** A policy remembers which account each
  `serviceAccount:` member was granted to. An account that is deleted and created again under
  the same email starts with no role anywhere, even where a policy still lists that email;
  remove the member and add it again to grant the new account. Binding an account that does
  not exist answers `400 INVALID_ARGUMENT`.
- **Federated bindings follow the pool, not its id**, in the same way: a pool deleted and
  created again under the same id holds none of the bindings of the deleted one, and none of
  its tokens. To bind the new pool, remove the member in one `setIamPolicy` and add it back in
  **another**: removing and adding it back in a single update keeps the member pinned to the
  deleted pool. A pool declared in the chart values under the id of a pool created through the
  API replaces that pool rather than adopting it, with the same effect.
- **A provider deleted and created again** under the same id does not revive the tokens
  obtained through the deleted one.
- **Workforce pools**:
  - **OIDC providers only**: a SAML provider (`saml`), an attribute condition
    (`attributeCondition`) or a client secret (`oidc.clientSecret`) answers
    `400 INVALID_ARGUMENT` naming the field. Browser sign-in, which needs the client secret, is
    not implemented yet.
  - **The attribute mapping selects claims**: each value is `assertion.<claim>`, one top-level
    claim, for `google.subject` (required), `google.groups`, `google.display_name` and
    `attribute.<name>`. CEL expressions, nested claims, `google.posix_username` and the other
    keys are refused when the provider is written, never ignored.
  - **Ids** follow Google's rules: a pool id is 6 to 63 lowercase letters, digits or hyphens,
    starts with a letter and does not end with a hyphen; a provider id is 4 to 32, starting and
    ending with a letter or a digit; neither starts with `gcp-`.
  - **Delete is immediate**: a pool and its providers are gone at once, there is no 30-day
    soft deletion, and `undelete` answers `501 UNIMPLEMENTED`.
  - **Operations are returned done**: create, update and delete store the change before they
    answer; the operation paths answer a done operation while the pool or provider exists.
  - **One organization**: the installation states one organization id (`organization.id`,
    `0` by default), and pools are created and listed with that parent only; any other answers
    `400 INVALID_ARGUMENT`.
  - **Issuers are allow-listed**: the gateway fetches signing keys only from the issuers of
    declared providers and of `federation.allowedIssuers`. A provider created through the API
    for an issuer not in `federation.allowedIssuers` must carry its keys inline
    (`oidc.jwksJson`), or creating it answers `400 INVALID_ARGUMENT`.
  - **`jwks_uri` is pinned to the issuer's host**: an issuer whose discovery document points
    its keys at another host, or redirects there, is answered as unreachable.
  - `showDeleted` is accepted and ignored; `accessRestrictions`, `detailedAuditLogging` and
    `webSsoConfig`, which `gcloud` sends, are accepted. SCIM tenants, extra attributes and
    workforce pool IAM policies are not served.
- **IAM conditions** are refused: a binding carrying a `condition` answers `400 INVALID_ARGUMENT`.
- **Policies on service accounts**, `undelete`, `signBlob`, `signJwt`, key `upload`, and
  disabling a single key answer `501 UNIMPLEMENTED`.
- **Keys**: RSA 2048 with the `TYPE_GOOGLE_CREDENTIALS_FILE` format only, at most ten per
  account. The key file's `token_uri` is this platform's token endpoint.
- **Deleting a service account is final**; there is no 30-day recovery.
- A role, account or key change takes effect on the next call, including for tokens already
  issued.
