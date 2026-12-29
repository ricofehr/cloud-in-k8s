# platform-delivery Specification

## Purpose
Platform delivery covers how the platform's own components are installed on a Kubernetes cluster,
how the first administrator credential comes to exist, and how operators tell whether it is healthy.

## Requirements

### Requirement: Installation from a single Helm chart
The platform SHALL be installable on a conformant Kubernetes cluster from one Helm chart that
delivers its custom resource definitions, the gateway, the controllers and their access rights,
with the public hostname, image reference and exposure method set through chart values.

#### Scenario: Fresh install
- **WHEN** an operator installs the chart with a hostname value on an empty cluster
- **THEN** all workloads become ready and the gateway answers on that hostname

#### Scenario: Upgrade keeps state
- **WHEN** the chart is upgraded to a new version
- **THEN** existing projects, service accounts, keys and policies are still served

### Requirement: Bootstrap administrator
On first installation the platform SHALL create one administrator service account with
platform-wide owner rights and SHALL deliver its key file once, as a Kubernetes Secret in the
platform's namespace. Later installs and upgrades SHALL NOT create further administrator keys.

#### Scenario: First install
- **WHEN** the chart is installed for the first time
- **THEN** a Secret holds a key file with which `gcloud` can authenticate and create a project

#### Scenario: Re-running the bootstrap
- **WHEN** the chart is upgraded or the bootstrap runs again
- **THEN** no new administrator key is created and the existing one still works

### Requirement: Health reporting
The gateway and the controllers SHALL expose unauthenticated liveness and readiness endpoints,
and SHALL report not-ready while they cannot reach the cluster API.

#### Scenario: Datastore unreachable
- **WHEN** the gateway cannot reach the cluster API
- **THEN** its readiness endpoint fails and it is taken out of service

### Requirement: Horizontal scaling of the gateway
The gateway SHALL work correctly with several replicas behind one hostname, a token issued by one
replica being accepted by the others.

#### Scenario: Two replicas
- **WHEN** a token obtained through one replica is used on a call served by another
- **THEN** the call is authenticated

### Requirement: Least-privilege, hardened workloads
The platform's workloads SHALL run as non-root under the `restricted` Pod Security Standard and
with cluster access rights limited to the resource kinds they manage.

#### Scenario: Restricted namespace
- **WHEN** the chart is installed in a namespace enforcing the `restricted` Pod Security Standard
- **THEN** every pod is admitted and becomes ready

### Requirement: GitOps deployment example
The repository SHALL provide an example Argo CD Application that deploys the chart, free of any
environment-specific hostname, address or credential.

#### Scenario: Example manifest validity
- **WHEN** the example Application is validated against the Argo CD Application schema
- **THEN** it is valid and references the chart path in this repository

### Requirement: The network backend is optional
The chart SHALL install and run on a cluster without a network backend, which is its default.
With the backend disabled, the Compute API SHALL still serve regions and zones and SHALL answer
calls on networks, subnetworks, firewall rules, routers and global addresses, and the Service
Networking API SHALL answer every call, with status `UNIMPLEMENTED`, and the platform's workloads
SHALL hold no access rights on the backend's resource kinds.

#### Scenario: Installation without a network backend
- **WHEN** the chart is installed with default values on a cluster that has no network backend
- **THEN** all workloads become ready, projects and IAM work, and inserting a network answers
  HTTP 501 naming the missing backend

#### Scenario: Backend enabled but not installed
- **WHEN** the chart is installed with the backend enabled on a cluster where it is missing
- **THEN** the controller reports not-ready and its log names the missing resource kinds

### Requirement: Region, zone and network configuration through chart values
The chart SHALL take from its values the regions with their zones and auto mode ranges, the
address ranges reserved for the cluster, and the name of the external network used for NAT and
external addresses, and SHALL reject at install time a configuration with no region, a zone
listed twice, an invalid or overlapping range, or the network backend enabled without any
reserved range.

#### Scenario: Default values
- **WHEN** the chart is rendered with default values
- **THEN** the platform exposes region `us-central1` with zone `us-central1-a` and the auto mode
  range `10.128.0.0/20`

#### Scenario: Invalid configuration
- **WHEN** the chart is rendered with two regions sharing one auto mode range
- **THEN** rendering fails with a message naming the range

#### Scenario: Backend enabled without reserved ranges
- **WHEN** the chart is rendered with the network backend enabled and no reserved range
- **THEN** rendering fails with a message asking for the ranges of the cluster

### Requirement: Backend objects follow their platform resource
Everything the platform creates in the cluster for a network, subnetwork, firewall rule, router,
address, Service Networking connection or producer subnetwork SHALL be labelled with its project
and resource, SHALL be removed when that resource or its project is deleted, and SHALL never be
adopted from, nor shared with, an object the platform did not create for that same resource.

#### Scenario: Project deleted
- **WHEN** a project holding networking resources is deleted
- **THEN** no object carrying that project's label remains in the cluster

#### Scenario: Resource created again under the same name
- **WHEN** a network is deleted and a network of the same name is created in the same project
- **THEN** the new network uses backend objects of its own, and nothing attached to the earlier
  network is attached to it

#### Scenario: Gateway of a network
- **WHEN** a network's NAT is removed and its last instance with an external IP is deleted
- **THEN** the gateway made for that network is removed

#### Scenario: Producer side of a connection
- **WHEN** a Service Networking connection is deleted
- **THEN** the producer side made for it is removed, and the network's own backend objects no
  longer refer to it

### Requirement: The compute backend is optional
The chart SHALL install and run on a cluster without a compute backend, which is its default.
With the backend disabled, the Compute API SHALL answer calls on images, machine types, disk
types and disks with status `UNIMPLEMENTED`, and the platform's workloads SHALL hold no access
rights on the backend's resource kinds nor on persistent volume claims.

#### Scenario: Installation without a compute backend
- **WHEN** the chart is installed with default values on a cluster that has no compute backend
- **THEN** all workloads become ready, projects, IAM and networking work as before, and inserting
  a disk answers HTTP 501 naming the missing backend

#### Scenario: Backend enabled but not installed
- **WHEN** the chart is installed with the compute backend enabled on a cluster where it is
  missing
- **THEN** the controller reports not-ready and its log names the missing resource kinds

#### Scenario: No backend rights by default
- **WHEN** the chart is rendered with default values
- **THEN** no role it creates names a resource kind of the compute backend

### Requirement: Image, machine type and disk type configuration through chart values
The chart SHALL take from its values the image catalogue (project, name, family, source URL,
checksum, size), the machine types, the disk types with their storage class and whether it can
grow, the disk quotas and the maximum disk size, and SHALL reject at install time an image
without a checksum, an image source that is not HTTPS, a name listed twice, a disk type without
a storage class, or the compute backend enabled with no disk type.

#### Scenario: Default values
- **WHEN** the chart is rendered with the compute backend enabled and otherwise default values
- **THEN** the platform offers the four default machine types, disk type `pd-standard` and the
  default images of `debian-cloud` and `ubuntu-os-cloud`

#### Scenario: Image without a checksum
- **WHEN** the chart is rendered with a catalogue image that states no checksum
- **THEN** rendering fails with a message naming the image

#### Scenario: Image source over plain HTTP
- **WHEN** the chart is rendered with a catalogue image whose URL starts with `http://`
- **THEN** rendering fails with a message naming the image

### Requirement: Disk volumes follow their disk
Everything the platform creates in the cluster for a disk SHALL be labelled with its project and
disk, SHALL be removed when the disk or its project is deleted, and SHALL never be adopted from
an object the platform did not create for that same disk.

#### Scenario: Project deleted with disks
- **WHEN** a project holding disks is deleted
- **THEN** no volume the platform created for those disks remains in the cluster

#### Scenario: Foreign object under the expected name
- **WHEN** an object the platform did not create already holds the name the platform would give
  a disk's volume
- **THEN** the platform leaves it untouched and the disk's operation ends with an `error`

### Requirement: Instances need both backends
The Compute API SHALL serve instances only on an installation with both the compute backend and
the network backend enabled, and SHALL otherwise answer instance calls with status
`UNIMPLEMENTED` naming the backend that is missing, while disks, images and networks keep being
served by the backend that is there.

#### Scenario: Compute backend without network backend
- **WHEN** a caller inserts an instance on an installation with only the compute backend
- **THEN** the API answers HTTP 501 naming the network backend, and inserting a disk still works

#### Scenario: No virtual machine rights without both backends
- **WHEN** the chart is rendered with only one of the two backends enabled
- **THEN** no role it creates names a resource kind of KubeVirt, nor pods or their logs, nor
  Secrets outside the platform namespace

### Requirement: Rights for instances stay in project namespaces
With both backends enabled, the controller SHALL hold its rights on Secrets, and its right to
change pods, in project namespaces only, the gateway SHALL hold its right to read pod logs in
project namespaces only, and the controller SHALL NOT be able to extend either to another
namespace, another account or another role. The controller SHALL make again a binding of
those rights that is removed from the namespace of a project that is not being deleted.

#### Scenario: Secret outside a project namespace
- **WHEN** the controller's identity creates or reads a Secret in the platform namespace or in
  `kube-system`, or lists the Secrets of a project namespace
- **THEN** the cluster refuses

#### Scenario: Binding outside a project namespace
- **WHEN** the controller's identity binds its project role in a namespace that is not a
  project's, binds it to another account, or binds another role
- **THEN** the cluster refuses

#### Scenario: Pod log outside a project namespace
- **WHEN** the gateway's identity reads the log of a pod of the platform namespace or of
  `kube-system`, or lists the pods of a project namespace
- **THEN** the cluster refuses

#### Scenario: Project namespace
- **WHEN** a project is created on an installation that serves instances
- **THEN** the rights the controller needs to run instances there are bound to it in the
  namespace of that project before the project is ready, and an instance created before the
  cluster applies them waits for them: its creation does not fail

#### Scenario: Binding removed from a project namespace
- **WHEN** the binding of the controller's rights is deleted from the namespace of a project
  that is not being deleted
- **THEN** the controller makes it again

### Requirement: KubeVirt is part of the compute backend when instances are served
With both backends enabled, the controller SHALL refuse to start on a cluster that lacks the
virtual machine kinds, naming them.

#### Scenario: Both backends enabled without KubeVirt
- **WHEN** the chart is installed with both backends enabled on a cluster without KubeVirt
- **THEN** the controller reports not-ready and its log names the missing resource kinds

### Requirement: Instance configuration through chart values
The chart SHALL take from its values the quotas of instances, vCPUs, static addresses and
external addresses in use per project and the DNS servers handed to instances, and SHALL reject
at install time a DNS server that is not an IPv4 address.

#### Scenario: Default values
- **WHEN** the chart is rendered with default values
- **THEN** a project may hold 20 instances, 24 vCPUs, 8 static addresses and 8 external addresses
  in use, and instances are handed two public DNS servers

#### Scenario: Invalid DNS server
- **WHEN** the chart is rendered with a DNS server written as a host name
- **THEN** rendering fails with a message naming the value

### Requirement: Organization of the installation
The chart SHALL take the organization id of the installation as a value, with a default, and an
optional display name. Workforce pools, folders and projects SHALL belong to that organization,
and the API SHALL serve it as `organizations/{id}`.

#### Scenario: Default value
- **WHEN** the chart is installed without an organization id
- **THEN** workforce pools are created under the default organization, and the API reports it as
  their parent

#### Scenario: Display name
- **WHEN** the values set `organization.displayName` to `Example Corp`
- **THEN** `gcloud organizations describe` reports that display name

### Requirement: Workforce pools declared through chart values
The chart SHALL accept a list of workforce pools with their OIDC providers. The installation
SHALL create them, and at every upgrade SHALL bring them back to what the values declare,
removing declared pools and providers that the values no longer list. It SHALL refuse invalid
declarations at install time.

#### Scenario: Declared pool
- **WHEN** the chart is installed with one pool and one provider in its values
- **THEN** the pool and the provider exist, and an ID token of that provider can be exchanged

#### Scenario: Declaration changed
- **WHEN** the values change the client id of a declared provider and the chart is upgraded
- **THEN** the provider holds the new client id

#### Scenario: Declaration removed
- **WHEN** a declared pool is removed from the values and the chart is upgraded
- **THEN** the pool is gone, and pools created through the API are untouched

#### Scenario: Invalid declaration
- **WHEN** a declared provider has no issuer or a mapping without `google.subject`
- **THEN** rendering the chart fails with a message naming the pool, the provider and the field

#### Scenario: Declared pool under an id already used through the API
- **WHEN** the values declare a pool whose id a pool created through the API already holds
- **THEN** the installation replaces that pool: its providers are gone, and neither tokens
  obtained through it nor bindings granted to it benefit the declared pool

#### Scenario: Declared pool replaced while someone recreates its id
- **WHEN** a pool of the declared id is deleted or created through the API while the
  installation replaces it
- **THEN** the installation either ends with the declared pool, its declared providers and the
  administrators bound to that pool, or fails; it never binds the administrators to a pool that
  is not declared

#### Scenario: One declared pool cannot be created
- **WHEN** one declared pool cannot be created while the others can
- **THEN** the other pools, the removals and the administrators of the other pools are applied,
  administrators no longer declared lose their rights, and the installation fails naming that
  pool

#### Scenario: Unknown key in the federation values
- **WHEN** the values hold a misspelt key under `federation` or `organization`
- **THEN** rendering the chart fails, naming the key

#### Scenario: Installation run without its declarations
- **WHEN** the bootstrap runs with a configuration that does not state the federation section
- **THEN** it fails without deleting any pool, provider or administrator

### Requirement: Federated platform administrators through chart values
The chart SHALL accept a list of federated members that receive the administrator roles on the
organization, including the right to create projects and to manage workforce pools. Members
removed from the list SHALL lose those roles at the next upgrade, and bindings made on the
organization through the API SHALL be left as they are. The administrator service account SHALL
keep its rights.

#### Scenario: First person
- **WHEN** the values name the group `admins` of a declared pool as administrator, and a person
  of that group exchanges an ID token
- **THEN** that person can create a project without any service account key

#### Scenario: Administrator removed
- **WHEN** a member is removed from the list and the chart is upgraded
- **THEN** that member no longer holds the administrator roles on the organization

#### Scenario: Federated member bound through the API
- **WHEN** a federated member that the values never listed is bound on the organization through
  the API and the chart is upgraded
- **THEN** the binding is still there

#### Scenario: Member of a pool that is not declared
- **WHEN** the list names a member of a pool that the values do not declare
- **THEN** rendering the chart fails with a message naming the member

### Requirement: Identity provider keys are fetched only from allowed issuers
The gateway SHALL fetch signing keys only from issuers that the chart values allow, which include
the issuers of declared providers, and only over HTTPS.

#### Scenario: Issuer of a declared provider
- **WHEN** a declared provider has no inline keys
- **THEN** the gateway fetches the keys published by its issuer

#### Scenario: Issuer over plain HTTP
- **WHEN** a declared or allowed issuer does not use HTTPS
- **THEN** rendering the chart fails with a message naming the issuer

### Requirement: Chart published as an OCI artifact
The pipeline SHALL publish the chart as an OCI artifact for every commit of the default branch
whose checks passed, under a version derived from that commit and an application version equal
to the commit, so that installing a chart version without naming an image tag runs the image
built from the same commit.

#### Scenario: Installing a published chart
- **WHEN** the chart version of a commit is installed from the registry without an image tag
- **THEN** the gateway, the controller and the bootstrap run the image built from that commit

#### Scenario: Packaged chart checked before publishing
- **WHEN** a pull request changes how the chart is packaged or how it names its image
- **THEN** the pipeline fails if the packaged chart does not render the commit as image tag

#### Scenario: Chart in git
- **WHEN** the chart is installed from a checkout, as before
- **THEN** it installs as before, and the image tag has to be given

### Requirement: Existing Cloud NATs move to their network's gateway at upgrade
On the first upgrade to this version, the controller SHALL replace the gateway of every existing
Cloud NAT by its network's, without a call from the user, after which the NAT SHALL be in force
again with a newly allocated address reported by the router status.

#### Scenario: Upgrade with a NAT in force
- **WHEN** the platform is upgraded on an installation holding a router whose NAT is in force
- **THEN** the router becomes ready again with a NAT address, workloads it covers reach outside
  addresses again, and no gateway owned by the router remains

### Requirement: Private services access configuration through chart values
The chart SHALL take from its values the project quota of global internal addresses, and the
link-local block the platform takes peering endpoints from, which defaults to
`169.254.128.0/17`. It SHALL reject at install time a block outside `169.254.0.0/16` or smaller
than `/24`.

#### Scenario: Default values
- **WHEN** the chart is rendered with default values
- **THEN** the quota of global internal addresses is 10 and peering endpoints come from
  `169.254.128.0/17`

#### Scenario: Endpoint block outside link-local space
- **WHEN** the chart is rendered with a peering endpoint block of `10.0.0.0/24`
- **THEN** rendering fails with a message naming the block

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
