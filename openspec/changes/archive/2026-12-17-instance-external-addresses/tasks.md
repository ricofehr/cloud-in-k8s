# Tasks

## 1. Groundwork

- [x] 1.1 Add `compute.addresses.{create,get,list,delete,setLabels,use}`, `compute.subnetworks.useExternalIp` and `compute.instances.{addAccessConfig,deleteAccessConfig}` to `internal/domain/iam/roles.go`, with the role contents of the `iam` delta, and regenerate the role table of `docs/services/iam.md`; verify with the catalogue tests that each role holds exactly its documented set and that the documentation test passes
- [x] 1.2 Add the `Addresses` collection (regional), `Quotas.StaticAddresses` / `Quotas.InUseAddresses` (defaults 8/8) in `internal/domain/compute`, the two quotas to the configuration parsing, `values.yaml`, `templates/config.yaml` and the chart's quota validation; verify with table-driven tests for references and quota defaults, a parsing test, and the chart configuration test reading the defaults
- [x] 1.3 Vendor Kube-OVN v1.17.2's `kubeovn.io_iptables-fip-rules.yaml` and `kubeovn.io_vips.yaml` under `test/crds/` (README table updated), add `IptablesFIPRule` and `Vip` mirrors and `IptablesEIPSpec.V4IP` to `apis/kubeovn/types.go`, run `make generate`; verify with an `envtest` round trip of each kind

## 2. Domain

- [x] 2.1 Add `internal/domain/compute/address.go` (model, status derivation, validation, label fingerprint, `CheckStaticAddressQuota`) per design decision 5; verify with table-driven tests for every refusal of the `addresses` spec that needs no other resource
- [x] 2.2 Extend `instance.go`: `AccessConfig.NatIP`, `Instance.ExternalIP`, `HoldsExternalAddress` (ephemeral while not stopped, static always), `CheckInUseAddressQuota`, the access-configuration edits (add one when none, delete by name); verify with table-driven tests including the stop/start counting rule

## 3. Custom resources and stores

- [x] 3.1 Add `ComputeAddress` to `apis/v1alpha1` (design decision 3), `natIP` on `InstanceAccessConfig`, `externalIP` on the instance status, `gateway`/`gatewaySubnetwork`/`gatewayAddress`/`gatewayReady` on the network status, drop `natSubnetwork`/`natGatewayAddress` from the router status; run `make generate`; verify the CRDs appear under the chart and an `envtest` test rejects a change of an address's `id`, `name` or `region`
- [x] 3.2 Add the address store in `kube/store/compute.go` and the in-memory one of `apptest`, map the new instance and network fields (`Network.GatewaySubnetwork`); verify with `envtest` round trips

## 4. Use cases

- [x] 4.1 Add `internal/application/compute/addresses.go` (insert, get, list, aggregated list, delete refusing an address in use, setLabels with fingerprint, 501 without the network backend) and register `ComputeAddress` as a regional operation target; verify with unit tests on fakes for each scenario of the `addresses` and `compute-core` deltas that needs no cluster
- [x] 4.2 Extend `instances.go`: `natIP` resolution to a `RESERVED` address of the project and region, `useExternalIp` / `addresses.use` checks, the in-use quota on insert, start and `addAccessConfig`, and the new `AddAccessConfig` / `DeleteAccessConfig`; verify with unit tests for each scenario of the `instances` and `iam` deltas that needs no cluster
- [x] 4.3 Make `DeleteSubnetwork` read the network's gateway subnetwork instead of the router's; verify with a unit test for the new `vpc-networks` scenario and that the NAT cases still pass

## 5. HTTP

- [x] 5.1 Add `computev1/addresses.go` and its routes (regional CRUD, aggregated list, setLabels, 501 on `POST global/addresses` and on each unsupported field); verify with handler tests for the shapes `gcloud compute addresses` and the Terraform `google_compute_address` send and read
- [x] 5.2 Return `natIP` on instances, accept it on insert, add `addAccessConfig` / `deleteAccessConfig` routes, keep `updateAccessConfig` and `setPublicPtr` as 501; verify with handler tests, and update the DEEP.md REST tables so `internal/wiring/deepdoc_test.go` passes

## 6. Reconcilers

- [x] 6.1 Add `controller/gateway.go` and wire it into `NetworkReconciler` per design decision 1 (need, host subnetwork, gateway object, status, single route plan, watches on instances and gateways); move `natScope` and `checkExternalSubnet` to shared helpers; verify with `envtest` tests: gateway created for a NAT, for an instance with an access configuration, kept in its subnetwork, removed when no longer needed, and the route plan for NAT-all, NAT-some, no NAT with external IPs
- [x] 6.2 Reduce `RouterReconciler` to EIP + SNAT rules on its network's gateway, with the migration of design decision 2; verify with the existing router tests adapted, plus an `envtest` test starting from a router-owned gateway, EIP and SNAT rule that ends with none of them and the NAT ready on the network's gateway
- [x] 6.3 Add `controller/address.go` (`AddressReconciler`: Vip while reserved, EIP while in use, hand-offs, quota and exhaustion failures, finalizer) and register it with the network backend; verify with `envtest` tests for reserve, use, release, deletion, two addresses at once past the quota, exhausted subnet, and a foreign Vip
- [x] 6.4 Add the external-access step to the instance reconciler (design decision 4): ephemeral EIP + FIP, static claim + FIP, release on stop and on deletion of the access configuration, `status.externalIP`, quota re-check, skip without an external network; verify with `envtest` tests for each, two instances claiming one address, and an instance created before this change getting its IP
- [x] 6.5 Extend `kubetest/simulator.go` to make `Vip`, `IptablesEIP` (honouring `v4ip`) and `IptablesFIPRule` ready with addresses from the external subnet; verify with a simulator test

## 7. Wiring and chart

- [x] 7.1 Wire the address store and reconciler in `internal/wiring` and `manager.go` (network backend only); verify with gateway tests that addresses answer 501 without the backend
- [x] 7.2 Add `iptables-fip-rules` and `vips` to the network backend's RBAC in `templates/rbac.yaml`; verify by extending `test/chart/validation.sh` to assert they are granted only with the network backend

## 8. End-to-end verification

- [x] 8.1 Extend `test/e2e/run.sh`, `test/e2e/terraform/main.tf` and `test/e2e/local_test.go`: `gcloud compute addresses create/list/describe/delete`, an instance with `--address`, `add-access-config` / `delete-access-config`, and a Terraform `google_compute_address` used as `nat_ip`; verify with `make e2e-local`
- [x] 8.2 Extend `test/e2e/instances/run.sh`: an instance with an ephemeral address and one on a static address, an ingress rule for port 22, a connection from outside reaching the guest, the outbound source equal to `natIP` with and without a NAT, release on stop and on deletion; verify with `shellcheck` (the first real run is the `instances` CI job)
- [x] 8.3 Extend `test/e2e/network/run.sh` so the NAT checks run against the network's gateway (unchanged scenarios); verify with `shellcheck`

## 9. Documentation

- [x] 9.1 Update `docs/services/compute-instances.md` (external addresses, release on stop, quotas, `--no-address`), `docs/services/compute-networking.md` (addresses, shared gateway, host subnetwork), `docs/install.md` (external network sizing, quotas, upgrade notes: NAT address change, old instances getting addresses, rollback cleanup); verify every command against `make e2e-local`
- [x] 9.2 Update `README.md` (address examples with gcloud and Terraform, roadmap without this item) and `DEEP.md` (services 1.x for addresses, 2.7 network backend, 2.9 instances, 2.10 sharing, code map); verify with `internal/wiring/deepdoc_test.go`
- [x] 9.3 Run `make lint`, `make test`, `make chart-lint`, `make e2e-local` and `openspec validate instance-external-addresses --strict`, and scan the diff and this change folder for host names, private addresses, home paths and key prefixes; verify all pass and the scan is empty

## Workflow follow-up

- The `instances` and `network` CI jobs prove the dataplane of tasks 8.2 and 8.3 once the branch is pushed.
- After this pull request merges, CI archives the change onto `chore/openspec-archive`.
- Rolling it out to a running cluster (NAT address change, old instances getting addresses) is the operator's step, outside this repository.
