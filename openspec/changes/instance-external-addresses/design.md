# Design

## Context

- Cloud NAT is a Kube-OVN `VpcNatGateway` owned by the `ComputeRouter`, hosted in the first
  covered subnetwork (`compute.NATAddress` of its range as `lanIp`), with `noDefaultEIP: true` (the
  gateway pod takes no address of the external network), one `IptablesEIP` and one
  `IptablesSnatRule` per covered range. `RouterReconciler` writes the VPC's default route to the
  gateway and its policy routes (allow `ip4.dst` internal at 2000, drop `ip4.src` uncovered at
  1000) wholesale (`router.go`). `NetworkReconciler` creates the VPC and leaves its routes alone.
- `DeleteSubnetwork` refuses a subnetwork whose name is a router's `status.natSubnetwork`.
- Instances store `accessConfigs` (max one, type `ONE_TO_ONE_NAT`) and the HTTP layer answers
  `natIP`, `addAccessConfig`, `deleteAccessConfig` and `updateAccessConfig` with 501
  (`computev1/instances.go`). The instance's internal address is `status.networkIP`, stable for
  life. Disks record their user in their status, first claimer wins (`instance.go`
  `claimDisks`); the same pattern serves addresses.
- Kube-OVN v1.17.2 (the vendored and CI version) has `IptablesFIPRule` (`spec.eip`,
  `spec.internalIp`; status `ready`, `v4ip`, `natGwDp`), `IptablesEIP.spec.v4ip`, and `Vip`
  (`spec.subnet`, `spec.v4ip`, `spec.type: ""` = IPAM only; status `v4ip`). An EIP is bound to one
  gateway (`natGwDp`) and cannot move; an EIP used by a FIP cannot be used for SNAT. On the
  gateway, FIP source NAT is evaluated before shared SNAT, so an instance with a FIP leaves from
  it even under a NAT.
- `settle` rechecks a failed resource every 30 s (`failureRecheck`), which is what lets an
  instance get an address once the external network has one free.

## Goals / Non-Goals

**Goals:**

- One gateway per network, one writer of the VPC's routes.
- No external IP held by anything but an address, a NAT or a running instance's access
  configuration; every IP accounted to a project.
- The external network's IPAM stays Kube-OVN's: the platform never computes free IPs itself.

**Non-Goals:**

- Moving a gateway between subnetworks (its host subnetwork is kept from deletion instead).
- High availability of the gateway pod (unchanged from Cloud NAT).

## Decisions

### 1. The network owns its gateway and its routes

`NetworkReconciler` gains a gateway step (`controller/gateway.go`). A network *needs a gateway*
when a router of it holds a NAT covering at least one ready subnetwork, or an instance of it
holds, or is due, an external IP (an access configuration and either not stopped or naming a
static address). It then ensures one `VpcNatGateway` named after the network's uid, hosted in
the subnetwork recorded in `status.gatewaySubnetwork`, else the first ready subnetwork by name,
`lanIp` = `compute.NATAddress` of that range, `noDefaultEIP: true`, the attachment annotation as
today. It publishes `status.gateway`, `status.gatewaySubnetwork`, `status.gatewayAddress` and
whether the gateway is ready. With no need left, it removes the gateway and clears the routes.

The routes of the VPC are written by this reconciler only, from one computed plan:

- default route `0.0.0.0/0` → `gatewayAddress` while the gateway exists;
- when some subnetwork is not covered by the NAT (or there is no NAT): allow `ip4.dst == <range>`
  for every range of the network (2000), allow `ip4.src == <internalIP>/32` for every instance
  holding an external IP and a `networkIP` (1500; an instance refused its address gets no rule),
  drop `ip4.src == <range>` for every uncovered range (1000).

It watches routers (already), `ComputeInstance` (mapped by `spec.networkInterface.network`),
subnetworks and `VpcNatGateway`. `RouterReconciler` no longer touches the VPC nor the gateway:
it waits for `status.gateway` of its network to be ready, then ensures its `IptablesEIP`
(`natGwDp` = that gateway) and SNAT rules, and computes its scope as today. The scope is shared:
`natScope` moves to a function both reconcilers call.

*Alternative:* a second gateway per network for addresses, routed with per-instance `reroute`
policies — rejected: two writers of `Vpc.spec.policyRoutes`, two pods per network.

### 2. Migration of router-owned gateways

On reconcile, `RouterReconciler` deletes every `VpcNatGateway` it owns and every `IptablesEIP` /
`IptablesSnatRule` it owns whose gateway is not its network's (`removeOwned` with a `keep`
function on `spec.natGwDp`), and clears `status.natSubnetwork` / `status.natGatewayAddress`. The
network reconciler's route plan replaces the old default route (it rewrites the default route
whatever its next hop). The two status fields are dropped from the CRD; `DeleteSubnetwork` reads
the network's `status.gatewaySubnetwork` instead (domain `Network.GatewaySubnetwork`).

### 3. Addresses: a `ComputeAddress` that holds its IP as a `Vip` or an `IptablesEIP`

`ComputeAddress` (namespaced, key `<region>.<name>`): spec `id`, `name`, `region`, `description`,
`labels`, `networkTier`; status `address` (the IP, set once), `users` (instance object names, at
most one), `eip` (name of the EIP while in use), shared conditions. `AddressReconciler`
(`controller/address.go`):

- **Reserved** (no user): ensure a `Vip` (cluster-scoped, named after the address uid, labelled)
  on the external subnet, `type: ""`, with `v4ip` = `status.address` once known. Record
  `status.address` from the Vip the first time. Before the first Vip, check the external subnet
  has a free IP (`checkExternalSubnet`, moved to a shared helper) and the project's static
  quota counting older addresses (same rule as instances: created before, or same time and
  smaller name); fail with `FAILED_PRECONDITION` / quota otherwise.
- **In use** (an instance recorded itself in `users`, and the network of that instance has a
  ready gateway): delete the Vip, then ensure an `IptablesEIP` named after the address uid with
  `natGwDp` = that gateway and `v4ip` = `status.address`; publish `status.eip`. If the user's
  network changes (instance deleted, another claims), the EIP is deleted once no FIP points at
  it, then the Vip comes back with the same `v4ip`.
- A conflict at either hand-off (the IP taken in between) marks the address failed with the
  reason Kube-OVN gives; it is retried every 30 s and keeps its IP once it gets it back.

The status the API reports derives from it: `RESERVING` until `status.address`, `IN_USE` with a
user, `RESERVED` otherwise.

*Alternatives:* reserving through `excludeIps` of the external subnet (that object is the
installer's, not ours); an EIP on a parking gateway (a pod per project for nothing).

### 4. Instances: claim, EIP and FIP

The instance reconciler gains an external-access step, run after the interface has its
`networkIP`:

- No access configuration, or stopped with an ephemeral one: remove the FIP and the ephemeral EIP
  it owns, release any address claim; `status.externalIP` = "".
- Ephemeral: check the in-use quota (counting older instances) and the external subnet's free
  IPs, then ensure an `IptablesEIP` owned by the instance (named after its uid) on the network's
  gateway, and an `IptablesFIPRule` (`eip` = it, `internalIp` = `status.networkIP`).
- Static (`spec.networkInterface.accessConfigs[0].natIP`): find the address of the project in the
  region holding that IP, claim it (write the instance into `status.users` if empty — first
  writer wins, like disks), wait for its `status.eip`, ensure the FIP on it.
- `status.externalIP` = the EIP's `status.ip` once the FIP is ready. Readiness of the generation
  includes it; a failure (exhausted network, quota, lost claim) is reported through `settle`, the
  machine itself is left running.
- Finalize: FIP, then ephemeral EIP, then release the claim, before the disks. A network being
  deleted removes its gateway first, so the gateway's LAN address no longer holds its host
  subnetwork.

An installation without an external network skips the step (access configuration stored, no IP).

### 5. API layer

- Domain (`address.go`): `Address` (Meta, Region, IP, Users, Labels, LabelFingerprint,
  NetworkTier), `Address.Status()`, validation, `CheckStaticAddressQuota`,
  `CheckInUseAddressQuota(held []Instance)`; `AccessConfig.NatIP` (static) and
  `Instance.ExternalIP`; `Quotas.StaticAddresses`, `Quotas.InUseAddresses` (defaults 8/8);
  `Addresses` collection, regional.
- Application (`addresses.go`): insert/get/list/aggregated/delete/setLabels, all behind the
  network backend (501 otherwise). Delete refuses an address with a user (`InUse`). Instance
  insert, `addAccessConfig` and `start` resolve `natIP` to a `RESERVED` address of the project in
  the region (400 otherwise, naming the user when in use), require
  `compute.subnetworks.useExternalIp` and `compute.addresses.use`, and check the in-use quota.
  `addAccessConfig` / `deleteAccessConfig` edit `spec.networkInterface.accessConfigs` (new
  generation, zonal operation).
- HTTP (`computev1/addresses.go`): `compute#address` JSON with `status`, `users` (instance URLs),
  `labelFingerprint`; 501 for `addressType: INTERNAL`, a stated `address`, `purpose`,
  `subnetwork`/`network`, `ipVersion: IPV6`, and `POST global/addresses`. Instances return
  `natIP`; `addAccessConfig` (`networkInterface=nic0` query, `accessConfig` body) and
  `deleteAccessConfig` (`accessConfig`, `networkInterface` query) leave the 501 table.
- IAM (`roles.go`): new permissions as in the proposal; role contents as in the `iam` delta.
- DEEP.md REST tables and `deepdoc_test.go` move together; OpenAPI description follows routes.

### 6. Chart

`ComputeAddress` CRD (generated); RBAC of the network backend gains `iptables-fip-rules` and
`vips`; values `compute.quotas.staticAddresses` / `inUseAddresses`, passed like the others;
`networkBackend.externalSubnet` description widened.

## Risks / Trade-offs

- [Removing the first EIP added to a gateway removes the others: Kube-OVN puts them on one
  interface in one subnet, and the kernel drops secondary addresses with the primary] → the
  network reconciler records the EIPs its gateway carries (annotation on the `VpcNatGateway`) and,
  once one is gone, sets `ready=false` and a new `status.redo` on the others, which has Kube-OVN
  add them back as after a gateway restart; their floating IP and SNAT rules are untouched. The
  addresses are unreachable for the few seconds in between.
- [Hand-off race between Vip and EIP: another allocation on the external subnet takes the IP in
  the gap] → the gap is one API round trip; the address is reported failed and retried, keeping
  its IP in its status; documented. Every EIP the platform creates on the external subnet (an
  ephemeral address, a NAT address, a static address taking its Vip back) is deleted again when
  its IP turns out to be the IP of a static address, so the IP goes back to its address rather
  than to another tenant. Only platform-made allocations use the platform's external
  subnet in practice.
- [Every default `gcloud compute instances create` now takes an IP from a usually small pool] →
  `inUseAddresses` quota (default 8) and release on stop; docs tell users to pass `--no-address`
  and operators to size the quota to the pool.
- [Upgrade exposes old instances with an access configuration] → called out in the proposal and
  in `docs/install.md` upgrade notes; firewall default deny still applies.
- [NAT outage and new NAT address at upgrade] → one-time, documented in upgrade notes.
- [Gateway host subnetwork cannot be deleted while needed] → same rule NAT already had; the
  error says what holds it.
- [A single gateway pod per network is a single point of failure for NAT and external IPs] →
  unchanged from Cloud NAT today.

## Migration Plan

1. Upgrade the chart: new CRD, RBAC for the two Kube-OVN kinds, controller and gateway images.
2. Network reconcilers create gateways for networks with a NAT or instances with access
   configurations; router reconcilers drop their own gateways; NATs come back with new addresses
   (seconds to a minute); old instances with access configurations get ephemeral IPs.
3. Rollback: the previous version's router reconciler recreates its own gateway; gateways,
   EIPs, FIPs and Vips owned by networks, instances and addresses are left behind, labelled with
   their project, and must be deleted by hand (listed in `docs/install.md`): `kubectl delete
   vpc-nat-gateway,iptables-eip,iptables-fip-rule,vip -l <owner-kind label>`.
