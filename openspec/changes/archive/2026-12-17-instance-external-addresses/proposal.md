# Proposal

## Why

Instances run, obey their firewall rules and reach the outside through Cloud NAT, but nothing
outside their network can reach them: an `accessConfig` is stored and gives no address. This is
the last piece of the instance story (`gcloud compute ssh`, a web server on a VM, Terraform's
`access_config { nat_ip = google_compute_address.x.address }`), and the next item of the
roadmap. The compute-instances change already named its prerequisite: a network's NAT gateway
must exist without a Cloud NAT.

## What Changes

- **Ephemeral external addresses**: an instance whose interface holds an `accessConfig` of type
  `ONE_TO_ONE_NAT` gets an address from the cluster's external network, reported as `natIP`.
  Connections to that address reach the instance, subject to the firewall rules of its network
  (the source of the connection is preserved); connections the instance opens leave from it,
  whether or not a Cloud NAT covers its subnetwork. Stopping the instance releases an ephemeral
  address; starting it allocates one again, possibly a different one, as in Google Cloud.
- **Static external addresses**: new regional resource `addresses` (insert, get, list,
  aggregated list, delete, `setLabels`), `addressType` `EXTERNAL` only. An address is
  `RESERVING`, then `RESERVED`, then `IN_USE` once an instance names it as `natIP`; it lists its
  user, stays attached while the instance is stopped, returns to `RESERVED` when the instance or
  its access configuration is deleted, and cannot be deleted while in use.
- **Instances**: `natIP` may name a `RESERVED` static address of the project in the instance's
  region (what `gcloud --address` and Terraform send); new methods `addAccessConfig` and
  `deleteAccessConfig`. `updateAccessConfig` stays `UNIMPLEMENTED`.
- **One internet gateway per network**: the Kube-OVN NAT gateway of a network is now owned by
  the network and created when the network first needs one (a Cloud NAT or an external address),
  shared by both. One reconciler owns the routes of the VPC. **BREAKING for existing Cloud NATs**:
  at upgrade, each router-owned gateway is replaced by its network's, so a NAT gets a new address
  once and outbound traffic stops while the gateway is rebuilt.
- **Behaviour change at upgrade**: instances created with the access configuration `gcloud`
  adds by default receive an ephemeral external address once the controller is upgraded, as they
  asked. Firewall rules decide what reaches them.
- **Limits**: new per-project quotas `staticAddresses` (default 8) and `inUseAddresses` (default
  8: external addresses held by instances, ephemeral ones of stopped instances excluded), checked
  by the API and again by the reconcilers, since the external network is shared by all projects
  and usually small.
- **Permissions**: `compute.addresses.{create,get,list,delete,setLabels,use}`,
  `compute.subnetworks.useExternalIp`, `compute.instances.{addAccessConfig,deleteAccessConfig}`.
  An instance with an access configuration requires `compute.subnetworks.useExternalIp`, and
  `compute.addresses.use` when it names a static address. `networkAdmin` manages addresses,
  `networkViewer` reads them, `instanceAdmin.v1` and `networkUser` may use external addresses;
  `owner`, `editor` and `viewer` gain the permissions of their level.
- Verification: the real `gcloud` and OpenTofu against the in-process gateway (addresses, an
  instance on a static address, add/delete of an access configuration), and the `instances`
  dataplane job proves inbound access through the firewall, the outbound source address, release
  on stop and on deletion.

Out of scope, answered `UNIMPLEMENTED` or a documented difference: promoting an in-use ephemeral
address to static (inserting an address that states its IP), `INTERNAL` addresses, global
addresses (they belong to the load-balancer roadmap item), `purpose`, IPv6, public PTR records,
`updateAccessConfig`, network tier semantics (stored and returned only), and an address that is
public on the Internet: the address is one of the cluster's external network, routable as far as
that network is.

## Capabilities

### New Capabilities

- `addresses`: regional static external IP addresses, their lifecycle, status and users.

### Modified Capabilities

- `instances`: access configurations get an external address (ephemeral or static);
  `addAccessConfig` / `deleteAccessConfig`; instances reach and are reached from outside through
  it; quota of external addresses in use.
- `cloud-nat`: an instance with an external address leaves from it, not from the NAT; the NAT
  shares its network's gateway.
- `vpc-networks`: the subnetwork hosting a network's gateway cannot be deleted while the gateway
  exists.
- `compute-core`: project quotas gain static addresses and external addresses in use.
- `iam`: address and external-address permissions in the networking and instance roles.
- `platform-delivery`: new address quotas in the chart values; backend objects of addresses
  follow their address; the network backend's rights cover the two new Kube-OVN kinds.

## Impact

- Branch: `feat/instance-external-addresses`.
- New code: `internal/domain/compute/address.go`, `internal/application/compute/addresses.go`,
  `internal/infrastructure/httpapi/computev1/addresses.go`, the `ComputeAddress` kind in
  `internal/infrastructure/kube/apis/v1alpha1/`, Kube-OVN mirrors of `IptablesFIPRule` and `Vip`,
  `internal/infrastructure/kube/controller/{address,gateway}.go`, store support for addresses.
- Changed code: `internal/domain/compute/{instance,resource,topology}.go`,
  `internal/domain/iam/roles.go`, `internal/application/compute/{instances,networks,service}.go`,
  `internal/application/apptest/compute.go`, `computev1/{instances,routes,handler}.go`,
  `kube/controller/{router,network,instance,manager}.go`, `kube/store/compute.go`,
  `kube/kubetest/` (simulator), `kube/scheme.go`, `internal/wiring/`, `test/crds/` (two Kube-OVN
  CRDs), `test/e2e/{local_test.go,run.sh,terraform/main.tf,instances/run.sh}`,
  `test/chart/validation.sh`, the Helm chart (one CRD, RBAC, quota values), `README.md`
  (roadmap), `DEEP.md`, `docs/install.md`, `docs/services/{compute-instances,compute-networking,iam}.md`.
- No new Go module dependency.
- Cluster footprint: one more CRD; per network that needs it, one gateway pod (it takes no
  external address of its own); per external address, one Kube-OVN `IptablesEIP` (or `Vip` while
  reserved) and, while used, one `IptablesFIPRule`.
- Deploying to a target cluster is not part of this change.
