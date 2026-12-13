package stsv1_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/apptest"
	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/sts"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi/stsv1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/oidcverify/oidctest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/token"
)

const (
	clientID = "cloud-portal"
	// gcloudClient is HTTP Basic client authentication as gcloud sends it, with a public
	// client id of its own.
	gcloudClient = "Basic Z2Nsb3VkLWNsaWVudDpub3Qtc2VjcmV0"
)

var audience = iam.WorkforceProviderAudience("people", "corp-idp")

type fixture struct {
	t        *testing.T
	handlers map[string]http.Handler
	issuer   *oidctest.Issuer
	memory   *apptest.Memory
	codec    *token.Codec
	verifier *switchableVerifier
}

// switchableVerifier verifies with the real adapter, or fails as an unreachable issuer would.
type switchableVerifier struct {
	sts.IDTokenVerifier
	unreachable bool
}

func (v *switchableVerifier) Verify(ctx context.Context, provider iam.WorkforcePoolProvider, raw string) (map[string]any, error) {
	if v.unreachable {
		return nil, fmt.Errorf("%w: connection refused", sts.ErrIssuerUnavailable)
	}
	return v.IDTokenVerifier.Verify(ctx, provider, raw)
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	issuer := oidctest.New(t)
	memory := apptest.NewMemory()
	if _, err := memory.Pools.Create(ctx, iam.WorkforcePool{ID: "people", Parent: "organizations/0", SessionDuration: 2 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	if _, err := memory.Providers.Create(ctx, iam.WorkforcePoolProvider{
		Pool: "people", ID: "corp-idp", IssuerURI: issuer.URL(), ClientID: clientID,
		AttributeMapping: map[string]string{iam.MappingSubject: "assertion.sub", iam.MappingGroups: "assertion.groups"},
	}); err != nil {
		t.Fatal(err)
	}
	signingKey, err := token.NewSigningKey()
	if err != nil {
		t.Fatal(err)
	}
	codec, err := token.NewCodec(signingKey)
	if err != nil {
		t.Fatal(err)
	}
	verifier := &switchableVerifier{IDTokenVerifier: oidcverify.New([]string{issuer.URL()}, oidcverify.WithTransport(issuer.Transport()))}
	authentication := &auth.Service{Pools: memory.Pools, Providers: memory.Providers, Codec: codec, Now: time.Now}
	handler := &stsv1.Handler{STS: &sts.Service{
		Pools: memory.Pools, Providers: memory.Providers, Verifier: verifier, Issuer: codec, Tokens: authentication, Now: time.Now,
	}}
	return &fixture{t: t, handlers: handler.Public(), issuer: issuer, memory: memory, codec: codec, verifier: verifier}
}

func (f *fixture) idToken(subject string) string {
	return f.issuer.Sign(f.t, f.issuer.Claims(subject, clientID))
}

type reply struct {
	status  int
	header  http.Header
	body    map[string]any
	rawBody string
}

func (f *fixture) post(path, contentType, body string, header http.Header) reply {
	f.t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header = header.Clone()
	if request.Header == nil {
		request.Header = http.Header{}
	}
	request.Header.Set("Content-Type", contentType)
	recorder := httptest.NewRecorder()
	handler, found := f.handlers[path]
	if !found {
		f.t.Fatalf("no handler for %s", path)
	}
	handler.ServeHTTP(recorder, request)
	decoded := reply{status: recorder.Code, header: recorder.Header(), rawBody: recorder.Body.String()}
	if err := json.Unmarshal(recorder.Body.Bytes(), &decoded.body); err != nil {
		f.t.Fatalf("%s answered %d with a body that is not JSON: %s", path, recorder.Code, recorder.Body)
	}
	return decoded
}

func exchangeForm(subjectToken string, change func(url.Values)) string {
	form := url.Values{
		"grant_type": {sts.GrantTypeTokenExchange}, "audience": {audience}, "subject_token": {subjectToken},
		"subject_token_type": {sts.TokenTypeIDToken}, "requested_token_type": {sts.TokenTypeAccessToken},
		"scope": {"https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/userinfo.email"},
	}
	if change != nil {
		change(form)
	}
	return form.Encode()
}

const formType = "application/x-www-form-urlencoded"

func (f *fixture) exchange(body string) reply {
	return f.post("/sts/v1/token", formType, body, http.Header{"Authorization": {gcloudClient}})
}

func wantOAuthError(t *testing.T, name string, got reply, status int, code string) {
	t.Helper()
	if got.status != status || got.body["error"] != code || got.body["access_token"] != nil {
		t.Errorf("%s: got %d %v, want %d %s", name, got.status, got.body, status, code)
	}
}

// TestExchangeAsGcloudDoes posts the form gcloud sends for a workforce credential file: a
// subject token read from a file with its trailing newline, several scopes, options, and HTTP
// Basic client authentication.
func TestExchangeAsGcloudDoes(t *testing.T) {
	f := newFixture(t)
	answer := f.exchange(exchangeForm(f.idToken("alice")+"\n", func(form url.Values) {
		form.Set("options", `{"userProject":"demo-project"}`)
	}))
	accessToken, _ := answer.body["access_token"].(string)
	if answer.status != http.StatusOK || accessToken == "" || answer.body["issued_token_type"] != sts.TokenTypeAccessToken ||
		answer.body["token_type"] != "Bearer" || answer.body["expires_in"] != float64(7200) || answer.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("exchange: %d %v %v", answer.status, answer.header, answer.body)
	}
	parsed, err := f.codec.ParseAccessToken(accessToken, time.Now())
	if err != nil || parsed.Workforce.Subject != "alice" || parsed.Workforce.Pool != "people" {
		t.Errorf("the access token: %+v, %v", parsed, err)
	}

	introspected := f.post("/sts/v1/introspect", formType, url.Values{"token": {accessToken}, "token_type_hint": {"access_token"}}.Encode(),
		http.Header{"Authorization": {gcloudClient}})
	if introspected.status != http.StatusOK || introspected.body["active"] != true ||
		introspected.body["username"] != iam.WorkforceSubjectMember("people", "alice") || introspected.body["exp"] == nil ||
		introspected.body["iat"] == nil || introspected.body["iss"] != "cloud-in-k8s" || introspected.body["token_type"] != "Bearer" {
		t.Errorf("introspection: %d %v", introspected.status, introspected.body)
	}
}

// TestIDTokensAreNotSingleUse exchanges one ID token, which has a few minutes left, twice: both
// exchanges succeed, and each access token lasts the pool's full session duration.
func TestIDTokensAreNotSingleUse(t *testing.T) {
	f := newFixture(t)
	idToken := f.idToken("alice")
	for _, attempt := range []string{"first exchange", "the same ID token again"} {
		answer := f.exchange(exchangeForm(idToken, nil))
		if answer.status != http.StatusOK || answer.body["access_token"] == nil || answer.body["expires_in"] != float64(7200) {
			t.Errorf("%s: %d %v, want an access token for the session duration of the pool", attempt, answer.status, answer.body)
		}
	}
}

func TestExchangeAsJSON(t *testing.T) {
	f := newFixture(t)
	for name, body := range map[string]map[string]any{
		"snake case": {
			"grant_type": sts.GrantTypeTokenExchange, "audience": audience, "subject_token": f.idToken("alice"),
			"subject_token_type": sts.TokenTypeJWT, "scope": "https://www.googleapis.com/auth/cloud-platform",
		},
		"camel case with options as an object": {
			"grantType": sts.GrantTypeTokenExchange, "audience": audience, "subjectToken": f.idToken("alice"),
			"subjectTokenType": sts.TokenTypeIDToken, "requestedTokenType": sts.TokenTypeAccessToken,
			"options": map[string]any{"userProject": "demo-project"},
		},
	} {
		raw, _ := json.Marshal(body)
		answer := f.post("/sts/v1/token", "application/json; charset=utf-8", string(raw), nil)
		if answer.status != http.StatusOK || answer.body["access_token"] == nil {
			t.Errorf("%s: %d %v", name, answer.status, answer.body)
		}
	}
	answer := f.post("/sts/v1/token", "application/json", `{"grant_type": 1}`, nil)
	wantOAuthError(t, "a parameter that is not a string", answer, http.StatusBadRequest, "invalid_request")
	answer = f.post("/sts/v1/token", "application/json", `{not json`, nil)
	wantOAuthError(t, "a body that is not JSON", answer, http.StatusBadRequest, "invalid_request")

	// Both spellings of a parameter, even with the same value, are refused: which one would win
	// would depend on the order of a map.
	for snake, camel := range map[string]string{
		"grant_type": "grantType", "subject_token": "subjectToken", "subject_token_type": "subjectTokenType", "requested_token_type": "requestedTokenType",
	} {
		body := map[string]any{
			"grant_type": sts.GrantTypeTokenExchange, "audience": audience, "subject_token": f.idToken("alice"),
			"subject_token_type": sts.TokenTypeIDToken, "requested_token_type": sts.TokenTypeAccessToken,
		}
		body[camel] = body[snake]
		raw, _ := json.Marshal(body)
		answer := f.post("/sts/v1/token", "application/json", string(raw), nil)
		wantOAuthError(t, "both "+snake+" and "+camel, answer, http.StatusBadRequest, "invalid_request")
		if description, _ := answer.body["error_description"].(string); !strings.Contains(description, snake) {
			t.Errorf("both %s and %s: the refusal names the parameter: %v", snake, camel, answer.body)
		}
	}
}

// TestRefusalReasonsAreBounded sends ID tokens whose issuer and audience are long values of the
// caller's choosing: the refusal is logged with a bounded reason, and still without the token.
func TestRefusalReasonsAreBounded(t *testing.T) {
	f := newFixture(t)
	logs := captureLogs(t)
	chosen := strings.Repeat("x", 20000)
	for name, change := range map[string]func(map[string]any){
		"long issuer":   func(claims map[string]any) { claims["iss"] = "https://idp.example.com/" + chosen },
		"long audience": func(claims map[string]any) { claims["aud"] = chosen },
	} {
		logs.Reset()
		claims := f.issuer.Claims("alice", clientID)
		change(claims)
		idToken := f.issuer.Sign(t, claims)
		wantOAuthError(t, name, f.exchange(exchangeForm(idToken, nil)), http.StatusBadRequest, "invalid_grant")
		logged := logs.String()
		if !strings.Contains(logged, "token exchange refused") || strings.Contains(logged, idToken) || len(logged) > 1024 {
			t.Errorf("%s: the refusal is logged with a bounded reason and without the token, in %d bytes:\n%.2000s", name, len(logged), logged)
		}
	}
}

func TestUnsupportedRequests(t *testing.T) {
	f := newFixture(t)
	idToken := f.idToken("alice")
	wantOAuthError(t, "grant type", f.exchange(exchangeForm(idToken, func(form url.Values) {
		form.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
	})), http.StatusBadRequest, "unsupported_grant_type")
	for name, change := range map[string]func(url.Values){
		"subject token type":   func(form url.Values) { form.Set("subject_token_type", "urn:ietf:params:oauth:token-type:saml2") },
		"requested token type": func(form url.Values) { form.Set("requested_token_type", sts.TokenTypeIDToken) },
		"audience of no provider": func(form url.Values) {
			form.Set("audience", "//iam.googleapis.com/locations/global/workforcePools/people")
		},
		"missing subject token":    func(form url.Values) { form.Del("subject_token") },
		"missing audience":         func(form url.Values) { form.Del("audience") },
		"missing subject tok type": func(form url.Values) { form.Del("subject_token_type") },
	} {
		answer := f.exchange(exchangeForm(idToken, change))
		wantOAuthError(t, name, answer, http.StatusBadRequest, "invalid_request")
		if description, _ := answer.body["error_description"].(string); description == "" {
			t.Errorf("%s: an invalid request says what is wrong", name)
		}
	}
	tooLarge := exchangeForm(idToken, func(form url.Values) { form.Set("scope", strings.Repeat("s", 1<<20)) })
	wantOAuthError(t, "body over 1 MiB", f.exchange(tooLarge), http.StatusBadRequest, "invalid_request")

	query := httptest.NewRequest(http.MethodPost, "/sts/v1/token?"+exchangeForm(idToken, nil), nil)
	recorder := httptest.NewRecorder()
	f.handlers["/sts/v1/token"].ServeHTTP(recorder, query)
	if recorder.Code != http.StatusBadRequest || strings.Contains(recorder.Body.String(), "access_token") {
		t.Errorf("parameters in the query string are ignored: HTTP %d %s", recorder.Code, recorder.Body)
	}
	get := httptest.NewRecorder()
	f.handlers["/sts/v1/token"].ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/sts/v1/token", nil))
	if get.Code != http.StatusNotFound {
		t.Errorf("GET: HTTP %d", get.Code)
	}
}

// captureLogs sends the default logger to a buffer for the duration of the test.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

// TestRefusedIdentitiesLookAlike checks that every reason an identity is refused answers the
// very same body, that the reason is logged and that the token never is.
func TestRefusedIdentitiesLookAlike(t *testing.T) {
	f := newFixture(t)
	logs := captureLogs(t)
	foreign := oidctest.New(t)
	expired := f.issuer.Claims("alice", clientID)
	expired["exp"] = time.Now().Add(-time.Hour).Unix()
	groups := f.issuer.Claims("alice", clientID)
	many := make([]string, 101)
	for i := range many {
		many[i] = fmt.Sprintf("group-%d", i)
	}
	groups["groups"] = many
	otherIssuer := f.issuer.Claims("alice", clientID)
	otherIssuer["iss"] = foreign.URL()

	refusals := map[string]struct {
		subjectToken string
		audience     string
	}{
		"expired":                  {f.issuer.Sign(t, expired), audience},
		"signed by another key":    {foreign.Sign(t, f.issuer.Claims("alice", clientID)), audience},
		"issued by another issuer": {f.issuer.Sign(t, otherIssuer), audience},
		"meant for another client": {f.issuer.Sign(t, f.issuer.Claims("alice", "another-client")), audience},
		"subject too long":         {f.idToken(strings.Repeat("a", 128)), audience},
		"more than 100 groups":     {f.issuer.Sign(t, groups), audience},
		"unknown pool":             {f.idToken("alice"), iam.WorkforceProviderAudience("partners", "corp-idp")},
		"unknown provider":         {f.idToken("alice"), iam.WorkforceProviderAudience("people", "other-idp")},
		"garbage token":            {"garbage-token-value", audience},
	}
	var first string
	for name, refusal := range refusals {
		answer := f.exchange(exchangeForm(refusal.subjectToken, func(form url.Values) { form.Set("audience", refusal.audience) }))
		wantOAuthError(t, name, answer, http.StatusBadRequest, "invalid_grant")
		if first == "" {
			first = answer.rawBody
		}
		if answer.rawBody != first {
			t.Errorf("%s is distinguishable: %s, not %s", name, answer.rawBody, first)
		}
		if strings.Contains(logs.String(), refusal.subjectToken) {
			t.Errorf("%s: the token is in the logs", name)
		}
	}
	if strings.Count(logs.String(), "token exchange refused") != len(refusals) || !strings.Contains(logs.String(), "reason=") {
		t.Errorf("every refusal is logged with its reason:\n%s", logs)
	}

	for name, disable := range map[string]func(){
		"disabled provider": func() {
			_, _ = f.memory.Providers.Update(context.Background(), "people", "corp-idp", func(p *iam.WorkforcePoolProvider) error { p.Disabled = true; return nil })
		},
		"disabled pool": func() {
			_, _ = f.memory.Pools.Update(context.Background(), "people", func(p *iam.WorkforcePool) error { p.Disabled = true; return nil })
		},
	} {
		disable()
		answer := f.exchange(exchangeForm(f.idToken("alice"), nil))
		if answer.rawBody != first || answer.status != http.StatusBadRequest {
			t.Errorf("%s is distinguishable: %d %s", name, answer.status, answer.rawBody)
		}
	}
}

func TestUnreachableIssuer(t *testing.T) {
	f := newFixture(t)
	logs := captureLogs(t)
	f.verifier.unreachable = true
	idToken := f.idToken("alice")
	answer := f.exchange(exchangeForm(idToken, nil))
	wantOAuthError(t, "unreachable issuer", answer, http.StatusServiceUnavailable, "temporarily_unavailable")
	if strings.Contains(logs.String(), idToken) || !strings.Contains(logs.String(), "unreachable") {
		t.Errorf("the failure is logged without the token:\n%s", logs)
	}
}

func TestIntrospectInactive(t *testing.T) {
	f := newFixture(t)
	exchanged := f.exchange(exchangeForm(f.idToken("alice"), nil))
	accessToken, _ := exchanged.body["access_token"].(string)
	expired, err := f.codec.IssueWorkforceToken(auth.WorkforceClaims{
		Pool: "people", PoolUID: "pool-uid-1", Provider: "corp-idp", ProviderUID: "provider-uid-2", Subject: "alice",
	}, time.Hour, time.Now().Add(-2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	serviceAccount, err := f.codec.IssueAccessToken(auth.Claims{Email: "builder@demo-project.iam.gserviceaccount.com", KeyID: "key-1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	inactive := map[string]string{
		"expired":                      expired.Value,
		"forged":                       accessToken + "x",
		"not a platform token":         f.idToken("alice"),
		"service account access token": serviceAccount.Value,
		"no token":                     "",
	}
	for name, credential := range inactive {
		answer := f.post("/sts/v1/introspect", formType, url.Values{"token": {credential}}.Encode(), nil)
		if answer.status != http.StatusOK || len(answer.body) != 1 || answer.body["active"] != false {
			t.Errorf("%s: %d %v", name, answer.status, answer.body)
		}
	}
	if err := f.memory.Pools.DeleteCurrent(context.Background(), "people"); err != nil {
		t.Fatal(err)
	}
	revoked := f.post("/sts/v1/introspect", formType, url.Values{"token": {accessToken}}.Encode(), nil)
	if revoked.status != http.StatusOK || revoked.body["active"] != false || len(revoked.body) != 1 {
		t.Errorf("token of a deleted pool: %d %v", revoked.status, revoked.body)
	}
	malformed := f.post("/sts/v1/introspect", "application/json", `{"token": 7}`, nil)
	if malformed.status != http.StatusOK || malformed.body["active"] != false {
		t.Errorf("malformed request: %d %v", malformed.status, malformed.body)
	}
}

func TestRoutesTakeNoCredential(t *testing.T) {
	for _, route := range stsv1.Routes() {
		if !route.Public || route.Method != http.MethodPost {
			t.Errorf("%s %s must be a public POST", route.Method, route.Path)
		}
	}
}
