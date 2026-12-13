# Spec Delta

## ADDED Requirements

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
