# Tasks

## 1. Domain

- [x] 1.1 Add `internal/domain/resourcemanager/hierarchy.go`: `Ref` (`organization`/`folder`/`project`, id, parse and format `organizations/<n>`, `folders/<n>`), `Organization`, `Folder` (display name rule, state, parent), and the pure checks of design D5 (depth ≤ 10, no cycle, sibling display name unique) over a given set of folders; add `Parent Ref` to `Project` (zero value = the organization); verify with table-driven tests for every refusal of the `folders` spec and for the parent parsing
- [x] 1.2 Add the organization and folder permissions and the roles of design D8 to `internal/domain/iam/roles.go` (`organizationAdmin`, `organizationViewer`, `folderAdmin`, `folderCreator`, `folderEditor`, `folderViewer`, `folderMover`, `projectMover`; owner/editor/viewer extended), and regenerate the role table of `docs/services/iam.md`; verify with the catalogue tests (each role holds exactly its documented set) and the documentation test

## 2. Custom resources and stores

- [x] 2.1 Add the cluster-scoped `Folder` kind (design D4) and `ProjectSpec.Parent` to `apis/v1alpha1`, run `make generate`; verify the CRD lands in the chart and an `envtest` test rejects a malformed parent and a non-numeric folder name
- [x] 2.2 Add `kube/store/folders.go` (create with a random id redrawn on conflict, get, list, update display name and parent, delete) and the folder policy accessors in `policies.go` (`folder-<id>` objects labelled `cloud-in-k8s.dev/policy-of=folder`, owner reference to the folder, one `List` for all folder policies); rename `GetAdmin`/`SetAdmin` to the organization accessors; map `spec.parent` in `projects.go`; mirror all of it in `application/apptest/memory.go`; verify with `envtest` round trips, including a project stored without a parent reading as the organization's child
- [x] 2.3 Add `kube/store/hierarchy_lock.go`, the Lease of design D5 (acquire with wait and expiry take-over, release with precondition); verify with `envtest` tests: two acquirers serialize, an expired holder is taken over, a release by a stale holder does not drop the new one

## 3. Authorization along the ancestry

- [x] 3.1 Add the `Hierarchy` port and implement it on the stores (project parent, folder chain nearest first, bounded at 10, stopping at a missing folder); extend `Authorizer` with `RequireOn` / `GrantedOn` and make `Require` and `Granted` union organization, folder and project policies (design D3); verify with unit tests for every scenario of the `iam` delta (organization reach, nested folder, sibling isolation, moved project, missing folder, testIamPermissions with inherited permissions) and that the existing authorizer tests still pass unchanged
- [x] 3.2 Make `SetFederatedAdministrators` follow design D2 (declared-administrators annotation, removal limited to previously declared members and to the administrator roles, absent annotation treated as the old rule); verify with unit tests for each scenario of the `organizations` "Bindings the installation declares" requirement and of the modified `platform-delivery` requirement, and that the bootstrap tests still pass

## 4. Use cases

- [x] 4.1 Add organization use cases in `internal/application/resourcemanager` (get, search, get/set/test IAM policy on the organization, 403 for any other id); verify with unit tests for each scenario of the `organizations` spec that needs no cluster
- [x] 4.2 Add folder use cases (create, get, list children, search, rename, move, delete when empty, get/set/test IAM policy), each mutation under the hierarchy lock and checked per design D7; verify with unit tests for each scenario of the `folders` spec, including a concurrent move pair that must not produce a cycle (run with `-race`)
- [x] 4.3 Extend project use cases: create with a parent authorized on it, `UpdateProject` treating a changed parent as a move (design D7, system project refused), `GetAncestry`, and the `parent.type` / `parent.id` filter terms in `crmv1/filter.go`; verify with unit tests for each scenario of the `resource-manager` delta, and that a workforce pool call is still authorized by the organization policy

## 5. HTTP

- [x] 5.1 Extend `crmv1`: `organizations/{id}` get, `organizations:search`, the three IAM methods, `projects/{id}:getAncestry`, `parent` on project create/get/update; verify with handler tests on the shapes `gcloud organizations`, `gcloud projects create --folder`, `gcloud projects move` and Terraform `google_organization_iam_member` send and read
- [x] 5.2 Add the `crmfolders` package serving v2 and v3 (design D6 table), registered under the `cloudresourcemanager` service; verify with handler tests on the shapes `gcloud resource-manager folders` (v2) and Terraform `google_folder` / `google_folder_iam_member` (v3) send and read, and update the DEEP.md REST tables so `internal/wiring/deepdoc_test.go` passes

## 6. Wiring and chart

- [x] 6.1 Wire the folder store, the lock, the `Hierarchy` port and the new handlers in `internal/wiring`; pass `organization.displayName` to the gateway; verify with the wiring tests (`rights_test.go`: every new route carries its permission)
- [x] 6.2 Chart: `organization.displayName` in `values.yaml`, `values.schema.json` and the config template; RBAC for `folders` and for `leases` in the platform namespace; verify by extending `test/chart/validation.sh` (unknown key under `organization` still refused, the two grants present) and `make chart-lint`

## 7. End-to-end verification

- [x] 7.1 Extend `test/e2e/run.sh` and `test/e2e/local_test.go`: `gcloud organizations list/describe/add-iam-policy-binding`, `gcloud resource-manager folders create/list/describe/move/delete`, `gcloud projects create --folder`, `gcloud projects move`, `gcloud projects get-ancestors`, and an account bound on a folder reaching a nested project but not a sibling's; verify with `make e2e-local`
- [x] 7.2 Extend `test/e2e/terraform/main.tf` with `resource_manager_v3_custom_endpoint`, two nested `google_folder`, a `google_folder_iam_member` and a `google_organization_iam_member`, and check a second plan is empty; verify with `make e2e-local`
- [x] 7.3 Extend the federation e2e block: a federated member bound on the organization through the API survives a bootstrap re-run, a removed declared administrator loses its roles; verify with `make e2e-local`

## 8. Documentation

- [x] 8.1 Update `docs/services/resource-manager.md` (organizations and folders served, v2/v3, differences: immediate folder deletion, one organization, no liens), `docs/services/iam.md` (inheritance, new roles), `docs/install.md` (`organization.displayName`, the organization policy, what the bootstrap owns and the hand-made administrator binding caveat, upgrade and rollback notes of the design); verify every command against `make e2e-local`
- [x] 8.2 Update `README.md` (folder examples with gcloud and Terraform, `resource_manager_v3_custom_endpoint`, roadmap) and `DEEP.md` (resource manager service section, authorization along the ancestry, the hierarchy lock, code map); verify with `internal/wiring/deepdoc_test.go`
- [x] 8.3 Run `make fmt`, `make lint`, `make test`, `make chart-lint`, `make e2e-local` and `openspec validate organization-layer --strict`, and scan the diff and this change folder for host names, private addresses, home paths and key prefixes; verify all pass and the scan is empty

## Workflow follow-up

- After this pull request merges, CI archives the change onto `chore/openspec-archive`.
- The `network-firewall-policies` change (secure tags, global, regional and hierarchical network firewall policies) is proposed next, on a branch stacked on this one.
