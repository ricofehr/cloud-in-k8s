# Tasks

## 1. Toolchain and scaffold

- [x] 1.1 Install the Go toolchain, `golangci-lint`, Helm and `setup-envtest` on the development host; verify `go version`, `golangci-lint version`, `helm version` and `setup-envtest use` succeed
- [x] 1.2 Create `go.mod`, the directory layout of design decision 1 and `cmd/gcp-in-k8s/main.go` with empty `gateway`, `controller` and `bootstrap` subcommands; verify `go build ./...` succeeds and `gcp-in-k8s --help` lists the three subcommands
- [x] 1.3 Add `Makefile` targets `fmt`, `lint`, `test`, `generate`, `build`, `image`, `chart-lint`, `e2e` and `.golangci.yml` with a `depguard` rule forbidding `internal/domain` from importing `k8s.io`, `sigs.k8s.io` or `internal/infrastructure`; verify `make lint` passes and fails when such an import is added temporarily
- [x] 1.4 Add `.gitignore` and a multi-stage `Dockerfile` (distroless static, non-root); verify `make build` produces the binary (image build is verified in CI, group 9)

## 2. Domain

- [x] 2.1 Implement `internal/domain/apierror` (canonical statuses, HTTP mapping); verify unit tests cover every status used by the specs
- [x] 2.2 Implement `internal/domain/resourcemanager` (project id validation, project entity, lifecycle states); verify table-driven tests cover the valid and invalid ids of the `resource-manager` spec
- [x] 2.3 Implement `internal/domain/iam`: service account and key entities with id validation, the predefined role catalogue, policy with binding validation (unknown role, condition, member syntax, size cap) and the permission check; verify unit tests cover the enforcement, isolation and `testIamPermissions` scenarios of the `iam` spec
- [x] 2.4 Implement `internal/domain/operation` (name encoding and decoding, state derivation from a target snapshot); verify unit tests cover the four polling scenarios and a tampered name

## 3. Kubernetes datastore and controllers

- [x] 3.1 Define the `Project`, `IAMServiceAccount`, `IAMServiceAccountKey` and `IAMPolicy` types in `internal/infrastructure/kube/apis/v1alpha1` with validation markers; verify `make generate` produces deepcopy code and CRD manifests and leaves `git diff` empty on a second run
- [x] 3.2 Declare the repository ports in `internal/application` and implement them in `internal/infrastructure/kube/store`, including etag from `resourceVersion` and conflict mapping to `ABORTED`/`ALREADY_EXISTS`; verify envtest tests cover create, duplicate, stale-etag update and delete for each kind
- [x] 3.3 Implement the `Project` reconciler (namespace `gcp-<projectId>` with labels, project number allocation, default policy binding the creator to `roles/owner`, status conditions, finalizer-driven deletion); verify envtest tests show the namespace and policy appear and the namespace is deleted with the project
- [x] 3.4 Implement the `controller` subcommand (manager, leader election, health endpoints); verify an envtest-backed test starts it and `/readyz` returns 200

## 4. Authentication

- [x] 4.1 Implement `internal/infrastructure/token`: platform JWT signing and verification, service-account assertion and self-signed JWT verification; verify unit tests cover expiry, wrong audience, bad signature, unknown key id and lifetime over one hour
- [x] 4.2 Implement the auth use cases in `internal/application/auth` (exchange assertion for token, authenticate bearer credential with the key-exists and account-enabled re-check); verify tests cover the revocation scenarios and the identical error for unknown account, unknown key and bad signature
- [x] 4.3 Document the credential model in `docs/authentication.md` (key file format, token endpoint, both accepted bearer formats, revocation); verify the documented `curl` token exchange works against a locally run gateway once group 5 is done

## 5. Gateway core

- [x] 5.1 Implement `internal/infrastructure/httpapi`: service-prefix router, custom-verb splitting, Google error encoder, JSON decoding with `INVALID_ARGUMENT` mapping, pagination helper with opaque tokens, request logging with unmatched-route records; verify handler tests cover the `api-gateway` spec scenarios for routing, errors and pagination
- [x] 5.2 Add the authentication middleware and the `POST /token` endpoint; verify handler tests cover missing credential (401), valid token, and the `invalid_grant` responses
- [x] 5.3 Implement the `gateway` subcommand (cached client, signing-key loading, health endpoints reporting not-ready without the cluster API, graceful shutdown); verify an envtest-backed test obtains a token and gets 401 without one

## 6. Resource Manager API

- [x] 6.1 Implement the project use cases in `internal/application/resourcemanager` (create, get by id or number, list filtered by access, update, delete) with their permission checks; verify unit tests with fake ports cover the `resource-manager` spec scenarios
- [x] 6.2 Implement the `cloudresourcemanager` v1 handlers: projects create, get, list, update, delete, undelete (501), `getIamPolicy`, `setIamPolicy`, `testIamPermissions`, and `operations.get`; verify envtest-backed HTTP tests run create → poll operation → get → set policy → delete
- [x] 6.3 Document supported methods and deviations (immediate deletion, no folders or organizations) in `docs/services/resource-manager.md`; verify every documented method has a handler test

## 7. IAM API

- [x] 7.1 Implement the IAM use cases in `internal/application/iam` (service accounts, keys with the ten-key limit and one-time private key, role catalogue, policy read and write) with their permission checks; verify unit tests with fake ports cover the `iam` spec scenarios
- [x] 7.2 Implement the `iam` v1 handlers: service accounts create, get, list, patch, delete, enable, disable; keys create, get, list, delete; roles list and get; custom-role methods (501); verify envtest-backed HTTP tests cover each method plus the viewer-denied and cross-project scenarios
- [x] 7.3 Document supported methods, the role catalogue and deviations in `docs/services/iam.md`; verify the role table in the document is generated from, or tested against, the compiled catalogue

## 8. Delivery

- [x] 8.1 Implement the `bootstrap` subcommand per design decision 7; verify an envtest test runs it twice and finds one signing key, one admin account, one admin key and one admin Secret
- [x] 8.2 Write the Helm chart `deploy/chart/gcp-in-k8s` (CRDs with keep policy, two Deployments, per-component RBAC, bootstrap Job, Service, optional Ingress or HTTPRoute, restricted security contexts, probes); verify `helm lint` passes and `helm template` output validates with `kubeconform` for both exposure modes
- [x] 8.3 Add `deploy/argocd/application.yaml` with placeholder hostname values; verify it validates against the Argo CD Application schema and contains no environment-specific value
- [x] 8.4 Rewrite `README.md` (what it is, architecture sketch, quick start on `kind`, client configuration for `gcloud` and Terraform overrides, roadmap) and add `docs/install.md` (values, bootstrap Secret, uninstall procedure, prerequisites the cluster repository must provide for later services); verify the quick-start commands are the ones the e2e script runs

## 9. CI and end-to-end

- [x] 9.1 Write `test/e2e/run.sh` and `test/e2e/terraform/` taking a gateway URL and an admin key file: authenticate `gcloud`, create a project, service accounts, a key, bindings through `gcloud` and Terraform, assert a denied call, tear down, then fail on any unmatched-route log record; verify `shellcheck` and `terraform validate` pass
- [x] 9.2 Add `.github/workflows/ci.yml` with actions pinned by commit: format check, `golangci-lint`, `go test` with envtest, `helm lint`, then `kind` + chart install under the `restricted` Pod Security Standard + the e2e suite + an upgrade check, and image push to the repository's container registry on the default branch; verify with `actionlint` and by checking each pinned action's inputs
- [x] 9.3 Add every client call the e2e run reports as unmatched until the suite is clean; verify the CI e2e job passes with zero unmatched routes

## 10. Integration

- [x] 10.1 Run `make fmt lint test chart-lint` and `openspec validate platform-foundation --strict` from a clean checkout; verify all pass
- [x] 10.2 Scan the diff and the change folder for host names, private addresses, home paths and key prefixes; verify there is no match

## Workflow follow-up

- After the first push, watch the CI run on the pull request: it is the first execution of the chart on a real cluster (`kind`), and of the suite with HashiCorp Terraform rather than OpenTofu. Fix what it reports.
- Deploy to the target cluster after merge: add a pull credential for the container registry, a hostname and issuer in a values file owned by the operator, and the Argo CD Application to the GitOps repository; then run `test/e2e/run.sh` against it.
- Add KubeVirt, CDI, NATS, Kube-OVN and Multus to the repository that provisions the target cluster, ahead of the service changes that need them.
- Archive this change after merge (automatic through `openspec-archive.yml`).
