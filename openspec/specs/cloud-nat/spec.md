# cloud-nat Specification

## Purpose
Cloud NAT gives the workloads of a VPC network, which have no external address of their own,
outbound access to networks outside the platform. It is configured on a Cloud Router.

## Requirements

### Requirement: Router lifecycle
The Compute API SHALL let callers insert, get, list, patch, update and delete routers in a
region, each belonging to one network. Every mutation SHALL return a regional operation. A router
SHALL return its `nats` as written, including the values clients set for ports and timeouts.

#### Scenario: Create a router
- **WHEN** a permitted caller inserts router `router-a` in network `net-a`, region `us-central1`
- **THEN** once the operation is done, getting `router-a` shows the network and no NAT

#### Scenario: Add a NAT by patching
- **WHEN** a caller patches the router with a `nats` list holding one more configuration
- **THEN** once the operation is done, getting the router shows that configuration

#### Scenario: Delete a router
- **WHEN** a permitted caller deletes a router
- **THEN** its NAT configurations stop applying and a later get answers HTTP 404

### Requirement: Outbound access through NAT
Once a NAT configuration is in force, workloads on the subnetworks it covers that hold no external
IP of their own SHALL reach addresses outside the platform, their connections leaving from an
address the platform allocated to that NAT. The router status method SHALL report that address
under `natStatus[].autoAllocatedNatIps`.

#### Scenario: Workload reaches an outside address
- **WHEN** a NAT covers the subnetwork of a workload and the workload opens a connection to an
  address outside the platform
- **THEN** the connection succeeds and its source, seen from outside, is the NAT's address

#### Scenario: Allocated address is reported
- **WHEN** a caller requests the status of a router whose NAT is in force
- **THEN** the response names the NAT and the address its connections leave from

#### Scenario: Network without NAT
- **WHEN** a workload without an external IP on a network without NAT opens a connection to an
  outside address
- **THEN** the connection does not succeed

#### Scenario: NAT removed
- **WHEN** the NAT configuration is removed and the operation is done
- **THEN** new connections to outside addresses from workloads without an external IP do not
  succeed

#### Scenario: Instance with its own external IP
- **WHEN** a NAT covers the subnetwork of an instance that holds an external IP, and the instance
  opens a connection to an outside address
- **THEN** the connection leaves from the instance's external IP, not from the NAT's address

### Requirement: Subnetworks covered by a NAT
A NAT configuration SHALL cover either every subnetwork of the router's network in the router's
region (`ALL_SUBNETWORKS_ALL_IP_RANGES`) or the subnetworks it lists (`LIST_OF_SUBNETWORKS`), and
a subnetwork added to the network later SHALL be covered in the first case without a further
call.

#### Scenario: Listed subnetworks only
- **WHEN** a NAT lists subnetwork `sub-a` and the network also holds `sub-b`
- **THEN** workloads on `sub-a` reach outside addresses and workloads on `sub-b` do not, while
  `sub-a` and `sub-b` still reach one another

#### Scenario: Subnetwork created after the NAT
- **WHEN** a NAT covers all subnetworks and a new subnetwork is created in its region
- **THEN** workloads on the new subnetwork reach outside addresses

### Requirement: NAT does not open inbound access
A NAT SHALL NOT make any workload reachable from outside the platform.

#### Scenario: Connection from outside
- **WHEN** a host outside the platform opens a connection to the NAT's address
- **THEN** no workload receives it

### Requirement: One NAT per network
A network SHALL hold at most one NAT configuration across all its routers.

#### Scenario: Second NAT on the same network
- **WHEN** a caller adds a NAT to a router of a network that already has one
- **THEN** the API answers HTTP 400 and names the existing NAT

#### Scenario: Two NATs written at the same moment
- **WHEN** two calls made at once each add a NAT to a different router of one network
- **THEN** the NAT of the router created first takes effect and the other operation completes
  with an error naming it

### Requirement: NAT needs an external network on the cluster
Where the installation names no external network, or it has no free address, the operation
adding a NAT SHALL complete with an error saying so, and the router SHALL remain without effect
on traffic.

#### Scenario: Installation without an external network
- **WHEN** a caller adds a NAT on an installation that names no external network
- **THEN** the operation is done with an error of status `FAILED_PRECONDITION`

### Requirement: Unsupported router features are refused
The Compute API SHALL refuse, naming the feature, a router that asks for something the platform
does not implement: BGP peers and interfaces, manually assigned NAT addresses, NAT rules, NAT
logging, and NAT types other than public.

#### Scenario: Manual NAT addresses
- **WHEN** a caller adds a NAT with `natIpAllocateOption` `MANUAL_ONLY`
- **THEN** the API answers HTTP 501 with status `UNIMPLEMENTED` and names the option

### Requirement: NAT and external addresses of a network coexist
Adding, removing or changing the NAT of a network SHALL NOT change the external IPs of its
instances nor interrupt their inbound access, and giving or taking an external IP from an
instance SHALL NOT change the NAT's address.

#### Scenario: NAT removed from a network with external addresses
- **WHEN** the NAT of a network is removed while an instance of that network holds an external IP
- **THEN** the instance keeps the same `natIP` and stays reachable through it as its firewall
  rules allow

#### Scenario: External address added next to a NAT
- **WHEN** an access configuration is added to an instance of a network whose NAT is in force
- **THEN** the router status reports the same NAT address as before
