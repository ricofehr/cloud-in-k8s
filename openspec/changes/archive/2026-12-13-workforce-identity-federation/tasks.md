# Tasks

## 1. Groundwork

- [x] 1.1 Record what the real `gcloud` sends: run `gcloud iam workforce-pools create|describe|list|update|delete`, `providers create-oidc|describe|list|delete` and `gcloud auth login --cred-file` followed by `gcloud projects list` against a recording stub; note methods, paths, query parameters, bodies and expected answers in design.md, correcting decisions 5, 6 and 10 where they differ; verify by attaching the recorded requests to the design
- [x] 1.2 Add `github.com/coreos/go-oidc/v3` and extend depguard so that it is allowed only under `internal/infrastructure`; verify `make lint` passes and a deliberate import from `internal/application` fails it

## 2. Domain

- [x] 2.1 Extend `iam.Identity` with a kind, pool, subject, groups and attributes, and add `Member()` and the list of members an identity answers to; verify table tests for both kinds
- [x] 2.2 Accept and parse `principal://` and `principalSet://` workforce members in `validMember`, with the exact grammar of design decision 2; verify table tests cover each valid form and each malformed one
- [x] 2.3 Generalise `Allowed` and `Granted` to match through the identity's members and the pinned id; verify tests for subject, group, attribute and whole-pool bindings, another pool, and a pool created again
- [x] 2.4 Add the workforce pool and provider domain types with their validation (ids, session duration, issuer, client id, attribute mapping grammar and limits, refused options); verify table tests for each rule of the spec
- [x] 2.5 Add `roles/iam.workforcePoolAdmin` and `roles/iam.workforcePoolViewer` and their permissions to the catalogue; verify `domain/iam/docs_test.go` passes with the role table updated

## 3. Custom resources and stores

- [x] 3.1 Add `IAMWorkforcePool` and `IAMWorkforcePoolProvider` (cluster-scoped, provider owned by its pool, `declared` marker) to `v1alpha1`, run `make generate`; verify the CRDs are generated and the generated-code check passes
- [x] 3.2 Implement the stores in `kube/store` and the fakes in `apptest`; verify envtest tests cover create, get, list, update, delete, deletion of providers with their pool, and duplicate ids
- [x] 3.3 Add the RBAC rules for the gateway and the bootstrap to the chart; verify `test/chart/validation.sh` asserts them

## 4. Authentication

- [x] 4.1 Generalise `auth.Principal`, replace every use of `caller.Email` as an identity with `Member()` (project creator, operation user, logs); verify the existing suites pass unchanged for service accounts
- [x] 4.2 Issue and parse federated access tokens in the codec (claims of design decision 6), keeping tokens without a type as service account tokens; verify codec tests for both kinds and for a token issued by the previous version
- [x] 4.3 Authenticate federated tokens with the per-call pool and provider checks; verify tests for a disabled provider, a disabled pool, a deleted pool and a pool created again under the same id
- [x] 4.4 Verify an ID token presented directly as a bearer credential is refused; add the test next to the self-signed token tests

## 5. Pools and providers API

- [x] 5.1 Implement the use cases for pools and providers (authorization against the platform policy, the organization check, declared resources read-only, the allowed-issuer rule); verify unit tests for each scenario of the capability spec
- [x] 5.2 Serve the workforce pool and provider paths, the `:undelete` verbs and the operation paths in `iamv1`, with done operations; verify handler tests and that `wiring/compute_test.go`'s "every listed route is served" check passes
- [x] 5.3 Pin federated members to their pool in `SetPolicy` and refuse members of a pool that does not exist; verify use-case tests

## 6. Security Token Service

- [x] 6.1 Implement `oidcverify` (inline keys, discovery and remote keys, allowed issuers, HTTPS only, timeout, no cross-host redirect) and the `oidctest` in-process issuer; verify adapter tests for signature, issuer, audience, expiry, rotation and a refused issuer
- [x] 6.2 Implement the attribute mapping and its limits; verify unit tests for subject, groups as list and as string, attributes, and each refusal
- [x] 6.3 Implement the token exchange use case and the `stsv1` handlers (form and JSON, OAuth error shapes, uniform `invalid_grant`, 503 on an unreachable issuer, no token in logs); verify handler tests for every scenario of the token-exchange requirement
- [x] 6.4 Implement introspection; verify tests for an active token and for each inactive case
- [x] 6.5 Add public routes to the router and to the API description (`security: []`), unreachable from a batch; verify the API description test, the batch test and the DEEP.md table test

## 7. Projects

- [x] 7.1 Store the creator's member and pinned id at project creation and bind it as owner in the controller, keeping projects with a bare-email creator working; verify controller and use-case tests for a federated creator, a service account creator and a project stored before the change
- [x] 7.2 Let a federated creator poll the creation operation; verify the use-case test

## 8. Installation

- [x] 8.1 Add the chart values (`organization.id`, `federation.allowedIssuers`, `federation.workforcePools`, `federation.administrators`), their validation and their rendering into the gateway configuration; verify `make chart-lint` and `test/chart/validation.sh` cover each refusal of the platform-delivery spec
- [x] 8.2 Reconcile declared pools, providers and federated administrators in the bootstrap, at install and upgrade; verify envtest tests for a declared pool, a changed declaration, a removed declaration, an administrator added and removed, and API-created pools left untouched

## 9. End to end

- [x] 9.1 Write the test issuer (`test/e2e/issuer`) and wire it into the local suite and the `kind` job; verify it serves discovery and keys and mints ID tokens for a subject and groups
- [x] 9.2 Extend `test/e2e/run.sh` with the real `gcloud`: manage a pool and a provider, log in with a credential file, create a project as a federated administrator, grant a group a role and use it, disable the provider and see the token refused; verify `make e2e-local` passes and the "every served call is listed" check holds
- [x] 9.3 Run the new section in the CI `kind` job with a declared pool and administrator; verify a green run on the pull request

## 10. Documentation

- [x] 10.1 Rewrite `docs/authentication.md` for both kinds of caller and add `docs/services/sts.md`; verify every command shown is one the end-to-end suite runs
- [x] 10.2 Update `docs/services/iam.md` (members that match, workforce pool methods, roles, differences from Google Cloud), `docs/install.md` (values, egress to issuers, first administrator), README and DEEP.md (services, kinds, request path, method tables); verify `deepdoc_test.go` and `docs_test.go` pass

## 11. Integration check

- [x] 11.1 Run `openspec validate workforce-identity-federation --strict` and walk every scenario of the delta specs against a test or an end-to-end step; verify none is left without one
- [x] 11.2 Exchange a token exactly as cloud-portal does (`internal/infrastructure/sts` of that repository: form fields and audience) in a test; verify the answer satisfies what it reads (`access_token`, `expires_in`)

## 12. Review follow-ups

- [x] 12.1 A declared pool replaces an API-created pool of the same id instead of adopting it, and every provider of a declared pool is read-only through the API; verify use-case, bootstrap (envtest) and handler tests, including a pre-existing provider with other keys
- [x] 12.2 Pin federated tokens to their provider's UID and serve a provider only for the pool incarnation it was created in; verify tests for a provider deleted and created again, and for a provider left over from a deleted pool
- [x] 12.3 Rework the issuer key cache: cached keys read without waiting for a fetch, one fetch at a time measured from its completion, refetch only for an unknown key id, a throttled unknown key id answered as temporarily unavailable, discovery not tied to the caller's connection and redone periodically; verify adapter tests for a slow issuer, a disconnecting caller, rotation under a stream of bad tokens and a moved `jwks_uri`
- [x] 12.4 Refuse a bootstrap configuration without the federation section, and render the chart on an upgrade that reuses pre-federation values; verify the bootstrap test and `test/chart/validation.sh`
- [x] 12.5 Smaller items: duplicate parameters in a JSON exchange refused, logged refusal reasons bounded, the administrator member grammar of the chart aligned with the API's; verify handler and chart tests
- [x] 12.6 Docs: what a recreated pool or provider means for bindings and tokens (two separate policy updates to bind anew), ID token replay and the session lifetime, what the token endpoint's timing and 503 can reveal; verify each statement against a test

## 13. Second review round

- [x] 13.1 Make the declared reconciliation safe against concurrent API calls: providers written into the pool the run created (by UID, declared), administrators pinned only to a declared pool, API deletes of pools and providers conditioned on the UID that was read; verify use-case tests with a store that swaps the pool between calls, and store tests for the conditional delete
- [x] 13.2 Give issuer keys a lifetime: background refresh with discovery, refresh scheduled by a bad signature under a held key id, a fetched set replacing the cached one, a moved `jwks_uri` starting from the keys held; verify adapter tests for a withdrawn key, key material changed under the same id, and a failed first fetch at a new address
- [x] 13.3 Harden the detached fetches: a panic fails that fetch instead of the process, a request that raced a fetch uses its result, a caller leaving during a key fetch fails nobody else; verify adapter tests
- [x] 13.4 Refuse unknown keys under `federation` and `organization` with a values schema, and make the bootstrap command's use of the declared-federation loader testable and tested; verify `test/chart/validation.sh` and a command-level test
- [x] 13.5 Docs: what the 503 of the token endpoint means and reveals, when discovery and keys are refreshed; verify each statement against the code

## 14. Low-severity findings

- [x] 14.1 Keep one contested declared pool from blocking the rest of an installation run: reconcile every declared pool and removal, collecting the failures, then set the federated administrators without the members of pools that are not declared, then fail naming each pool not reconciled; verify a use-case test with two declared pools, one contested (the other updated, a removed pool deleted, a removed administrator without rights, the healthy pool's administrators pinned, the contested pool's not, a later run converging) and an envtest bootstrap test racing the replacement through the API
- [x] 14.2 Give cached issuer keys a hard maximum age of 24 hours since the last successful fetch: past it a token waits for a fetch, under the existing single fetch and throttle, and is answered unavailable when it cannot run or fails, carried keys of a moved `jwks_uri` included; verify adapter tests at 23 h and 25 h with the issuer unavailable, recovery once it answers, a moved key set, and the bound on fetches for a stream of tokens past the maximum age

## Workflow follow-up

- Next change: browser sign-in for `gcloud` (`/authorize`, `/sts/v1/oauthtoken`, refresh tokens,
  login configuration, provider client secret).
- In the cluster's GitOps repository: a realm with a client and a groups mapper at the identity
  provider, the declared pool and administrators in the cloud-in-k8s values, then the console's
  rollout.
- In cloud-portal: the end-to-end suite against cloud-in-k8s with federation.
