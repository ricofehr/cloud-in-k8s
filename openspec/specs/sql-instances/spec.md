# sql-instances Specification

## Purpose
Lets a project run managed PostgreSQL instances through the Cloud SQL Admin API, as gcloud and
the google provider call it: their lifecycle, size, availability, addresses and settings.

## Requirements

### Requirement: Instance lifecycle
The Cloud SQL Admin API SHALL let callers insert, get, list, patch, update, delete and restart
the instances of a project below `/sql/v1beta4/projects/{project}/instances`. Each mutation
SHALL return an operation of kind `sql#operation`. An instance name is unique in its project and
SHALL follow Google's rules (lower-case letter first, then lower-case letters, digits and
hyphens, at most 98 characters).

#### Scenario: Create and read an instance
- **WHEN** a caller inserts instance `db1` with `databaseVersion` `POSTGRES_17`, region
  `<region>` and tier `db-f1-micro`, then polls the operation until it is `DONE`
- **THEN** getting `db1` answers state `RUNNABLE`, `backendType` `SECOND_GEN`,
  `instanceType` `CLOUD_SQL_INSTANCE` and `connectionName` `<project>:<region>:db1`

#### Scenario: Duplicate name
- **WHEN** a caller inserts an instance whose name another instance of the project has
- **THEN** the call is answered HTTP 409 with status `ALREADY_EXISTS`

#### Scenario: Restart
- **WHEN** a caller restarts a running instance
- **THEN** the operation `RESTART` ends `DONE` and the instance is `RUNNABLE` with its data and
  addresses unchanged

### Requirement: PostgreSQL versions and tiers
An instance SHALL take a `databaseVersion` among those the installation offers, by default
`POSTGRES_16`, `POSTGRES_17` and `POSTGRES_18`, and a tier listed by `tiers.list`, by default
`db-f1-micro` and `db-g1-small`, each with its memory and disk limits. Other values SHALL be
refused with HTTP 400. The version of an instance SHALL NOT change after creation.

#### Scenario: Unsupported engine
- **WHEN** a caller inserts an instance with `databaseVersion` `MYSQL_8_0`
- **THEN** the call is answered HTTP 400 with status `INVALID_ARGUMENT` naming the version

#### Scenario: List the tiers
- **WHEN** a caller lists the tiers of a project
- **THEN** the answer holds `db-f1-micro` and `db-g1-small` with their `RAM` and `DiskQuota`

#### Scenario: Change the tier
- **WHEN** a caller patches `settings.tier` of a running instance to `db-g1-small`
- **THEN** the operation ends `DONE` and the instance runs with that tier's resources

### Requirement: PostgreSQL 16 at least
The installation SHALL NOT offer a version older than `POSTGRES_16`: users' roles can create roles,
which only PostgreSQL 16 and later bounds.

#### Scenario: An older version in the installation
- **WHEN** the installation is configured to offer `POSTGRES_15`
- **THEN** the chart refuses to render and the gateway refuses to start, naming the version

### Requirement: Availability types
`settings.availabilityType` `ZONAL`, the default, SHALL run one PostgreSQL server, and `REGIONAL`
two, one of them a standby that takes over when the primary fails. The instance SHALL report its
zone in `gceZone`, and for `REGIONAL` the standby's in `secondaryGceZone`. Changing the type of
an existing instance SHALL add or remove the standby.

#### Scenario: Failover keeps the addresses
- **WHEN** the primary server of a `REGIONAL` instance fails
- **THEN** the standby takes over, and new connections to the instance's addresses reach it
  without a change on the client side

#### Scenario: Zonal to regional
- **WHEN** a caller patches a `ZONAL` instance to `REGIONAL`
- **THEN** the operation ends `DONE` once the standby is in sync

### Requirement: Private IP through private services access
An instance whose `ipConfiguration.privateNetwork` names a network of the project SHALL take an
address in a block of that network's Service Networking connection, from the range
`allocatedIpRange` names when set, and report it in `ipAddresses` with type `PRIVATE`. The
address SHALL stay the same for the life of the instance.

#### Scenario: Reach the private IP from the network
- **WHEN** a workload on a subnetwork of the private network connects to the instance's private
  address on port 5432
- **THEN** PostgreSQL answers

#### Scenario: Another network
- **WHEN** a workload on another network of the project connects to the private address
- **THEN** the connection does not succeed

#### Scenario: Network without a connection
- **WHEN** a caller inserts an instance whose private network has no Service Networking connection
- **THEN** the operation ends with an error with code `FAILED_PRECONDITION` saying the network
  needs a private services connection, and no instance is left running

### Requirement: Public IP filtered by authorized networks
With `ipConfiguration.ipv4Enabled` true, an instance SHALL get an address of the installation's
external network, reported with type `PRIMARY`, and SHALL accept connections to it only from
sources in `authorizedNetworks`. Turning `ipv4Enabled` off SHALL release the address. On an
installation without an external network, `ipv4Enabled` true SHALL be refused with HTTP 400.

#### Scenario: Quota of addresses in use
- **WHEN** a project holds as many external addresses in use as its quota, counting the public
  addresses of its SQL instances and those of its Compute instances, and one more is asked for by
  either kind
- **THEN** it is refused with the quota as the error

#### Scenario: Authorized source
- **WHEN** a client whose address lies in `authorizedNetworks` connects to the public address
- **THEN** PostgreSQL answers

#### Scenario: Unauthorized source
- **WHEN** a client outside every `authorizedNetworks` entry connects to the public address
- **THEN** the connection is closed before reaching PostgreSQL

#### Scenario: Public only
- **WHEN** a caller inserts an instance with `ipv4Enabled` true and no private network
- **THEN** the instance is `RUNNABLE` with a `PRIMARY` address and no `PRIVATE` one

#### Scenario: No address at all
- **WHEN** a caller inserts an instance with `ipv4Enabled` false and no private network
- **THEN** the call is answered HTTP 400 with status `INVALID_ARGUMENT`

### Requirement: TLS to the server
An instance SHALL serve TLS on its addresses, the connection being encrypted between the client
and PostgreSQL itself. `serverCaCert` SHALL hold the CA certificate that signs the server's
certificate. With `sslMode` `ENCRYPTED_ONLY` or `requireSsl` true, clear-text connections SHALL be refused.
`sslMode` `TRUSTED_CLIENT_CERTIFICATE_REQUIRED` SHALL be refused with HTTP 400 and status
`INVALID_ARGUMENT`, because client certificates are not checked.

#### Scenario: Verify the server
- **WHEN** a client connects with `sslmode=verify-ca` and the CA from `serverCaCert`
- **THEN** the TLS handshake succeeds

#### Scenario: Clear text refused
- **WHEN** a client connects without TLS to an instance with `sslMode` `ENCRYPTED_ONLY`
- **THEN** PostgreSQL refuses the connection

#### Scenario: Client certificates not supported
- **WHEN** a caller sets `sslMode` `TRUSTED_CLIENT_CERTIFICATE_REQUIRED`
- **THEN** the call is answered HTTP 400 with status `INVALID_ARGUMENT`

### Requirement: Settings and their versions
Updates SHALL accept `settings` as Google does, `patch` changing only the fields sent and
`update` replacing them. Each change SHALL increase `settings.settingsVersion`, and an update
that sends a different `settingsVersion` than the current one SHALL be refused with HTTP 409.
Settings with no effect on the platform SHALL be kept and reported back as sent.

#### Scenario: Stale settings version
- **WHEN** a caller patches an instance with `settingsVersion` 3 while the instance is at 4
- **THEN** the call is answered HTTP 409

#### Scenario: Setting without effect
- **WHEN** a caller inserts an instance with `diskAutoresize` true and `pricingPlan` `PER_USE`
- **THEN** getting the instance reports both as sent

### Requirement: Activation policy
`settings.activationPolicy` `NEVER` SHALL stop the instance's servers and keep its data and
addresses, and `ALWAYS`, the default, SHALL start them again. A stopped instance SHALL accept
no connection. `ON_DEMAND` SHALL be refused with HTTP 400.

#### Scenario: Stop and start
- **WHEN** a caller patches a running instance to `NEVER`, then back to `ALWAYS`
- **THEN** connections fail while it is stopped, and afterwards the data written before is there

### Requirement: Disk size
`settings.dataDiskSizeGb` SHALL size the instance's storage, by default 10 GB and at most the
tier's disk quota. A patch that grows it SHALL grow the storage of every server; one that
shrinks it SHALL be refused with HTTP 400.

#### Scenario: Grow the disk
- **WHEN** a caller patches `dataDiskSizeGb` from 10 to 20
- **THEN** the operation ends `DONE` and the instance reports 20

#### Scenario: Shrink the disk
- **WHEN** a caller patches `dataDiskSizeGb` from 20 to 10
- **THEN** the call is answered HTTP 400

### Requirement: Database flags
`settings.databaseFlags` SHALL be applied to PostgreSQL when every flag is in the list
`flags.list` publishes for the instance's version, with a value of the published type and
range. Any other flag or value SHALL be refused with HTTP 400.

#### Scenario: Allowed flag
- **WHEN** a caller patches `databaseFlags` with `max_connections` `200`
- **THEN** `SHOW max_connections` on the instance answers `200`

#### Scenario: Unknown flag
- **WHEN** a caller sets the flag `shared_preload_libraries`
- **THEN** the call is answered HTTP 400 naming the flag

### Requirement: Deletion protection
An instance with `settings.deletionProtectionEnabled` true SHALL NOT be deleted: the call SHALL
be answered HTTP 400 until the setting is turned off. Deleting an instance SHALL remove its
servers, data, addresses and backups' schedule, and SHALL release its block and address.

#### Scenario: Protected instance
- **WHEN** a caller deletes an instance with deletion protection on
- **THEN** the call is answered HTTP 400 and the instance keeps running

### Requirement: Connect settings
`GET /sql/v1beta4/projects/{project}/instances/{instance}/connectSettings` SHALL answer the
instance's `ipAddresses`, `serverCaCert`, `databaseVersion`, `region` and `backendType`.

#### Scenario: Connect settings of a private instance
- **WHEN** a caller reads the connect settings of a running private instance
- **THEN** the answer lists its `PRIVATE` address and the CA certificate of its server

### Requirement: Cloud SQL operations
Operations SHALL be read with `GET /sql/v1beta4/projects/{project}/operations/{operation}` and
listed per instance with `operations.list?instance=`, reporting `operationType`, `status`
(`PENDING`, `RUNNING`, `DONE`), `targetId`, `targetLink` and, on failure, `error.errors`.

#### Scenario: Poll an insert
- **WHEN** a caller polls the operation an instance insert returned
- **THEN** it reads `PENDING` or `RUNNING` until the instance is ready, then `DONE` with no error

### Requirement: Instance quota
A project SHALL hold at most the installation's quota of Cloud SQL instances. An insert or clone
beyond it SHALL be refused with HTTP 429 and status `RESOURCE_EXHAUSTED`.

#### Scenario: Quota reached
- **WHEN** a project already holds as many instances as its quota and inserts one more
- **THEN** the call is answered HTTP 429

### Requirement: Calls outside the platform's scope
Calls the platform does not serve (read replicas, `failover`, `switchover`, `import`, `export`,
`sslCerts`, `pscConfig`, IAM authentication) SHALL be answered HTTP 501 with status
`UNIMPLEMENTED`, or HTTP 400 when they are a setting of an insert or update.

#### Scenario: Read replica
- **WHEN** a caller inserts an instance with a `masterInstanceName`
- **THEN** the call is answered HTTP 400 with status `INVALID_ARGUMENT`
