# Authentication

The platform has two kinds of caller:

- a **service account**, holding a key file, as Google service accounts do;
- a **person**, signed in at the organisation's OpenID Connect identity provider and federated
  through a **workforce pool**, as Google's Workforce Identity Federation does.

Both end with a platform access token sent as `Authorization: Bearer …`, and both are authorized
by the same IAM policies: a service account as `serviceAccount:<email>`, a person as
`principal://iam.googleapis.com/locations/global/workforcePools/<pool>/subject/<subject>`, and
through the groups and attributes their identity provider gave them (see
[IAM](services/iam.md#how-authorization-works)).

Google user login (`gcloud auth login` with a Google account) cannot work against anything but
Google. **Browser sign-in through a workforce pool (`gcloud auth login --login-config`) is not
implemented yet**: a person signs in with a credential configuration that reads an ID token from
a file or a command, as shown [below](#signing-in-with-gcloud).

## Service accounts

### Key files

Creating a key (`gcloud iam service-accounts keys create`, the Terraform
`google_service_account_key` resource, or the bootstrap) returns a key file in Google's format:

```json
{
  "type": "service_account",
  "project_id": "demo-project",
  "private_key_id": "0123456789abcdef0123456789abcdef01234567",
  "private_key": "-----BEGIN PRIVATE KEY-----\n...",
  "client_email": "builder@demo-project.iam.gserviceaccount.com",
  "client_id": "123456789012345678901",
  "token_uri": "https://cloud.example.com/token",
  "universe_domain": "googleapis.com"
}
```

The only difference from a Google key is `token_uri`, which points at this platform. The
platform keeps the public half only (as a self-signed X.509 certificate); the private key
exists nowhere but in the file handed to the caller.

### Token endpoint

`POST /token` implements the OAuth 2.0 JWT-bearer grant, as `oauth2.googleapis.com/token` does:

```sh
curl --silent https://cloud.example.com/token \
  --data-urlencode grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer \
  --data-urlencode assertion="${ASSERTION}"
# {"access_token":"…","token_type":"Bearer","expires_in":3600}
```

Client and gateway clocks may differ by up to 30 seconds.

The assertion is an RS256 JWT signed with the service account key: `kid` header set to the
key id, `iss` set to the account email, a lifetime of at most one hour, and `aud` set to either
this token endpoint or `https://oauth2.googleapis.com/token`. The second value is accepted
because Google's auth libraries always write it, whatever the key file's `token_uri` says.

Every refusal answers `400 {"error": "invalid_grant"}` with the same description, so the
endpoint does not reveal which accounts or keys exist. The actual reason is in the gateway log
(`token exchange refused`).

### Calling the API

The gateway accepts two bearer credentials of a service account:

1. an **access token** from the token endpoint, valid one hour;
2. a **self-signed JWT**: RS256, signed with the service account key, `iss` and `sub` both the
   account email, at most one hour, and `aud` set to the gateway's base URL or to the service
   endpoint being called (`https://<host>/iam/`). Google libraries switch to this form on their
   own in some configurations.

### Revocation

Each call re-checks that the key behind the credential still exists and is within its
validity, that its service account is enabled and is the very account the key was issued to
(not a later one of the same name), and that its project is active.
Deleting a key, disabling or deleting an account, or deleting a project therefore cuts off
tokens that were already issued, on their next use.

## People: workforce identity federation

### Pools and providers

A **workforce pool** groups the people of one or several identity providers. It belongs to the
one organization of the installation (the chart value `organization.id`, `0` by default), lives
at `locations/global/workforcePools/<pool>`, and sets the **session duration** of the access
tokens obtained through it: 15 minutes to 12 hours, one hour by default.

An **OIDC provider** of a pool names the identity provider: its issuer (`oidc.issuerUri`), the
client id its ID tokens are issued for (`oidc.clientId`), the **attribute mapping** that turns
the claims of an ID token into a person, and optionally its signing keys inline
(`oidc.jwksJson`). The mapping selects claims; it does not compute:

| Key | Value | Gives |
|---|---|---|
| `google.subject` (required) | `assertion.<claim>`, a string of at most 127 bytes | the subject of the person's principal identifier |
| `google.groups` | `assertion.<claim>`, a list of strings or one string, at most 100 groups | the groups that `principalSet://…/group/<group>` members match |
| `google.display_name` | `assertion.<claim>` | a display name |
| `attribute.<name>` | `assertion.<claim>`, a string | the attributes that `principalSet://…/attribute.<name>/<value>` members match, at most 50 |

Pools and providers are created with `gcloud iam workforce-pools` (see
[IAM](services/iam.md#workforce-pools-and-providers)) or declared in the chart values
([install guide](install.md#workforce-identity-federation)); declared ones are read-only
through the API.

### Where the signing keys come from

The platform verifies an ID token with the provider's inline keys when it has some, and
otherwise with the keys its issuer publishes, found through the issuer's discovery document
(`<issuer>/.well-known/openid-configuration`). The gateway fetches keys **only** from the issuers
of declared providers and from those listed in `federation.allowedIssuers`, only over HTTPS,
only on the issuer's own host (a `jwks_uri` or a redirect elsewhere is refused), within ten
seconds. A provider created through the API must carry its keys inline unless its issuer is in
`federation.allowedIssuers`, even when a declared provider has the same issuer: otherwise
creating a provider would be a way to make the gateway fetch a URL of one's choice.

Fetched keys are cached, and a token signed with a key the gateway holds never waits for the
issuer, even while it is slow. The gateway fetches the keys again for a token naming a key id it
does not hold (or naming none and verifying with none of its keys), which is how a key rotation
at the issuer is followed; one fetch runs at a time, and the next one waits **five seconds after
the last one ended**: anyone may post a token to the exchange, and a token naming an unknown key
must not make the gateway call the issuer at the caller's pace. A token that would need a fetch
during those five seconds is answered `503`, which clients retry, so a key the issuer has just
published is never refused for good. A failed discovery is retried after the same delay.

Discovery and keys also have a lifetime of an hour. They are refreshed on the first exchange
after it has passed, not on a timer: the discovery and the keys are fetched again in the
background, and a token the keys held verify does not wait for that, the former keys serving
until the fetch completes, and still serving if it fails. A fetched key set replaces the one held, so **a
key the issuer withdraws stops being accepted once a fetch made after that hour has
succeeded**, without a restart. Until then it is still accepted: on the first exchanges past
the hour, which are verified with the keys held while the fetch runs, and while the issuer
cannot be fetched, but **for at most 24 hours after the last successful fetch**. Past that
maximum age the keys held verify nothing: every exchange through the issuer's providers needs a
fetch first, under the same one-at-a-time and five-second bounds, and is answered `503` until a
fetch succeeds, never verified with the old keys. Keys carried over to a key set at a new
address keep the age of their fetch. To cut a compromised key off at once, disable the provider. A token
naming a key the gateway holds, with a signature that does not verify, is refused at once; when
the keys are at least a minute old it also makes the gateway fetch them again in the background,
so key material the issuer changed under the same key id is accepted once that fetch completed.
An issuer that moves its keys to another address is followed, and the keys found before keep
serving until those at the new address are fetched. Neither a fetch nor a discovery is cut short
by a client that disconnects: other requests wait for it.

### Token exchange

`POST /sts/v1/token` exchanges an ID token for a platform access token. It takes no bearer
credential, accepts a form or a JSON body, and accepts and ignores client authentication
(`gcloud` sends its own client id as HTTP Basic). The parameters are Google's:

| Parameter | Value |
|---|---|
| `grant_type` | `urn:ietf:params:oauth:grant-type:token-exchange` |
| `audience` | `//iam.googleapis.com/locations/global/workforcePools/<pool>/providers/<provider>` |
| `subject_token` | the ID token |
| `subject_token_type` | `urn:ietf:params:oauth:token-type:id_token` (or `…:jwt`) |
| `requested_token_type` | `urn:ietf:params:oauth:token-type:access_token`, or left out |
| `scope`, `options` | accepted and ignored |

The answer is `{"access_token": "…", "issued_token_type":
"urn:ietf:params:oauth:token-type:access_token", "token_type": "Bearer", "expires_in": 3600}`.
`gcloud` and Google's client libraries send this exchange by themselves from a credential
configuration ([below](#signing-in-with-gcloud)).

The ID token must be signed by the provider's issuer, name it as `iss`, hold the provider's
client id in `aud`, and be unexpired (30 seconds of leeway). The pool and the provider must both
exist and be enabled. A token that does not verify or cannot be mapped, and a pool or provider
that does not exist or is disabled, all answer the same `400 {"error": "invalid_grant"}`, so
the endpoint does not reveal which pools and providers exist; the reason is in the gateway log,
without the token. An issuer whose keys cannot be
fetched answers `503`, and so does a token naming a key the gateway does not hold yet when the
keys were fetched less than five seconds ago. The details are in
[docs/services/sts.md](services/sts.md), including what response times and that `503` can still
tell an anonymous caller: pool and provider ids are not secrets.

The access token lasts the pool's session duration, not the ID token's lifetime, and carries the
person's subject, groups and attributes as mapped at the exchange. As at Google, an ID token is
not single-use: it can be exchanged again and again until it expires, and each exchange yields
an access token valid for the full session duration, however little of the ID token's own
lifetime remains.

### Introspection

`POST /sts/v1/introspect` with a form field `token` says whether a token is an active federated
access token, and whose: `{"active": true, "username": "principal://…/subject/alice", "exp": …,
"iat": …, "iss": …, "token_type": "Bearer"}`, and `{"active": false}` for anything else. It
takes no bearer credential. `gcloud` calls it after an exchange: the `username` is the account
it shows.

### Signing in with gcloud

A person signs in with a **workforce credential configuration** whose token and introspection
addresses are the platform's. `gcloud` writes one, then the two addresses are rewritten:

```sh
gcloud iam workforce-pools create-cred-config \
  locations/global/workforcePools/people/providers/corp-idp \
  --subject-token-type=urn:ietf:params:oauth:token-type:id_token \
  --credential-source-file="$PWD/id-token.jwt" \
  --workforce-pool-user-project=demo-project --output-file=people-alice.json.google
jq --arg token_url https://cloud.example.com/sts/v1/token \
  --arg token_info_url https://cloud.example.com/sts/v1/introspect \
  '.token_url = $token_url | .token_info_url = $token_info_url' \
  people-alice.json.google > people-alice.json
gcloud auth login --cred-file=people-alice.json
gcloud projects list
```

`id-token.jwt` holds an ID token of the provider, obtained from the identity provider by
whatever means it offers; `gcloud` reads the file again whenever it needs a new access token.
`--workforce-pool-user-project` is required by `gcloud` and ignored by the platform. The same
credential configuration works with Google's client libraries
(`GOOGLE_APPLICATION_CREDENTIALS`), which send the same exchange.

### What revocation means for a person

The identity provider is consulted when a token is exchanged, not afterwards:

- **Disabling or deleting the provider or the pool** cuts off every token obtained through it
  on its next use, and no new one can be obtained. A pool or a provider deleted and created
  again under the same id does not revive the tokens of the deleted one, and bindings granted
  to a deleted pool match nobody in the pool created again (see
  [IAM](services/iam.md#differences-from-google-cloud) for how to bind it anew).
- **Removing a person, or a group membership, at the identity provider** takes effect at their
  next exchange: a token already issued keeps working, with the groups it was issued with, until
  it expires, at most the pool's session duration.
- Removing a binding from a policy takes effect on the next call.

## Things to know

- The Terraform Google provider calls Google's own `userinfo` endpoint with whatever token it
  holds, to print the caller's email. That call fails harmlessly, but it does mean a platform
  access token is sent to Google once per run. It is a signed JWT naming the caller and is
  useless anywhere but on this platform.
- An ID token of the identity provider is never accepted as a bearer credential on an API call:
  it must be exchanged first.
- The platform signing key lives in the Secret `cloud-in-k8s-signing-key`. Deleting it and
  restarting the gateway invalidates every access token, of service accounts and of people alike;
  key files and credential configurations keep working.
