# disks Specification

## Purpose
Disks are the persistent zonal volumes of a project: blank or created from an image, grown and
labelled over their life, and kept until deleted.

## Requirements

### Requirement: Disk creation
The Compute API SHALL let a caller holding `compute.disks.create` insert a disk in a zone, with a
name, an optional description, size, type and labels, and SHALL return a zonal operation. The
type SHALL default to `pd-standard` and the size of a blank disk to 10 GB.

#### Scenario: Blank disk
- **WHEN** a permitted caller inserts disk `data-1` of 20 GB in zone `us-central1-a`
- **THEN** a zonal operation is returned and, once done, getting the disk shows `sizeGb` `20`,
  `status` `READY`, a `type` link to `pd-standard` and a `zone` link

#### Scenario: Unknown zone
- **WHEN** a caller inserts a disk in a zone the installation does not name
- **THEN** the API answers HTTP 404

#### Scenario: Unknown disk type
- **WHEN** a caller inserts a disk of a type the installation does not map
- **THEN** the API answers HTTP 400 and creates nothing

#### Scenario: Disk still being provisioned
- **WHEN** a caller gets a disk whose insert operation is still running
- **THEN** its `status` is `CREATING`

### Requirement: Disk from an image
The Compute API SHALL create a disk holding the content of the image named in `sourceImage`,
given as an image or as an image family, and SHALL return the disk with the `sourceImage` link
and the `sourceImageId` of the image used. The size SHALL default to the image's.

#### Scenario: Disk from an image family
- **WHEN** a caller inserts a disk with `sourceImage`
  `projects/debian-cloud/global/images/family/debian-12`
- **THEN** once the operation is done the disk holds the content of the newest `READY` image of
  that family, and `sourceImage` links to that image, not to the family

#### Scenario: Family named as gcloud names it
- **WHEN** a caller inserts a disk with `sourceImage`
  `projects/debian-cloud/zones/-/imageFamilyViews/debian-12`, which is how `gcloud` writes
  `--image-family`
- **THEN** the disk is created from the newest `READY` image of family `debian-12`, as with
  `global/images/family/debian-12`

#### Scenario: Size smaller than the image
- **WHEN** a caller inserts a disk from an image with a `sizeGb` below the image's `diskSizeGb`
- **THEN** the API answers HTTP 400 and creates nothing

#### Scenario: Image not ready
- **WHEN** a caller inserts a disk from an image whose `status` is not `READY`
- **THEN** the API answers HTTP 400 with status `FAILED_PRECONDITION` and creates nothing

#### Scenario: Unknown image
- **WHEN** a caller inserts a disk from an image the catalogue does not name
- **THEN** the API answers HTTP 404 and creates nothing

#### Scenario: Image of an ordinary project
- **WHEN** a caller inserts a disk whose `sourceImage` names an image of a project that is not an
  image project
- **THEN** the API answers HTTP 400

### Requirement: Unsupported disk sources
The Compute API SHALL answer `UNIMPLEMENTED` to the creation of a disk from another disk, from a
snapshot or from an instant snapshot, and to a disk carrying a customer-supplied encryption key.

#### Scenario: Disk from a snapshot
- **WHEN** a caller inserts a disk with `sourceSnapshot`
- **THEN** the API answers HTTP 501 and creates nothing

### Requirement: Disk retrieval and listing
The Compute API SHALL let a caller holding the matching permission get a disk, list the disks of
a zone, and list the disks of a project aggregated per zone.

#### Scenario: List the disks of a zone
- **WHEN** a caller holding `compute.disks.list` lists the disks of a zone holding two disks
- **THEN** the response holds both, ordered by name

#### Scenario: Aggregated list
- **WHEN** a caller requests the aggregated list of disks of a project
- **THEN** each configured zone appears as a key `zones/<zone>` holding its disks

#### Scenario: Disk of another project
- **WHEN** a caller permitted on project A gets, through project A, the name of a disk that
  exists only in project B
- **THEN** the API answers HTTP 404

### Requirement: Disk resize
The Compute API SHALL let a caller holding `compute.disks.resize` grow a disk to a larger
`sizeGb`, returning a zonal operation, and SHALL refuse a size that is not larger than the
current one.

#### Scenario: Grow a disk
- **WHEN** a permitted caller resizes a 10 GB disk to 20 GB on an expandable disk type
- **THEN** a zonal operation is returned and, once done, the disk shows `sizeGb` `20` and its
  volume offers 20 GB

#### Scenario: Shrink refused
- **WHEN** a caller resizes a 20 GB disk to 10 GB
- **THEN** the API answers HTTP 400 and the disk is unchanged

#### Scenario: Disk type that cannot grow
- **WHEN** a caller resizes a disk whose type the installation does not declare expandable
- **THEN** the API answers HTTP 400 naming the disk type, and the disk is unchanged

### Requirement: Disk labels
The Compute API SHALL let a caller holding `compute.disks.setLabels` replace the labels of a
disk, given the `labelFingerprint` it last read, and SHALL refuse a stale fingerprint.

#### Scenario: Set labels
- **WHEN** a permitted caller sets labels `env=dev` with the current fingerprint
- **THEN** the disk shows those labels and a new `labelFingerprint`

#### Scenario: Stale fingerprint
- **WHEN** a caller sets labels with a fingerprint that is no longer current
- **THEN** the API answers HTTP 412 and the labels are unchanged

### Requirement: Disk deletion
The Compute API SHALL let a caller holding `compute.disks.delete` delete a disk that nothing
uses, returning a zonal operation, after which the disk and its content are gone.

#### Scenario: Delete a disk
- **WHEN** a permitted caller deletes a disk nothing uses
- **THEN** a zonal operation is returned and, once done, getting the disk answers HTTP 404 and
  nothing the platform created for it remains in the cluster

#### Scenario: Disk in use
- **WHEN** a caller deletes a disk whose `users` is not empty
- **THEN** the API answers HTTP 400 with reason `resourceInUseByAnotherResource`

### Requirement: Disk size limits
The Compute API SHALL refuse a disk smaller than 1 GB or larger than the installation's maximum
disk size, which defaults to 100 GB, at creation and at resize.

#### Scenario: Disk larger than the maximum
- **WHEN** a caller inserts a 2000 GB disk on an installation with the default maximum
- **THEN** the API answers HTTP 400 naming the maximum, and creates nothing

### Requirement: Disks are isolated per project
A disk SHALL be reachable only through the project that holds it, and two projects SHALL be able
to hold disks of the same name in the same zone.

#### Scenario: Same name in two projects
- **WHEN** projects A and B each insert disk `data-1` in zone `us-central1-a`
- **THEN** both are created, with different `id`s and separate content

### Requirement: Provisioning failure is reported
The platform SHALL finish the operation of a disk it could not provision with an `error` naming
the cause, and SHALL report that disk with `status` `FAILED`.

#### Scenario: Storage class missing from the cluster
- **WHEN** a caller inserts a disk of a type mapped to a storage class the cluster does not have
- **THEN** the insert operation ends `DONE` with an `error`, and the disk can be deleted
