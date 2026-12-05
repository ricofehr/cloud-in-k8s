# operations Specification

## Purpose
Long-running operations let clients start an asynchronous change and poll for its outcome in the
same way they do against Google Cloud.

## Requirements

### Requirement: Asynchronous methods return an operation
A method that Google models as long-running SHALL return an `Operation` resource in the shape of
the Google API the method belongs to: a `name` and a `done` flag for Resource Manager; for
Compute a `name`, a `status` of `RUNNING` or `DONE`, the `operationType`, a `targetLink`, a
`selfLink`, the `region` of a regional operation and the `zone` of a zonal operation.

#### Scenario: Starting an asynchronous change
- **WHEN** a client calls an asynchronous method such as project creation
- **THEN** the response is an `Operation` whose `name` can be polled

#### Scenario: Starting a Compute change
- **WHEN** a client inserts a subnetwork
- **THEN** the response is a regional Compute operation with `operationType` `insert`, a
  `targetLink` to the subnetwork and a `selfLink` at which it can be polled

#### Scenario: Starting a zonal Compute change
- **WHEN** a client inserts a disk in zone `us-central1-a`
- **THEN** the response is a zonal Compute operation with `operationType` `insert`, a `zone` link,
  a `targetLink` to the disk and a `selfLink` below `zones/us-central1-a/operations/`

### Requirement: Operations can be polled to completion
The service that issued an operation SHALL expose it for retrieval by name; it SHALL be reported
finished once the change has been applied or has failed. A finished operation SHALL carry a
Google-style `error` when the change failed and, in APIs whose operations embed their result, the
resulting resource in `response`.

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

#### Scenario: Compute change applied
- **WHEN** a client polls a Compute operation after the change is in force
- **THEN** the operation has `status` `DONE`, `progress` 100 and no `error`

#### Scenario: Compute change failed
- **WHEN** the platform could not apply a Compute change
- **THEN** the operation has `status` `DONE`, an `error.errors` entry with a code and a message,
  and an `httpErrorStatusCode`

### Requirement: Operations are protected like their target
Retrieving an operation SHALL require the caller to be allowed to read the resource it targets.

#### Scenario: Caller without access to the target
- **WHEN** a caller polls an operation that targets a resource it may not read
- **THEN** the gateway answers HTTP 403 with status `PERMISSION_DENIED`

#### Scenario: Unknown operation name
- **WHEN** a caller polls an operation name the platform did not issue
- **THEN** the gateway answers HTTP 404 with status `NOT_FOUND`

### Requirement: Operations track updates
An operation returned by a method that changes an existing resource SHALL be finished only once
that particular change is in force, not merely because the resource was ready before the change.

#### Scenario: Update still being applied
- **WHEN** a client patches a firewall rule and polls the operation before the new version is in
  force
- **THEN** the operation has `status` `RUNNING`

#### Scenario: Later update supersedes
- **WHEN** a resource is changed again before the operation of an earlier change was polled
- **THEN** the earlier operation is reported finished once the later change is in force

### Requirement: Compute operations can be waited on
The Compute API SHALL expose a `wait` method on global and regional operations that answers as
soon as the operation is finished and otherwise after a bounded delay with the operation still
running.

#### Scenario: Wait returns on completion
- **WHEN** a client waits on an operation that finishes two seconds later
- **THEN** the call returns about two seconds later with `status` `DONE`

#### Scenario: Caller with many waits at once
- **WHEN** a caller already has eight wait calls held and makes one more
- **THEN** that call is answered after a short delay with the current state instead of being held

#### Scenario: Wait on a slow operation
- **WHEN** a client waits on an operation that does not finish within the bound
- **THEN** the call returns with `status` `RUNNING` and the client may wait again

### Requirement: Operations are addressed in their scope
A Compute operation SHALL be retrievable only at the scope it was issued in, global, the region
of its target or the zone of its target, within the project of its target.

#### Scenario: Regional operation requested as global
- **WHEN** a client requests a regional operation through the global operations path
- **THEN** the API answers HTTP 404

#### Scenario: Zonal operation requested in another zone
- **WHEN** a client requests the operation of a disk of zone `us-central1-a` through the
  operations path of another zone
- **THEN** the API answers HTTP 404

#### Scenario: Zonal operation waited on
- **WHEN** a client waits on a zonal operation through `zones/<zone>/operations/<name>/wait`
- **THEN** the call returns once the operation is `DONE`, under the same bounds as other Compute
  waits
