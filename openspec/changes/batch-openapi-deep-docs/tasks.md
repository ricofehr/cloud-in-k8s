# Tasks

## 1. Batch endpoint

- [x] 1.1 Add `internal/infrastructure/httpapi/batch.go` (multipart parsing, limits, per-part dispatch through the router, response assembly, hold deadline in the context) and route `/batch` and `/batch/<service>/<version>` in `router.go`; verify with router tests for every scenario of "Batch requests", "Calls in a batch are authenticated and authorized like direct calls" and "Batch limits" that needs no real service
- [x] 1.2 Make `computev1`'s `wait` honour the hold deadline of its context; verify with a handler test that three waits in one batch are answered within one bound
- [x] 1.3 Add gateway-level tests in `internal/wiring` sending real batches (two deletions, a failing call among others, a viewer's list and delete); verify they pass against the test API server
- [x] 1.4 Use the multi-resource `gcloud` commands again in `test/e2e/run.sh` and remove the batch entry from the differences in `docs/services/compute-networking.md`; verify `make e2e-local` passes with no unmatched route

## 2. API description

- [x] 2.1 Add `httpapi.Route` and a `Routes()` catalogue in `iamv1`, `crmv1` and `computev1`; verify with a test per service that every listed route is served (not answered as unmatched)
- [x] 2.2 Add `httpapi.OpenAPI` and serve `/openapi.json` without a credential, wired in `internal/wiring`; verify with tests that the document is valid JSON with `openapi` 3.0.x, holds the Compute networks path with `get` and `post` and their permissions, and is served without `Authorization`
- [x] 2.3 Serve `/swagger` with the pinned Swagger UI assets, integrity hashes computed from the fetched files, and the security headers; verify with a test that the page refers to `/openapi.json`, that every script and stylesheet names an exact version with an `integrity` attribute, and that the `Content-Security-Policy` header is set
- [x] 2.4 After the suite in `test/e2e/local_test.go`, check every served request of the gateway log against the catalogues; verify `make e2e-local` passes and, with a test on a recorded log, that a served call missing from the catalogues is reported

## 3. Documentation

- [x] 3.1 Rewrite the usage part of `README.md` as "Provision services with gcloud", one block per service including the multi-resource commands, and mention `/openapi.json` and `/swagger`; verify every command of the section appears in `test/e2e/run.sh`
- [x] 3.2 Write `DEEP.md` (services and REST paths, design and architecture, code) and add a test that its REST path table matches the route catalogues; verify the test passes and fails when a route is removed from the document
- [x] 3.3 Link `DEEP.md` and the API description from `README.md` and `docs/install.md`; verify the links resolve

## 4. Integration

- [x] 4.1 Run `make lint`, `make test`, `make chart-lint` and `make e2e-local` and verify all pass
- [x] 4.2 Run `openspec validate batch-openapi-deep-docs --strict` and verify it passes

## Workflow follow-up

- This pull request targets `feat/vpc-and-firewall-rules` and merges after pull request #3; rebase it when that branch changes.
