# api-gateway Specification

## Purpose
The API gateway is the single front door of the platform: it exposes Google Cloud compatible
REST endpoints so that unmodified Google tooling can be pointed at the platform through endpoint
overrides.

## Requirements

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

### Requirement: Batch requests
The gateway SHALL accept Google's HTTP batch format on `POST /batch` and
`POST /batch/<service>/<version>`: a `multipart/mixed` body whose parts each hold one API call.
It SHALL answer with a `multipart/mixed` body holding one response per call, in the order of the
calls, each tied to its call by `Content-ID`. One failed call SHALL NOT fail the others.

#### Scenario: Several calls in one batch
- **WHEN** a client sends a batch holding the deletion of two firewall rules
- **THEN** the response is HTTP 200 with two parts, each an HTTP 200 response holding the
  operation of one deletion, and both rules are deleted

#### Scenario: A call that fails among others
- **WHEN** a batch holds a get of a resource that exists and one of a resource that does not
- **THEN** the first part is an HTTP 200 response and the second an HTTP 404 error response

#### Scenario: gcloud command naming several resources
- **WHEN** a user runs `gcloud compute firewall-rules delete` with three rule names
- **THEN** the command succeeds and the three rules are deleted

### Requirement: Calls in a batch are authenticated and authorized like direct calls
Each call of a batch SHALL be authenticated with its own `Authorization` header or, when it has
none, with that of the batch request, and SHALL be authorized exactly as the same call made
directly. A batch SHALL give no access a direct call would not give.

#### Scenario: Batch without credential
- **WHEN** a batch and its calls carry no `Authorization` header
- **THEN** every part of the response is an HTTP 401 error response

#### Scenario: Call the caller may not make
- **WHEN** a viewer sends a batch holding a list and a delete
- **THEN** the list part is an HTTP 200 response, the delete part an HTTP 403 error response, and
  nothing is deleted

### Requirement: Batch limits
The gateway SHALL refuse, with HTTP 400 and without executing any call, a batch that is not
valid `multipart/mixed`, holds more than 100 calls, or exceeds 4 MiB. Within a batch it SHALL
answer HTTP 400 in the part of a call that is itself a batch, is malformed, or addresses a
service other than the one the batch path names. All the `wait` calls of one batch together
SHALL hold the request no longer than one `wait` call would.

#### Scenario: Call whose stated length is wrong
- **WHEN** a call of a batch states a `Content-Length` that is not the length of its body
- **THEN** its part is an HTTP 400 error response and the call is not made

#### Scenario: Call without a stated length
- **WHEN** a call of a batch carries a body and no `Content-Length`
- **THEN** the call is made with its whole body

#### Scenario: Too many calls
- **WHEN** a client sends a batch of 101 calls
- **THEN** the gateway answers HTTP 400 and executes none of them

#### Scenario: Batch inside a batch
- **WHEN** a call of a batch addresses `/batch`
- **THEN** its part is an HTTP 400 error response and the other calls are executed

#### Scenario: Call for another service
- **WHEN** a batch sent to `/batch/compute/v1` holds a call to the IAM API
- **THEN** its part is an HTTP 400 error response

#### Scenario: Several waits in one batch
- **WHEN** a batch holds three `wait` calls on operations that are still running
- **THEN** the batch is answered within the bound of a single `wait` call, each part reporting
  its operation as running

### Requirement: Machine-readable description of the API
The gateway SHALL serve at `GET /openapi.json`, without a credential, an OpenAPI 3 document that
lists every method it implements, for every service, with its path, HTTP method, summary and
every IAM permission it requires. Every method the document lists SHALL be served, and every method
served SHALL be listed.

#### Scenario: Document lists a method
- **WHEN** a client gets `/openapi.json`
- **THEN** the document holds the path `/compute/v1/projects/{project}/global/networks` with
  `get` and `post`, each naming the permission it requires

#### Scenario: Method requiring two permissions
- **WHEN** a client reads the creation of a firewall rule in the document
- **THEN** it names both `compute.firewalls.create` and `compute.networks.updatePolicy`

#### Scenario: No credential needed
- **WHEN** a client gets `/openapi.json` without an `Authorization` header
- **THEN** the gateway answers HTTP 200 with the document

#### Scenario: Listed methods are served
- **WHEN** each method the document lists is called
- **THEN** none is answered as an unknown method

#### Scenario: Methods the clients call are listed
- **WHEN** the end-to-end suite has run `gcloud` and Terraform against the gateway
- **THEN** every call the gateway served matches a method of the document

### Requirement: Page rendering the API description
The gateway SHALL serve at `GET /swagger`, without a credential, an HTML page that renders the
document of `/openapi.json` with Swagger UI. The page SHALL load its scripts and styles from one
pinned version on a public CDN with integrity hashes, and SHALL be served with a content
security policy that allows nothing else.

#### Scenario: Page served
- **WHEN** a browser gets `/swagger`
- **THEN** the gateway answers HTTP 200 with an HTML page that refers to `/openapi.json`

#### Scenario: Pinned third-party assets
- **WHEN** the page is inspected
- **THEN** every script and style it loads names an exact version and carries an integrity hash,
  and the response carries a `Content-Security-Policy` header

### Requirement: Endpoints without a bearer credential are described
The API description SHALL list the token-exchange and introspection endpoints of the Security
Token Service, marked as needing no credential, and those endpoints SHALL NOT be reachable
through a batch request.

#### Scenario: Token exchange in the description
- **WHEN** a client gets `/openapi.json`
- **THEN** the document holds the path `/sts/v1/token` with `post`, stating that it takes no
  credential

#### Scenario: Token exchange inside a batch
- **WHEN** a batch request holds a call to `/sts/v1/token`
- **THEN** that call is answered as an unknown method
