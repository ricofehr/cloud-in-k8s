package token

import (
	"errors"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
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
	claims, err := codec.ParseAccessToken(token.Value, now.Add(59*time.Minute))
	if err != nil || claims.Email != email || claims.KeyID != "key-1" {
		t.Fatalf("got %+v, %v", claims, err)
	}
	if _, err := codec.ParseAccessToken(token.Value, now.Add(61*time.Minute)); err == nil || errors.Is(err, auth.ErrForeignToken) {
		t.Errorf("expired token: got %v, want a verification error", err)
	}
	if _, err := newCodec(t).ParseAccessToken(token.Value, now); err == nil || errors.Is(err, auth.ErrForeignToken) {
		t.Errorf("token signed by another platform key: got %v, want a verification error", err)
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
