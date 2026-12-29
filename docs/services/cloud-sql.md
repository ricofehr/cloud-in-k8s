# Cloud SQL

The gateway serves the **Cloud SQL Admin API v1beta4** under `/sql/`: PostgreSQL instances, their
databases and users, the tiers and the database flags. An instance is a
[CloudNativePG](https://cloudnative-pg.io/) cluster in the project's namespace; a tenant reaches
it on a private address of its VPC network, through private services access.

Cloud SQL is served when the installation enables the **SQL backend** (`sqlBackend.enabled`, with
CloudNativePG installed, see [install.md](../install.md#sql-backend)). Private addresses also need
the **network backend**. Without the SQL backend every method answers `501 UNIMPLEMENTED`.

## Client configuration

`gcloud` adds `sql/v1beta4/` to the override of the SQL API itself, so its override is the
**gateway root**. Terraform's `sql_custom_endpoint` is used as it is and must end in
`/sql/v1beta4/`:

```sh
export CLOUDSDK_API_ENDPOINT_OVERRIDES_SQL=https://cloud.example.com/
```

```hcl
provider "google" {
  sql_custom_endpoint = "https://cloud.example.com/sql/v1beta4/"
}
```

Supported Terraform resources: `google_sql_database_instance`, `google_sql_database` and
`google_sql_user`.

## Private IP: the steps

An instance with a private address needs, in its project, the same preparation as on Google
Cloud: a network with a subnetwork, a range reserved for private services access, and the
connection of the network to the service producer. The range and the connection are described in
[service-networking.md](service-networking.md).

```sh
gcloud compute networks create main --subnet-mode=custom
gcloud compute networks subnets create apps --network=main --region=us-central1 --range=10.10.0.0/24
gcloud compute addresses create private-services --global --purpose=VPC_PEERING \
  --addresses=10.60.0.0 --prefix-length=16 --network=main
# gcloud has no override for Service Networking: use Terraform or the REST call of
# service-networking.md to connect the network with the range.

gcloud sql instances create db --region=us-central1 --database-version=POSTGRES_17 \
  --tier=db-f1-micro --network=main --no-assign-ip
gcloud sql databases create app --instance=db
gcloud sql users create app-user --instance=db --password='a printable ASCII password'
gcloud sql instances describe db --format='value(ipAddresses[0].ipAddress)'
```

With Terraform, `privateNetwork` is the network's id and `allocated_ip_range` names the reserved
range:

```hcl
resource "google_sql_database_instance" "db" {
  name             = "db"
  region           = "us-central1"
  database_version = "POSTGRES_17"
  depends_on       = [google_service_networking_connection.private_services]

  settings {
    tier = "db-f1-micro"
    ip_configuration {
      ipv4_enabled       = false
      private_network    = google_compute_network.main.id
      allocated_ip_range = google_compute_global_address.private_services.name
    }
  }
}
```

A network with no connection to the service producer is refused: the operation ends with
`FAILED_PRECONDITION`, and its message says the network needs a private services connection. Make
the connection, then create the instance again.

## Supported methods

Paths come after `/sql/v1beta4/projects/{project}`. Every method needs the Google permission of
the same name, such as `cloudsql.instances.create`, on the project.

| Resource | Methods | Path |
|---|---|---|
| Instances | `insert`, `list`, `get`, `patch`, `update`, `delete`, `restart`, `connectSettings`, `restoreBackup`, `clone` | `/instances`, `/instances/{instance}`, `/instances/{instance}/restart`, `/instances/{instance}/connectSettings`, `/instances/{instance}/restoreBackup`, `/instances/{instance}/clone` |
| Backup runs | `insert`, `list`, `get`, `delete` | `/instances/{instance}/backupRuns`, `/instances/{instance}/backupRuns/{id}` |
| Databases | `insert`, `list`, `get`, `patch`, `update`, `delete` | `/instances/{instance}/databases` |
| Users | `insert`, `list`, `get`, `update`, `delete` | `/instances/{instance}/users` |
| Operations | `list`, `get` | `/operations` |
| Tiers | `list` | `/tiers` |

`flags.list` is the one method outside the project: `GET /sql/v1beta4/flags`, which any
authenticated caller may call.

Every change answers with an operation. The platform keeps no operation records: an operation is
named by the change it tracks, and it is done when the instance has reached the state asked for,
or has failed to.

## Behaviour

- **Versions and tiers.** The installation lists the versions (`POSTGRES_16`, `POSTGRES_17`,
  `POSTGRES_18` by default; nothing older than `POSTGRES_16` can be listed, because the roles of
  users can create roles, which only PostgreSQL 16 and later bounds) and the tiers (`db-f1-micro` and `db-g1-small` by default). A tier
  fixes the processor time and the memory of each server, which are requested in full, and the
  largest data disk. The version cannot change after the instance is created.
- **Availability.** `ZONAL` runs one server. `REGIONAL` runs two, a primary and a standby that
  takes over (see Failover). Servers spread over hosts and zones when the cluster has them, and
  run together on a cluster that has a single node: the spreading is a preference, so a small
  cluster still runs a `REGIONAL` instance, without the protection of a second host. `gceZone`
  is the first zone of the region and, for `REGIONAL`, `secondaryGceZone` the second: a nominal
  placement, not one the scheduler guarantees. Changing the type adds or removes the standby.
- **Failover.** A `REGIONAL` instance has a primary and a standby that CloudNativePG keeps in
  sync with streaming replication. When the primary's pod goes away, CloudNativePG promotes the
  standby and rebuilds the lost server as the new standby. The instance's addresses do not
  change: the front end always forwards to whichever server is the primary, so clients connect
  to the same private and public addresses as before. Connections open at the time end, and new
  ones fail for a short while, usually under a minute, until the standby is the primary; clients
  need to reconnect. The standby replicates asynchronously: what was committed in the last
  instants before an abrupt loss of the primary may not have reached it.
- **Stopping and starting.** `activationPolicy` `NEVER` hibernates the instance: the servers are
  removed, the data volumes are kept, and so are the addresses and the front end that holds
  them. The API keeps reporting the state `RUNNABLE` with `settings.activationPolicy` `NEVER`,
  as Google's does, and `gcloud` shows such an instance as `STOPPED`. While it is stopped every
  connection fails and nothing runs to answer it. `ALWAYS` starts the servers again on the same
  volumes, with all the data, and the instance answers at the same addresses once they are up.
  A `REGIONAL` instance comes back with both
  servers.
- **Changing settings.** `patch` and `update` change the tier (each server restarts with the
  tier's processor time and memory), grow the data disk (a smaller size is refused with `400`),
  set the database flags and stop (`activationPolicy` `NEVER`, which keeps the data and the
  addresses) or start the instance. The operation stays `RUNNING` until the servers show the
  change: the right number of servers running with the tier's resources, volumes of the size
  asked for, the cluster stopped or started. A flag that only a restart applies (`max_connections`
  is one) restarts the servers, and its operation ends when they run with it. A flag PostgreSQL
  only reloads leaves no such sign, so its operation ends when the cluster has taken the change
  and is healthy again.
- **The private network is fixed.** `privateNetwork` and `allocatedIpRange` cannot be changed or
  cleared once an instance has them: `patch` and `update` answer `400`. An instance with a public
  address only can be given a private network.
- **Private IP.** The instance takes a `/28` block of a range reserved in its network, and a
  front end of the platform listens on the first address of the block after its gateway, port
  5432. That address is reported in `ipAddresses` with type `PRIVATE`. Workloads of the network
  reach it through the subnetworks' routes; another network never does, whatever its ranges are.
  An instance with no private network and no external network has no address, and is refused.
- **Public IP.** With `ipv4Enabled` the instance also takes an address of the installation's
  external network, reported in `ipAddresses` with type `PRIMARY` (before the private one), and
  the same front end listens on it, port 5432. An instance with `ipv4Enabled` and no private
  network has that address only. The platform reserves the address and keeps it for as long as
  `ipv4Enabled` is true, whatever happens to the front end: it is the same after the front end
  is replaced, and no other workload is given it. Turning `ipv4Enabled` off removes the
  `PRIMARY` address and gives the address back; turning it on takes one again, not necessarily
  the same. The address counts against the project's quota of addresses in use (`inUseAddresses`)
  with the external addresses of its Compute instances, which count the public addresses of
  its SQL instances in turn; a project at its quota is refused with the
  quota error as the operation's error. An installation with no external network refuses
  `ipv4Enabled`.
- **Authorized networks.** `authorizedNetworks` lists the addresses and ranges that may connect
  to the public address, and the front end enforces it: a connection from another source is
  closed before it reaches PostgreSQL. An instance with `ipv4Enabled` and no authorized network
  accepts nobody, unlike Google Cloud's `0.0.0.0/0` convention; list `0.0.0.0/0` to open it
  to everyone. A change of the list takes effect within seconds and replaces the front end's
  pod, with a short pause in new connections. The list has no effect on the private address.
- **Users.** A user is a PostgreSQL role with a password, created through the API, and a member
  of `cloudsqlsuperuser`, the role that owns the databases: it may create objects in them, create
  databases and roles, and read and write every table, but it is no superuser, and cannot read or
  write files of the server nor run a program on it (`COPY ... FROM PROGRAM` is refused). The `postgres` user is listed, but it cannot be given a
  password and cannot log in: `rootPassword` is refused at creation, and a password set for
  `postgres` is refused. Passwords hold printable ASCII characters only. They are never
  returned, and the platform keeps only a SCRAM-SHA-256 verifier. `streaming_replica`, the role the
  servers replicate with, and `cloudsqladmin` are reserved like `postgres`. A deleted user stays deleted: the instance
  remembers the names, and drops the role again if a restore or a clone brings it back. Users and
  databases can be created, changed and deleted only on a running instance: a stopped one, or one
  that is being deleted, refuses them. The servers are initialised with a database `cloudsqladmin`
  owned by a role of the same name, as Google's are; the role cannot log in, so no login exists that
  the API does not list, and the password CloudNativePG keeps for it in the `<instance>-app` Secret
  of the project's namespace opens nothing. The database is built in, like `postgres`, and is not
  listed.
- **TLS.** The server presents a certificate signed by the CA of the instance, which
  `serverCaCert` reports. Connect with `sslmode=verify-ca` and that certificate as the root
  certificate. `verify-full` does not work: the certificate names the services of the cluster,
  not the private address of the instance. With `sslMode` `ENCRYPTED_ONLY` or
  `requireSsl`, connections without TLS are refused; otherwise they are accepted. Client
  certificates are not supported: `sslMode` `TRUSTED_CLIENT_CERTIFICATE_REQUIRED` is refused with
  HTTP 400 `INVALID_ARGUMENT`, as it would promise a check the platform does not make.
- **The source address is the front end's.** The server sees every connection as coming from the
  front end of the instance, not from the client, on the public address as on the private one:
  its logs and `pg_stat_activity` show that address. `authorizedNetworks` is therefore enforced by
  the front end, on the public side only; the private side's reach is that of the network's own
  routes and firewall rules. Each side listens on its own interface, so a client of the external
  network that routes to the private address is refused, and the public address does not answer
  on the private network.
- **The front end follows the network.** The front end routes the ranges of the subnetworks of
  its network through its block's gateway. Creating, resizing or deleting a subnetwork of the
  network restarts it with the new routes: open connections end, and new ones succeed within
  seconds.
- **Backups.** See [Backups](#backups): they need a backup store on the installation.
- **Refused.** Read replicas, private service connect, customer-managed encryption keys,
  password policies and connection pooling are refused with `400`; the rest of the Admin API
  answers `501`. Settings the platform has no state for, such as `maintenanceWindow`, are kept
  and returned as sent.

## Backups

An installation that names a backup store (`sql.backupStore`, an S3 bucket, see
[install.md](../install.md#backups)) serves backups. Without one, turning backups on, taking a
backup and restoring or cloning an instance are refused with `400`.

```sh
gcloud sql instances create db --region=us-central1 --database-version=POSTGRES_17 \
  --tier=db-f1-micro --network=main --no-assign-ip \
  --backup --backup-start-time=03:00 --retained-backups-count=7 --enable-point-in-time-recovery
gcloud sql backups create --instance=db
gcloud sql backups list --instance=db
gcloud sql instances restore-backup db --backup-id=1767000000000
gcloud sql instances clone db db-before-the-mistake --point-in-time=2026-12-28T10:30:00Z
gcloud sql backups delete 1767000000000 --instance=db
```

- **Automated backups.** With `backupConfiguration.enabled` an instance is backed up every day at
  minute 0 of the hour of `startTime` (UTC): the minutes of `startTime` are ignored, and the run
  is listed with type `AUTOMATED`. An instance whose backups are turned off keeps the runs it
  has; its schedule is suspended.
- **Retention is a window of days.** The store keeps a *recovery window*: `retainedBackups`
  (1 to 365, default 7) becomes that many days, not that many backups. A backup, automated or
  on-demand, is dropped from the store when it is older than the window and a newer one covers it;
  on-demand runs follow the same window. `retentionUnit` is not read, and reads back as `COUNT`.
- **Point-in-time recovery.** The write-ahead log of an instance with backups is archived
  continuously, which is what a restore or a clone to a time reads: the log is kept for the same
  recovery window as the backups. `pointInTimeRecoveryEnabled` is what allows
  `clone --point-in-time` on the instance; it needs backups turned on. A patch that turns backups
  off (`gcloud sql instances patch --no-backup`) turns point-in-time recovery off with them,
  unless it asks for it to stay on, which is refused. A moment is recoverable
  from the end of the oldest backup kept until the last segment of log archived, which is a
  full segment or the one the archive timeout (minutes) closed: a time within the last minutes
  may not be recoverable yet. `transactionLogRetentionDays` is accepted and returned as sent
  but does not shorten or lengthen the window.
- **Backup runs.** `insert` takes an on-demand backup and answers a `BACKUP_VOLUME` operation that
  ends when the run does; the instance must be running. A run has a numeric `id` (its creation
  time in milliseconds, as Google's ids are numbers), a `type` (`ON_DEMAND` or `AUTOMATED`), a
  `status` (`ENQUEUED`, `RUNNING`, `SUCCESSFUL`, `FAILED`), `startTime` and `endTime`. Runs are
  listed newest first.
- **Deleting a run.** `delete` removes the run from the list and from what can be restored. The
  files stay in the store until the recovery window drops them: deleting a run does not make
  room in the bucket at once. A run whose backup the window has dropped is deleted by the
  platform, so it is no longer listed, and a restore that still names it is refused before
  anything is replaced.
- **Restore.** `restoreBackup` replaces **all** the data of the target with a successful run of
  an instance of the same project, of the same major version: the target's current data, and
  every change made since the run, are gone. The target keeps its name, addresses, settings and
  the users created through the API, and the operation (`RESTORE_VOLUME`) is `RUNNING` until the
  new primary is ready, which recreates the database servers: expect minutes of downtime. The
  servers are made again, so **the server CA certificate changes**: read `serverCaCert` again
  before connecting with `sslmode=verify-ca`. The archive of the restored data starts apart from
  the one it was restored from: the platform takes a backup of the restored instance as soon as
  the restore completes, outside the list of runs, so that its history can be cloned to a point in
  time from then on. A restore of a run of **another** instance also gives the target that
  instance's users (as a clone does), and the users it deleted stay deleted. A restore whose run
  cannot be recovered from (the run is gone, or its backup was pruned) ends its operation with
  an error and replaces nothing: the instance keeps its data and goes on applying changes.
- **Clone.** `clone` creates `cloneContext.destinationInstanceName` with the source's version,
  region and settings, addresses of its own, and counts toward the instance quota. With
  `pointInTime` it holds the data as the source was at that moment, which must be in the
  recovery window and not in the future (the source needs point-in-time recovery on). A source
  that was restored writes a history of its own from its restore on: a time before the first
  backup of that history is refused, as is any time until that backup is complete. Without a time,
  the clone takes a backup of the source first and starts from it. The clone has the users of
  the source, with their passwords, and none that the source deleted. The operation ends when
  the clone is `RUNNABLE`. A partial clone (`databaseNames`) is refused. A time that cannot be
  recovered ends the operation with an error and leaves no clone.
- **Where the files are.** Each instance writes to its own place in the bucket,
  `<bucket>/<project number>/<instance uid>/`, so an instance created again under the same name
  starts with no run and no log of the one before. A restored server writes below
  `<instance uid>-<n>`, `n` counting the restores. The recovery window drops old backups while
  the instance exists, but the files **stay in the bucket after the instance is deleted**:
  nothing deletes them any more. Set a lifecycle rule on the bucket to expire them, and treat the
  bucket as holding the data of every project.
- **Not served.** Backup locations and customer-managed keys for backups.

## Mapping to the cluster

| Cloud SQL | Kubernetes |
|---|---|
| Instance | `SQLInstance` and its CloudNativePG `Cluster`, in the project namespace |
| Database | `SQLDatabase` and a CloudNativePG `Database` |
| User | `SQLUser`, a managed role of the `Cluster`, and a Secret holding the password verifier |
| Private block | a `ProducerSubnetwork` owned by the instance, `/28`, in the reserved range |
| Front end | a Deployment `sql-<instance>-proxy`, one pod attached to the block and, with a public address, to the external network |
| Public address | a Kube-OVN `Vip` on the external subnet, owned by the instance |
| Backups | an `ObjectStore` and a `ScheduledBackup` of the instance, and the Barman Cloud plugin entry of its `Cluster`; the credentials of the store are copied into the project namespace |
| On-demand backup run | a `SQLBackupRun`; automated runs are the `Backup` objects of the schedule |

Deleting an instance removes the front end, the block and the cluster, with its volumes.

## Differences from Google Cloud

- PostgreSQL only; MySQL and SQL Server versions are refused.
- The tiers are those of the installation, not Google's catalogue.
- No Cloud SQL Auth Proxy and no IAM database authentication: clients connect to the private
  address with a user and a password.
- Backups are those of [Backups](#backups), with the differences listed there; no read replicas.
  The public address is not reachable from the
  internet by itself: it is an address of the installation's external network, and who can reach it
  depends on that network. Connections to it are proxied, so the server never sees the client's
  address.
- The disk of an instance grows with the volume expansion of its StorageClass; it cannot shrink.
