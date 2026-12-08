# Design

## Context

See proposal.md for the motivation. The old name exists in four forms, and each is replaced on
its own:

| Form | Where it lives | Becomes |
|---|---|---|
| `gcp-in-k8s` | module path, `cmd/` and chart directories, chart helpers (`gcp-in-k8s.labels`…), image, binary, Secrets, leader-election ID, CI release and namespace names, docs | `cloud-in-k8s` |
| `gcpk8s.dev` | `+groupName` marker in `internal/infrastructure/kube/apis/v1alpha1/groupversion_info.go`, label, annotation and finalizer constants (`v1alpha1`, `cdi/types.go`, `controller/backend.go`), generated CRDs `deploy/chart/.../templates/crds/gcpk8s.dev_*.yaml`, `rbac.yaml`, `test/chart/validation.sh`, e2e scripts (`e2e.gcpk8s.dev/role` too), docs | `cloudk8s.dev` |
| `gcp-` (names of created objects) | `namespacePrefix` (`v1alpha1/groupversion_info.go`), `backendPrefix` (`controller/backend.go`), `imageVolumePrefix = "gcp-image-"` (`cdi/types.go`), the `NAMESPACE="gcp-${PROJECT}"` lines in the e2e scripts, `gcp-platform-system` in CI and `docs/install.md` | `cloud-` |
| `gcp-` (test fixtures) | names in `_test.go` files (`gcp-project-one`, `gcp-machine`, `gcp-0123456789ab`…) and the test copy of `backendName` in `controller/compute_test.go` | `cloud-` |

The REST surface keeps its Google names (`projects/…`, `*.iam.gserviceaccount.com`,
`debian-cloud`, `compute/v1`), because those are what the emulated API exposes to `gcloud` and
Terraform.

## Goals / Non-Goals

**Goals:**
- After the change, `git grep -niE 'gcp|gcpk8s'` outside `openspec/changes/archive/` finds only
  references to Google's API itself (if any), never the project's own name.
- Generated files (CRDs, deepcopy) come from `make generate`, not from hand edits.

**Non-Goals:**
- A migration path for existing installs (accepted as breaking; see Migration Plan).
- Renaming the local checkout directory or anything outside this repository.
- Rewriting `openspec/changes/archive/` or git history.

## Decisions

- **Two mechanical passes, then a review pass.**
  1. `git mv` the two directories (`cmd/gcp-in-k8s`, `deploy/chart/gcp-in-k8s`).
  2. Replace `gcp-in-k8s` → `cloud-in-k8s` and `gcpk8s.dev` → `cloudk8s.dev` across tracked files,
     excluding `openspec/changes/archive/` and the generated CRDs (which are regenerated).
  3. For the bare `gcp-` prefixes, list every remaining hit first. Once each hit is confirmed to be
     one of the project's own names (the constants and fixtures listed in Context, the e2e
     scripts, CI and docs) and none is a Google API string, replace `\bgcp-` → `cloud-` in one
     pass over those files only, leaving `go.sum` out.

  Alternative considered: one global regex covering all forms, run without reviewing the hits
  first. Rejected, because it can't tell the project's names from Google API strings.
- **Regenerate the CRDs** with `make generate`. The old `gcpk8s.dev_*.yaml` files are deleted, and
  controller-gen writes `cloudk8s.dev_*.yaml` from the new `+groupName` marker, so the CRD file
  names and contents can't drift from the Go types.
- **Name lengths stay valid.** `cloud-` is two characters longer than `gcp-`. Backend names become
  at most `cloud-` + 12 + `-` + 8 = 27 characters. Project namespaces are at most `cloud-` + 30 =
  36. Both fit the 63-character DNS label limit, and the derived Kube-OVN StatefulSet and pod
  names stay well under it as well.
- **License**: MIT, holder `Eric Fehr` (the git author identity), year 2026, standard SPDX text.
  The README gets a "License" line and the trademark notice right under the introduction.

## Risks / Trade-offs

- [A `gcp` string is missed and the controller and chart disagree, for example an RBAC rule still
  on `gcpk8s.dev`] → `make test` (envtest against the regenerated CRDs), `make chart-lint`
  (validation.sh asserts the RBAC and admission CEL on the label key), plus the final `git grep`
  check. CI's kind jobs install the chart end to end on the PR.
- [The longer prefix pushes a derived name past a limit] → the arithmetic above. Integration tests
  create real namespaces and backend objects through envtest.
- [Old images and installs keep the old names] → documented in the proposal Impact and in the
  migration note of `docs/install.md`.
- [The `cloud-` prefix is more generic than `gcp-`, so it is likelier to collide with namespaces
  operators name themselves] → the controller never adopts a namespace it did not create, and
  `docs/install.md` states that `cloud-*` namespaces belong to the platform.

## Migration Plan

1. Merge the PR (CI on the PR proves the renamed chart installs on kind).
2. `gh repo rename cloud-in-k8s`, then `git remote set-url origin git@github.com:ricofehr/cloud-in-k8s.git`.
   GitHub redirects the old URL, so in-flight clones keep working.
3. `gh repo edit --visibility public --accept-visibility-change-consequences`.
4. Existing installs, if any: delete the `gcpk8s.dev` Projects so the old controller removes the
   namespaces it created, uninstall the old release, delete the `gcpk8s.dev` CRDs, then install
   the new chart (the steps are in `docs/install.md`, "Moving from a `gcp-in-k8s` release").

Rollback before step 3: revert the merge commit and rename the repository back. After step 3 the
code is public, and switching back to private doesn't undo forks or caches.
