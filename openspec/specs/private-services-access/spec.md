# private-services-access Specification

## Purpose
Lets managed services such as Cloud SQL give a VPC network private addresses: global internal
ranges reserved for VPC peering, the Service Networking connection that peers the network with
a producer network, and the producer subnetworks services take from those ranges.

## Requirements

### Requirement: Global internal ranges for VPC peering
The Compute API SHALL let callers insert, get, list and delete global addresses of a project,
and replace their labels with `setLabels`, each mutation returning a global operation. A global
address SHALL have `addressType` `INTERNAL`, `purpose` `VPC_PEERING`, a `network` of the same
project and a `prefixLength` between 8 and 24, and SHALL report its `address` (the first address
of the block) and status `RESERVED`.

#### Scenario: Reserve a range with a stated address
- **WHEN** a permitted caller inserts global address `sql-range` with `purpose` `VPC_PEERING`,
  `addressType` `INTERNAL`, `address` `10.60.0.0`, `prefixLength` 16 and network `net-a`
- **THEN** an operation is returned and, once done, getting `sql-range` shows address
  `10.60.0.0`, prefix length 16, network `net-a` as a full link and status `RESERVED`

#### Scenario: Reserve a range without an address
- **WHEN** a caller inserts a global address with `prefixLength` 20 and no `address`
- **THEN** the operation completes and the address holds a `/20` block that overlaps no
  subnetwork or other range of its network and no reserved range of the installation

#### Scenario: Labels
- **WHEN** a caller calls `setLabels` on a global address with the fingerprint last read
- **THEN** the labels are replaced and the fingerprint changes

### Requirement: Global range validation
A global address SHALL be written at the network address of its block, SHALL NOT overlap a
subnetwork of its network, another global address of its network, a reserved range of the
installation or a special-purpose range, and SHALL be refused with HTTP 400 otherwise. A
network that has no free block of the requested size SHALL make the insert fail with an error
saying so.

#### Scenario: Overlap with a subnetwork
- **WHEN** a caller inserts a global address whose block overlaps a subnetwork of its network
- **THEN** the API answers HTTP 400 naming the subnetwork and creates nothing

#### Scenario: Overlap with another range
- **WHEN** a caller inserts a global address whose block overlaps another global address of the
  same network
- **THEN** the API answers HTTP 400 naming that address and creates nothing

#### Scenario: Same block on two networks
- **WHEN** two networks each get a global address `10.60.0.0/16`
- **THEN** both are created

#### Scenario: Prefix out of bounds
- **WHEN** a caller inserts a global address with `prefixLength` 28
- **THEN** the API answers HTTP 400 and creates nothing

#### Scenario: Missing network
- **WHEN** a caller inserts a global address with `purpose` `VPC_PEERING` and no `network`
- **THEN** the API answers HTTP 400 and creates nothing

### Requirement: A range a connection names cannot be deleted
The Compute API SHALL refuse, with reason `resourceInUseByAnotherResource`, to delete a global
address that a Service Networking connection lists among its reserved peering ranges.

#### Scenario: Delete a range in use
- **WHEN** a caller deletes a global address a connection names
- **THEN** the API answers HTTP 400 with reason `resourceInUseByAnotherResource` and the address
  remains

#### Scenario: Delete a free range
- **WHEN** a caller deletes a global address no connection names
- **THEN** the operation completes and a later get answers HTTP 404

### Requirement: Service Networking endpoint
The gateway SHALL serve the Service Networking v1 REST API below the `/servicenetworking/` path
prefix, with Google's paths and JSON shapes, so that the Terraform Google provider works
unmodified once its Service Networking endpoint is overridden. The only service SHALL be
`servicenetworking.googleapis.com`. Another service name SHALL be answered HTTP 404.

#### Scenario: Unknown producer service
- **WHEN** a caller creates a connection for service `example.googleapis.com`
- **THEN** the API answers HTTP 404 and creates nothing

### Requirement: Connection lifecycle
The Service Networking API SHALL let callers create, list by network, patch and delete the
connections of a network to the service, the network being named
`projects/<project number>/global/networks/<name>`. Create, patch and delete SHALL return an
operation, polled with `GET /v1/operations/{name}`, that ends `done` with a `response` or an
`error`. A connection SHALL report its `network`, `service`, `reservedPeeringRanges` and
`peering`.

#### Scenario: Connect a network
- **WHEN** a permitted caller creates a connection for network `net-a` of project number `N`
  with reserved peering range `sql-range`
- **THEN** the operation completes, and listing the connections of
  `projects/N/global/networks/net-a` returns one connection with range `sql-range` and peering
  `servicenetworking-googleapis-com`

#### Scenario: List without a network
- **WHEN** a caller lists connections without the `network` query parameter
- **THEN** the API answers HTTP 400

#### Scenario: Network not connected
- **WHEN** a caller lists the connections of a network that has none
- **THEN** the API answers an empty list

#### Scenario: Range of another network or kind
- **WHEN** a caller creates a connection whose reserved peering ranges name a global address of
  another network, or a name that is no global address of the project
- **THEN** the operation ends with an error naming the range and no connection exists

### Requirement: One connection per network and service
A network SHALL have at most one connection to the service. Creating it again with the same
ranges SHALL succeed and change nothing. Creating it again with other ranges SHALL end with an
error of status `FAILED_PRECONDITION` that tells the caller to update the connection, and SHALL
leave the connection unchanged.

#### Scenario: Create again with other ranges
- **WHEN** a network already connected with `sql-range` is connected again with `other-range`
- **THEN** the operation ends with an error of status `FAILED_PRECONDITION`, and the connection
  still lists only `sql-range`

#### Scenario: Terraform recovers by updating
- **WHEN** Terraform creates `google_service_networking_connection` with
  `update_on_creation_fail` true for a network already connected with other ranges
- **THEN** the apply succeeds and the connection lists the configured ranges

### Requirement: Changing the reserved ranges
Patching a connection with update mask `reservedPeeringRanges` SHALL replace its ranges. Adding
ranges SHALL always be allowed. Removing a range SHALL require `force` true, and SHALL be refused
with status `FAILED_PRECONDITION` while a producer subnetwork holds a block of that range.

#### Scenario: Add a range
- **WHEN** a caller patches a connection from `[sql-range]` to `[sql-range, more-range]`
- **THEN** the operation completes and the network reaches both ranges through the peering

#### Scenario: Remove a range without force
- **WHEN** a caller patches a connection to drop a range and does not set `force`
- **THEN** the operation ends with an error of status `FAILED_PRECONDITION` and the connection is
  unchanged

#### Scenario: Remove a range a producer uses
- **WHEN** a caller patches a connection with `force` true to drop a range that holds a producer
  subnetwork
- **THEN** the operation ends with an error of status `FAILED_PRECONDITION` and the connection is
  unchanged

### Requirement: Deleting a connection
`deleteConnection` with the network as `consumerNetwork` SHALL remove the connection and its
peering. It SHALL end with an error of status `FAILED_PRECONDITION` saying producer services
still use the connection while any producer subnetwork remains.

#### Scenario: Delete an unused connection
- **WHEN** a caller deletes a connection that holds no producer subnetwork
- **THEN** the operation completes, the network lists no connection and no longer reports the
  peering, and the network can be deleted once nothing else depends on it

#### Scenario: Delete a connection in use
- **WHEN** a caller deletes a connection while a producer subnetwork exists on it
- **THEN** the operation ends with an error of status `FAILED_PRECONDITION` and the connection
  remains

### Requirement: The connection's peering carries traffic between the network and its ranges
While a connection exists, workloads on the network's subnetworks SHALL reach addresses of
producer subnetworks within the connection's ranges, and those producer workloads SHALL reach
the network's subnetworks, whatever Cloud NAT covers. Producer workloads SHALL NOT use the
network's NAT or default route. Workloads of any other network, of the same project or another
one, SHALL NOT reach the producer subnetworks of the connection.

#### Scenario: Network to producer and back
- **WHEN** a workload on a subnetwork of `net-a` connects to a workload on a producer subnetwork
  of `net-a`'s connection
- **THEN** the connection succeeds, and the producer workload sees the workload's own address as
  the source

#### Scenario: Subnetwork outside the NAT
- **WHEN** a Cloud NAT covers only some subnetworks of `net-a`, and a workload on an uncovered
  subnetwork connects to a producer workload
- **THEN** the connection succeeds

#### Scenario: Another network
- **WHEN** a workload on another network, holding a subnetwork with the same range as
  `net-a`'s, connects to the address of a producer workload of `net-a`'s connection
- **THEN** the connection does not succeed

### Requirement: Producer subnetworks
The platform SHALL let a managed service it implements take, for a connection, a block of a
given prefix length in a region, from any of the connection's ranges or from one named range,
overlapping no other block of the connection. Each block SHALL become a subnetwork of the
producer side that the service's workloads attach to, and SHALL be released with the service
resource that took it. When no range has room, the request SHALL fail saying the ranges are
exhausted.

#### Scenario: Block from a named range
- **WHEN** a service takes a `/24` from range `sql-range` of a connection
- **THEN** it gets a `/24` inside `sql-range` that no other block of the connection overlaps

#### Scenario: Ranges exhausted
- **WHEN** a service asks for a `/24` and every range of the connection is full
- **THEN** the request fails saying the reserved ranges are exhausted, and nothing is attached

#### Scenario: Release
- **WHEN** the service resource that took a block is deleted
- **THEN** the block is free again and, if it was the last one, the connection can be deleted

### Requirement: Private services access requires the network backend
Without the network backend, the Compute API SHALL answer calls on global addresses, and the
Service Networking API SHALL answer every call, with status `UNIMPLEMENTED` naming the missing
backend.

#### Scenario: No network backend
- **WHEN** a caller creates a connection on an installation without the network backend
- **THEN** the API answers HTTP 501 naming the missing backend

### Requirement: Private services access is isolated per project
A global address and a connection SHALL be reachable through the API only through the project
that holds the network. A connection SHALL name only global addresses of that project. A network
named by the number of a project the caller cannot read SHALL be answered as a missing project.

#### Scenario: Network of another project
- **WHEN** a caller without permissions on project B lists the connections of a network of
  project B
- **THEN** the API answers HTTP 403, the same as for a project that does not exist

### Requirement: Backend objects follow their connection
Everything the platform creates in the cluster for a connection or a producer subnetwork SHALL
be labelled with its project and resource, SHALL be removed when that resource, its network or
its project is deleted, and SHALL never be adopted from an object the platform did not create for
that same resource.

#### Scenario: Project deleted
- **WHEN** a project whose network holds a connection is deleted
- **THEN** the connection's producer side and its peering entries no longer exist in the cluster
