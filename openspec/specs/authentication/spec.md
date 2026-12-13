# authentication Specification

## Purpose
Authentication establishes which service account is calling the platform, using the credential
formats that Google client tooling already knows how to present.

## Requirements

### Requirement: Access tokens through the JWT-bearer grant
The platform SHALL expose an OAuth 2.0 token endpoint that exchanges an assertion signed with a
service-account key (`grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer`) for a bearer access
token valid for at most one hour.

#### Scenario: Valid assertion
- **WHEN** a client posts an unexpired assertion signed by an existing key of an enabled service
  account, with the token endpoint as audience
- **THEN** the endpoint returns `access_token`, `token_type: Bearer` and `expires_in`

#### Scenario: Assertion built by a Google auth library
- **WHEN** the assertion's audience is `https://oauth2.googleapis.com/token`, which Google's auth
  libraries write whatever the key file's token endpoint is
- **THEN** the endpoint accepts it as it does one naming the platform's own token endpoint

#### Scenario: Invalid assertion
- **WHEN** the assertion is expired, has the wrong audience, a bad signature or an unknown key
- **THEN** the endpoint answers HTTP 400 with the OAuth error `invalid_grant` and issues no token

#### Scenario: Client clock slightly ahead
- **WHEN** an otherwise valid assertion was issued up to 30 seconds in the gateway's future
- **THEN** the endpoint accepts it

### Requirement: Access tokens authenticate API calls
The gateway SHALL accept an access token it issued as `Authorization: Bearer <token>` until the
token expires, and SHALL treat the caller as the service account the token was issued to.

#### Scenario: Valid token
- **WHEN** a client calls an API method with an unexpired access token
- **THEN** the call is evaluated with the identity of the token's service account

#### Scenario: Expired or forged token
- **WHEN** a client presents an expired token or one the platform did not sign
- **THEN** the gateway answers HTTP 401 with status `UNAUTHENTICATED`

### Requirement: Self-signed service-account tokens
The gateway SHALL also accept, as a bearer credential, a JWT signed directly with a
service-account key whose issuer and subject are that service account, whose audience is the
called service endpoint, and whose lifetime does not exceed one hour.

#### Scenario: Valid self-signed token
- **WHEN** a client presents a self-signed JWT meeting those conditions
- **THEN** the call is evaluated with the identity of that service account

#### Scenario: Audience for another endpoint
- **WHEN** the JWT audience is not the endpoint being called
- **THEN** the gateway answers HTTP 401 with status `UNAUTHENTICATED`

#### Scenario: Assertion presented as a credential
- **WHEN** a client presents a token-endpoint assertion as a bearer credential on an API call
- **THEN** the gateway answers HTTP 401 with status `UNAUTHENTICATED`

### Requirement: Revocation takes effect on existing credentials
A credential SHALL stop working once the key it derives from is deleted, or its service account
is disabled or deleted, without waiting for the credential to expire.

#### Scenario: Key deleted after a token was issued
- **WHEN** a key is deleted and a client then uses an access token obtained with that key
- **THEN** the gateway answers HTTP 401 with status `UNAUTHENTICATED`

#### Scenario: Account deleted and created again
- **WHEN** a service account is deleted, an account with the same id is created, and a key or
  token of the deleted account is used
- **THEN** the credential is refused as if the key did not exist

#### Scenario: Service account disabled
- **WHEN** a service account is disabled and one of its keys is used to request a token
- **THEN** the token endpoint answers `invalid_grant`

### Requirement: Token endpoint does not disclose account existence
The token endpoint SHALL return the same error for an unknown service account, an unknown key and
a bad signature.

#### Scenario: Unknown service account
- **WHEN** an assertion names a service account that does not exist
- **THEN** the response is indistinguishable from the one for a bad signature

#### Scenario: Names that cannot exist
- **WHEN** an assertion names a project, account or key whose name is malformed
- **THEN** the response is the same `invalid_grant`, never a server error

### Requirement: Federated access tokens authenticate API calls
The gateway SHALL accept a federated access token it issued as `Authorization: Bearer <token>`
until the token expires, and SHALL treat the caller as the federated principal the token was
issued to, with the groups and attributes mapped when it was issued.

#### Scenario: Valid federated token
- **WHEN** a client calls an API method with an unexpired federated access token
- **THEN** the call is evaluated as
  `principal://iam.googleapis.com/locations/global/workforcePools/<pool>/subject/<subject>`

#### Scenario: Token of an identity provider presented directly
- **WHEN** a client presents an ID token of an identity provider as a bearer credential on an API
  call
- **THEN** the gateway answers HTTP 401 with status `UNAUTHENTICATED`

#### Scenario: Service account credentials are unaffected
- **WHEN** a client presents a service account access token or a self-signed service account
  token
- **THEN** it is accepted or refused exactly as before

### Requirement: Federated credentials stop working with their pool or provider
A federated access token SHALL stop working once its pool or its provider is disabled or deleted,
without waiting for the token to expire. A pool or a provider created again under the same id
SHALL NOT revive tokens of the deleted one.

#### Scenario: Provider disabled after a token was issued
- **WHEN** a provider is disabled and a client then uses a token obtained through it
- **THEN** the gateway answers HTTP 401 with status `UNAUTHENTICATED`

#### Scenario: Pool deleted and created again
- **WHEN** a pool is deleted, a pool with the same id is created, and a token of the deleted pool
  is used
- **THEN** the gateway answers HTTP 401 with status `UNAUTHENTICATED`

#### Scenario: Provider deleted and created again
- **WHEN** a provider is deleted, a provider with the same id is created in the same pool, and a
  token obtained through the deleted provider is used
- **THEN** the gateway answers HTTP 401 with status `UNAUTHENTICATED`

#### Scenario: Person removed at the identity provider
- **WHEN** a person is removed at the identity provider after a token was issued
- **THEN** the token works until it expires, and no new one can be obtained
