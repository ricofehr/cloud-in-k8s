# Design

## Context

See proposal.md for motivation. What the code is today, and what that forces:

- **The caller is a service account everywhere.** `auth.Principal{Email, UniqueID}`
  (`internal/application/auth/auth.go`) is built only from an account and one of its keys;
  `iam.Allowed` (`internal/domain/iam/policy.go`) derives the member `serviceAccount:<email>`
  from it and requires `Policy.MemberIDs[member] == UniqueID`; `Project.spec.creator` is that
  email and the project controller grants `roles/owner` to it.
- **Policies refuse federated members.** `validMember` accepts the prefixes `serviceAccount:`,
  `user:`, `group:`, `domain:` and the two `all…` members; only the first can match.
- **Platform-wide rights have no API.** The administrator policy (`IAMPolicy` `platform` in the
  platform namespace) is written by the bootstrap only. `resourcemanager.projects.create` is
  granted nowhere else.
- **Public endpoints are hard-coded.** `Router.route` switches on `/token`, the health paths and
  the API description; anything in `Router.Services` needs a bearer credential first.
- **The gateway makes no outbound call** and verifies no third-party token. `net/http` is
  forbidden in `internal/domain` and `internal/application` by depguard.
- **Docs are test-checked**: DEEP.md's method tables and their count of endpoints outside the
  services (`internal/wiring/deepdoc_test.go`), the role table of `docs/services/iam.md`, and
  the rule that every listed method is served and every served method is listed.
- `gcloud` (594) takes the token, authorization and introspection addresses of a workforce
  credential from its configuration file (`token_url`, `auth_url`, `token_info_url`), so they
  can name the platform without any override. `gcloud iam workforce-pools` goes through the IAM
  endpoint override the project already uses.

## Goals / Non-Goals

**Goals:**

- A federated person is authorized by the same code path as a service account, with no branch
  on the kind of caller outside authentication and member matching.
- The unmodified `gcloud` manages pools and providers and logs in with a credential file.
- An installation can be fully declarative: pools, providers and the first administrators in
  the chart values, nothing to create by hand.
- The gateway's new outbound calls go only where the installation allows.

**Non-Goals:**

- Browser sign-in for `gcloud` (the next change).
- General attribute mapping: CEL expressions, attribute conditions, transformations.
- Per-person revocation before a token expires (the identity provider is not consulted again).
- Workload identity pools, SAML, impersonation of service accounts, SCIM, soft deletion.

## Decisions

### 1. One caller type with two kinds

`auth.Principal` becomes:

```go
type Principal struct {
    Kind     Kind      // ServiceAccount | Workforce
    Email    string    // service account email; empty for a federated caller
    UniqueID string    // account unique id, or the pool's UID
    Pool     string    // workforce pool id
    Subject  string
    Groups   []string
    Attributes map[string]string
    DisplayName string
}
```

and `iam.Identity` carries the same. `Principal.Member()` returns the canonical member:
`serviceAccount:<email>` or `principal://iam.googleapis.com/locations/global/workforcePools/<pool>/subject/<subject>`.
Every place that wrote `caller.Email` as an identity uses `Member()` instead: the project
creator, `operation.user`, logs.

*Alternative:* a separate `FederatedPrincipal` and an interface — every use case and handler
takes a `Principal` by value today; a second type would ripple through all of them for no gain.

### 2. Member matching and pinning

`validMember` additionally accepts, by an exact grammar:

```
principal://iam.googleapis.com/locations/global/workforcePools/<pool>/subject/<subject>
principalSet://iam.googleapis.com/locations/global/workforcePools/<pool>/group/<group>
principalSet://iam.googleapis.com/locations/global/workforcePools/<pool>/attribute.<name>/<value>
principalSet://iam.googleapis.com/locations/global/workforcePools/<pool>/*
```

`iam.Allowed` asks the identity for the members it answers to — one for a service account; for
a federated caller its subject member, one group member per group, one attribute member per
attribute and the whole-pool member — and a policy counts for a member only if
`MemberIDs[member]` equals the identity's unique id. For federated members that id is **the
pool's UID**, resolved by `SetPolicy` when the member is first written (`resolveMembers` gains a
pool lookup; a pool that does not exist is `INVALID_ARGUMENT`, as an account that does not exist
is). A pool created again has another UID, so its callers match nothing: the same guarantee, by
the same mechanism, as for service accounts.

*Alternative:* match federated members by string only — simpler, but a pool deleted and created
again by someone else would inherit every binding.

### 3. Pools and providers are cluster-scoped custom resources

`IAMWorkforcePool` and `IAMWorkforcePoolProvider` in `cloudk8s.dev/v1alpha1`, cluster-scoped
like `Project` (they belong to no project). The provider is named `<pool>.<provider>` and owned
by its pool, so deleting a pool removes its providers. Stores in
`internal/infrastructure/kube/store`, fakes in `apptest`. The gateway reads them on every
exchange and every federated call through the informer cache it already uses for the other
kinds; no controller is needed, since they are pure data.

Both carry `spec.declared: true` when they come from the chart values (decision 7).

Ids follow Google's rules, so that what works here works there: a pool id is 6 to 63 characters
of `[a-z0-9-]`, starts with a letter and does not end with a hyphen; a provider id is 4 to 32
characters of `[a-z0-9-]`, starting and ending with a letter or digit; neither may start with
`gcp-`.

*Alternative:* pools in the gateway's configuration file only — no API, so no
`gcloud iam workforce-pools`, which the user asked for.

### 4. The organization is a configuration value

Google parents a pool on an organization and `gcloud` requires `--organization`. The platform
has none, so the installation states one id (`organization.id`, default `0`), reported as
`parent: organizations/<id>` and required on create and list. Nothing else is modelled:
no organization resource, no organization policy. Workforce pool calls are authorized by the
platform administrator policy (`projectID == ""` in `Authorizer`), which is what "organization
level" means here.

### 5. Operations are done when returned

Pools and providers are stored synchronously, so create, update and delete answer
`{"name": "locations/global/workforcePools/<pool>/operations/<id>", "done": true, "response":
…}`. `gcloud` accepts a done operation without polling. The operation path is served for
completeness and answers a done operation for an existing pool or provider, `NOT_FOUND`
otherwise. The project-scoped operation model (`domain/operation`) is not involved.

Delete is immediate: no 30-day soft deletion, `undelete` answers `UNIMPLEMENTED`.

### 6. Token exchange and the federated access token

`internal/application/sts` holds the use case; `internal/infrastructure/httpapi/stsv1` the two
handlers. The exchange:

1. Parse the audience into pool and provider; load both; refuse unless both are enabled.
2. Verify the ID token through the port `IDTokenVerifier.Verify(ctx, provider, rawToken)`,
   which returns the claims: signature, issuer equal to the provider's, audience containing the
   provider's client id, expiry with the existing 30 s leeway.
3. Apply the attribute mapping (decision 8) and check the limits.
4. Issue the access token with the existing EdDSA codec and signing key.

Access token claims: `iss: cloud-in-k8s`, `sub: <principal member>`, `typ: workforce`,
`pool`, `pool_uid`, `provider`, `provider_uid`, `groups`, `attrs`, `name`, `iat`, `exp`. Both
UIDs are compared on every call, and a provider is only served for the pool incarnation it was
created in. `ParseAccessToken`
returns a kind; a token without `typ` is a service account token, so tokens in flight at
upgrade keep working. `Authenticate` then checks, per call, that the pool exists with that UID
and is enabled and that the provider exists and is enabled — the federated counterpart of
`resolveKey`.

Lifetime is the pool's `sessionDuration` (15 minutes to 12 hours, default one hour), not the ID
token's expiry: as at Google, the platform session is the pool's to bound.

Errors are OAuth-shaped, like `/token`. Every reason a token is not accepted — unknown pool,
disabled provider, bad signature, unusable subject — answers the same `invalid_grant` and is
logged with its reason and without the token. Only an issuer that cannot be reached answers 503.

`/sts/v1/introspect` parses and authenticates the posted token exactly as a bearer credential
would be, and answers `{"active": true, "username": <member>, "exp", "iat", "iss",
"token_type": "Bearer"}` or `{"active": false}`. It accepts and ignores client authentication,
which `gcloud` sends.

### 7. Declared pools, providers and administrators

Chart values:

```yaml
organization:
  id: "0"
federation:
  # Issuers the gateway may fetch signing keys from, besides those of declared providers.
  allowedIssuers: []
  workforcePools:
    - id: people
      displayName: People
      sessionDuration: 3600s
      providers:
        - id: corp-idp
          issuerUri: https://idp.example.com/realms/cloud
          clientId: cloud-portal
          attributeMapping:
            google.subject: assertion.sub
            google.groups: assertion.groups
  administrators:
    - principalSet://iam.googleapis.com/locations/global/workforcePools/people/group/admins
```

The chart validates them with `fail` (as it does the topology) and writes them into the
gateway's configuration file. The **bootstrap** — which already creates the administrator
account and policy, and runs at every install and upgrade — reconciles them: it creates or
updates declared pools and providers, deletes those marked `declared` that the values no longer
list, and rewrites the federated bindings of the administrator policy to the declared list,
pinned to the declared pools' UIDs. The administrator service account's own bindings are left
as they are.

The API refuses to change a declared pool or any provider of one (`FAILED_PRECONDITION`). A
declared pool never inherits anything from the API: if a pool of that id exists and is not
declared, the bootstrap deletes it with its providers and creates the declared one, which gets
a new UID, so earlier tokens and bindings do not carry over. The bootstrap refuses to run on a
configuration without the federation section, so a wrong file cannot delete the declarations;
the chart refuses unknown keys under `federation` and `organization` through its values schema,
so a misspelt key cannot empty them either.

The reconciliation holds on to the pool it created: providers are written into that pool by
UID, administrators are pinned only to a pool that is declared, and the API deletes by UID, so
a delete aimed at the pool being replaced cannot remove its replacement. If someone recreates
the id in between, the run fails rather than bind anything to their pool, after applying
everything else: the other pools, the removals, and the administrators except those of a pool
that is not declared.

*Alternative:* Helm-templated custom resources — a pool UID must be read back to pin the
administrator bindings, which a template cannot do.

### 8. Attribute mapping is claim selection

A mapping value must be `assertion.<claim>` where `<claim>` is a top-level claim name. The
accepted keys are `google.subject`, `google.groups`, `google.display_name` and
`attribute.<name>`. `google.groups` takes a claim holding a list of strings or one string;
attributes take a string. Limits: subject at most 127 bytes; at most 100 groups; at most 50
attributes. Anything else — nested claims, CEL, `attributeCondition` — is refused when the
provider is written, so nothing is silently ignored at exchange time.

*Alternative:* embed a CEL evaluator (`cel-go`) for Google's full syntax — a large dependency
and an expression language in the authentication path, for a need that nothing has shown yet.

### 9. Verifying ID tokens: go-oidc behind a port, issuers allow-listed

`internal/infrastructure/oidcverify` implements `IDTokenVerifier` with
`github.com/coreos/go-oidc/v3`:

- with `oidc.jwksJson` on the provider: a static key set, no network;
- otherwise: discovery at the issuer and the keys it publishes, cached per issuer. The keys are
  fetched again for a token whose key id the cache does not hold, at most once per interval and
  one fetch at a time; tokens the cached keys verify never wait for the issuer. Discovery and
  the keys are also refreshed in the background once their lifetime (an hour) has passed, and a
  bad signature under a held key id schedules such a refresh when the keys are older than a
  minute: a withdrawn key stops being trusted, and key material changed under the same id is
  picked up, without a restart. A fetched key set replaces the cached one; it is never merged.
  Keys older than a day since their last successful fetch verify nothing: past that maximum
  age a token waits for a fetch, and an issuer that cannot be fetched is answered unavailable
  rather than trusted on keys it may have withdrawn. The HTTP client has a timeout and only ever talks HTTPS to the
  issuer's own host, redirects and `jwks_uri` included.

The gateway fetches only from issuers in `federation.allowedIssuers` or of a declared provider,
and only over HTTPS; the chart refuses others at render time, and the API refuses a provider of
another issuer unless it carries inline keys. This is what keeps "create a provider" from being
"make the gateway fetch a URL of my choice".

*Alternative:* hand-rolled verification on `golang-jwt` — key discovery, rotation and algorithm
handling are exactly what go-oidc exists for.

### 10. HTTP surface

- `Router` gains `Public map[string]http.Handler`, looked up by exact path before the services;
  `/sts/v1/token` and `/sts/v1/introspect` are registered there. Batch parts go through
  `rt.service` only, so public endpoints stay unreachable from a batch, as `/token` is.
- `stsv1.Routes()` joins `wiring.Routes()` with a new `Route` attribute saying the method takes
  no credential; the API description renders `security: []` for them, and the DEEP.md test
  counts them with the services.
- `iamv1.Handler.match` gains the workforce pool paths
  (`locations/global/workforcePools[/{pool}[/providers[/{provider}]]]`, the `:undelete` verbs
  and the operation paths). Permissions: `iam.workforcePools.{create,get,list,update,delete}`
  and `iam.workforcePoolProviders.{create,get,list,update,delete}`.

### 11. Federated creators

`resourcemanager.Service.CreateProject` stores `Creator = caller.Member()` and
`CreatorUniqueID = caller.UniqueID` (the pool UID for a federated caller). The project
controller's `ensurePolicy` binds `roles/owner` to that member with that id; it tells the two
kinds apart by the member's prefix, so projects stored before this change, whose creator is a
bare email, keep working. `GetOperation` compares member and id as it compares email and id
today.

### 12. Verification

- Unit: member grammar and matching, pinning, mapping and limits, the exchange with a fake
  verifier, authentication of both token kinds, the handlers.
- Adapter: `oidcverify` against an in-process issuer signing real tokens (new helper
  `oidctest`), inline keys, rotation, refusal of issuers that are not allowed.
- Integration (envtest): stores for the two kinds, the bootstrap's reconciliation of declared
  pools and administrators across "upgrades".
- End to end: `test/e2e/run.sh` gains a section driven by the real `gcloud` against a test
  issuer (`test/e2e/issuer`, a small Go program serving discovery and keys and minting ID
  tokens): pool and provider management, `gcloud auth login --cred-file`, project creation as a
  federated administrator, a group binding, a disabled provider. It runs in the local suite and
  in the `kind` job, with inline keys in both: a trusted HTTPS issuer inside `kind` would need
  a CA bundle value the chart does not have. Fetching from an issuer is proven by the adapter
  tests only.
- Chart: `test/chart/validation.sh` covers the new `fail` cases and the RBAC rules.

## What gcloud sends (recorded)

Recorded with `gcloud` 594.0.1 against a stub answering done operations (task 1.1). These are
the requests the implementation must serve; they confirm decisions 5, 6 and 10 with the
corrections marked **(correction)**.

| Command | Request |
|---|---|
| `workforce-pools create people --location=global --organization=0 --display-name=… --session-duration=3600s` | `POST /iam/v1/locations/global/workforcePools?workforcePoolId=people`, body `{"parent": "organizations/0", "displayName", "sessionDuration", "disabled": false}`; then `GET …/workforcePools/people/operations/<id>`; then `GET …/workforcePools/people` |
| `workforce-pools describe` | `GET /iam/v1/locations/global/workforcePools/people` |
| `workforce-pools list --location=global --organization=0` | `GET /iam/v1/locations/global/workforcePools?parent=organizations/0&showDeleted=False` |
| `workforce-pools update --description=…` | `GET` the pool, then `PATCH …/workforcePools/people?updateMask=description`, body with `description`, `disabled` and `accessRestrictions.disableProgrammaticSignin` |
| `workforce-pools delete` | `DELETE …/workforcePools/people` |
| `providers create-oidc corp-idp --issuer-uri --client-id --attribute-mapping --web-sso-response-type=id-token --web-sso-assertion-claims-behavior=only-id-token-claims` | `POST …/workforcePools/people/providers?workforcePoolProviderId=corp-idp`, body `{"attributeMapping", "disabled": false, "detailedAuditLogging": false, "oidc": {"issuerUri", "clientId", "webSsoConfig": {"responseType": "ID_TOKEN", "assertionClaimsBehavior": "ONLY_ID_TOKEN_CLAIMS"}}}` |
| `providers describe`, `list`, `delete` | `GET …/providers/corp-idp`, `GET …/providers?showDeleted=False`, `DELETE …/providers/corp-idp` |
| `auth login --cred-file` | `POST <token_url>` as a form with `grant_type`, `audience`, `scope` (several scopes), `requested_token_type`, `subject_token`, `subject_token_type`, and `Authorization: Basic` carrying gcloud's own client id; then `POST <token_info_url>` as a form with `token` and `token_type_hint`, same `Authorization: Basic` |
| any API call afterwards | `Authorization: Bearer <the exchanged token>` |

Every request carries `alt=json`. What follows from it:

- **(correction to decision 5)** `gcloud` polls the operation of a pool creation even when the
  creation answer says `done: true`, so the operation path is required, not a nicety.
- **(correction to decision 6)** the subject token read from a file ends with a newline: the
  exchange trims surrounding whitespace before verifying.
- The token and introspection endpoints receive HTTP Basic client authentication with
  `gcloud`'s public client id. They accept and ignore it; a caller without it is served the
  same. This settles the open question below.
- The account `gcloud` shows after login is the `username` of the introspection answer, so it
  must be the principal identifier.
- Unknown body fields that `gcloud` always sends (`accessRestrictions`,
  `detailedAuditLogging`, `webSsoConfig`) are accepted and stored or ignored, never refused;
  `showDeleted` is accepted and ignored.
- The pool's `update` reads the pool first and sends `disabled` with every patch whatever the
  mask says: only the fields named by `updateMask` are applied.

## Risks / Trade-offs

- [A federated token outlives the person's removal at the provider, up to the session
  duration] → documented; sessions default to one hour, and disabling the provider or the pool
  cuts everything at once.
- [The gateway now depends on reaching an identity provider] → only for providers without
  inline keys; keys are cached, and an unreachable issuer fails exchanges with 503 while
  existing tokens keep working. The installation must allow egress to its issuers; documented
  in `docs/install.md`.
- [Simplified attribute mapping rejects configurations valid at Google] → refused at write time
  with a message naming the expression; the difference is listed in the service documentation.
- [Operations that are always done differ from Google's timing] → `gcloud` and Terraform accept
  done operations; the end-to-end suite proves the `gcloud` commands.
- [One organization id is a fiction] → it only has to be stable; changing it makes existing
  pools report a parent the API no longer accepts, so the value is documented as set once.
- [Group lists inflate the access token] → bounded at 100 groups; beyond that the exchange is
  refused rather than truncated, so authorization never works on partial membership.
- [`gcloud`'s exact requests for workforce pools and credential files are known from its help
  and configuration files, not yet from the wire] → the first implementation task runs them
  against a recording stub and corrects this design before code depends on it.

## Migration Plan

Additive. Upgrading leaves service account authentication, stored policies and projects as they
are; the two new kinds are installed with the chart. Tokens issued before the upgrade stay
valid. Rollback is a downgrade: federated members already written in policies would then be
unreadable by the older `validMember` only on the next write of that policy, and match nobody —
documented in the release notes.
