# machine-and-disk-types Specification

## Purpose
Machine types and disk types are the read-only catalogues from which a caller picks the size of
an instance and the storage class of a disk.

## Requirements

### Requirement: Machine types
The Compute API SHALL expose, read-only and identically in every zone and project, the machine
types of the installation's configuration, each with `name`, `description`, `guestCpus`,
`memoryMb`, `isSharedCpu`, a `zone` link and a `selfLink`.

#### Scenario: Default machine types
- **WHEN** a caller holding `compute.machineTypes.list` lists the machine types of a zone on an
  installation with default values
- **THEN** the response holds exactly `e2-micro`, `e2-small`, `f1-micro` and `g1-small`

#### Scenario: Get a machine type
- **WHEN** a permitted caller gets machine type `e2-small` of zone `us-central1-a`
- **THEN** the response has `guestCpus` 2 and `memoryMb` 2048

#### Scenario: Unknown machine type
- **WHEN** a caller gets a machine type the installation does not offer
- **THEN** the API answers HTTP 404

#### Scenario: Aggregated list
- **WHEN** a caller requests the aggregated list of machine types
- **THEN** each configured zone appears as a key `zones/<zone>` holding every machine type

### Requirement: Disk types
The Compute API SHALL expose, read-only and identically in every zone and project, the disk
types the installation maps to a storage class, each with `name`, `description`, `validDiskSize`,
`defaultDiskSizeGb`, a `zone` link and a `selfLink`.

#### Scenario: List disk types
- **WHEN** a caller holding `compute.diskTypes.list` lists the disk types of a zone on an
  installation that maps `pd-standard` and `pd-ssd`
- **THEN** the response holds exactly those two

#### Scenario: Unmapped disk type
- **WHEN** a caller gets `pd-balanced` on an installation that does not map it
- **THEN** the API answers HTTP 404

### Requirement: Types exist only in configured zones
The Compute API SHALL answer HTTP 404 for a machine type or disk type requested in a zone the
installation does not name.

#### Scenario: Unknown zone
- **WHEN** a caller lists the machine types of zone `europe-west9-z` on an installation that does
  not name it
- **THEN** the API answers HTTP 404
