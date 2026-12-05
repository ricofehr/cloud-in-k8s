# Design

## Context

The Compute service exists: `internal/domain/compute` models networks, subnetworks, firewall
rules and routers; `internal/application/compute.Service` holds the use cases on a generic
`Store[T]`; `store.Compute[T, O]` persists each kind as a custom resource in the project
namespace; reconcilers in `kube/controller` turn them into backend objects named after the
owner's UID, written with merge patches and never adopted from a foreign owner. Operations are
not stored: their name encodes verb, kind, project, object key, UID and generation, and their
state is derived from the target.

Two things in that base are shaped for global and regional resources only: `Collection.Regional()`
and the object key `<region>.<name>`; and every reference across projects is refused. Regions
and zones, quotas and the network backend switch come from one configuration file, rendered by
the chart from its values and read by both the gateway and the controller (`--config`).

CDI (Containerized Data Importer) v1.67.0 is the newest release. Its `DataVolume` imports an
HTTP source with an optional `checksum` (`sha256:<hex>`) that the importer verifies, clones a
claim of another namespace when the requester holds `create` on `datavolumes/source` there, and
grows the copy when the target is larger than the source.

## Goals / Non-Goals

**Goals:**

- Disks, images, machine types and disk types that the unmodified `gcloud` and Terraform Google
  provider accept, with the conventions the Compute service already follows.
- A zonal scope that the instance change can reuse as is.
- Image content that is verified, imported once, and never downloaded on a user's request.
- No access right on CDI kinds or on claims unless the installation enables the backend.

**Non-Goals:**

- Anything that attaches a disk: `users` stays empty until the instance change.
- Snapshots, custom images, regional disks, disk IAM policies.
- Installing CDI or a StorageClass; mapping zones to nodes.

## Decisions

### 1. Zonal scope

`Collection` gains `Zonal()` next to `Regional()`, and a `Scope()` helper returning `global`,
`regions` or `zones`. A zonal resource is stored under the object key `<zone>.<name>`: the
separator and the store are unchanged, and the store's location argument carries the zone. Zone
names are valid resource names, so keys stay unambiguous. `ParseReference` keeps reading global
and regional references only: nothing refers to a zonal resource until instances refer to
disks, and the zonal form comes with them.

Operations need no new field: the scope of an operation is the scope of the collection of its
target kind, and `GetOperation` compares the requested location with the one in the key.
`computev1` adds `zones/{zone}/operations/{operation}` and its `wait`, rendering a `zone` link.

*Alternative:* a separate `zone` field in keys and references — rejected: no resource is both
regional and zonal, so one location is enough.

### 2. Catalogues come from configuration, not from custom resources

Images, machine types and disk types are read-only and identical for every project. They are a
new `Catalog` value in `internal/domain/compute`, parsed from the same configuration file as the
topology, validated at start-up, and served straight from memory:

- **machine types**: name, description, vCPUs, memory in MB, shared-core flag. Defaults:
  `e2-micro` (2 vCPU, 1024 MB, shared), `e2-small` (2, 2048, shared), `f1-micro` (1, 614,
  shared), `g1-small` (1, 1740, shared).
- **disk types**: name, StorageClass, `expandable`. Default: `pd-standard` on the cluster's
  default StorageClass (empty class name), not expandable. `pd-balanced` and `pd-ssd` are
  documented and commented out.
- **images**: project, name, family, description, architecture, size in GB, HTTPS URL, checksum.
  The default catalogue pins one dated build of Debian 12 (`debian-cloud`, family `debian-12`)
  and of Ubuntu 24.04 (`ubuntu-os-cloud`, family `ubuntu-2404-lts-amd64`), `amd64` generic cloud
  images, by URL and SHA-256.
- **limits**: maximum disk size (100 GB), disk quota (100) and total disk size quota (500 GB),
  added to the existing `Quotas`.

A family resolves to its last member in catalogue order among those whose import has finished,
so that adding a build does not break the family while it is downloaded; with none finished, to
its last member. The numeric `id` of an image, machine
type or disk type is derived from a hash of its identity (for an image: project, name and
checksum), so it survives restarts and changes when the content does.

*Alternative:* a cluster-scoped `ComputeImage` custom resource — rejected: a second source of
truth for something the administrator already declares in values, and one more CRD to grant.

### 3. Image import

A new `ImageImporter` in the controller, started only when the compute backend is enabled,
reconciles the catalogue against `DataVolume`s in the platform namespace:

- one `DataVolume` per image, named `gcp-image-<12 hex of sha256(project, name, checksum)>`,
  labelled as a platform image with its project and name, with `source.http.url` and `checksum`,
  `storage.resources.requests.storage` of the image size, the StorageClass of the first disk
  type, and the annotation that requests immediate binding, so the import does not wait for a
  consumer on a `WaitForFirstConsumer` class;
- a `DataVolume` carrying the platform-image label that the catalogue no longer names is
  deleted, once no disk is still being filled from it. Disks already cloned from it are
  independent copies and are unaffected;
- right after creating a volume the importer checks that its checksum was kept: an API server
  drops the fields its CRD does not know, and a CDI too old to verify a download would import
  the image unchecked. Such a volume is deleted, and the gateway reports `FAILED` an image
  whose volume does not carry the checksum of the catalogue;
- one image that cannot be handled does not stop the others;
- a changed checksum is a new name, hence a new import; the old one is removed as above.

The gateway computes an image's `status` from that `DataVolume`: phase `Succeeded` is `READY`;
phase `Failed`, or an importer pod that has restarted three times (which is how CDI shows a
checksum mismatch or an unreachable URL: it retries forever), is `FAILED`; anything else, an
absent volume or one the platform did not make is `PENDING`. The disk reconciler reads a
failure the same way
. The gateway does so through a small `ImageStatus` port, implemented in `store/images.go`, and
reads `DataVolume`s in the platform namespace only.

*Alternative:* render the `DataVolume`s in the chart — rejected: the chart would fail to install
until CDI's CRDs exist, and removing an image would delete a volume through Helm with no check.
*Alternative:* registry sources (container disks by digest) — kept possible later; HTTP with a
checksum matches how the distributions publish their cloud images.

### 4. Disks

`ComputeDisk` (namespaced, in the project namespace, key `<zone>.<name>`) holds `id`,
`description`, `sizeGb`, `type`, `sourceImage` (project and name, resolved from a family at
insert), `sourceImageId` and `labels`; its status adds `volume` (the claim name, which the
instance change consumes) and `users`. Like the other kinds it keeps an immutable `id`, the
shared `ComputeStatus` and the keep annotations.

The `DiskReconciler` ensures one `DataVolume` named `gcp-<12 hex of the disk UID>` in the same
namespace, owned through labels and the existing ownership helper of `backend.go`:

- blank disk: `source.blank`; disk from an image: `source.pvc` naming the image's claim in the
  platform namespace;
- `storage.storageClassName` from the disk type, size from `sizeGb`, immediate binding
  requested, so `READY` means the content is there;
- ready when the `DataVolume` is `Succeeded` and the claim's capacity has reached `sizeGb`;
  a terminal failure is written as the status failure, which ends the operation with an error
  and shows the disk `FAILED`;
- resize: a merge patch of the claim's storage request. The use case has already refused a
  shrink and a disk type that is not `expandable`, so the patch is not expected to be refused;
- deletion: a finalizer removes the `DataVolume` and waits for its claim to be gone before
  releasing the disk, so a finished delete operation means nothing is left.

The disk `status` is `CREATING` until first ready, `READY`, or `FAILED`.

Use cases in `application/compute/disks.go` follow `networks.go`: permission, validation, quota,
store call, operation reference. `setLabels` compares `labelFingerprint`, a hash of the labels,
and answers `PRECONDITION_FAILED` (HTTP 412) when stale; it is an update operation like resize.
Deleting a disk whose `users` is not empty is refused synchronously with `InUse`.

Quotas are checked like the existing ones, by listing the project's disks: count for insert,
sum of `sizeGb` for insert and resize. Two concurrent calls can both pass; the bound is soft, as
it already is for networks.

### 5. Image projects and the cross-project exception

The image projects are the distinct `project` values of the image catalogue. They are not
`Project` resources and have no namespace.

- `computev1` routes `projects/<image project>/global/images...` to the catalogue and requires
  authentication only. Any other collection of an image project goes through the normal
  permission check, which answers 403 as for any project the caller holds nothing on.
- `images` get and list in an ordinary project require `compute.images.get` / `list` and return
  nothing, since custom images do not exist; insert and delete answer `UNIMPLEMENTED`.
- A new `ParseImageReference` accepts an image or family reference whose project is an image
  project; every other reference keeps refusing another project.
- `resourcemanager.Service.ReservedIDs` receives the image projects in `internal/wiring`.

### 6. IAM

New permissions: `compute.disks.{create,get,list,delete,resize,setLabels,use}`,
`compute.images.{get,list,useReadOnly}`, `compute.machineTypes.{get,list}`,
`compute.diskTypes.{get,list}`. `compute.disks.use` and `compute.images.useReadOnly` are
catalogued now and first required by the instance change; inserting a disk from an image
requires only `compute.disks.create`, since public images need no grant.

`roles/compute.storageAdmin` holds all of them plus the existing region and zone reads.
`viewer` gains the `get` and `list` ones, `editor` and `owner` all.

### 7. Optional backend, chart and access rights

`computeBackend.enabled` (default `false`) is written to the configuration file. When off, the
disk store is `store.Unavailable` and the catalogue collections answer `UNIMPLEMENTED` with a
message naming the compute backend; the importer and the disk reconciler are not started. When
on, the controller's start-up check that already verifies the Kube-OVN kinds also verifies
`DataVolume`.

The chart adds, only when enabled:

- to the controller's cluster role: `computedisks` (get, list, watch, update, status,
  finalizers), `datavolumes` (get, list, watch, create, patch, delete) and
  `persistentvolumeclaims` (get, list, watch, patch);
- a role in the platform namespace for the controller: `datavolumes/source` create, which is
  what CDI checks before cloning an image into a project namespace;
- a role in the platform namespace for the gateway: `datavolumes` get.

`_helpers.tpl` validation refuses an image without a checksum or with a non-HTTPS URL, duplicate
names, a disk type without a `storageClass` key, and the backend enabled without a disk type.
`test/chart/validation.sh` gains those cases and the check that default values grant nothing on
`cdi.kubevirt.io` nor on claims.

### 8. Verification

- **Unit**: domain rules (catalogue validation, family resolution, disk validation and limits,
  zonal references and keys), use cases on the in-memory stores, handlers for every scenario.
- **envtest**: the CDI `DataVolume` CRD is vendored under `test/crds/` at v1.67.0. The simulator
  in `kubetest` gains a CDI part: it creates the claim of a `DataVolume`, marks it `Succeeded`,
  and raises the claim's capacity when its request grows. Tests cover import, removal from the
  catalogue, checksum change, blank and cloned disks, resize, failure, foreign object, deletion.
- **`make e2e-local`**: `gcloud compute images list / describe-from-family`, `machine-types
  list`, `disk-types list`, `disks create / describe / resize / add-labels / list / delete`, and
  OpenTofu with `data.google_compute_image` and `google_compute_disk`, against the simulator.
- **CI job `storage`** (new, on `kind`): installs CDI v1.67.0 from its release manifests,
  installs the chart with a one-image catalogue (a small test image, HTTPS, checksum pinned) and
  runs `test/e2e/storage/run.sh`: the image becomes `READY`; a disk from its family becomes
  `READY`; a pod mounting the disk's claim finds the image's content (same digest as the
  imported image over the image's length); a blank disk is empty; a second catalogue entry with
  a wrong checksum ends `FAILED`; resize on the non-expandable default class is refused;
  deleting the project leaves no `DataVolume` and no claim. `publish` waits for this job too.

## Risks / Trade-offs

- [Image URLs of the distributions move or disappear] → the catalogue pins dated builds, the
  checksum makes a silent replacement fail loudly, and `docs/install.md` tells how to mirror
  images and override the catalogue.
- [A cross-namespace host-assisted clone copies the whole image for each disk] → acceptable for
  images of a few GB; a CSI driver with cloning or snapshots makes CDI clone without copying,
  which the install guide recommends for real use.
- [Immediate binding on a `WaitForFirstConsumer` class pins a disk to a node before any instance
  exists] → documented; it only matters for node-local storage, where the instance then follows
  its disk.
- [The default StorageClass of `kind` cannot grow volumes] → the CI job proves the refusal on
  real CDI and the growth path is proven in envtest only; stated in the pull request.
- [The CI job downloads its test image from the Internet] → one small image, checksum pinned; a
  failed download fails the job visibly rather than weakening a probe.
- [Quota checks are not atomic] → same soft bound as the existing quotas; the maximum disk size
  is enforced strictly.
- [The default catalogue is `amd64` only] → documented; an `arm64` cluster overrides the
  catalogue.

## Migration Plan

Additive. An installation that does not enable the compute backend changes only by one more
CRD and by the new answers `UNIMPLEMENTED` where it answered 404. Enabling it later needs CDI
and a StorageClass first; disabling it stops serving disks without deleting them or their
volumes.

## Open Questions

None that change what is built. The exact dated image builds and their checksums are picked
when the default catalogue is written (task 2.2).
