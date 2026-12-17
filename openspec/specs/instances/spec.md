# instances Specification

## Purpose
Instances are the virtual machines of a project: created from a machine type, disks and a
network interface, started, stopped and reset over their life, and removed with what they own.

## Requirements

### Requirement: Instance creation
The Compute API SHALL let a caller holding `compute.instances.create` insert an instance in a
zone with a name, a machine type, one boot disk and one network interface, and SHALL return a
zonal operation that is done once the virtual machine runs.

#### Scenario: Instance from an image family
- **WHEN** a permitted caller inserts instance `vm-1` with machine type `e2-micro`, a boot disk
  initialised from `projects/debian-cloud/global/images/family/debian-12` and an interface on
  subnetwork `sub-a`
- **THEN** a zonal operation is returned and, once done, getting the instance shows `status`
  `RUNNING`, a `machineType` link, a `zone` link, one disk with `boot` true and one interface
  with a `networkIP` inside the range of `sub-a`

#### Scenario: Instance being started
- **WHEN** a caller gets an instance whose insert operation is still running
- **THEN** its `status` is `PROVISIONING` or `STAGING`

#### Scenario: Unknown machine type
- **WHEN** a caller inserts an instance with a machine type the installation does not offer
- **THEN** the API answers HTTP 400 and creates nothing, not even the boot disk

#### Scenario: Missing boot disk or interface
- **WHEN** a caller inserts an instance without a boot disk, or without a network interface
- **THEN** the API answers HTTP 400 and creates nothing

#### Scenario: Instance that cannot start
- **WHEN** the cluster cannot start the virtual machine of an instance
- **THEN** the insert operation ends `DONE` with an `error` naming the cause, and the instance
  can be deleted

### Requirement: Boot and data disks
The boot disk of an instance SHALL be either a new disk the platform creates from
`initializeParams` (image, size, type, name; named after the instance by default) or an existing
disk of the same zone named in `source`. Additional disks SHALL be existing disks. A disk SHALL
be attached to at most one instance.

#### Scenario: Boot disk created with the instance
- **WHEN** a caller inserts instance `vm-1` with `initializeParams` naming an image
- **THEN** disk `vm-1` exists in the same zone, created from that image, and the instance lists
  it with its `source` link and `boot` true

#### Scenario: Existing disk as boot disk
- **WHEN** a caller inserts an instance whose boot disk names an existing `READY` disk in `source`
- **THEN** the instance boots from that disk

#### Scenario: Disk already attached
- **WHEN** a caller inserts an instance naming a disk that another instance uses
- **THEN** the API answers HTTP 400 with reason `resourceInUseByAnotherResource`

#### Scenario: Caller without the right to create disks
- **WHEN** a caller holding `compute.instances.create` but not `compute.disks.create` inserts an
  instance with `initializeParams`
- **THEN** the API answers HTTP 403 and creates nothing

### Requirement: A disk reports its users
A disk attached to an instance SHALL list that instance in `users`, and SHALL NOT be deletable
while it is attached.

#### Scenario: Attached disk
- **WHEN** a caller gets the boot disk of instance `vm-1`
- **THEN** its `users` holds the `selfLink` of `vm-1`, and deleting the disk answers HTTP 400
  with reason `resourceInUseByAnotherResource`

### Requirement: Network interface
An instance SHALL have exactly one interface, on a subnetwork of the region of its zone, named
directly or through an auto mode network. Its internal address SHALL be taken from the range of
the subnetwork, SHALL stay the same for the life of the instance, across stops and resets, and
MAY be chosen by the caller in `networkIP`.

#### Scenario: Address chosen by the platform
- **WHEN** an instance is inserted on subnetwork `sub-a` without `networkIP`
- **THEN** it gets a free address of `sub-a` that is none of the addresses the platform reserves

#### Scenario: Address chosen by the caller
- **WHEN** an instance is inserted with `networkIP` `10.10.0.50` on a subnetwork whose range holds it
- **THEN** the instance has that address

#### Scenario: Address outside the range, reserved or taken
- **WHEN** an instance is inserted with a `networkIP` outside the range of its subnetwork, equal
  to an address the platform reserves, or already held by another instance
- **THEN** the API answers HTTP 400 and creates nothing

#### Scenario: Address kept across a stop
- **WHEN** an instance is stopped then started
- **THEN** its `networkIP` is unchanged

#### Scenario: Network without a subnetwork in the region
- **WHEN** an instance names only a network that has no subnetwork in the region of its zone
- **THEN** the API answers HTTP 400

#### Scenario: Several interfaces
- **WHEN** a caller inserts an instance with two network interfaces
- **THEN** the API answers HTTP 501 and creates nothing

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

### Requirement: Network tags bind firewall rules to instances
The firewall rules of a network that name a target tag or a source tag SHALL apply to the
instances carrying that tag, and a change of the tags of an instance SHALL take effect on the
running instance.

#### Scenario: Rule with a target tag
- **WHEN** a rule allows `tcp:8080` to target tag `web`, and of two instances only one is tagged
  `web`
- **THEN** connections to port 8080 reach the tagged instance and not the other

#### Scenario: Tag added to a running instance
- **WHEN** a caller sets tag `web` on the running untagged instance
- **THEN** once the operation is done, connections to its port 8080 are established, without a
  restart of the instance

#### Scenario: Stale fingerprint
- **WHEN** a caller sets tags with a fingerprint that is no longer current
- **THEN** the API answers HTTP 412 and the tags are unchanged

### Requirement: Start, stop and reset
The Compute API SHALL let a caller holding the matching permission stop a running instance,
start a stopped one and reset a running one, each returning a zonal operation. A stopped
instance SHALL keep its disks, address, tags and metadata, and SHALL report `TERMINATED`.

#### Scenario: Stop then start
- **WHEN** a permitted caller stops a running instance, then starts it
- **THEN** after the first operation its `status` is `TERMINATED`, and after the second `RUNNING`
  with the same disks and the same `networkIP`

#### Scenario: Reset
- **WHEN** a permitted caller resets a running instance
- **THEN** the virtual machine is powered off and booted again without its disks being
  recreated, and the operation is done once it runs again

#### Scenario: Reset of a stopped instance
- **WHEN** a caller resets an instance whose `status` is `TERMINATED`
- **THEN** the API answers HTTP 400

#### Scenario: Stop of a stopped instance
- **WHEN** a caller stops an instance that is already `TERMINATED`
- **THEN** an operation is returned that is done at once, and nothing changes

### Requirement: Hot attachment of disks
The Compute API SHALL let a caller holding `compute.instances.attachDisk` attach an existing
`READY` disk of the same zone to an instance, running or stopped, and detach a disk that is not
the boot disk, each returning a zonal operation. On a running instance the disk SHALL appear in,
or disappear from, the guest without a restart.

#### Scenario: Attach to a running instance
- **WHEN** a permitted caller attaches disk `data-1` to running instance `vm-1`
- **THEN** once the operation is done the instance lists the disk, the disk lists the instance
  in `users`, the guest sees a new block device, and the instance never left `RUNNING`

#### Scenario: Detach from a running instance
- **WHEN** a permitted caller detaches `data-1` by its device name
- **THEN** once the operation is done the instance no longer lists it, the disk has no `users`
  and can be attached elsewhere or deleted

#### Scenario: Detaching the boot disk
- **WHEN** a caller detaches the boot disk of an instance
- **THEN** the API answers HTTP 400

#### Scenario: Disk of another zone or already attached
- **WHEN** a caller attaches a disk of another zone, or one another instance uses
- **THEN** the API answers HTTP 400 and nothing changes

### Requirement: Guest configuration from metadata
The platform SHALL hand the metadata keys `ssh-keys`, `startup-script` and `user-data` to the
guest through cloud-init: each `ssh-keys` entry authorises its key for its user, the startup
script runs at every boot, and `user-data` is passed as written, alone when the instance has
neither of the two other keys. A metadata change SHALL take effect at the next boot of the
instance, including the withdrawal of a key.

#### Scenario: SSH key
- **WHEN** an instance is inserted with `ssh-keys` `alice:ssh-ed25519 AAAA... alice@example`
- **THEN** the guest has a user `alice` that this key logs in as

#### Scenario: SSH key removed
- **WHEN** the entry of `bob` is removed from `ssh-keys` while `alice` keeps hers, and the
  instance is stopped and started
- **THEN** the key of `bob` no longer logs in, and the key of `alice` still does

#### Scenario: Startup script
- **WHEN** an instance is inserted with a `startup-script` that writes a line to the console
- **THEN** that line appears in the serial port output of the instance after it booted

#### Scenario: User data alone
- **WHEN** an instance is inserted with a `user-data` that is a shell script, and neither
  `ssh-keys` nor `startup-script`
- **THEN** the guest is handed that script unchanged, as an image that only runs a script expects

#### Scenario: Metadata changed on a running instance
- **WHEN** a caller sets new metadata on a running instance with the current fingerprint
- **THEN** the instance returns the new metadata at once and keeps running; the guest sees it
  after the next stop and start

#### Scenario: Other metadata keys
- **WHEN** an instance carries metadata keys other than the three above
- **THEN** they are stored and returned, and are not visible in the guest

#### Scenario: Metadata too large
- **WHEN** a caller sets metadata whose values exceed 256 KB in total
- **THEN** the API answers HTTP 400

### Requirement: Labels
The Compute API SHALL let a caller holding `compute.instances.setLabels` replace the labels of an
instance, given the `labelFingerprint` it last read.

#### Scenario: Set labels
- **WHEN** a permitted caller sets labels `env=dev` with the current fingerprint
- **THEN** the instance shows those labels and a new `labelFingerprint`, and keeps running

### Requirement: Serial port output
The Compute API SHALL return, to a caller holding `compute.instances.getSerialPortOutput`, what
the instance wrote to its first serial port since its last boot, from the byte offset `start`,
with the offset `next` to continue from.

#### Scenario: Console of a running instance
- **WHEN** a permitted caller requests the serial port output of an instance that has booted
- **THEN** `contents` holds the boot messages of the guest, and a second call with `start` set
  to the returned `next` returns only what was written since

#### Scenario: Many reads at once
- **WHEN** a caller with two serial port reads in progress starts a third
- **THEN** the API answers HTTP 429, and the reads of other callers are not held back

#### Scenario: Other ports
- **WHEN** a caller requests port 2
- **THEN** the API answers HTTP 400

### Requirement: Instance retrieval and listing
The Compute API SHALL let a caller holding the matching permission get an instance, list the
instances of a zone, and list the instances of a project aggregated per zone.

#### Scenario: Aggregated list
- **WHEN** a caller requests the aggregated list of instances of a project
- **THEN** each configured zone appears as a key `zones/<zone>` holding its instances

#### Scenario: Instance of another project
- **WHEN** a caller permitted on project A gets, through project A, the name of an instance that
  exists only in project B
- **THEN** the API answers HTTP 404

### Requirement: Instance deletion
The Compute API SHALL let a caller holding `compute.instances.delete` delete an instance,
running or not, returning a zonal operation after which the virtual machine is gone, the disks
attached with `autoDelete` are deleted, the other disks are free, and its address is released.

#### Scenario: Disk held by another instance
- **WHEN** an instance that named a disk with `autoDelete` and never got it, another instance
  holding it, is deleted
- **THEN** the disk is left to the instance that holds it

#### Scenario: Delete an instance
- **WHEN** a permitted caller deletes an instance whose boot disk has `autoDelete` true and
  whose data disk has `autoDelete` false
- **THEN** once the operation is done the instance and its boot disk answer HTTP 404, the data
  disk exists with no `users`, and nothing the platform created for the instance remains in the
  cluster

### Requirement: Instance quotas
The Compute API SHALL refuse the creation of an instance that would take a project past the
installation's quota of instances or of vCPUs, which default to 20 instances and 24 vCPUs per
project, stopped instances included.

#### Scenario: vCPU quota reached
- **WHEN** the instances of a project total 24 vCPUs and a caller inserts one more
- **THEN** the API answers HTTP 429 with reason `quotaExceeded` and creates nothing

#### Scenario: Instances created at the same moment
- **WHEN** several instances are inserted at the same moment in a project that has room for one
- **THEN** one gets its virtual machine, and the operations of the others end with an `error`
  naming the quota, without a virtual machine having been created for them

### Requirement: The project as Compute describes it
The Compute API SHALL return, to a caller holding `compute.projects.get`, the project resource
that clients read before they create an instance: its name and links, with no metadata common
to its instances.

#### Scenario: Project read before an instance is created
- **WHEN** `gcloud compute instances create` reads the project it is about to create an instance in
- **THEN** the API answers HTTP 200 with a `compute#project` naming that project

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

### Requirement: Instances are isolated per project
An instance SHALL be reachable through the API only through the project that holds it, and SHALL
only use disks and subnetworks of that project.

#### Scenario: Subnetwork of another project
- **WHEN** an instance of project A names a subnetwork of project B
- **THEN** the API answers HTTP 400

### Requirement: Backend objects follow their instance
Everything the platform creates in the cluster for an instance SHALL be labelled with its project
and instance, SHALL be removed when the instance or its project is deleted, and SHALL never be
adopted from an object the platform did not create for that same instance.

#### Scenario: Project deleted with running instances
- **WHEN** a project holding running instances is deleted
- **THEN** no virtual machine, pod, secret or volume the platform created for them remains

#### Scenario: Foreign object under the expected name
- **WHEN** an object the platform did not create already holds the name the platform would give
  the virtual machine of an instance
- **THEN** the platform leaves it untouched and the instance's operation ends with an `error`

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
