# Spec Delta

## ADDED Requirements

### Requirement: Compute instance roles
The predefined role catalogue SHALL include `roles/compute.instanceAdmin.v1` (every permission on
instances and disks, use of subnetworks, and read access to images, machine types, disk types,
networks, subnetworks, zones, zonal operations and the project as Compute describes it) and `roles/compute.networkUser` (use of
subnetworks, and read access to networks and subnetworks), and `roles/owner`, `roles/editor` and
`roles/viewer` SHALL include the instance permissions matching their level.

#### Scenario: Instance administrator
- **WHEN** a service account bound only to `roles/compute.instanceAdmin.v1` inserts an instance
  with a new boot disk on an existing subnetwork, then inserts a firewall rule
- **THEN** the instance is created and the firewall rule is answered HTTP 403

#### Scenario: Use of a subnetwork is a permission
- **WHEN** a service account that may create instances but holds neither
  `compute.subnetworks.use` nor a role containing it inserts an instance on a subnetwork
- **THEN** the API answers HTTP 403

#### Scenario: Viewer reads the console but cannot stop
- **WHEN** a service account bound only to `roles/viewer` lists instances, then stops one
- **THEN** the list succeeds and the stop is answered HTTP 403
