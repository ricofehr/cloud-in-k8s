# Installation

## Requirements

- Kubernetes 1.30 or later and Helm.
- A hostname for the gateway, and a way to expose it: an Ingress controller or a Gateway API
  implementation. TLS is strongly recommended; with cert-manager the chart can request the
  certificate.

## Install

```sh
helm install cloud-in-k8s deploy/chart/cloud-in-k8s \
  --namespace cloud-in-k8s --create-namespace \
  --set gateway.externalURL=https://cloud.example.com \
  --set exposure.type=ingress \
  --set exposure.ingress.className=example \
  --set exposure.ingress.tls.clusterIssuer=example-issuer \
  --wait
```

The chart installs eight CustomResourceDefinitions (group `cloudk8s.dev`), the gateway, the
controller, a bootstrap Job and a ConfigMap holding the installation's configuration.

**Namespaces named `cloud-*` belong to the platform.** Each project lives in the namespace
`cloud-<project id>`, which the controller creates and deletes with the project. Don't create
namespaces with that prefix for anything else. The controller never takes over a namespace that
already exists, so creating such a namespace first only makes the project with that ID fail.
Putting a workload into a namespace the controller already created is worse: deleting the project
deletes the namespace and that workload with it.

### Values

| Value | Default | Meaning |
|---|---|---|
| `gateway.externalURL` | *(required)* | Public base URL. Written into every key file as `token_uri`; its host is the one exposed. |
| `image.repository`, `image.tag` | chart's `appVersion` | Image to run. |
| `imagePullSecrets` | `[]` | Pull secrets for a private registry. |
| `gateway.replicas` | `2` | Gateway replicas; the gateway is stateless. |
| `exposure.type` | `none` | `none`, `ingress` or `httpRoute`. |
| `exposure.ingress.className` | `""` | Ingress class. |
| `exposure.ingress.tls.clusterIssuer` | `""` | cert-manager ClusterIssuer that issues the certificate. |
| `exposure.httpRoute.parentRefs` | `[]` | Gateways the HTTPRoute attaches to. |
| `bootstrap.enabled` | `true` | Create the platform administrator after install. |
| `compute.regions` | `us-central1` with zone `us-central1-a` and `autoSubnetCidr` `10.128.0.0/20` | Regions and zones the Compute API exposes. They are names: every zone is this cluster. A zone is named `<region>-<suffix>`; `autoSubnetCidr` is the range an auto mode network gets in the region. |
| `compute.reservedRanges` | `[]` | Ranges no subnetwork may overlap. Required with the network backend. |
| `compute.quotas` | 15 networks, 100 subnetworks, 200 firewall rules, 10 routers, 100 disks, 500 GB of disks in total, 20 instances, 24 vCPUs | How many resources of each kind one project may hold. |
| `compute.dnsServers` | `1.1.1.1`, `8.8.8.8` | DNS servers handed to instances, as IPv4 addresses. Instances sit outside the cluster network and cannot use the cluster's own DNS. |
| `compute.maxDiskSizeGb` | `100` | Largest size of one disk, in GB. |
| `compute.machineTypes` | `e2-micro`, `e2-small`, `f1-micro`, `g1-small` | Machine types the Compute API offers: name, vCPUs, memory. |
| `compute.diskTypes` | `pd-standard` on the default StorageClass, not expandable | Disk types the Compute API offers, each with the StorageClass that backs it and whether that class can grow a volume. |
| `compute.images` | one Debian 12 and one Ubuntu 24.04 build, `amd64` | Public images: image project, name, family, size, HTTPS URL and checksum. |
| `computeBackend.enabled` | `false` | Back images and disks with CDI. See [Compute backend](#compute-backend). |
| `networkBackend.enabled` | `false` | Back networks, subnetworks, firewall rules and Cloud NAT with Kube-OVN and Multus. See [Network backend](#network-backend). |
| `networkBackend.externalSubnet` | `""` | Kube-OVN Subnet that Cloud NAT takes its addresses from. Empty: no Cloud NAT. |

The chart refuses to render a configuration with no region, a region or zone listed twice, an
invalid or overlapping range, or the network backend enabled without reserved ranges. It also
refuses an image without a checksum or whose URL is not HTTPS, an image, machine type or disk
type listed twice, a disk type that names no `storageClass`, the compute backend enabled
without a disk type or without a machine type, and a DNS server that is not an IPv4 address.

`gateway.externalURL` must not change after the first key file is handed out: existing key
files would point at the old token endpoint.

An example Argo CD Application is in [`deploy/argocd/application.yaml`](../deploy/argocd/application.yaml).

## The administrator key

The bootstrap Job creates the system project `platform-system`, the service account
`platform-admin@platform-system.iam.gserviceaccount.com` with platform-wide owner and project
creator rights, and one key, delivered once as a Secret:

```sh
kubectl -n cloud-in-k8s get secret cloud-in-k8s-admin-key \
  -o jsonpath='{.data.key\.json}' | base64 --decode > admin.json
```

Upgrades run the Job again; it never creates a second key while that Secret exists. Once you
have stored the key file safely you may delete the Secret's content from the cluster, but keep
the Secret object itself, or the next upgrade issues a new key.

If the key is lost: delete the `IAMServiceAccountKey` objects in namespace
`cloud-platform-system`, delete the Secret, and run `helm upgrade` to get a fresh one.

## Network backend

Without a network backend the platform serves projects, IAM, regions and zones, and answers
`501 UNIMPLEMENTED` on networks, subnetworks, firewall rules and routers. To serve them, the
cluster must run, before `networkBackend.enabled` is set:

- **Multus**, so that pods can have more than one interface.
- **Kube-OVN in non-primary mode** (`cni.nonPrimaryCNI=true` in its chart), next to the
  cluster's own CNI, which keeps the pod network. The platform is tested against Kube-OVN
  `v1.17.2`.
- For **Cloud NAT**, optional: Kube-OVN's VPC NAT gateway enabled, and an **external network**,
  that is a Kube-OVN `Subnet` with free addresses that can reach outside the cluster, attached
  through a `NetworkAttachmentDefinition` (Kube-OVN documents this as the external network of
  a VPC gateway). Its name goes in `networkBackend.externalSubnet`. The attachment must be
  **without an `ipam` section**: the platform creates its NAT gateways without a default
  address (`noDefaultEIP`), and Kube-OVN leaves such a gateway in `ContainerCreating` when the
  attachment asks it for one.

Installing these is the job of whatever provisions the cluster, not of this chart. If the
backend is enabled on a cluster that lacks its kinds, the controller refuses to start and its
log names them.

Then:

```sh
helm upgrade cloud-in-k8s deploy/chart/cloud-in-k8s --namespace cloud-in-k8s --reuse-values \
  --set networkBackend.enabled=true \
  --set networkBackend.externalSubnet=<external subnet> \
  --set-json 'compute.reservedRanges=["<pod range>","<service range>","<node range>","<external range>"]'
```

`compute.reservedRanges` is required with the backend: name the pod and service ranges of the
cluster, the range of its nodes and that of the external network. A pod or a NAT gateway attached
to a subnetwork that overlaps one of them can no longer tell the two apart. The platform also
refuses, on its own, a subnetwork that overlaps the external network it is configured with.

**Hardening.** Tenants reach the platform through its API only and cannot create pods. Whoever
else can create pods on the cluster is not held by project networks:

- Multus lets a pod name an attachment of another namespace unless its `namespaceIsolation`
  option is on.
- Firewall rules apply to a pod only through the `port_security` and `security_groups`
  annotations it carries (see [services/compute-networking.md](services/compute-networking.md)).
  A pod attached without them is not firewalled, and one that names the security group of
  another network joins it.

If project networks must be closed to other users of the cluster, restrict, with an admission
policy, who may set the `k8s.v1.cni.cncf.io/networks` annotation to an attachment of a `cloud-*`
namespace or set those two annotations. Multus `namespaceIsolation` closes the first gap too,
but **it is not compatible with Cloud NAT**: a NAT gateway pod runs in Kube-OVN's namespace and
attaches to the subnetwork of a project, which is a cross-namespace attachment that
`namespaceIsolation` refuses. Turn it on only on an installation without Cloud NAT. For the same
reason, an admission policy on those annotations must let through the pods of Kube-OVN's NAT
gateways (`vpc-nat-gw-*`, in Kube-OVN's namespace).

**NAT gateways created before the attachment was named.** Up to and including the first release
with Cloud NAT, the platform did not tell Kube-OVN through which attachment a NAT gateway joins
its subnetwork, and next to another CNI such a gateway never became ready. Kube-OVN does not
rebuild a gateway when only that annotation changes: after upgrading, delete the StatefulSet
`vpc-nat-gw-<name>` of each such gateway in Kube-OVN's namespace, and Kube-OVN recreates it with
the attachment.

**Disabling the backend again.** Delete the networks, subnetworks, firewall rules and routers of
every project first. With the backend off nothing releases them, and their projects could no
longer be deleted.

What the API does and how it differs from Google Cloud is in
[services/compute-networking.md](services/compute-networking.md).

## Compute backend

Without a compute backend the platform answers `501 UNIMPLEMENTED` on images, machine types,
disk types and disks. To serve them, the cluster must run, before `computeBackend.enabled` is
set:

- **CDI**, the Containerized Data Importer of KubeVirt. The platform is tested against CDI
  `v1.67.0`. KubeVirt itself is needed only for [instances](#instances).
- **A StorageClass for each disk type** of `compute.diskTypes`. An empty `storageClass` means the
  default class of the cluster.

Installing these is the job of whatever provisions the cluster, not of this chart. If the
backend is enabled on a cluster that lacks CDI, the controller refuses to start and its log
names the missing kind.

Then:

```sh
helm upgrade cloud-in-k8s deploy/chart/cloud-in-k8s --namespace cloud-in-k8s --reuse-values \
  --set computeBackend.enabled=true
```

**Disk types.** Map each disk type you want to offer to a StorageClass, and declare it
`expandable` only when that class has `allowVolumeExpansion: true`: the API refuses to resize a
disk of a type that is not declared expandable, rather than start an operation the storage
would refuse.

```yaml
compute:
  diskTypes:
    - name: pd-standard
      description: "Standard persistent disk"
      storageClass: ""          # the default class of the cluster
      expandable: false
    - name: pd-ssd
      description: "SSD persistent disk"
      storageClass: ceph-block-ssd
      expandable: true
```

**Images.** As soon as it starts, the controller downloads every image of `compute.images` into
a volume of the platform namespace, on the StorageClass of the first disk type. The cluster
therefore needs outbound HTTPS access to the URLs of the catalogue, and room for the images:
the default catalogue takes 7 GB. An image is offered (`READY`) only once its content matched
its checksum; `kubectl -n cloud-in-k8s get datavolumes` shows the imports.

- To offer **other images**, replace the catalogue. Pin a dated build, never a `latest` URL, and
  take the checksum from the publisher. `diskSizeGb` is the virtual size of the image, rounded
  up, which `qemu-img info` reports. A family resolves to its `READY` member listed last, so a
  new build is added after the previous one.
- To **mirror** the images, for a cluster without access to the Internet, copy the files to an
  HTTPS server the cluster reaches and change only the URLs: the checksums stay those of the
  publisher.
- The default catalogue is `amd64`. An `arm64` cluster needs a catalogue of `arm64` images, with
  `architecture: ARM64`.
- An image removed from the catalogue is removed from the cluster at the next upgrade. The
  disks created from it are copies and keep their content.

**Storage that clones.** A disk created from an image is a copy of the image's volume. With a
CSI driver that supports volume cloning or snapshots, CDI makes that copy without moving data;
otherwise it copies the whole image for every disk, which is fine for a few GB and slow beyond.

**Node-local storage.** Volumes are filled when the disk is created, not when a pod first uses
it. On a StorageClass that binds a volume to a node, such as a local-path provisioner, a disk is
therefore tied to a node before any instance exists, and the instance has to run there.

**Disabling the backend again.** Delete the disks of every project first. With the backend off
nothing releases them, and their projects could no longer be deleted.

What the API does and how it differs from Google Cloud is in
[services/compute-disks.md](services/compute-disks.md).

## Instances

Instances are served when **both backends** are enabled: an instance boots from a disk and sits
on a subnetwork. With one backend only, instance calls answer `501 UNIMPLEMENTED` and name the
backend that is missing. Besides what the two backends need, the cluster must run:

- **KubeVirt**. The platform is tested against KubeVirt `v1.10.0`.
- Its **`DeclarativeHotplugVolumes` feature gate**, through which disks are attached to and
  detached from running instances. It is beta in that version; do not also enable the older
  `HotplugVolumes` gate, which takes precedence over it.
- **Kubernetes 1.30 or later**, for the admission policy that keeps the controller's rights
  inside project namespaces (see [What runs with which rights](#what-runs-with-which-rights)).
- **Hardware virtualisation** on the nodes that run instances. Without it KubeVirt can emulate
  the processor (`developerConfiguration.useEmulation`), which is far too slow for anything but
  tests.

```sh
kubectl -n kubevirt patch kubevirt kubevirt --type merge --patch \
  '{"spec":{"configuration":{"developerConfiguration":{"featureGates":["DeclarativeHotplugVolumes"]}}}}'
```

Once both backends are enabled, **the controller refuses to start on a cluster without
KubeVirt**, and its log names the missing kinds. An installation that already has both backends
must therefore get KubeVirt before it is upgraded to a release that serves instances.

**Subnetworks serve DHCP.** From this release on, every subnetwork hands its workloads their
address, its gateway and the servers of `compute.dnsServers`, including the subnetworks that
existed before the upgrade. Set `compute.dnsServers` to resolvers your instances can reach:
they sit on their VPC network, and reach outside it only through Cloud NAT.

**Project namespaces run virtual machine pods.** KubeVirt runs each instance in a pod of its
project namespace. Those pods need more than the `restricted` Pod Security Standard allows; the
platform sets no Pod Security label on project namespaces, so a cluster that enforces
`restricted` by default must exempt the `cloud-*` namespaces as KubeVirt documents.

**Sizing.** An instance asks its node for all the memory of its machine type, plus what
KubeVirt adds for the machine itself, and for a tenth of a core per vCPU when its machine type
is shared-core. `compute.quotas.instances` and `compute.quotas.cpus` bound what one project can
take.

**Disabling a backend again.** Delete the instances of every project first, then what the
backend you disable serves.

What the API does and how it differs from Google Cloud is in
[services/compute-instances.md](services/compute-instances.md).

## Using it

See the [README](../README.md#provision-services-with-gcloud) for the client configuration and
a `gcloud` example for every service. The gateway lists its own REST methods at `/openapi.json`
and renders them at `/swagger`; [DEEP.md](../DEEP.md) explains how the platform is built.

## What runs with which rights

| Component | Cluster access |
|---|---|
| gateway | reads and writes the platform's custom resources in every namespace (the networking ones only with the network backend, disks only with the compute backend, instances only with both); creates and reads its signing-key Secret. With the compute backend: reads the DataVolumes of the platform namespace, to tell whether each image is imported. With both backends: **in project namespaces only**, reads the log of pods, which is where the serial port of an instance is read |
| controller | reads Projects; creates and deletes namespaces (it only deletes a namespace it owns); creates each project's initial IAM policy. With the network backend: reads the networking resources, and creates, updates and deletes Kube-OVN objects and Multus attachments (it only changes those it made). With the compute backend: reads disks; creates, patches and deletes CDI DataVolumes (only those it made) in the platform namespace and in project namespaces; reads and patches claims, to grow a disk; may use the volumes of the platform namespace as the source of a copy. With both backends: reads instances and deletes the disks an instance takes with it; creates, patches and deletes KubeVirt virtual machines (only those it made) and deletes their running instance, to reset one; lists and watches pods, of which it only follows those that run an instance; **in project namespaces only**, patches pods and reads, creates, patches and deletes Secrets by name |
| bootstrap | creates the system project, the administrator account, its key and the admin Secret |

All pods of the platform run as non-root with a read-only root filesystem and satisfy the
`restricted` Pod Security Standard.

**Rights that come with instances.** The controller keeps the cloud-init configuration of each
instance in a Secret of its project namespace, and writes one annotation, the security groups,
on the pod that runs it; the gateway reads the serial port of an instance from the log of that
pod. Held on the whole cluster, rights on Secrets, on pods and on their logs would be the keys
to it, so the platform holds them **in project namespaces only**: the chart defines them in two
roles it binds nowhere, one for the controller and one for the gateway, the controller binds
them in each project namespace it creates, and a `ValidatingAdmissionPolicy` of the chart
refuses any other binding it would make: another role, another account, another namespace. The
controller can neither list nor watch Secrets, and can neither create nor delete a pod; the
gateway cannot list pods, and reads the log of the one pod the controller names on the
instance. This needs Kubernetes 1.30 or later. If the controller's binding is removed from a
project namespace, creating an instance there fails with the refusal of the cluster as its
cause, and deleting one fails in the controller's log, until the binding is back. Without the
gateway's binding, only the serial port of the instances of that project cannot be read. The
controller watches the bindings it made, and makes again one that is removed; one that is
changed in place it leaves as it is. Removing a binding therefore does not withdraw the rights
of the platform from a project: deleting the project does, and removes everything made for it.

One right does span the cluster, read-only: the controller lists and watches pods, of which it
keeps those that run an instance. An installation with one backend, or none, holds none of the
rights above.

## Uninstall

```sh
helm uninstall cloud-in-k8s --namespace cloud-in-k8s
```

The CustomResourceDefinitions are kept on purpose, and with them every project, account, key
and policy: they carry `helm.sh/resource-policy: keep` for Helm and
`argocd.argoproj.io/sync-options: Delete=false,Prune=false` for Argo CD, so deleting the
release or the Application does not delete them. To remove everything:

```sh
kubectl delete projects.cloudk8s.dev --all        # removes every cloud-* namespace
kubectl delete crd projects.cloudk8s.dev iamserviceaccounts.cloudk8s.dev \
  iamserviceaccountkeys.cloudk8s.dev iampolicies.cloudk8s.dev computenetworks.cloudk8s.dev \
  computesubnetworks.cloudk8s.dev computefirewalls.cloudk8s.dev computerouters.cloudk8s.dev \
  computedisks.cloudk8s.dev computeinstances.cloudk8s.dev
kubectl delete namespace cloud-in-k8s
```

Delete the projects **before** uninstalling the chart: the controller is what removes their
namespaces and what they hold in Kube-OVN, CDI and KubeVirt.

### Moving from a `gcp-in-k8s` release

The project was called `gcp-in-k8s` before. Its API group was `gcpk8s.dev` and the namespaces it
created started with `gcp-`. The new chart neither reads nor adopts those resources, so an old
release cannot be upgraded in place: remove it the same way, with its own names, then install
the new chart.

```sh
kubectl delete projects.gcpk8s.dev --all          # the old controller removes every gcp-* namespace
helm uninstall gcp-in-k8s --namespace gcp-in-k8s
kubectl get crd -o name | grep '\.gcpk8s\.dev$' | xargs kubectl delete
kubectl delete namespace gcp-in-k8s
```

## Prerequisites for the services to come

This release provides projects, IAM, authentication, networking, images, disks and instances. The next services rely on
operators that the cluster must already run; installing them is the job of whatever provisions
the cluster, not of this chart:

| Service | Needs |
|---|---|
| External addresses of instances | nothing more: the external network Cloud NAT already uses |
| Cloud SQL | CloudNativePG |
| Pub/Sub | NATS with JetStream |
| Load balancers | a `LoadBalancer` implementation (for example Cilium LB-IPAM with L2 announcements) and Gateway API |
| Certificate Manager | cert-manager |
