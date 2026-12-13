# Proposal

## Why

Every caller of the platform is a service account holding a key file. People cannot use the
platform as themselves, which is what the web console (cloud-portal) needs and what Google Cloud
offers through Workforce Identity Federation: sign in at the organisation's identity provider,
exchange that identity for a short-lived platform credential, and be authorized by IAM bindings
that name the person or their groups.

It is the first of two changes. This one makes a federated identity a first-class caller, from a
token an OIDC provider issued. The second adds the browser sign-in that `gcloud auth login
--login-config` drives, which makes the platform an OAuth authorization server in front of the
provider and has its own flow to prove.

## What Changes

- **Workforce pools and OIDC providers**, the Google resources and paths
  (`/iam/v1/locations/global/workforcePools/...`): create, get, list, update, delete for both,
  so that the unmodified `gcloud iam workforce-pools` commands work. Pools belong to the one
  organization of the installation, whose id is a chart value.
- **Pools and providers declared at installation**: the same resources listed in the chart
  values are created by the bootstrap and kept as declared at every upgrade; they are read-only
  through the API, so a GitOps installation stays the source of truth.
- **Security Token Service**: `POST /sts/v1/token` exchanges an ID token of a pool's provider for
  a platform access token (Google's token-exchange grant, form or JSON), and
  `POST /sts/v1/introspect` describes a token. Neither needs a bearer credential.
- **Federated callers**: an access token obtained that way authenticates API calls as
  `principal://iam.googleapis.com/locations/global/workforcePools/<pool>/subject/<subject>`,
  carrying the groups the provider's attribute mapping produced. It stops working when its pool
  or provider is disabled or deleted.
- **IAM**: policies accept and match `principal://` and `principalSet://` members (subject,
  group, mapped attribute, whole pool), in project policies and in the platform administrator
  policy. A binding is pinned to the pool it was granted in, as bindings are pinned to a service
  account today. **BREAKING** for nobody: these members were refused until now.
- **Federated platform administrators**: a chart value lists the members that get platform-wide
  rights, so the first person can create a project without a service account key.
- **Projects**: a federated creator becomes owner of the project they create.
- **Outbound trust is bounded**: the gateway fetches signing keys only from issuers the
  installation allows; a provider of any other issuer must carry its keys inline.
- New predefined roles `roles/iam.workforcePoolAdmin` and `roles/iam.workforcePoolViewer`.
- `gcloud auth login --cred-file` with a workforce credential configuration works against the
  platform, and the end-to-end suite proves it with the real `gcloud` and a test issuer.

Not in this change: browser sign-in (`gcloud auth login --login-config`, `/authorize`,
`/sts/v1/oauthtoken`, refresh tokens), SAML providers, workload identity pools, service account
impersonation, attribute conditions and CEL expressions in mappings, SCIM and pool deletion with
undelete. The second change covers the first item; the others are not planned.

## Capabilities

### New Capabilities

- `workforce-identity-federation`: workforce pools and their OIDC providers, the exchange of a
  provider's ID token for a platform access token, token introspection, and the mapping of
  token claims to a federated principal.

### Modified Capabilities

- `authentication`: federated access tokens authenticate API calls, and stop working with their
  pool or provider.
- `iam`: `principal://` and `principalSet://` members are accepted, validated, pinned to their
  pool and matched against federated callers; two predefined roles for workforce pools.
- `resource-manager`: a federated creator becomes owner of the project.
- `platform-delivery`: pools, providers and federated administrators declared in the chart
  values; the issuers the gateway may fetch keys from.
- `api-gateway`: endpoints that take no bearer credential are part of the API description.

## Impact

- Branch: `feat/workforce-identity-federation`.
- Domain and application: the caller becomes a service account or a federated principal
  (`internal/application/auth`, `internal/domain/iam`); new use cases for pools, providers and
  the token exchange.
- Infrastructure: two cluster-scoped custom resources (`IAMWorkforcePool`,
  `IAMWorkforcePoolProvider`) with generated CRDs, their stores, an OIDC ID-token verifier (the
  gateway's first outbound HTTP calls), new handlers under `iamv1` and a new `stsv1` package, a
  router entry for public endpoints, the access-token codec, the project controller.
- New Go dependency: `github.com/coreos/go-oidc/v3` (and `go-jose`, which it brings).
- Chart: values for the organization id, declared pools, administrators and allowed issuers;
  RBAC for the two new kinds; the bootstrap job. Egress from the gateway to the allowed issuers
  becomes a requirement of the installation.
- Stored data: `Project.spec.creator` may now hold a principal identifier; existing objects are
  unchanged.
- Docs: `docs/authentication.md` is rewritten; README, DEEP.md, `docs/install.md`,
  `docs/services/iam.md` and a new `docs/services/sts.md`.
- Consumers: cloud-portal already sends this token exchange; nothing changes for `gcloud` and
  Terraform users with service account keys.
