# Spec Delta

## ADDED Requirements

### Requirement: Organization of the installation
The chart SHALL take the organization id of the installation as a value, with a default, and
workforce pools SHALL belong to that organization.

#### Scenario: Default value
- **WHEN** the chart is installed without an organization id
- **THEN** workforce pools are created under the default organization, and the API reports it as
  their parent

### Requirement: Workforce pools declared through chart values
The chart SHALL accept a list of workforce pools with their OIDC providers. The installation
SHALL create them, and at every upgrade SHALL bring them back to what the values declare,
removing declared pools and providers that the values no longer list. It SHALL refuse invalid
declarations at install time.

#### Scenario: Declared pool
- **WHEN** the chart is installed with one pool and one provider in its values
- **THEN** the pool and the provider exist, and an ID token of that provider can be exchanged

#### Scenario: Declaration changed
- **WHEN** the values change the client id of a declared provider and the chart is upgraded
- **THEN** the provider holds the new client id

#### Scenario: Declaration removed
- **WHEN** a declared pool is removed from the values and the chart is upgraded
- **THEN** the pool is gone, and pools created through the API are untouched

#### Scenario: Invalid declaration
- **WHEN** a declared provider has no issuer or a mapping without `google.subject`
- **THEN** rendering the chart fails with a message naming the pool, the provider and the field

#### Scenario: Declared pool under an id already used through the API
- **WHEN** the values declare a pool whose id a pool created through the API already holds
- **THEN** the installation replaces that pool: its providers are gone, and neither tokens
  obtained through it nor bindings granted to it benefit the declared pool

#### Scenario: Declared pool replaced while someone recreates its id
- **WHEN** a pool of the declared id is deleted or created through the API while the
  installation replaces it
- **THEN** the installation either ends with the declared pool, its declared providers and the
  administrators bound to that pool, or fails; it never binds the administrators to a pool that
  is not declared

#### Scenario: One declared pool cannot be created
- **WHEN** one declared pool cannot be created while the others can
- **THEN** the other pools, the removals and the administrators of the other pools are applied,
  administrators no longer declared lose their rights, and the installation fails naming that
  pool

#### Scenario: Unknown key in the federation values
- **WHEN** the values hold a misspelt key under `federation` or `organization`
- **THEN** rendering the chart fails, naming the key

#### Scenario: Installation run without its declarations
- **WHEN** the bootstrap runs with a configuration that does not state the federation section
- **THEN** it fails without deleting any pool, provider or administrator

### Requirement: Federated platform administrators through chart values
The chart SHALL accept a list of federated members that receive the platform-wide administrator
rights, including the right to create projects and to manage workforce pools. Members removed
from the list SHALL lose those rights at the next upgrade. The administrator service account
SHALL keep its rights.

#### Scenario: First person
- **WHEN** the values name the group `admins` of a declared pool as administrator, and a person
  of that group exchanges an ID token
- **THEN** that person can create a project without any service account key

#### Scenario: Administrator removed
- **WHEN** a member is removed from the list and the chart is upgraded
- **THEN** that member no longer holds platform-wide rights

#### Scenario: Member of a pool that is not declared
- **WHEN** the list names a member of a pool that the values do not declare
- **THEN** rendering the chart fails with a message naming the member

### Requirement: Identity provider keys are fetched only from allowed issuers
The gateway SHALL fetch signing keys only from issuers that the chart values allow, which include
the issuers of declared providers, and only over HTTPS.

#### Scenario: Issuer of a declared provider
- **WHEN** a declared provider has no inline keys
- **THEN** the gateway fetches the keys published by its issuer

#### Scenario: Issuer over plain HTTP
- **WHEN** a declared or allowed issuer does not use HTTPS
- **THEN** rendering the chart fails with a message naming the issuer
