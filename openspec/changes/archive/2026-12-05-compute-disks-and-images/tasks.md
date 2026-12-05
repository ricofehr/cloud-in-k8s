# Tasks

## 1. Zonal scope and IAM groundwork

- [x] 1.1 Add `Zonal()` and `Scope()` to `Collection` in `internal/domain/compute/resource.go` per design decision 1 (zonal references in `ParseReference` are left to the change that first refers to a disk); verify with tests of the scope of each collection and that the existing global and regional reference cases still pass
- [x] 1.2 Make `GetOperation` in `internal/application/compute/service.go` scope-aware (global, region or zone from the target's collection) and add `zones/{zone}/operations/{operation}` and its `wait` to `computev1`, rendering the `zone` link; verify with handler tests for the three scenarios added to the operations spec and that regional and global operations are unchanged
- [x] 1.3 Add the disk, image, machine type and disk type permissions and `roles/compute.storageAdmin` to `internal/domain/iam/roles.go` per design decision 6 and document the role in `docs/services/iam.md`; verify with catalogue tests that `viewer` holds only the read ones, `editor` and `owner` all, and the new role exactly its documented set

## 2. Catalogue and configuration

- [x] 2.1 Add the `Catalog` value (machine types, disk types, images, image projects, family resolution, stable ids, limits) and its validation to `internal/domain/compute/catalog.go`, and the disk quotas to `Quotas`; verify with table-driven tests for defaults, family resolution, id stability and every invalid configuration named in the platform-delivery spec
- [x] 2.2 Extend the configuration file parsing (`ParseTopology` and `internal/wiring` `Config`) with `computeBackend`, the catalogue and the limits, and write the default catalogue in `deploy/chart/gcp-in-k8s/values.yaml` with one dated Debian 12 and one Ubuntu 24.04 `amd64` image pinned by HTTPS URL and SHA-256 taken from the distributions' published checksum files; verify a test loads a rendered sample file and that the pinned URLs answer and match their checksums
- [x] 2.3 Render the new values in `templates/config.yaml` and add the validation of design decision 7 to `_helpers.tpl`; verify by extending `test/chart/validation.sh` with each rejected configuration and by `helm template | kubeconform -strict`

## 3. Images, machine types and disk types

- [x] 3.1 Add the catalogue use cases to `internal/application/compute/catalog.go` (machine types and disk types get, list and aggregated list; images get, list and get-from-family with the `ImageStatus` port; `UNIMPLEMENTED` when the backend is off); verify with unit tests on fakes for permissions, unknown zone, unknown type, family resolution and image status mapping
- [x] 3.2 Add `computev1/{images,types}.go` and their routes, with image projects served on authentication only per design decision 5; verify with handler tests for every scenario of the `images` and `machine-and-disk-types` specs and the two image-project scenarios of "Compute permissions"
- [x] 3.3 Pass the image projects to `resourcemanager.Service.ReservedIDs` in `internal/wiring`; verify with a gateway test that creating project `debian-cloud` answers HTTP 400

## 4. Custom resource and CDI types

- [x] 4.1 Add `ComputeDisk` to `internal/infrastructure/kube/apis/v1alpha1` per design decision 4, run `make generate`, and verify the CRD appears under the chart's `templates/crds/` and an `envtest` test rejects a change of `id`
- [x] 4.2 Vendor the CDI v1.67.0 `DataVolume` CRD under `test/crds/` (README updated with version and source URL), add the minimal mirrored type under `internal/infrastructure/kube/apis/cdi/`, register it in the scheme, and verify an `envtest` round trip with HTTP, claim and blank sources
- [x] 4.3 Add the CDI part of the simulator to `kubetest` (claim created, `DataVolume` marked `Succeeded`, capacity following the request, a switch to make one fail); verify with a test that drives each behaviour

## 5. Image import

- [x] 5.1 Add `internal/infrastructure/kube/controller/image.go` (`ImageImporter`) per design decision 3 and start it from `manager.go` only when the backend is enabled; verify with `envtest` tests for import of the catalogue, an image added, an image removed, a checksum change, and a foreign `DataVolume` under the expected name left untouched
- [x] 5.2 Add `internal/infrastructure/kube/store/images.go` implementing `ImageStatus` from the `DataVolume` phase; verify with `envtest` tests for `PENDING`, `READY`, `FAILED` and an absent volume

## 6. Disks

- [x] 6.1 Add the disk model and rules to `internal/domain/compute/disk.go` (defaults, size limits, grow-only, expandable type, label fingerprint, `ParseImageReference`, `CheckDiskQuotas`); verify with table-driven tests for each scenario of "Disk creation", "Disk from an image", "Disk resize", "Disk size limits" and the quota scenario of compute-core
- [x] 6.2 Add `store.NewDisks` to `kube/store/compute.go` and the in-memory disk store to `internal/application/apptest/compute.go`; verify with an `envtest` round trip and the existing store contract tests run against disks
- [x] 6.3 Add the disk use cases to `internal/application/compute/disks.go` (insert, get, list, aggregated list, resize, setLabels, delete) and register `ComputeDisk` as an operation target; verify with unit tests on fakes for every scenario of the `disks` spec that needs no cluster, including quota, image not ready, stale fingerprint and disk in use
- [x] 6.4 Add `computev1/disks.go` and its routes, with `UNIMPLEMENTED` for the unsupported sources; verify with handler tests for request and response shapes as `gcloud` and the Terraform provider send and read them
- [x] 6.5 Add `internal/infrastructure/kube/controller/disk.go` (`DiskReconciler`) per design decision 4 and register it in `manager.go` behind the backend switch, including the start-up check for the `DataVolume` kind; verify with `envtest` tests for blank disk, disk from an image, resize, provisioning failure, foreign object, and deletion waiting for the claim (project deletion leaving nothing is proven on a real cluster by task 8.2: the test API server has no namespace controller)

## 7. Wiring, chart and access rights

- [x] 7.1 Wire the disk store, the catalogue and `ImageStatus` in `internal/wiring` (`store.Unavailable` and `UNIMPLEMENTED` when the backend is off); verify with gateway tests for both states of the switch
- [x] 7.2 Add the conditional RBAC of design decision 7 to `templates/rbac.yaml` and `computeBackend` to `values.yaml`; verify by extending `test/chart/validation.sh` to assert that default values grant nothing on `cdi.kubevirt.io` nor on claims and that enabling the backend grants exactly the listed rules

## 8. End-to-end verification

- [x] 8.1 Extend `test/e2e/run.sh`, `test/e2e/terraform/main.tf` and `test/e2e/local_test.go` with the `gcloud` and OpenTofu calls of design decision 8 against the simulator; verify with `make e2e-local` and that the description test still finds every call in the API description
- [x] 8.2 Write `test/e2e/storage/run.sh` with the probes of design decision 8 and its values file; verify with `shellcheck` (its first run on a real cluster is the job of task 8.3, see the follow-up below)
- [x] 8.3 Add the `storage` job to `.github/workflows/ci.yml` (kind, CDI v1.67.0 from pinned release manifests, chart with the one-image catalogue, the probe suite, diagnostics on failure) and make `publish` wait for it; verify with `actionlint`

## 9. Documentation

- [x] 9.1 Write `docs/services/compute-disks.md` (images, families, machine types, disk types, disks, differences from Google) and add the compute backend, CDI, StorageClass mapping, image mirroring and catalogue override to `docs/install.md`; verify every command in them against `make e2e-local`
- [x] 9.2 Add disk and image examples to "Provision services with gcloud" and Terraform in `README.md`, update its roadmap, and add the new methods, the catalogue and the disk design to `DEEP.md`; verify with `internal/wiring/deepdoc_test.go` that the REST tables match the routes
- [x] 9.3 Run `make lint`, `make test`, `make e2e-local` and `openspec validate compute-disks-and-images --strict`, and scan the diff and this change folder for host names, private addresses, home paths and key prefixes; verify all pass and the scan is empty

## Workflow follow-up

- The `storage` job can only run once the branch is pushed: its first green run on the pull
  request is what proves the probes of task 8.2 against real CDI. Until then they are unproven.

- After this pull request merges, CI archives the change onto `chore/openspec-archive`.
- The stacked change for instances starts from this branch.
