# Proposal

## Why

The repository aims at a private cloud that speaks the Google Cloud API on top of a Kubernetes
cluster, so the usual tooling (`gcloud`, `terraform-provider-google`) drives workloads that
actually run on KubeVirt, CloudNativePG, cert-manager and friends. Every planned service
(Compute Engine, Cloud Run, Pub/Sub, Cloud SQL, VPC, load balancers, Certificate Manager) needs
the same base first: an API front door that looks like Google's, credentials that the standard
clients accept, projects to hold resources, and IAM to authorize calls. This change builds that
base and nothing else, so each service can then land as its own reviewable change.

## What Changes

- New Go module laid out along Clean Architecture (domain, application, infrastructure).
- A single **API gateway** serving Google-compatible REST paths and JSON shapes under one
  hostname, one path prefix per Google service, with Google-style errors and pagination.
- **Long-running operations** in the Google `Operation` shape, derived from resource status.
- **Authentication** with service-account key files whose `token_uri` points at the platform
  (OAuth 2.0 JWT-bearer grant), plus self-signed service-account JWTs. Google user login is out
  of scope.
- **Resource Manager** projects (the `cloudresourcemanager` v1 surface that `gcloud` and the
  Terraform provider call): one project maps to one isolated Kubernetes namespace.
- **IAM** (`iam` v1 subset): service accounts, service-account keys, a read-only catalogue of
  predefined roles, project IAM policies, `testIamPermissions`, and enforcement of permissions
  on every gateway call.
- Custom resources as the only datastore, reconciled by controllers.
- **Delivery**: a Helm chart for the platform's own components, an example Argo CD Application,
  CI (format, lint, tests, chart lint, image build) and an end-to-end suite that runs the real
  `gcloud` and Terraform against a throwaway cluster.

Out of scope, each a later change: Compute Engine and Images, VPC and firewall rules, Cloud SQL,
Cloud Run, Pub/Sub, load balancers and Certificate Manager; gRPC surfaces; custom IAM roles, IAM
conditions, folders and organizations; `cloudresourcemanager` v3; installing third-party
operators (KubeVirt, CDI, NATS, Kube-OVN, Multus), which belongs to the repository that
provisions the target cluster.

## Capabilities

### New Capabilities

- `api-gateway`: the Google-compatible REST front door — service routing, error and pagination
  conventions, and the rule that every call is authenticated and authorized.
- `operations`: long-running operations returned by mutating calls and polled by clients.
- `authentication`: how a caller proves a service-account identity and obtains access tokens.
- `iam`: service accounts, their keys, predefined roles, project IAM policies and permission
  enforcement.
- `resource-manager`: project lifecycle and the isolation boundary a project provides.
- `platform-delivery`: how the platform is installed, bootstrapped and checked for health on a
  cluster.

### Modified Capabilities

None — the repository has no specs yet.

## Impact

- Branch: `feat/platform-foundation`.
- New code: `cmd/`, `internal/`, `deploy/chart/`, `deploy/argocd/`, `test/e2e/`, `docs/`,
  `Makefile`, `Dockerfile`, `.golangci.yml`, `.github/workflows/ci.yml`; `README.md` rewritten.
- New dependencies: Go toolchain, `controller-runtime`/`client-go`, a JOSE/JWT library,
  `golangci-lint`, `setup-envtest`, Helm; in CI also `kind`, `gcloud` and Terraform.
- Cluster footprint once installed: four CustomResourceDefinitions, one Deployment for the
  gateway and one for the controllers, a signing-key Secret and a bootstrap-admin Secret, one
  namespace per project.
- Deploying to the target cluster is not part of this change: it needs a registry credential
  and a GitOps entry owned by the cluster operator (see `tasks.md`, workflow follow-up).
