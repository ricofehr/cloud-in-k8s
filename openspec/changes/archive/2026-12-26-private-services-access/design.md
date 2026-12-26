# Design

## Context

- A network is a `ComputeNetwork` in the project namespace `gcp-<id>`, backed by a cluster-scoped
  Kube-OVN `Vpc` named `backendName(network)`. Subnetworks are Kube-OVN `Subnet`s in that VPC,
  each with a `NetworkAttachmentDefinition` that workloads attach to through Multus. The NAT
  gateway pod and the dataplane probe pods attach this way.
- `NetworkReconciler` is the only writer of the routes of a network's VPC (`patchRoutes` in
  `controller/gateway.go`). It writes the default route to the network's gateway and the NAT
  policy routes: `allow ip4.dst == <internal range>`, then `drop ip4.src == <uncovered
  subnetwork>`. The `kubeovn.Vpc` mirror has `staticRoutes` and `policyRoutes`, but no
  `vpcPeerings`.
- Kube-OVN VPC peering joins two custom VPCs. Each side lists
  `vpcPeerings: [{remoteVpc, localConnectIP: <a.b.c.d/30>}]` and static routes to the remote
  side's CIDRs, with the remote endpoint as next hop (`policy: policyDst`). The two VPCs' subnets
  must not overlap, and the endpoints must not overlap any subnet.
- Projects have numbers (`resourcemanager.Project.Number`). The Resource Manager store resolves
  a project by id, not yet by number.
- Subnetwork ranges are checked against the network's other subnetworks and the installation's
  reserved ranges in the API (`domain/compute`), then re-checked by the reconciler in creation
  order. Quotas follow the same pattern.
- Operations are not stored: their name encodes the resource they target (`operation.Ref`),
  and reading one reads that resource.

## Goals / Non-Goals

**Goals:**

- The same objects and calls as Google's PSA, so unmodified Terraform and `gcloud` work.
- A producer side that Cloud SQL (and later services) uses without knowing about Kube-OVN
  peering: it asks for a block and gets a NetworkAttachmentDefinition.
- One writer per Kube-OVN object.

**Non-Goals:**

- More than one peering per tenant VPC: this change only has the one service.
- Moving a range or a block once it is allocated.
- Exposing producer subnetworks through any API: they are internal, as in Google Cloud, where
  the caller never sees the producer's subnets.

## Decisions

### 1. One producer VPC per connection, peered with the network's VPC

Each `ServiceNetworkingConnection` gets its own cluster-scoped Kube-OVN `Vpc`, named
`backendName(connection)`, peered with the network's VPC. Producer blocks become `Subnet`s of
that VPC.

- *Rejected: producer subnets inside the tenant VPC.* This would be simpler (no peering, routes
  for free), but producer pods would follow the tenant's NAT default route and policy routes, and
  "remove the peering" would mean nothing. Google keeps the producer in its own VPC, and Cloud
  SQL's private IP behaves as a peered address (no transitive routing, consumer firewall rules
  apply to egress only). A separate VPC keeps that behaviour.
- *Rejected: one shared producer VPC for all connections.* The tenant networks' ranges may
  overlap, and one VPC cannot route to two overlapping ranges. Isolation would also rest on
  routes alone.

### 2. Who writes what

| Object | Writer |
|---|---|
| Producer `Vpc`: its peering entry, static routes to the network's subnetworks | connection reconciler |
| Tenant `Vpc`: peering entry, static routes to the connection's ranges, ranges added to the NAT's internal allow list | `NetworkReconciler`, which reads the network's connection |
| Producer `Subnet` + `NetworkAttachmentDefinition` | producer-subnetwork reconciler |

The tenant VPC keeps a single writer, as the external-addresses change set out. The connection
reconciler watches the network's subnetworks so its routes follow them. It routes only subnetwork
ranges, never `0.0.0.0/0`. That matches Google's default: subnet routes are exchanged, custom
routes are not, so the producer never uses the tenant's NAT.

### 3. Peering endpoints

Each connection takes a `/30` from `networkBackend.peeringEndpointRange` (default
`169.254.128.0/17`, 8192 links). The lowest free index is kept in `status.endpointIndex`, and the
connection reconciler picks it after listing the connections of every project. That reconciler
runs one worker, so picks never race. `169.254.0.0/16` is already forbidden for subnetworks and
global addresses, so an endpoint can never overlap one. The chart refuses a block outside
`169.254.0.0/16` or smaller than `/24`.

### 4. Kinds and their keys

- `ComputeGlobalAddress` (namespace `gcp-<id>`, name = address name): `network`,
  `prefixLength`, optional stated `address`, `labels`. Its status holds `address` once checked
  or picked. Like subnetworks, the API checks overlaps (subnetworks, the network's other ranges,
  reserved ranges, special-purpose ranges), and the reconciler re-checks them in creation order.
  When no address is stated, the reconciler picks the first free block of the requested size,
  scanning `10.0.0.0/8`, then `172.16.0.0/12`. The operation ends when the status holds an
  address, or with an error.
- `ServiceNetworkingConnection` (namespace `gcp-<id>`, name = network name: one connection per
  network, since there is one service): `service`, `reservedPeeringRanges`. Its status holds
  `endpointIndex`, `producerNetwork` and `ready`. It carries a finalizer, because its backend
  objects are cluster-scoped.
- `ProducerSubnetwork` (namespace `gcp-<id>`): `connection`, `region`, `prefixLength`, optional
  `range` (the name of a global address), and an owner reference to the service resource that
  asked for it (Cloud SQL's instance), so Kubernetes garbage collection releases it. Its status
  holds `cidr`, `gateway` and `attachment` (the NAD name, `<namespace>/<name>`). The NAD lives in
  the project namespace, where producer workloads run. Blocks are picked serially by its
  reconciler, inside the connection's ranges and away from the connection's other blocks.

The application layer exposes producer subnetworks through a port
(`servicenetworking.Producers`: `Take(ctx, connectionKey, request) (Block, error)`, `Release`),
so Cloud SQL depends on an interface, not on the kind.

### 5. Service Networking API shape

`/servicenetworking/v1/`:

- `POST services/{service}/connections`
- `GET services/{service}/connections?network=`
- `PATCH services/{service}/connections/{name}?updateMask=reservedPeeringRanges&force=`: any
  `{name}`, since Terraform sends `-`
- `POST services/{service}/connections/{name}` (Google's discovery path, which the client libraries and so Terraform use; the `:deleteConnection` suffix of the REST reference is accepted too), with body `{consumerNetwork}`
- `GET operations/{name}`

The network is parsed from `projects/<number>/global/networks/<name>`. A new
`resourcemanager` port method resolves a project by number. A project the caller cannot read is
answered as `PERMISSION_DENIED`, the same as one that does not exist, as Resource Manager
already does.

Creating a connection that already exists compares the ranges: the same ranges succeed, other
ranges end the operation with `FAILED_PRECONDITION`, "Cannot modify allocated ranges in
CreateConnection. Please use UpdateConnection." `update_on_creation_fail` expects exactly that
failure. Operations are stateless like the other services', named `operations/sn.<encoded
reference>`. A refusal that Google reports through the operation is encoded into the name of an
operation that is already done: `operations/sn.<reference>.<failure>`, where the failure is a
code and, for the ones about a range, the range name. Reading it renders the error without
reading the cluster.

`gcloud` has no endpoint override for Service Networking, so `gcloud services vpc-peerings`
always calls Google; the API is checked with Terraform and with REST calls, and the
documentation says so.

### 6. Compute side

- `globalAddresses` is a new collection in `computev1`, with global operations. A regional
  address insert with `purpose` keeps its `UNIMPLEMENTED` answer.
- `networks.get` fills `peerings` from the network's connection. The peering's `network` is a
  link to a synthetic producer network, `projects/sn-<12 UID chars>-tp/global/networks/
  servicenetworking`: no API serves it, like Google's tenant projects.
- `networks.removePeering` with name `servicenetworking-googleapis-com` deletes the connection,
  under the same precondition. `addPeering` and `updatePeering` answer `UNIMPLEMENTED`.
- `DeleteNetwork` gains two blockers: a connection and global addresses. `InsertSubnetwork`
  checks against the network's global addresses.

### 7. Deletion order

1. Deleting a connection is refused while a `ProducerSubnetwork` of it exists. On project
   deletion, the namespace goes and garbage collection takes the producer subnetworks first.
2. Once the connection is marked for deletion, `NetworkReconciler` drops the peering entry and
   the routes from the tenant VPC.
3. The connection's finalizer waits until the tenant VPC no longer names the producer VPC, then
   deletes the producer VPC and releases the endpoint index.

## Risks / Trade-offs

- [Kube-OVN 1.17.2 peering may misbehave when a VPC also has a NAT gateway and policy routes] →
  The dataplane job runs the peering on a network with a Cloud NAT that covers only some
  subnetworks. That exercises the default route, the allow and drop policies, and the peering
  routes together.
- [Kube-OVN docs say peering joins "two VPCs"] → This change creates at most one peering per
  tenant VPC. If later services need more, they share the same connection (as Google's producers
  do), not another peering.
- [Overlap races between two global address inserts, or a subnetwork and a range] → API check,
  then a reconciler re-check in creation order. The later one's operation fails, as subnetworks
  already do.
- [A producer subnetwork outlives its connection through a stuck owner] → Deleting a connection
  is refused while blocks exist, and the error names the producer subnetworks. Only project
  deletion forces them out.
- [Callers expect `google_project_service "servicenetworking.googleapis.com"`] → It is a
  documented difference: Service Usage is not served, so that resource must be dropped or pointed
  elsewhere. `docs/services/service-networking.md` shows the Terraform without it.

## Migration Plan

Purely additive: three new CRDs, new RBAC on `vpcs` (already granted) and none on new Kube-OVN
kinds. An upgrade needs no step. To roll back, first delete every connection and global address
(the old version would orphan producer VPCs, which have finalizers), then downgrade.
