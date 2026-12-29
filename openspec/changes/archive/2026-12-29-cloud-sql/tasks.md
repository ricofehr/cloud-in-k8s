# Tasks

## 1. Domain and API types

- [x] 1.1 Add `internal/domain/sql`: instance names, versions, tiers, availability, settings with `settingsVersion`, activation policy, disk size rules, flag allowlist checks, IP configuration rules (no address at all, `rootPassword`, replicas refused) and Google's error messages; verify with table tests in `internal/domain/sql/*_test.go`
- [x] 1.2 Add SCRAM-SHA-256 verifier generation (random salt, 4096 iterations) in `internal/domain/sql`, and verify a verifier produced by it authenticates against PostgreSQL's reference test vector in a unit test
- [x] 1.3 Add the IAM permissions `cloudsql.instances.*`, `cloudsql.databases.*`, `cloudsql.users.*`, `cloudsql.backupRuns.*` and the roles `roles/cloudsql.{admin,editor,viewer,client}` to `internal/domain/iam/roles.go`, with owner/editor/viewer levels; verify with the role tests and the iam spec scenarios, and update `docs/services/iam.md`

## 2. Custom resources, stores and the CNPG API package

- [x] 2.1 Add `SQLInstance`, `SQLDatabase`, `SQLUser`, `SQLBackupRun` to `internal/infrastructure/kube/apis/v1alpha1/` with CEL rules for immutable fields (version, backend name, block); run `make generate` and verify the CRDs land in `deploy/chart/cloud-in-k8s/templates/crds/`
- [x] 2.2 Add `internal/infrastructure/kube/apis/cnpg/` with the minimal `Cluster`, `Database`, `Backup`, `ScheduledBackup` and Barman Cloud `ObjectStore` types the controllers use, plus deepcopy; verify round-trip decode tests against sample manifests from CNPG's documentation
- [x] 2.3 Add the SQL stores in `internal/infrastructure/kube/store/` (instances, databases, users, backup runs, operations), project-scoped like the compute stores; verify with `store_test.go` envtests

## 3. Application layer and Cloud SQL Admin API

- [x] 3.1 Add `internal/application/sql` (insert, get, list, patch, update, delete, restart of instances; databases; users; tiers; flags; connectSettings; operations; quota check), with in-memory fakes in `internal/application/apptest`; verify with `service_test.go`
- [x] 3.2 Add `internal/infrastructure/httpapi/sqlv1beta4` (handlers, routes with permissions, Google JSON shapes for `sql#instance`, `sql#database`, `sql#user`, `sql#operation`, `sql#tiersList`, `sql#flagsList`, `sql#connectSettings`), `name`/`host` query parameters for users, and 501 for out-of-scope calls; verify with `handler_test.go`
- [x] 3.3 Wire the service under `/sql/` in `internal/wiring` with the "no SQL backend" 501 path, add the DEEP.md REST rows checked by `deepdoc_test.go`, and verify `go test ./internal/wiring/...`
- [x] 3.4 Add the e2e-local coverage: `gcloud sql instances create/describe/list/patch/delete`, `gcloud sql databases` and `gcloud sql users` with `api_endpoint_overrides/sql`, and OpenTofu `google_sql_database_instance`, `google_sql_database`, `google_sql_user` with `sql_custom_endpoint` in `test/e2e/{run.sh,terraform/main.tf}`; verify `TF_BIN=tofu make e2e-local` passes

## 4. Instance controller on CNPG (zonal, no networking yet)

- [x] 4.1 Add the SQL backend gate: `sqlBackend.enabled` chart value, the startup kind check (CNPG kinds; `ObjectStore` with a backup store), and per-project-namespace rights in `deploy/chart/cloud-in-k8s/templates/rbac.yaml` and the project role binding; verify with `manager_test.go` and `test/chart/validation.sh`
- [x] 4.2 Add chart values for tiers, versions (images by digest), quota, storage class and CNPG operator namespace, with render-time checks (digest, duplicates); verify `make chart-lint` and new cases in `test/chart/validation.sh`, and document them in `docs/install.md`
- [x] 4.3 Add the `SQLInstance` reconciler: CNPG `Cluster` per decision 2 (image, resources, storage, `enableSuperuserAccess: false`, `pg_hba`, `cloudsqlsuperuser`, flags, hibernation), status (`RUNNABLE`, `serverCaCert` from `<cluster>-ca`, settings version), restart through CNPG's restart annotation, deletion and deletion protection; verify with envtests in `controller/sql_test.go` using a fake CNPG status
- [x] 4.4 Add the `SQLDatabase` (CNPG `Database`, owner `cloudsqlsuperuser`, built-ins kept) and `SQLUser` (managed role with the verifier Secret, `postgres` listed but refused) reconcilers; verify with envtests
- [x] 4.5 Add the per-instance NetworkPolicy of decision 8 and verify its rendered rules in an envtest

## 5. Front proxy and private IP

- [x] 5.1 Add `internal/infrastructure/sqlproxy` (TCP forwarder with per-listener source filter) and the `sql-proxy` subcommand in `cmd/cloud-in-k8s`; verify with unit tests covering forwarding, an unauthorized source closed before dialing, and target unavailable
- [x] 5.2 Add the proxy Deployment to the instance reconciler (one replica, `Recreate`, restricted security context, readiness on the target) and the private side: a `/28` `ProducerSubnetwork` from `allocatedIpRange`, fixed address and routes annotations, roll on subnetwork change, `FAILED_PRECONDITION` without a connection; verify with envtests
- [x] 5.3 Add the `test/e2e/sql/run.sh` dataplane suite and its CI job "Cloud SQL on CloudNativePG" in `.github/workflows/ci.yml` (kind, Kube-OVN, Multus, CNPG): a workload on the private network connects with `sslmode=verify-ca`, creates a database and a user through the API and logs in; another network cannot connect; `postgres` cannot log in; `COPY … FROM PROGRAM` is refused; verify the job passes on the PR
- [x] 5.4 Write `docs/services/cloud-sql.md` (gcloud and Terraform setup, methods, behaviour, mapping, differences) and the README / DEEP.md rows for instances, databases, users and private IP

## 6. Public IP

- [x] 6.1 Prove on kind that a pod attaches to the external network NAD at the address of a Kube-OVN `Vip` (per-attachment address annotation); if it does not, switch to the fallback of the design's risks and record it in design.md. Outcome: it does not (Kube-OVN v1.17 allocates on an attachment only for a NAD with kube-ovn IPAM, which the shared external NAD cannot have); the platform reserves a `Vip` and the proxy's init container configures the address, see design.md decisions 4 and 5
- [x] 6.2 Add the `sql-proxy-routes` init subcommand (netlink address, source rule and table, gratuitous ARP; `NET_ADMIN` and `NET_RAW` only) and the public side of the instance reconciler (Vip admitted against the external pool, external attachment, `authorizedNetworks` on the listener, release on `ipv4Enabled` off); verify with unit tests and envtests
- [x] 6.3 Extend the dataplane suite: an authorized source connects to the public address, an unauthorized one is closed, an instance with public IP only works; verify in CI, and document the public IP and the cross-namespace attachment in `docs/services/cloud-sql.md` and the install hardening section

## 7. High availability and settings changes

- [x] 7.1 Map `REGIONAL` to two instances with preferred anti-affinity, `secondaryGceZone`, and zonal/regional changes; verify with envtests
- [x] 7.2 Apply tier, disk growth, flags and activation policy changes through patch/update with operations that end when CNPG reports the change; verify with envtests and the e2e-local patch steps
- [x] 7.3 Extend the dataplane suite: delete the primary pod of a `REGIONAL` instance and reconnect to the same private address; stop and start an instance with `activationPolicy`; verify in CI and document failover and hibernation in `docs/services/cloud-sql.md`

## 8. Backups, restore and clone

- [x] 8.1 Add the `sql.backupStore` chart values, the credentials copy into project namespaces, and the per-instance `ObjectStore`, WAL archiver and `ScheduledBackup` of decision 7; verify with envtests and `test/chart/validation.sh` cases (missing bucket or credentials)
- [x] 8.2 Add backup runs: `SQLBackupRun` for on-demand runs, automated runs read from CNPG `Backup`s, numeric ids, list/get/insert/delete in the API with `BACKUP_VOLUME` operations; verify with handler and envtests
- [x] 8.3 Add `restoreBackup` (recovery bootstrap of the target, restore counter, same addresses) and `clone` (new instance from the source's store, `pointInTime` or a first on-demand backup, quota); verify with envtests
- [x] 8.4 Extend the dataplane suite with MinIO and the Barman Cloud plugin: on-demand backup, drop a table, restore and find it; clone to a point in time before a deletion; verify in CI, and document backups, retention mapping and deleted runs in `docs/services/cloud-sql.md` and `docs/install.md`

## 9. Integration checks

- [x] 9.1 Run `make lint`, `make test`, `make chart-lint`, `test/chart/validation.sh`, `shellcheck`, `openspec validate cloud-sql --strict` and `TF_BIN=tofu make e2e-local`, and verify all pass
- [x] 9.2 Verify every CI job of `.github/workflows/ci.yml` passes on the PR, including "Cloud SQL on CloudNativePG"
