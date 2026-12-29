## MODIFIED Requirements

### Requirement: Service endpoints under one hostname
The gateway SHALL serve every supported Google service under a single hostname, each below a
path prefix equal to the Google service name (`/iam/`, `/cloudresourcemanager/`,
`/servicenetworking/`, `/sql/`), followed by the same versioned paths as the corresponding
Google API.

#### Scenario: Endpoint override for a supported service
- **WHEN** a client configured with the override `https://<host>/iam/` requests `GET /iam/v1/roles`
- **THEN** the gateway answers as the Google IAM API would for `GET /v1/roles`

#### Scenario: Service Networking endpoint override
- **WHEN** a client configured with the override `https://<host>/servicenetworking/` requests
  `GET /servicenetworking/v1/operations/{name}`
- **THEN** the gateway answers as the Service Networking API would for `GET /v1/operations/{name}`

#### Scenario: Cloud SQL endpoint override
- **WHEN** gcloud is configured with `api_endpoint_overrides/sql` `https://<host>/` (gcloud adds
  `sql/v1beta4/` itself) and runs
  `gcloud sql instances list`
- **THEN** the gateway answers `GET /sql/v1beta4/projects/{project}/instances` as the Cloud SQL
  Admin API would

#### Scenario: Unknown service or path
- **WHEN** a client requests a path that matches no supported service or method
- **THEN** the gateway answers HTTP 404 with a Google-style error body whose status is `NOT_FOUND`
