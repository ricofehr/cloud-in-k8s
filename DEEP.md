# cloud-in-k8s in depth

This document explains the platform from three angles: **what it serves** (each Google service,
what is implemented and its REST paths), **how it is designed**, and **how the code implements
that design**. It complements the [README](README.md), which shows how to use the platform, and
the pages under [docs/services](docs/services), which list the differences from Google Cloud.

The REST tables below are checked against the code by a test
(`internal/wiring/deepdoc_test.go`): a method added to or removed from a service without its row
fails the build. The same list is served by the gateway itself at `/openapi.json`.

- [1. Services](#1-services)
- [2. Design and architecture](#2-design-and-architecture)
- [3. Code](#3-code)

---

## 1. Services

The gateway serves every Google service below a path prefix equal to the Google service name,
followed by the same versioned paths as the Google API. A client is pointed at a prefix through
its endpoint override:

| Google service | Prefix | `gcloud` override | Terraform provider setting |
|---|---|---|---|
| Cloud Resource Manager v1, v2, v3 | `/cloudresourcemanager/` | `CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDRESOURCEMANAGER` | `resource_manager_custom_endpoint` (v1), `resource_manager_v3_custom_endpoint` (v3) |
| IAM v1 | `/iam/` | `CLOUDSDK_API_ENDPOINT_OVERRIDES_IAM` | `iam_custom_endpoint`, `iam_beta_custom_endpoint` |
| Compute Engine v1 | `/compute/` | `CLOUDSDK_API_ENDPOINT_OVERRIDES_COMPUTE` | `compute_custom_endpoint` |
| Service Networking v1 | `/servicenetworking/` | none: `gcloud` has no override for it, so `gcloud services vpc-peerings` cannot be used | `service_networking_custom_endpoint` |
| Cloud SQL Admin v1beta4 | `/sql/` | `CLOUDSDK_API_ENDPOINT_OVERRIDES_SQL`, set to the gateway root: `gcloud` adds `sql/v1beta4/` itself | `sql_custom_endpoint`, ending in `/sql/v1beta4/` |

Status of the Google services the platform aims at:

| Service | Status | Backed by |
|---|---|---|
| Resource Manager (organization, folders, projects) | implemented | one organization from the configuration; a cluster-scoped `Folder` per folder; a Kubernetes namespace per project |
| IAM (service accounts, keys, roles, policies, workforce pools and providers) | implemented | custom resources; roles compiled into the binary |
| Authentication (service account keys) | implemented | platform-signed tokens |
| Security Token Service (workforce identity federation: token exchange, introspection) | implemented | ID tokens of an OpenID Connect provider, verified with its keys; platform-signed tokens |
| Browser sign-in for people (`gcloud auth login --login-config`) | planned | the platform as an OAuth authorization server in front of the identity provider |
| Compute Engine: regions, zones | implemented | names from the installation's configuration |
| Compute Engine: VPC networks, subnetworks, firewall rules, Cloud Router and Cloud NAT | implemented, optional | Kube-OVN in non-primary mode, Multus |
| Compute Engine: images, machine types, disk types, disks | implemented, optional | CDI (Containerized Data Importer) |
| Compute Engine: instances | implemented, optional | KubeVirt, on top of the two backends above |
| Compute Engine: external addresses of instances, ephemeral and static | implemented, optional | Kube-OVN floating addresses on the external network |
| Private services access (global internal ranges, Service Networking connections) | implemented, optional | a Kube-OVN producer `Vpc` per connection, peered with the network's `Vpc` |
| Private Service Connect | planned | |
| Cloud SQL (PostgreSQL instances, databases, users) | implemented, optional | CloudNativePG |
| Cloud Run | planned | Deployment, Service and HTTPRoute |
| Pub/Sub | planned | NATS JetStream |
| Load balancers, Certificate Manager | planned | `LoadBalancer` Services, Gateway API, cert-manager |

### 1.1 Resource Manager

A project is the unit that owns every other resource. Creating one creates a `Project` custom
resource; the controller gives it a namespace `cloud-<projectId>`, a random 12-digit project
number and an initial IAM policy that makes its creator, a service account or a federated
person, owner. Creation is a long-running
operation. Deletion is immediate and final: the namespace goes, and everything in it with it.
Details and differences: [docs/services/resource-manager.md](docs/services/resource-manager.md).

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/cloudresourcemanager/v1/projects` | Create a project under the organization or a folder; returns an operation | resourcemanager.projects.create |
| `GET` | `/cloudresourcemanager/v1/projects` | List the projects the caller may get | any authenticated caller |
| `GET` | `/cloudresourcemanager/v1/projects/{project}` | Get a project by id or number | resourcemanager.projects.get |
| `PUT` | `/cloudresourcemanager/v1/projects/{project}` | Change the display name and labels of a project, or move it to another parent | resourcemanager.projects.update; to move it, resourcemanager.projects.move and resourcemanager.projects.create on the destination |
| `DELETE` | `/cloudresourcemanager/v1/projects/{project}` | Delete a project and everything it owns | resourcemanager.projects.delete |
| `POST` | `/cloudresourcemanager/v1/projects/{project}:getIamPolicy` | Get the IAM policy of a project | resourcemanager.projects.getIamPolicy |
| `POST` | `/cloudresourcemanager/v1/projects/{project}:setIamPolicy` | Replace the IAM policy of a project | resourcemanager.projects.setIamPolicy |
| `POST` | `/cloudresourcemanager/v1/projects/{project}:testIamPermissions` | Test which permissions the caller holds on a project | any authenticated caller |
| `POST` | `/cloudresourcemanager/v1/projects/{project}:getAncestry` | List the project, the folders above it and the organization | resourcemanager.projects.get |
| `GET` | `/cloudresourcemanager/v1/operations/{operation}` | Poll the operation of a project creation or of a folder change | resourcemanager.projects.get on the project, or resourcemanager.folders.get on the folder |

Projects are listed and read by id or number; the list holds only the projects the caller may
get, and accepts the `filter` terms `gcloud` and Terraform use.

**Organization**

The installation has one organization, `organizations/{id}` with the id and display name of
the chart values. Its IAM policy is the platform policy: a role bound there holds on every
folder and project.

| Method | Path | What it does | Requires |
|---|---|---|---|
| `GET` | `/cloudresourcemanager/v1/organizations/{organization}` | Get the organization of the installation | resourcemanager.organizations.get |
| `POST` | `/cloudresourcemanager/v1/organizations:search` | List the organization when the caller may get it | any authenticated caller |
| `POST` | `/cloudresourcemanager/v1/organizations/{organization}:getIamPolicy` | Get the IAM policy of the organization | resourcemanager.organizations.getIamPolicy |
| `POST` | `/cloudresourcemanager/v1/organizations/{organization}:setIamPolicy` | Replace the IAM policy of the organization | resourcemanager.organizations.setIamPolicy |
| `POST` | `/cloudresourcemanager/v1/organizations/{organization}:testIamPermissions` | Test which permissions the caller holds on the organization | any authenticated caller |

**Folders**

Folders nest up to ten levels under the organization. Each is a cluster-scoped `Folder` custom
resource with a random 12-digit id; its IAM policy is an `IAMPolicy` named `folder-<id>` in the
platform namespace, owned by the folder. `gcloud` calls v2, the Terraform provider v3; both
serve the same folders. Every change to the tree takes a Lease named `hierarchy` in the platform
namespace first, so concurrent moves cannot make a cycle.

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/cloudresourcemanager/v2/folders` | Create a folder, its parent in the parent query parameter; returns a done operation | resourcemanager.folders.create |
| `GET` | `/cloudresourcemanager/v2/folders` | List the folders of a parent that the caller may get | resourcemanager.folders.list |
| `POST` | `/cloudresourcemanager/v2/folders:search` | Search the folders the caller may get | any authenticated caller |
| `GET` | `/cloudresourcemanager/v2/folders/{folder}` | Get a folder | resourcemanager.folders.get |
| `PATCH` | `/cloudresourcemanager/v2/folders/{folder}` | Change the display name of a folder | resourcemanager.folders.update |
| `DELETE` | `/cloudresourcemanager/v2/folders/{folder}` | Delete an empty folder at once; returns the folder | resourcemanager.folders.delete |
| `POST` | `/cloudresourcemanager/v2/folders/{folder}:move` | Move a folder to another parent; returns a done operation | resourcemanager.folders.move, and resourcemanager.folders.create on the destination |
| `POST` | `/cloudresourcemanager/v2/folders/{folder}:getIamPolicy` | Get the IAM policy of a folder | resourcemanager.folders.getIamPolicy |
| `POST` | `/cloudresourcemanager/v2/folders/{folder}:setIamPolicy` | Replace the IAM policy of a folder | resourcemanager.folders.setIamPolicy |
| `POST` | `/cloudresourcemanager/v2/folders/{folder}:testIamPermissions` | Test which permissions the caller holds on a folder | any authenticated caller |

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/cloudresourcemanager/v3/folders` | Create a folder, its parent in the body; returns a done operation | resourcemanager.folders.create |
| `GET` | `/cloudresourcemanager/v3/folders` | List the folders of a parent that the caller may get | resourcemanager.folders.list |
| `GET` | `/cloudresourcemanager/v3/folders:search` | Search the folders the caller may get | any authenticated caller |
| `GET` | `/cloudresourcemanager/v3/folders/{folder}` | Get a folder | resourcemanager.folders.get |
| `PATCH` | `/cloudresourcemanager/v3/folders/{folder}` | Change the display name of a folder | resourcemanager.folders.update |
| `DELETE` | `/cloudresourcemanager/v3/folders/{folder}` | Delete an empty folder at once; returns a done operation | resourcemanager.folders.delete |
| `POST` | `/cloudresourcemanager/v3/folders/{folder}:move` | Move a folder to another parent; returns a done operation | resourcemanager.folders.move, and resourcemanager.folders.create on the destination |
| `POST` | `/cloudresourcemanager/v3/folders/{folder}:getIamPolicy` | Get the IAM policy of a folder | resourcemanager.folders.getIamPolicy |
| `POST` | `/cloudresourcemanager/v3/folders/{folder}:setIamPolicy` | Replace the IAM policy of a folder | resourcemanager.folders.setIamPolicy |
| `POST` | `/cloudresourcemanager/v3/folders/{folder}:testIamPermissions` | Test which permissions the caller holds on a folder | any authenticated caller |
| `GET` | `/cloudresourcemanager/v3/effectiveTags` | List the tags of a folder, a project or the organization: always none | read access to the parent |

### 1.2 IAM

There are two kinds of identity: service accounts, and people federated through a workforce
pool. A service account key is an RSA pair generated by the platform: the public half is stored
as a certificate, the private half is returned once inside a Google-format key file whose
`token_uri` points at the platform, and is never stored. A person is named by their pool and the
subject their identity provider gave them, and carries the groups and attributes the provider's
attribute mapping produced. Roles are a fixed catalogue compiled into the binary; a project's
policy binds roles to members, `serviceAccount:`, `principal://` and `principalSet://` members
being the ones that match a caller. Details: [docs/services/iam.md](docs/services/iam.md).

**Service accounts**

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/iam/v1/projects/{project}/serviceAccounts` | Create a service account | iam.serviceAccounts.create |
| `GET` | `/iam/v1/projects/{project}/serviceAccounts` | List the service accounts of a project | iam.serviceAccounts.list |
| `GET` | `/iam/v1/projects/{project}/serviceAccounts/{account}` | Get a service account | iam.serviceAccounts.get |
| `PATCH` | `/iam/v1/projects/{project}/serviceAccounts/{account}` | Change the display name or description of a service account | iam.serviceAccounts.update |
| `PUT` | `/iam/v1/projects/{project}/serviceAccounts/{account}` | Replace the display name and description of a service account | iam.serviceAccounts.update |
| `DELETE` | `/iam/v1/projects/{project}/serviceAccounts/{account}` | Delete a service account and its keys | iam.serviceAccounts.delete |
| `POST` | `/iam/v1/projects/{project}/serviceAccounts/{account}:enable` | Enable a service account | iam.serviceAccounts.enable |
| `POST` | `/iam/v1/projects/{project}/serviceAccounts/{account}:disable` | Disable a service account | iam.serviceAccounts.disable |

**Keys**

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/iam/v1/projects/{project}/serviceAccounts/{account}/keys` | Create a key; the key file is returned once | iam.serviceAccountKeys.create |
| `GET` | `/iam/v1/projects/{project}/serviceAccounts/{account}/keys` | List the keys of a service account | iam.serviceAccountKeys.list |
| `GET` | `/iam/v1/projects/{project}/serviceAccounts/{account}/keys/{key}` | Get a key, without private material | iam.serviceAccountKeys.get |
| `DELETE` | `/iam/v1/projects/{project}/serviceAccounts/{account}/keys/{key}` | Delete a key; it stops working at once | iam.serviceAccountKeys.delete |

**Roles**

| Method | Path | What it does | Requires |
|---|---|---|---|
| `GET` | `/iam/v1/roles` | List the predefined roles | any authenticated caller |
| `GET` | `/iam/v1/roles/{role}` | Get a predefined role | any authenticated caller |

**Workforce pools and providers**

A workforce pool groups the people of an OpenID Connect identity provider, its provider, under
the one organization of the installation. Pools and providers are authorized by the
organization policy only, are stored at once (every operation is done when
returned), and those the installation declares are read-only.

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/iam/v1/locations/global/workforcePools` | Create a workforce pool in the organization of the installation; returns a done operation | iam.workforcePools.create |
| `GET` | `/iam/v1/locations/global/workforcePools` | List the workforce pools of the organization | iam.workforcePools.list |
| `GET` | `/iam/v1/locations/global/workforcePools/{pool}` | Get a workforce pool | iam.workforcePools.get |
| `PATCH` | `/iam/v1/locations/global/workforcePools/{pool}` | Change the fields of a workforce pool named by updateMask; returns a done operation | iam.workforcePools.update |
| `DELETE` | `/iam/v1/locations/global/workforcePools/{pool}` | Delete a workforce pool and its providers at once; returns a done operation | iam.workforcePools.delete |
| `GET` | `/iam/v1/locations/global/workforcePools/{pool}/operations/{operation}` | Get the operation of a change of a workforce pool, done as long as the pool exists | iam.workforcePools.get |
| `POST` | `/iam/v1/locations/global/workforcePools/{pool}/providers` | Add an OpenID Connect provider to a workforce pool; returns a done operation | iam.workforcePoolProviders.create |
| `GET` | `/iam/v1/locations/global/workforcePools/{pool}/providers` | List the providers of a workforce pool | iam.workforcePoolProviders.list |
| `GET` | `/iam/v1/locations/global/workforcePools/{pool}/providers/{provider}` | Get a provider of a workforce pool | iam.workforcePoolProviders.get |
| `PATCH` | `/iam/v1/locations/global/workforcePools/{pool}/providers/{provider}` | Change the fields of a provider named by updateMask; returns a done operation | iam.workforcePoolProviders.update |
| `DELETE` | `/iam/v1/locations/global/workforcePools/{pool}/providers/{provider}` | Delete a provider of a workforce pool; returns a done operation | iam.workforcePoolProviders.delete |
| `GET` | `/iam/v1/locations/global/workforcePools/{pool}/providers/{provider}/operations/{operation}` | Get the operation of a change of a provider, done as long as the provider exists | iam.workforcePoolProviders.get |

The policy of a project is read and written through Resource Manager (`:getIamPolicy`,
`:setIamPolicy`, `:testIamPermissions` above), as at Google.

### 1.3 Authentication

Not a Google service path, but what every other call depends on. Details:
[docs/authentication.md](docs/authentication.md).

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/token` | OAuth 2.0 token endpoint, JWT-bearer grant: exchanges an assertion signed with a service account key for an access token valid one hour | an assertion signed by a valid key |

A client holding a key file signs an assertion, posts it to `/token` and gets a token signed by
the platform. Google's libraries do this by themselves once the key file's `token_uri` names the
platform. The gateway also accepts a self-signed service account JWT as bearer, which the same
libraries switch to in some configurations.

A person federated through a workforce pool exchanges an ID token of the pool's provider for an
access token at the Security Token Service, below the prefix `/sts/`. Its two endpoints take no
bearer credential, answer in the OAuth 2.0 format, and cannot be called from a batch. `gcloud`
calls them by itself from a workforce credential configuration (`gcloud auth login
--cred-file`); browser sign-in (`--login-config`) is not implemented. Details:
[docs/services/sts.md](docs/services/sts.md).

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/sts/v1/token` | Exchange an ID token of a workforce pool provider for an access token valid for the session duration of the pool | an ID token signed by an enabled provider of an enabled workforce pool |
| `POST` | `/sts/v1/introspect` | Say whether a federated access token is active, and to whom it was issued | nothing |

### 1.4 Compute Engine: regions and zones

Regions and zones are names from the installation's configuration, identical in every project.
Every zone is the same cluster. They exist because Compute resources are addressed by region or
zone, and clients list them. The project itself is served for the same reason: `gcloud` reads
it before it creates an instance. The platform keeps nothing there, and answers its name and
its links.

| Method | Path | What it does | Requires |
|---|---|---|---|
| `GET` | `/compute/v1/projects/{project}` | Get what Compute keeps about a project, which clients read before creating an instance | compute.projects.get |
| `GET` | `/compute/v1/projects/{project}/regions` | List the regions of the installation | compute.regions.list |
| `GET` | `/compute/v1/projects/{project}/regions/{region}` | Get a region | compute.regions.get |
| `GET` | `/compute/v1/projects/{project}/zones` | List the zones of the installation | compute.zones.list |
| `GET` | `/compute/v1/projects/{project}/zones/{zone}` | Get a zone | compute.zones.get |

### 1.5 Compute Engine: VPC networks and subnetworks

A network is an isolated virtual network; a subnetwork is a range of it in a region. They need
the network backend: without it these methods answer `501 UNIMPLEMENTED`. A network becomes a
Kube-OVN `Vpc`; a subnetwork becomes a Kube-OVN `Subnet` in that VPC and a
`NetworkAttachmentDefinition` in the project namespace, through which a pod (later, an instance)
gets an interface on it. A new project has no network. An auto mode network gets one subnetwork
per region by itself. Details and differences:
[docs/services/compute-networking.md](docs/services/compute-networking.md).

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/compute/v1/projects/{project}/global/networks` | Create a VPC network; returns an operation | compute.networks.create |
| `GET` | `/compute/v1/projects/{project}/global/networks` | List the networks of a project | compute.networks.list |
| `GET` | `/compute/v1/projects/{project}/global/networks/{network}` | Get a network | compute.networks.get |
| `DELETE` | `/compute/v1/projects/{project}/global/networks/{network}` | Delete a network nothing depends on; returns an operation | compute.networks.delete |
| `POST` | `/compute/v1/projects/{project}/global/networks/{network}/removePeering` | Remove the peering of the network's Service Networking connection, and the connection; returns an operation | compute.networks.removePeering |
| `POST` | `/compute/v1/projects/{project}/global/networks/{network}/addPeering` | Answered UNIMPLEMENTED: peering between networks is not supported | compute.networks.addPeering |
| `PATCH` | `/compute/v1/projects/{project}/global/networks/{network}/updatePeering` | Answered UNIMPLEMENTED: custom route exchange is not supported | compute.networks.updatePeering |

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/compute/v1/projects/{project}/regions/{region}/subnetworks` | Create a subnetwork; returns an operation | compute.subnetworks.create |
| `GET` | `/compute/v1/projects/{project}/regions/{region}/subnetworks` | List the subnetworks of a region | compute.subnetworks.list |
| `GET` | `/compute/v1/projects/{project}/regions/{region}/subnetworks/{subnetwork}` | Get a subnetwork | compute.subnetworks.get |
| `DELETE` | `/compute/v1/projects/{project}/regions/{region}/subnetworks/{subnetwork}` | Delete a subnetwork nothing is attached to; returns an operation | compute.subnetworks.delete |
| `GET` | `/compute/v1/projects/{project}/aggregated/subnetworks` | List the subnetworks of a project per region | compute.subnetworks.list |

### 1.6 Compute Engine: firewall rules

A rule belongs to one network and decides which connections its workloads accept and open:
direction, priority, allow or deny, protocols and ports, source or destination ranges, source
and target tags. A network refuses every incoming connection and allows every outgoing one
unless a rule decides otherwise. The rules of a network are compiled into Kube-OVN
`SecurityGroup`s: one that every port of the network joins, and one per tag.

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/compute/v1/projects/{project}/global/firewalls` | Create a firewall rule; returns an operation | compute.firewalls.create, compute.networks.updatePolicy |
| `GET` | `/compute/v1/projects/{project}/global/firewalls` | List the firewall rules of a project | compute.firewalls.list |
| `GET` | `/compute/v1/projects/{project}/global/firewalls/{firewall}` | Get a firewall rule | compute.firewalls.get |
| `PATCH` | `/compute/v1/projects/{project}/global/firewalls/{firewall}` | Change the stated fields of a firewall rule; returns an operation | compute.firewalls.update, compute.networks.updatePolicy |
| `PUT` | `/compute/v1/projects/{project}/global/firewalls/{firewall}` | Replace a firewall rule; returns an operation | compute.firewalls.update, compute.networks.updatePolicy |
| `DELETE` | `/compute/v1/projects/{project}/global/firewalls/{firewall}` | Delete a firewall rule; returns an operation | compute.firewalls.delete, compute.networks.updatePolicy |

Creating, changing or deleting a rule requires both permissions listed: a rule is part of the
policy of its network.

### 1.7 Compute Engine: Cloud Router, Cloud NAT and external addresses

A router holds the NAT configuration of a network. A NAT gives the subnetworks it covers
outbound access through an address the platform allocates from the cluster's external network.
It becomes an `IptablesEIP` and one `IptablesSnatRule` per covered range on the external gateway
of its network. A network has at most one NAT.

The external gateway belongs to the network: one Kube-OVN `VpcNatGateway` pod per network that
needs one (a NAT, or an instance with an external address), in a ready subnetwork of the
network, with the default route of the VPC. When some subnetworks are neither under a NAT nor
hold an instance with an external address, VPC policy routes drop their traffic to the outside.

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/compute/v1/projects/{project}/regions/{region}/routers` | Create a router, with or without Cloud NAT; returns an operation | compute.routers.create |
| `GET` | `/compute/v1/projects/{project}/regions/{region}/routers` | List the routers of a region | compute.routers.list |
| `GET` | `/compute/v1/projects/{project}/regions/{region}/routers/{router}` | Get a router | compute.routers.get |
| `PATCH` | `/compute/v1/projects/{project}/regions/{region}/routers/{router}` | Change the stated fields of a router, such as its NAT; returns an operation | compute.routers.update |
| `PUT` | `/compute/v1/projects/{project}/regions/{region}/routers/{router}` | Replace a router; returns an operation | compute.routers.update |
| `DELETE` | `/compute/v1/projects/{project}/regions/{region}/routers/{router}` | Delete a router and its NAT; returns an operation | compute.routers.delete |
| `GET` | `/compute/v1/projects/{project}/regions/{region}/routers/{router}/getRouterStatus` | Get the status of a router, with the address of its NAT | compute.routers.get |

External addresses are regional and `EXTERNAL` only. A static address is reserved with
`addresses.insert` and held as a Kube-OVN `Vip` on the external network while no instance uses
it; an instance using it moves it to an `IptablesEIP` on the gateway of its network. An
access configuration without `natIP` takes an ephemeral address, kept while the instance runs and
released when it stops. Either way, an `IptablesFIPRule` maps the address to the instance.
A global address is an internal range of a network with purpose `VPC_PEERING`, reserved for
private services access (section 1.13): it holds no address of its own. Regional internal
addresses, external global addresses, Private Service Connect addresses, the promotion of an
ephemeral address and changing an access configuration in place are answered `UNIMPLEMENTED`.

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/compute/v1/projects/{project}/regions/{region}/addresses` | Reserve a static external address; returns an operation | compute.addresses.create |
| `GET` | `/compute/v1/projects/{project}/regions/{region}/addresses` | List the addresses of a region | compute.addresses.list |
| `GET` | `/compute/v1/projects/{project}/regions/{region}/addresses/{address}` | Get an address, with the instance using it | compute.addresses.get |
| `DELETE` | `/compute/v1/projects/{project}/regions/{region}/addresses/{address}` | Release a static address no instance uses; returns an operation | compute.addresses.delete |
| `POST` | `/compute/v1/projects/{project}/regions/{region}/addresses/{address}/setLabels` | Replace the labels of an address; returns an operation | compute.addresses.setLabels |
| `GET` | `/compute/v1/projects/{project}/aggregated/addresses` | List the addresses of a project per region | compute.addresses.list |
| `POST` | `/compute/v1/projects/{project}/global/addresses` | Reserve an internal range of a network for VPC peering; returns an operation | compute.globalAddresses.create |
| `GET` | `/compute/v1/projects/{project}/global/addresses` | List the global addresses of a project | compute.globalAddresses.list |
| `GET` | `/compute/v1/projects/{project}/global/addresses/{address}` | Get a global address | compute.globalAddresses.get |
| `DELETE` | `/compute/v1/projects/{project}/global/addresses/{address}` | Release a global address no connection names; returns an operation | compute.globalAddresses.delete |
| `POST` | `/compute/v1/projects/{project}/global/addresses/{address}/setLabels` | Replace the labels of a global address; returns an operation | compute.globalAddresses.setLabels |

### 1.8 Compute Engine: images

Images are the public operating system images of the installation, read-only. Each one belongs
to an image project such as `debian-cloud`, which is not a project anyone holds: any
authenticated caller reads its images, nobody can create a project of that name, and it serves
nothing else. The catalogue is part of the installation's configuration; the controller
downloads each image once and keeps it only when it matches its checksum. An image is `PENDING`
until then, `READY` after, `FAILED` when the download or the check keeps failing. A family
resolves to its newest `READY` member, in the order of the catalogue, so adding a build does not
break the family while it is downloaded. Creating, changing or deleting an image is answered
`UNIMPLEMENTED`.

| Method | Path | What it does | Requires |
|---|---|---|---|
| `GET` | `/compute/v1/projects/{project}/global/images` | List the images of an image project | authentication only in an image project; `compute.images.get` or `compute.images.list` in another project |
| `GET` | `/compute/v1/projects/{project}/global/images/{image}` | Get an image | authentication only in an image project; `compute.images.get` or `compute.images.list` in another project |
| `GET` | `/compute/v1/projects/{project}/global/images/family/{family}` | Get the newest image of an image family | authentication only in an image project; `compute.images.get` or `compute.images.list` in another project |

### 1.9 Compute Engine: machine types and disk types

Both are catalogues from the installation's configuration, identical in every zone and project.
A machine type is a number of vCPUs and an amount of memory. A disk type is a name the
installation maps to a StorageClass of the cluster, and says whether disks of that type can
grow.

| Method | Path | What it does | Requires |
|---|---|---|---|
| `GET` | `/compute/v1/projects/{project}/zones/{zone}/machineTypes` | List the machine types of a zone | compute.machineTypes.list |
| `GET` | `/compute/v1/projects/{project}/zones/{zone}/machineTypes/{machineType}` | Get a machine type | compute.machineTypes.get |
| `GET` | `/compute/v1/projects/{project}/aggregated/machineTypes` | List the machine types per zone | compute.machineTypes.list |
| `GET` | `/compute/v1/projects/{project}/zones/{zone}/diskTypes` | List the disk types of a zone | compute.diskTypes.list |
| `GET` | `/compute/v1/projects/{project}/zones/{zone}/diskTypes/{diskType}` | Get a disk type | compute.diskTypes.get |
| `GET` | `/compute/v1/projects/{project}/aggregated/diskTypes` | List the disk types per zone | compute.diskTypes.list |

### 1.10 Compute Engine: disks

A disk is zonal, blank or created from a public image, named as an image or as a family. It can
grow, never shrink, and only when its type is declared expandable; its labels are replaced with
`setLabels`, which needs the fingerprint of the labels last read. A project has a quota of
disks and of total disk size, and one disk has a maximum size. A disk in use cannot be deleted.
Creating a disk from another disk or from a snapshot, regional disks and customer-supplied keys
are answered `UNIMPLEMENTED`.

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/disks` | Create a disk, blank or from an image; returns an operation | compute.disks.create |
| `GET` | `/compute/v1/projects/{project}/zones/{zone}/disks` | List the disks of a zone | compute.disks.list |
| `GET` | `/compute/v1/projects/{project}/zones/{zone}/disks/{disk}` | Get a disk | compute.disks.get |
| `DELETE` | `/compute/v1/projects/{project}/zones/{zone}/disks/{disk}` | Delete a disk nothing uses; returns an operation | compute.disks.delete |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/disks/{disk}/resize` | Grow a disk; returns an operation | compute.disks.resize |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/disks/{disk}/setLabels` | Replace the labels of a disk; returns an operation | compute.disks.setLabels |
| `GET` | `/compute/v1/projects/{project}/aggregated/disks` | List the disks of a project per zone | compute.disks.list |

### 1.11 Compute Engine: instances

An instance is zonal: a machine type, a boot disk created with it from an image or an existing
one, other existing disks, and one interface on a subnetwork of its region, with an internal
address it keeps for life. It is started, stopped and reset; its metadata, labels and network
tags are replaced with the fingerprint last read; disks are attached and detached while it
runs. Its network tags bind the firewall rules that name them. Three metadata keys, `ssh-keys`,
`startup-script` and `user-data`, are handed to the guest by cloud-init at boot. An access
configuration gives it an external address, ephemeral or static (section 1.7), mapped to its
internal address on the gateway of its network; an installation without an external network
stores it and gives no address. A project has a quota of instances
and of vCPUs. Instances need both backends: with one only, these methods answer
`UNIMPLEMENTED` and name the missing one.

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/instances` | Create an instance, with a new boot disk or an existing one; returns an operation | `compute.instances.create`, `compute.subnetworks.use`, `compute.disks.create` for a new boot disk and `compute.disks.use` for an existing disk |
| `GET` | `/compute/v1/projects/{project}/zones/{zone}/instances` | List the instances of a zone | compute.instances.list |
| `GET` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}` | Get an instance | compute.instances.get |
| `DELETE` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}` | Delete an instance and the disks attached with autoDelete; returns an operation | compute.instances.delete |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}/start` | Start a stopped instance; returns an operation | compute.instances.start |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}/stop` | Stop a running instance; returns an operation | compute.instances.stop |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}/reset` | Power a running instance off and on again; returns an operation | compute.instances.reset |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}/setMetadata` | Replace the metadata of an instance, read by its guest at the next boot; returns an operation | compute.instances.setMetadata |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}/setLabels` | Replace the labels of an instance; returns an operation | compute.instances.setLabels |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}/setTags` | Replace the network tags of an instance; returns an operation | compute.instances.setTags |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}/attachDisk` | Attach a disk to an instance, running or not; returns an operation | compute.instances.attachDisk, compute.disks.use |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}/addAccessConfig` | Give an instance an external address, ephemeral or static; returns an operation | `compute.instances.addAccessConfig`, `compute.subnetworks.useExternalIp` and `compute.addresses.use` for a static address |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}/deleteAccessConfig` | Take the external address of an instance away; returns an operation | compute.instances.deleteAccessConfig |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}/detachDisk` | Detach a disk from an instance by its device name; returns an operation | compute.instances.detachDisk |
| `GET` | `/compute/v1/projects/{project}/zones/{zone}/instances/{instance}/serialPort` | Read what an instance wrote to its first serial port | compute.instances.getSerialPortOutput |
| `GET` | `/compute/v1/projects/{project}/aggregated/instances` | List the instances of a project per zone | compute.instances.list |

### 1.12 Compute Engine: operations

Every Compute method that changes something returns an operation, global, regional or zonal
like its target. The client polls it, or waits on it, until its status is `DONE`.

| Method | Path | What it does | Requires |
|---|---|---|---|
| `GET` | `/compute/v1/projects/{project}/global/operations/{operation}` | Poll a global operation | read access to the resource the operation targets |
| `POST` | `/compute/v1/projects/{project}/global/operations/{operation}/wait` | Wait for a global operation, for a bounded time | read access to the resource the operation targets |
| `GET` | `/compute/v1/projects/{project}/regions/{region}/operations/{operation}` | Poll a regional operation | read access to the resource the operation targets |
| `POST` | `/compute/v1/projects/{project}/regions/{region}/operations/{operation}/wait` | Wait for a regional operation, for a bounded time | read access to the resource the operation targets |
| `GET` | `/compute/v1/projects/{project}/zones/{zone}/operations/{operation}` | Poll a zonal operation | read access to the resource the operation targets |
| `POST` | `/compute/v1/projects/{project}/zones/{zone}/operations/{operation}/wait` | Wait for a zonal operation, for a bounded time | read access to the resource the operation targets |

### 1.13 Service Networking: private services access

Private services access gives managed services, such as Cloud SQL instances with a private IP,
addresses inside ranges the consumer reserved in its network. A connection peers the network
with a producer network the platform owns: a Kube-OVN `Vpc` per connection, peered with the
network's `Vpc` through a `/30` of `networkBackend.peeringEndpointRange`, with static routes both
ways. Managed services take blocks of the reserved ranges as producer subnetworks. The network
lists the peering `servicenetworking-googleapis-com`; `removePeering` on it deletes the
connection. Networks are named `projects/{project number}/global/networks/{network}`. Refusals
that Google reports as the outcome of an operation, such as changing the ranges with
`connections.create`, end the operation with an error. Details and differences:
[docs/services/service-networking.md](docs/services/service-networking.md).

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/servicenetworking/v1/services/{service}/connections` | Connect a network to the service producer with reserved ranges; returns an operation | servicenetworking.services.addPeering, compute.globalAddresses.use |
| `GET` | `/servicenetworking/v1/services/{service}/connections` | List the connections of the network named by the network query parameter: none or one | servicenetworking.services.get |
| `PATCH` | `/servicenetworking/v1/services/{service}/connections/{connection}` | Replace the reserved ranges of the connection of the network in the body, whatever the connection name; removing a range needs force; returns an operation | servicenetworking.services.addPeering, compute.globalAddresses.use |
| `POST` | `/servicenetworking/v1/services/{service}/connections/{connection}` | deleteConnection: delete the connection of the consumer network in the body, refused while producer services use it; the :deleteConnection suffix is accepted too; returns an operation | servicenetworking.services.deleteConnection |
| `GET` | `/servicenetworking/v1/operations/{operation}` | Get an operation of a connection | servicenetworking.services.get |

The only service is `servicenetworking.googleapis.com`.

### 1.14 Cloud SQL

Cloud SQL runs PostgreSQL instances, each a CloudNativePG cluster in the project's namespace,
with its databases and users as custom resources of their own. The gateway computes nothing
about the cluster: an instance insert only writes the `SQLInstance`, and the SQL controller
turns it into a cluster, the databases and users it holds, and the status the API reports.
Everything is a long-running operation named by the change it tracks; the platform keeps no
operation records. The API is the Cloud SQL Admin API v1beta4, so int64 fields such as
`settingsVersion` and `dataDiskSizeGb` are strings. A patch merges the settings it sends onto
the current ones (RFC 7386), and every change of the settings is checked against
`settingsVersion`. Settings the platform has no state for (`maintenanceWindow`, `diskAutoresize`
and the like) are kept and returned as sent; features it cannot honour (private service
connect, customer-managed keys, read replicas, password policies, connection pooling) are
refused with 400, and the rest of the Admin API answers 501. Passwords are never returned:
only a SCRAM-SHA-256 verifier is stored. The installation configures the database versions,
the tiers, the flags callers may set and the instance quota; without `sqlBackend.enabled`
every method answers 501 naming the SQL backend.

An instance with a `privateNetwork` is reached on a private address of that network, through
private services access: the controller takes a `/28` block of a reserved range of the network
as a `ProducerSubnetwork` owned by the instance, and runs a front end, a one-pod Deployment
attached to the block, that forwards port 5432 on the block's address to the cluster's service
of the instance. A network without a Service Networking connection is refused with
`FAILED_PRECONDITION`. An instance with `ipv4Enabled` is also reached on a public address, taken
from the external network and reported with type `PRIMARY`: the same front end listens on it, and
accepts only the sources of `authorizedNetworks`. An instance is `RUNNABLE` only when its servers
are healthy and its front end is available.

Backups need the installation to name a backup store (`sql.backupStore`, an S3-compatible bucket)
and the Barman Cloud plugin of CloudNativePG; without one, turning backups on is refused with 400
and so are the backup, restore and clone methods. An instance with backups archives its
write-ahead log and takes a daily base backup at the hour of `backupConfiguration.startTime`,
keeping `retainedBackups` days of them. A backup run is named by its id, its creation time in
milliseconds; the on-demand ones are `SQLBackupRun` resources, the automated ones the CloudNativePG
`Backup` objects the schedule makes, listed where they are. A restore replaces the data of an
instance with a successful run of an instance of the project, in place: the addresses and the users
stay, the servers are made again, and the archive continues under a new server name. A clone is a
new instance made from the backups of another, as of its latest backup (taken first) or of a point
in time. Both are operations that end with the new data in service.
Details and differences: [docs/services/cloud-sql.md](docs/services/cloud-sql.md).

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/sql/v1beta4/projects/{project}/instances` | Create a PostgreSQL instance; returns an operation | cloudsql.instances.create |
| `GET` | `/sql/v1beta4/projects/{project}/instances` | List the instances of the project | cloudsql.instances.list |
| `GET` | `/sql/v1beta4/projects/{project}/instances/{instance}` | Get an instance | cloudsql.instances.get |
| `PATCH` | `/sql/v1beta4/projects/{project}/instances/{instance}` | Merge settings onto the current ones of an instance, checked against the settings version; returns an operation | cloudsql.instances.update |
| `PUT` | `/sql/v1beta4/projects/{project}/instances/{instance}` | Replace the settings of an instance, checked against the settings version; returns an operation | cloudsql.instances.update |
| `DELETE` | `/sql/v1beta4/projects/{project}/instances/{instance}` | Delete an instance, refused while deletion protection is on; returns an operation | cloudsql.instances.delete |
| `POST` | `/sql/v1beta4/projects/{project}/instances/{instance}/restart` | Restart the servers of an instance; returns an operation | cloudsql.instances.restart |
| `GET` | `/sql/v1beta4/projects/{project}/instances/{instance}/connectSettings` | Get what a client needs to connect to an instance: addresses and server certificate | cloudsql.instances.connect |
| `POST` | `/sql/v1beta4/projects/{project}/instances/{instance}/restoreBackup` | Replace the data of an instance with a backup run of an instance of the project; returns an operation | cloudsql.instances.restoreBackup |
| `POST` | `/sql/v1beta4/projects/{project}/instances/{instance}/clone` | Create an instance from the backups of another, as it was at a point in time; returns an operation | cloudsql.instances.clone |
| `POST` | `/sql/v1beta4/projects/{project}/instances/{instance}/backupRuns` | Take an on-demand backup of an instance; returns an operation | cloudsql.backupRuns.create |
| `GET` | `/sql/v1beta4/projects/{project}/instances/{instance}/backupRuns` | List the backup runs of an instance, the newest first | cloudsql.backupRuns.list |
| `GET` | `/sql/v1beta4/projects/{project}/instances/{instance}/backupRuns/{id}` | Get a backup run | cloudsql.backupRuns.get |
| `DELETE` | `/sql/v1beta4/projects/{project}/instances/{instance}/backupRuns/{id}` | Delete a backup run, which can then no longer be restored; returns an operation | cloudsql.backupRuns.delete |
| `POST` | `/sql/v1beta4/projects/{project}/instances/{instance}/databases` | Create a database in an instance; returns an operation | cloudsql.databases.create |
| `GET` | `/sql/v1beta4/projects/{project}/instances/{instance}/databases` | List the databases of an instance, the built-in ones included | cloudsql.databases.list |
| `GET` | `/sql/v1beta4/projects/{project}/instances/{instance}/databases/{database}` | Get a database | cloudsql.databases.get |
| `PATCH` | `/sql/v1beta4/projects/{project}/instances/{instance}/databases/{database}` | Patch a database; its charset and collation cannot change; returns an operation | cloudsql.databases.update |
| `PUT` | `/sql/v1beta4/projects/{project}/instances/{instance}/databases/{database}` | Update a database; its charset and collation cannot change; returns an operation | cloudsql.databases.update |
| `DELETE` | `/sql/v1beta4/projects/{project}/instances/{instance}/databases/{database}` | Delete a database; returns an operation | cloudsql.databases.delete |
| `POST` | `/sql/v1beta4/projects/{project}/instances/{instance}/users` | Create a user with an optional password; returns an operation | cloudsql.users.create |
| `GET` | `/sql/v1beta4/projects/{project}/instances/{instance}/users` | List the users of an instance, without passwords | cloudsql.users.list |
| `GET` | `/sql/v1beta4/projects/{project}/instances/{instance}/users/{name}` | Get a user, without its password | cloudsql.users.list |
| `PUT` | `/sql/v1beta4/projects/{project}/instances/{instance}/users` | Update the password of the user named by the name query parameter; returns an operation | cloudsql.users.update |
| `DELETE` | `/sql/v1beta4/projects/{project}/instances/{instance}/users` | Delete the user named by the name query parameter; returns an operation | cloudsql.users.delete |
| `GET` | `/sql/v1beta4/projects/{project}/operations` | List the operations of the instance named by the instance query parameter | cloudsql.instances.list |
| `GET` | `/sql/v1beta4/projects/{project}/operations/{operation}` | Get an operation | cloudsql.instances.get |
| `GET` | `/sql/v1beta4/projects/{project}/tiers` | List the machine tiers instances can take | cloudsql.instances.list |
| `GET` | `/sql/v1beta4/flags` | List the database flags callers may set, of one database version with databaseVersion | any authenticated caller |

Not served, and answering 501: replicas,
failover, switchover, import and export, SSL certificates, `:start` and `:stop` (stop an
instance with `activationPolicy` `NEVER`), and the other methods of the API.

### 1.15 Endpoints outside the services

| Method | Path | What it does | Requires |
|---|---|---|---|
| `POST` | `/batch` | Google's HTTP batch format: several API calls of any service in one `multipart/mixed` request, each answered in a part of the response | each call is authenticated and authorized on its own |
| `POST` | `/batch/{service}/{version}` | The same, limited to the calls of one service; `gcloud` uses `/batch/compute/v1` for commands naming several resources | each call is authenticated and authorized on its own |
| `GET` | `/openapi.json` | OpenAPI 3 document listing every method above | nothing |
| `GET` | `/swagger` | Page rendering that document with Swagger UI, loaded from a pinned CDN version | nothing |
| `GET` | `/swagger/init.js` | The script that starts Swagger UI on that page | nothing |
| `GET` | `/healthz` | Liveness of the gateway | nothing |
| `GET` | `/readyz` | Readiness: fails while the cluster API is unreachable | nothing |

A batch holds at most 100 calls and 4 MiB. Its calls run in order, one failing does not stop the
others, and all the `wait` calls of one batch share a single bound.

---

## 2. Design and architecture

### 2.1 The idea

The platform is a translation layer. On one side, the REST API of Google Cloud, exact enough
that `gcloud` and the Terraform Google provider work unmodified through endpoint overrides. On
the other, a Kubernetes cluster and the operators that already know how to run things on it.
Nothing is emulated: a network is a real isolated network, a project a real namespace.

```
 gcloud / terraform-provider-google          (endpoint overrides)
              |  REST: Google paths, JSON shapes, errors, operations
              v
 +----------------------------------------------------------------+
 | gateway (stateless, N replicas)                                |
 |   authenticate -> service handler -> use case (authorize) ->   |
 |   store                                                        |
 +----------------------------------------------------------------+
              |  custom resources of group cloudk8s.dev (the only datastore)
              v
 +----------------------------------------------------------------+
 | controller (one leader)                                        |
 |   Project           -> namespace, project number, IAM policy   |
 |   ComputeNetwork    -> Kube-OVN Vpc, SecurityGroups            |
 |   ComputeSubnetwork -> Kube-OVN Subnet, attachment             |
 |   ComputeFirewall   -> rules in the network's SecurityGroups   |
 |   ComputeRouter     -> NAT gateway, address, rules, routes     |
 +----------------------------------------------------------------+
```

One binary runs as four commands: `gateway`, `controller`, `bootstrap` (a job that creates
the platform administrator once, and keeps the declared workforce pools and administrators at
every upgrade) and `sql-proxy` (the front end of Cloud SQL addresses, started by the
controller; its init container runs `sql-proxy-routes`, which sets up the public address). One
image to build, scan and pin.

### 2.2 Custom resources are the datastore

There is no database. Every Google resource is a custom resource in the namespace of its
project (`Project` itself is cluster-scoped):

| Kind | Holds |
|---|---|
| `Project` | display name, labels, creator, parent (the organization when empty, or a folder); status: number, namespace, readiness |
| `Folder` | cluster-scoped, named by its 12-digit id: display name and parent (the organization or a folder) |
| `IAMServiceAccount`, `IAMServiceAccountKey` | an account and its unique id; the public half of a key |
| `IAMPolicy` | the bindings of a project, and the unique id each member was granted to (an account's, or a workforce pool's). In the platform namespace: `platform`, the organization policy, and `folder-<id>`, the policy of a folder, owned by it |
| `IAMWorkforcePool`, `IAMWorkforcePoolProvider` | cluster-scoped: a workforce pool of the organization, and an OpenID Connect provider owned by its pool; whether the installation declares them |
| `ComputeNetwork`, `ComputeSubnetwork`, `ComputeFirewall`, `ComputeRouter` | the desired state as the API received it; status: what the backend made of it, the external gateway of a network included |
| `ComputeAddress` | a static external address; status: the IP held, the instance using it |
| `ComputeDisk` | size, type, source image and labels of a disk; status: the claim that holds its content |
| `ComputeGlobalAddress` | a range of a network reserved for private services access; status: the block it holds |
| `ServiceNetworkingConnection` | named after its network: the service and the reserved ranges; status: the peering link and the producer network |
| `ProducerSubnetwork` | a block a managed service takes from the ranges of a connection, owned by that service's resource; status: the block, its gateway and attachment |

Images, machine types and disk types are not stored: they are the installation's
configuration, served from memory.

This buys three things. The gateway is stateless, so it scales by adding replicas. Concurrency
control is the API server's: an `etag` is a resource version, and a conflicting write is
refused. And deleting a project is deleting a namespace. The price is that every call costs a
few reads of the API server, acceptable at the scale the platform targets; the gateway reads
straight from the API server rather than from a cache, because clients read a resource right
after creating it.

### 2.3 Layers

The code follows Clean Architecture, and the linter (`depguard`) refuses a dependency that
points outward:

```
 internal/domain/          the model and its rules: standard library only
 internal/application/     use cases, and the ports (interfaces) they need
 internal/infrastructure/  adapters: HTTP, Kubernetes stores and reconcilers, tokens
 internal/wiring/          the composition root: the one place that knows every concrete type
```

A rule that is true whatever the transport or the datastore lives in the domain: what a valid
subnetwork range is, how firewall rules become security group rules, when an operation is done,
which permissions a role holds. What a caller may do and in which order things are checked lives
in the use cases. The shape of Google's JSON lives in the HTTP adapter, and the shape of
Kube-OVN's objects in the reconcilers.

### 2.4 The path of a request

1. **Router** (`httpapi.Router`): health, token, batch and description paths are handled first,
   then the public endpoints that take no credential (the token exchange and introspection of
   `/sts/v1/`), looked up by exact path. Anything else must be `/<service>/...`: the bearer
   token is authenticated, as a service account or as a federated person, the caller is put in
   the request context, the prefix is stripped, and the request goes to that service's handler.
2. **Handler** (`computev1`, `iamv1`, `crmv1`, `crmfolders`): matches the path, decodes the Google JSON body,
   refuses by name what the platform does not implement, and calls one use case.
3. **Use case**: checks the caller's permission before it reads or writes anything, validates,
   then goes through a store port. Authorization is here and not in a middleware so that no method can be
   added without stating its permission.
4. **Store**: turns the domain value into a custom resource and back.
5. The handler renders the result, or the error, in Google's format. A mutation returns an
   operation.

Then, asynchronously, the **controller** sees the custom resource and makes the cluster match
it, recording the outcome in the resource's status, which is what the operation reports.

### 2.5 Authentication and authorization

A token is a JWT signed by the platform (EdDSA). A service account's names the account and the
key it was obtained with. A person's names their principal, their pool and the unique id of that
pool, the provider, and the groups and attributes mapped at the exchange; it lasts the pool's
session duration. The signing key is a Secret every gateway replica reads, which is what makes a
token issued by one replica valid on another. On every call the gateway checks again that the
key still exists, that the account is enabled and that its project is not being deleted, or,
for a person, that the pool still exists with that unique id and is enabled and that the
provider still exists with its own unique id, in that very pool, and is enabled: deleting a key,
or disabling or recreating a provider, revokes its tokens at once, with no token store. Both kinds become one `auth.Principal`; nothing after authentication tells them
apart but the members they answer to.

The exchange verifies the ID token behind a port (`sts.IDTokenVerifier`), implemented with
go-oidc in `oidcverify`: inline keys, or the keys the issuer publishes, fetched only from issuers
the installation allows, over HTTPS, on the issuer's host. The keys are cached and read without
waiting for any fetch. They are fetched again for a token naming a key id the cache does not
hold, one fetch at a time and at most once every few seconds per issuer, counted from the end of
the last fetch, and a token that would need a fetch meanwhile is answered as an issuer out of
reach (retryable), not as refused, unless a fetch stored new keys since the request read them,
which it then uses. Discovery and keys have a lifetime of an hour: the first exchange after it
refetches them in the background, under the same bound, while the keys held keep serving; a bad
signature under a key id the cache holds does the same once the keys are a minute old. A fetched
key set replaces the cached one, so a withdrawn key stops verifying; a key set at a new address
starts from the keys held. Keys have a maximum age of a day since their last successful fetch,
carried keys included: past it they verify nothing, and every token waits for a fetch, under the
same bound, and is answered as an issuer out of reach when that fetch cannot run or fails. Discovery and fetches run detached from the request that started
them, bounded by the client's timeout; a panic in one fails that fetch only. These are the
gateway's only outbound calls.

Authorization: the use case asks whether the caller holds a permission on a node of the
resource hierarchy: the organization, a folder or a project. The answer comes from the policies
along the node's ancestry, the organization policy first, then the policy of every folder from
the top down, then the node's own: the roles bound to the members the caller answers to (a service account's own member; a person's subject member and
one member per group, per attribute and for the whole pool), and whether one of them holds the
permission. A binding benefits the account or the pool it was granted to, identified by its
unique id, not by its name: an account or a pool deleted and created again under the same name
inherits nothing. The ancestry comes from a port (`iam.Hierarchy`), implemented by the resource
manager use cases from the parents of projects and folders; the walk is bounded at ten folders
and stops at a folder that no longer exists, so a broken parent leaves the node a child of the
organization. Moving a project or a folder therefore changes its inherited rights on the next
call. Workforce pools belong to the organization and are authorized by its policy alone.

Changes to the folder tree (creating, moving, deleting a folder, creating a project in a folder,
moving or editing one) check the tree before they write: the depth stays within ten levels, no folder
goes under itself or a descendant, sibling folders keep distinct names, and only an empty
folder is deleted. Two gateway replicas checking at once could each accept a move that, together,
makes a cycle, so every such change first takes a Lease named `hierarchy` in the platform
namespace and reads the tree again under it; a move also checks the caller's rights again
there, and a project edit reads the parent there, so it never undoes a move. The gateway holds
that Lease by name only. The Lease is taken over once its holder stops
holding it for its duration (a gateway that died), and a change that waits too long for it is
`ABORTED`.

The bootstrap keeps what the installation declares: the workforce pools and providers of the
chart values, read-only through the API with every provider of a declared pool, and the
administrator roles on the organization, granted to the administrator service account and the
declared list at every install and upgrade and taken back from the members it declared before and no longer does; it records that
list in the policy's `cloudk8s.dev/declared-administrators` annotation and leaves every other
binding, those made through the API included. A declared pool inherits nothing from the API: a pool created through the API under
its id is replaced, never adopted, and the bootstrap refuses a configuration file without the
federation section rather than read it as declaring nothing; the chart's values schema refuses
unknown keys under `organization` and `federation`. The reconciliation works on the pool it
created: providers are written into it by UID, administrators are pinned only to a declared
pool, and the API deletes pools and providers by the UID it read (a stale delete is ABORTED), so
a pool recreated under the declared id while the bootstrap runs makes the run fail rather than
receive anything.

### 2.6 Operations without a store

Google's asynchronous methods return an operation that the client polls. Operations are not
stored. An operation's name encodes what it tracks: the verb (create, update, delete), the kind,
project and name of the target, the unique id of that incarnation of the target and, for an
update, the generation it produced. Polling decodes the name, reads the target and derives the
state: a creation is done when the target is ready, a deletion when it is gone, an update when
the controller has acted on that generation or a later one. No retention, no garbage collection.

The model cannot report a deletion that fails, so deletions that could fail are refused before
they start: a network with subnetworks, a subnetwork with addresses in use, a disk in use.

### 2.7 The network backend

The cluster keeps its own CNI for its pod network. Kube-OVN runs next to it in non-primary mode
and gives additional interfaces through Multus. Three consequences shaped the design:

- **Kube-OVN's kinds are cluster-scoped**, so a namespaced resource cannot own them. Each
  backend object is named after the unique id of the resource it was made for, never after its
  name, and labelled with its project and owner. A resource created again under the same name
  gets objects of its own, and the platform never adopts an object it did not create.
- **Two controllers write the same objects.** Kube-OVN writes fields of its own into them, and
  the Go types of the platform mirror only the fields it uses. Objects are therefore changed by
  a merge patch of the fields that differ, never replaced.
- **Next to another CNI, Kube-OVN attaches nothing by itself.** A pod gets an interface on a
  subnetwork only through the attachment it names. That holds for the NAT gateway pod too: the
  network reconciler names the attachment of the gateway's subnetwork on the `VpcNatGateway`.
- **One gateway per network.** Cloud NAT and the external addresses of instances leave through
  the same `VpcNatGateway`, owned by the network, made while it has a NAT or an instance with an
  external address, in one of its ready subnetworks, and kept there while that subnetwork lasts.
  The network owns the default route of the VPC and, when some subnetworks are covered by
  neither, the policy routes that keep them in: traffic to the network itself passes, traffic
  from an instance holding an external address passes, the rest of what is uncovered is dropped.
  A floating IP rule translates before the shared SNAT rules, so an instance with an external
  address leaves from it, NAT or not.
- **Removing an external address can take the others with it.** Kube-OVN puts every
  `IptablesEIP` of a gateway on one interface of its pod, in one subnet, and the kernel removes
  the secondary addresses with the primary one. The network records on its gateway the addresses
  it carries; once one of them is gone, it marks the others not ready with a new `redo` token,
  which has Kube-OVN add them back, as it does after a gateway restart.
- **A static address moves.** While reserved it is a `Vip` on the external network, which holds
  the IP without a gateway; once an instance uses it, it becomes an `IptablesEIP` with that IP on
  the gateway of the instance's network, and back again when the instance lets it go.
- **Private services access peers two VPCs without sharing a writer.** A connection owns a
  producer `Vpc`, with its half of the peering and routes to the network's subnetworks; the
  network reconciler, the only writer of the network's `Vpc`, adds the other half and routes to
  the reserved ranges, and lists those ranges with the network itself in the policy routes of a
  partial NAT, so traffic to the producer keeps its source address. Each connection takes the
  lowest free `/30` of `networkBackend.peeringEndpointRange` (tenant end `.1`, producer end
  `.2`), skipping the one around the metadata address; it is ready once the network's `Vpc`
  routes each of its ranges to the producer, so a new range is reachable when the update's
  operation ends. Its finalizer waits for the producer blocks to go and for the network to drop its half
  before removing the producer `Vpc`. Ranges and blocks are picked one at a time by
  single-worker reconcilers that read the API server directly, so two picks never take the same
  block; a subnetwork that overlaps a range reserved before it fails, as a range that overlaps
  an earlier subnetwork does.
- **A security group does not say which version of its rules it applied.** A firewall rule is
  reported in force only when the group reports success with a result that differs from the one
  before the write and has stayed unchanged for a few seconds.

Firewall rules are compiled per network, not per rule: the backend ranks rules on 200 levels,
so the distinct priorities of a network are ranked together, each taking two levels so that a
deny rule wins over an allow rule of the same priority. Every port of the network joins a base
group; a port also joins the group of each tag its workload carries.

The backend is optional. An installation without it serves everything else and answers
`UNIMPLEMENTED` on networking.

### 2.8 The compute backend

Disks and images are volumes filled by CDI, the Containerized Data Importer. The platform
writes one kind of object, the `DataVolume`, and CDI does the rest: it downloads, converts,
verifies, copies and sizes.

- **Images are imported ahead of use, by the controller.** At start, and every minute after,
  the image importer compares the catalogue with the `DataVolume`s it keeps in the platform
  namespace: one per image, downloaded over HTTPS against the checksum of the catalogue. The
  name of a volume derives from the image and its checksum, so a new content is a new import and
  never overwrites the old one. An image that left the catalogue loses its volume; the disks
  created from it are copies and keep theirs.
- **A disk is a `DataVolume` in its project namespace**, named after the unique id of the disk:
  blank, or a copy of the claim of its image. That copy crosses namespaces, which CDI allows
  only to a requester entitled to use the volumes of the source namespace; the controller holds
  that right on the platform namespace and nowhere else.
- **CDI acts on a `DataVolume` as created.** Its source and its storage are never changed
  afterwards: a disk grows through the claim CDI made for it, and the disk is reported resized
  once the claim offers the new size. The API refuses beforehand a resize the storage class
  could not honour, because an operation that fails late is worse than a call refused at once.
- **CDI rarely gives up.** A download that fails its checksum is retried forever. A volume is
  therefore reported failed when CDI says so or when the pod filling it has failed three times,
  with the reason CDI gives.
- **Volumes are filled at creation**, even on a storage class that would wait for the first
  pod: `READY` means the content is there. On node-local storage this ties a disk to a node
  before any instance exists.

The gateway reads the state of an image from its volume, in the platform namespace only. The
backend is optional, like the network one: without it, images, machine types, disk types and
disks answer `UNIMPLEMENTED`, and the platform holds no right on CDI's kinds nor on claims.

### 2.9 Instances

An instance is a KubeVirt `VirtualMachine` in its project namespace, built from what the two
backends already publish: the claim of each of its disks, the attachment of its subnetwork, the
security groups of its network.

- **Every change is a change of the desired state.** `start` and `stop` flip a flag, `reset`
  increments a counter, attaching a disk adds it to a list. The gateway never calls KubeVirt:
  it writes the `ComputeInstance`, and the operation it returns is derived from that resource
  like any other. The instance is ready for a generation once the machine is in the power state
  asked for, with the disks listed, the counted reset done.
- **Data disks are always hot-pluggable**, whenever they were attached, so that attaching and
  detaching are the same edit of the machine whether it runs or not. KubeVirt plugs what the
  machine lists.
- **The address of an instance is the first one it got.** Kube-OVN chooses it, or takes the one
  the caller asked for; the reconciler reads it on the pod, records it, and pins it on the
  machine, so that every later start asks for the same.
- **Security groups are read from the pod.** The machine carries, for its pods, the group of
  the network and the group of each tag of the instance that a rule names. When the tags or the
  rules change, the reconciler rewrites the list on the machine, for its next start, and on the
  running pod, which Kube-OVN follows: no restart.
- **Two DHCP servers answer a guest, and are made to agree.** KubeVirt answers from inside the
  pod with what it finds on the pod interface, and the subnet of Kube-OVN answers too. The
  machine therefore asks Kube-OVN for routes through the gateway on that interface, and names
  the resolvers of the installation as its own.
- **The guest is configured by a boot hook.** `ssh-keys` and `startup-script` become a script
  cloud-init runs at every boot, kept in a Secret that KubeVirt turns into a disk when the
  machine starts. A cloud-config document would be applied once: a metadata change would never
  reach a guest that had booted before, and a key removed would keep opening it.
- **Disks record their user.** The reconciler writes the instance in the status of each disk it
  uses, and the first to claim a disk has it. On deletion the instance leaves its disks, deletes
  those it was to take with it, and is released only once they are gone.
- **The serial port is a pod log.** KubeVirt copies the serial console of a guest to the log of
  a container of its pod. The reconciler publishes the name of that pod on the instance, and
  the gateway reads the log of that one pod: it looks for none.

- **Quotas are checked twice.** Calls made at the same moment all pass the check of the API, so
  the reconciler gives no machine to an instance that takes its project past a quota, counting
  those that have one and those created before it. The same holds for external addresses in
  use: past that quota, the instance runs without one.
- **External addresses follow the power state.** An ephemeral address is an `IptablesEIP` owned
  by the instance, held while it runs and let go when it stops; a static address is claimed in
  the status of the `ComputeAddress`, the first instance to claim it has it. Either way an
  `IptablesFIPRule` maps it to the internal address, and the instance publishes `natIP` once
  that rule is ready.

Instances are served when both backends are enabled, and then KubeVirt is required like any
other kind of a backend. Only then does the platform hold rights on virtual machines and on
pods, and rights on Secrets outside its own namespace. Those on Secrets, the right to change a
pod and the gateway's right to read pod logs are held in project namespaces only: the
controller binds them as it creates each project, makes again a binding that is removed, and
an admission policy keeps it from binding anything else, anywhere else.

### 2.10 Sharing a cluster between projects

Projects share one controller, one API server and one external network. What one project can
take from the others is bounded: firewall rules have size limits checked before they are stored,
a project has quotas of networks, subnetworks, rules, routers, static addresses, external
addresses in use, ranges for private services access, disks and total disk size, a disk
has a maximum size, `wait` spaces its looks at the
API server and holds a bounded number of calls per caller, and a subnetwork range cannot overlap
the ranges the cluster uses itself. Limits the API checks before writing are checked again by
the reconcilers, because two calls made at the same moment can both pass the first check.

### 2.11 Delivery

One Helm chart installs the custom resource definitions, the gateway, the controller, their
access rights and the bootstrap job. The installation's configuration (regions, zones, reserved
ranges, quotas, machine types, disk types, images, DNS servers, the two backends, the
organization id, the allowed issuers, the declared workforce pools and administrators) is
rendered into a ConfigMap and validated at render time, so
that a mistake stops the install instead of crash-looping the pods. Workloads run as non-root
under the `restricted` Pod Security Standard and hold access rights only on the kinds they
manage; rights on Kube-OVN's kinds, and on CDI's, exist only when the backend that needs them
is enabled, and rights on KubeVirt's kinds, on pods and on the Secrets of project namespaces
only when both are, the last two confined to project namespaces. See
[docs/install.md](docs/install.md).

### 2.12 The SQL backend

A `SQLInstance` becomes a CloudNativePG `Cluster` in the project namespace, with the databases
and users it holds as `Database` objects and managed roles. CloudNativePG's kinds are namespaced
and the controller's rights on them are bound per project namespace, so it cannot watch them
cluster-wide: it reads them without a cache and looks at them again after a pause, and the
workloads of an instance are a Deployment and a network policy it owns. The databases belong to
the role `cloudsqlsuperuser`, which every user created through the API joins (each of them also
holds `CREATEDB` and `CREATEROLE` itself, since PostgreSQL does not pass those on through
membership); `postgres` is refused by `pg_hba.conf` from the network, and no role of the platform is
a superuser. CloudNativePG ignores a role the managed roles do not name, so the instance keeps the
names of the users deleted through the API in `status.deletedUsers` and declares each of them
absent: data recovered from an older backup would otherwise bring the role back with its old
password. A clone copies the users of its source as `SQLUser` objects of its own, and the names.

Private addresses reuse private services access. The front end is a pod of the platform's own
image (`cloud-in-k8s sql-proxy`, the same binary, run as non-root with no capability) with an
interface on the instance's producer block. It listens on the block's address only, so the
cluster-network interface exposes nothing, and forwards to the cluster's read-write service,
resolving it again for every connection. Each listener is bound to the interface of its network
(`--listen=<address>@<interface>`, `SO_BINDTODEVICE`), the private one to `priv0` and the public
one to `ext0`: the pod is a host of both networks, and would otherwise take a connection to the
private address from the external one. A listener may carry a list of source ranges, which is
checked before the target is dialed; a listener given an empty list refuses every source, so a
public address with no authorized network is closed, not open. Its health endpoint listens on the
pod's cluster address, and its readiness is that of the target.

Backups go through the Barman Cloud plugin. For each instance with backups the controller copies
the credentials of the store from the platform namespace into the project namespace, and makes an
`ObjectStore` (path `<bucket>/<project number>/<instance uid>/`, retention in days), a
`ScheduledBackup` (minute 0 of the start hour) and the plugin entry on the `Cluster`, which also
archives the log; the network policy of the servers gains a rule to the port of the store. The
plugin does not say which server name took a backup, so the controller stamps the name on each
`Backup` (`cloudk8s.dev/server-name`). A restore deletes the `Cluster` and waits for its volumes to
go, then creates it again with a `bootstrap.recovery` from the backup (`recoveryTarget.backupID`,
immediate) read from an external cluster that names the source's `ObjectStore` and server; the
`cloudk8s.dev/restore-sequence` annotation counts the restores, and the archive of the new data
goes under `<uid>-<n>` so that it never mixes with the old history. A clone does the same on a new
`Cluster`, from the source's store: with a `targetTime` when asked for a point in time (refused if
older than the recovery window the plugin reports), else from a backup of the source made first
for the clone (a `Backup` owned by the clone, hidden from the source's runs). A clone whose data
cannot be recovered is deleted by the controller and its operation ends with an error. The
controller deletes the runs (and their `Backup`s) the plugin's recovery window no longer covers,
and a restore refuses a run outside the window before it deletes the `Cluster`. A flag that only
a restart applies puts a digest of its value into the restart annotation of the `Cluster`, which
the servers carry once restarted: the operation waits for it, since `Cluster` shows no sign of a
pending restart.

Public addresses are reserved by the controller as a Kube-OVN `Vip` on the external subnet,
admitted against the project's quota of addresses in use (which the Compute instances count them in too), and kept while `ipv4Enabled` is true,
so that no other pod of the external subnet is handed the address when the front end is
recreated; the `Vip` is deleted once the front end has rolled out without the public side, or
with the instance. Kube-OVN gives an attachment an address only when the NAD has kube-ovn IPAM,
which the shared external NAD cannot have (Cloud NAT gateways take no address of their own on
it), so the front end joins the NAD as a plain `ext0` interface and an init container sets the
address up: `cloud-in-k8s sql-proxy-routes` (`internal/infrastructure/sqlroutes`, netlink) adds the
address, a routing table with the external gateway selected by the source address, and announces
the address with a gratuitous ARP, since a recreated pod has a new MAC for the same address. It
is the only container of the pod that runs as root, with `NET_ADMIN` and `NET_RAW` and nothing
else, which the `baseline` and `restricted` Pod Security Standards refuse: a cluster that enforces
a level on project namespaces must leave them `privileged` where public instances run. The pod holds the routes of the network's subnetworks, taken from their ranges: a change
of subnetworks changes the pod template, so the pod is replaced and takes the new routes.
Because it is the source of every connection, the server sees the front end's address, not the
client's.

---

## 3. Code

### 3.1 Map

```
cmd/cloud-in-k8s/                 main: the gateway, controller, bootstrap, sql-proxy and sql-proxy-routes commands
internal/domain/
  apierror/                     the canonical error model (status, HTTP code, reason)
  operation/                    operation names and how state is derived from a target
  iam/                          accounts, keys, policies, the role catalogue, identities and
                                their members, workforce pools and providers, attribute
                                mapping, what the installation declares
  resourcemanager/              projects, the organization, folders and the rules of the tree
  compute/                      names and references, topology and quotas, ranges,
                                firewall rules and their compilation, routers and NAT,
                                static addresses and access configurations,
                                the catalogue (images, machine and disk types), disks,
                                instances and what cloud-init reads in their guest
  sql/                          Cloud SQL: instances, settings, tiers, versions, users and
                                their password verifiers
internal/application/
  auth/                         token exchange and authentication of a bearer, of both kinds
  iam/                          IAM and workforce pool use cases, and the authorizer
  sts/                          the exchange of an ID token, and introspection
  resourcemanager/              project, organization and folder use cases; the hierarchy
                                the authorizer walks
  compute/                      Compute use cases
  sql/                          Cloud SQL use cases
  bootstrap/                    creation of the platform administrator, declared federation
  apptest/                      in-memory ports for tests
internal/infrastructure/
  httpapi/                      router, batch, API description, shared conventions
    iamv1/ crmv1/ crmfolders/ computev1/ stsv1/ sqlv1beta4/
                                one package per Google service (crmfolders: Resource Manager
                                folders, v2 and v3): handler and route catalogue
  kube/apis/v1alpha1/           the platform's custom resource types (CRDs are generated)
  kube/apis/kubeovn/, nad/, cdi/, kubevirt/, cnpg/
                                minimal mirrors of the third-party kinds
  kube/store/                   the ports, implemented on the Kubernetes API
  kube/controller/              the reconcilers and the manager
  kube/kubetest/                test API server, and simulators of the two backends and of KubeVirt
  sqlproxy/                     the front end of Cloud SQL addresses: a TCP forwarder
  sqlroutes/                    the init step of a front end with a public address: address, routes, ARP
  token/                        signing and verifying tokens, generating keys
  oidcverify/                   verifying ID tokens of identity providers (go-oidc)
  oidcverify/oidctest/          an identity provider for tests
internal/wiring/                assembles the gateway, the manager and the bootstrap
deploy/chart/cloud-in-k8s/        Helm chart
test/e2e/                       the suite run with the real gcloud and Terraform
test/e2e/issuer/                the suite's identity provider: signing key, key set, ID tokens
test/e2e/network/               packet-level checks with probe pods
test/e2e/storage/               content checks of images and disks with pods reading volumes
test/e2e/instances/             checks of a booted guest, from its serial console and a probe pod
test/e2e/sql/                   checks of a private Cloud SQL instance, with a client pod
test/crds/                      third-party CRDs, for tests only
```

### 3.2 Domain

The domain packages hold values and pure functions, and import nothing outside the standard
library.

- **`apierror`**: every failure is an `Error` with a canonical Google status
  (`INVALID_ARGUMENT`, `NOT_FOUND`...). The status gives the HTTP code. Adapters translate their
  own errors into it; a server-side cause is kept for the logs and never sent.
- **`operation`**: `Ref` is what an operation name encodes, `Snapshot` what is known of its
  target when it is polled, and `Derive(ref, snapshot)` the whole state machine in one function.
- **`iam`**: the permissions are constants and the roles a table. `owner`, `editor` and `viewer`
  are defined by a rule over all permissions (everything, everything but access management,
  everything that reads), so a new service adds its permissions in one place. `Identity` is a
  caller of either kind and `Members()` the policy members it answers to; `Allowed` matches
  them, pinned to the account or pool they were granted to. `WorkforcePool`,
  `WorkforcePoolProvider` and `MapClaims` hold the rules of pools, providers and attribute
  mapping, and `Federation` what an installation declares about them.
- **`compute`**:
  - `ParseReference` accepts the four forms in which clients name another resource (full URL,
    path from `projects/`, path relative to the project, bare name) and refuses another project.
    A collection is global, regional or zonal (`Collection.Scope`); a resource is stored under
    `<location>.<name>`, the location being its region or its zone.
  - `Topology` is the installation's configuration as a validated value: regions, zones,
    reserved ranges, quotas.
  - `ParseRange` and `Topology.CheckRange` are the rules of a subnetwork range.
  - `Firewall.Normalize` applies defaults and validates, size limits included.
    `PlanSecurity(rules)` compiles the rules of one network into a `SecurityPlan`: the rules of
    the base group and of each tag group, ranked. It is a pure function with table-driven tests,
    which is where the firewall semantics are pinned down.
  - `CheckNetworkRules`, `CheckSingleNAT`, `CheckQuota` are the limits, callable from the use
    cases and from the reconcilers alike.
  - `Catalog` is the other half of the configuration: machine types, disk types, images and
    the compute backend switch. `Catalog.Family` resolves a family, and
    `Catalog.ParseImageReference` reads the one reference that may leave its project, in the
    forms clients write it, `gcloud`'s `zones/-/imageFamilyViews/<family>` included.
  - `Catalog.PrepareDisk`, `Catalog.CheckResize` and `CheckDiskQuotas` are the rules of a disk;
    `LabelFingerprint` is what `setLabels` compares.

### 3.3 Application

A use case is a method on a `Service` struct whose fields are its ports. The Compute service
shows the pattern:

```go
type Service struct {
    Topology    domain.Topology
    Networks    Store[domain.Network]
    Subnetworks Store[domain.Subnetwork]
    Firewalls   Store[domain.Firewall]
    Routers     Store[domain.Router]
    Disks       Store[domain.Disk]
    Images      ImageStatus
    Authorizer  Authorizer
    NewID       func() (uint64, error)
}
```

`Store[T]` is one generic port (create, get, list, update, delete) for the five collections;
`ImageStatus` is a second, smaller port: whether the content of a catalogue image is in the
cluster.
Every method starts with `s.require(ctx, caller, projectID, permission)`. A mutation returns an
`operation.Ref`. An update takes a function that changes the resource; the use case reads what
it must compare against before calling the store, and the store applies the function and writes
with the resource version it read, so a concurrent change is refused instead of lost.

`GetOperation` is the one place that knows how a kind maps to a collection and to the permission
needed to read it: polling an operation needs read access to its target.

### 3.4 HTTP adapter

`httpapi.Router` is a plain `net/http` handler with no framework. Each service package has a
`Handler` whose `match` function turns method and path segments into an endpoint, a function
returning a value to render or an error. Shared conventions live in `httpapi`: `WriteJSON`,
`WriteError`, `DecodeJSON` (unknown fields are ignored, as Google does), `SplitPath` (which cuts
Google's custom verbs such as `:getIamPolicy`), pagination.

What is specific to the Compute API stays in `computev1`: the list envelope and `maxResults`,
`selfLink` construction, the `errors[].reason` of its error bodies, the rendering of operations,
and `wait`. Request bodies are decoded into a map of raw fields first (`fields`), which is what
lets `patch` change only the fields a body states and lets the handler refuse an unsupported
field by name.

Each service package also declares its **route catalogue** (`routes.go`): method, path template,
summary and permission of every method. The OpenAPI document, the tables of this file and two
tests are built from it. One test calls every listed method and fails if the gateway does not
serve it; the other, after the end-to-end suite, fails if `gcloud` or Terraform made a call that
is not listed.

**Batch** (`httpapi/batch.go`) parses the multipart body, and runs each part through the
router's own `service` function with a response recorder. A call in a batch therefore takes
exactly the path of a direct call, authentication included.

### 3.5 Kubernetes adapters

**Stores** (`kube/store`). `Compute[T, O]` implements `Store[T]` once for the six Compute kinds:
it is given how to write a domain value into its custom resource and read it back, and does the
rest (naming, namespaces, error translation, status). Names coming from request paths are
checked before they reach the API server. `Unavailable[T]` is the store of an installation
without the backend a collection needs: every call answers `UNIMPLEMENTED`. `Images` implements
`ImageStatus` by reading the volume of an image, and `Serial` implements `SerialConsole` by
reading the log of the pod an instance names in its status.

**Reconcilers** (`kube/controller`). All follow one shape:

```go
func (r *XReconciler) Reconcile(ctx, request) (ctrl.Result, error) {
    // 1. read the resource; if it is being deleted, finalize and return
    // 2. add the finalizer
    // 3. provision: create or patch backend objects, report what is still waited for
    // 4. settle: record ready / waiting / failed on the status, and when to look again
}
```

`backend.go` holds what they share: `backendName` (from the owner's unique id), `ensure` (create,
or merge-patch the fields that differ, and refuse an object made for something else),
`removeOwned`, and `settle`, which turns the outcome of provisioning into a status condition
and a requeue delay. A failure that says something about the resource (a conflict, a refusal by
the backend) is recorded on it and ends its operation with an error; any other error is simply
retried.

- `NetworkReconciler` creates the `Vpc`, compiles every firewall rule of the network into its
  security groups in one pass, decides when they are in force, reports that on each rule,
  creates the subnetworks of an auto mode network, and keeps the external gateway of the network
  and the routes of the VPC.
- `SubnetworkReconciler` creates the attachment and the `Subnet`, which serves DHCP.
- `RouterReconciler` creates the address and the SNAT rules of a NAT on the gateway of its
  network.
- `AddressReconciler` holds the IP of a static address, as a `Vip` while it is reserved and as
  an `IptablesEIP` on the gateway of its instance's network while it is in use.
- `DiskReconciler` creates the `DataVolume` of a disk, grows its claim, and waits for the claim
  to be gone before it lets a deleted disk go.
- `InstanceReconciler` records the instance on its disks, keeps the Secret of its guest
  configuration, creates the `VirtualMachine` and follows it and its pod: power state, address,
  plugged volumes, security groups. It also takes and lets go of its external address and the
  floating IP rule that maps it. It reads the Secret and the running instance of a machine
  from the cluster itself rather than from the cache: Secrets are not cached at all, and a
  reset must not be reported done from a read that predates it.
- `ImageImporter` is not a reconciler but a loop the manager runs once it leads: the catalogue
  is configuration, not a resource to watch.

Deletion is ordered by finalizers: a network waits for its subnetworks, routers and rules, and
removes its gateway before its VPC; each
of them removes its backend objects before letting go. Deleting a project deletes everything in
its namespace at once, and the finalizers sort out the order.

### 3.6 Wiring and commands

`internal/wiring` builds the gateway (`NewGateway`), which is where stores are chosen (real or
`Unavailable`), use cases assembled and handlers registered under their service names. The
controller manager is built in `kube/controller.NewManager`, which registers the reconcilers of
a backend only when it is enabled, the instance reconciler only when both are, and refuses to
start when what is enabled needs kinds the cluster lacks. `cmd/cloud-in-k8s/main.go` parses flags and the configuration
file and calls one of the two.

### 3.7 Adding a service

1. The model and its rules in `internal/domain/<service>`; its permissions in `domain/iam`.
2. Its use cases and ports in `internal/application/<service>`.
3. A handler package in `internal/infrastructure/httpapi/<service>v<n>`, with its route
   catalogue.
4. Its custom resource types in `kube/apis/v1alpha1` (`make generate` writes the CRDs), a store
   and, if something must be made in the cluster, a reconciler.
5. One entry in `wiring.Routes()` and in the router's services.
6. Its commands in `test/e2e/run.sh`, its rows in this file, its page under `docs/services`.

### 3.8 Tests

| Tier | What it proves | Where |
|---|---|---|
| Unit | the rules of the domain and of the use cases, on in-memory ports | next to the code |
| Integration | stores, reconcilers and the whole gateway against a real API server (`envtest`), with simulators playing Kube-OVN, CDI and KubeVirt | `kube/store`, `kube/controller`, `wiring` |
| Client compatibility | the real `gcloud` and Terraform against the gateway, people signing in with a workforce credential configuration of a test identity provider (`test/e2e/issuer`) included; fails on any call the gateway does not implement or does not describe | `make e2e-local`, and on `kind` in CI |
| Dataplane | what packets actually do: firewall rules, isolation, NAT, with probe pods on real Kube-OVN | `make e2e-network`, in CI |
| Storage | what volumes actually hold: an image imported and verified, a disk holding its content, a tampered image refused, with pods reading volumes on real CDI | `make e2e-storage`, in CI |
| Instances | what a guest actually sees: it boots, takes its address by DHCP, obeys the rules of its tags, reaches outside through Cloud NAT, gets and loses a disk while it runs, on real KubeVirt | `make e2e-instances`, in CI |
| Cloud SQL | what a tenant reaches: a private instance answers over verified TLS to its user from its subnetwork and to nobody else, `postgres` and server programs are refused, with a client pod on real CloudNativePG | `make e2e-sql`, in CI |

The simulators (`kubetest/simulator.go`, `kubetest/volumes.go`, `kubetest/machines.go`) report
backend objects as realised and rewrite them the way Kube-OVN, CDI and KubeVirt do; they move
no packet, copy no data and boot no guest. That is what the last three tiers are for. The
third-party kinds are mirrored with only the fields the platform uses, and the mirrors are
checked against the CRDs of each project, kept under `test/crds`: a field the real kind does
not define does not survive a round trip through the test API server.

```sh
make lint         # go vet and golangci-lint, layering rules included
make test         # unit and integration
make chart-lint   # chart rendering, schemas, refusal of invalid values
make e2e-local    # gcloud and Terraform, no cluster needed
```
