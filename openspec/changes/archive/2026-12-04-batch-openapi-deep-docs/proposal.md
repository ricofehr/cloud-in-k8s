# Proposal

## Why

Running the real `gcloud` against the Compute API showed that it sends any command naming
several resources through Google's HTTP batch endpoint, which the gateway does not serve: those
commands fail. Beyond that, nothing tells a user or a tool which REST methods the platform
serves short of reading the code, and the repository has no single document that explains how
the platform is built.

## What Changes

- A **batch endpoint** (`POST /batch` and `POST /batch/<service>/<version>`) accepting Google's
  `multipart/mixed` batch format: each part is one API call, authenticated and authorized like a
  direct call, answered in a part of the response. It serves every service of the gateway.
- A **catalogue of the REST methods** each service implements, declared next to its handler, with
  path, method, summary and required permission.
- An **OpenAPI 3 document** generated from that catalogue, served without a credential at
  `GET /openapi.json`.
- A **Swagger UI page** at `GET /swagger` that renders the document. Its scripts and styles load
  from a public CDN, pinned to one version with integrity hashes; the page needs internet access
  from the browser, the JSON document does not.
- `README.md`: a `gcloud` example for provisioning each service the platform has today
  (projects, service accounts and keys, IAM bindings, networks, subnetworks, firewall rules,
  routers and NAT), including the multi-resource commands that batch makes work.
- A new **`DEEP.md`** at the repository root: every Google service with what is implemented and
  its REST paths, then how the platform is designed and how the code implements it.

Out of scope: batch inside batch; a self-hosted copy of Swagger UI; request and response body
schemas in the OpenAPI document beyond a generic object and the common error shape (the
resources are Google's, documented by Google); Google discovery documents.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `api-gateway`: the gateway also serves batch requests, a machine-readable description of its
  API, and a page that renders it.

## Impact

- Branch: `feat/batch-openapi-deep-docs`, stacked on `feat/vpc-and-firewall-rules`: the pull
  request targets that branch and merges after it.
- New code: `internal/infrastructure/httpapi/batch.go`, `internal/infrastructure/httpapi/openapi.go`,
  a `routes.go` in each of `iamv1`, `crmv1` and `computev1`; `DEEP.md`.
- Changed code: `internal/infrastructure/httpapi/router.go`, `internal/wiring/wiring.go`,
  `internal/infrastructure/httpapi/computev1/operations.go` (a batch bounds how long its `wait`
  calls are held), `test/e2e/run.sh`, `test/e2e/local_test.go`, `README.md`,
  `docs/services/compute-networking.md`.
- No new dependency. The Swagger UI page references a third-party CDN at view time.
- New unauthenticated paths: `/openapi.json` and `/swagger`. They expose which methods exist and
  which permission each needs, no data.
