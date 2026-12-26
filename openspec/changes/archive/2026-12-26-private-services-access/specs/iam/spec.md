## MODIFIED Requirements

### Requirement: Compute networking roles
The predefined role catalogue SHALL include `roles/compute.networkAdmin` (networks, subnetworks,
routers, addresses, global addresses and the removal of peerings, firewall rules read-only),
`roles/compute.securityAdmin` (firewall rules, networks read-only) and
`roles/compute.networkViewer` (read-only on all of them), and `roles/owner`, `roles/editor` and
`roles/viewer` SHALL include the Compute networking permissions matching their level.

#### Scenario: Network administrator cannot change firewall rules
- **WHEN** a service account bound only to `roles/compute.networkAdmin` creates a network, then
  a firewall rule in it
- **THEN** the network is created and the firewall rule is answered HTTP 403

#### Scenario: Security administrator manages firewall rules only
- **WHEN** a service account bound only to `roles/compute.securityAdmin` creates a firewall rule
  in an existing network, then a subnetwork
- **THEN** the firewall rule is created and the subnetwork is answered HTTP 403

#### Scenario: Network viewer reads only
- **WHEN** a service account bound only to `roles/compute.networkViewer` lists networks, then
  deletes one
- **THEN** the list succeeds and the deletion is answered HTTP 403

#### Scenario: Network administrator reserves addresses
- **WHEN** a service account bound only to `roles/compute.networkAdmin` inserts an address, and a
  service account bound only to `roles/compute.networkViewer` deletes it
- **THEN** the address is created and the deletion is answered HTTP 403

#### Scenario: Network administrator reserves a peering range
- **WHEN** a service account bound only to `roles/compute.networkAdmin` inserts a global address
  for VPC peering, then creates a Service Networking connection
- **THEN** the global address is created and the connection is answered HTTP 403

## ADDED Requirements

### Requirement: Service Networking permissions and role
Creating and patching a connection SHALL require `servicenetworking.services.addPeering` and
`compute.globalAddresses.use`, listing connections `servicenetworking.services.get`, and deleting
one `servicenetworking.services.deleteConnection`, on the project of the network. The catalogue
SHALL include `roles/servicenetworking.networksAdmin` with the three Service Networking
permissions; `roles/owner` and `roles/editor` SHALL include them, `roles/viewer` the `get`.

#### Scenario: Connection by a Service Networking administrator
- **WHEN** a service account bound to `roles/servicenetworking.networksAdmin` and
  `roles/compute.networkAdmin` creates a connection on an existing global address
- **THEN** the connection is created

#### Scenario: Viewer cannot connect
- **WHEN** a service account bound only to `roles/viewer` lists connections, then creates one
- **THEN** the list succeeds and the creation is answered HTTP 403
