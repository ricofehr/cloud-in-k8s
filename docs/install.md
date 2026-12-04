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

The chart installs four CustomResourceDefinitions (group `gcpk8s.dev`), the gateway, the
controller, and a bootstrap Job.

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

## Using it

See the [README](../README.md#use-it-with-gcloud-and-terraform) for the client configuration.

## What runs with which rights

| Component | Cluster access |
|---|---|
| gateway | reads and writes the platform's custom resources in every namespace; creates and reads its signing-key Secret |
| controller | reads Projects; creates and deletes namespaces (it only deletes a namespace it owns); creates each project's initial IAM policy |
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
  iamserviceaccountkeys.gcpk8s.dev iampolicies.gcpk8s.dev
kubectl delete namespace gcp-in-k8s
```

Delete the projects **before** uninstalling the chart: the controller is what removes their
namespaces.

## Prerequisites for the services to come

This release provides projects, IAM and authentication only. The next services rely on
operators that the cluster must already run; installing them is the job of whatever provisions
the cluster, not of this chart:

| Service | Needs |
|---|---|
| Compute Engine, Images | KubeVirt and CDI, hardware virtualization on the worker nodes, a default block StorageClass |
| VPC, firewall rules | Multus and Kube-OVN as a secondary network |
| Cloud SQL | CloudNativePG |
| Pub/Sub | NATS with JetStream |
| Load balancers | a `LoadBalancer` implementation (for example Cilium LB-IPAM with L2 announcements) and Gateway API |
| Certificate Manager | cert-manager |
