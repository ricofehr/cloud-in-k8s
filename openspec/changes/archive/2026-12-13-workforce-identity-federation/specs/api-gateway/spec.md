# Spec Delta

## ADDED Requirements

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
