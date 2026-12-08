# Tasks

## 1. Module, binary and chart names

- [x] 1.1 `git mv cmd/gcp-in-k8s cmd/cloud-in-k8s` and `git mv deploy/chart/gcp-in-k8s deploy/chart/cloud-in-k8s`; verify `git status` shows renames only
- [x] 1.2 Replace `gcp-in-k8s` → `cloud-in-k8s` in every tracked file outside `openspec/changes/archive/` (go.mod, imports, `.golangci.yml`, Makefile, Dockerfile, chart, `deploy/argocd`, CI workflows, `test/`, README, `DEEP.md`, `docs/`); verify `go build ./...` and `git grep -n gcp-in-k8s -- ':!openspec/changes/archive'` returns nothing

## 2. API group and object name prefixes

- [x] 2.1 Replace `gcpk8s.dev` → `cloudk8s.dev` (`+groupName` marker, label/annotation/finalizer constants, `rbac.yaml`, `test/chart/validation.sh`, e2e scripts, docs); delete `templates/crds/gcpk8s.dev_*.yaml` and run `make generate`; verify the ten `cloudk8s.dev_*.yaml` CRDs exist and `git grep -n gcpk8s -- ':!openspec/changes/archive'` returns nothing
- [x] 2.2 Change `namespacePrefix`, `backendPrefix` and `imageVolumePrefix` to `cloud-` / `cloud-image-`, the `NAMESPACE="gcp-${PROJECT}"` lines in `test/e2e/{network,storage,instances}/run.sh`, `gcp-platform-system` in `.github/workflows/ci.yml` and `docs/install.md`, and every `gcp-` fixture in `_test.go` files (including the test `backendName` in `controller/compute_test.go`); verify `make test` passes
- [x] 2.3 Update the docs that describe object names (`docs/install.md`, `docs/services/*.md`, `DEEP.md`) and add a breaking-change note to `docs/install.md` (reinstall: uninstall, delete the `gcpk8s.dev` CRDs and the `gcp-*` namespaces); verify `git grep -niE '\bgcp-|gcpk8s' -- ':!openspec/changes/archive'` lists only that migration note

## 3. License and trademark notice

- [x] 3.1 Add the MIT `LICENSE` at the repository root (Copyright (c) 2026 Eric Fehr); verify the file matches the SPDX MIT text
- [x] 3.2 Add the README trademark notice (not affiliated with or endorsed by Google; Google Cloud, GCP and Compute Engine are trademarks of Google LLC) and a License section pointing to `LICENSE`; verify both render in the README

## 4. Integration checks

- [x] 4.1 Run `make lint`, `make test`, `make chart-lint`, `make build` and `make e2e-local` (with `TF_BIN=tofu`); verify all pass
- [x] 4.2 Run `git grep -niE 'gcp' -- ':!openspec/changes/archive'` and review each remaining hit: only Google API strings and the migration note may remain

## Workflow follow-up

- After the PR merges: `gh repo rename cloud-in-k8s`, then `git remote set-url origin git@github.com:ricofehr/cloud-in-k8s.git`.
- Then `gh repo edit --visibility public --accept-visibility-change-consequences`, and confirm with `gh repo view --json visibility`.
- Optionally delete the old `ghcr.io/ricofehr/gcp-in-k8s` package by hand.
