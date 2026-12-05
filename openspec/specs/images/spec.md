# images Specification

## Purpose
Images are the read-only public operating system images an installation offers, grouped in
families and held in image projects, from which boot disks are created.

## Requirements

### Requirement: Public image catalogue
The Compute API SHALL expose, read-only, the images named in the installation's catalogue, each
in its image project, with `kind`, `name`, a stable numeric `id`, `family`, `description`,
`architecture`, `diskSizeGb`, `status` and a `selfLink` in that image project.

#### Scenario: Get an image
- **WHEN** a caller gets image `debian-12-v1` of image project `debian-cloud` on an installation
  whose catalogue names it
- **THEN** the response carries its `family`, its `diskSizeGb` and a `selfLink` ending with
  `/compute/v1/projects/debian-cloud/global/images/debian-12-v1`

#### Scenario: List the images of an image project
- **WHEN** a caller lists the images of `debian-cloud`
- **THEN** the response holds exactly the catalogue's images of that project, ordered by name

#### Scenario: Image that the catalogue does not name
- **WHEN** a caller gets an image the catalogue does not name
- **THEN** the API answers HTTP 404

#### Scenario: Identifier across restarts
- **WHEN** the platform restarts
- **THEN** every image keeps the `id` it had

### Requirement: Image families
The Compute API SHALL resolve an image family of an image project to one image: among the
members of the family whose `status` is `READY`, the one the catalogue lists last; when none is
`READY`, the member listed last, with its `status`.

#### Scenario: Get from family
- **WHEN** the catalogue lists `debian-12-v1` then `debian-12-v2` in family `debian-12` and a
  caller requests `global/images/family/debian-12` of `debian-cloud`
- **THEN** the response is image `debian-12-v2`

#### Scenario: Newest build still being imported
- **WHEN** `debian-12-v2` has just been added to family `debian-12` and is still `PENDING`, while
  `debian-12-v1` is `READY`, and a caller requests the family or creates a disk from it
- **THEN** the family resolves to `debian-12-v1`, and the disk is created from it

#### Scenario: Unknown family
- **WHEN** a caller requests a family no catalogue image belongs to
- **THEN** the API answers HTTP 404

### Requirement: Images are public and read-only
Any authenticated caller SHALL be able to read the images of an image project without holding a
role there, and the Compute API SHALL refuse every call that would create, change or delete an
image.

#### Scenario: Caller without any role
- **WHEN** an authenticated service account that holds no role anywhere lists the images of
  `ubuntu-os-cloud`
- **THEN** the call succeeds

#### Scenario: Unauthenticated caller
- **WHEN** a caller without credentials gets an image
- **THEN** the API answers HTTP 401

#### Scenario: Image creation
- **WHEN** a caller inserts an image in any project
- **THEN** the API answers HTTP 501 and creates nothing

#### Scenario: Images of an ordinary project
- **WHEN** a caller holding `compute.images.list` on its own project lists that project's images
- **THEN** the response is an empty list

### Requirement: Images are imported ahead of use
The platform SHALL import every catalogue image once, without any API call, and SHALL report an
image `PENDING` until its content is available, then `READY`, or `FAILED` when the import could
not complete.

#### Scenario: Import in progress
- **WHEN** a caller gets an image whose import has not finished
- **THEN** its `status` is `PENDING`

#### Scenario: Import finished
- **WHEN** a caller gets an image whose import finished
- **THEN** its `status` is `READY`

#### Scenario: Image added to the catalogue
- **WHEN** an administrator adds an image to the catalogue and upgrades the installation
- **THEN** the image is imported and becomes `READY` without any other action

### Requirement: Image content is verified
The platform SHALL make an image available only when the downloaded content matches the checksum
the catalogue states for it.

#### Scenario: Checksum mismatch
- **WHEN** the content downloaded for an image does not match its checksum
- **THEN** the image is reported `FAILED` and no disk can be created from it

### Requirement: Removing an image from the catalogue keeps existing disks
The platform SHALL keep every disk created from an image when that image leaves the catalogue;
the image SHALL no longer be listed nor usable for a new disk.

#### Scenario: Disk outlives its image
- **WHEN** an image is removed from the catalogue after a disk was created from it
- **THEN** the disk stays `READY` with its content, and getting the image answers HTTP 404
