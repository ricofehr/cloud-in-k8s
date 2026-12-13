# Proposal

## Why

The chart is only available in git, so a GitOps repository whose applications are wrapper charts
around a published upstream chart has to treat cloud-in-k8s as an exception: sourced straight
from this repository, with no chart of its own to add a certificate or network policies.
Publishing the chart as an OCI artifact removes that exception, and gives every consumer a
versioned artifact that names the image built from the same commit.

## What Changes

- The pipeline publishes the chart as an OCI artifact, next to the image, for every commit of the
  default branch: version `0.0.0-g<commit>`, application version `<commit>`.
- The pipeline checks, on every pull request, that the packaged chart renders the image of its
  commit when no tag is given.
- `make chart-package` builds the same package locally.
- Docs: the chart's OCI address and version scheme in `docs/install.md` and the README. The
  chart in git stays installable as before; the Argo CD example is unchanged.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `platform-delivery`: the chart is published as a versioned OCI artifact tied to its commit.

## Impact

- Branch: `chore/publish-chart-oci`.
- `.github/workflows/ci.yml` (the `publish` job pushes the chart; the checks job packages and
  renders it), `Makefile` (`chart-package`), `docs/install.md`, `README.md`.
- A new package in the container registry, `charts/cloud-in-k8s`, public like the repository.
- No change to the chart's templates or values, nor to the image.
