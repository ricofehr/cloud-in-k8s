# api-gateway Specification

## Purpose
The API gateway is the single front door of the platform: it exposes Google Cloud compatible
REST endpoints so that unmodified Google tooling can be pointed at the platform through endpoint
overrides.

## Requirements

### Requirement: Service endpoints under one hostname
The gateway SHALL serve every supported Google service under a single hostname, each below a
path prefix equal to the Google service name (`/iam/`, `/cloudresourcemanager/`), followed by the
same versioned paths as the corresponding Google API.

#### Scenario: Endpoint override for a supported service
- **WHEN** a client configured with the override `https://<host>/iam/` requests `GET /iam/v1/roles`
- **THEN** the gateway answers as the Google IAM API would for `GET /v1/roles`

#### Scenario: Unknown service or path
- **WHEN** a client requests a path that matches no supported service or method
- **THEN** the gateway answers HTTP 404 with a Google-style error body whose status is `NOT_FOUND`

### Requirement: Google-compatible JSON resources
The gateway SHALL accept and return resources using the field names, casing and resource name
formats of the corresponding Google API, and SHALL ignore unknown query parameters that Google
clients send by default (such as `alt`, `prettyPrint` and `fields`).

#### Scenario: Standard client query parameters
- **WHEN** a client sends `GET /iam/v1/roles?alt=json&prettyPrint=false`
- **THEN** the gateway returns the JSON response and does not reject the request

#### Scenario: Malformed request body
- **WHEN** a client sends a body that is not valid JSON for the method
- **THEN** the gateway answers HTTP 400 with status `INVALID_ARGUMENT`

### Requirement: Google-style error responses
Every error response SHALL carry a JSON body of the form
`{"error": {"code": <http status>, "message": <text>, "status": <canonical status>}}`, using the
canonical status that Google APIs associate with the HTTP status code.

#### Scenario: Resource not found
- **WHEN** a client requests a resource that does not exist and the caller may see the parent
- **THEN** the gateway answers HTTP 404 with `error.code` 404 and `error.status` `NOT_FOUND`

#### Scenario: Unsupported feature of a supported API
- **WHEN** a client calls a method or uses a feature that exists at Google but is not implemented
- **THEN** the gateway answers HTTP 501 with status `UNIMPLEMENTED` and names the feature

#### Scenario: Internal failure
- **WHEN** the gateway cannot reach its datastore
- **THEN** it answers HTTP 503 with status `UNAVAILABLE` and discloses no internal detail

### Requirement: Paginated list methods
List methods SHALL honour `pageSize` and `pageToken` and SHALL return `nextPageToken` whenever
more results remain.

#### Scenario: Result set larger than the page size
- **WHEN** a client lists a collection of three items with `pageSize=2`
- **THEN** the response holds two items and a `nextPageToken`, and the call repeated with that
  token returns the third item and no token

#### Scenario: Invalid page token
- **WHEN** a client sends a `pageToken` the gateway did not issue
- **THEN** the gateway answers HTTP 400 with status `INVALID_ARGUMENT`

### Requirement: Every API call is authenticated and authorized
The gateway SHALL reject any API call without a valid credential and any call whose caller lacks
the IAM permission the method requires, before reading or changing any resource.

#### Scenario: Missing credential
- **WHEN** a client calls an API method without an `Authorization` header
- **THEN** the gateway answers HTTP 401 with status `UNAUTHENTICATED`

#### Scenario: Insufficient permission
- **WHEN** an authenticated caller invokes a method without holding its required permission
- **THEN** the gateway answers HTTP 403 with status `PERMISSION_DENIED` and changes nothing
