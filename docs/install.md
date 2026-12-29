# Installation

## Requirements

- Kubernetes 1.30 or later and Helm.
- A hostname for the gateway, and a way to expose it: an Ingress controller or a Gateway API
  implementation. TLS is strongly recommended; with cert-manager the chart can request the
  certificate.

## Install

The chart is published as an OCI artifact for every commit of the default branch whose pipeline
passed, at `oci://ghcr.io/<owner>/charts/cloud-in-k8s` (`<owner>` in lower case):

| | |
|---|---|
| Chart version | `0.0.0-g<commit>`, the full commit id |
| Application version | `<commit>`: without an `image.tag`, the chart runs the image built from that commit |

```sh
helm install cloud-in-k8s oci://ghcr.io/<owner>/charts/cloud-in-k8s \
  --version 0.0.0-g<commit> \
  --namespace cloud-in-k8s --create-namespace \
  --set gateway.externalURL=https://cloud.example.com \
  --set exposure.type=ingress \
  --set exposure.ingress.className=example \
  --set exposure.ingress.tls.clusterIssuer=example-issuer \
  --wait
```

Pick a commit whose pipeline run completed: a run cancelled by the next push publishes neither
the image nor the chart. The versions are pre-releases, so `helm` only finds them when
`--version` names one; never use `--devel` or a version range, which would pick an arbitrary
commit. Upgrades name the chart and its version the same way: upgrading from a checkout with
`--reuse-values` would fall back to the checkout's application version, which names no image.

**Pinning.** A chart version and an image tag are names in a registry, and a name can be made to
point at something else by whoever may write there. Nothing published here is signed. To depend
on exactly what you reviewed, pin both by digest:

- the chart: note the digest `helm pull` prints for the version, and install
  `oci://ghcr.io/<owner>/charts/cloud-in-k8s@sha256:<chart digest>`, or have your GitOps tool
  record it;
- the image: set `image.tag` to `<commit>@sha256:<image digest>`. The digest is the one the
  registry reports for the tag `<commit>`, for example with `docker buildx imagetools inspect
  ghcr.io/<owner>/cloud-in-k8s:<commit>`.

The first time a chart is pushed, the registry creates its package with its own visibility:
check that it can be pulled without a credential before a cluster depends on it.

The chart in git, `deploy/chart/cloud-in-k8s`, installs the same way from a checkout; there
`image.tag` has to be given, because the chart's own application version names no published
image.

The chart installs twelve CustomResourceDefinitions (group `cloudk8s.dev`), the gateway, the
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
| `bootstrap.enabled` | `true` | Create the platform administrator after install, and keep the declared workforce pools and administrators below at every upgrade. |
| `organization.id` | `"0"` | The one organization of the installation, 1 to 19 digits: every workforce pool, folder and project belongs to it. Set it once. |
| `organization.displayName` | `""` | Display name of the organization, as `gcloud organizations describe` reports it. Empty: the id. |
| `federation.allowedIssuers` | `[]` | HTTPS issuers the gateway may fetch signing keys from, besides those of declared providers. See [Workforce identity federation](#workforce-identity-federation). |
| `federation.workforcePools` | `[]` | Workforce pools and their OIDC providers, created by the bootstrap and kept as declared. |
| `federation.administrators` | `[]` | `principal://` and `principalSet://` members of declared pools that hold the administrator roles on the organization. |
| `compute.regions` | `us-central1` with zone `us-central1-a` and `autoSubnetCidr` `10.128.0.0/20` | Regions and zones the Compute API exposes. They are names: every zone is this cluster. A zone is named `<region>-<suffix>`; `autoSubnetCidr` is the range an auto mode network gets in the region. |
| `compute.reservedRanges` | `[]` | Ranges no subnetwork may overlap. Required with the network backend. |
| `compute.quotas` | 15 networks, 100 subnetworks, 200 firewall rules, 10 routers, 100 disks, 500 GB of disks in total, 20 instances, 24 vCPUs, 8 static addresses, 8 external addresses in use, 10 ranges for private services access (`globalInternalAddresses`) | How many resources of each kind one project may hold. |
| `compute.dnsServers` | `1.1.1.1`, `8.8.8.8` | DNS servers handed to instances, as IPv4 addresses. Instances sit outside the cluster network and cannot use the cluster's own DNS. |
| `compute.maxDiskSizeGb` | `100` | Largest size of one disk, in GB. |
| `compute.machineTypes` | `e2-micro`, `e2-small`, `f1-micro`, `g1-small` | Machine types the Compute API offers: name, vCPUs, memory. |
| `compute.diskTypes` | `pd-standard` on the default StorageClass, not expandable | Disk types the Compute API offers, each with the StorageClass that backs it and whether that class can grow a volume. |
| `compute.images` | one Debian 12 and one Ubuntu 24.04 build, `amd64` | Public images: image project, name, family, size, HTTPS URL and checksum. |
| `computeBackend.enabled` | `false` | Back images and disks with CDI. See [Compute backend](#compute-backend). |
| `sqlBackend.enabled` | `false` | Serve Cloud SQL (PostgreSQL instances, databases and users), backed by CloudNativePG. See [SQL backend](#sql-backend). |
| `sql.instanceQuota` | `4` | How many instances one project may hold. |
| `sql.storageClass` | `""` | StorageClass of the volumes of instances. Empty: the cluster's default one. It must allow volume expansion for the disk of an instance to grow. |
| `sql.cnpgNamespace` | `cnpg-system` | Namespace the CloudNativePG operator runs in. The pods of an instance accept the operator's requests from there and from nowhere else outside their project. |
| `sql.versions` | `POSTGRES_16`, `POSTGRES_17`, `POSTGRES_18`, on the CloudNativePG `standard` images | The database versions instances can run, by Google's name, each with its container `image`. No version older than `POSTGRES_16` is accepted. Every image must be pinned by digest: `<repository>:<tag>@sha256:<hex>`. |
| `sql.tiers` | `db-f1-micro`, `db-g1-small` | The tiers instances can take: `milliCpu` and `ramBytes` of each server, and the largest data disk (`diskQuotaGb`). |
| `sql.backupStore.endpoint` | `""` | URL of the S3-compatible store the backups go to, such as `http://store.example.com:9000`. Empty: the provider's own endpoint. See [Backups](#backups). |
| `sql.backupStore.bucket` | `""` | Bucket the backups and the archived log go to. It must exist. Empty, with the other `sql.backupStore` values: backups are off, and asking for them is refused. |
| `sql.backupStore.region` | `""` | Region of the bucket, when the store needs one. |
| `sql.backupStore.credentialsSecret` | `""` | Name of a Secret of the release namespace that holds the keys `ACCESS_KEY_ID` and `ACCESS_SECRET_KEY`. Required with a bucket. |
| `sql.backupStore.egressCIDRs` | `[]` | CIDR ranges the servers of an instance may reach the store at, on the port of its endpoint. Empty: see [Backups](#backups). |
| `sql.flags` | `max_connections`, `work_mem`, `maintenance_work_mem`, `log_min_duration_statement`, `log_connections`, `log_disconnections`, `statement_timeout`, `idle_in_transaction_session_timeout`, `timezone` | The database flags callers may set: name, type (`integer` with `min` and `max`, `boolean`, `string`, `enum` with `allowed`), whether the server restarts to apply it, and the `versions` it exists in. |
| `networkBackend.enabled` | `false` | Back networks, subnetworks, firewall rules and Cloud NAT with Kube-OVN and Multus. See [Network backend](#network-backend). |
| `networkBackend.externalSubnet` | `""` | Kube-OVN Subnet that Cloud NAT and the external addresses of instances take their addresses from. Empty: neither. |
| `networkBackend.peeringEndpointRange` | `169.254.128.0/17` | Link-local block the peerings of [private services access](services/service-networking.md) take their endpoints from, a `/30` per connection. Inside `169.254.0.0/16`, `/24` or larger. The default holds 8192 links, less the one around the metadata address `169.254.169.254`. Set it before the first connection: a change renumbers the links of existing connections, and fails those beyond a smaller block. |

The chart refuses to render a configuration with no region, a region or zone listed twice, an
invalid or overlapping range, or the network backend enabled without reserved ranges. It also
refuses an image without a checksum or whose URL is not HTTPS, an image, machine type or disk
type listed twice, a disk type that names no `storageClass`, the compute backend enabled
without a disk type or without a machine type, and a DNS server that is not an IPv4 address.
With the SQL backend enabled it refuses a database version whose image has no digest, a version,
a tier or a flag listed twice, and an operator namespace that is not a namespace name.
For workforce identity federation, it refuses an organization id that is not 1 to 19 digits, an
issuer (declared or allowed) that is not HTTPS, a pool or provider id that breaks Google's id
rules or is listed twice, a session duration outside 900s to 43200s, a provider without an issuer
or a client id, an attribute mapping without `google.subject` or with a key or value the
platform does not serve, an administrator that is not a workforce member or names a pool the
values do not declare, and declarations with the bootstrap disabled. Each message names the
pool, the provider and the field, or the member.

`gateway.externalURL` must not change after the first key file is handed out: existing key
files would point at the old token endpoint.

An example Argo CD Application is in [`deploy/argocd/application.yaml`](../deploy/argocd/application.yaml).

## The administrator key

The bootstrap Job creates the system project `platform-system`, the service account
`platform-admin@platform-system.iam.gserviceaccount.com` with owner and project creator rights
on the organization, and one key, delivered once as a Secret:

```sh
kubectl -n cloud-in-k8s get secret cloud-in-k8s-admin-key \
  -o jsonpath='{.data.key\.json}' | base64 --decode > admin.json
```

Upgrades run the Job again; it never creates a second key while that Secret exists. Once you
have stored the key file safely you may delete the Secret's content from the cluster, but keep
the Secret object itself, or the next upgrade issues a new key.

If the key is lost: delete the `IAMServiceAccountKey` objects in namespace
`cloud-platform-system`, delete the Secret, and run `helm upgrade` to get a fresh one.

## Workforce identity federation

People sign in as themselves through an OpenID Connect identity provider (for example
Keycloak), as with Google's Workforce Identity Federation: the provider's ID token is exchanged
at `/sts/v1/token` for a platform access token, and IAM bindings name the person or their
groups. How it works for callers is in [authentication](authentication.md#people-workforce-identity-federation).

### Declaring a pool and the first administrators

A pool, its providers and the members that get the administrator roles on the organization are
best declared in the values, so that the installation stays the source of truth:

```yaml
organization:
  id: "0"
federation:
  workforcePools:
    - id: people
      displayName: People
      sessionDuration: 3600s
      providers:
        - id: corp-idp
          issuerUri: https://idp.example.com/realms/cloud
          clientId: cloud-portal
          attributeMapping:
            google.subject: assertion.sub
            google.groups: assertion.groups
  administrators:
    - principalSet://iam.googleapis.com/locations/global/workforcePools/people/group/admins
```

At the identity provider, this needs a client `cloud-portal` whose ID tokens carry the person's
groups in a top-level `groups` claim, as a list of group names (a "groups" mapper or scope,
depending on the product), and an `admins` group.

The bootstrap Job, at install and at every upgrade:

- creates or updates each declared pool and provider, and marks them declared: through the API
  they read like any other and refuse to be changed or deleted (`FAILED_PRECONDITION`), and so
  does every provider of a declared pool;
- **replaces** a pool created through the API under the id of a declared pool: it deletes that
  pool with all its providers and creates the declared one, which gets a new UID, so tokens
  obtained through the former pool stop working and bindings granted to it match nobody;
- deletes every provider of a declared pool that the values do not list, the pools it declared
  before that the values no longer list, and never touches pools created through the API under
  other ids;
- binds the administrator roles (`roles/owner`, `roles/resourcemanager.projectCreator`) on the
  organization to the `administrators`, and takes them back from the members it declared before
  that the values no longer list. It records the members it declared in the organization policy
  (annotation `cloudk8s.dev/declared-administrators`) and leaves every other binding as it is,
  those made through the API included. The members are pinned to the declared pools as they
  exist, and only to a declared pool, so a pool deleted and created again by someone else does
  not inherit them. It also binds the administrator service account to those roles again,
  should a write through the API have removed it. **A member that
  leaves the list loses the administrator roles even if someone also bound it to them by hand**:
  the bootstrap cannot tell who made a binding. Bind such a member again after the upgrade, or to
  another role.

The bootstrap holds on to the pool it created: it writes the declared providers into that pool,
by its UID, and the API deletes a pool or a provider only by the UID it read, so a delete aimed
at a pool being replaced cannot remove the declared one. If someone creates a pool under the
declared id while the bootstrap replaces it, the run fails, binding nothing to their pool; run
the upgrade again.

A declared pool that cannot be created holds back nothing else. The bootstrap still applies the
other declared pools and providers, deletes the pools no longer declared, and sets the
administrators: those removed from the values lose their rights, those of the other pools are
pinned to them. What it does not apply is that pool, its providers, and the rights of its
administrators, which are not bound to anything until the pool is declared. The Job then fails
with an error naming each such pool and saying the rest was applied. Someone holding the
`roles/iam.workforcePoolAdmin` role can cause this for a pool they created through the API
under an id the values now declare, by creating it again during every upgrade: delete their
pool or revoke their role, then upgrade again.

The bootstrap refuses to run on a configuration file without the `federation` section, which
the chart always writes (possibly empty): a file written before federation existed must not be
taken for one that declares nothing, which would delete every declared pool and administrator.
An upgrade with `--reuse-values` from a release installed before federation renders with the
defaults, an empty section included. The chart refuses unknown keys under `organization` and
`federation`, in each pool and provider too, so a misspelt key such as `workforcepools` fails
the render, naming the key, rather than empty the declarations.

That is how the **first person gets rights**: a member of `admins` exchanges an ID token and
holds `roles/owner` and `roles/resourcemanager.projectCreator` on the organization, so they can
create folders and projects, grant roles on the organization (`gcloud organizations
add-iam-policy-binding`) and manage workforce pools without any service account key. The project they create
binds their own principal to `roles/owner`, as a project created by a service account does.

Pools can also be created through the API by a platform administrator, with
`gcloud iam workforce-pools` (see [IAM](services/iam.md#workforce-pools-and-providers)); such a
pool can be bound in policies, the organization policy included.

### Where signing keys come from, and egress

A provider either carries its signing keys inline, `jwksJson` (a JSON Web Key Set, as the
issuer publishes it), or lets the gateway fetch them from its issuer: discovery at
`<issuerUri>/.well-known/openid-configuration`, then its `jwks_uri`, which must be on the same
host. The gateway fetches only from the issuers of declared providers and from
`federation.allowedIssuers`, only over HTTPS, and caches the keys: it fetches them again for a
token naming a key it does not hold, and refreshes the discovery and the keys on the first
exchange after they are an hour old (not on a timer), so a key the issuer withdraws stops being
accepted once a fetch made after that hour has succeeded. While the issuer cannot be fetched the
keys held keep serving, for at most 24 hours after the last successful fetch: past that, no
cached key verifies anything, and exchanges through its providers answer `503` until a fetch
succeeds. Disabling the provider is the way to cut a key off at once. A provider created through
the API must carry its keys inline unless its issuer is in `federation.allowedIssuers`, even
an issuer of a declared provider.

So **the gateway pods need egress over HTTPS to those issuers**: allow it in your network
policies and proxies. Inline keys need no egress, but must be updated in the values when the
identity provider rotates its keys. If an issuer cannot be reached, exchanges through its
providers answer `503` and tokens already issued keep working. A `503` is also answered for a
token naming a key the gateway does not hold yet when the keys were fetched less than five
seconds ago; like the response time, it tells an anonymous caller that a pool and a provider
exist: pool and provider ids are not secrets. The CA bundle of the gateway
image is used to verify the issuer's certificate.

### Setting it once

- `organization.id` is the parent every pool and top-level folder reports, and the one `gcloud`
  must name with `--organization`. Changing it later leaves the existing pools and folders under
  the old id, where the API no longer finds them. The display name can change at any upgrade.
- A person's access token lasts the pool's `sessionDuration` (15 minutes to 12 hours). Removing a
  person or a group membership at the identity provider takes effect at their next exchange;
  disabling the provider or the pool (`disabled: true`) cuts off every token at once.
- Browser sign-in (`gcloud auth login --login-config`) is not implemented yet: people sign in
  with a credential configuration reading an ID token, see
  [authentication](authentication.md#signing-in-with-gcloud).

## Network backend

Without a network backend the platform serves projects, IAM, regions and zones, and answers
`501 UNIMPLEMENTED` on networks, subnetworks, firewall rules, routers and addresses. To serve them, the
cluster must run, before `networkBackend.enabled` is set:

- **Multus**, so that pods can have more than one interface.
- **Kube-OVN in non-primary mode** (`cni.nonPrimaryCNI=true` in its chart), next to the
  cluster's own CNI, which keeps the pod network. The platform is tested against Kube-OVN
  `v1.17.2`.
- For **Cloud NAT and external addresses**, optional: Kube-OVN's VPC NAT gateway enabled, and an **external network**,
  that is a Kube-OVN `Subnet` with free addresses that can reach outside the cluster, attached
  through a `NetworkAttachmentDefinition` (Kube-OVN documents this as the external network of
  a VPC gateway). Its name goes in `networkBackend.externalSubnet`. The attachment must be
  **without an `ipam` section**: the platform creates its NAT gateways without a default
  address (`noDefaultEIP`), and Kube-OVN leaves such a gateway in `ContainerCreating` when the
  attachment asks it for one.

**Sizing the external network.** Every address the platform hands out comes from it: one for
the gateway of each network that has a NAT or an instance with an external address, one per
NAT, one per static address, and one per ephemeral address of a running instance.
`compute.quotas.routers`, `staticAddresses` and `inUseAddresses` bound what one project takes;
when the network runs out, the operation that needed an address ends with a
`FAILED_PRECONDITION` error naming it, and the instance keeps running without one.

Installing these is the job of whatever provisions the cluster, not of this chart. If the
backend is enabled on a cluster that lacks its kinds, the controller refuses to start and its
log names them.

Then:

```sh
helm upgrade cloud-in-k8s oci://ghcr.io/<owner>/charts/cloud-in-k8s --version 0.0.0-g<commit> --namespace cloud-in-k8s --reuse-values \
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
- With the SQL backend, a project namespace holding a Cloud SQL instance with a public address
  gets a pod that names the external network's attachment, which is in another namespace, as its
  second interface (`<namespace>/<attachment>@ext0`). Its init container runs as root with the
  capabilities `NET_ADMIN` and `NET_RAW` and no other, to set the address and its routes up.
  Keep the attachment **without an `ipam` section** (see above): the platform reserves the
  address itself and the pod configures it, because Kube-OVN gives an attachment an address only
  when its IPAM is on.

If project networks must be closed to other users of the cluster, restrict, with an admission
policy, who may set the `k8s.v1.cni.cncf.io/networks` annotation to an attachment of a `cloud-*`
namespace or set those two annotations. Multus `namespaceIsolation` closes the first gap too,
but **it is not compatible with Cloud NAT**: a NAT gateway pod runs in Kube-OVN's namespace and
attaches to the subnetwork of a project, which is a cross-namespace attachment that
`namespaceIsolation` refuses. Turn it on only on an installation without Cloud NAT. For the same
reason, an admission policy on those annotations must let through the pods of Kube-OVN's NAT
gateways (`vpc-nat-gw-*`, in Kube-OVN's namespace) and the pods named `sql-*-proxy` of the
project namespaces, which attach to the external network the same way. The platform sets no Pod
Security label on project namespaces; if the cluster enforces a level on them by default, it must
be `privileged` for the namespaces of projects with public Cloud SQL addresses, because that init
container runs as root and `baseline` and `restricted` refuse `NET_ADMIN` and `NET_RAW`.

**NAT gateways created before the attachment was named.** Up to and including the first release
with Cloud NAT, the platform did not tell Kube-OVN through which attachment a NAT gateway joins
its subnetwork, and next to another CNI such a gateway never became ready. Kube-OVN does not
rebuild a gateway when only that annotation changes: after upgrading, delete the StatefulSet
`vpc-nat-gw-<name>` of each such gateway in Kube-OVN's namespace, and Kube-OVN recreates it with
the attachment.

**Upgrading to the release with external addresses.** The gateway of a NAT now belongs to its
network, so that the NAT and the external addresses of the network's instances share it. At
the upgrade the controller replaces each router's gateway by one of its network: **the address
of a NAT may change**, and its traffic stops for the time the new gateway takes to start.
Instances stored earlier with an access configuration, the default of
`gcloud compute instances create`, get an ephemeral external address as if created now, within
`compute.quotas.inUseAddresses`; remove the access configuration of those that must stay
internal (`gcloud compute instances delete-access-config`) before the upgrade.

**Rolling back from it.** Right after `helm rollback`, delete what the older release does not
know of, so that its routers can make their own gateways again:

```sh
kubectl delete iptables-fip-rules.kubeovn.io,vips.kubeovn.io --selector cloudk8s.dev/project-id
kubectl delete iptables-eips.kubeovn.io --selector 'cloudk8s.dev/owner-kind in (ComputeInstance,ComputeAddress)'
kubectl delete vpc-nat-gateways.kubeovn.io --selector cloudk8s.dev/owner-kind=ComputeNetwork
```

Static addresses stay stored as `computeaddresses` objects in their project namespaces; the
older release neither serves nor deletes them, and a project holding one cannot finish its
deletion until the newer release is back or they are deleted by hand.

**Disabling the backend again.** Delete the networks, subnetworks, firewall rules, routers and
addresses of every project first. With the backend off nothing releases them, and their projects could no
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
helm upgrade cloud-in-k8s oci://ghcr.io/<owner>/charts/cloud-in-k8s --version 0.0.0-g<commit> --namespace cloud-in-k8s --reuse-values \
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
they sit on their VPC network, and reach outside it only through Cloud NAT or their external
address.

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

## SQL backend

What the API does and how it differs from Google Cloud is in
[services/cloud-sql.md](services/cloud-sql.md).

Cloud SQL is served when `sqlBackend.enabled` is true. With it off, every Cloud SQL method
answers `501 UNIMPLEMENTED` naming the missing backend, and the platform holds no right on
CloudNativePG's kinds. The cluster must run, before the controller starts:

- **CloudNativePG 1.26 or later**, with the kinds `clusters`, `databases`, `backups` and
  `scheduledbackups` of `postgresql.cnpg.io/v1`. The controller refuses to start without them,
  and its log names the missing kinds, as it does for the other backends. Install the operator
  in the namespace named by `sql.cnpgNamespace`.
- **Kubernetes 1.30 or later**, for the admission policy that keeps the controller's rights
  inside project namespaces (see [What runs with which rights](#what-runs-with-which-rights)).
- A **StorageClass** for the volumes of instances: `sql.storageClass`, or the cluster's default
  one. Growing the disk of an instance is a volume expansion, so the class must allow it.
- For backups only, the **Barman Cloud plugin** and an S3 bucket: see [Backups](#backups).

Every instance runs on the container image the catalogue (`sql.versions`) gives its database
version. The images are pinned by digest; move to a newer build of a version by changing its
digest, which restarts the servers of the instances that run it.

**Private addresses.** An instance with a `privateNetwork` needs the network backend too, and a
private services connection on its network (see
[services/service-networking.md](services/service-networking.md)). The controller takes a
`/28` block of a reserved range for each such instance and runs a front end for it: a
Deployment `sql-<instance>-proxy` in the project namespace, with an interface on that block,
running **the platform's own image** as `cloud-in-k8s sql-proxy`. The chart gives the controller
that image and its pull policy (`--self-image`, `--self-image-pull-policy`) from `image.*`; the
controller refuses to start with the SQL backend and no image. The nodes must be able to pull it
under that policy: the pull secrets of the platform's namespace are not copied to project
namespaces, so use a public registry, or a registry the nodes are configured for. The
instance's address and the `serverCaCert` that signs its server certificate are in
`gcloud sql instances describe`; connect with `sslmode=verify-ca`.

**Pods of an instance.** The servers run in the instance's project namespace and accept
connections from each other, from the platform's front end of the instance and from the operator
namespace only. They reach the cluster DNS, each other and the cluster API: a network policy
cannot name the API server's address, so the policy lets them out to any address on ports 443 and
6443, which also lets them reach any HTTPS service outside the cluster.

**Disabling the backend again.** Delete the instances of every project first. With the backend
off nothing removes their CloudNativePG objects, and their projects could no longer be deleted.

### Backups

Backups, restores and clones of instances (see [services/cloud-sql.md](services/cloud-sql.md#backups))
are on when `sql.backupStore` is set. Until then, asking for them is refused with `400`, and the
platform needs nothing of what follows. Before the controller starts with a store configured, the
cluster must run:

- **The Barman Cloud plugin of CloudNativePG, version 0.16.0**, installed in the namespace of
  the CloudNativePG operator (`sql.cnpgNamespace`), with its `ObjectStore` kind
  (`barmancloud.cnpg.io/v1`). The controller refuses to start without that kind, and its log says
  so. Install it from the release manifest of its version, after checking that the file is the
  one you reviewed (`sha256sum`):

  ```sh
  kubectl apply -f https://github.com/cloudnative-pg/plugin-barman-cloud/releases/download/v0.16.0/manifest.yaml
  kubectl -n cnpg-system rollout status deployment/barman-cloud
  ```

  The plugin **needs cert-manager** (it ships an `Issuer` and two `Certificate`s that the operator
  and the plugin authenticate each other with), installed first and running, with its webhook
  ready. Any cert-manager that serves `cert-manager.io/v1` does; the plugin does not use the
  `ClusterIssuer`s you may have.
- **An S3-compatible bucket**, and a key pair that can list, read, write and delete in it.
  Create the Secret in the namespace of the release **before** installing the chart, and name it
  in `sql.backupStore.credentialsSecret`:

  ```sh
  kubectl -n cloud-in-k8s create secret generic sql-backup-credentials \
    --from-literal ACCESS_KEY_ID=... --from-literal ACCESS_SECRET_KEY=...
  ```

  ```yaml
  sqlBackend:
    enabled: true
  sql:
    backupStore:
      endpoint: https://s3.example.com
      bucket: sql-backups
      region: us-east-1
      credentialsSecret: sql-backup-credentials
  ```

  The controller reads that Secret, and only that one, and copies it into the namespace of each
  project that has an instance with backups, adding the `REGION` key from `sql.backupStore.region`.
  The servers of an instance read the copy through the plugin: **a database user cannot reach
  it**, but the key pair is on the same pods as the data, so give it rights on that bucket only.
  The chart refuses a bucket with no `credentialsSecret`.

Each instance writes below `<bucket>/<project number>/<instance uid>/` and nothing deletes those
files, when the instance is deleted or not: the recovery window of its settings drops old backups
while it exists, and the files of a deleted instance are the bucket's to expire (a lifecycle
rule). The bucket therefore holds the data of every project: give it the protection that implies.

**The pods' route to the store.** The network policy of an instance lets its servers out to the
port of `sql.backupStore.endpoint` (443 for `https`, 80 for `http`, unless the URL gives one). With
an endpoint that is an **IP address**, the rule names that address and no other. With a **host
name**, which a policy cannot name, it opens that port to every address, unless
`sql.backupStore.egressCIDRs` lists the ranges the store is reachable at: the rule then allows
those ranges and no other, whatever the endpoint is. Setting it is the hardening of a store reached
by name, since a compromised server could otherwise send data to any address on that port. For a store inside the
cluster use its Service name, not its cluster IP: many network policy implementations match the
address of the pod behind a Service, not the Service's own, and would not let the servers
through to a cluster IP.

## Folders: upgrading and rolling back

An installation upgraded to a release with folders keeps its projects where they were: a project
without a parent is a child of the organization, and the platform policy becomes the
organization policy as it is. The upgrade adds the `Folder` CustomResourceDefinition and the
gateway's rights on folders, on folder policies and on the `hierarchy` Lease of the platform
namespace; the first bootstrap run records the declared administrators.

After a rollback to a release without folders, the gateway ignores folders and the parent of
projects: a project inside a folder keeps its own bindings and those of the organization, and
loses those of its folders. If no upgrade follows, delete the folders by hand
(`kubectl delete folders.cloudk8s.dev --all`, which takes their policies with them). The older
bootstrap ignores the annotation the newer one wrote.

## Using it

See the [README](../README.md#provision-services-with-gcloud) for the client configuration and
a `gcloud` example for every service. The gateway lists its own REST methods at `/openapi.json`
and renders them at `/swagger`; [DEEP.md](../DEEP.md) explains how the platform is built.

## What runs with which rights

| Component | Cluster access |
|---|---|
| gateway | reads and writes the platform's custom resources in every namespace (the networking ones only with the network backend, disks only with the compute backend, instances only with both); creates and reads its signing-key Secret. With the compute backend: reads the DataVolumes of the platform namespace, to tell whether each image is imported. With both backends: **in project namespaces only**, reads the log of pods, which is where the serial port of an instance is read. Reads and writes the cluster-scoped Folders; in the platform namespace, creates, lists and deletes the policies of folders and holds the Lease `hierarchy` that serializes changes to the folder tree |
| controller | reads Projects; creates and deletes namespaces (it only deletes a namespace it owns); creates each project's initial IAM policy. With the network backend: reads the networking resources and the instances, and creates, updates and deletes Kube-OVN objects and Multus attachments (it only changes those it made). With the compute backend: reads disks; creates, patches and deletes CDI DataVolumes (only those it made) in the platform namespace and in project namespaces; reads and patches claims, to grow a disk; may use the volumes of the platform namespace as the source of a copy. With both backends: updates instances and deletes the disks an instance takes with it; creates, patches and deletes KubeVirt virtual machines (only those it made) and deletes their running instance, to reset one; lists and watches pods, of which it only follows those that run an instance; **in project namespaces only**, patches pods and reads, creates, patches and deletes Secrets by name |
| controller, with the SQL backend | reads and updates the SQL resources (instances, databases, users) and their status. **In project namespaces only**: gets, lists, creates, patches and deletes CloudNativePG Clusters, Databases, Backups and ScheduledBackups, Secrets (by name), Deployments and NetworkPolicies, and gets and lists pods. It never watches those kinds: it looks at them again after a short pause. With a backup store, it also gets the one Secret of `sql.backupStore.credentialsSecret` in the platform namespace, and, in project namespaces, handles the Barman Cloud plugin's `ObjectStore`s |
| bootstrap | creates the system project, the administrator account, its key and the admin Secret; creates, updates and deletes workforce pools and providers (only those it declared); reads and updates the organization policy (the `platform` IAMPolicy), and no other |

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

**Rights that come with the SQL backend.** The controller makes the CloudNativePG objects of an
instance, the Secrets that carry the password verifiers of its users, a network policy and a
Deployment in the project namespace of the instance. These rights too are in a role the chart
binds nowhere, which the controller binds to itself in each project namespace it creates, under
the same admission policy: the controller cannot read a Secret in `kube-system`, nor watch any of
these kinds, nor bind the role anywhere else.

With both backends on, the controller also creates `ProducerSubnetwork` objects, the private
blocks of instances, which it otherwise only reads.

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
kubectl delete folders.cloudk8s.dev --all         # and the policies of the folders
kubectl delete crd projects.cloudk8s.dev folders.cloudk8s.dev iamserviceaccounts.cloudk8s.dev \
  iamserviceaccountkeys.cloudk8s.dev iampolicies.cloudk8s.dev computenetworks.cloudk8s.dev \
  computesubnetworks.cloudk8s.dev computefirewalls.cloudk8s.dev computerouters.cloudk8s.dev \
  computeaddresses.cloudk8s.dev computedisks.cloudk8s.dev computeinstances.cloudk8s.dev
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

This release provides projects, IAM, authentication, networking, images, disks, instances and their external addresses. The next services rely on
operators that the cluster must already run; installing them is the job of whatever provisions
the cluster, not of this chart:

| Service | Needs |
|---|---|
| Cloud SQL | CloudNativePG (see [SQL backend](#sql-backend)); for backups also the Barman Cloud plugin and cert-manager (see [Backups](#backups)) |
| Pub/Sub | NATS with JetStream |
| Load balancers | a `LoadBalancer` implementation (for example Cilium LB-IPAM with L2 announcements) and Gateway API |
| Certificate Manager | cert-manager |
