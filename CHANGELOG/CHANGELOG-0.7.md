# v0.7.1

## Changes by Kind

### Bug Fix

- Merge the OpenSpec archive PR through the ruleset admin bypass, so the archive workflow no longer fails while required checks are pending

# v0.7.0

## Changes by Kind

### Improvement

- Add workforce pools and OIDC providers, through the Google API paths or declared in the chart values
- Add the Security Token Service, exchanging a provider's ID token for a platform access token, and token introspection
- Accept principal:// and principalSet:// members in IAM policies, and federated platform administrators from the chart values
- Support gcloud auth login with a workforce credential configuration file
