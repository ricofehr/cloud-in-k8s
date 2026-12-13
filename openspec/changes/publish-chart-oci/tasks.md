# Tasks

## 1. Packaging

- [x] 1.1 Add `make chart-package` (version `0.0.0-g<commit>`, application version `<commit>`, into `bin/`); verify `helm show chart` on the package and that `helm template` without an image tag renders `:<commit>` for the gateway, the controller and the bootstrap
- [x] 1.2 Add the packaged-chart check to the checks job; verify `actionlint` and that the step fails when the image helper ignores the application version (try it locally, then restore)

## 2. Publishing

- [ ] 2.1 Push the chart in the `publish` job after the image; verify `actionlint` and a green run on the pull request (the push itself only runs on the default branch)
- [x] 2.2 Document the OCI address and the version scheme in `docs/install.md` and the README; verify the documented command renders against the local package

## 3. Verify

- [ ] 3.1 Run `make lint`, `make test`, `make chart-lint` and `openspec validate publish-chart-oci --strict`; verify they pass
- [ ] 3.2 After merge: the chart version of the published commit is in the registry, public, and renders the image of that commit
