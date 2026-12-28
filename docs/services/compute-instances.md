# Compute Engine: instances

The gateway serves, under `/compute/`, the instances of the Google **Compute Engine v1** REST
API: virtual machines booted from the [public images](compute-disks.md#images), on the
[VPC networks](compute-networking.md) of their project, under its firewall rules.

Instances need **both backends** and **KubeVirt** (see [install.md](../install.md#instances));
with one backend only, instance calls answer `501 UNIMPLEMENTED` and name the backend that is
missing, while what the other backend serves keeps working.

## Client configuration

The same as for [networking](compute-networking.md#client-configuration): one endpoint override
for the whole Compute API.

Supported Terraform resources: `google_compute_instance`, `google_compute_attached_disk`.

## Supported methods

Paths come after `/compute/v1/projects/{project}`. Every method needs the Google permission of
the same name on the project, such as `compute.instances.start`.

| Resource | Methods | Path |
|---|---|---|
| Instances | `insert`, `list`, `get`, `delete`, `aggregatedList` | `/zones/{zone}/instances`, `/aggregated/instances` |
| | `start`, `stop`, `reset` | `/zones/{zone}/instances/{instance}/{method}` |
| | `setMetadata`, `setLabels`, `setTags` | `/zones/{zone}/instances/{instance}/{method}` |
| | `attachDisk`, `detachDisk` | `/zones/{zone}/instances/{instance}/{method}` |
| | `addAccessConfig`, `deleteAccessConfig` | `/zones/{zone}/instances/{instance}/{method}` |
| | `getSerialPortOutput` | `/zones/{zone}/instances/{instance}/serialPort` |
| Project | `get` | the project path itself: `gcloud` reads it before it creates an instance |
| Operations | `get`, `wait` | `/zones/{zone}/operations` |

Creating an instance needs more than `compute.instances.create`: `compute.subnetworks.use` on
its subnetwork, `compute.disks.create` for a new boot disk and `compute.disks.use` for an
existing disk. Attaching a disk needs `compute.disks.use` too. An external address needs
`compute.subnetworks.useExternalIp`, and a static one `compute.addresses.use` as well.

Two roles of the [role catalogue](iam.md#predefined-roles) are made for instances:
`roles/compute.instanceAdmin.v1` (everything on instances and disks, the use of subnetworks, and
read access to what an instance is built from) and `roles/compute.networkUser` (the use of
subnetworks, and read access to networks and subnetworks).

## Creating an instance

```sh
gcloud compute instances create demo-vm --project=demo-project --zone=us-central1-a \
  --machine-type=e2-small --subnet=demo-sub \
  --image-family=debian-12 --image-project=debian-cloud \
  --tags=web --metadata-from-file=ssh-keys=keys.txt
```

- **The boot disk** is created with the instance from an image or an image family, named after
  the instance unless you name it, and deleted with it unless `autoDelete` is off. An existing
  `READY` disk of the zone can be the boot disk instead. Other disks are existing disks; a disk
  serves one instance at a time.
- **The interface** is on a subnetwork of the region of the zone: the one you name, or the one
  an auto mode network has there. An instance has exactly one interface.
- **Its internal address** is a free address of that subnetwork, or the one you choose with
  `--private-network-ip`. It stays the same for the life of the instance, across stops, starts
  and resets.
- **The operation** is done once the virtual machine runs, which comes before its guest has
  finished booting. Until then the instance is `PROVISIONING` or `STAGING`. If the cluster
  cannot start the machine, the operation ends with the reason and the instance can be deleted.

## External addresses

An access configuration (`ONE_TO_ONE_NAT`, the default of `gcloud compute instances create`)
gives the instance an address of the installation's external network, mapped to its internal
address: what the firewall rules of its network let in reaches the instance on that address,
and its own connections leave from it, whether or not a Cloud NAT covers its subnetwork.

```sh
# No external address.
gcloud compute instances create demo-vm ... --no-address
# A static address, reserved first (see networking).
gcloud compute addresses create demo-ip --project=demo-project --region=us-central1
gcloud compute instances create demo-vm ... --address=demo-ip
# Given and taken away on an existing instance, running or not.
gcloud compute instances delete-access-config demo-vm --project=demo-project --zone=us-central1-a
gcloud compute instances add-access-config demo-vm --project=demo-project --zone=us-central1-a
```

```hcl
resource "google_compute_address" "demo" {
  name   = "demo-ip"
  region = "us-central1"
}

resource "google_compute_instance" "demo" {
  # ...
  network_interface {
    subnetwork = google_compute_subnetwork.demo.id
    access_config {
      nat_ip = google_compute_address.demo.address
    }
  }
}
```

The address is reported as `natIP` once the platform holds it, which comes after the operation
that asked for it. An **ephemeral** address (no `natIP` in the request) is held while the
instance runs, and let go when it stops or loses its access configuration. A **static** address
is kept by its project until it is deleted; an instance using it lists it, and the address names
the instance in `users`. An address serves one instance at a time.

## Lifecycle

```sh
gcloud compute instances stop demo-vm --project=demo-project --zone=us-central1-a
gcloud compute instances start demo-vm --project=demo-project --zone=us-central1-a
gcloud compute instances reset demo-vm --project=demo-project --zone=us-central1-a
gcloud compute instances get-serial-port-output demo-vm --project=demo-project --zone=us-central1-a
```

A stopped instance is `TERMINATED`: it keeps its disks, its internal address, a static external
address, its tags and its metadata, and takes nothing from the cluster but its disks. `reset` powers a running instance off and on
again on the same disks. The serial port output is what the guest wrote to its first serial
port since it last booted; it is empty while the instance is stopped.

## Disks

```sh
gcloud compute instances attach-disk demo-vm --project=demo-project --zone=us-central1-a \
  --disk=demo-data --device-name=data
gcloud compute instances detach-disk demo-vm --project=demo-project --zone=us-central1-a --disk=demo-data
```

A disk is attached to and detached from a running instance without a restart: the guest sees a
block device appear or go. In the guest, a disk carries its device name as its serial number,
so a Linux guest finds it under `/dev/disk/by-id/`. A disk lists the instance that uses it in
`users`, and cannot be deleted meanwhile. The boot disk cannot be detached.

## Firewall rules and network tags

An instance is a workload of its network: the [firewall rules](compute-networking.md) of the
network apply to it, and nothing reaches it until a rule allows it. The **network tags** of an
instance are what rules name in `targetTags` and `sourceTags`:

```sh
gcloud compute firewall-rules create demo-allow-web --project=demo-project --network=demo-net \
  --allow=tcp:80 --source-ranges=10.10.0.0/24 --target-tags=web
gcloud compute instances add-tags demo-vm --project=demo-project --zone=us-central1-a --tags=web
```

A change of tags reaches a running instance without a restart, and so does a rule that starts
or stops naming one of its tags. An instance reaches outside addresses from its external
address, or when a [Cloud NAT](compute-networking.md) covers its subnetwork.

## Guest configuration

An instance has no metadata server. Three metadata keys are handed to the guest by
**cloud-init**, which the default images carry, from a disk the platform attaches:

| Key | Effect in the guest |
|---|---|
| `ssh-keys` | one `<login>:<public key>` per line, as at Google: each login gets an account, its keys and passwordless `sudo` |
| `startup-script` | runs at every boot, once the network is up |
| `user-data` | a cloud-init document of yours (`#cloud-config`, a script, ...), applied next to the two above |

- **A metadata change takes effect at the next boot**, that is after a stop and a start or a
  reset; the API returns the new metadata at once. A key removed from `ssh-keys` is withdrawn
  at that boot.
- Other keys are stored and returned, and are not visible in the guest.
- Metadata holds at most 256 KB in total and 512 keys.
- When `user-data` is the only one of the three keys, it is handed to the guest exactly as
  written, which is what an image without cloud-init that only runs a script expects. Nothing
  else is configured in the guest then: keys given at an earlier boot stay until `ssh-keys` or
  `startup-script` is set again.
- The guest gets its address, its routes and the DNS servers of the installation by DHCP. It
  sees two routes through the gateway of its subnetwork, one for each half of the address
  space, rather than one default route: they amount to the same.

## How it maps to the cluster

| Resource | Backed by |
|---|---|
| Instance | a KubeVirt `VirtualMachine` in the project namespace, sized by its machine type, and a Secret holding its cloud-init configuration |
| Boot and data disks | the claims of its [disks](compute-disks.md#how-it-maps-to-the-cluster); data disks are hot-pluggable volumes |
| Interface | an interface of the virtual machine on the attachment of its subnetwork, in the security group of its network and in those of its tags |
| Serial port | the log of the `guest-console-log` container of the pod that runs the machine |
| External address | an `IptablesEIP` on the gateway of its network (its own when ephemeral, that of the static address otherwise) and an `IptablesFIPRule` mapping it to the internal address |

The virtual machine and the Secret are named `cloud-<12 hex digits>` after the unique id of the
instance, never after its name, and are labelled `cloudk8s.dev/project-id` and
`cloudk8s.dev/owner-uid`. The platform never adopts an object it did not create: if the name is
taken, the operation ends with an error.

```sh
kubectl -n cloud-<project> get computeinstances
kubectl -n cloud-<project> get virtualmachines,virtualmachineinstances
```

## Differences from Google Cloud

- **External addresses come from the installation's external network**, not from the
  internet: an instance is reachable from wherever that network is. An ephemeral address is let
  go when the instance stops and a new one, possibly different, is taken when it starts again.
  `updateAccessConfig`, `setPublicPtr` and the network tier change nothing or answer `501`, and
  an ephemeral address cannot be promoted to a static one. Where the installation has no
  external network, an access configuration is stored and gives no address.
- **A project holds at most 8 external addresses in use** by default (`compute.quotas.inUseAddresses`),
  ephemeral addresses of stopped instances excluded, and the public addresses of the project's
  Cloud SQL instances included. Past it, the operation that needs one ends
  with the quota as its error and the instance runs without an external address.
- **No metadata server**, hence no Google guest agent, no OS Login, no live metadata and no
  credential in the guest: `serviceAccounts` and `scheduling` are stored and returned, and
  change nothing.
- **A project holds at most 20 instances and 24 vCPUs** by default, stopped instances included.
  Instances created at the very same moment may all be accepted by the API: those past the
  quota then get no virtual machine, and their operation ends with the quota as its error.
- **One interface, IPv4 only.** Several interfaces, alias ranges, IPv6 and IP forwarding answer
  `501`. `networkIP` is an address, not the name of a reserved one.
- **An instance keeps its machine type.** `setMachineType`, `setServiceAccount`,
  `setScheduling`, `suspend`, `resume`, `setDiskAutoDelete` and `patch` answer `501`.
- **Not supported**, each answered `501`: guest accelerators, local SSDs, shielded and
  confidential instances, a minimum CPU platform, reservations, deletion protection, custom
  host names, instance templates and machine images, bulk creation, creating a data disk with
  the instance, read-only attachments, and customer-supplied encryption keys.
- **Only serial port 1** is kept, at most 1 MiB per call, since the last boot. A caller reads
  at most two serial ports at a time; one more answers `429`.
- A machine type sets the vCPUs and the memory of the guest. A shared-core type asks its node
  for a tenth of a core per vCPU; memory is asked for in full.
- An instance on a disk type whose storage is tied to a node runs on that node.
- Zones are names: an instance "of a zone" runs wherever the one cluster places it.
