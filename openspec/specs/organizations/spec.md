# organizations Specification

## Purpose
The organization is the root of the resource hierarchy: the one organization of the
installation, the parent of its folders, projects and workforce pools, and the holder of the IAM
policy that applies to everything below it.

## Requirements

### Requirement: One organization per installation
The installation SHALL have exactly one organization, `organizations/{id}`, whose id is the
organization id the installation declares. Its display name SHALL be the declared display name,
or the id when none is declared, its state `ACTIVE`, and its directory customer id empty.

#### Scenario: Describe the organization
- **WHEN** a caller holding `resourcemanager.organizations.get` on it runs
  `gcloud organizations describe <id>`
- **THEN** the response names `organizations/<id>`, the display name and state `ACTIVE`

#### Scenario: Another organization id
- **WHEN** a caller gets `organizations/<other-id>` for an id that is not the installation's
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`, as for a resource it may
  not see

### Requirement: Organization search
`organizations.search` (and v1 `organizations:search`) SHALL return the organization when the
caller holds `resourcemanager.organizations.get` on it, and an empty list otherwise. A query
naming another display name or domain SHALL return an empty list.

#### Scenario: Viewer lists organizations
- **WHEN** a caller bound to `roles/resourcemanager.organizationViewer` on the organization runs
  `gcloud organizations list`
- **THEN** the organization is listed

#### Scenario: Caller without rights on the organization
- **WHEN** a caller that is only owner of one project runs `gcloud organizations list`
- **THEN** the list is empty

### Requirement: Organization IAM policy
The API SHALL let callers read the organization's IAM policy with
`resourcemanager.organizations.getIamPolicy`, replace it with
`resourcemanager.organizations.setIamPolicy` guarded by its `etag`, and test permissions on it.
It SHALL be the policy that grants platform-wide rights.

#### Scenario: Grant a role on the organization
- **WHEN** an administrator runs `gcloud organizations add-iam-policy-binding <id>` binding a
  service account to `roles/resourcemanager.folderViewer`
- **THEN** a later read of the organization policy shows the binding and that account can list
  every folder

#### Scenario: Stale etag
- **WHEN** a caller sets the organization policy with an etag read before another write
- **THEN** the API answers HTTP 409 with status `ABORTED` and the policy is unchanged

#### Scenario: Policy of the administrator before this change
- **WHEN** an installation upgraded from a version without organizations reads the organization
  policy
- **THEN** it holds the bindings the administrator policy held, and they grant the same rights

### Requirement: Bindings the installation declares
The bindings of the administrator service account and of the declared federated administrators
SHALL be kept by the installation: a write through the API that removes them SHALL be undone at
the next bootstrap, and the bootstrap SHALL remove only the federated administrators it declared
before and no longer declares, leaving every other binding as it is.

#### Scenario: Binding added through the API survives an upgrade
- **WHEN** a member is bound to `roles/viewer` on the organization through the API and the chart
  is upgraded
- **THEN** the binding is still in the organization policy

#### Scenario: Declared administrator removed through the API
- **WHEN** a caller removes a declared federated administrator from the organization policy and
  the bootstrap runs again
- **THEN** that administrator is bound again

#### Scenario: Member bound by both
- **WHEN** a federated member is bound through the API to `roles/viewer` and is also removed from
  the declared administrators
- **THEN** after the bootstrap it keeps `roles/viewer` and loses the administrator roles
