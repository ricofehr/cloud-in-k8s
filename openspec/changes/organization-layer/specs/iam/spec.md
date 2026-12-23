# Spec Delta

## MODIFIED Requirements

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

## ADDED Requirements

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
