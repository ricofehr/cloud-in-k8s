# Spec Delta

## ADDED Requirements

### Requirement: Ephemeral external address
An instance whose interface holds one `accessConfig` of type `ONE_TO_ONE_NAT` without `natIP`
SHALL get an IP from the cluster's external network while it is not stopped, reported as the
access configuration's `natIP`. Stopping the instance SHALL release that IP; starting it SHALL
allocate one again, which may differ.

#### Scenario: Default gcloud creation
- **WHEN** a caller runs `gcloud compute instances create` with its default access configuration
- **THEN** once the operation is done, the instance's access configuration holds a `natIP` from
  the external network

#### Scenario: No address asked for
- **WHEN** a caller creates an instance with `--no-address`
- **THEN** the instance has no access configuration and no external IP is taken for it

#### Scenario: Stop and start
- **WHEN** a caller stops an instance with an ephemeral address, then starts it
- **THEN** while stopped the access configuration has no `natIP` and the IP returns to the
  external network, and once started it has a `natIP` again

### Requirement: Static external address on an instance
The Compute API SHALL accept as `natIP` the IP of a `RESERVED` address of the project in the
instance's region, which the instance then uses until it, or its access configuration, is
deleted, stopped or not. Any other `natIP` SHALL be answered HTTP 400.

#### Scenario: Instance on a reserved address
- **WHEN** a caller runs `gcloud compute instances create vm-a --address web` where `web` is a
  `RESERVED` address of the region
- **THEN** once the operation is done, the access configuration of `vm-a` holds the IP of `web`

#### Scenario: Address used by another instance
- **WHEN** a caller creates an instance whose `natIP` is the IP of an `IN_USE` address
- **THEN** the API answers HTTP 400 naming the instance using it, and creates nothing

#### Scenario: IP that is no address of the project
- **WHEN** a caller creates an instance whose `natIP` matches no address of the project in its
  region
- **THEN** the API answers HTTP 400 and creates nothing

#### Scenario: Two instances on one address at the same moment
- **WHEN** two instances naming the same reserved address are created at the same moment
- **THEN** exactly one of them uses it, and the operation of the other ends with an error
  naming the address, its instance running without an external IP

### Requirement: External access through the external address
Connections from outside the platform to an instance's external IP SHALL reach the instance with
their source preserved, subject to the ingress firewall rules of its network; connections the
instance opens to addresses outside the platform SHALL leave from its external IP, whether or
not a Cloud NAT covers its subnetwork.

#### Scenario: Inbound connection allowed by a rule
- **WHEN** an ingress rule allows `tcp:22` from `0.0.0.0/0` and a host outside the platform
  connects to port 22 of an instance's external IP
- **THEN** the connection reaches the instance, which sees the outside host's address as source

#### Scenario: Inbound connection without a rule
- **WHEN** no ingress rule admits a connection from outside to an instance's external IP
- **THEN** the connection is not established

#### Scenario: Outbound source
- **WHEN** an instance with an external IP on a subnetwork a Cloud NAT covers opens a connection
  to an outside address
- **THEN** the connection's source, seen from outside, is the instance's external IP, not the
  NAT's

### Requirement: Adding and deleting an access configuration
The Compute API SHALL let a caller holding `compute.instances.addAccessConfig` add an access
configuration to an interface that has none, and one holding
`compute.instances.deleteAccessConfig` delete it by name, each returning a zonal operation,
running or not. Deleting it SHALL release an ephemeral IP and return a static address to
`RESERVED`.

#### Scenario: Add then delete
- **WHEN** a caller runs `gcloud compute instances add-access-config vm-a`, then
  `delete-access-config vm-a`
- **THEN** after the first operation the instance has a `natIP`, and after the second it has no
  access configuration and the IP is free again

#### Scenario: Interface already holding one
- **WHEN** a caller adds an access configuration to an interface that has one
- **THEN** the API answers HTTP 400 and the instance is unchanged

### Requirement: Permissions to use external addresses
Creating an instance, or adding an access configuration, SHALL require
`compute.subnetworks.useExternalIp` on its subnetwork when it asks for an external address, and
`compute.addresses.use` when it names a static address.

#### Scenario: Caller without useExternalIp
- **WHEN** a caller holding every instance permission but not `compute.subnetworks.useExternalIp`
  creates an instance with an access configuration
- **THEN** the API answers HTTP 403 and creates nothing

### Requirement: Quota of external addresses in use
The Compute API SHALL refuse a creation, a start or an added access configuration that would
take a project past the installation's quota of external addresses held by its instances, which
defaults to 8 per project and does not count the ephemeral addresses of stopped instances. The
reconciler SHALL check it again for calls made at the same moment.

#### Scenario: Quota reached
- **WHEN** a project's instances hold 8 external addresses and a caller creates one more instance
  with an access configuration
- **THEN** the API answers HTTP 429 with reason `quotaExceeded` and creates nothing

#### Scenario: Start past the quota
- **WHEN** a project holds its quota of external addresses and a caller starts a stopped instance
  with an ephemeral access configuration
- **THEN** the API answers HTTP 429 with reason `quotaExceeded` and the instance stays stopped

### Requirement: External network exhausted or absent
Where the external network has no free IP, the operation that needs one SHALL end with an error
of status `FAILED_PRECONDITION` naming it, the instance SHALL run without an external IP, and it
SHALL get one once an IP is free. Where the installation names no external network, an access
configuration SHALL be stored and given no IP.

#### Scenario: Exhausted at creation
- **WHEN** an instance with an ephemeral access configuration is created while the external
  network has no free IP
- **THEN** the operation ends with an error naming the external network, the instance runs, and
  its access configuration has no `natIP`

#### Scenario: Installation without an external network
- **WHEN** a caller creates an instance with an access configuration on an installation that
  names no external network
- **THEN** the instance is created and its access configuration has no `natIP`

### Requirement: Instances created before external addresses were served
On an upgrade, an instance stored earlier with an access configuration SHALL get an ephemeral
external IP, as if it had been created with this version.

#### Scenario: Upgrade
- **WHEN** the platform is upgraded on an installation holding a running instance created with an
  access configuration
- **THEN** the instance gets a `natIP` without being recreated or restarted

## MODIFIED Requirements

### Requirement: Instances reach one another and the outside like any workload of their network
An instance SHALL be a workload of its network: it SHALL reach the instances of the same network
that firewall rules admit, SHALL NOT reach another network, and SHALL reach outside addresses
when a Cloud NAT covers its subnetwork or when it holds an external IP.

#### Scenario: Two instances of one network
- **WHEN** two instances sit on subnetworks of the same network and an ingress rule allows
  `tcp:22` from the range of the first
- **THEN** the first instance opens a connection to port 22 of the second

#### Scenario: Default deny
- **WHEN** no ingress rule of the network admits a connection to an instance
- **THEN** the connection is not established

#### Scenario: Outside reached through the external IP alone
- **WHEN** an instance holding an external IP sits on a network without Cloud NAT and opens a
  connection to an outside address
- **THEN** the connection succeeds

#### Scenario: Instance without NAT nor external IP
- **WHEN** an instance without an external IP sits on a network whose Cloud NAT does not cover its
  subnetwork, and another instance of that network holds an external IP
- **THEN** the first instance reaches no outside address and still reaches the second

### Requirement: Unsupported instance features
The Compute API SHALL answer `UNIMPLEMENTED` to an instance asking for a guest accelerator, a
local SSD or scratch disk, IP forwarding, an alias range, IPv6, a minimum CPU platform, shielded
or confidential computing, a reservation, a source machine image or instance template, a public
PTR record, and to the methods that change the machine type, the service account, the
scheduling, the shielded configuration or an access configuration of an instance, suspend it or
simulate a maintenance event.

#### Scenario: GPU
- **WHEN** a caller inserts an instance with a guest accelerator
- **THEN** the API answers HTTP 501 and creates nothing

#### Scenario: Service account and scheduling are stored
- **WHEN** a caller inserts an instance with a service account, scopes and scheduling options,
  as `gcloud` does by default
- **THEN** the instance is created and returns them, and the guest gets no credential from them

#### Scenario: Update of an access configuration
- **WHEN** a caller calls `updateAccessConfig` on an instance
- **THEN** the API answers HTTP 501 and the instance is unchanged

## REMOVED Requirements

### Requirement: External addresses are accepted and not yet served
**Reason**: Access configurations now give instances an external address.
**Migration**: None for callers; existing instances with an access configuration get an
ephemeral address at upgrade (see "Instances created before external addresses were served").
