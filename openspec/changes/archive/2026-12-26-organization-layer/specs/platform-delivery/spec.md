# Spec Delta

## MODIFIED Requirements

### Requirement: Organization of the installation
The chart SHALL take the organization id of the installation as a value, with a default, and an
optional display name. Workforce pools, folders and projects SHALL belong to that organization,
and the API SHALL serve it as `organizations/{id}`.

#### Scenario: Default value
- **WHEN** the chart is installed without an organization id
- **THEN** workforce pools are created under the default organization, and the API reports it as
  their parent

#### Scenario: Display name
- **WHEN** the values set `organization.displayName` to `Example Corp`
- **THEN** `gcloud organizations describe` reports that display name

### Requirement: Federated platform administrators through chart values
The chart SHALL accept a list of federated members that receive the administrator roles on the
organization, including the right to create projects and to manage workforce pools. Members
removed from the list SHALL lose those roles at the next upgrade, and bindings made on the
organization through the API SHALL be left as they are. The administrator service account SHALL
keep its rights.

#### Scenario: First person
- **WHEN** the values name the group `admins` of a declared pool as administrator, and a person
  of that group exchanges an ID token
- **THEN** that person can create a project without any service account key

#### Scenario: Administrator removed
- **WHEN** a member is removed from the list and the chart is upgraded
- **THEN** that member no longer holds the administrator roles on the organization

#### Scenario: Federated member bound through the API
- **WHEN** a federated member that the values never listed is bound on the organization through
  the API and the chart is upgraded
- **THEN** the binding is still there

#### Scenario: Member of a pool that is not declared
- **WHEN** the list names a member of a pool that the values do not declare
- **THEN** rendering the chart fails with a message naming the member
