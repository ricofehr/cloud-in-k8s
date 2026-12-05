# Spec Delta

## MODIFIED Requirements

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
