# Design

## Context

`deploy/chart/cloud-in-k8s/Chart.yaml` states version `0.1.0` and application version `0.1.0`;
the image tag defaults to the application version, and the `publish` job pushes one image per
commit of the default branch, tagged with the full commit id. No image is ever tagged `0.1.0`,
so the chart from git needs `image.tag`. cloud-portal publishes its chart the same way since its
own change; the two projects keep one scheme.

## Decisions

### 1. Version derived from the commit

`helm package --version 0.0.0-g<commit> --app-version <commit>`. The version is valid semantic
versioning (a pre-release identifier that always starts with a letter), names exactly one
commit, and sorts below any future numbered release. `Chart.yaml` in git is not changed: only
the package is restamped. A consumer that wants an immutable image reference still sets
`image.tag` to `<commit>@sha256:<digest>`.

*Alternative:* numbered releases from git tags — a release process the project does not have;
this scheme does not prevent adding one.

### 2. Where and when

`oci://ghcr.io/<owner>/charts/cloud-in-k8s`, the owner lower-cased, pushed by the `publish` job
after the image with `helm registry login` reading the job token from standard input. The job
already runs only on the default branch and only after every other job passed, and already holds
`packages: write`.

### 3. The link is checked on pull requests

The checks job runs `make chart-package COMMIT=<commit>`, renders the package with the default
values and fails unless every rendered image ends with `:<commit>`. A change that breaks the
application-version default cannot publish a chart pointing at an image that does not exist.

## Risks / Trade-offs

- [A commit whose run is cancelled publishes neither image nor chart] → as today for the image:
  a merge followed at once by the archive merge leaves only the later commit published; the docs
  say to pick a commit whose run completed.
- [The chart package's visibility is set at its first push] → the install guide says to check it
  is public before a cluster depends on it.
