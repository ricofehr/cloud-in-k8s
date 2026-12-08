# Design

## Context

What an instance needs already exists as resources of the platform:

- `ComputeDisk` publishes, in its status, the claim holding its content (`volume`) and the
  instances using it (`users`, empty so far); a disk in use cannot be deleted.
- `ComputeSubnetwork` publishes the `NetworkAttachmentDefinition` through which a pod gets an
  interface on it; `ComputeNetwork` publishes its security group and one per network tag that a
  firewall rule names. The dataplane job proves these with probe pods carrying the annotations
  `k8s.v1.cni.cncf.io/networks`, `<provider>.kubernetes.io/port_security` and
  `<provider>.kubernetes.io/security_groups`.
- Zonal collections, zonal operations, machine types, the image catalogue and the per-project
  quotas are in place. `ParseReference` reads global and regional references only.
- Kube-OVN runs next to the cluster's own CNI: a pod's first interface is the cluster's, and it
  joins a subnetwork only through the attachment it names.

KubeVirt v1.10.0 is the newest release. A `VirtualMachine` owns a `VirtualMachineInstance`, run
by a launcher pod that inherits the annotations of the template. Volume hotplug is declarative
there (`DeclarativeHotplugVolumes`, beta; the imperative gate is deprecated): a volume marked
`hotpluggable` added to the spec of a running machine is plugged without a restart. The guest's
serial console can be copied to the log of a container of the launcher pod (`logSerialConsole`).

## Goals / Non-Goals

**Goals:**

- Instances that the unmodified `gcloud` and Terraform Google provider create, start, stop and
  delete, booted from the public images, on the VPC networks, under their firewall rules.
- The firewall semantics specified since the networking change, proven on a real guest.
- No right on KubeVirt's kinds, on pods or on their logs unless both backends are enabled.

**Non-Goals:**

- External addresses: the next change moves the NAT gateway from the router to the network.
- A metadata server; credentials in the guest.
- Installing KubeVirt; scheduling instances on particular nodes per zone.

## Decisions

### 1. The custom resource

`ComputeInstance` (namespaced, key `<zone>.<name>`) holds the desired state as the API received
it, normalised: `id`, `description`, `machineType`, `disks` (disk name, device name, `boot`,
`autoDelete`), one `networkInterface` (network, subnetwork, requested `networkIP`, the access
configurations as stored), `tags`, `metadata` items, `labels`, `serviceAccounts` and `scheduling`
as opaque JSON (returned, never acted on, like `bgp` on routers), `running` (the desired power
state) and `resetCount`. Its status adds the shared `ComputeStatus`, `phase`
(`PROVISIONING`, `STAGING`, `RUNNING`, `STOPPING`, `TERMINATED`), `networkIP` and
`observedResetCount`. What is attached is read from the machine, not recorded twice.

Every change that the API reports with an operation is a change of the spec, hence a new
generation, so the existing update operations track it: `start` and `stop` flip `running`,
`reset` increments `resetCount`, `attachDisk` and `detachDisk` edit `disks`, `setTags`,
`setLabels` and `setMetadata` replace their field. The instance is ready for a generation when
the machine is in the power state the spec asks for, with the disks it lists, and the reset it
counts has been done.

*Alternative:* driving KubeVirt's `start`, `stop` and `restart` subresources from the gateway —
rejected: the gateway would need rights on KubeVirt, and an operation could not be derived from
the resource alone.

### 2. From instance to virtual machine

The `InstanceReconciler` ensures, in the project namespace, with the ownership helper of
`backend.go` (named `gcp-<12 hex of the instance UID>`, labelled, never adopted):

- a **Secret** holding the cloud-init user data (decision 5);
- a **`VirtualMachine`**:
  - `runStrategy` `Always` or `Halted` from `running`;
  - CPU cores and guest memory from the machine type; memory is requested in full, CPU at a
    tenth of a core per vCPU for shared-core types, so that small machines pack on small nodes;
  - one disk per `ComputeDisk` listed, each a `persistentVolumeClaim` volume naming the claim
    its status publishes, and named after that claim; the boot disk first, on the `virtio` bus.
    Every data disk is declared `hotpluggable` on a `scsi` bus, whenever it was attached, so
    that attaching and detaching are the same edit of the spec whether the machine runs or not;
  - one interface in `bridge` binding on a Multus network naming the attachment of the
    subnetwork, and no pod network: the guest sees its VPC and nothing of the cluster;
  - `logSerialConsole` on, a random number device, and the cloud-init disk.

It waits, reporting what for, on: the subnetwork's attachment, each disk being `READY`, the
machine reaching the asked power state, the hot-plugged volumes being ready. A machine KubeVirt
cannot start (`ErrorUnschedulable`, `ErrorPvcNotFound`, `CrashLoopBackOff`) is recorded as a
failure, which ends the operation with its reason.

`reset` is done by deleting the `VirtualMachineInstance` once per `resetCount`: KubeVirt powers
the machine off and, under `Always`, boots it again with the same disks.

Deletion: the finalizer deletes the `VirtualMachine`, waits for it and its launcher pod to be
gone, deletes the disks listed with `autoDelete` that the instance holds, that is those it is
the recorded user of, and waits for them to be gone, clears the instance from the `users` of
the others, then releases the instance: a finished delete operation means nothing is left. A
disk is claimed first of all, before anything else can fail, so that what an instance holds
does not depend on how far it got.

An instance whose machine type or zone has left the configuration cannot be described any more;
its machine can still be turned off, which is all the reconciler then does for it.

The state of a machine that was just reset, and the Secret, are read from the cluster itself
rather than from the reconcilers' cache: the first so that a stale read cannot report the reset
as done, the second so that Secrets are neither cached nor watched. Of the pods of the cluster,
only those carrying the instance label are cached.

### 3. Disks of an instance

The use case creates the boot disk of `initializeParams` through the same code as
`disks.insert` (so the same validation and quotas, and `compute.disks.create` is required), then
the instance naming it; if the instance cannot be created the disk is deleted again. The
reconciler waits for the disk like for any other.

`users` on a disk is written by the instance reconciler, in the disk's status, and removed by it
on detach and on deletion. Two instances naming one disk is refused by the use case from the
stored instances; the reconciler refuses it again (first user wins) because two calls made at the
same moment can both pass the first check, as for the other limits.

`ParseReference` gains the zonal form, now that something refers to a disk.

### 4. Network interface, address and firewall tags

The launcher pod template carries the annotations the probe pods of the dataplane job already
use: the attachment, `port_security`, and `security_groups` listing the group of the network
then the group of each tag of the instance that the network publishes. A tag that no rule names
has no group.

- **Address.** Kube-OVN keeps the address of a virtual machine across restarts of its pod; the
  reconciler makes that explicit by pinning it: the `ip_address` annotation carries
  `spec.networkIP` when the caller chose one, otherwise the address first allocated, which the
  reconciler reads back from the launcher pod and writes to `status.networkIP` and into the
  template. The use case refuses a requested address outside the range, reserved by the platform
  (`ReservedAddresses`), or requested or held by another instance of the project.
- **Tags on a running instance.** Security groups are read from the pod. When the tags of an
  instance or the tag groups of its network change, the reconciler patches the annotation on the
  template and on the running launcher pod, and the instance is ready once the pod carries the
  wanted list. `NetworkReconciler` already republishes tag groups when rules change; the instance
  reconciler watches networks to follow them.
- **DHCP.** Two servers answer a guest, and are made to say the same. With a bridge binding,
  KubeVirt answers from inside the launcher pod with what it finds on the pod interface: the
  address, the routes, and the resolvers of the pod. So the template asks Kube-OVN, by its
  `routes` annotation, for two routes covering every address through the gateway of the
  subnetwork (two halves rather than a default route, which is the cluster's in that pod), and
  sets `dnsPolicy: None` with the configured servers. `SubnetworkReconciler` also sets
  `enableDHCP` and the DNS option on every Kube-OVN `Subnet`, for whatever is attached without
  KubeVirt in between. The DNS servers are a new chart value, `compute.dnsServers` (default
  `1.1.1.1`, `8.8.8.8`): instances are outside the cluster network and cannot use the
  cluster's DNS.
- **Access configurations** are stored and returned without `natIP`; one stating a `natIP`, or
  of another type, is refused.

### 5. Guest configuration

`RenderUserData(metadata)` in the domain is a pure function:

- `ssh-keys` and `startup-script` become one cloud-init **boot hook**, a shell script cloud-init
  runs at every boot. It gives each login of `ssh-keys` its account, its keys and passwordless
  `sudo`, withdraws the keys it gave at an earlier boot that the metadata no longer holds, and
  leaves the startup script where cloud-init runs scripts at every boot once the network is up.
  A `#cloud-config` document would not do: cloud-init applies users and written files once per
  instance, so a metadata change would never reach a guest that has booted before. Everything
  taken from the metadata is embedded in base64, and logins that could not be Unix accounts are
  ignored;
- `user-data` alone, with neither of the two other keys: passed as written, which is what an
  image without cloud-init that only runs a script expects;
- `user-data` with one of them: a MIME multipart document carrying the boot hook and the
  caller's document, typed from its first line, so that both apply.

The result goes into the Secret. A change of metadata rewrites the Secret; KubeVirt builds the
NoCloud disk when the machine starts, hence "at the next boot". Metadata is limited to 256 KB in
total and 512 items, and a key to the format Google accepts.

*Alternative:* a metadata server at `169.254.169.254` — out of scope by decision of the
requirements; it is what live metadata and Google's guest agent would need.

### 6. Serial console

`getSerialPortOutput` reads the log of the `guest-console-log` container of the instance's
launcher pod. It is a port of the application layer (`SerialConsole`), implemented in
`kube/store/serial.go` with the typed Kubernetes client; the gateway reads at most 1 MiB,
returns the bytes from `start`, and `next` as the length read. With the machine stopped the
output is empty. The reconciler publishes the name of the launcher pod in the status of the
instance, so the gateway looks for no pod and needs `get` on `pods/log` only, in project
namespaces (decision 8). A caller has at most two reads in progress: each makes the cluster
read a log from its start.

### 7. Use cases, HTTP and IAM

`application/compute/instances.go` follows `disks.go`. `computev1/instances.go` reads the
request shapes of `gcloud` and of the provider: `machineType` as a URL or
`zones/<zone>/machineTypes/<name>`, disks with `initializeParams` or `source`, `networkInterfaces`
naming `network` or `subnetwork`, `tags.items` with `tags.fingerprint`, `metadata.items` with
`metadata.fingerprint`. Fields of unsupported features are refused with `UNIMPLEMENTED`, each by
name; `scheduling`, `serviceAccounts`, `deletionProtection` false and `canIpForward` false are
accepted.

New permissions: `compute.instances.{create,get,list,delete,start,stop,reset,setMetadata,setLabels,setTags,getSerialPortOutput,attachDisk,detachDisk}`,
`compute.subnetworks.use`, and `compute.projects.get` for `GET /v1/projects/{project}`, the
Compute project resource `gcloud` reads before it creates an instance: the platform keeps
nothing there and answers its name and links. Inserting an instance also requires `compute.subnetworks.use`,
`compute.disks.create` for a new disk and `compute.disks.use` for an existing one; attaching
requires `compute.disks.use`. `roles/compute.instanceAdmin.v1` and `roles/compute.networkUser`
are added; `networkAdmin` gains `compute.subnetworks.use`.

Quotas: `instances` (20) and `cpus` (24) join `Quotas`, checked on insert from the stored
instances.

### 8. Backends, chart and access rights

Instances are served when `computeBackend.enabled` and `networkBackend.enabled` are both true;
otherwise the instance store is `store.Unavailable` naming the missing backend. The controller
then also requires KubeVirt's `VirtualMachine` and `VirtualMachineInstance` kinds at start.

Added to the chart only in that case: for the controller, `computeinstances` (and status,
finalizers), `delete` on `computedisks` (the disks an instance takes with it), `virtualmachines`
(get, list, watch, create, patch, delete), `virtualmachineinstances` (get, list, watch, delete)
and `pods` (list, watch); for the gateway, `computeinstances`.

What the controller writes outside the platform's own kinds, the Secret of an instance and the
security group annotation of its pod, it may write **in project namespaces only**. Held
cluster-wide, those two rights would be the cluster's: a token Secret made in `kube-system`
yields the token of any service account, and a patch can change the image of a privileged pod.
So they are in a ClusterRole the chart binds nowhere (`secrets`: get, create, patch, delete;
`pods`: patch), and the gateway's `get` on `pods/log` is in a second one. `ProjectReconciler`
binds the first to the controller's service account and the second to the gateway's in each
project namespace, before the project is reported ready; the controller holds `bind` on those
two roles and `get`, `list`, `watch` and `create` on role bindings, and a `ValidatingAdmissionPolicy` refuses any binding
it makes that is not one of those two pairs, in a namespace carrying the project label. The controller
cannot label a namespace it did not create. Secrets are never listed nor watched.

Those bindings live in the namespace, which bounds them in time as well. The API server learns
of a binding a moment after it stored it, so a new instance refused its Secret is reported as
waiting for the rights of the platform, not as failed: its creation must not fail in a project
that was just made ready. That lasts one minute from the creation of the instance; a refusal
past it has another cause, a quota or an admission policy of the cluster, and is reported as a
failure with that cause. And deleting a project deletes its namespace, where the cluster may
remove the bindings before the instances are finalized: an instance whose Secret can no longer
be read is then finalized all the same, and the Secret goes with the namespace. In a namespace
that stays, the same refusal fails the deletion, which is retried: a binding removed by hand is
not passed over in silence.

A binding removed from a project namespace is made again: `ProjectReconciler` watches the role
bindings that carry the project label, the only ones the controller caches, and a deletion
brings their project back to be reconciled. That adds `list` and `watch` on role bindings to
the controller, which RBAC cannot narrow to a label; they are read rights on objects that hold
no secret. A binding changed in place is left as it is: putting it right would take the right
to update role bindings, which the controller does not have.

Quotas are checked twice, like the single user of a disk: by the use case, and by the
reconciler, because calls made at the same moment all pass the first check. An instance without
a machine counts the instances that have one and those created before it, and gets none past a
quota.

### 9. Verification

- **Unit**: user-data rendering (each combination of keys, several users, a script with quotes),
  instance validation, address checks, quotas, use cases on in-memory stores, handlers for every
  scenario that needs no cluster.
- **envtest**: KubeVirt's two CRDs are vendored under `test/crds/` at v1.10.0. A third
  simulator, `kubetest/machines.go`, plays KubeVirt and the kubelet: for a `VirtualMachine` it
  creates the instance object and a launcher pod carrying the template's annotations and an
  address, follows `runStrategy`, plugs volumes, and lets a switch make a machine unschedulable.
  Tests cover creation, the three waits, stop, start, reset, attach, detach, tag changes on the
  pod, failure, a foreign object, and deletion order.
- **`make e2e-local`**: `gcloud compute instances create / describe / list / stop / start /
  reset / add-tags / add-metadata / add-labels / attach-disk / detach-disk / delete` and
  OpenTofu with `google_compute_instance` and `google_compute_attached_disk`, against the
  simulators. The serial console port has an in-memory implementation there.
- **CI job `instances`** (new, on `kind`): Kube-OVN, Multus, CDI and KubeVirt (with software
  emulation when the runner has no `/dev/kvm`), the chart with both backends and a one-image
  catalogue, then `test/e2e/instances/run.sh`. The guest is handed, as `user-data`, a script
  that reports on its console what cannot be seen from outside:
  - an instance from the image family reaches `RUNNING`, and its serial output shows the guest
    booted and ran the script;
  - the guest took by DHCP the address the API reports, routes through the gateway of its
    subnetwork and the configured DNS servers;
  - a probe pod on the same network reaches the instance only once the instance carries the
    tag a firewall rule names, set while it runs, and no longer once the tag is removed;
  - the guest reaches an outside address through Cloud NAT, from the address the router reports;
  - a disk attached while running appears in the guest as a new block device, and detaches;
  - stop gives `TERMINATED`, start gives `RUNNING` with the same address, a reset a new run;
  - deleting the instance removes its boot disk and frees the data disk; deleting the project
    with an instance left running leaves no machine, pod, secret or volume.
  `publish` waits for this job too.

## Risks / Trade-offs

- [Kube-OVN may not apply a security group change made on a running pod's annotation] → its
  controller, at the version pinned, queues a pod whose security annotations changed; the CI
  job tests exactly that. If it does not hold, tag changes are specified to apply at the next
  start instead, and the spec is amended before merge.
- [The pinned-address annotation and DHCP on a subnet used next to another CNI come from
  Kube-OVN's documentation, not from an observed cluster] → both are observable on the guest's
  console, which the CI job reads.
- [Declarative hotplug is beta in KubeVirt v1.10.0] → the CI job enables the gate explicitly and
  the install guide names it; the reconciler does not depend on the imperative API it replaces.
- [One runner carries Kube-OVN, CDI, KubeVirt and a guest] → the guest is CirrOS with 256 MB;
  the job has a 60 minute bound and full diagnostics.
- [CirrOS has no cloud-init: what is built from `ssh-keys` and `startup-script` is not proven on
  a guest in CI, only the path that carries it there, with `user-data`] → the boot hook is run
  by the unit tests in a directory standing for the file system of a guest, with the commands
  that would change a system replaced; stated in the pull request. The default Debian and
  Ubuntu images are too large to boot in CI.
- [An instance whose metadata holds only `user-data` has no boot hook, so keys given at an
  earlier boot are not withdrawn while it stays so] → documented with the guest configuration.
- [The controller could read and write every Secret of the cluster] → it cannot: see decision
  8, checked by a test that applies the chart's rules to an API server and acts as the
  controller. The admission policy needs Kubernetes 1.30 or later.
- [cloud-init might reuse the user data of the first boot] → for a seed on a disk it cannot
  check its cache without reading the disk, so it reads the disk at every boot
  (`DataSourceNoCloud.check_instance_id`); only its once-per-instance modules are skipped,
  which is why the guest is configured by a boot hook.
- [Launcher pods need more than the `restricted` Pod Security Standard] → project namespaces
  carry no enforcement label today; the install guide states what KubeVirt needs.

## Migration Plan

Additive for the API. On an installation with the network backend, existing subnetworks get
DHCP at the first reconcile after the upgrade. An installation with the compute backend enabled
and the network backend too must install KubeVirt before upgrading, or the controller refuses
to start; one with only one backend is unaffected.

## Open Questions

None that change what is built. Whether tag changes apply to a running instance is a risk with
a stated fallback, settled by the CI job.
