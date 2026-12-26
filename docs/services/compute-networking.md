# Compute Engine: networking

The gateway serves a subset of the Google **Compute Engine v1** REST API under `/compute/`:
regions and zones, VPC networks, subnetworks, firewall rules, Cloud Routers with Cloud NAT,
static external addresses, and the internal ranges of private services access.
The Service Networking connections that use those ranges are described in
[service-networking.md](service-networking.md).
Images, machine types and disks are described in [compute-disks.md](compute-disks.md), and
instances in [compute-instances.md](compute-instances.md).

Regions and zones are served by every installation. Networks, subnetworks, firewall rules,
routers and addresses need the **network backend** (Kube-OVN and Multus, see [install.md](../install.md));
without it those calls answer `501 UNIMPLEMENTED`.

## Client configuration

```sh
export CLOUDSDK_API_ENDPOINT_OVERRIDES_COMPUTE=https://cloud.example.com/compute/v1/
```

```hcl
provider "google" {
  compute_custom_endpoint = "https://cloud.example.com/compute/v1/"
}
```

Supported Terraform resources: `google_compute_network`, `google_compute_subnetwork`,
`google_compute_firewall`, `google_compute_router`, `google_compute_router_nat`,
`google_compute_address`, `google_compute_global_address` (purpose `VPC_PEERING`).

## Supported methods

Paths come after `/compute/v1/projects/{project}`. Every method needs the Google permission of
the same name on the project, such as `compute.networks.create`; list methods need the `list`
permission.

| Resource | Methods | Path |
|---|---|---|
| Regions | `list`, `get` | `/regions`, `/regions/{region}` |
| Zones | `list`, `get` | `/zones`, `/zones/{zone}` |
| Networks | `insert`, `list`, `get`, `delete`, `removePeering` | `/global/networks` |
| Subnetworks | `insert`, `list`, `get`, `delete`, `aggregatedList` | `/regions/{region}/subnetworks`, `/aggregated/subnetworks` |
| Firewall rules | `insert`, `list`, `get`, `patch`, `update`, `delete` | `/global/firewalls` |
| Routers | `insert`, `list`, `get`, `patch`, `update`, `delete`, `getRouterStatus` | `/regions/{region}/routers` |
| Addresses | `insert`, `list`, `get`, `delete`, `setLabels`, `aggregatedList` | `/regions/{region}/addresses`, `/aggregated/addresses` |
| Global addresses | `insert`, `list`, `get`, `delete`, `setLabels` | `/global/addresses` |
| Operations | `get`, `wait` | `/global/operations`, `/regions/{region}/operations` |

Creating, changing or deleting a firewall rule also needs `compute.networks.updatePolicy`. An
operation is readable by whoever may read the resource it targets.

The roles `roles/compute.networkAdmin`, `roles/compute.securityAdmin` and
`roles/compute.networkViewer` are in the [role catalogue](iam.md#predefined-roles).

## How it maps to the cluster

| Resource | Backed by |
|---|---|
| Network | a Kube-OVN `Vpc`, and the `SecurityGroup`s that carry its firewall rules |
| Subnetwork | a Kube-OVN `Subnet` in that VPC, serving DHCP, and a `NetworkAttachmentDefinition` in the project namespace |
| Firewall rule | rules inside the security groups of its network |
| External gateway of a network | a `VpcNatGateway` pod in one of its subnetworks, and the default route of the VPC; made while the network has a NAT or an instance with an external address |
| Router with a NAT | an `IptablesEIP` and one `IptablesSnatRule` per covered range, on the gateway of its network |
| Static address | a Kube-OVN `Vip` on the external network while it is reserved; the `IptablesEIP` of the instance using it, on the gateway of that instance's network, while it is in use |

Backend objects are named `cloud-<12 hex digits>` after the unique id of the resource they were
made for, never after its name, and are labelled `cloudk8s.dev/project-id` and
`cloudk8s.dev/owner-uid`. A resource created again under the same name gets objects of its own.
The platform never adopts an object it did not create: if the name is taken, the operation ends
with an error.

### Attaching a workload

[Instances](compute-instances.md) are what the API attaches to a network. The contract they
use, and that a pod in the project namespace can use too, is published in the status of the
custom resources:

```sh
kubectl -n cloud-<project> get computesubnetwork <region>.<name> -o jsonpath='{.status.attachment}'
kubectl -n cloud-<project> get computenetwork <name> -o jsonpath='{.status.securityGroup}'
kubectl -n cloud-<project> get computenetwork <name> -o jsonpath='{.status.tagSecurityGroups}'
```

A pod joins a subnetwork, and is subject to the firewall rules of its network, with these
annotations, where `<attachment>` is the value published by the subnetwork:

```yaml
metadata:
  namespace: cloud-<project>
  annotations:
    k8s.v1.cni.cncf.io/networks: cloud-<project>/<attachment>
    <attachment>.cloud-<project>.ovn.kubernetes.io/port_security: "true"
    # The group of the network, then the group of each network tag the workload carries.
    <attachment>.cloud-<project>.ovn.kubernetes.io/security_groups: <securityGroup>,<tag group>
    # What the pod reaches through the network rather than through the cluster's pod network.
    <attachment>.cloud-<project>.ovn.kubernetes.io/routes: '[{"dst":"10.10.0.0/16","gw":"<gatewayAddress>"}]'
```

A tag that no firewall rule names has no group and needs none. This is how
[`test/e2e/network/run.sh`](../../test/e2e/network/run.sh) attaches its probes, and how the
platform attaches the pod of an instance.

A subnetwork serves **DHCP**: what attaches to it and asks is handed its own address, the
gateway of the subnetwork and the DNS servers of the installation (`compute.dnsServers`). A pod
needs none of it, Kube-OVN configures its interface directly; a virtual machine does.

## Differences from Google Cloud

**Locations**

- Regions and zones are names taken from the installation's configuration. Every zone is the
  same cluster; nothing is spread across them.

**Networks and subnetworks**

- **A new project has no `default` network.** A firewall rule or an instance must name one.
- **Auto mode** creates one subnetwork per configured region, with the range the installation
  assigns to that region, not Google's worldwide plan.
- A network cannot be changed after its creation: `patch` and switching to custom mode answer
  `501`. So do `GLOBAL` routing mode, IPv6 and dual stack, secondary ranges, range expansion,
  Private Google Access, flow logs and purposes other than `PRIVATE`.
- The MTU of a network is stored and returned; it is not applied to the cluster network.
- A subnetwork range must not overlap the ranges the installation reserves for the cluster, its
  external network, or the special-purpose blocks `0.0.0.0/8`, `127.0.0.0/8`, `169.254.0.0/16`,
  `224.0.0.0/4` and `240.0.0.0/4`.
- Nothing can be created in a network whose deletion has started.
- No VPC peering between tenant networks (`addPeering`, `updatePeering`), Shared VPC or
  cross-project references, routes, VPN or Interconnect. The only peering a network has is the
  one of its [Service Networking connection](service-networking.md), which `removePeering`
  deletes; `peerings[]` lists it.
- A subnetwork may not overlap a range of its network reserved for private services access.
- Deletion is refused, with reason `resourceInUseByAnotherResource`, while something depends on
  the resource: a network that still has firewall rules, routers, subnetworks (those an auto
  mode network made for itself go with it) or a Service Networking connection; a subnetwork that hosts the external gateway of its
  network, is named by a NAT, or has addresses in use; a static address an instance uses.

**Firewall rules**

- Protocols are `tcp`, `udp`, `icmp` and `all` (and their numbers 6, 17 and 1). Others answer
  `501`.
- **At most 99 distinct priority values per network.** The backend ranks rules on 200 levels;
  each priority takes two, so that a deny rule wins over an allow rule of the same priority.
- **Size limits.** One rule holds at most 32 protocol entries with 32 ports each, 256 source
  or destination ranges, 30 source tags and 70 target tags, and at most 512 combinations of port
  range and source or destination. One network's rules name at most 64 distinct tags and expand
  to at most 2000 backend rules for the same workloads. Google's limits are higher.
- No service-account sources or targets, no IPv6 ranges, no logging, no firewall policies.
- Source ranges are not accepted on egress rules, nor destination ranges on ingress rules.
- Rules take effect on a workload through the security groups it joins (see above).

**Cloud Router and Cloud NAT**

- **One NAT per network**, across all its routers. Google allows one per region.
- NAT addresses are allocated automatically from the cluster's external network
  (`natIpAllocateOption: AUTO_ONLY`). Reserved addresses, NAT rules, logging and private NAT
  answer `501`. The address is reported by `routers.getRouterStatus`.
- A NAT covers all subnetworks of its region (`ALL_SUBNETWORKS_ALL_IP_RANGES`) or a list of them
  (`LIST_OF_SUBNETWORKS`, each with `ALL_IP_RANGES` or `PRIMARY_IP_RANGE`, which are the same here
  since a subnetwork has a single range). Subnetworks the NAT does not cover are kept from
  leaving the network at all.
- Port counts, timeouts and the other NAT settings are stored and returned as written; they are
  not enforced. The same holds for the `bgp` block of a router. BGP peers and interfaces answer
  `501`.
- On an installation without an external network, the operation that adds a NAT ends with a
  `FAILED_PRECONDITION` error.
- The NAT and the external addresses of a network's instances share one gateway pod, in one
  subnetwork of the network. Connections of an instance holding an external address leave from
  that address, not from the NAT's.

**Addresses**

```sh
gcloud compute addresses create demo-ip --project=demo-project --region=us-central1
gcloud compute addresses describe demo-ip --project=demo-project --region=us-central1 --format='value(address)'
```

- **Regional and `EXTERNAL` only.** The IP is taken from the installation's external network,
  `RESERVING` until then and `RESERVED` after; `IN_USE` while an [instance](compute-instances.md#external-addresses)
  uses it. Regional internal addresses, global addresses other than the ranges of
  [private services access](service-networking.md), choosing the IP, promoting an ephemeral address,
  address ranges, purposes, IPv6 and `move` answer `501`.
- The network tier is stored and returned; it changes nothing.
- Deleting an address in use is refused with reason `resourceInUseByAnotherResource`.
- Without an external network, or when it has no free IP left, the operation that reserves the
  address ends with a `FAILED_PRECONDITION` error naming it.

**Quotas**

- A project holds at most 15 networks, 100 subnetworks, 200 firewall rules, 10 routers, 8
  static addresses and 10 ranges for private services access, and its instances hold at most 8 external addresses at a time, unless the
  installation sets other values (`compute.quotas`). Past a quota the API answers `429` with
  reason `quotaExceeded`. Every network is a router in the cluster's shared network, and every
  NAT, gateway and external address takes an address from its external network: quotas keep one
  project from taking them all.

**API conventions**

- Batch requests are served at `/batch` and `/batch/compute/v1`, with at most 100 calls and
  4 MiB per batch, run in order. `gcloud` uses them for commands that name several resources.
- The `filter` parameter of list methods is ignored; `gcloud` filters on its side as well.
- Operations are not stored: there is no `operations.list`, and an operation carries no
  timestamps. `wait` holds the call for up to 20 seconds, and at most eight calls per caller at
  a time: one more is answered at once with the current state.
- A project the caller cannot see answers `403`, whether it exists or not.
