# Proposal

## Why

Cloud SQL is the managed database most Google Cloud deployments start with. Terraform modules
and `gcloud sql` scripts create a PostgreSQL instance, its databases and users, give it a
private IP through private services access (merged in #31), often a public IP filtered by
authorized networks, and turn on backups. The platform serves the networking around it but no
database. CloudNativePG (CNPG) runs PostgreSQL on Kubernetes with failover, managed roles,
declarative databases and Barman backups, which maps closely to what Cloud SQL offers for
PostgreSQL. This change adds the Cloud SQL Admin API on top of it, so that the google
provider's `google_sql_*` resources and `gcloud sql` work against the platform unchanged.

## What Changes

- **Cloud SQL Admin API** below `/sql/v1beta4/`, the version gcloud and the google provider
  call (`api_endpoint_overrides/sql`, `sql_custom_endpoint`):
  - instances: insert, get, list, patch, update, delete, restart, clone (with `pointInTime`)
    and restoreBackup;
  - databases and users of an instance;
  - tiers, flags and `connectSettings`;
  - operations get and list;
  - backupRuns: list, get, insert (on demand) and delete.
- **Instances are PostgreSQL only**: `POSTGRES_16`, `POSTGRES_17` and `POSTGRES_18`, each
  mapped in the chart to a CNPG image pinned by digest. Other engines and versions are refused.
  The tiers `db-f1-micro` and `db-g1-small` come from the chart, which operators can extend.
- **Availability**: `ZONAL` runs one PostgreSQL server, `REGIONAL` two, with automatic
  failover. Either way the instance keeps its addresses across failovers and restarts.
- **Private IP**: an instance whose `ipConfiguration.privateNetwork` names a network with a
  Service Networking connection takes a block from the connection's ranges
  (`allocatedIpRange` names one) and gets a private address in it, reachable from that network
  only.
- **Public IP**: with `ipv4Enabled`, the instance gets an address from the installation's
  external network, and only sources in `authorizedNetworks` can connect to it. It works
  without a private network, as on Google Cloud.
- **TLS**: connections are TLS end to end to PostgreSQL. `serverCaCert` and `connectSettings`
  give the CA that signs the server's certificate; `sslMode` / `requireSsl` decide whether
  clear-text connections are refused.
- **Settings**: `activationPolicy` `NEVER` stops the instance and keeps its data; growing
  `dataDiskSizeGb` grows the volume, shrinking it is refused; `deletionProtectionEnabled`
  blocks deletion; `databaseFlags` from a published allowlist apply to the server; `userLabels`
  are kept. Settings that mean nothing here (`diskAutoresize`, `diskType`, `pricingPlan`,
  `maintenanceWindow`, `insightsConfig`, …) are accepted and reported back unchanged. Updates
  check `settingsVersion`, as Terraform expects.
- **Databases and users**: databases are created with UTF8, users are `BUILT_IN` PostgreSQL
  roles with a password. As on Google, API users belong to `cloudsqlsuperuser`: they create
  databases and roles and read and write all data, but are never superusers. Unlike Google, the
  `postgres` user is listed but cannot log in, and `rootPassword` is refused: on CloudNativePG
  `postgres` is a real superuser, which could run programs on the database server. Passwords
  are never stored in clear by the platform.
- **Backups** to an S3-compatible store configured in the chart: `backupConfiguration.enabled`
  takes a daily backup at `startTime`, keeping `retainedBackups`; `pointInTimeRecoveryEnabled`
  archives WAL continuously. `restoreBackup` replaces an instance's data with a backup, and
  `clone` with `pointInTime` creates a new instance from the WAL archive.
- **Limits**: per-project quota of Cloud SQL instances (default 4).
- **Permissions**: `cloudsql.instances.*`, `cloudsql.databases.*`, `cloudsql.users.*`,
  `cloudsql.backupRuns.*`; roles `roles/cloudsql.admin`, `roles/cloudsql.editor`,
  `roles/cloudsql.viewer` and `roles/cloudsql.client`; `owner`, `editor` and `viewer` gain the
  permissions of their level.
- **An optional SQL backend**: the chart enables it with `sqlBackend.enabled`. It needs the CNPG
  operator (1.26 or later), and, for backups, the CNPG Barman Cloud plugin and a bucket.
  Without the backend, the API answers `UNIMPLEMENTED`. Private IP also needs the network
  backend, public IP its external network.
- **Verification**:
  - the real `gcloud sql` and OpenTofu (`google_sql_database_instance`, `google_sql_database`,
    `google_sql_user`) against the in-process gateway;
  - a new CI job on kind with Kube-OVN, CNPG, the Barman Cloud plugin and MinIO: a workload on a
    tenant network connects to the private IP, a REGIONAL instance survives a failover, a source
    outside `authorizedNetworks` is refused on the public IP, a backup is restored and an
    instance is cloned to a point in time.

Out of scope, answered `UNIMPLEMENTED` or documented as a difference:

- MySQL and SQL Server;
- read replicas, failover replicas and `failover` / `switchover` calls;
- Private Service Connect (`pscConfig`);
- the Cloud SQL Auth Proxy and connectors (they need ephemeral client certificates);
- client certificates (`sslCerts`), IAM database authentication, password policies;
- import and export, the Data API, Query Insights;
- cross-region backups, backup locations, deleting a backup's data before its retention ends
  (deleting a backup run removes it from the list only);
- logging in as `postgres` and `rootPassword` (see above);
- reuse of an instance name: Google refuses it for a week after deletion, the platform does not.

## Capabilities

### New Capabilities

- `sql-instances`: Cloud SQL instances: lifecycle, tiers and versions, availability, private
  and public IP, TLS, settings, operations, tiers, flags and connect settings.
- `sql-databases`: the databases of an instance.
- `sql-users`: the users of an instance and their passwords.
- `sql-backups`: backup configuration, backup runs, restore and point-in-time clone.

### Modified Capabilities

- `iam`: Cloud SQL permissions and the four `roles/cloudsql.*` roles.
- `api-gateway`: the gateway serves a new service prefix, `/sql/`.
- `platform-delivery`: the optional SQL backend, its chart values (tiers, versions, quota,
  backup store), its prerequisites, and the objects made for an instance following it.

## Impact

- Branch: `feat/cloud-sql`, on `main` after private services access (#31).
- New code:
  - domain: `internal/domain/sql/` (instance, settings, tiers, versions, users, databases, backups);
  - application: `internal/application/sql/`;
  - HTTP: `internal/infrastructure/httpapi/sqlv1beta4/`;
  - kinds `SQLInstance`, `SQLDatabase`, `SQLUser` and `SQLBackupRun` in
    `internal/infrastructure/kube/apis/v1alpha1/`, a minimal CNPG and Barman Cloud API package
    in `internal/infrastructure/kube/apis/cnpg/`, their stores, and controllers for instances,
    databases, users and backup runs;
  - the `sql-proxy` subcommand of the platform image (`cmd/`, `internal/infrastructure/sqlproxy/`).
- Changed code: `internal/domain/iam/roles.go`, `internal/wiring/` (routes, services,
  `deepdoc_test.go` rows), `kube/controller/manager.go`, `kube/kubetest/`, the Helm chart
  (values, CRDs, RBAC, schema checks), `test/chart/validation.sh`, `test/e2e/` (local suite,
  Terraform fixture, new `test/e2e/sql/` dataplane suite), `.github/workflows/ci.yml`.
- Docs: `DEEP.md`, `README.md` (status, roadmap, endpoints), `docs/install.md`,
  `docs/services/iam.md` and the new `docs/services/cloud-sql.md`.
- New dependency: CNPG and its Barman Cloud plugin on the cluster when the backend is enabled.
  No new Go module beyond what the API types need.
- Cluster footprint per instance: a CNPG `Cluster` (one or two pods and volumes), one front
  proxy pod, a producer subnetwork when private, an address of the external network when public,
  and, with backups, an `ObjectStore`, a `ScheduledBackup` and objects in the bucket.
