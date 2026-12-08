# Compute Engine: images, machine types and disks

The gateway serves, under `/compute/`, the parts of the Google **Compute Engine v1** REST API an
instance is built from: public images and their families, machine types, disk types and
persistent disks. Instances themselves are described in
[compute-instances.md](compute-instances.md).

All of them need the **compute backend** (CDI, see [install.md](../install.md#compute-backend));
without it those calls answer `501 UNIMPLEMENTED`.

## Client configuration

The same as for [networking](compute-networking.md#client-configuration): one endpoint override
for the whole Compute API.

Supported Terraform resources and data sources: `google_compute_disk`,
`google_compute_image` (data source).

## Supported methods

Paths come after `/compute/v1/projects/{project}`. Every method needs the Google permission of
the same name on the project, such as `compute.disks.create`; list methods need the `list`
permission. Images are the exception: see below.

| Resource | Methods | Path |
|---|---|---|
| Images | `list`, `get`, `getFromFamily` | `/global/images`, `/global/images/{image}`, `/global/images/family/{family}` |
| Machine types | `list`, `get`, `aggregatedList` | `/zones/{zone}/machineTypes`, `/aggregated/machineTypes` |
| Disk types | `list`, `get`, `aggregatedList` | `/zones/{zone}/diskTypes`, `/aggregated/diskTypes` |
| Disks | `insert`, `list`, `get`, `delete`, `resize`, `setLabels`, `aggregatedList` | `/zones/{zone}/disks`, `/aggregated/disks` |
| Operations | `get`, `wait` | `/zones/{zone}/operations` |

The role `roles/compute.storageAdmin` is in the [role catalogue](iam.md#predefined-roles): every
permission on disks, and read access to images, machine types and disk types.

## Images

Images are public and read-only. As at Google, they live in **image projects**, `debian-cloud`
and `ubuntu-os-cloud` by default, and are named from there:

```sh
gcloud compute images list --project=debian-cloud --no-standard-images
gcloud compute images describe-from-family debian-12 --project=debian-cloud
```

- **Any authenticated caller reads the images of an image project**, without holding any role.
  An image project serves nothing else, and nobody can create a project of that name.
- The catalogue is the installation's: which images exist, in which image project and family,
  is decided in the chart values, not through the API.
- An image is `PENDING` while the platform downloads it, `READY` once its content matched the
  checksum of the catalogue, and `FAILED` when the download or the check keeps failing. A disk
  can be created only from a `READY` image.
- A **family** resolves to its newest `READY` member, in the order of the catalogue: a build
  just added takes over once it is imported, and the previous one serves until then.
- The `id` of an image is stable across restarts, and changes when its content does.

## Disks

```sh
gcloud compute disks create demo-data --project=demo-project --zone=us-central1-a --size=10GB
gcloud compute disks create demo-boot --project=demo-project --zone=us-central1-a \
  --image-family=debian-12 --image-project=debian-cloud
gcloud compute disks resize demo-data --project=demo-project --zone=us-central1-a --size=20GB
```

A disk is `CREATING` until its content is in place, then `READY`; `FAILED` when the cluster
could not provision it, in which case its operation ended with the reason and the disk can be
deleted. `sourceImage` and `sourceImageId` tell which image a disk was created from: the image
itself, even when the disk was created from a family.

## How it maps to the cluster

| Resource | Backed by |
|---|---|
| Image | a CDI `DataVolume` in the platform namespace, downloaded once and verified |
| Machine type, disk type | nothing: they are configuration |
| Disk | a CDI `DataVolume` in the project namespace, blank or a copy of the volume of its image, on the StorageClass of its disk type |

The volume of a disk is named `cloud-<12 hex digits>` after the unique id of the disk, never after
its name, and is labelled `cloudk8s.dev/project-id` and `cloudk8s.dev/owner-uid`. A disk created
again under the same name gets a volume of its own. The platform never adopts a volume it did
not create: if the name is taken, the operation ends with an error. The claim that holds the
content of a disk is published in its status, which is what an instance mounts:

```sh
kubectl -n cloud-<project> get computedisk <zone>.<name> -o jsonpath='{.status.volume}'
```

## Differences from Google Cloud

**Images**

- Only the images of the installation's catalogue exist. There are no custom images: creating,
  changing, deprecating or deleting an image answers `501`, and the images of an ordinary
  project are an empty list.
- `gcloud compute images list` also asks, by default, for Google's other public image projects
  (`centos-cloud`, `rocky-linux-cloud`, ...), which an installation does not have and answers
  `403` for. Pass `--no-standard-images` and the image project you want.
- An image carries `kind`, `id`, `name`, `family`, `description`, `architecture`, `diskSizeGb`,
  `status` and `selfLink`. It has no creation time, licenses, labels, deprecation state or
  guest OS features.
- The default images are the distributions' generic cloud images, not Google's builds: they
  carry cloud-init, not the Google guest environment.

**Machine types and disk types**

- They are the same in every zone. The defaults are four shared-core machine types and one disk
  type; an installation offers what its values list.
- A disk type says nothing about performance: it selects a StorageClass of the cluster.

**Disks**

- **A blank disk without a size is 10 GB**, not 500 GB.
- **A disk is at most 100 GB** unless the installation raises `compute.maxDiskSizeGb`, and a
  project holds at most 100 disks and 500 GB in total by default.
- **A disk grows only when its disk type is declared expandable** by the installation, which
  depends on the StorageClass behind it; otherwise `resize` answers `400`. A disk never shrinks,
  as at Google.
- A disk is created from an image or blank. Creating it from another disk, a snapshot or an
  instant snapshot, regional disks, customer-supplied and customer-managed encryption keys,
  resource policies, provisioned IOPS and throughput, and storage pools answer `501`.
- Snapshots do not exist: `createSnapshot` answers `501`.
- Only an image of an image project can be named in `sourceImage`. It is the one reference to
  another project the Compute API accepts.
- `setLabels` is the only way to change a disk besides `resize`; `patch` answers `501`.
- The content of a disk is in place when its insert operation is done. On a StorageClass that
  ties a volume to a node, the disk is tied to a node from then on.
- Disks have no IAM policy of their own: access is decided by the roles held on the project.
- `users` lists the one instance a disk is attached to: a disk serves one instance at a time,
  and cannot be deleted while it does.
- Zones are names: a disk "of a zone" is a volume of the one cluster.
