## MODIFIED Requirements

### Requirement: Network lifecycle
The Compute API SHALL let callers insert, get, list and delete VPC networks of a project.
Insertion and deletion SHALL return a global operation. A network SHALL report
`autoCreateSubnetworks`, its `routingConfig.routingMode`, its `mtu`, the `subnetworks` it
holds and, under `peerings`, the peering of its Service Networking connection, if it has one.

#### Scenario: Create a custom mode network
- **WHEN** a permitted caller inserts network `net-a` with `autoCreateSubnetworks` false
- **THEN** an operation is returned and, once done, getting `net-a` shows no subnetworks

#### Scenario: Defaults
- **WHEN** a network is inserted without routing mode or MTU
- **THEN** it reports routing mode `REGIONAL` and MTU 1460

#### Scenario: Delete a network
- **WHEN** a permitted caller deletes a network nothing depends on
- **THEN** the operation completes and a later get answers HTTP 404

#### Scenario: Peering of a connected network
- **WHEN** a caller gets a network that has a Service Networking connection
- **THEN** `peerings` holds one entry named `servicenetworking-googleapis-com` with state
  `ACTIVE`, `exchangeSubnetRoutes` true, custom route import and export false, and a `network`
  link to the producer side

### Requirement: Subnetwork range validation
A subnetwork range SHALL be an IPv4 CIDR block between `/8` and `/29` written at its network
address, SHALL NOT overlap another subnetwork of the same network, SHALL NOT overlap a global
address reserved for VPC peering on the same network, and SHALL NOT overlap the ranges the
installation reserves for the cluster itself.

#### Scenario: Overlap within a network
- **WHEN** a caller inserts a subnetwork whose range overlaps another subnetwork of the same
  network
- **THEN** the API answers HTTP 400 and creates nothing

#### Scenario: Overlap with a peering range
- **WHEN** a caller inserts a subnetwork whose range overlaps a global address with `purpose`
  `VPC_PEERING` of the same network
- **THEN** the API answers HTTP 400 naming the global address and creates nothing

#### Scenario: Range reserved by the cluster
- **WHEN** a caller inserts a subnetwork whose range overlaps a reserved range of the
  installation
- **THEN** the API answers HTTP 400 and names the reserved range

#### Scenario: Special-purpose range
- **WHEN** the range overlaps `0.0.0.0/8`, `127.0.0.0/8`, `169.254.0.0/16`, `224.0.0.0/4` or
  `240.0.0.0/4`
- **THEN** the API answers HTTP 400 and names the special-purpose range

#### Scenario: Range of the external network
- **WHEN** a subnetwork is inserted with a range that overlaps the installation's external
  network
- **THEN** its operation completes with an error naming the external network

#### Scenario: Malformed or unsupported range
- **WHEN** the range is not a valid IPv4 CIDR block, has host bits set, is smaller than `/29`, or
  is an IPv6 block
- **THEN** the API answers HTTP 400

### Requirement: Dependent resources block deletion
The Compute API SHALL refuse to delete a network that still holds subnetworks it did not create
itself, firewall rules, routers, global addresses or a Service Networking connection, and a
subnetwork that a Cloud NAT configuration names, that hosts the gateway its network's NAT and
external addresses go through, or that still has workloads attached.

#### Scenario: Network with a firewall rule
- **WHEN** a caller deletes a network that a firewall rule belongs to
- **THEN** the API answers HTTP 400 with reason `resourceInUseByAnotherResource` and the network
  remains

#### Scenario: Network with a connection
- **WHEN** a caller deletes a network that has a Service Networking connection
- **THEN** the API answers HTTP 400 with reason `resourceInUseByAnotherResource` naming the
  peering, and the network remains

#### Scenario: Project deletion
- **WHEN** a project holding networks, subnetworks, firewall rules, routers, global addresses
  and connections is deleted
- **THEN** all of them and everything the platform created in the cluster for them are removed

#### Scenario: Subnetwork hosting the gateway
- **WHEN** a caller deletes the subnetwork hosting the gateway of a network whose instances hold
  external IPs
- **THEN** the API answers HTTP 400 with reason `resourceInUseByAnotherResource` saying the
  subnetwork hosts the network's external gateway, and the subnetwork remains

### Requirement: Unsupported network features are refused
The Compute API SHALL refuse, naming the feature, a network or subnetwork that asks for
something the platform does not implement: `GLOBAL` routing mode, IPv6 or dual stack, secondary
ranges, Private Google Access, flow logs, a `purpose` other than `PRIVATE`, range expansion,
switching a network to custom mode, peerings stated at insertion, peering between networks
(`addPeering`) and changes to a peering (`updatePeering`).

#### Scenario: Secondary ranges
- **WHEN** a caller inserts a subnetwork with `secondaryIpRanges`
- **THEN** the API answers HTTP 501 with status `UNIMPLEMENTED` and names secondary ranges

#### Scenario: Peering between networks
- **WHEN** a caller calls `addPeering` on a network
- **THEN** the API answers HTTP 501 with status `UNIMPLEMENTED` naming VPC peering

#### Scenario: Custom route exchange
- **WHEN** a caller calls `updatePeering` on the peering `servicenetworking-googleapis-com`
- **THEN** the API answers HTTP 501 with status `UNIMPLEMENTED` naming custom route exchange

## ADDED Requirements

### Requirement: Removing the Service Networking peering
`removePeering` on a network, naming the peering `servicenetworking-googleapis-com`, SHALL
return a global operation that removes the network's Service Networking connection and its
peering, under the same condition as `deleteConnection`: while a producer subnetwork remains it
SHALL be refused at once with HTTP 400, status `FAILED_PRECONDITION` and the message
`deleteConnection` uses. A peering name the network does not have SHALL be
answered HTTP 400.

#### Scenario: Remove the peering of an unused connection
- **WHEN** a caller removes the peering `servicenetworking-googleapis-com` of a network whose
  connection holds no producer subnetwork
- **THEN** the operation completes, the network reports no peering, and listing its connections
  returns none

#### Scenario: Remove the peering of a connection in use
- **WHEN** a caller removes the peering `servicenetworking-googleapis-com` while a producer
  subnetwork exists on the connection
- **THEN** the API answers HTTP 400 and the connection and its peering remain

#### Scenario: Unknown peering
- **WHEN** a caller removes a peering the network does not have
- **THEN** the API answers HTTP 400 and the network is unchanged
