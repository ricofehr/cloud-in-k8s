# Spec Delta

## ADDED Requirements

### Requirement: Compute storage role
The predefined role catalogue SHALL include `roles/compute.storageAdmin`, holding every
permission on disks and read-only access to images, disk types, machine types, zones and zonal
operations, and `roles/owner`, `roles/editor` and `roles/viewer` SHALL include the disk, image,
disk type and machine type permissions matching their level.

#### Scenario: Storage administrator manages disks only
- **WHEN** a service account bound only to `roles/compute.storageAdmin` inserts a disk, then a
  network
- **THEN** the disk is created and the network is answered HTTP 403

#### Scenario: Viewer reads disks
- **WHEN** a service account bound only to `roles/viewer` lists disks, machine types and disk
  types, then resizes a disk
- **THEN** the lists succeed and the resize is answered HTTP 403
