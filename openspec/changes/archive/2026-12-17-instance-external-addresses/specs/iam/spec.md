# Spec Delta

## MODIFIED Requirements

### Requirement: Compute networking roles
The predefined role catalogue SHALL include `roles/compute.networkAdmin` (networks, subnetworks,
routers and addresses, firewall rules read-only), `roles/compute.securityAdmin` (firewall rules,
networks read-only) and `roles/compute.networkViewer` (read-only on all of them), and
`roles/owner`, `roles/editor` and `roles/viewer` SHALL include the Compute networking permissions
matching their level.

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

### Requirement: Compute instance roles
The predefined role catalogue SHALL include `roles/compute.instanceAdmin.v1` (every permission on
instances and disks, use of subnetworks, and read access to images, machine types, disk types,
networks, subnetworks, zones, zonal operations and the project as Compute describes it) and `roles/compute.networkUser` (use of
subnetworks, and read access to networks and subnetworks), and `roles/owner`, `roles/editor` and
`roles/viewer` SHALL include the instance permissions matching their level.

#### Scenario: Instance administrator
- **WHEN** a service account bound only to `roles/compute.instanceAdmin.v1` inserts an instance
  with a new boot disk and the default access configuration on an existing subnetwork, then
  inserts a firewall rule
- **THEN** the instance is created and the firewall rule is answered HTTP 403

#### Scenario: Use of a subnetwork is a permission
- **WHEN** a service account that may create instances but holds neither
  `compute.subnetworks.use` nor a role containing it inserts an instance on a subnetwork
- **THEN** the API answers HTTP 403

#### Scenario: Viewer reads the console but cannot stop
- **WHEN** a service account bound only to `roles/viewer` lists instances, then stops one
- **THEN** the list succeeds and the stop is answered HTTP 403

## ADDED Requirements

### Requirement: Roles that use external addresses
`roles/compute.instanceAdmin.v1` and `roles/compute.networkUser` SHALL also hold
`compute.subnetworks.useExternalIp`, `compute.addresses.use` and read access to addresses, and
`roles/owner`, `roles/editor` and `roles/viewer` SHALL include the address permissions matching
their level.

#### Scenario: Instance administrator cannot reserve an address
- **WHEN** a service account bound only to `roles/compute.instanceAdmin.v1` creates an instance on
  an existing reserved address, then inserts an address
- **THEN** the instance is created and the insert is answered HTTP 403
