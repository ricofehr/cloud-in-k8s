# Design

## Context

See proposal.md for the motivation and scope. The platform already has the pieces Cloud SQL
sits on:

- custom resources in the project namespace `cloud-<projectId>` as the datastore, written by the
  gateway and reconciled by single-purpose controllers (`internal/infrastructure/kube/controller/`);
- stateless operations: an operation name is an encoded `operation.Ref` (kind, resource, UID,
  generation), and `operations.get` derives its state from the resource's conditions;
- optional backends gated by chart values (`computeBackend`, `networkBackend`), with a startup
  check that the backend's kinds exist and minimal hand-written API types for third-party kinds
  (`kube/apis/{cdi,kubevirt,kubeovn,nad}`);
- private services access: a `ProducerSubnetwork` gives a block of a connection's ranges as a
  Kube-OVN `Subnet` of the producer VPC plus a NAD in the project namespace, with its gateway in
  status. Pods join it with `k8s.v1.cni.cncf.io/networks`, a fixed address through
  `<nad>.<ns>.ovn.kubernetes.io/ip_address`, and routes to the tenant subnetworks through
  `<nad>.<ns>.ovn.kubernetes.io/routes` (as the PSA dataplane test does);
- the external network: a Kube-OVN `Subnet` attached through a macvlan NAD in Kube-OVN's
  namespace, from which static addresses are held as Kube-OVN `Vip`s (`controller/address.go`).

CloudNativePG (CNPG) 1.26+ gives `Cluster` (instances, image, resources, storage, managed roles,
`postgresql.parameters`, `pg_hba`, hibernation through the `cnpg.io/hibernation` annotation),
`Database`, `Backup`, `ScheduledBackup`, and, with the Barman Cloud plugin, `ObjectStore` and
recovery bootstrap from an object store, including to a target time.

## Goals / Non-Goals

**Goals:**

- one CNPG `Cluster` per instance, sized by its tier, holding the data;
- addresses that never move, whichever pod is primary, on the private and the public side;
- no tenant code path into a pod on the cluster network (no superuser, contained pods);
- every Cloud SQL call gcloud and the google provider make for the in-scope resources answered
  with Google's shapes, codes and operation types.

**Non-Goals:**

- connection pooling, replicas, PSC, the Auth Proxy (see proposal);
- surviving the loss of the front proxy's node without a short interruption: the proxy is one
  pod, rescheduled on failure;
- per-instance credentials in the backup store.

## Decisions

### 1. Four custom resources, CNPG objects as their backend

`SQLInstance`, `SQLDatabase`, `SQLUser` and `SQLBackupRun` (on-demand runs) in the project
namespace, owned by `SQLInstance` except the instance itself. The gateway writes them; the
controllers derive everything else. Automated backup runs are read from CNPG `Backup` objects,
so the API lists `SQLBackupRun` objects and the instance's automated `Backup`s together.

Alternatives: driving CNPG directly from the gateway would leave no place for the platform's
own state (settings version, addresses, failed reasons) and break the "custom resources are the
datastore" design.

Operations reuse `operation.Ref` with Cloud SQL operation types (`CREATE`, `UPDATE`, `DELETE`,
`RESTART`, `CLONE`, `RESTORE_VOLUME`, `BACKUP_VOLUME`, `CREATE_DATABASE`, `UPDATE_DATABASE`,
`DELETE_DATABASE`, `CREATE_USER`, `UPDATE_USER`, `DELETE_USER`) under
`/sql/v1beta4/projects/{project}/operations/{op}`. `operations.list?instance=` lists the
operations that the instance's resources' current and last generations stand for; older ones
are not kept, as for the platform's other services.

### 2. The CNPG `Cluster` of an instance

- `instances`: 1 for `ZONAL`, 2 for `REGIONAL`; preferred pod anti-affinity by host and zone, so
  a single-node cluster still runs a `REGIONAL` instance.
- the zones the instance reports: `gceZone` is the region's first zone and, for `REGIONAL`,
  `secondaryGceZone` its second (the first again in a region that has one). The scheduler only
  prefers other zones, so they are the platform's nominal placement, not a guarantee; a
  `locationPreference` a caller sends is kept and reported back as sent, without effect.
- `imageName`: the version's image pinned by digest in the chart catalogue.
- `resources` and `storage.size`: from the tier and `dataDiskSizeGb`, on the chart's
  `sql.storageClass`. Growing the size is a CNPG volume expansion; the class must allow it.
- `enableSuperuserAccess: false`, and `pg_hba` refuses `postgres` from the network and requires
  `hostssl` when the instance requires TLS.
- managed roles: `cloudsqlsuperuser` (`NOLOGIN`, `CREATEDB`, `CREATEROLE`, in
  `pg_read_all_data`, `pg_write_all_data`, `pg_monitor`, `pg_signal_backend`), and one `LOGIN`
  role per `SQLUser`, in `cloudsqlsuperuser`. No role holds `pg_execute_server_program`,
  `pg_read_server_files` or `pg_write_server_files`; PostgreSQL 16+ `CREATEROLE` cannot grant
  `SUPERUSER` or those roles' admin option it lacks.
- `postgresql.parameters`: the instance's `databaseFlags`, checked in the domain against the
  allowlist the chart publishes per version (name, type, range, whether a restart is needed).
- `cnpg.io/hibernation: "on"` while `activationPolicy` is `NEVER`.

Alternative rejected (user decision): giving the API's `postgres` user the CNPG superuser. A
superuser can run programs in the pod (`COPY … FROM PROGRAM`), which sits on the cluster network
and, with backups on, holds the backup store's credentials.

### 3. Passwords as SCRAM verifiers

The gateway turns a password into a SCRAM-SHA-256 verifier (`internal/domain/sql`, 4096
iterations, random salt) before writing the `SQLUser`; the controller puts the verifier in the
role's password Secret, which PostgreSQL stores as is. No object holds a password in clear, and
the gateway needs no right on Secrets.

### 4. One front proxy per instance holds the addresses

A Deployment `sql-<backend name>-proxy` (one replica, `Recreate`, so the fixed address is never
claimed twice) runs `cloud-in-k8s sql-proxy`, a TCP forwarder from its listeners to the CNPG
Service `<cluster>-rw`, which always points at the primary. TLS passes through untouched.

- Private side: the pod joins the instance's producer subnetwork NAD at a fixed address (the
  block's first host after the gateway), with routes to the private network's subnetworks
  through the block's gateway. A change of those subnetworks changes the routes annotation, so
  the controller rolls the proxy (a few seconds without new connections).
- Public side: the pod joins the external network NAD as a plain layer 2 interface named `ext0`
  (`<namespace>/<nad>@ext0` in the Multus annotation, the NAD being the one the external
  subnet's provider names) and holds the address of a Kube-OVN `Vip` the instance reserves on
  the external subnet. The pod configures that address itself: Kube-OVN v1.17 allocates an
  address on an attachment only for a NAD whose CNI config has `ipam.type: kube-ovn`, and the
  shared external NAD must have none, because Cloud NAT gateways take no address of their own on
  it. The proxy accepts a connection on the public listener only when its source lies in
  `authorizedNetworks`, and closes it otherwise: an instance with no authorized network has a
  listener that closes every connection, never one that accepts them all.
- An init container (`cloud-in-k8s sql-proxy-routes`, using `vishvananda/netlink`) brings `ext0`
  up, adds the public address to it, and routes the replies: traffic from the public address uses
  a table (100) holding the on-link external route and a default route through the external
  gateway, while the default route of the pod stays on the cluster interface. The source rule
  also keeps strict reverse path filtering satisfied. It then sends a gratuitous ARP, since a
  recreated pod has a new MAC for the same address and the neighbours would otherwise keep the
  old one until their cache expires. It runs only when the instance has a public address.
  It is the one container that is not non-root: netlink changes and raw sockets need effective
  capabilities, which a non-root process of a container does not get. It runs as root with every
  capability dropped but `NET_ADMIN` (address, route and rule) and `NET_RAW` (the gratuitous ARP
  frame), no privilege escalation and a read-only root file system. The proxy itself stays
  non-root with no capability, and its health endpoint listens on the pod's cluster address only,
  not on the private or the public interface.

Alternatives considered:

- Pods of the CNPG cluster on the producer network directly: the primary's address changes on
  failover, so the private IP would not be stable.
- A Kube-OVN `SwitchLBRule` VIP selecting the primary: load balancers on a logical switch are not
  applied to traffic entering from the router port, which is where peered traffic arrives.
- A VIP moved by keepalived inside the CNPG pods: CNPG does not take arbitrary sidecars.
- `SO_BINDTODEVICE` replies without `NET_ADMIN`: needs a second default route of a lower
  priority, which the Kube-OVN routes annotation cannot express.

### 5. Addresses

- Private: each private instance creates a `ProducerSubnetwork` of `/28` on its connection, with
  `Range` set from `allocatedIpRange`; the instance is ready once the block is. A private network
  without a connection fails the operation with `FAILED_PRECONDITION`.
- Public: a `Vip` on the external subnet, admitted against the external pool like the static
  addresses of instances (`controller/address.go`) and counted against the project's in-use
  address quota. The `Vip` is kept, through the recreation of the proxy pod, as long as
  `ipv4Enabled` is true, so no other pod of the external subnet is handed its address; it is
  released when `ipv4Enabled` is turned off, once the proxy has rolled out without the public
  side, or when the instance is deleted. The proxy's pod sets the address up itself (decision 4).
  The quota counts the public addresses of Cloud SQL instances and of Compute instances together
  at the admission of a SQL instance; the admission of a Compute instance does not count the SQL
  ones.

### 6. TLS

CNPG issues the server certificate from its own CA (Secret `<cluster>-ca`). The controller copies
the CA certificate into the instance's status as `serverCaCert` (`cert`, `commonName`,
`sha1Fingerprint`, `expirationTime`, `certSerialNumber`). The server certificate names the
cluster's Services, not the instance's addresses, so `verify-ca` works and `verify-full` does
not, as with Google's server certificates for IP connections.

### 7. Backups with the Barman Cloud plugin

The chart's backup store (`sql.backupStore`: endpoint, bucket, region, credentials Secret) is
copied by the controller into each project namespace that has an instance with backups. Per
instance:

- an `ObjectStore` with `destinationPath s3://<bucket>/<project number>/<instance UID>/`, so an
  instance created again under the same name writes, and lists, elsewhere;
- the `Cluster` names the plugin as its WAL archiver and uses it for backups whenever backups are
  on: a base backup cannot be restored without the log written while it was taken. Point-in-time
  recovery only allows clones to a time;
- once a restore completes, a backup is taken under the restored servers' new name, outside the
  runs, so that their history can be cloned to a point in time at once;
- a `ScheduledBackup` at minute 0 of `startTime`'s hour; `retainedBackups` N becomes the store's
  recovery window of N days (on-demand runs follow the same window, documented);
- `serverName` is the instance UID plus a restore counter, so a restored server starts a new WAL
  archive instead of writing into the one it was restored from.

Backup run ids are the run's creation time in milliseconds (Google's are numeric too). Deleting a
run deletes its `Backup` object: the run is no longer listed or restorable, its files stay until
the window ends.

`restoreBackup` recreates the target's `Cluster` with `bootstrap.recovery` from the source's
`ObjectStore` and `backupID`, keeping its `SQLInstance`, proxy and addresses, then increments the
restore counter. `clone` creates a new `SQLInstance` whose `Cluster` bootstraps from the source's
store, to `recoveryTarget.targetTime` when a `pointInTime` is given, or from an on-demand backup
the clone takes first otherwise.

The pods hold the store's credentials. No database user can run code there (decision 2), and the
network policy of decision 8 keeps the pods from reaching anything but the store and the cluster.

### 8. Containment of the pods

A NetworkPolicy per instance: CNPG pods accept traffic from their proxy, from each other and from
the CNPG operator's namespace (chart value, default `cnpg-system`), and reach the cluster API,
DNS, each other and the backup store's endpoint. The proxy accepts 5432 only. The Kube-OVN
attachments of the proxy are not subject to Kubernetes network policies; access to them is the
producer network's peering and `authorizedNetworks`.

### 9. Backend gating, rights and placement in the code

- `sqlBackend.enabled` turns the API and the controllers on; without it the handlers answer 501
  through the same "no backend" path as Compute. Private IP needs the network backend, public IP
  its external network; their absence is a 400 on the insert.
- At startup the controller checks CNPG's kinds, and the plugin's `ObjectStore` when a store is
  configured, and stays not-ready naming what is missing.
- The controller's rights on CNPG kinds, Secrets, Deployments and NetworkPolicies are bound per
  project namespace, through the same mechanism as the rights instances need.
- Layers: `internal/domain/sql` (validation, tiers, versions, flags, settings versions, SCRAM),
  `internal/application/sql` (use cases, ports), `internal/infrastructure/httpapi/sqlv1beta4`,
  `internal/infrastructure/kube/{apis/cnpg,store,controller}`, `internal/infrastructure/sqlproxy`.

## Risks / Trade-offs

- [The front proxy is a single pod] → Recreate strategy and a fast reschedule; documented. A
  `REGIONAL` instance survives the loss of a database pod, not of the proxy's node, without a
  short interruption.
- [Connections are proxied, so PostgreSQL sees the proxy as the client] → `authorizedNetworks` is
  enforced by the proxy; `pg_stat_activity.client_addr` shows the proxy (documented).
- [Rolling the proxy when the private network's subnetworks change drops new connections for a few
  seconds] → only on subnetwork creation or deletion in that network; documented.
- [Kube-OVN v1.17 ignores `ovn.kubernetes.io/vip` and allocates on an attachment only with
  `ipam.type: kube-ovn`, which the shared external NAD cannot have] → the platform reserves the
  address with a `Vip` and the proxy's init container configures it, announcing it with a
  gratuitous ARP. The dataplane suite deletes the proxy pods and reconnects to the same public
  address right after. The init container runs as root with `NET_ADMIN` and `NET_RAW`, so the
  namespaces of projects with public instances cannot enforce the `baseline` or `restricted` Pod
  Security level (the platform sets none itself).
- [Pods attach across namespaces to the external network] → documented next to the existing NAT
  gateway exception in the install hardening section.
- [CloudNativePG reports no observed generation, so right after a change its status still says the
  previous one, healthy and fully ready] → an operation of a settings change ends only when what
  the change lands on shows it: the pods (as many as the servers asked for, running with the
  tier's resources, carrying the restart asked for), the data volumes (each as large as the
  size asked for) and the hibernation condition. A database flag leaves no such trace when
  PostgreSQL only reloads it: the instance waits for the Cluster to take the change and be healthy
  again, which can be a moment before the flag is in force, and a flag that needs a restart is
  in force once the rolling restart CloudNativePG starts for it ends, not before.
- [Barman retention is a time window, not a count] → `retainedBackups` maps to days; documented.
- [CNPG's `postgres` superuser stays out of reach, so tools that insist on logging in as
  `postgres` fail] → documented, with the error message pointing to API users.
- [Restore recreates the database pods] → the operation reports `RUNNING` until the new primary
  is ready; addresses do not change.

## Migration Plan

New, optional backend: nothing to migrate. Enabling it needs CNPG (and the plugin and a bucket for
backups) installed first; disabling it with instances present leaves their CNPG objects in place
until the projects are deleted, as for the other backends. Rollback is a chart rollback; instances
created meanwhile remain as CNPG clusters labelled with their project.

## Open Questions

- The exact flag allowlist (start: `max_connections`, `work_mem`, `maintenance_work_mem`,
  `log_min_duration_statement`, `log_connections`, `log_disconnections`, `statement_timeout`,
  `idle_in_transaction_session_timeout`, `timezone`) can grow without changing the specs.
