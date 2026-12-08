# Proposal

## Why

The repository is about to become public. Its name, `gcp-in-k8s`, carries the "GCP" trademark,
and Google's brand rules do not allow a Google mark inside a third-party product name. Today the
brand is in the Go module path, the image, the Helm chart, the Kubernetes API group and the names
of the objects the platform creates. The repository also has no license, so once public nobody
could legally use or contribute to it. The rename has to land before the visibility change, so
the first public state already carries the new name and a license.

## What Changes

- Rename the project `gcp-in-k8s` → `cloud-in-k8s`: Go module path
  (`github.com/ricofehr/cloud-in-k8s`), `cmd/` directory and binary, container image
  (`ghcr.io/ricofehr/cloud-in-k8s`, `cloud-in-k8s:dev` locally), Helm chart directory, chart name and
  template helper names, release and namespace names in CI, the Makefile, the Dockerfile, the
  lint config, the Argo CD example, README, `DEEP.md` and `docs/`.
- **BREAKING** Rename the Kubernetes API group `gcpk8s.dev` → `cloudk8s.dev`: all ten CRDs
  (regenerated), RBAC rules, and every label, annotation and finalizer key under it
  (`project-id`, `service-account`, `owner-uid`, `owner-kind`, `owner-namespace`, `owner-name`,
  `compute`, `platform-image`, `image-project`, `image-name`).
- **BREAKING** Rename the names the platform gives the objects it creates:
  - project namespaces `gcp-<project>` → `cloud-<project>` (so the system project's namespace
    becomes `cloud-platform-system`);
  - Kube-OVN / KubeVirt backend objects `gcp-<uid>` → `cloud-<uid>`;
  - platform image DataVolumes `gcp-image-<hash>` → `cloud-image-<hash>`;
  - the Secrets `gcp-in-k8s-signing-key` / `gcp-in-k8s-admin-key` → `cloud-in-k8s-*`, and the
    leader-election lease `gcp-in-k8s-controller` → `cloud-in-k8s-controller`.
- Add an MIT `LICENSE` file at the repository root.
- Add a notice to the README saying the project is not affiliated with or endorsed by Google,
  and that Google Cloud, GCP and Compute Engine are trademarks of Google LLC. Describing the API
  as "compatible with the Google Cloud API" stays, because that is nominative use.
- The REST API itself does not change: paths, resource names, `projects/<id>` URLs,
  `*.iam.gserviceaccount.com` emails and Google image projects (`debian-cloud`) are part of the
  emulated API and keep their Google names.
- `openspec/changes/archive/` is left untouched, as a historical record.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. No requirement in `openspec/specs/` names the project, the API group or the object
prefixes, and the REST behaviour does not change, so the change sets `skip_specs: true`.

## Impact

- Branch: `chore/rename-cloud-in-k8s`.
- Code: about 150 files under `cmd/`, `internal/`, `deploy/`, `test/`, `.github/workflows/`,
  `docs/`, plus the root `go.mod`, `Makefile`, `Dockerfile`, `.golangci.yml`, `README.md`,
  `DEEP.md`. Two directories move: `cmd/gcp-in-k8s` and `deploy/chart/gcp-in-k8s`.
- Existing installs: cannot be upgraded in place. The CRD group changes, so the old custom
  resources, their namespaces and the backend objects are orphaned. Reinstall: delete the old
  Projects first, so the old controller removes only the namespaces it created; then uninstall the
  old release, delete the `gcpk8s.dev` CRDs and install the new chart (`docs/install.md`).
- Published images: CI publishes to `ghcr.io/${{ github.repository }}`, so after the GitHub rename
  new images go to `ghcr.io/ricofehr/cloud-in-k8s`. The old `ghcr.io/ricofehr/gcp-in-k8s` package
  stays where it is (GitHub does not rename packages) and can be deleted by hand.
- After the merge, outside the code: rename the GitHub repository, point the local `origin` at the
  new URL, then switch the repository to public.
