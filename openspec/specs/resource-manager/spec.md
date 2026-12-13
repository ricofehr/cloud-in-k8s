# resource-manager Specification

## Purpose
Resource Manager provides projects: the unit that owns every other resource, carries an IAM
policy and isolates one tenant's workloads from another's inside the cluster.

## Requirements

### Requirement: Project creation
The Resource Manager API SHALL let a caller holding `resourcemanager.projects.create` create a
project with a caller-chosen `projectId`, a display name and labels. The platform SHALL assign a
unique numeric `projectNumber`, return a long-running operation, and make the creator owner of the
new project.

#### Scenario: Create a project
- **WHEN** a permitted caller creates project `demo-project`
- **THEN** an operation is returned and, once done, getting the project shows `projectId`
  `demo-project`, a `projectNumber` and lifecycle state `ACTIVE`

#### Scenario: Creator becomes owner
- **WHEN** the creation operation is done
- **THEN** the project's IAM policy binds the creator to `roles/owner`

#### Scenario: Namespace already taken
- **WHEN** the namespace a new project maps to already exists and is not the project's own
- **THEN** the creation operation completes with an error, that namespace is left untouched, and
  the project can be deleted

#### Scenario: Reserved project id
- **WHEN** a caller creates a project whose namespace would be the platform's own
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

#### Scenario: Duplicate project id
- **WHEN** a caller creates a project id that already exists
- **THEN** the API answers HTTP 409 with status `ALREADY_EXISTS`

#### Scenario: Invalid project id
- **WHEN** the project id is not 6 to 30 lowercase letters, digits or hyphens, starting with a
  letter and not ending with a hyphen
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

### Requirement: Project retrieval and listing
The API SHALL return a project by id or number to callers holding `resourcemanager.projects.get`
on it, and SHALL list only the projects the caller may get.

#### Scenario: List is filtered by access
- **WHEN** a service account that is viewer of project A only lists projects
- **THEN** the response contains project A and no other project

#### Scenario: Project the caller may not see
- **WHEN** a caller gets a project it has no permission on, whether it exists or not
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`

### Requirement: Project list filter
The list method SHALL honour a `filter` made of terms on `id`, `name`, `lifecycleState` and
`labels.<key>`, written `field:value` or `field=value`, joined by spaces or `AND`, where `*`
matches any value, and SHALL reject any other filter.

#### Scenario: Filter on state and label
- **WHEN** a caller lists projects with `lifecycleState:ACTIVE labels.env:dev`
- **THEN** only active projects labelled `env=dev` that the caller may get are returned

#### Scenario: Unsupported filter
- **WHEN** a caller lists projects with a filter on another field, such as `parent.id:123`
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

### Requirement: Project update
The API SHALL let a caller holding `resourcemanager.projects.update` change a project's display
name and labels, and SHALL reject changes to its id or number.

#### Scenario: Change labels
- **WHEN** a permitted caller updates the labels of a project
- **THEN** a later get returns the new labels

### Requirement: Project deletion
The API SHALL let a caller holding `resourcemanager.projects.delete` delete a project. Deletion
SHALL be immediate and final: the project and every resource it owns are removed, with no
recovery period.

#### Scenario: Delete a project
- **WHEN** a permitted caller deletes a project
- **THEN** its service accounts, keys and IAM policy are removed and credentials derived from
  them stop working

#### Scenario: The platform's system project
- **WHEN** a caller deletes the project that holds the platform administrator
- **THEN** the API answers HTTP 400 with status `FAILED_PRECONDITION`

#### Scenario: Undelete is not supported
- **WHEN** a caller calls undelete on a project
- **THEN** the API answers HTTP 501 with status `UNIMPLEMENTED`

### Requirement: A project is an isolation boundary in the cluster
Each project SHALL map to exactly one dedicated Kubernetes namespace that holds all of its
resources, and no two projects SHALL share a namespace.

#### Scenario: Namespace follows the project
- **WHEN** a project becomes `ACTIVE`
- **THEN** a namespace dedicated to it exists, labelled with the project id

#### Scenario: Namespace removed with the project
- **WHEN** a project deletion completes
- **THEN** its namespace no longer exists

### Requirement: Image project ids are reserved
The Resource Manager API SHALL refuse to create a project whose id is the id of an image project
of the installation.

#### Scenario: Project named like an image project
- **WHEN** a permitted caller creates project `debian-cloud` on an installation whose catalogue
  holds images in `debian-cloud`
- **THEN** the API answers HTTP 400 and creates nothing

### Requirement: A federated creator owns the project
A project created by a federated caller SHALL bind that caller's principal to `roles/owner` in
its policy, as it binds a service account that creates one.

#### Scenario: Federated caller creates a project
- **WHEN** a federated caller holding `resourcemanager.projects.create` creates a project
- **THEN** once the operation is done, the project's IAM policy binds
  `principal://iam.googleapis.com/locations/global/workforcePools/<pool>/subject/<subject>` to
  `roles/owner`, and that person can list the project

#### Scenario: Polling the creation
- **WHEN** the federated creator polls the creation operation before the project is active
- **THEN** the operation is returned to them
