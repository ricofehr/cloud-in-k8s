## ADDED Requirements

### Requirement: Cloud SQL roles
The predefined role catalogue SHALL include `roles/cloudsql.admin` (every `cloudsql.*`
permission), `roles/cloudsql.editor` (all but deleting instances and managing users),
`roles/cloudsql.viewer` (read only) and `roles/cloudsql.client` (`cloudsql.instances.get` and
`cloudsql.instances.connect`). `roles/owner`, `roles/editor` and `roles/viewer` SHALL include
the Cloud SQL permissions matching their level.

#### Scenario: Viewer cannot change an instance
- **WHEN** a service account bound only to `roles/cloudsql.viewer` lists instances, then patches one
- **THEN** the list succeeds and the patch is answered HTTP 403

#### Scenario: Editor cannot delete
- **WHEN** a service account bound only to `roles/cloudsql.editor` creates a database, then
  deletes the instance
- **THEN** the database is created and the deletion is answered HTTP 403
