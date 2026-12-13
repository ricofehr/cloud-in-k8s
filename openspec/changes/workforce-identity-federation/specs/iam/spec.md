# Spec Delta

## MODIFIED Requirements

### Requirement: Project IAM policy
The platform SHALL let callers read and replace the IAM policy of a project as a list of bindings
of one role to members, guarded by an `etag` so that concurrent updates are not lost.

#### Scenario: Add a binding
- **WHEN** a permitted caller reads the policy, adds `serviceAccount:<email>` to `roles/viewer`
  and writes it back with the `etag` it read
- **THEN** the policy is stored and returned with a new `etag`

#### Scenario: Stale etag
- **WHEN** a caller writes a policy with an `etag` older than the stored one
- **THEN** the API answers HTTP 409 with status `ABORTED` and the stored policy is unchanged

#### Scenario: Unknown role or conditional binding
- **WHEN** a policy names a role outside the catalogue or a binding carries a `condition`
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

#### Scenario: Member naming an account that does not exist
- **WHEN** a policy adds a `serviceAccount:` member whose account does not exist
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

#### Scenario: Non service-account members
- **WHEN** a policy binds a `user:` or `group:` member
- **THEN** the policy is stored as written and that member never matches any caller

#### Scenario: Add a federated member
- **WHEN** a permitted caller adds
  `principalSet://iam.googleapis.com/locations/global/workforcePools/people/group/admins` to
  `roles/viewer`, and the pool `people` exists
- **THEN** the policy is stored and returned with that member

#### Scenario: Federated member of a pool that does not exist
- **WHEN** a policy adds a `principal://` or `principalSet://` member naming a pool that does not
  exist
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

#### Scenario: Malformed federated member
- **WHEN** a policy adds a `principal://` or `principalSet://` member that is not a workforce
  pool subject, group, attribute or whole-pool identifier
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

## ADDED Requirements

### Requirement: Federated members match federated callers
A binding to a `principal://…/subject/<subject>` member SHALL benefit the federated caller with
that subject in that pool. A binding to a `principalSet://` member SHALL benefit every federated
caller of the pool for `/*`, those holding the group for `/group/<group>`, and those holding the
mapped attribute value for `/attribute.<name>/<value>`.

#### Scenario: Subject binding
- **WHEN** `principal://…/workforcePools/people/subject/alice` is bound to `roles/viewer` in a
  project and `alice` of pool `people` gets that project
- **THEN** the call succeeds, and the same call by `bob` of the same pool is answered HTTP 403

#### Scenario: Group binding
- **WHEN** `principalSet://…/workforcePools/people/group/admins` is bound to `roles/owner` and a
  caller of pool `people` whose mapped groups include `admins` creates a service account
- **THEN** the call succeeds

#### Scenario: Same subject in another pool
- **WHEN** a subject is bound in pool `people` and a caller with the same subject of pool
  `partners` makes the call
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`

#### Scenario: Group membership follows the token
- **WHEN** a person leaves a group at the identity provider
- **THEN** tokens obtained afterwards no longer benefit from bindings to that group

### Requirement: Federated bindings belong to one pool, not to its name
A binding to a federated member SHALL benefit only callers of the pool that existed when it was
granted. A pool deleted and created again under the same id SHALL hold none of the bindings of
the deleted one, until bound anew.

#### Scenario: Pool created again under the same id
- **WHEN** a group of pool `people` is bound to `roles/owner`, the pool is deleted and a pool
  `people` is created again with the same provider
- **THEN** calls by members of that group that need the role are answered HTTP 403 with status
  `PERMISSION_DENIED`

### Requirement: Workforce pool roles
The role catalogue SHALL hold `roles/iam.workforcePoolAdmin`, with every permission on workforce
pools and their providers, and `roles/iam.workforcePoolViewer`, with the read permissions only.
Workforce pool calls SHALL be authorized by the platform-wide administrator policy.

#### Scenario: Viewer cannot create a pool
- **WHEN** a caller bound platform-wide only to `roles/iam.workforcePoolViewer` creates a pool
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`, and listing pools succeeds

#### Scenario: Project owner is not a pool administrator
- **WHEN** a caller that is owner of a project, and nothing platform-wide, lists workforce pools
- **THEN** the API answers HTTP 403 with status `PERMISSION_DENIED`
