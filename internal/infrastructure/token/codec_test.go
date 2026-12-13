package token

import (
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	domainiam "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/token/tokentest"
)

const (
	email    = "builder@demo-project.iam.gserviceaccount.com"
	audience = "https://cloud.example.test/token"
)

var now = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func newCodec(t *testing.T) *Codec {
	t.Helper()
	signingKey, err := NewSigningKey()
	if err != nil {
		t.Fatal(err)
	}
	codec, err := NewCodec(signingKey)
	if err != nil {
		t.Fatal(err)
	}
	return codec
}

func newKey(t *testing.T) iam.GeneratedKey {
	t.Helper()
	key, err := KeyGenerator{}.Generate(email, now)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestAccessTokenRoundTrip(t *testing.T) {
	codec := newCodec(t)
	token, err := codec.IssueAccessToken(auth.Claims{Email: email, KeyID: "key-1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if token.Lifetime != time.Hour {
		t.Errorf("lifetime %v, want one hour", token.Lifetime)
	}
	parsed, err := codec.ParseAccessToken(token.Value, now.Add(59*time.Minute))
	if err != nil || parsed.Kind != domainiam.ServiceAccountIdentity || parsed.Claims.Email != email || parsed.Claims.KeyID != "key-1" {
		t.Fatalf("got %+v, %v", parsed, err)
	}
	if _, err := codec.ParseAccessToken(token.Value, now.Add(61*time.Minute)); err == nil || errors.Is(err, auth.ErrForeignToken) {
		t.Errorf("expired token: got %v, want a verification error", err)
	}
	if _, err := newCodec(t).ParseAccessToken(token.Value, now); err == nil || errors.Is(err, auth.ErrForeignToken) {
		t.Errorf("token signed by another platform key: got %v, want a verification error", err)
	}
}

// TestAccessTokenOfThePreviousVersion parses a token signed as the version before federation
// signed them, with no type claim: it is still a service account token.
func TestAccessTokenOfThePreviousVersion(t *testing.T) {
	codec := newCodec(t)
	previous := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
		"iss": "cloud-in-k8s", "sub": email, "kid": "key-1", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})
	raw, err := previous.SignedString(codec.signingKey)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := codec.ParseAccessToken(raw, now)
	if err != nil || parsed.Kind != domainiam.ServiceAccountIdentity || parsed.Claims != (auth.Claims{Email: email, KeyID: "key-1"}) {
		t.Errorf("got %+v, %v", parsed, err)
	}
}

var federated = auth.WorkforceClaims{
	Pool: "people", PoolUID: "8f1c2a4e-0000-4000-8000-000000000001",
	Provider: "corp-idp", ProviderUID: "8f1c2a4e-0000-4000-8000-000000000002", Subject: "alice",
	Groups: []string{"admins", "dev"}, Attributes: map[string]string{"team": "core"}, DisplayName: "Alice",
}

func TestWorkforceTokenRoundTrip(t *testing.T) {
	codec := newCodec(t)
	token, err := codec.IssueWorkforceToken(federated, 8*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if token.Lifetime != 8*time.Hour {
		t.Errorf("lifetime %v, want the session duration", token.Lifetime)
	}
	parsed, err := codec.ParseAccessToken(token.Value, now.Add(7*time.Hour))
	got := parsed.Workforce
	if err != nil || parsed.Kind != domainiam.WorkforceIdentity || got.Pool != federated.Pool || got.PoolUID != federated.PoolUID ||
		got.Provider != federated.Provider || got.ProviderUID != federated.ProviderUID || got.Subject != federated.Subject || !slices.Equal(got.Groups, federated.Groups) ||
		!maps.Equal(got.Attributes, federated.Attributes) || got.DisplayName != federated.DisplayName {
		t.Fatalf("got %+v, %v", parsed, err)
	}
	if parsed.Issuer != "cloud-in-k8s" || !parsed.IssuedAt.Equal(now.Truncate(time.Second)) || !parsed.ExpiresAt.Equal(now.Add(8*time.Hour).Truncate(time.Second)) {
		t.Errorf("registered claims: issuer %q, issued %v, expires %v", parsed.Issuer, parsed.IssuedAt, parsed.ExpiresAt)
	}
	var claims jwt.MapClaims
	if _, _, err := jwt.NewParser().ParseUnverified(token.Value, &claims); err != nil {
		t.Fatal(err)
	}
	if claims["sub"] != "principal://iam.googleapis.com/locations/global/workforcePools/people/subject/alice" ||
		claims["typ"] != "workforce" || claims["iss"] != "cloud-in-k8s" || claims["pool_uid"] != federated.PoolUID ||
		claims["provider_uid"] != federated.ProviderUID {
		t.Errorf("unexpected claims %v", claims)
	}
	if _, err := codec.ParseAccessToken(token.Value, now.Add(8*time.Hour+time.Minute)); err == nil || errors.Is(err, auth.ErrForeignToken) {
		t.Errorf("expired federated token: got %v, want a verification error", err)
	}
	if _, err := newCodec(t).ParseAccessToken(token.Value, now); err == nil || errors.Is(err, auth.ErrForeignToken) {
		t.Errorf("federated token signed by another platform key: got %v, want a verification error", err)
	}
}

func TestIssueWorkforceTokenRefusesWhatCannotBeParsed(t *testing.T) {
	codec := newCodec(t)
	with := func(change func(*auth.WorkforceClaims)) auth.WorkforceClaims {
		claims := federated
		change(&claims)
		return claims
	}
	cases := map[string]struct {
		claims   auth.WorkforceClaims
		lifetime time.Duration
	}{
		"no lifetime":            {federated, 0},
		"beyond twelve hours":    {federated, 12*time.Hour + time.Second},
		"no pool UID":            {with(func(c *auth.WorkforceClaims) { c.PoolUID = "" }), time.Hour},
		"no provider":            {with(func(c *auth.WorkforceClaims) { c.Provider = "" }), time.Hour},
		"no provider UID":        {with(func(c *auth.WorkforceClaims) { c.ProviderUID = "" }), time.Hour},
		"empty subject":          {with(func(c *auth.WorkforceClaims) { c.Subject = "" }), time.Hour},
		"subject over 127 bytes": {with(func(c *auth.WorkforceClaims) { c.Subject = string(make([]byte, 128)) }), time.Hour},
	}
	for name, tc := range cases {
		if _, err := codec.IssueWorkforceToken(tc.claims, tc.lifetime, now); err == nil {
			t.Errorf("%s: token issued", name)
		}
	}
}

func TestParseAccessTokenRefusesMalformedFederatedTokens(t *testing.T) {
	codec := newCodec(t)
	member := "principal://iam.googleapis.com/locations/global/workforcePools/people/subject/alice"
	base := func() jwt.MapClaims {
		return jwt.MapClaims{
			"iss": "cloud-in-k8s", "sub": member, "typ": "workforce", "pool": "people", "pool_uid": federated.PoolUID,
			"provider": "corp-idp", "provider_uid": federated.ProviderUID, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		}
	}
	cases := map[string]func(jwt.MapClaims){
		"unknown type":              func(c jwt.MapClaims) { c["typ"] = "workload" },
		"subject not a principal":   func(c jwt.MapClaims) { c["sub"] = email },
		"pool differs from subject": func(c jwt.MapClaims) { c["pool"] = "partners" },
		"no pool UID":               func(c jwt.MapClaims) { delete(c, "pool_uid") },
		"no provider":               func(c jwt.MapClaims) { delete(c, "provider") },
		"no provider UID":           func(c jwt.MapClaims) { delete(c, "provider_uid") },
	}
	for name, change := range cases {
		claims := base()
		change(claims)
		raw, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(codec.signingKey)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := codec.ParseAccessToken(raw, now); err == nil || errors.Is(err, auth.ErrForeignToken) {
			t.Errorf("%s: got %v, want a verification error", name, err)
		}
	}
}

func TestParseAccessTokenForeign(t *testing.T) {
	codec := newCodec(t)
	key := newKey(t)
	selfSigned := tokentest.Sign(t, key.PrivateKeyPEM, tokentest.JWT{KeyID: key.ID, Issuer: email, IssuedAt: now, Lifetime: time.Hour})
	for name, raw := range map[string]string{"garbage": "not-a-token", "empty": "", "rs256": selfSigned} {
		if _, err := codec.ParseAccessToken(raw, now); !errors.Is(err, auth.ErrForeignToken) {
			t.Errorf("%s: got %v, want ErrForeignToken", name, err)
		}
	}
}

func TestPeekServiceAccountJWT(t *testing.T) {
	codec := newCodec(t)
	key := newKey(t)
	raw := tokentest.Sign(t, key.PrivateKeyPEM, tokentest.JWT{KeyID: key.ID, Issuer: email, Audience: audience, IssuedAt: now, Lifetime: time.Hour})
	claims, err := codec.PeekServiceAccountJWT(raw)
	if err != nil || claims.Email != email || claims.KeyID != key.ID {
		t.Fatalf("got %+v, %v", claims, err)
	}
	if _, err := codec.PeekServiceAccountJWT("garbage"); err == nil {
		t.Error("garbage accepted")
	}
}

func TestVerifyServiceAccountJWT(t *testing.T) {
	codec := newCodec(t)
	key, otherKey := newKey(t), newKey(t)
	valid := tokentest.JWT{KeyID: key.ID, Issuer: email, Subject: email, Audience: audience, IssuedAt: now, Lifetime: time.Hour}
	with := func(change func(*tokentest.JWT)) tokentest.JWT {
		spec := valid
		change(&spec)
		return spec
	}
	check := auth.JWTCheck{Audiences: []string{audience, audience + "/"}, RequireSubject: true}

	cases := []struct {
		name    string
		spec    tokentest.JWT
		signer  []byte
		at      time.Time
		wantErr bool
	}{
		{"valid", valid, key.PrivateKeyPEM, now.Add(time.Minute), false},
		{"second accepted audience", with(func(j *tokentest.JWT) { j.Audience = audience + "/" }), key.PrivateKeyPEM, now, false},
		{"expired", valid, key.PrivateKeyPEM, now.Add(2 * time.Hour), true},
		{"wrong audience", with(func(j *tokentest.JWT) { j.Audience = "https://other.example.test/" }), key.PrivateKeyPEM, now, true},
		{"missing audience", with(func(j *tokentest.JWT) { j.Audience = "" }), key.PrivateKeyPEM, now, true},
		{"bad signature", valid, otherKey.PrivateKeyPEM, now, true},
		{"lifetime over one hour", with(func(j *tokentest.JWT) { j.Lifetime = time.Hour + time.Second }), key.PrivateKeyPEM, now, true},
		{"subject differs from issuer", with(func(j *tokentest.JWT) { j.Subject = "other@demo-project.iam.gserviceaccount.com" }), key.PrivateKeyPEM, now, true},
		{"issued in the future", with(func(j *tokentest.JWT) { j.IssuedAt = now.Add(time.Hour) }), key.PrivateKeyPEM, now, true},
		{"client clock a few seconds ahead", with(func(j *tokentest.JWT) { j.IssuedAt = now.Add(5 * time.Second) }), key.PrivateKeyPEM, now, false},
		{"just expired, within the allowed skew", valid, key.PrivateKeyPEM, now.Add(time.Hour + 5*time.Second), false},
	}
	for _, tc := range cases {
		raw := tokentest.Sign(t, tc.signer, tc.spec)
		err := codec.VerifyServiceAccountJWT(raw, key.CertificatePEM, check, tc.at)
		if tc.wantErr != (err != nil) {
			t.Errorf("%s: wantErr=%v, got %v", tc.name, tc.wantErr, err)
		}
	}

	assertion := with(func(j *tokentest.JWT) { j.Subject = "" })
	raw := tokentest.Sign(t, key.PrivateKeyPEM, assertion)
	if err := codec.VerifyServiceAccountJWT(raw, key.CertificatePEM, auth.JWTCheck{Audiences: []string{audience}}, now); err != nil {
		t.Errorf("assertion without subject rejected: %v", err)
	}
}

func TestNewCodecRejectsBadKeys(t *testing.T) {
	key := newKey(t)
	for name, pemBytes := range map[string][]byte{"not pem": []byte("hello"), "rsa key": key.PrivateKeyPEM} {
		if _, err := NewCodec(pemBytes); err == nil {
			t.Errorf("%s accepted as signing key", name)
		}
	}
}

func TestGeneratedKey(t *testing.T) {
	key := newKey(t)
	if len(key.ID) != 40 {
		t.Errorf("key id %q is not 40 hex characters", key.ID)
	}
	if !key.ValidAfter.Equal(now) || !key.ValidBefore.After(now.AddDate(9, 0, 0)) {
		t.Errorf("unexpected validity %v - %v", key.ValidAfter, key.ValidBefore)
	}
	if _, err := PublicKeyFromCertificate(key.CertificatePEM); err != nil {
		t.Errorf("certificate unusable: %v", err)
	}
}
