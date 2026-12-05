# Proposal

## Why

Networks, firewall rules and Cloud NAT are served, but nothing can attach to them yet. Instances
are the next step, and an instance is a machine type, a boot disk and an image before it is
anything else. Delivering those three first keeps the instance change focused on the virtual
machine itself, and gives users something real on the way: persistent disks, provisioned with
the unmodified `gcloud` and Terraform, cloned from the public image families they already name
in their configurations.

This is the first of two stacked changes. The second adds instances, their lifecycle, hot disk
attachment and external addresses on KubeVirt.

## What Changes

- Read-only **images** in the public image projects (`debian-cloud` and `ubuntu-os-cloud` by
  default): get, list and get-from-family. The catalogue lives in chart values; the controller
  imports each image once into the platform namespace with CDI, checksum verified, as soon as it
  starts.
- Read-only **machine types** per zone (get, list, aggregated list): `e2-micro`, `e2-small`,
  `f1-micro` and `g1-small` by default, configurable in values.
- Read-only **disk types** per zone (get, list, aggregated list): `pd-standard`, `pd-balanced`
  and `pd-ssd`, each mapped in values to a StorageClass of the cluster.
- **Disks**: zonal insert, get, list, aggregated list, delete, resize and setLabels. A disk is
  blank or cloned from an image, and is backed by a CDI `DataVolume` in the project namespace.
  Resize only grows, and only on a disk type whose StorageClass is declared expandable.
- **Zonal operations**: get and wait, on the same stateless scheme as global and regional ones.
- **Limits**: per-project quotas for the number of disks and their total size, and a maximum size
  for one disk.
- The compute backend is **optional per installation** (chart value `computeBackend.enabled`,
  off by default): without it these collections answer `UNIMPLEMENTED` and the platform holds no
  access rights on CDI's resource kinds.
- A reference to an image of an image project becomes the one **cross-project reference** the
  Compute API accepts, and image project ids can no longer be taken by a new project.
- New predefined role `roles/compute.storageAdmin`; `owner`, `editor` and `viewer` gain the new
  permissions.
- Verification: the real `gcloud` and OpenTofu against a simulated CDI locally and in the
  existing CI job, plus a new CI job that installs CDI on `kind`, imports a small image and
  proves that a disk cloned from it holds the image's content.

Out of scope, each a later change or a documented difference: instances and everything that
attaches a disk (the stacked change that follows); snapshots, custom images, image deprecation
and image import through the API; disks created from another disk or from a snapshot; regional
disks; shrinking a disk; customer-supplied encryption keys; disk IAM policies; installing CDI or
a StorageClass on the target cluster.

## Capabilities

### New Capabilities

- `images`: the public image catalogue of the installation, its families and its import.
- `machine-and-disk-types`: the machine types and disk types an installation offers.
- `disks`: persistent disks, their creation from an image, growth, labels and deletion.

### Modified Capabilities

- `compute-core`: zonal resources and their aggregated lists; the image reference as the one
  accepted cross-project reference; reads of public image projects needing no role; quotas for
  disks.
- `operations`: Compute operations gain the zonal scope.
- `iam`: the predefined role catalogue gains `roles/compute.storageAdmin`.
- `resource-manager`: a project cannot take the id of an image project.
- `platform-delivery`: the compute backend is optional, and the chart carries the image,
  machine type and disk type catalogues.

## Impact

- Branch: `feat/compute-disks-and-images`.
- New code: `internal/domain/compute/{catalog,disk}.go`,
  `internal/application/compute/{catalog,disks}.go`,
  `internal/infrastructure/httpapi/computev1/{images,types,disks}.go`, the `ComputeDisk` kind in
  `internal/infrastructure/kube/apis/v1alpha1/`, a minimal typed mirror of CDI's `DataVolume`
  under `internal/infrastructure/kube/apis/cdi/`, `internal/infrastructure/kube/store/images.go`,
  the reconcilers `internal/infrastructure/kube/controller/{disk,image}.go`,
  `test/e2e/storage/` (probe suite).
- Changed code: `internal/domain/compute/{resource,topology}.go`, `internal/domain/iam/roles.go`,
  `internal/application/compute/service.go`, `internal/application/apptest/compute.go`,
  `internal/application/resourcemanager/`, `computev1/{handler,operations,routes}.go`,
  `internal/infrastructure/kube/store/compute.go`, `kube/controller/{manager,backend}.go`,
  `kube/kubetest/`, `internal/wiring/`, `test/crds/`, `test/e2e/run.sh`,
  `test/e2e/terraform/main.tf`, `test/e2e/local_test.go`, `test/chart/validation.sh`, the Helm
  chart (one CRD, RBAC, values, configuration), `.github/workflows/ci.yml`, `README.md`,
  `DEEP.md`, `docs/install.md`, `docs/services/iam.md`, new `docs/services/compute-disks.md`.
- No new Go module dependency: the CDI kind is mirrored with only the fields used.
- Cluster footprint once the backend is enabled: one more CustomResourceDefinition; one
  `DataVolume` and its volume per catalogue image in the platform namespace; one `DataVolume`
  and its volume per disk in the project namespace. Importing an image downloads it from the URL
  the catalogue names, so the cluster needs outbound access to it.
- Cluster prerequisites, owned by the repository that provisions the cluster: CDI, and a
  StorageClass for each disk type the installation maps.
- Deploying to the target cluster is not part of this change.
