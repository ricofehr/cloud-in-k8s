# Resource Manager

The gateway serves a subset of the Google **Cloud Resource Manager v1** REST API under
`/cloudresourcemanager/`. v1 is the version `gcloud projects …` and the Terraform provider's
project IAM resources call.

A project is the unit that owns every other resource. Each one maps to a dedicated Kubernetes
namespace, `cloud-<projectId>`, labelled `cloudk8s.dev/project-id`.

## Supported methods

| Method | Path (after `/cloudresourcemanager`) | Permission |
|---|---|---|
| `projects.create` | `POST /v1/projects` | `resourcemanager.projects.create` (platform-wide) |
| `projects.get` | `GET /v1/projects/{project}` | `resourcemanager.projects.get` |
| `projects.list` | `GET /v1/projects` | lists the projects the caller may get |
| `projects.update` | `PUT /v1/projects/{project}` | `resourcemanager.projects.update` |
| `projects.delete` | `DELETE /v1/projects/{project}` | `resourcemanager.projects.delete` |
| `projects.getIamPolicy` | `POST /v1/projects/{project}:getIamPolicy` | `resourcemanager.projects.getIamPolicy` |
| `projects.setIamPolicy` | `POST /v1/projects/{project}:setIamPolicy` | `resourcemanager.projects.setIamPolicy` |
| `projects.testIamPermissions` | `POST /v1/projects/{project}:testIamPermissions` | none |
| `operations.get` | `GET /v1/operations/{operation}` | read access to the operation's project |

`{project}` is the project id or, for `projects.get`, the project number.

`projects.create` returns a long-running operation; poll `operations.get` until `done`. The
caller that created a project becomes its owner: a service account as
`serviceAccount:<email>`, a federated person as
`principal://iam.googleapis.com/locations/global/workforcePools/<pool>/subject/<subject>`.
The creator may poll the operation before the project is active.

`projects.list` accepts the documented `filter` terms `id`, `name`, `lifecycleState` and
`labels.<key>`, with `:` or `=`, `*` as a wildcard value, joined by spaces or `AND`.

## Differences from Google Cloud

- **Deletion is immediate and final.** There is no 30-day recovery period and `undelete`
  answers `501 UNIMPLEMENTED`. A project shows `DELETE_REQUESTED` while its namespace is being
  removed, then disappears. Credentials of its service accounts stop working at once.
- **A project whose namespace is taken fails.** If a namespace `cloud-<projectId>` already exists
  and is not the project's, the creation operation ends with an error; delete the project and
  pick another id. The id that would map to the platform's own namespace is reserved.
- **The system project `platform-system` cannot be deleted.**
- **No folders or organizations.** A `parent` on `projects.create` and `getAncestry` answer
  `501 UNIMPLEMENTED`.
- **A project the caller cannot see answers `403 PERMISSION_DENIED`**, whether it exists or
  not, so project ids cannot be probed.
- **v3 of the API is not served.**
- `gcloud projects create` must be run with `--no-enable-cloud-apis`: the Service Usage API it
  would call is not part of the platform.
- The Terraform `google_project` *resource* also calls Cloud Billing, Service Usage and Compute
  and is not supported yet; create projects with `gcloud` and manage their IAM with Terraform.
