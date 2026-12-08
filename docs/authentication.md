# Authentication

Every caller of the platform is a **service account**. Google user login
(`gcloud auth login`) cannot work against anything but Google and is out of scope.

## Key files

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

## Token endpoint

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

## Calling the API

The gateway accepts two bearer credentials in `Authorization: Bearer …`:

1. an **access token** from the token endpoint, valid one hour;
2. a **self-signed JWT**: RS256, signed with the service account key, `iss` and `sub` both the
   account email, at most one hour, and `aud` set to the gateway's base URL or to the service
   endpoint being called (`https://<host>/iam/`). Google libraries switch to this form on their
   own in some configurations.

## Revocation

Each call re-checks that the key behind the credential still exists and is within its
validity, that its service account is enabled and is the very account the key was issued to
(not a later one of the same name), and that its project is active.
Deleting a key, disabling or deleting an account, or deleting a project therefore cuts off
tokens that were already issued, on their next use.

## Things to know

- The Terraform Google provider calls Google's own `userinfo` endpoint with whatever token it
  holds, to print the caller's email. That call fails harmlessly, but it does mean a platform
  access token is sent to Google once per run. It is a signed JWT naming the service account
  and is useless anywhere but on this platform.
- The platform signing key lives in the Secret `cloud-in-k8s-signing-key`. Deleting it and
  restarting the gateway invalidates every access token; key files keep working.
