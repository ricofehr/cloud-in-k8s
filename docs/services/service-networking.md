# Service Networking: private services access

Managed services reach a VPC network through **private services access**, as in Google Cloud:
the caller reserves internal ranges in the network (global addresses with purpose
`VPC_PEERING`), then connects the network to the service producer with the **Service
Networking v1** API, served by the gateway under `/servicenetworking/`. The services that get a
private address on the network take it from those ranges. Cloud SQL is the first to come.

Both the ranges and the connection need the **network backend** (Kube-OVN and Multus, see
[install.md](../install.md)); without it those calls answer `501 UNIMPLEMENTED`.

## Client configuration

Terraform reaches both APIs through its provider settings:

```hcl
provider "google" {
  compute_custom_endpoint            = "https://cloud.example.com/compute/v1/"
  service_networking_custom_endpoint = "https://cloud.example.com/servicenetworking/v1/"
}

resource "google_compute_global_address" "private_services" {
  name          = "private-services"
  purpose       = "VPC_PEERING"
  address_type  = "INTERNAL"
  prefix_length = 16
  network       = google_compute_network.main.id
}

resource "google_service_networking_connection" "private_services" {
  network                 = google_compute_network.main.id
  service                 = "servicenetworking.googleapis.com"
  reserved_peering_ranges = [google_compute_global_address.private_services.name]
}
```

`gcloud` reserves the ranges with the Compute override of
[compute-networking.md](compute-networking.md#client-configuration):

```sh
gcloud compute addresses create private-services --global --purpose=VPC_PEERING \
  --prefix-length=16 --network=main
```

**`gcloud services vpc-peerings` cannot be used.** `gcloud` has no endpoint override for the
Service Networking API, so those commands always call Google. Use Terraform, or the REST API
with a token from `gcloud auth print-access-token`:

```sh
curl -X POST -H "Authorization: Bearer $(gcloud auth print-access-token)" -H 'Content-Type: application/json' \
  --data '{"network": "projects/<project number>/global/networks/main", "reservedPeeringRanges": ["private-services"]}' \
  https://cloud.example.com/servicenetworking/v1/services/servicenetworking.googleapis.com/connections
```

Supported Terraform resources: `google_compute_global_address` (purpose `VPC_PEERING`) and
`google_service_networking_connection`, including `update_on_creation_fail` and
`deletion_policy = "ABANDON"`.

## Supported methods

| Method | Path | Permission |
|---|---|---|
| `services.connections.create` | `POST /servicenetworking/v1/services/{service}/connections` | `servicenetworking.services.addPeering` |
| `services.connections.list` | `GET /servicenetworking/v1/services/{service}/connections?network=…` | `servicenetworking.services.get` |
| `services.connections.patch` | `PATCH /servicenetworking/v1/services/{service}/connections/{any}` | `servicenetworking.services.addPeering` |
| `services.connections.deleteConnection` | `POST /servicenetworking/v1/services/{service}/connections/{any}`, with or without the `:deleteConnection` suffix | `servicenetworking.services.deleteConnection` |
| `operations.get` | `GET /servicenetworking/v1/operations/{id}` | `servicenetworking.services.get` |

The permissions are checked on the project of the network. Creating or changing a connection
also needs `compute.globalAddresses.use`. The global addresses are Compute
resources, listed in [compute-networking.md](compute-networking.md#supported-methods), and so is
`networks.removePeering`. The role `roles/servicenetworking.networksAdmin` is in the
[role catalogue](iam.md#predefined-roles).

## Behaviour

- **Ranges.** A range has a `prefixLength` between 8 and 24 and an optional `address`. Without
  one, the platform picks the first free block in `10.0.0.0/8`, then `172.16.0.0/12`; the
  address reads `RESERVING` until it is picked, then `RESERVED`. A range may not overlap a
  subnetwork of its network, another range of the network, the ranges the installation reserves
  for the cluster, the external network of the installation, or the special-purpose blocks.
  Subnetworks created later may not overlap it either: when a range and a subnetwork are created
  at the same moment, the later of the two fails. A range cannot be deleted while a connection names it.
- **One connection per network.** The network is named `projects/<project number>/global/networks/<name>`,
  as Terraform sends it. Its ranges must be global addresses with purpose `VPC_PEERING` of the
  same network. Creating the connection again with other ranges fails ("Cannot modify allocated
  ranges in CreateConnection. Please use UpdateConnection."), which is what Terraform's
  `update_on_creation_fail` expects; the same ranges succeed.
- **Updating** the ranges needs `force=true` to drop a range. A range that holds a producer
  subnetwork cannot be dropped, even with `force`.
- **The peering.** A connected network lists the peering `servicenetworking-googleapis-com`
  under `peerings`, `INACTIVE` until the producer side is up and the network routes every
  range of the connection to it, then `ACTIVE`. The network reaches
  the ranges through it, and the producer side reaches the subnetworks of the network, not its
  default route. A NAT of the network leaves that traffic alone: the producer sees the
  addresses of the workloads themselves. `networks.removePeering` of that peering deletes the
  connection, and the network cannot be deleted while it is connected.
- **Deleting** the connection is refused while a service still holds a block in its ranges,
  with Google's message ("Failed to delete connection; Producer services (e.g. CloudSQL, Cloud
  Memstore, etc.) are still using this connection.").
- Failures of `create`, `patch` and `deleteConnection` are reported as the error of the
  operation they return, as Google does.

## How it maps to the cluster

| Resource | Backed by |
|---|---|
| Range | the custom resource `ComputeGlobalAddress`; nothing in Kube-OVN until a connection names it |
| Connection | a producer `Vpc` in Kube-OVN, peered with the network's `Vpc` over a `/30` of `networkBackend.peeringEndpointRange`, with static routes on both sides |
| Block taken by a service | the custom resource `ProducerSubnetwork`: a Kube-OVN `Subnet` of the producer VPC and a `NetworkAttachmentDefinition` in the project namespace |

A service takes a block by creating a `ProducerSubnetwork` that names the connection (the
network name), a region and a prefix length, optionally a range. Its status publishes the block,
the gateway and the attachment a pod joins, as a subnetwork does. Each connection takes one
`/30` of the peering range, so `169.254.128.0/17` serves 8191 connections: the link around the
metadata address `169.254.169.254` is never handed out.

## Differences from Google Cloud

- **Only `servicenetworking.googleapis.com`.** Other service producers answer `404`.
- **No Service Usage API**: Service Networking is always on, there is no
  `google_project_service` to enable.
- **The producer network is synthetic**: `peerings[].network` names a project `sn-<id>-tp` that
  the caller cannot read.
- **Blocks go with the service resource that took them.** Google keeps producer resources for
  a while after an instance is deleted; here `deleteConnection` succeeds as soon as they are
  gone.
- No custom route exchange (`networks.updatePeering`,
  `google_compute_network_peering_routes_config`), no peered DNS domains, no
  `networks.addPeering` between tenant networks, no IPv6, no Private Service Connect (global
  addresses with purpose `PRIVATE_SERVICE_CONNECT` answer `501`).
- **Removing the peering does not orphan producers.** In Google Cloud, `networks.removePeering`
  drops the peering even while producer services use it, which is what Terraform's
  `deletion_policy = "REMOVE_PEERING"` relies on. Here it is refused, like `deleteConnection`,
  until those services are gone, so that fallback does not apply.
- Ranges count against the per-project quota `globalInternalAddresses` (10 by default,
  `compute.quotas`).
