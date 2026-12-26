# Spec Delta

## MODIFIED Requirements

### Requirement: Project creation
The Resource Manager API SHALL let a caller holding `resourcemanager.projects.create` on the
parent create a project with a caller-chosen `projectId`, a display name, labels and a parent,
the organization or a folder, the organization when none is given. The platform SHALL assign a
unique numeric `projectNumber`, return a long-running operation, and make the creator owner of the
new project.

#### Scenario: Create a project
- **WHEN** a permitted caller creates project `demo-project`
- **THEN** an operation is returned and, once done, getting the project shows `projectId`
  `demo-project`, a `projectNumber`, lifecycle state `ACTIVE` and the organization as parent

#### Scenario: Create a project in a folder
- **WHEN** a caller holding `resourcemanager.projects.create` on a folder runs
  `gcloud projects create demo-project --folder=<n>`
- **THEN** once the operation is done the project's parent is that folder

#### Scenario: Parent the caller has no right on
- **WHEN** a caller holding `resourcemanager.projects.create` only on folder A creates a project
  in folder B
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED` and nothing is created

#### Scenario: Unknown parent
- **WHEN** a caller creates a project whose parent is a folder that does not exist or another
  organization
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED` and nothing is created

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

### Requirement: Project list filter
The list method SHALL honour a `filter` made of terms on `id`, `name`, `lifecycleState`,
`labels.<key>`, `parent.type` and `parent.id`, written `field:value` or `field=value`, joined by
spaces or `AND`, where `*` matches any value, and SHALL reject any other filter.

#### Scenario: Filter on state and label
- **WHEN** a caller lists projects with `lifecycleState:ACTIVE labels.env:dev`
- **THEN** only active projects labelled `env=dev` that the caller may get are returned

#### Scenario: Filter on parent
- **WHEN** a caller lists projects with `parent.type:folder parent.id:<n>`
- **THEN** only the projects directly in that folder that the caller may get are returned

#### Scenario: Unsupported filter
- **WHEN** a caller lists projects with a filter on another field, such as `createTime:2026`
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

### Requirement: Project update
The API SHALL let a caller holding `resourcemanager.projects.update` change a project's display
name and labels, SHALL treat a changed parent as a move, and SHALL reject changes to its id or
number.

#### Scenario: Change labels
- **WHEN** a permitted caller updates the labels of a project
- **THEN** a later get returns the new labels

#### Scenario: Update that keeps the parent
- **WHEN** a caller holding only `resourcemanager.projects.update` updates a project sending its
  current parent
- **THEN** the update is applied and no move permission is required

## ADDED Requirements

### Requirement: Project move
The API SHALL move a project to another parent, the organization or a folder, when the caller
holds `resourcemanager.projects.move` on the project and `resourcemanager.projects.create` on the
destination. The rights inherited from the old ancestors SHALL stop applying to the project.

#### Scenario: Move a project with gcloud
- **WHEN** a permitted caller runs `gcloud projects move demo-project --folder=<n>`
- **THEN** the project's parent is that folder, and a member bound only on the old parent can no
  longer get the project

#### Scenario: Move without the right on the destination
- **WHEN** a caller holding `resourcemanager.projects.move` on the project but no right on the
  destination folder moves it
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED` and the parent is unchanged

#### Scenario: The system project
- **WHEN** a caller moves the project that holds the platform administrator
- **THEN** the API answers HTTP 400 with status `FAILED_PRECONDITION`

### Requirement: Project ancestry
The API SHALL answer `getAncestry` on a project, to callers holding
`resourcemanager.projects.get` on it, with the project, then each folder above it, then the
organization, each with its type and id.

#### Scenario: Project two folders deep
- **WHEN** a caller gets the ancestry of a project in folder B, itself in folder A under the
  organization
- **THEN** the answer lists the project, folder B, folder A and the organization, in that order
