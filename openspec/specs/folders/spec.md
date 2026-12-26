# folders Specification

## Purpose
Folders group projects and other folders under the organization, so that access can be granted
once for a whole branch of the hierarchy and so that policies can later attach to a branch.

## Requirements

### Requirement: Folder creation
The API SHALL let a caller holding `resourcemanager.folders.create` on the parent create a folder
with a display name under the organization or under a folder, served on the v2 and v3 paths of
the Resource Manager API. The platform SHALL assign a unique numeric id and return an operation
that is done once the folder exists.

#### Scenario: Create a folder with gcloud
- **WHEN** a permitted caller runs `gcloud resource-manager folders create
  --display-name=Engineering --organization=<id>`
- **THEN** the folder `folders/<n>` exists, with parent `organizations/<id>`, display name
  `Engineering` and state `ACTIVE`

#### Scenario: Create a folder with Terraform
- **WHEN** a `google_folder` resource with parent `organizations/<id>` is applied, and then a
  second one whose parent is the first
- **THEN** both exist and a second plan shows no change

#### Scenario: Caller without the right on the parent
- **WHEN** a caller holding `resourcemanager.folders.create` on one folder creates a folder
  under a sibling folder
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`

### Requirement: Folder naming and depth
A folder's display name SHALL be 1 to 30 letters, digits, spaces, hyphens and underscores,
starting and ending with a letter or digit, and unique among the folders of the same parent. A
folder SHALL be at most 10 levels below the organization.

#### Scenario: Duplicate display name under the same parent
- **WHEN** a caller creates a folder whose display name is already used by a sibling
- **THEN** the API refuses it with status `FAILED_PRECONDITION` and creates nothing

#### Scenario: Same display name elsewhere
- **WHEN** a caller creates a folder whose display name is used under another parent
- **THEN** the folder is created

#### Scenario: Eleventh level
- **WHEN** a caller creates a folder under a folder that is already 10 levels deep
- **THEN** the API refuses it with status `FAILED_PRECONDITION`

### Requirement: Folder retrieval, listing and search
The API SHALL return a folder to callers holding `resourcemanager.folders.get` on it, list the
folders of one parent that the caller may get, and search folders by display name, parent and
state among those the caller may get.

#### Scenario: List the folders of a parent
- **WHEN** a caller runs `gcloud resource-manager folders list --folder=<n>`
- **THEN** the direct children of that folder the caller may get are returned, and no deeper
  folder

#### Scenario: Folder the caller may not see
- **WHEN** a caller gets a folder it has no permission on, whether it exists or not
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`

### Requirement: Folder update
The API SHALL let a caller holding `resourcemanager.folders.update` change a folder's display
name, under the same naming rules, and SHALL refuse a change to any other field through update.

#### Scenario: Rename a folder
- **WHEN** a permitted caller sets the display name of a folder to an unused one
- **THEN** a later get returns the new name

### Requirement: Folder move
The API SHALL let a caller move a folder under another parent when it holds
`resourcemanager.folders.move` on the folder and `resourcemanager.folders.create` on the
destination. A move SHALL respect the naming and depth rules and SHALL never place a folder
under itself or one of its descendants.

#### Scenario: Move a folder
- **WHEN** a permitted caller runs `gcloud resource-manager folders move <n>
  --folder=<destination>`
- **THEN** the folder's parent becomes the destination and the rights inherited from its old
  ancestors no longer apply to it

#### Scenario: Move under a descendant
- **WHEN** a caller moves a folder under one of its own descendants
- **THEN** the API refuses it with status `FAILED_PRECONDITION` and nothing moves

### Requirement: Folder deletion
The API SHALL let a caller holding `resourcemanager.folders.delete` delete a folder that holds
no folder and no project. Deletion SHALL be immediate and final, and undelete SHALL answer
`UNIMPLEMENTED`.

#### Scenario: Delete an empty folder
- **WHEN** a permitted caller deletes an empty folder
- **THEN** a later get answers HTTP 403 and its IAM policy no longer grants anything

#### Scenario: Folder that is not empty
- **WHEN** a caller deletes a folder that holds a project
- **THEN** the API refuses it with status `FAILED_PRECONDITION` and the folder stays

### Requirement: Folder IAM policy
The API SHALL let callers read a folder's IAM policy with
`resourcemanager.folders.getIamPolicy`, replace it with `resourcemanager.folders.setIamPolicy`
guarded by its `etag`, and test permissions on it.

#### Scenario: Grant on a folder
- **WHEN** an administrator binds a service account to `roles/editor` on a folder with
  `google_folder_iam_member`
- **THEN** that account can update every project under that folder, at any depth, and none
  outside it
