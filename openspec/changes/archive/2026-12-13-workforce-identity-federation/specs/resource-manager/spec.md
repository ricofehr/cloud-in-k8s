# Spec Delta

## ADDED Requirements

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
