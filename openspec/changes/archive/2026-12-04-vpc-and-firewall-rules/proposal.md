# Proposal

## Why

The foundation serves projects, IAM and authentication; nothing a workload can run on yet. Compute
Engine is the next service on the roadmap, and every instance needs a network interface, so
building instances first would mean inventing a throwaway network on the cluster's pod network.
Building VPC first gives Compute real, isolated networks to land on from its first day, and lays
the parts of the Compute API that every later Compute resource shares.

## What Changes

- A new **`compute` service** on the gateway (`/compute/v1/...`), with the conventions of the
  Compute API: numeric ids, `selfLink`, `kind`, `maxResults` pagination and Compute-style errors.
- Read-only **regions and zones**, named in chart values (default `us-central1` with
  `us-central1-a`). Every zone maps to the same cluster.
- **Global and regional operations** in the Compute `Operation` shape, with `get` and `wait`,
  still derived from resource state rather than stored.
- **VPC networks**: insert, get, list, delete; custom and auto subnet mode. A new project has no
  `default` network.
- **Subnetworks**: insert, get, list, aggregated list, delete. Networks of different projects, and
  different networks of one project, may use overlapping ranges.
- **Firewall rules**: insert, get, list, patch, update, delete; ingress and egress, allow and
  deny, priorities, source and destination ranges, source and target tags. Rules are translated
  now and bind to instances when Compute arrives.
- **Cloud Router with Cloud NAT**: routers insert, get, list, patch, update, delete, with NAT
  configurations giving a network outbound access through an automatically allocated address.
- Backing: Kube-OVN in non-primary mode through Multus — one Kube-OVN `Vpc` per network, one
  `Subnet` and `NetworkAttachmentDefinition` per subnetwork, `SecurityGroup`s for firewall rules,
  a `VpcNatGateway` with an address and source-NAT rules for Cloud NAT.
- The network backend is **optional per installation** (chart value, off by default): without it
  the platform installs and serves everything else, and network calls answer `UNIMPLEMENTED`.
- New predefined roles `roles/compute.networkAdmin`, `roles/compute.securityAdmin` and
  `roles/compute.networkViewer`; `owner`, `editor` and `viewer` gain the new permissions.
- Verification: the real `gcloud` and Terraform against a simulated backend locally and in the
  existing CI job, plus a new CI job that installs Kube-OVN and Multus on `kind` and proves
  reachability, isolation, firewall enforcement and NAT with probe pods.

Out of scope, each a later change or a documented difference: instances and images (next change,
which binds firewall tags to instance ports); VPC peering, Shared VPC and cross-project
references; custom routes, BGP, VPN and Interconnect; IPv6; secondary ranges and range expansion;
Private Google Access; flow and firewall logs; firewall policies and service-account targets;
reserved and manually assigned NAT addresses; switching a network from auto to custom mode;
installing Kube-OVN, Multus or the external network on the target cluster.

## Capabilities

### New Capabilities

- `compute-core`: what every Compute resource shares — the regions and zones the platform
  exposes, resource representation and references, list and error conventions.
- `vpc-networks`: VPC networks and their subnetworks, and the isolation a network provides.
- `firewall-rules`: firewall rules of a network and the traffic they admit or refuse.
- `cloud-nat`: Cloud Routers and the NAT configurations that give a network outbound access.

### Modified Capabilities

- `operations`: an operation takes the shape of the API it belongs to, which for Compute means
  `status` instead of `done` and a link to the target instead of an embedded resource; operations
  can also track an update and be waited on.
- `iam`: the predefined role catalogue gains the three Compute networking roles.
- `platform-delivery`: the network backend is optional, and the chart carries the region, zone
  and external network configuration.

## Impact

- Branch: `feat/vpc-and-firewall-rules`.
- New code: `internal/domain/compute/`, `internal/application/compute/`,
  `internal/infrastructure/httpapi/computev1/`, new kinds in
  `internal/infrastructure/kube/apis/v1alpha1/`, minimal typed mirrors of the Kube-OVN and
  `NetworkAttachmentDefinition` kinds, new stores and reconcilers, `test/crds/` (pinned
  third-party CRDs for tests), `test/e2e/network/` (probe suite).
- Changed code: `internal/domain/operation/`, `internal/domain/iam/roles.go`,
  `internal/wiring/`, `cmd/gcp-in-k8s/`, `internal/infrastructure/kube/controller/manager.go`,
  `internal/infrastructure/kube/kubetest/`, `test/e2e/run.sh`, `test/e2e/terraform/`,
  `test/e2e/local_test.go`, the Helm chart (four CRDs, RBAC, values), `.github/workflows/ci.yml`,
  `Makefile`, `README.md`, `docs/install.md`, new `docs/services/compute-networking.md`.
- No new Go module dependency: the third-party kinds are mirrored with only the fields used.
- Cluster footprint once the backend is enabled: four more CustomResourceDefinitions; per
  network one cluster-scoped Kube-OVN `Vpc` and its `SecurityGroup`s; per subnetwork one `Subnet`
  and one `NetworkAttachmentDefinition`; per NAT one gateway pod, one external address and its
  rules. The controller gains access rights on those kinds only when the backend is enabled.
- Cluster prerequisites, owned by the repository that provisions the cluster: Kube-OVN in
  non-primary mode, Multus, and for Cloud NAT an external network with free addresses.
- Deploying to the target cluster is not part of this change.
