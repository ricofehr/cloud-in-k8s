// Package oidcverify verifies the ID tokens of workforce pool providers with go-oidc: against
// the keys a provider carries inline, or against the keys its issuer publishes, fetched over
// HTTPS from the issuer's own host and only for an issuer the installation allows.
package oidcverify
