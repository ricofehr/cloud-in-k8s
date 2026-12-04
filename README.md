# gcp-in-k8s

A private cloud that speaks the **Google Cloud API** on top of a Kubernetes cluster. Point
`gcloud` or the Terraform Google provider at it with endpoint overrides and they work
unmodified; behind the API, resources become Kubernetes objects.

**Status: foundation.** Projects, IAM and authentication are implemented. Compute Engine,
VPC, Cloud SQL, Cloud Run, Pub/Sub, load balancers and Certificate Manager are on the
[roadmap](#roadmap).

## How it works

```
 gcloud / terraform-provider-google          (endpoint overrides)
              |  REST, Google paths and JSON shapes
              v
 +--------------------------------------------------+
 | gateway        /token                            |
 |                /iam/v1/...                       |
 |                /cloudresourcemanager/v1/...      |
 |  authenticate -> authorize (IAM) -> use case     |
 +--------------------------------------------------+
              |  custom resources (the only datastore)
              v
 +--------------------------------------------------+
 | controller     Project -> namespace gcp-<id>     |
 |                         + initial IAM policy     |
 +--------------------------------------------------+
```

- One binary, three commands: `gateway`, `controller`, `bootstrap`.
- State lives in four custom resources (`Project`, `IAMServiceAccount`,
  `IAMServiceAccountKey`, `IAMPolicy`, group `gcpk8s.dev`). No database.
- A Google project is a Kubernetes namespace.
- Callers authenticate with ordinary service account key files whose `token_uri` points at
  the platform. See [docs/authentication.md](docs/authentication.md).

Supported APIs and their differences from Google Cloud:
[IAM](docs/services/iam.md), [Resource Manager](docs/services/resource-manager.md).

## Quick start on kind

```sh
docker build -t gcp-in-k8s:dev .
kind create cluster
kind load docker-image gcp-in-k8s:dev

helm install gcp-in-k8s deploy/chart/gcp-in-k8s \
  --namespace gcp-in-k8s --create-namespace \
  --set image.repository=gcp-in-k8s --set image.tag=dev --set image.pullPolicy=Never \
  --set gateway.externalURL=http://127.0.0.1:8080 \
  --wait

kubectl -n gcp-in-k8s get secret gcp-in-k8s-admin-key \
  -o jsonpath='{.data.key\.json}' | base64 --decode > admin.json
kubectl -n gcp-in-k8s port-forward service/gcp-in-k8s-gateway 8080:80 &
```

For a real cluster, see [docs/install.md](docs/install.md).

## Use it with gcloud and Terraform

`gcloud`, in a configuration of its own so your Google accounts are left alone:

```sh
export CLOUDSDK_CONFIG="$PWD/.gcloud"
export CLOUDSDK_API_ENDPOINT_OVERRIDES_IAM=http://127.0.0.1:8080/iam/
export CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDRESOURCEMANAGER=http://127.0.0.1:8080/cloudresourcemanager/

gcloud auth activate-service-account --key-file=admin.json
gcloud projects create demo-project --no-enable-cloud-apis
gcloud iam service-accounts create builder --project=demo-project
gcloud projects add-iam-policy-binding demo-project --role=roles/owner --condition=None \
  --member=serviceAccount:builder@demo-project.iam.gserviceaccount.com
gcloud iam service-accounts keys create builder.json \
  --iam-account=builder@demo-project.iam.gserviceaccount.com
```

Terraform:

```hcl
provider "google" {
  credentials = file("builder.json")
  project     = "demo-project"

  # Provider 7.x sends service account calls through the "beta" setting: set both.
  iam_custom_endpoint              = "http://127.0.0.1:8080/iam/v1/"
  iam_beta_custom_endpoint         = "http://127.0.0.1:8080/iam/v1/"
  resource_manager_custom_endpoint = "http://127.0.0.1:8080/cloudresourcemanager/v1/"
}

resource "google_service_account" "app" {
  account_id = "my-app"
}

resource "google_project_iam_member" "app_viewer" {
  project = "demo-project"
  role    = "roles/viewer"
  member  = google_service_account.app.member
}
```

These are the commands the end-to-end suite runs; see [`test/e2e/run.sh`](test/e2e/run.sh).

## Development

Requirements: Go, `golangci-lint`, Helm, `kubeconform`; for the end-to-end suite also
`gcloud` and Terraform (or OpenTofu with `TF_BIN=tofu`).

```sh
make tools        # code generators and the test API server binaries
make lint         # go vet + golangci-lint, including the layering rules
make test         # unit and integration tests against a local test API server
make chart-lint   # helm lint + schema validation of the rendered manifests
make e2e-local    # real gcloud and Terraform against an in-process gateway, no cluster needed
make generate     # after changing the custom resource types
```

The code follows Clean Architecture, and the linter enforces the direction of dependencies:

```
internal/domain/          the model: no dependency outside the standard library
internal/application/     use cases and the ports they need
internal/infrastructure/  adapters: HTTP API, Kubernetes stores and controllers, tokens
internal/wiring/          the composition root
```

Adding a Google service means: its model in `domain`, its use cases in `application`, one
handler package in `infrastructure/httpapi`, its resources and reconciler in
`infrastructure/kube`, and one line in `wiring`.

## Roadmap

| Service | Backing |
|---|---|
| Compute Engine and Images | KubeVirt and CDI; micro and small machine types; Debian and Ubuntu images |
| VPC and firewall rules | Kube-OVN networks through Multus; firewall rules as OVN ACLs |
| Cloud SQL | CloudNativePG, PostgreSQL only |
| Cloud Run | Deployment, Service and HTTPRoute |
| Pub/Sub | NATS JetStream |
| Load balancers and Certificate Manager | `LoadBalancer` Services and Gateway API; cert-manager |

Changes are specified with [OpenSpec](https://github.com/Fission-AI/OpenSpec) under
[`openspec/`](openspec/).
