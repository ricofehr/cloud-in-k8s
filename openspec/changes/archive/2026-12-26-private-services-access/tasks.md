# Tasks

## 1. Groundwork

- [x] 1.1 Add `compute.globalAddresses.{create,get,list,delete,setLabels,use}`, `compute.networks.{addPeering,removePeering,updatePeering}` and `servicenetworking.services.{addPeering,get,deleteConnection}` to `internal/domain/iam/roles.go`, the new role `roles/servicenetworking.networksAdmin`, and the role contents from the `iam` delta. Regenerate the role table of `docs/services/iam.md`. Verify with the catalogue tests that each role holds exactly its documented set, and that the documentation test passes.
- [x] 1.2 Add the `GlobalAddresses` collection, `Quotas.GlobalInternalAddresses` (default 10) and the peering endpoint block in `internal/domain/compute`, plus configuration parsing, `values.yaml` (`compute.quotas.globalInternalAddresses`, `networkBackend.peeringEndpointRange` = `169.254.128.0/17`), `templates/config.yaml` and the chart's validation, which refuses a block outside `169.254.0.0/16` or smaller than `/24`. Verify with a parsing test, the chart configuration test reading the defaults, and two cases in `test/chart/validation.sh`.
- [x] 1.3 Add `vpcPeerings` (`remoteVpc`, `localConnectIP`) to the `kubeovn.Vpc` mirror in `apis/kubeovn/types.go`, then run `make generate`. Verify with an `envtest` round trip against the vendored Kube-OVN CRD.

## 2. Domain

- [x] 2.1 Add `internal/domain/compute/globaladdress.go`: the model, validation (`INTERNAL` + `VPC_PEERING` + network, prefix 8–24, block at its network address, special-purpose ranges), overlap checks against subnetworks, other ranges and reserved ranges, a free-block picker over `10.0.0.0/8` then `172.16.0.0/12`, the label fingerprint and `CheckGlobalAddressQuota`. Verify with table-driven tests for every refusal of the `private-services-access` range requirements and the `addresses` delta.
- [x] 2.2 Make `compute.ValidateSubnetworkRange` (or its equivalent) also refuse an overlap with the network's global addresses. Verify with the new `vpc-networks` scenario in a table test.
- [x] 2.3 Add `internal/domain/servicenetworking/`: `Connection`, the `servicenetworking.googleapis.com` service name, the peering name, parsing of `projects/<number>/global/networks/<name>`, the create-again rule (same ranges = no-op, else `FAILED_PRECONDITION` with Google's message), range changes (adding is free, removing needs `force` and a range with no block), the producer block picker (prefix, optional named range, away from existing blocks, "ranges exhausted"), and the peering endpoint `/30` for an index. Verify with table-driven tests for each connection and producer scenario that needs no cluster.

## 3. Custom resources and stores

- [x] 3.1 Add `ComputeGlobalAddress`, `ServiceNetworkingConnection` and `ProducerSubnetwork` to `apis/v1alpha1`, following design decision 4, then run `make generate`. Verify that the three CRDs appear under the chart, and that an `envtest` test rejects a change of a global address's `network` or `prefixLength` and of a producer subnetwork's `connection`.
- [x] 3.2 Add the stores for global addresses and connections in `kube/store/` and their in-memory twins in `apptest`. Add a resolve-project-by-number method to the Resource Manager store port and both of its implementations. Verify with `envtest` round trips and a unit test for project-by-number, including a deleted project.

## 4. Use cases

- [x] 4.1 Add `internal/application/compute/globaladdresses.go`: insert, get, list, delete (refused while a connection names the address), `setLabels` with fingerprint, the quota, and 501 without the network backend. Register `ComputeGlobalAddress` as a global operation target. Verify with unit tests on fakes for each scenario that needs no cluster.
- [x] 4.2 Extend `internal/application/compute/networks.go`. `DeleteNetwork` is refused while the network has a connection or global addresses. Add `RemovePeering`, which accepts only `servicenetworking-googleapis-com` and goes through the connection deletion. Peerings are read for get and list. `AddPeering` and `UpdatePeering` answer 501. Verify with unit tests for the `vpc-networks` delta scenarios.
- [x] 4.3 Add `internal/application/servicenetworking/`, with these use cases:
  - create, list by network, patch and `deleteConnection`;
  - the permission checks of the `iam` delta, including `compute.globalAddresses.use`;
  - ranges must name global addresses of the network;
  - the project is resolved by number, and missing and forbidden projects get the same answer;
  - operations;
  - 501 without the network backend.

  Also add the `Producers` port (`Take`, `Release`), backed by the producer subnetwork store. Verify with unit tests on fakes for each API scenario of the `private-services-access` spec.

## 5. HTTP

- [x] 5.1 Add `computev1/globaladdresses.go` and its routes. Return `peerings` on networks, and add the `removePeering`, `addPeering` and `updatePeering` routes (the last two answer 501). A global address insert of another kind or purpose answers 501 naming it. Verify with handler tests for the shapes `gcloud compute addresses create --global --purpose=VPC_PEERING` and Terraform's `google_compute_global_address` send and read.
- [x] 5.2 Add `internal/infrastructure/httpapi/servicenetworkingv1/`: the routes of design decision 5, the operation format (`name`, `done`, `error`, `response`) and the any-name PATCH. Register it in `wiring.Routes()` and in the router's services under `/servicenetworking/`. Verify with handler tests for the bodies Terraform's `google_service_networking_connection` and `gcloud services vpc-peerings` send and read. Add the DEEP.md REST rows so `internal/wiring/deepdoc_test.go` passes.

## 6. Reconcilers

- [x] 6.1 Global address reconciler: re-checks overlaps in creation order, picks a block when none is stated, writes the status the operation waits on, and fails the operation on a conflict. Verify with `envtest` tests for two concurrent overlapping inserts and for an automatic pick.
- [x] 6.2 Connection reconciler (`controller/connection.go`), with a finalizer:
  - picks the endpoint index, the lowest free cluster-wide, with one worker;
  - creates the producer `Vpc` with its peering entry and static routes to the network's subnetworks, and watches those subnetworks;
  - reports `ready`;
  - on deletion, waits for the tenant VPC to drop the peering, then deletes the producer VPC.

  Verify with `envtest` against the Kube-OVN simulator in `kube/kubetest/`: two connections get distinct `/30`s, routes follow a new subnetwork, and nothing survives deletion.
- [x] 6.3 Extend `NetworkReconciler`. It writes the tenant VPC's peering entry and static routes to the connection's ranges, adds the ranges to the NAT's internal allow policies (`routePolicies`), and drops all of it when the connection is deleted, keeping the default route and the policies it already owns. Verify with `envtest` tests for a network with a NAT covering only some subnetworks, plus a connection, and with the existing gateway tests unchanged.
- [x] 6.4 Producer subnetwork reconciler (`controller/producersubnetwork.go`). It picks the block serially, creates the Kube-OVN `Subnet` in the producer VPC and the NAD in the project namespace, reports `cidr`, `gateway` and `attachment`, and fails with "ranges exhausted" when there is no room. Its owner reference releases it. Verify with `envtest` tests for a named range, exhaustion and release, and that `deleteConnection` succeeds once the last block is gone.
- [x] 6.5 Register the three reconcilers in `controller/manager.go`, only when the network backend is enabled. Add their RBAC: the new kinds, plus `subnets`, `vpcs` and `network-attachment-definitions` already granted. Check the chart rights with `test/chart/validation.sh`. Verify the controller starts in `make test` without the backend, and with it.

## 7. End-to-end and dataplane

- [x] 7.1 Extend `test/e2e/run.sh` and `local_test.go` with `gcloud`: `compute addresses create --global --purpose=VPC_PEERING --addresses --prefix-length --network`, an automatic block, connect, list, update with and without `force`, and delete through REST calls to the Service Networking API (`gcloud` has no endpoint override for it), a refused network deletion while connected, and a refused range deletion. Also check that the gateway prefix works through the in-process gateway (`make e2e-local`).
- [x] 7.2 Extend `test/e2e/terraform/main.tf` with `service_networking_custom_endpoint`, a `google_compute_global_address` and a `google_service_networking_connection`, with a second apply after changing ranges and a destroy. Verify with `terraform fmt`, `terraform validate`, and the OpenTofu run of `make e2e-local`.
- [x] 7.3 Extend `test/e2e/network/run.sh` on the Kube-OVN job:
  - create a network with a NAT covering one subnetwork, a range and a connection;
  - apply a `ProducerSubnetwork` with `kubectl` and start a probe on its NAD;
  - prove that probes on covered and uncovered subnetworks reach the producer probe, and that it sees their own addresses;
  - prove that a second network with the same subnetwork range does not reach it;
  - after the producer subnetwork and the connection are deleted, the producer VPC is gone.

  Run it in CI.

## 8. Documentation

- [x] 8.1 Write `docs/services/service-networking.md`: usage with `gcloud` and Terraform, the endpoint override, and the differences (no Service Usage API, synthetic producer project, blocks released with instances, no custom route exchange, no PSC). Update `docs/services/compute-networking.md` (global addresses, peerings, `removePeering`), `docs/install.md` (quota, `peeringEndpointRange`), `README.md` (endpoint list, roadmap: PSA done, Cloud SQL next, PSC later) and DEEP.md (service table, §2.10 quota, network backend section on peering). Verify with `internal/wiring/deepdoc_test.go` and a read of each changed page.
- [x] 8.2 Run the `checks` job locally (`golangci-lint fmt --diff`, `make generate` clean, `make lint`, `shellcheck`, `make test`, `make chart-lint`) and `openspec validate private-services-access --strict`. All must pass.

## Workflow follow-up

- Cloud SQL (`feat/cloud-sql`, stacked on this branch) uses `servicenetworking.Producers` for `ipConfiguration.privateNetwork` and `allocatedIpRange`.
- Private Service Connect (forwarding rules, service attachments, Cloud SQL `pscConfig`) is a later change.
