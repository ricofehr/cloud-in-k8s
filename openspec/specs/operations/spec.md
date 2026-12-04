# operations Specification

## Purpose
Long-running operations let clients start an asynchronous change and poll for its outcome in the
same way they do against Google Cloud.

## Requirements

### Requirement: Asynchronous methods return an operation
A method that Google models as long-running SHALL return an `Operation` resource with a `name`
and a `done` flag, in the shape of the Google API the method belongs to.

#### Scenario: Starting an asynchronous change
- **WHEN** a client calls an asynchronous method such as project creation
- **THEN** the response is an `Operation` whose `name` can be polled

### Requirement: Operations can be polled to completion
The service that issued an operation SHALL expose it for retrieval by name; `done` SHALL become
`true` once the change has been applied or has failed, and a finished operation SHALL carry either
the resulting resource in `response` or a Google-style `error`.

#### Scenario: Change applied
- **WHEN** a client polls the operation after the target resource became ready
- **THEN** the operation has `done: true` and `response` holds the resource

#### Scenario: Change still in progress
- **WHEN** a client polls the operation before the target resource is ready
- **THEN** the operation has `done: false` and neither `response` nor `error`

#### Scenario: Change failed
- **WHEN** the platform could not apply the change
- **THEN** the operation has `done: true` and an `error` with a canonical status code and a message

#### Scenario: Deletion completed
- **WHEN** a client polls a delete operation after the resource is gone
- **THEN** the operation has `done: true` and no `error`

### Requirement: Operations are protected like their target
Retrieving an operation SHALL require the caller to be allowed to read the resource it targets.

#### Scenario: Caller without access to the target
- **WHEN** a caller polls an operation that targets a resource it may not read
- **THEN** the gateway answers HTTP 403 with status `PERMISSION_DENIED`

#### Scenario: Unknown operation name
- **WHEN** a caller polls an operation name the platform did not issue
- **THEN** the gateway answers HTTP 404 with status `NOT_FOUND`
