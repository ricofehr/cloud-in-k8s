# addresses Specification

## Purpose
Static external addresses are regional IP addresses a project reserves from the cluster's
external network and keeps across the instances that use them, as Compute Engine's `addresses`.

## Requirements

### Requirement: Address lifecycle
The Compute API SHALL let callers insert, get, list and delete external addresses in a region,
list them per region with the aggregated list, and replace their labels with `setLabels` and the
fingerprint last read. Every mutation SHALL return a regional operation.

#### Scenario: Reserve an address
- **WHEN** a permitted caller inserts address `web` in region `us-central1` without stating an IP
- **THEN** once the operation is done, getting `web` shows `addressType` `EXTERNAL`, status
  `RESERVED`, an `address` from the cluster's external network and no user

#### Scenario: Aggregated list
- **WHEN** a caller runs `gcloud compute addresses list` in a project holding one address
- **THEN** the address is listed under its region

#### Scenario: Labels with a stale fingerprint
- **WHEN** a caller sets the labels of an address with a fingerprint that is no longer current
- **THEN** the API answers HTTP 412 and the labels are unchanged

#### Scenario: Delete a reserved address
- **WHEN** a permitted caller deletes a `RESERVED` address
- **THEN** once the operation is done a later get answers HTTP 404 and the IP returns to the
  external network

### Requirement: Address status follows its use
An address SHALL be `RESERVING` until its IP is held, `RESERVED` while no instance uses it, and
`IN_USE` while an instance names it as `natIP`, listing that instance under `users`. It SHALL
keep the same IP for its whole life.

#### Scenario: Address used by an instance
- **WHEN** an instance is created with `natIP` set to the IP of address `web`
- **THEN** once the operation is done, `web` is `IN_USE` and its `users` holds the instance's URL

#### Scenario: Instance deleted
- **WHEN** the instance using address `web` is deleted
- **THEN** once the operation is done, `web` is `RESERVED`, with no user and the same IP

#### Scenario: Instance stopped
- **WHEN** the instance using address `web` is stopped
- **THEN** `web` stays `IN_USE` and the instance keeps it as `natIP`

### Requirement: An address in use cannot be deleted
The Compute API SHALL refuse to delete an address an instance uses.

#### Scenario: Delete an address in use
- **WHEN** a caller deletes an `IN_USE` address
- **THEN** the API answers HTTP 400 with reason `resourceInUseByAnotherResource` naming the
  instance, and the address remains

### Requirement: Addresses need an external network
Where the installation names no external network, or it has no free address, the operation
reserving an address SHALL complete with an error of status `FAILED_PRECONDITION` saying so, and
no IP SHALL be held for it. Without the network backend, address calls SHALL answer
`UNIMPLEMENTED` naming the missing backend.

#### Scenario: External network exhausted
- **WHEN** a caller inserts an address while every IP of the external network is taken
- **THEN** the operation is done with an error of status `FAILED_PRECONDITION` naming the
  external network

#### Scenario: No network backend
- **WHEN** a caller inserts an address on an installation without the network backend
- **THEN** the API answers HTTP 501 naming the missing backend

### Requirement: Unsupported address features are refused
The Compute API SHALL answer `UNIMPLEMENTED`, naming the feature, to a regional address of type
`INTERNAL`, one that states its IP, a `purpose`, a subnetwork or network, IPv6, and to a global
address other than an `INTERNAL` one with `purpose` `VPC_PEERING`, which private services access
serves; it SHALL store and return `networkTier` without acting on it.

#### Scenario: Internal address
- **WHEN** a caller inserts a regional address with `addressType` `INTERNAL`
- **THEN** the API answers HTTP 501 and creates nothing

#### Scenario: Address stating its IP
- **WHEN** a caller inserts a regional address whose `address` field holds an IP
- **THEN** the API answers HTTP 501 naming the promotion of an address, and creates nothing

#### Scenario: Global address
- **WHEN** a caller inserts a global address of type `EXTERNAL`
- **THEN** the API answers HTTP 501 and creates nothing

#### Scenario: Global address for Private Service Connect
- **WHEN** a caller inserts a global address with `purpose` `PRIVATE_SERVICE_CONNECT`
- **THEN** the API answers HTTP 501 naming Private Service Connect, and creates nothing

### Requirement: Addresses are isolated per project
An address SHALL be reachable through the API only through the project that holds it, and only
instances of that project SHALL use it.

#### Scenario: Address of another project
- **WHEN** an instance of project A states as `natIP` the IP of an address of project B
- **THEN** the API answers HTTP 400 and creates nothing

### Requirement: Backend objects follow their address
Everything the platform creates in the cluster for an address SHALL be labelled with its project
and address, SHALL be removed when the address or its project is deleted, and SHALL never be
adopted from an object the platform did not create for that same address.

#### Scenario: Project deleted
- **WHEN** a project holding reserved addresses is deleted
- **THEN** their IPs return to the external network and no object carrying the project's label
  remains
