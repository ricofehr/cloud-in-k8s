## ADDED Requirements

### Requirement: The SQL backend is optional
The chart SHALL install and run on a cluster without CloudNativePG, the SQL backend being off by
default. With it off, every Cloud SQL Admin API call SHALL be answered HTTP 501 with status
`UNIMPLEMENTED` naming the missing backend, and the platform's workloads SHALL hold no rights on
CloudNativePG's kinds.

#### Scenario: Installation without the SQL backend
- **WHEN** the chart is installed with default values and a caller inserts an instance
- **THEN** the call is answered HTTP 501 naming the SQL backend

#### Scenario: Backend enabled but CloudNativePG missing
- **WHEN** the chart is installed with the SQL backend enabled on a cluster without CloudNativePG
- **THEN** the controller reports not-ready and its log names the missing resource kinds

### Requirement: SQL configuration through chart values
The chart SHALL take from its values the tiers (name, vCPU, memory, disk quota), the PostgreSQL
versions with their images pinned by digest, the instance quota per project, the storage class
of instance volumes and, optionally, the backup store (S3 endpoint, bucket, credentials Secret,
store address ranges). It SHALL reject at install time an image without a digest, a tier or
version listed twice, and a backup store missing its bucket or credentials.

#### Scenario: Default values
- **WHEN** the chart is rendered with the SQL backend enabled and default values
- **THEN** it offers the tiers `db-f1-micro` and `db-g1-small`, the versions `POSTGRES_16`,
  `POSTGRES_17` and `POSTGRES_18`, a quota of 4 instances, and no backup store

#### Scenario: Image without a digest
- **WHEN** the chart is rendered with a PostgreSQL image given by tag only
- **THEN** rendering fails with a message naming the version

### Requirement: SQL objects follow their instance
Everything the platform creates in the cluster for a Cloud SQL instance, database, user or backup
run SHALL be labelled with its project and resource, SHALL be removed when that resource or its
project is deleted, and SHALL never be adopted from an object the platform did not create for that
same resource. The backups of a deleted instance SHALL stay in the store until their retention ends.

#### Scenario: Project deleted
- **WHEN** a project holding Cloud SQL instances is deleted
- **THEN** no object carrying that project's label remains in the cluster, and the blocks and
  external addresses the instances held are free again

### Requirement: Database servers are contained
The pods of an instance SHALL accept connections only from the instance's own front end and from
each other, and SHALL reach only the cluster API, the cluster DNS, each other and the backup
store. The front end SHALL accept connections only on port 5432.

#### Scenario: Pod of another project
- **WHEN** a pod of another namespace connects to a database server pod of an instance
- **THEN** the connection does not succeed

#### Scenario: Egress from a database server
- **WHEN** a database server pod connects to an address outside the cluster that is not the
  backup store
- **THEN** the connection does not succeed

#### Scenario: Egress to a store named by ranges
- **WHEN** the backup store lists address ranges, and a database server pod connects to the store
  port at an address outside them
- **THEN** the connection does not succeed

### Requirement: Rights for SQL stay in project namespaces
With the SQL backend enabled, the controller SHALL hold its rights on Secrets, CloudNativePG
objects, Deployments and network policies in project namespaces only, bound with the rights it
needs for instances, and SHALL NOT be able to extend them to another namespace.

#### Scenario: Secret outside a project namespace
- **WHEN** the controller's identity reads a Secret in `kube-system`
- **THEN** the cluster refuses
