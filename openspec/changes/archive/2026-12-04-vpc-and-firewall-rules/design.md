# Design

## Context

See `proposal.md` for motivation and scope. What shapes the approach:

- The foundation's structure is kept as is: a domain package, use cases with ports, one HTTP
  handler package per Google service, stores and reconcilers on custom resources, one line in
  `wiring`. Authorization lives in the use cases. Custom resources are the only datastore.
- The foundation's operations are stateless: a name encodes `{verb, kind, namespace, name, uid}`
  and state is derived from the target. Its design flagged two limits to revisit with Compute: a
  failed delete cannot be reported, and there is no operation history.
- The target cluster's primary CNI stays in place. Kube-OVN runs in **non-primary mode** and
  gives pods additional interfaces through Multus. Its `Vpc`, `Subnet`, `SecurityGroup`,
  `VpcNatGateway`, `IptablesEIP` and `IptablesSnatRule` kinds are cluster-scoped.
- Kube-OVN facts checked against its documentation: security group rules have priorities 1 to
  200 (lower wins), protocols `all`, `icmp`, `tcp`, `udp`, one port range per rule, a remote that
  is an address or another security group, and bind to a pod through an annotation; a NAT gateway
  is a pod attached to one subnet of the VPC with a fixed `lanIp`, and takes its external
  addresses from an external subnet that the cluster operator prepares.
- Nothing attaches to a network until the Compute change. This change must still prove the
  dataplane, and must leave Compute a stable contract to bind instances to.
- The development host has no Go toolchain and no `gcloud` yet.

## Goals / Non-Goals

**Goals:**

- Networks whose isolation, firewalling and NAT are real and verified in CI, not only an API.
- A contract Compute can consume without touching this code: which attachment to use for a
  subnetwork, which security groups a port joins for its network and tags.
- The platform keeps installing and running on a cluster without Kube-OVN.

**Non-Goals:**

- Operation history or `operations.list`; stored operations.
- The HTTP batch endpoint. `gcloud` uses it for a command that names several resources; the
  suite found this, and the documentation tells users to run one command per resource.
- Enforcing the values of NAT port and timeout settings; they are stored and returned.
- Applying a network's MTU to the dataplane; it is stored and returned.
- Server-side list `filter`: the parameter is ignored, `gcloud` filters client-side as well.

## Decisions

### 1. Custom resources

Four kinds in `gcpk8s.dev/v1alpha1`, all in the project namespace, with the same keep
annotations as the existing kinds:

| Kind | Object name | Spec | Status |
|---|---|---|---|
| `ComputeNetwork` | network name | id, description, autoCreateSubnetworks, routingMode, mtu | conditions, observedGeneration, backend name, `securityGroup`, `tagSecurityGroups` |
| `ComputeSubnetwork` | `<region>.<name>` | id, name, region, network, ipCidrRange, description, automatic | conditions, observedGeneration, backend name, gatewayAddress |
| `ComputeFirewall` | rule name | id, network, direction, priority, allowed, denied, ranges, tags, disabled, description | conditions, observedGeneration |
| `ComputeRouter` | `<region>.<name>` | id, name, region, network, description, bgp, nats | conditions, observedGeneration, per-NAT address |

The numeric `id` is drawn at random by the use case (63 bits) and immutable in the CRD schema.
Regional kinds prefix the object name with the region because Google names are unique per region
only; a dot cannot appear in a Google name, so the prefix is unambiguous.

*Alternative:* one `ComputeRouterNat` kind per NAT — rejected: the API models NATs as a field of
the router, patched as a whole, and the one-NAT-per-network rule makes a second kind pure
overhead.

### 2. Backend objects: names, ownership, cleanup

Kube-OVN kinds are cluster-scoped, so a namespaced resource cannot own them and their names are
global. Every backend object is named **`gcp-<first 12 hex digits of the owning custom
resource's UID>`** (with a suffix where one resource needs several). It is labelled with the
project, the kind and the UID of its owner, and annotated with the owner's namespace and name:
a regional object name can exceed what a label value holds. Consequences:

- Names are short and valid everywhere Kube-OVN reuses them (OVN port groups, provider strings).
- A resource created again under the same name gets new backend objects: nothing can inherit
  attachments or rules from its predecessor. This is the same class of defect the foundation's
  security review found on IAM members, avoided here by construction.
- Cleanup is a **finalizer** on each custom resource; project deletion works through the
  namespace deletion already in place, each finalizer removing its backend objects first.
- Before creating a backend object the reconciler checks that an existing object of that name
  carries its own UID label; otherwise the resource is marked failed and nothing is adopted.
- An existing backend object is changed by a **merge patch of the fields that differ**, never
  replaced. The mirrored types hold only part of each kind, and Kube-OVN writes fields of its own
  into these objects (it rewrites a subnet's excluded addresses, records the address of an
  `IptablesEIP` in its spec): a full update would erase them, and the two controllers would
  rewrite each other without end. Found in review against the Kube-OVN source; the simulator now
  rewrites subnets the way Kube-OVN does, and a test checks that objects stop changing.

Mapping:

| Platform resource | Backend objects |
|---|---|
| `ComputeNetwork` | `Vpc`; base `SecurityGroup`; one `SecurityGroup` per tag used in the network's rules |
| `ComputeSubnetwork` | `Subnet` (in the network's `Vpc`, gateway = first address, provider `<nad>.<namespace>.ovn`); `NetworkAttachmentDefinition` of the same name in the project namespace |
| `ComputeFirewall` | none of its own: rules inside the network's security groups |
| `ComputeRouter` with a NAT | `VpcNatGateway`, `IptablesEIP`, one `IptablesSnatRule` per covered range; a default static route on the `Vpc` |

The third-party kinds are **mirrored as minimal Go types** (only the fields used) in
`internal/infrastructure/kube/apis/kubeovn` and `.../apis/nad`. *Alternative:* importing the
Kube-OVN module — rejected: it pulls in the whole CNI and its OVN bindings for a dozen fields.
*Alternative:* `unstructured` — rejected: no compile-time check on the fields the reconcilers
rely on. The upstream CRD manifests of one pinned Kube-OVN release and of the
`NetworkAttachmentDefinition` are vendored under `test/crds/` for `envtest`; the pin is the
newest stable Kube-OVN release that documents non-primary mode, and CI installs that same
version.

### 3. Operations

`operation.Ref` gains `Generation` and the verb `update`; `Snapshot` gains
`ObservedGeneration`. An update is done when the target exists with the same UID, its observed
generation has reached the reference's generation and it is ready; a failure condition observed
at or after that generation ends it with an error. The existing create and delete rules are
unchanged, so Resource Manager is unaffected.

Compute renders the same reference differently: `name` is `operation-<encoded ref>`, `id` a
number derived from it, `status` `RUNNING` or `DONE`, `targetLink` and scope from the reference.
Polling requires the read permission of the target kind. `wait` re-derives the state every
500 ms for up to 20 seconds, then answers with what it has; `gcloud` calls `wait` in a tight
loop, so an immediate answer would turn every command into a busy loop on the gateway.

The stateless model cannot report a failed delete, so **deletes that could fail are refused
synchronously**: the use case checks dependents (subnetworks, firewall rules, routers, NAT
coverage, attached addresses) and answers `resourceInUseByAnotherResource` before deleting
anything. A check-then-delete race is caught by the finalizer, which keeps the resource until its
dependents are gone.

*Alternative:* an `Operation` custom resource — still rejected: nothing here needs history, and
synchronous refusal covers the failure the foundation was worried about.

### 4. Regions, zones and configuration

The gateway and the controller take one **configuration file** (`--config`, a ConfigMap rendered
by the chart): regions with zones and `autoSubnetCidr`, reserved ranges, whether the network
backend is enabled, and the external subnet name. It is parsed once into a domain value
(`compute.Topology`) that validates it; the chart validates the same rules at render time with
`fail`. `--external-url` and `--namespace` stay flags. *Alternative:* more flags — rejected: a
list of regions with nested fields does not fit flags.

With the backend disabled the wiring gives the Compute use cases a store that answers
`UNIMPLEMENTED` for the four networking kinds, and the manager does not register their
reconcilers, so the controller never watches kinds that do not exist. With the backend enabled
and its CRDs missing, the controller refuses to start with an error that names them: it never
becomes ready, and its log says why.

### 5. Networks and subnetworks

- The network reconciler creates the `Vpc` and the base security group, and for auto mode one
  `ComputeSubnetwork` per region (`automatic: true`, owned by the network, so deleted with it).
  A network is ready when the `Vpc` is, the base security group is synced and, in auto mode, the
  automatic subnetworks exist.
- The subnetwork reconciler creates the `NetworkAttachmentDefinition` and the `Subnet`, excluding
  from allocation the gateway and the last two addresses of the range, as Google reserves them.
  The second-to-last address is the one a NAT gateway takes (decision 7).
- Range rules (format, size, overlap inside the network, overlap with reserved ranges) are
  domain functions on `netip.Prefix`. Kube-OVN also refuses overlaps inside a `Vpc`, which
  catches two concurrent inserts: the loser's operation ends with an error.

### 6. Firewall rules as security groups

One reconciliation unit **per network**: any change to a firewall rule of a network recomputes
all of that network's security groups from all of its rules. This is required because ranks
(below) depend on the whole rule set.

- **Base group**: every port of the network joins it. It holds the rules without target tags
  and, at priority 200, the implied allow-all egress; Kube-OVN drops whatever no rule allows,
  which is the implied deny ingress.
- **Tag groups**: one per tag appearing as a target or a source in the network. A rule with
  target tags goes into those groups; a source tag becomes a rule whose remote is that tag's
  group. Ports join the groups of their instance's tags.
- **Priority ranks**: the distinct Google priorities of a network, sorted, are numbered from 1;
  priority *n* gets rank `2n-1` for its deny rules and `2n` for its allow rules, which makes deny
  win a tie. Ranks 1 to 198 give 99 distinct priorities; 199 is unused, 200 is the implied
  egress. The 99-priority limit is checked in the use case at write time.
- **Expansion**: one security group rule per protocol and port range, per address range or
  source group, per direction.
- A firewall rule is in force, and its operation done, when every security group of its network
  has applied the rules written to it. A security group reports a checksum of what it applied
  but not which version of its spec that was, so the reconciler keeps notes on the group: the
  hash of the rules it wrote and what the group reported just before; the report it last saw and
  since when; the hash and report it last declared in force. Rules are in force once the group
  reports success with a report that differs from the one before the write **and has stayed
  unchanged for a settle time** (3 seconds), which tells the report of this write from that of an
  earlier one still being applied; or at once when hash and report are those last declared in
  force, which covers rules brought back to an earlier state. A group that reports a failed sync
  for a minute fails the rules of its network. *Alternative:* computing the checksum Kube-OVN
  will report — rejected: it depends on the exact layout of Kube-OVN's own rule type.
- The limits the API checks before writing (priorities, tags, rules per group, one NAT per
  network) are checked again by the reconcilers: two calls made at once can both pass the API's
  check. The reconciler keeps the oldest resources and fails the later ones, so nothing past a
  limit reaches the backend.

Contract for Compute: `ComputeNetwork.status.securityGroup` and
`status.tagSecurityGroups[<tag>]` name the groups a port must join; a tag with no rule has no
group and needs none. `ComputeSubnetwork.status` names the attachment.

*Alternative:* subnet ACLs — rejected: they cannot express tags. *Alternative:* one security
group per firewall rule — rejected: priorities must be ranked across the rules that apply to one
port, and a port would need one group per rule.

### 7. Cloud NAT

A router without NAT has no backend object. A NAT creates, in order: a `VpcNatGateway` attached
to one covered subnetwork (the first by name) with `lanIp` set to that subnetwork's
second-to-last address and the configured external subnet; an `IptablesEIP`; one
`IptablesSnatRule` per covered subnetwork range; and a default static route on the `Vpc`
pointing at the `lanIp`, which is what makes the other subnetworks reach the gateway. The route
is written by the router reconciler into a field the network reconciler leaves alone. The router
records the `lanIp` in its status and only ever removes the route that points at it.

A default route alone would also carry out, without NAT, the traffic of subnetworks the NAT
does not cover. When there are such subnetworks the router adds policies to the `Vpc`: traffic
to any range of the network is allowed first, then traffic from an uncovered range is dropped.

There is one logical router per `Vpc`, hence one default route, hence **one NAT per network**.
Google allows one per region; with one region per installation, the usual case, the two agree.
`ALL_SUBNETWORKS_ALL_IP_RANGES` is recomputed whenever a subnetwork of the network changes.

A NAT that covers no subnetwork yet has nothing to give outbound access to: the router is ready
without a gateway, which comes with the first covered subnetwork. NAT settings the platform does
not interpret, logging configuration included, are returned exactly as written and never
invented: Terraform reads an unexpected block as drift.

A missing external subnet, or one without a free address, is a failure condition on the router
and ends the operation with `FAILED_PRECONDITION`. `getRouterStatus` reads the allocated address
from the `IptablesEIP`.

*Alternative:* Kube-OVN's OVN-native NAT (`OvnEip`, `OvnSnatRule`) — rejected for now: it needs
the default VPC's external gateway setup, which non-primary mode does not have.

### 8. HTTP adapter and IAM

`internal/infrastructure/httpapi/computev1` follows `crmv1`: a matcher on path segments, one
file per collection. It owns the Compute conventions (list envelope, `maxResults`, reference
parsing and `selfLink` building, `errors[]` with reasons, operation rendering), none of which
leak into the shared `httpapi` package; `Paginate` gains only the name of its size parameter.

Permissions are added to `internal/domain/iam/roles.go` (networks, subnetworks, firewalls,
routers, regions, zones, global and regional operations; `updatePolicy` and `use` where Google
has them). `owner`, `editor` and `viewer` pick them up through their existing patterns; the three
networking roles are explicit lists.

### 9. Verification

Three tiers, each catching what the previous cannot:

1. **Unit and `envtest`**: domain rules (ranges, ranks, expansion, operation derivation) are
   table-driven; reconcilers run against `envtest` with the vendored CRDs.
2. **Wire compatibility** (`make e2e-local`): `run.sh` gains a Compute section driving `gcloud
   compute networks | subnets | firewall-rules | routers | routers nats` and Terraform
   (`google_compute_network`, `_subnetwork`, `_firewall`, `_router`, `_router_nat`). No Kube-OVN
   runs there, so `kubetest` gains a **backend simulator**, in the spirit of the existing
   namespace finalizer: it marks the mirrored Kube-OVN objects ready and synced. The suite still
   fails on any unmatched route. The networking part of the section runs when `run.sh` is told
   the backend is enabled; otherwise it asserts regions, zones and the `UNIMPLEMENTED` answer,
   which is what the existing `kind` job, installed with default values, exercises.
3. **Dataplane** (new CI job `network`): `kind` with its stock CNI, Multus, Kube-OVN in
   non-primary mode, an external subnet on the `kind` Docker network, the chart with the backend
   enabled. `test/e2e/network/run.sh` creates the resources with `gcloud`, starts unprivileged
   probe pods (an HTTP server and clients) attached through the published attachment and security
   group names, and asserts each dataplane scenario of the specs: implied deny, allow, deny
   precedence, disabled rule, target and source tags, isolation with overlapping ranges, routing
   between subnetworks, NAT egress with the expected source address, no egress without NAT.

Probes use TCP, not `ping`, so they run without added capabilities.

## Risks / Trade-offs

- [Security groups may behave differently on Multus-attached interfaces than on primary ones:
  annotation name, port security] → the dataplane job is the check; the exact annotations are
  recorded in the contract of decision 6 once proven there, before anything else builds on them.
- [A statically assigned `lanIp` inside the excluded addresses may be refused by Kube-OVN] →
  first NAT task verifies it; fallback is to leave that address out of the exclusions and reserve
  it with a Kube-OVN `IP` object.
- [macvlan on a `kind` node may not pass traffic on a hosted CI runner] → the NAT probes target a
  container on the same Docker network; if the runner blocks it, the NAT dataplane scenarios run
  only on the target cluster and the tasks record that as an open gap, not as passed.
- [The dataplane job adds minutes and third-party image pulls to CI] → its own job, in parallel
  with the others; images pinned by version.
- [99 distinct priorities per network] → refused with a clear message at write time; documented.
- [Multus does not isolate namespaces by default: a pod elsewhere could name a project's
  attachment] → tenants have no cluster access, only the API; documented for operators, with the
  Multus `namespaceIsolation` option named as hardening.
- [Finalizers need the controller running; a project deleted while it is down stays
  `Terminating`] → same property as the foundation's project finalizer; nothing is leaked.
- [Mirrored types drift from Kube-OVN upstream] → only stable `v1` fields are mirrored; the
  vendored CRDs are the pinned version, and `envtest` rejects a field the CRD does not define.
- [A subnetwork range overlapping the cluster's pod or service range breaks routing inside
  attached pods] → reserved ranges in configuration; the default is empty, and `docs/install.md`
  tells operators to set both.
- [One tenant exhausts what all share: controller memory through an oversized firewall rule, the
  external address pool, the API server through `wait`] → size limits on rules checked before
  they are stored and mirrored in the CRD schema; per-project quotas; `wait` spaces its looks
  further apart and holds at most eight calls per caller. A rate limit on the gateway as a whole
  remains to be done. Found in security review.
- [Pods created by someone with cluster access escape the firewall, which binds through pod
  annotations] → documented with the admission policy that closes it; the instance controller of
  the Compute change must write those annotations itself and nothing else may.
- [Stored-but-not-enforced NAT settings and MTU read as if they worked] → listed as differences
  in `docs/services/compute-networking.md`.

## Migration Plan

Additive. Existing installations upgrade with the backend disabled and see only the new
`/compute/` endpoint serving regions and zones. Enabling the backend later is a values change. Before
disabling it again the operator deletes the networking resources, as documented: with the
backend off their finalizers would never run. Rollback is a chart rollback; the four new CRDs
are kept by their annotations and can be deleted by hand.

## Open Questions

- Whether the dataplane job should also run on a schedule against Kube-OVN's newest release, to
  catch upstream changes early. It does not affect this change.
