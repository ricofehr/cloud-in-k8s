# Design

## Context

See `proposal.md`. What shapes the approach:

- `httpapi.Router` dispatches `/<service>/...` to one handler per service after authenticating;
  `/healthz`, `/readyz` and `/token` are special paths handled before that. Each handler matches
  paths in code (`match` functions with switches), not from a table.
- `gcloud` posts batches to `/batch/compute/v1`; Google also accepts the global `/batch`.
- Operations `wait` holds a call for up to 20 seconds, and at most eight per caller.
- The server's write timeout is 60 seconds.

## Goals / Non-Goals

**Goals:**

- A batch call behaves exactly like the same call made directly: same code path, same
  authentication, same authorization, same logging.
- The API description cannot drift from the code without a test failing.

**Non-Goals:**

- Running the calls of a batch in parallel. Google gives no ordering guarantee; running them in
  order is the simplest behaviour that satisfies every client.
- Rewriting the handlers as table-driven routers.

## Decisions

### 1. Batch runs each part through the router itself

`Router.route` gains the `/batch` prefix. The batch handler reads the body with
`mime/multipart`, and for each part parses the embedded request with `http.ReadRequest`, copies
the batch's `Authorization` header when the part has none, and calls `rt.service` with a
response recorder. The recorded status, headers and body become the response part, with
`Content-ID: <response-...>` echoing the part's id. So a part goes through exactly the code of a
direct call, authentication included, and is logged as a request of its own.

Checks before anything runs: content type, 4 MiB body limit, at most 100 parts. Checks per part,
answered in that part: the path must not be `/batch...`; with `/batch/<service>/<version>` it
must start with `/<service>/`; the embedded request must parse.

*Alternative:* a batch use case in the application layer — rejected: batching is a transport
matter, and the point is to reuse the direct path unchanged.

### 2. One hold budget per batch

The batch handler puts a deadline in the request context of its parts (`httpapi.WithHoldUntil`),
one `wait` bound from the start of the batch. `computev1`'s `wait` holds until the earlier of its
own bound and that deadline; a `wait` reached after the deadline answers at once with the
current state. Three waits in one batch therefore cost one bound in total, not three, and the
batch always answers well inside the write timeout.

### 3. A route catalogue next to each handler

`httpapi.Route{Method, Path, Summary, Permission}` and one `Routes()` function per service
package (`iamv1`, `crmv1`, `computev1`), with path templates such as
`/v1/projects/{project}/global/networks`. The catalogue is data: the handlers keep matching in
code. Two tests keep it honest, one in each direction:

- **Listed means served**: for every route of every catalogue, a request built from the template
  must not be answered as an unmatched route.
- **Served means listed**: after the end-to-end suite, every request the gateway logged with a
  status other than "unmatched" must match a route of the catalogue. The real clients are the
  best available enumeration of what is served; a handler branch no client and no catalogue
  entry reaches stays possible, and is caught the day a client calls it.

*Alternative:* table-driven routing in every handler, so that the table is the single source —
rejected for now: it rewrites three handlers for a description endpoint. The catalogue is shaped
so that this remains possible.

### 4. OpenAPI document and Swagger page

`httpapi.OpenAPI(services map[string][]Route, title, version)` builds an OpenAPI 3.0 document as
plain maps: one path item per template prefixed with `/<service>`, an operation per method with
`operationId`, a tag per service, path parameters taken from the template, the bearer security
scheme, the permission in the description and in an `x-required-permission` extension, and a
generic success response plus the common error schema. It is built once at start-up and served
as bytes. No body schemas: the resources are Google's.

`/swagger` is a constant HTML page embedding the pinned Swagger UI bundle and stylesheet from a
CDN, each with `integrity` and `crossorigin`, pointing at `/openapi.json`. It is served with
`Content-Security-Policy` limited to self and that CDN, `X-Content-Type-Options: nosniff` and
`Referrer-Policy: no-referrer`. Both paths are added to the router's special paths, before
authentication.

### 5. Documentation

- `README.md` gets one "Provision services with gcloud" section: a block per service, each
  runnable in order, ending with teardown. The end-to-end suite already runs these commands; the
  section says so and the multi-resource forms are added to the suite.
- `DEEP.md` has three parts: services (per Google service: what is implemented, the REST paths,
  what backs it in the cluster), design and architecture (layers, request path, datastore,
  operations, authentication and authorization, the network backend, delivery), and code (package
  by package, how a request and a reconciliation flow through the code, how to add a service,
  how it is tested). Its table of REST paths is checked against the route catalogue by a test,
  the way `docs/services/iam.md` is checked against the role catalogue.

## Risks / Trade-offs

- [The Swagger page depends on a third-party CDN at view time] → pinned version and integrity
  hashes, strict content security policy; the JSON document has no such dependency. A CDN outage
  breaks the page, not the API.
- [Unauthenticated description of the API] → it lists methods and permission names, which are
  Google's public API surface; no resource data, no topology.
- [A large batch multiplies the work of one request] → 100 calls and 4 MiB at most; each call
  still pays its own authorization; holds are budgeted per batch.
- [The catalogue and a handler disagree on a branch no client calls] → accepted, see decision 3.

## Open Questions

None.
