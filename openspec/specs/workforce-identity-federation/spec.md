# workforce-identity-federation Specification

## Purpose
Workforce identity federation lets people call the platform as themselves: an identity issued by
the organisation's OpenID Connect provider is exchanged for a short-lived platform credential,
through the resources and endpoints Google Cloud uses for it.

## Requirements

### Requirement: Workforce pool lifecycle
The IAM API SHALL let a permitted caller create, get, list, update and delete workforce pools at
`locations/global`, under the organization of the installation, with a caller-chosen id, a
display name, a description, a disabled flag and a session duration. Mutations SHALL answer a
long-running operation that is already done.

#### Scenario: Create a pool with gcloud
- **WHEN** a permitted caller runs `gcloud iam workforce-pools create people --location=global
  --organization=<the installation's organization>`
- **THEN** the command succeeds and describing the pool shows its name
  `locations/global/workforcePools/people`, its parent and state `ACTIVE`

#### Scenario: Another organization
- **WHEN** a pool is created or listed with a parent other than the installation's organization
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

#### Scenario: Duplicate or invalid id
- **WHEN** a pool is created with an id already in use, or one that breaks Google's id rules
- **THEN** the API answers `ALREADY_EXISTS` for the first and `INVALID_ARGUMENT` for the second

#### Scenario: Delete a pool
- **WHEN** a pool is deleted
- **THEN** it and its providers are gone at once, and a later get answers `NOT_FOUND`

#### Scenario: Undelete
- **WHEN** a caller calls `undelete` on a pool or a provider
- **THEN** the API answers HTTP 501 with status `UNIMPLEMENTED`

### Requirement: OIDC provider lifecycle
The IAM API SHALL let a permitted caller create, get, list, update and delete OIDC providers of a
pool, each with an issuer, a client id, an attribute mapping, optional inline signing keys, a
web sign-in configuration and a disabled flag.

#### Scenario: Create a provider with gcloud
- **WHEN** a permitted caller runs `gcloud iam workforce-pools providers create-oidc` with an
  issuer, a client id and the mapping `google.subject=assertion.sub`
- **THEN** the command succeeds and describing the provider shows those values

#### Scenario: Provider kinds and options that are not served
- **WHEN** a provider is created as SAML, with an attribute condition, or with a client secret
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`, naming the field

#### Scenario: Pool that does not exist
- **WHEN** a provider is created in a pool that does not exist
- **THEN** the API answers HTTP 404 with status `NOT_FOUND`

### Requirement: Attribute mapping
A provider's attribute mapping SHALL map `google.subject`, and optionally `google.groups`,
`google.display_name` and `attribute.<name>` keys, each to one claim of the ID token written
`assertion.<claim>`. `google.subject` SHALL be required. Any other key or expression SHALL be
refused when the provider is written.

#### Scenario: Subject and groups
- **WHEN** a provider maps `google.subject=assertion.sub` and `google.groups=assertion.groups`
- **THEN** a token whose claims are `sub: "alice"` and `groups: ["admins", "dev"]` yields subject
  `alice` and groups `admins` and `dev`

#### Scenario: Expression beyond a claim
- **WHEN** a mapping value is anything other than `assertion.<claim>`, such as a CEL expression
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

#### Scenario: Mapping without a subject
- **WHEN** a mapping has no `google.subject` key
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`

### Requirement: Pools and providers declared at installation are read-only
A pool that the installation declares, and every provider of such a pool, SHALL be readable
through the API like any other, and SHALL NOT be created, updated or deleted through it.

#### Scenario: Deleting a declared pool
- **WHEN** a permitted caller deletes a pool that the installation declares
- **THEN** the API answers HTTP 400 with status `FAILED_PRECONDITION` and the pool is unchanged

#### Scenario: Provider added to a declared pool
- **WHEN** a permitted caller creates a provider in a pool that the installation declares
- **THEN** the API answers HTTP 400 with status `FAILED_PRECONDITION`

#### Scenario: Provider of a declared pool changed
- **WHEN** a permitted caller updates or deletes a provider of a pool that the installation
  declares
- **THEN** the API answers HTTP 400 with status `FAILED_PRECONDITION` and the provider is
  unchanged

### Requirement: Token exchange
The platform SHALL serve `POST /sts/v1/token`, without a bearer credential, exchanging an ID
token issued by an enabled provider of an enabled pool for a platform access token, with Google's
token-exchange parameters sent as a form or as JSON. The token SHALL be valid for the pool's
session duration, one hour by default.

#### Scenario: Valid ID token
- **WHEN** a client posts grant type `urn:ietf:params:oauth:grant-type:token-exchange`, the
  provider's resource name as `audience`, and an unexpired ID token that the provider's issuer
  signed for the provider's client id
- **THEN** the answer holds `access_token`, `issued_token_type`
  `urn:ietf:params:oauth:token-type:access_token`, `token_type` `Bearer` and `expires_in`

#### Scenario: Token that does not verify
- **WHEN** the ID token is expired, signed by another key, issued by another issuer or meant for
  another client
- **THEN** the endpoint answers HTTP 400 with the OAuth error `invalid_grant` and issues no token

#### Scenario: Unknown or disabled pool or provider
- **WHEN** the audience names a pool or a provider that does not exist or is disabled
- **THEN** the answer is the same `invalid_grant`, indistinguishable from a token that does not
  verify

#### Scenario: Subject that cannot be used
- **WHEN** the mapped subject is missing, empty or longer than 127 bytes, or the token maps to
  more than 100 groups
- **THEN** the endpoint answers `invalid_grant`

#### Scenario: Unsupported request
- **WHEN** the grant type, the subject token type or the requested token type is not one the
  endpoint serves, or the audience is not a workforce pool provider
- **THEN** the endpoint answers HTTP 400 with `unsupported_grant_type` for the first and
  `invalid_request` for the others

#### Scenario: Options of Google's client libraries
- **WHEN** the request carries `scope` and `options` with a `userProject`, as Google's libraries
  send for a workforce credential configuration
- **THEN** they are accepted and do not change the answer

### Requirement: Provider keys
The platform SHALL verify an ID token with the provider's inline signing keys when it has some,
and otherwise with the keys published by its issuer, fetched and cached by the gateway. Keys
SHALL be fetched only from an issuer the installation allows. Cached keys SHALL NOT verify a
token more than a maximum key age (24 hours) after their last successful fetch.

#### Scenario: Issuer rotates its keys
- **WHEN** the issuer starts signing with a key the gateway has not seen
- **THEN** the gateway fetches the published keys again and the exchange succeeds

#### Scenario: Provider of an issuer that is not allowed
- **WHEN** a provider is created without inline keys for an issuer the installation does not
  allow
- **THEN** the API answers HTTP 400 with status `INVALID_ARGUMENT`, saying that inline keys are
  required for that issuer

#### Scenario: Issuer unreachable
- **WHEN** the keys cannot be fetched during an exchange
- **THEN** the endpoint answers HTTP 503 and the failure is logged without the token

#### Scenario: Issuer withdraws a key
- **WHEN** the issuer stops publishing a key the gateway holds
- **THEN** tokens signed with that key stop being accepted once the keys have been fetched
  again after their lifetime has passed, without a restart

#### Scenario: Issuer changes a key under the same key id
- **WHEN** the issuer replaces the key material published under a key id the gateway holds
- **THEN** tokens signed with the new key are accepted after a refresh, without a restart

#### Scenario: Issuer slow while its keys are cached
- **WHEN** the issuer answers slowly or not at all, and a token signed with a key the gateway
  already holds, fetched less than the maximum key age ago, is exchanged
- **THEN** the exchange succeeds without waiting for the issuer

#### Scenario: Issuer unreachable for longer than the maximum key age
- **WHEN** the keys could not be fetched for longer than the maximum key age
- **THEN** exchanges through the issuer's providers answer HTTP 503 until a fetch succeeds, even
  for a token signed with a key the gateway holds

### Requirement: Token introspection
The platform SHALL serve `POST /sts/v1/introspect`, without a bearer credential, answering for a
valid federated access token that it is active, with its principal as `username` and its expiry,
and answering only that it is not active for anything else.

#### Scenario: Active token
- **WHEN** a client posts a federated access token that is still valid
- **THEN** the answer holds `active: true`, `username` with the principal identifier and `exp`

#### Scenario: Anything else
- **WHEN** the posted token is expired, forged, revoked or not a platform token
- **THEN** the answer is `{"active": false}` with HTTP 200

### Requirement: gcloud signs in with a workforce credential configuration
A workforce credential configuration whose token and introspection addresses are the platform's
SHALL let the unmodified `gcloud` authenticate with `gcloud auth login --cred-file` and call the
API as the federated principal.

#### Scenario: Credential file
- **WHEN** a person logs in with a credential configuration reading an ID token from a file, and
  lists the projects
- **THEN** `gcloud` shows the projects that person may get
