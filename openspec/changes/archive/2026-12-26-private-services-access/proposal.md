# Proposal

## Why

Cloud SQL is the next service on the roadmap, and in Google Cloud its private IP comes from
**private services access** (PSA): the caller reserves a global internal range
(`google_compute_global_address`, `purpose = "VPC_PEERING"`), connects the network to the
service producer (`google_service_networking_connection`), and the instance then names the
network (`ip_configuration.private_network`). Terraform's Cloud SQL examples, and most modules,
are written this way. To be compatible, the platform needs PSA before Cloud SQL. PSA is a
networking capability in its own right, and later managed services (Memorystore, Filestore) use
it too. So it ships as its own change, and Cloud SQL builds on it.

Private Service Connect (PSC) is the other private path Google offers for Cloud SQL
(`psc_config`, consumer endpoints made of a forwarding rule to a service attachment). It needs
forwarding rules and service attachments, which the platform does not have, and Cloud SQL works
without it. It is left to a later change.

## What Changes

- **Global internal ranges**: new Compute resource `globalAddresses` (insert, get, list,
  delete, `setLabels`, global operations), limited to `addressType` `INTERNAL` with `purpose`
  `VPC_PEERING` and a `network`. The caller gives `prefixLength`, plus an optional `address`.
  Without one, the platform picks a free block. A range may not overlap the subnetworks of its
  network, its other ranges, or the installation's reserved ranges, and it cannot be deleted
  while a connection names it. Other global addresses (external, `PRIVATE_SERVICE_CONNECT`) are
  answered `UNIMPLEMENTED`.
- **Service Networking API**: a new service below `/servicenetworking/v1/` serves
  `services/servicenetworking.googleapis.com/connections` (create, list by `network`, patch of
  `reservedPeeringRanges` with `force`, `deleteConnection`) and `operations/{name}`. Networks
  are named `projects/<project number>/global/networks/<name>`, as Terraform sends them. A network has at most one connection per service. Creating it again
  with other ranges fails, as in Google Cloud, which is what `update_on_creation_fail` expects.
  Only the `servicenetworking.googleapis.com` service exists.
- **The connection's peering**: each connection gets its own producer VPC in Kube-OVN, peered
  with the network's VPC. The network reaches the reserved ranges through the peering, and the
  producer side reaches the network's subnetworks, not its default route. A connected network
  reports the peering `servicenetworking-googleapis-com` under `peerings` (state `ACTIVE`), and
  `networks.removePeering` of that peering removes the connection. Networks of other projects,
  or other networks of the same project, do not reach the producer VPC.
- **Producer subnetworks**: an internal contract that later services (Cloud SQL first) use to
  take a block of a given size from a connection's ranges, optionally from one named range
  (Cloud SQL's `allocatedIpRange`). The platform materialises the block as a subnetwork of the
  producer VPC that pods can attach to through Multus. While such a block exists, the connection
  cannot be deleted and its range cannot be removed from the connection.
- **Networks and subnetworks**: a subnetwork may not overlap a reserved range of its network.
  A network keeps its connection's peering until the connection is deleted, so deleting the
  network is refused while a connection exists. The NAT's policy routes keep traffic to the
  reserved ranges inside the network.
- **Limits**: new per-project quota `globalInternalAddresses` (default 10). There is still at
  most one producer VPC per network, so the networks quota bounds them too.
- **Permissions**: `compute.globalAddresses.{create,get,list,delete,setLabels,use}`,
  `compute.networks.removePeering`, and `servicenetworking.services.{addPeering,get,deleteConnection}`.
  New role `roles/servicenetworking.networksAdmin`. `networkAdmin` manages global addresses and
  removes peerings, `networkViewer` reads them, and `owner`, `editor` and `viewer` gain the
  permissions of their level.
- **Requires the network backend**: without it, both new APIs answer `UNIMPLEMENTED`, as the
  other networking resources do.
- **Verification**:
  - the real `gcloud` (`compute addresses create --global --purpose=VPC_PEERING`), REST calls
    to the Service Networking API (`gcloud` has no endpoint override for it, so
    `services vpc-peerings` cannot reach the gateway) and OpenTofu (`google_compute_global_address`
    and `google_service_networking_connection`) against the in-process gateway;
  - the Kube-OVN dataplane job proves that a workload on the network reaches a pod on a producer
    subnetwork, both ways, and that another network does not.

Out of scope, answered `UNIMPLEMENTED` or documented as a difference:

- Private Service Connect;
- peering between tenant networks (`networks.addPeering`);
- custom route exchange (`networks.updatePeering`, `google_compute_network_peering_routes_config`);
- peered DNS domains;
- the Service Usage API (`google_project_service`): Service Networking is always on;
- IPv6;
- producers keeping resources after an instance is deleted: blocks are released with the
  instance, so `deleteConnection` succeeds as soon as the instances are gone;
- the producer project: a synthetic name, not a project the caller can read.

## Capabilities

### New Capabilities

- `private-services-access`: global internal ranges for VPC peering, Service Networking
  connections, the peering they create, and the producer subnetworks managed services take from
  them.

### Modified Capabilities

- `vpc-networks`: a network reports its peerings; a subnetwork may not overlap a reserved range
  of its network; a network with a connection cannot be deleted; `removePeering`.
- `addresses`: a global address with `purpose` `VPC_PEERING` is no longer refused. Every other
  global address still is.
- `compute-core`: a new project quota, `globalInternalAddresses`.
- `iam`: global address, peering and Service Networking permissions; role
  `roles/servicenetworking.networksAdmin`.
- `api-gateway`: the gateway serves a new service prefix, `/servicenetworking/`.
- `platform-delivery`: new quota value, and the network backend's objects for connections and
  producer subnetworks follow their owners.

## Impact

- Branch: `feat/private-services-access`. Cloud SQL (`feat/cloud-sql`) is stacked on it.
- New code:
  - domain: `internal/domain/compute/globaladdress.go` and
    `internal/domain/servicenetworking/` (connection, range allocation, producer blocks);
  - application: `internal/application/servicenetworking/` and
    `internal/application/compute/globaladdresses.go`;
  - HTTP: `internal/infrastructure/httpapi/servicenetworkingv1/` and
    `internal/infrastructure/httpapi/computev1/globaladdresses.go`;
  - kinds `ComputeGlobalAddress`, `ServiceNetworkingConnection` and `ProducerSubnetwork` in
    `internal/infrastructure/kube/apis/v1alpha1/`, their stores, and
    `internal/infrastructure/kube/controller/{connection,producersubnetwork}.go`.
- Changed code:
  - `internal/domain/compute/{network,subnetwork}.go` and `internal/domain/iam/roles.go`;
  - `internal/application/compute/{networks,subnetworks}.go` and `internal/application/apptest/`;
  - `computev1/{networks,routes}.go`;
  - `kube/apis/kubeovn/types.go` (`vpcPeerings`) and `kube/controller/{network,gateway,manager}.go`;
  - `kube/kubetest/`, `internal/wiring/` (routes, services, `deepdoc_test.go` rows);
  - `test/e2e/{local_test.go,run.sh,terraform/main.tf}` and the network dataplane suite;
  - `test/chart/validation.sh` and the Helm chart (three CRDs, RBAC, quota value);
  - docs: `DEEP.md`, `README.md` (roadmap, endpoints), `docs/install.md`,
    `docs/services/{compute-networking,iam}.md`, and the new `docs/services/service-networking.md`.
- No new Go module dependency.
- Cluster footprint: for each connection, one Kube-OVN `Vpc` (the producer side) and one peering
  entry on each side. For each producer subnetwork, one Kube-OVN `Subnet` and one
  `NetworkAttachmentDefinition`.
