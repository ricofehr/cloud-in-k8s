# Installation

## Requirements

- Kubernetes 1.30 or later and Helm.
- A hostname for the gateway, and a way to expose it: an Ingress controller or a Gateway API
  implementation. TLS is strongly recommended; with cert-manager the chart can request the
  certificate.

## Install

```sh
helm install gcp-in-k8s deploy/chart/gcp-in-k8s \
  --namespace gcp-in-k8s --create-namespace \
  --set gateway.externalURL=https://cloud.example.com \
  --set exposure.type=ingress \
  --set exposure.ingress.className=example \
  --set exposure.ingress.tls.clusterIssuer=example-issuer \
  --wait
```

The chart installs eight CustomResourceDefinitions (group `gcpk8s.dev`), the gateway, the
controller, a bootstrap Job and a ConfigMap holding the installation's configuration.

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
| `bootstrap.enabled` | `true` | Create the platform administrator after install. |
| `compute.regions` | `us-central1` with zone `us-central1-a` and `autoSubnetCidr` `10.128.0.0/20` | Regions and zones the Compute API exposes. They are names: every zone is this cluster. A zone is named `<region>-<suffix>`; `autoSubnetCidr` is the range an auto mode network gets in the region. |
| `compute.reservedRanges` | `[]` | Ranges no subnetwork may overlap. Required with the network backend. |
| `compute.quotas` | 15 networks, 100 subnetworks, 200 firewall rules, 10 routers | How many resources of each kind one project may hold. |
| `networkBackend.enabled` | `false` | Back networks, subnetworks, firewall rules and Cloud NAT with Kube-OVN and Multus. See [Network backend](#network-backend). |
| `networkBackend.externalSubnet` | `""` | Kube-OVN Subnet that Cloud NAT takes its addresses from. Empty: no Cloud NAT. |

The chart refuses to render a configuration with no region, a region or zone listed twice, an
invalid or overlapping range, or the network backend enabled without reserved ranges.

`gateway.externalURL` must not change after the first key file is handed out: existing key
files would point at the old token endpoint.

An example Argo CD Application is in [`deploy/argocd/application.yaml`](../deploy/argocd/application.yaml).

## The administrator key

The bootstrap Job creates the system project `platform-system`, the service account
`platform-admin@platform-system.iam.gserviceaccount.com` with platform-wide owner and project
creator rights, and one key, delivered once as a Secret:

```sh
kubectl -n gcp-in-k8s get secret gcp-in-k8s-admin-key \
  -o jsonpath='{.data.key\.json}' | base64 --decode > admin.json
```

Upgrades run the Job again; it never creates a second key while that Secret exists. Once you
have stored the key file safely you may delete the Secret's content from the cluster, but keep
the Secret object itself, or the next upgrade issues a new key.

If the key is lost: delete the `IAMServiceAccountKey` objects in namespace
`gcp-platform-system`, delete the Secret, and run `helm upgrade` to get a fresh one.

## Network backend

Without a network backend the platform serves projects, IAM, regions and zones, and answers
`501 UNIMPLEMENTED` on networks, subnetworks, firewall rules and routers. To serve them, the
cluster must run, before `networkBackend.enabled` is set:

- **Multus**, so that pods can have more than one interface.
- **Kube-OVN in non-primary mode** (`cni.nonPrimaryCNI=true` in its chart), next to the
  cluster's own CNI, which keeps the pod network. The platform is tested against Kube-OVN
  `v1.17.2`.
- For **Cloud NAT**, optional: Kube-OVN's VPC NAT gateway enabled, and an **external network**,
  that is a Kube-OVN `Subnet` with free addresses that can reach outside the cluster, attached
  through a `NetworkAttachmentDefinition` (Kube-OVN documents this as the external network of
  a VPC gateway). Its name goes in `networkBackend.externalSubnet`. The attachment must be
  **without an `ipam` section**: the platform creates its NAT gateways without a default
  address (`noDefaultEIP`), and Kube-OVN leaves such a gateway in `ContainerCreating` when the
  attachment asks it for one.

Installing these is the job of whatever provisions the cluster, not of this chart. If the
backend is enabled on a cluster that lacks its kinds, the controller refuses to start and its
log names them.

Then:

```sh
helm upgrade gcp-in-k8s deploy/chart/gcp-in-k8s --namespace gcp-in-k8s --reuse-values \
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

If project networks must be closed to other users of the cluster, restrict, with an admission
policy, who may set the `k8s.v1.cni.cncf.io/networks` annotation to an attachment of a `gcp-*`
namespace or set those two annotations. Multus `namespaceIsolation` closes the first gap too,
but **it is not compatible with Cloud NAT**: a NAT gateway pod runs in Kube-OVN's namespace and
attaches to the subnetwork of a project, which is a cross-namespace attachment that
`namespaceIsolation` refuses. Turn it on only on an installation without Cloud NAT. For the same
reason, an admission policy on those annotations must let through the pods of Kube-OVN's NAT
gateways (`vpc-nat-gw-*`, in Kube-OVN's namespace).

**NAT gateways created before the attachment was named.** Up to and including the first release
with Cloud NAT, the platform did not tell Kube-OVN through which attachment a NAT gateway joins
its subnetwork, and next to another CNI such a gateway never became ready. Kube-OVN does not
rebuild a gateway when only that annotation changes: after upgrading, delete the StatefulSet
`vpc-nat-gw-<name>` of each such gateway in Kube-OVN's namespace, and Kube-OVN recreates it with
the attachment.

**Disabling the backend again.** Delete the networks, subnetworks, firewall rules and routers of
every project first. With the backend off nothing releases them, and their projects could no
longer be deleted.

What the API does and how it differs from Google Cloud is in
[services/compute-networking.md](services/compute-networking.md).

## Using it

See the [README](../README.md#provision-services-with-gcloud) for the client configuration and
a `gcloud` example for every service. The gateway lists its own REST methods at `/openapi.json`
and renders them at `/swagger`; [DEEP.md](../DEEP.md) explains how the platform is built.

## What runs with which rights

| Component | Cluster access |
|---|---|
| gateway | reads and writes the platform's custom resources in every namespace (the networking ones only with the network backend); creates and reads its signing-key Secret |
| controller | reads Projects; creates and deletes namespaces (it only deletes a namespace it owns); creates each project's initial IAM policy. With the network backend: reads the networking resources, and creates, updates and deletes Kube-OVN objects and Multus attachments (it only changes those it made) |
| bootstrap | creates the system project, the administrator account, its key and the admin Secret |

All pods run as non-root with a read-only root filesystem and satisfy the `restricted` Pod
Security Standard.

## Uninstall

```sh
helm uninstall gcp-in-k8s --namespace gcp-in-k8s
```

The CustomResourceDefinitions are kept on purpose, and with them every project, account, key
and policy: they carry `helm.sh/resource-policy: keep` for Helm and
`argocd.argoproj.io/sync-options: Delete=false,Prune=false` for Argo CD, so deleting the
release or the Application does not delete them. To remove everything:

```sh
kubectl delete projects.gcpk8s.dev --all        # removes every gcp-* namespace
kubectl delete crd projects.gcpk8s.dev iamserviceaccounts.gcpk8s.dev \
  iamserviceaccountkeys.gcpk8s.dev iampolicies.gcpk8s.dev computenetworks.gcpk8s.dev \
  computesubnetworks.gcpk8s.dev computefirewalls.gcpk8s.dev computerouters.gcpk8s.dev
kubectl delete namespace gcp-in-k8s
```

Delete the projects **before** uninstalling the chart: the controller is what removes their
namespaces and, with the network backend, what they hold in Kube-OVN.

## Prerequisites for the services to come

This release provides projects, IAM, authentication and networking. The next services rely on
operators that the cluster must already run; installing them is the job of whatever provisions
the cluster, not of this chart:

| Service | Needs |
|---|---|
| Compute Engine, Images | KubeVirt and CDI, hardware virtualization on the worker nodes, a default block StorageClass |
| Cloud SQL | CloudNativePG |
| Pub/Sub | NATS with JetStream |
| Load balancers | a `LoadBalancer` implementation (for example Cilium LB-IPAM with L2 announcements) and Gateway API |
| Certificate Manager | cert-manager |
