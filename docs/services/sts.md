# Security Token Service

The gateway serves the two methods of Google's **Security Token Service v1** that workforce
identity federation needs, under `/sts/`. Neither takes a bearer credential: they are how a
person gets one. Both are listed in `/openapi.json` with `security: []`, and neither can be
called from inside a batch request (a batch part naming them is answered as an unknown method).
How they fit with pools, providers and `gcloud` is in [docs/authentication.md](../authentication.md).

## Supported methods

| Method | Path | Requires |
|---|---|---|
| `v1.token` | `POST /sts/v1/token` | an ID token signed by an enabled provider of an enabled workforce pool |
| `v1.introspect` | `POST /sts/v1/introspect` | nothing |

Parameters are read from the body, as a form (`application/x-www-form-urlencoded`) or as a JSON
object (`application/json`, where Google's camelCase names such as `subjectToken` are read too),
of at most 1 MiB. Parameters in the query string are ignored, so that a token never lands in an
access log. HTTP Basic client authentication, which `gcloud` sends with its own public client
id, is accepted and ignored; a caller without it is served the same. Answers carry
`Cache-Control: no-store`.

### `POST /sts/v1/token`

| Parameter | Required | Value |
|---|---|---|
| `grant_type` | yes | `urn:ietf:params:oauth:grant-type:token-exchange` |
| `audience` | yes | `//iam.googleapis.com/locations/global/workforcePools/<pool>/providers/<provider>` |
| `subject_token` | yes | the ID token; surrounding whitespace, such as the newline of a file, is trimmed |
| `subject_token_type` | yes | `urn:ietf:params:oauth:token-type:id_token` or `urn:ietf:params:oauth:token-type:jwt` |
| `requested_token_type` | no | `urn:ietf:params:oauth:token-type:access_token` |
| `scope`, `options` | no | accepted and ignored, `userProject` included |

Answer:

```json
{
  "access_token": "…",
  "issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
  "token_type": "Bearer",
  "expires_in": 3600
}
```

`expires_in` is the pool's session duration. The access token is a JWT the platform signs; it
names the principal (`principal://iam.googleapis.com/locations/global/workforcePools/<pool>/subject/<subject>`),
the pool and the unique id of that pool, the provider, and the groups, attributes and display
name the attribute mapping produced.

### `POST /sts/v1/introspect`

| Parameter | Required | Value |
|---|---|---|
| `token` | yes | the token to describe |
| `token_type_hint` | no | accepted and ignored |

For a federated access token that is still valid, of an existing and enabled pool and provider:

```json
{
  "active": true,
  "username": "principal://iam.googleapis.com/locations/global/workforcePools/people/subject/alice",
  "exp": 1797120000,
  "iat": 1797116400,
  "iss": "cloud-in-k8s",
  "token_type": "Bearer"
}
```

For anything else (an expired, forged or revoked token, a service account token, an ID token,
an empty or unreadable request): `200 {"active": false}` and nothing more.

## Errors

The token endpoint answers errors in the OAuth 2.0 format, `{"error": …, "error_description": …}`:

| HTTP | `error` | When |
|---|---|---|
| 400 | `unsupported_grant_type` | `grant_type` is not the token-exchange grant |
| 400 | `invalid_request` | the body is unreadable; a JSON body gives one parameter in both spellings (`subject_token` and `subjectToken`); `subject_token_type` or `requested_token_type` is not served; `subject_token` is empty; `audience` does not name a workforce pool provider |
| 400 | `invalid_grant` | the pool or the provider does not exist or is disabled; the ID token is expired, signed by another key, issued by another issuer or for another client; the mapped subject is missing, empty or longer than 127 bytes; the token maps to more than 100 groups or 50 attributes, or to a group, attribute or display name that is not a usable string |
| 503 | `temporarily_unavailable` | the provider's issuer could not be reached for its keys, or was tried less than five seconds ago and could not be reached then; or the ID token names a key the gateway does not hold yet and the keys were fetched less than five seconds ago, so they may not be fetched again for a few seconds: retry |
| 500 | `server_error` | the platform's own datastore failed |

Every `invalid_grant` carries the same description, whatever the reason, so the endpoint does
not tell which pools and providers exist or why a token was refused. The gateway logs the reason
(`token exchange refused`), cut to a few hundred bytes since it quotes claims the caller chose,
and never the token.

What an anonymous caller can still learn: the body is the same for every refused identity, but
not the response time, nor a `503`. An unknown pool, a disabled pool, an unknown provider in a
known pool and a disabled provider are refused before any verification, while an enabled provider
is refused only after the ID token is verified, and its first exchange may wait for the issuer.
A `503` is answered when the issuer cannot be reached, and also when a token names a key the
gateway does not hold yet and may not fetch again for a few seconds; either way it says that the
pool and the provider exist, enabled, and that the provider's keys come from an issuer. An
anonymous caller can thus learn which pool and provider ids exist and make the gateway fetch keys
from an issuer (at most once every five seconds per issuer): pool and provider ids are not
secrets.

An ID token is not single-use: as at Google, it can be exchanged again until it expires, and
every exchange yields an access token valid for the pool's full session duration, whatever
remains of the ID token's lifetime.

## Differences from Google Cloud

- **Workforce pools only.** Workload identity pools, service account impersonation
  (`service_account_impersonation_url`) and the `/v1/oauthtoken` endpoint of browser sign-in are
  not served: `gcloud auth login --login-config` does not work yet.
- **ID tokens only.** The subject token is an OIDC ID token; SAML assertions and access tokens
  of the identity provider are refused.
- **No attribute conditions.** Every ID token of an enabled provider that maps to a usable
  subject is accepted; the attribute mapping selects claims and evaluates no expression.
- **Limits are refusals.** More than 100 groups refuse the exchange rather than truncating
  them, so authorization never works on a partial membership.
- **Introspection** says only whether a token is active, and whose; it does not return scopes
  or a client id.
- **Keys** are fetched only from the issuers the installation allows (those of declared
  providers and `federation.allowedIssuers`), over HTTPS, on the issuer's own host, and at most
  once every five seconds per issuer: for a token naming a key the gateway does not hold, and in
  the background on the first exchange after the keys are an hour old, or after a bad signature
  under a key id the gateway holds once its keys are a minute old. Discovery and keys are
  refreshed on exchanges, not on a timer. A key the issuer withdraws stops being accepted once a
  fetch made after that hour has succeeded: the exchanges that trigger and overlap that fetch
  are still verified with the keys held, and so is every exchange while the issuer cannot be
  fetched, for at most 24 hours after the last successful fetch: past that, the keys held verify
  nothing and exchanges answer `503` until a fetch succeeds. A failing discovery is retried on its own five-second delay, so an issuer can see up
  to two requests in that time.
