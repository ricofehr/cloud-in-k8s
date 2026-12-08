# Tasks

## 1. Groundwork

- [x] 1.1 Add the instance and `compute.subnetworks.use` permissions, `roles/compute.instanceAdmin.v1` and `roles/compute.networkUser` to `internal/domain/iam/roles.go` per design decision 7, and regenerate the role table of `docs/services/iam.md`; verify with catalogue tests that each role holds exactly its documented set and that the documentation test passes
- [x] 1.2 Add the zonal form to `ParseReference`, the `Instances` collection, and the instance and vCPU quotas to `Quotas` in `internal/domain/compute`; verify with table-driven tests for zonal references and quota defaults, and that existing cases still pass
- [x] 1.3 Add `compute.dnsServers` and the two quotas to the configuration parsing, `values.yaml`, `templates/config.yaml` and the validation of `_helpers.tpl`; verify with a parsing test, a `test/chart/validation.sh` case for an invalid server, and that the chart configuration test reads the defaults

## 2. Domain

- [x] 2.1 Add the instance model to `internal/domain/compute/instance.go` (fields of design decision 1, phases, validation of name, machine type, disks, interface, tags, metadata size and keys, fingerprints) ; verify with table-driven tests for each refusal named in the `instances` spec that needs no other resource
- [x] 2.2 Add `RenderUserData` per design decision 5; verify with tests for a script only, keys only, several users with several keys, keys and script, `user-data` with and without the others, and a script holding quotes and non-ASCII text
- [x] 2.3 Add the address rules (inside the range, not reserved, not requested or held by another instance) and the checks that a disk is attachable (same zone, `READY`, not in use, not the boot disk on detach); verify with table-driven tests

## 3. Custom resource and KubeVirt types

- [x] 3.1 Add `ComputeInstance` to `internal/infrastructure/kube/apis/v1alpha1` per design decision 1, run `make generate`, and verify the CRD appears under the chart and an `envtest` test rejects a change of `id`, `name`, `zone` or `machineType`
- [x] 3.2 Vendor KubeVirt v1.10.0's `VirtualMachine` and `VirtualMachineInstance` CRDs under `test/crds/` (README updated), add the minimal mirrored types under `internal/infrastructure/kube/apis/kubevirt/`, register them in the scheme, and verify an `envtest` round trip of a machine with two disks, a Multus interface, a cloud-init secret and a hot-pluggable volume
- [x] 3.3 Add the simulator `kubetest/machines.go` per design decision 9; verify with a test driving start, stop, a hot-plugged volume and an unschedulable machine

## 4. Stores and use cases

- [x] 4.1 Add `store.NewInstances` and the in-memory instance store and serial console of `apptest`; verify with an `envtest` round trip
- [x] 4.2 Add the use cases of `internal/application/compute/instances.go`: insert (with the boot disk of `initializeParams` and its rollback), get, list, aggregated list, delete, start, stop, reset, setMetadata, setLabels, setTags, attachDisk, detachDisk, getSerialPortOutput, and register `ComputeInstance` as an operation target; verify with unit tests on fakes for every scenario of the `instances` and `iam` specs that needs no cluster
- [x] 4.3 Make `DeleteDisk` and the instance use cases agree on `users`; verify with a test that a disk named by an instance cannot be deleted before the reconciler has written its `users`

## 5. HTTP

- [x] 5.1 Add `computev1/instances.go` and its routes per design decision 7, with `UNIMPLEMENTED` for each unsupported field and method; verify with handler tests for the request and response shapes `gcloud` and the Terraform provider send and read, and for every refusal of the spec

## 6. Reconcilers

- [x] 6.1 Set DHCP on the Kube-OVN `Subnet` in `SubnetworkReconciler` per design decision 4; verify with `envtest` tests that a new subnetwork and one created before carry the options
- [x] 6.2 Add `internal/infrastructure/kube/controller/instance.go` per design decisions 2 to 5 and register it in `manager.go` when both backends are enabled, with the start-up check for KubeVirt's kinds; verify with `envtest` tests for creation and each wait, the pinned address, tags on the template and on the running pod, the cloud-init secret and its rewrite, stop, start, reset, attach, detach, `users` on disks, a machine that cannot start, a foreign object, and deletion with and without `autoDelete`
- [x] 6.3 Add `kube/store/serial.go` implementing the serial console port; verify with a test against a fake of the pod log endpoint for `start`, `next`, the size bound and a stopped instance

## 7. Wiring, chart and access rights

- [x] 7.1 Wire the instance store and the serial console in `internal/wiring` (unavailable unless both backends are enabled, naming the missing one); verify with gateway tests for the three combinations of backends
- [x] 7.2 Add the conditional RBAC of design decision 8; verify by extending `test/chart/validation.sh` to assert that nothing on KubeVirt, pods or secrets is granted unless both backends are enabled, and exactly the listed rules when they are

## 8. End-to-end verification

- [x] 8.1 Extend `test/e2e/run.sh`, `test/e2e/terraform/main.tf` and `test/e2e/local_test.go` with the calls of design decision 9; verify with `make e2e-local` in the three combinations of backends
- [x] 8.2 Write `test/e2e/instances/run.sh` with the probes of design decision 9 and its values; verify with `shellcheck` (its first run on a real cluster is the job of task 8.3, see the follow-up below)
- [x] 8.3 Add the `instances` job to `.github/workflows/ci.yml` (pinned versions and checksums, diagnostics on failure) and make `publish` wait for it; verify with `actionlint`

## 9. Documentation

- [x] 9.1 Write `docs/services/compute-instances.md` and update `docs/install.md` (KubeVirt, the hotplug gate, what launcher pods need, DNS servers, the rights added), `compute-networking.md` (DHCP, instances as workloads) and `compute-disks.md` (`users`); verify every command against `make e2e-local`
- [x] 9.2 Add instance examples to `README.md` (gcloud and Terraform) and update its status and roadmap; add the methods, the instance design and the code map to `DEEP.md`; verify with `internal/wiring/deepdoc_test.go`
- [x] 9.3 Run `make lint`, `make test`, `make chart-lint`, `make e2e-local` and `openspec validate compute-instances --strict`, and scan the diff and this change folder for host names, private addresses, home paths and key prefixes; verify all pass and the scan is empty

## Workflow follow-up

- The `instances` job can only run once the branch is pushed: its first green run on the pull
  request is what proves the probes of task 8.2 against real KubeVirt and Kube-OVN. Until then
  they are unproven, and the fallback of the design for tag changes may have to be applied.
- After this pull request merges, CI archives the change onto `chore/openspec-archive`.
- External addresses are the next change.
- The two reviews led to: the controller's and the gateway's rights confined to project
  namespaces by bindings the controller makes and an admission policy; a second quota check in
  the reconciler; disks deleted only when held, and as read; a limit on concurrent serial port
  reads; and a report, in the `instances` job, on whether a guest reaches the cluster network
  through its pod.
- Implementation notes that differ from the first plan are in `design.md`: the boot hook
  (decision 5), the two DHCP servers (decision 4), Secrets read by name (decision 8), and the
  Compute project resource `gcloud` reads (decision 7). The `instances` job runs the instances
  suite only: the `gcloud` and Terraform flows on instances are covered by `make e2e-local`.
