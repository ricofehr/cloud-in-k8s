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
| `roles/editor` | Editor | `resourcemanager.projects.get`, `resourcemanager.projects.list`, `resourcemanager.projects.update`, `resourcemanager.projects.getIamPolicy`, `iam.serviceAccounts.create`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccounts.update`, `iam.serviceAccounts.delete`, `iam.serviceAccounts.enable`, `iam.serviceAccounts.disable`, `iam.serviceAccounts.actAs`, `iam.serviceAccountKeys.create`, `iam.serviceAccountKeys.get`, `iam.serviceAccountKeys.list`, `iam.serviceAccountKeys.delete` |
| `roles/iam.serviceAccountAdmin` | Service Account Admin | `resourcemanager.projects.get`, `iam.serviceAccounts.create`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccounts.update`, `iam.serviceAccounts.delete`, `iam.serviceAccounts.enable`, `iam.serviceAccounts.disable` |
| `roles/iam.serviceAccountKeyAdmin` | Service Account Key Admin | `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccountKeys.create`, `iam.serviceAccountKeys.get`, `iam.serviceAccountKeys.list`, `iam.serviceAccountKeys.delete` |
| `roles/iam.serviceAccountUser` | Service Account User | `iam.serviceAccounts.actAs`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list` |
| `roles/owner` | Owner | `resourcemanager.projects.get`, `resourcemanager.projects.list`, `resourcemanager.projects.update`, `resourcemanager.projects.delete`, `resourcemanager.projects.getIamPolicy`, `resourcemanager.projects.setIamPolicy`, `iam.serviceAccounts.create`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccounts.update`, `iam.serviceAccounts.delete`, `iam.serviceAccounts.enable`, `iam.serviceAccounts.disable`, `iam.serviceAccounts.actAs`, `iam.serviceAccountKeys.create`, `iam.serviceAccountKeys.get`, `iam.serviceAccountKeys.list`, `iam.serviceAccountKeys.delete` |
| `roles/resourcemanager.projectCreator` | Project Creator | `resourcemanager.projects.create` |
| `roles/resourcemanager.projectIamAdmin` | Project IAM Admin | `resourcemanager.projects.get`, `resourcemanager.projects.getIamPolicy`, `resourcemanager.projects.setIamPolicy` |
| `roles/viewer` | Viewer | `resourcemanager.projects.get`, `resourcemanager.projects.list`, `resourcemanager.projects.getIamPolicy`, `iam.serviceAccounts.get`, `iam.serviceAccounts.list`, `iam.serviceAccountKeys.get`, `iam.serviceAccountKeys.list` |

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
