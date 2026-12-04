# Tasks

## 1. Setup

- [x] 1.1 Install the toolchain the repository needs on the development host (Go at the version in `go.mod`, `golangci-lint`, `gcloud`), run `make tools`, and verify `make lint`, `make test` and `make e2e-local` pass on the untouched branch
- [x] 1.2 Pick the newest stable Kube-OVN release that documents non-primary mode, vendor its CRD manifests for `Vpc`, `Subnet`, `SecurityGroup`, `VpcNatGateway`, `IptablesEIP` and `IptablesSnatRule` plus the `NetworkAttachmentDefinition` CRD under `test/crds/` with a `README.md` naming version and source URLs, and verify the test API server installs them (`kubeconform`, as this repository runs it, skips CustomResourceDefinitions)

## 2. Operations and IAM groundwork

- [x] 2.1 Extend `internal/domain/operation` with the `update` verb, `Generation` on `Ref` and `ObservedGeneration` on `Snapshot` per design decision 3; verify with table-driven tests covering update running, done, failed and superseded, and that the existing create and delete cases and old encoded names still pass
- [x] 2.2 Add the Compute networking permissions and the roles `roles/compute.networkAdmin`, `roles/compute.securityAdmin` and `roles/compute.networkViewer` to `internal/domain/iam/roles.go`; verify with tests that `viewer` holds only the read ones, `editor` and `owner` hold all, and each new role holds exactly its documented set
- [x] 2.3 Document the three roles in `docs/services/iam.md` and verify the listed permissions match the catalogue test fixtures

## 3. Compute core

- [x] 3.1 Create `internal/domain/compute` with resource name validation, reference parsing (full URL, `projects/...` path, relative path, bare name; cross-project refused) and the `Topology` value (regions, zones, auto mode ranges, reserved ranges, backend switch, external subnet) with its validation; verify with table-driven tests including every invalid configuration named in the platform-delivery spec
- [x] 3.2 Add the `--config` file to the `gateway` and `controller` commands in `cmd/gcp-in-k8s`, parsed into `Topology`; verify a test loads a sample file and that a missing or invalid file fails start-up with a message naming the fault
- [x] 3.3 Create `internal/application/compute` with the region and zone use cases and the shared port and authorization helpers; verify with unit tests on fakes that each method requires its permission and that an unknown region is `NOT_FOUND`
- [x] 3.4 Create `internal/infrastructure/httpapi/computev1` with the path matcher, the list envelope with `maxResults` paging (parameterising `httpapi.Paginate`), `selfLink` building, Compute error bodies with `errors[].reason`, and the regions and zones endpoints; register it in `internal/wiring`; verify with handler tests for every compute-core scenario that needs no networking resource
- [x] 3.5 Add global and regional operation `get` and `wait` to `computev1`, rendering the Compute `Operation` shape, with `wait` bounded per design decision 3; verify with handler tests for scope mismatch, unknown name, permission denied, and a `wait` that returns early on completion and at the bound otherwise

## 4. Custom resources and backend types

- [x] 4.1 Add `ComputeNetwork`, `ComputeSubnetwork`, `ComputeFirewall` and `ComputeRouter` to `internal/infrastructure/kube/apis/v1alpha1` per design decision 1 (immutable `id`, keep annotations, print columns), run `make generate`, and verify the four CRDs appear under the chart's `templates/crds/` and an `envtest` test rejects a change of `id`
- [x] 4.2 Add the minimal mirrored types for the Kube-OVN kinds and `NetworkAttachmentDefinition` under `internal/infrastructure/kube/apis/`, register them in the scheme, and verify an `envtest` round trip of each kind against the vendored CRDs of task 1.2
- [x] 4.3 Add the backend naming and labelling helper (name from the owner's UID, labels for project, kind, resource and owner UID, refusal to adopt an object with another owner) and verify with unit tests, including the recreated-under-the-same-name case

## 5. Networks and subnetworks

- [x] 5.1 Add the range rules to `internal/domain/compute` (IPv4 only, `/8` to `/29`, network address form, overlap, reserved ranges, gateway and reserved addresses of a range); verify with table-driven tests for each scenario of "Subnetwork range validation"
- [x] 5.2 Add network and subnetwork use cases to `internal/application/compute` (insert, get, list, aggregated list, delete; defaults; unsupported features refused by name; dependents block deletion) and their stores in `internal/infrastructure/kube/store`; verify with unit tests on fakes and `envtest` store tests
- [x] 5.3 Add `ComputeNetworkReconciler` (Vpc, base security group, automatic subnetworks, finalizer) and `ComputeSubnetworkReconciler` (attachment, Subnet with exclusions, finalizer) to `internal/infrastructure/kube/controller`, registered in the manager only when the backend is enabled; verify with `envtest` tests for creation, readiness, auto mode, deletion cleanup and the no-adoption rule
- [x] 5.4 Add the networks and subnetworks endpoints to `computev1`; verify with handler tests for the vpc-networks scenarios that are observable through the API
- [x] 5.5 Add the backend simulator to `internal/infrastructure/kube/kubetest` (marks mirrored Kube-OVN objects ready, synced and addressed) and verify an `envtest` test takes a network and a subnetwork from insert to a done operation through it

## 6. Firewall rules

- [x] 6.1 Add firewall validation, defaults, priority ranking and expansion into security group rules to `internal/domain/compute` per design decision 6; verify with table-driven tests covering deny-wins ties, tag groups, source tags, disabled rules, the implied egress rule and the 99-priority limit
- [x] 6.2 Add firewall use cases (insert, get, list, patch, update, delete; `networks.updatePolicy` required; limits refused by name) and their store; verify with unit tests and `envtest` store tests
- [x] 6.3 Extend the network reconciler to compute every security group of a network from all its firewall rules, publish `securityGroup` and `tagSecurityGroups` in the network status, and mark each rule observed once the groups report a successful sync; verify with `envtest` tests that a rule change rewrites ranks consistently and that an update operation is done only after the sync
- [x] 6.4 Add the firewalls endpoints to `computev1`; verify with handler tests for the firewall-rules scenarios observable through the API, including that a patch keeps unspecified fields

## 7. Cloud Router and NAT

- [x] 7.1 Add router and NAT validation to `internal/domain/compute` (covered subnetworks, one NAT per network, unsupported features by name) and verify with table-driven tests
- [x] 7.2 Add router use cases (insert, get, list, patch, update, delete, status) and their store; verify with unit tests and `envtest` store tests, including that NAT port and timeout values are returned as written
- [x] 7.3 Add `ComputeRouterReconciler` (gateway, address, source-NAT rules, default route on the Vpc, recomputation when subnetworks change, failure condition without an external subnet, finalizer); verify with `envtest` tests for each of those behaviours
- [x] 7.4 Add the routers endpoints, including `getRouterStatus`, to `computev1`; verify with handler tests for the cloud-nat scenarios observable through the API

## 8. Delivery

- [x] 8.1 Add the configuration ConfigMap, the values for regions, zones, auto mode ranges, reserved ranges, backend switch and external subnet, and render-time validation to the chart; verify `helm template` fails with a clear message for each invalid configuration and `make chart-lint` passes for both exposure modes with the backend on and off
- [x] 8.2 Extend the gateway and controller access rights in `templates/rbac.yaml` for the four new kinds, and for the backend kinds only when the backend is enabled; verify by rendering both ways and checking the rules, and that the readiness check of an enabled controller names missing backend kinds in an `envtest` test without the vendored CRDs
- [x] 8.3 Wire the disabled-backend store per design decision 4 and verify with a gateway test that regions and zones are served and a network insert answers HTTP 501 naming the backend
- [x] 8.4 Update `docs/install.md` with the prerequisites (Kube-OVN in non-primary mode, Multus, the external network, reserved ranges, Multus namespace isolation as hardening) and the enable and disable procedures; verify every value named there exists in `values.yaml`

## 9. Wire compatibility with the real clients

- [x] 9.1 Add the Compute section to `test/e2e/run.sh` (`gcloud compute regions`, `zones`, `networks`, `networks subnets`, `firewall-rules`, `routers`, `routers nats`, `routers get-status`; a denied call per new role), gated on a backend switch, and enable the simulator and the backend in `test/e2e/local_test.go`; verify `make e2e-local` passes with no unmatched route and `shellcheck` is clean
- [x] 9.2 Add `google_compute_network`, `google_compute_subnetwork`, `google_compute_firewall`, `google_compute_router` and `google_compute_router_nat` to `test/e2e/terraform/`, with apply, a no-change plan, an in-place firewall update and destroy; verify through `make e2e-local`
- [x] 9.3 Write `docs/services/compute-networking.md` (supported methods, endpoint overrides for `gcloud` and Terraform, every difference from Google Cloud named in the specs and the design) and update `README.md` (status, how it works, usage snippet, roadmap); verify the documented commands are the ones the suite runs

## 10. Dataplane in CI

- [x] 10.1 Add the `network` job to `.github/workflows/ci.yml`: `kind`, Multus and Kube-OVN in non-primary mode at the version of task 1.2, an external subnet on the `kind` Docker network, the chart with the backend enabled; verify with `actionlint` and that every action is pinned by commit
- [x] 10.2 Write `test/e2e/network/run.sh`, which creates the resources with `gcloud` and asserts with unprivileged probe pods every dataplane scenario of the vpc-networks, firewall-rules and cloud-nat specs; verify `shellcheck` is clean and the script fails when an expected-refused connection succeeds
- [x] 10.3 Record in `docs/services/compute-networking.md` the attachment and security group annotations proven by the probes, as the contract the Compute change binds instances with; verify they are the ones `test/e2e/network/run.sh` applies

## 11. Integration

- [x] 11.1 Run `make lint`, `make test`, `make chart-lint` and `make e2e-local` together and verify all pass, with the layering rules reporting nothing for the new packages
- [x] 11.2 Run `openspec validate vpc-and-firewall-rules --strict` and verify it passes

## Workflow follow-up

- After the first push, watch the `network` job on the pull request: it is the first execution of the dataplane suite. Fix what it reports; if the hosted runner cannot pass macvlan traffic, mark the NAT dataplane scenarios as verified on the target cluster only and say so in the pull request.
- Enabling the backend on the target cluster after merge belongs to the repository that provisions it: Kube-OVN in non-primary mode, Multus, the external network, then the chart values; then run `test/e2e/network/run.sh` against it.
- Next change: Compute Engine and Images, binding instance ports to the published attachments and security groups.
