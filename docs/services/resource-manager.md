# Resource Manager

The gateway serves a subset of the Google **Cloud Resource Manager** REST API under
`/cloudresourcemanager/`, in three versions:

- **v1**: projects, the organization and project ancestry. `gcloud projects …`,
  `gcloud organizations …` and the Terraform provider's project and organization IAM resources
  call it.
- **v2**: folders, as `gcloud resource-manager folders …` calls them.
- **v3**: folders, as the Terraform `google_folder` and `google_folder_iam_*` resources call
  them. Point the provider's `resource_manager_v3_custom_endpoint` at
  `<gateway>/cloudresourcemanager/v3/`.

The installation has **one organization**, whose id and display name come from the chart values
`organization.id` and `organization.displayName`. Folders nest up to ten levels below it, and
projects sit under the organization or under a folder. A project maps to a dedicated Kubernetes
namespace, `cloud-<projectId>`, labelled `cloudk8s.dev/project-id`; a folder is a cluster-scoped
`Folder` custom resource.

## Inheritance

A role bound on the organization holds on every folder and project; a role bound on a folder
holds on the folders and projects below it. A caller's rights on a resource are the union of
the bindings of the resource's project, of every folder above it and of the organization. Moving
a project or a folder changes what it inherits at once. The organization policy is the platform
policy that the bootstrap writes; see [IAM](iam.md) for the roles.

## Supported methods

**Projects and the organization (v1)**

| Method | Path (after `/cloudresourcemanager`) | Permission |
|---|---|---|
| `projects.create` | `POST /v1/projects` | `resourcemanager.projects.create` on the parent (default: the organization) |
| `projects.get` | `GET /v1/projects/{project}` | `resourcemanager.projects.get` |
| `projects.list` | `GET /v1/projects` | lists the projects the caller may get |
| `projects.update` | `PUT /v1/projects/{project}` | `resourcemanager.projects.update`; to change `parent`, `resourcemanager.projects.move` and `resourcemanager.projects.create` on the destination |
| `projects.delete` | `DELETE /v1/projects/{project}` | `resourcemanager.projects.delete` |
| `projects.getAncestry` | `POST /v1/projects/{project}:getAncestry` | `resourcemanager.projects.get` |
| `projects.getIamPolicy` | `POST /v1/projects/{project}:getIamPolicy` | `resourcemanager.projects.getIamPolicy` |
| `projects.setIamPolicy` | `POST /v1/projects/{project}:setIamPolicy` | `resourcemanager.projects.setIamPolicy` |
| `projects.testIamPermissions` | `POST /v1/projects/{project}:testIamPermissions` | none |
| `operations.get` | `GET /v1/operations/{operation}` | read access to the operation's project, or to the folder of a folder operation |
| `organizations.get` | `GET /v1/organizations/{organization}` | `resourcemanager.organizations.get` |
| `organizations.search` | `POST /v1/organizations:search` | lists the organization when the caller may get it |
| `organizations.getIamPolicy` | `POST /v1/organizations/{organization}:getIamPolicy` | `resourcemanager.organizations.getIamPolicy` |
| `organizations.setIamPolicy` | `POST /v1/organizations/{organization}:setIamPolicy` | `resourcemanager.organizations.setIamPolicy` |
| `organizations.testIamPermissions` | `POST /v1/organizations/{organization}:testIamPermissions` | none |

**Folders (v2 and v3)**

| Method | Path (after `/cloudresourcemanager`) | Permission |
|---|---|---|
| `folders.create` | `POST /v2/folders?parent=…`, `POST /v3/folders` | `resourcemanager.folders.create` on the parent |
| `folders.list` | `GET /v2/folders?parent=…`, `GET /v3/folders?parent=…` | `resourcemanager.folders.list` on the parent; lists the folders the caller may get |
| `folders.search` | `POST /v2/folders:search`, `GET /v3/folders:search` | lists the folders the caller may get |
| `folders.get` | `GET /v{2,3}/folders/{folder}` | `resourcemanager.folders.get` |
| `folders.patch` | `PATCH /v{2,3}/folders/{folder}` | `resourcemanager.folders.update` |
| `folders.move` | `POST /v{2,3}/folders/{folder}:move` | `resourcemanager.folders.move`, and `resourcemanager.folders.create` on the destination |
| `folders.delete` | `DELETE /v{2,3}/folders/{folder}` | `resourcemanager.folders.delete` |
| `folders.getIamPolicy` | `POST /v{2,3}/folders/{folder}:getIamPolicy` | `resourcemanager.folders.getIamPolicy` |
| `folders.setIamPolicy` | `POST /v{2,3}/folders/{folder}:setIamPolicy` | `resourcemanager.folders.setIamPolicy` |
| `folders.testIamPermissions` | `POST /v{2,3}/folders/{folder}:testIamPermissions` | none |
| `effectiveTags.list` | `GET /v3/effectiveTags?parent=//cloudresourcemanager.googleapis.com/…` | read access to the parent; the list is always empty |

`{project}` is the project id or, for `projects.get`, the project number. `{folder}` is the
folder's 12-digit id.

`projects.create` returns a long-running operation; poll `operations.get` until `done`. The
caller that created a project becomes its owner: a service account as
`serviceAccount:<email>`, a federated person as
`principal://iam.googleapis.com/locations/global/workforcePools/<pool>/subject/<subject>`.
The creator may poll the operation before the project is active. Give it a folder as parent
with `gcloud projects create --folder=<id>`, move it with `gcloud beta projects move` (the command is not in the GA track).

Folder changes are written before the API answers: they return operations that are already
`done`, with the folder in `response`; v1 `operations.get` answers them too, as the Terraform
provider reads a new folder's id there.

`projects.list` accepts the documented `filter` terms `id`, `name`, `lifecycleState`,
`labels.<key>`, `parent.type` and `parent.id`, with `:` or `=`, `*` as a wildcard value, joined
by spaces or `AND`. `folders.search` accepts `displayName`, `parent` and `state` (v2:
`lifecycleState`), with `=` or `:`, joined by spaces or `AND`; any other term answers
`400 INVALID_ARGUMENT`.

## Differences from Google Cloud

- **One organization.** It exists from the installation on; it cannot be created or deleted,
  and another organization id answers `403 PERMISSION_DENIED`. Its directory customer id is empty.
- **Deletion is immediate and final.** There is no 30-day recovery period and `undelete`
  answers `501 UNIMPLEMENTED`, for projects and folders alike. A project shows
  `DELETE_REQUESTED` while its namespace is being removed, then disappears. Credentials of its
  service accounts stop working at once. A folder must be empty (no folder, no project) to be
  deleted; v2 answers the deletion with the folder marked `DELETE_REQUESTED`, which is gone already.
- **A project whose namespace is taken fails.** If a namespace `cloud-<projectId>` already exists
  and is not the project's, the creation operation ends with an error; delete the project and
  pick another id. The id that would map to the platform's own namespace is reserved.
- **The system project `platform-system` cannot be deleted or moved.**
- **A project or folder the caller cannot see answers `403 PERMISSION_DENIED`**, whether it
  exists or not, so ids cannot be probed.
- **No liens, tags, organization policies (constraints) or audit configurations.** The effective
  tags of a resource, which the Terraform provider reads for folders, are always an empty list.
- **v3 projects are not served**: v3 serves folders only.
- `gcloud projects create` must be run with `--no-enable-cloud-apis`: the Service Usage API it
  would call is not part of the platform.
- The Terraform `google_project` *resource* also calls Cloud Billing, Service Usage and Compute
  and is not supported yet; create projects with `gcloud` and manage their IAM with Terraform.
