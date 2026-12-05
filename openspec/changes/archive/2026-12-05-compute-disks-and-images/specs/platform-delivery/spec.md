# Spec Delta

## ADDED Requirements

### Requirement: The compute backend is optional
The chart SHALL install and run on a cluster without a compute backend, which is its default.
With the backend disabled, the Compute API SHALL answer calls on images, machine types, disk
types and disks with status `UNIMPLEMENTED`, and the platform's workloads SHALL hold no access
rights on the backend's resource kinds nor on persistent volume claims.

#### Scenario: Installation without a compute backend
- **WHEN** the chart is installed with default values on a cluster that has no compute backend
- **THEN** all workloads become ready, projects, IAM and networking work as before, and inserting
  a disk answers HTTP 501 naming the missing backend

#### Scenario: Backend enabled but not installed
- **WHEN** the chart is installed with the compute backend enabled on a cluster where it is
  missing
- **THEN** the controller reports not-ready and its log names the missing resource kinds

#### Scenario: No backend rights by default
- **WHEN** the chart is rendered with default values
- **THEN** no role it creates names a resource kind of the compute backend

### Requirement: Image, machine type and disk type configuration through chart values
The chart SHALL take from its values the image catalogue (project, name, family, source URL,
checksum, size), the machine types, the disk types with their storage class and whether it can
grow, the disk quotas and the maximum disk size, and SHALL reject at install time an image
without a checksum, an image source that is not HTTPS, a name listed twice, a disk type without
a storage class, or the compute backend enabled with no disk type.

#### Scenario: Default values
- **WHEN** the chart is rendered with the compute backend enabled and otherwise default values
- **THEN** the platform offers the four default machine types, disk type `pd-standard` and the
  default images of `debian-cloud` and `ubuntu-os-cloud`

#### Scenario: Image without a checksum
- **WHEN** the chart is rendered with a catalogue image that states no checksum
- **THEN** rendering fails with a message naming the image

#### Scenario: Image source over plain HTTP
- **WHEN** the chart is rendered with a catalogue image whose URL starts with `http://`
- **THEN** rendering fails with a message naming the image

### Requirement: Disk volumes follow their disk
Everything the platform creates in the cluster for a disk SHALL be labelled with its project and
disk, SHALL be removed when the disk or its project is deleted, and SHALL never be adopted from
an object the platform did not create for that same disk.

#### Scenario: Project deleted with disks
- **WHEN** a project holding disks is deleted
- **THEN** no volume the platform created for those disks remains in the cluster

#### Scenario: Foreign object under the expected name
- **WHEN** an object the platform did not create already holds the name the platform would give
  a disk's volume
- **THEN** the platform leaves it untouched and the disk's operation ends with an `error`
