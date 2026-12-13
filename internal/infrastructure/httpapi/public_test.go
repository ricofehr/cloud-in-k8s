package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicEndpoints(t *testing.T) {
	router, service := newBatchRouter()
	public := &echo{}
	router.Public = map[string]http.Handler{"/sts/v1/token": public}
	send := func(path, bearer string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader("grant_type=x"))
		if bearer != "" {
			request.Header.Set("Authorization", "Bearer "+bearer)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder
	}

	if answer := send("/sts/v1/token", ""); answer.Code != http.StatusOK || !strings.Contains(answer.Body.String(), `"path":"/sts/v1/token"`) {
		t.Errorf("public endpoint without a credential: HTTP %d %s", answer.Code, answer.Body)
	}
	if answer := send("/sts/v1/token", "not-a-valid-token"); answer.Code != http.StatusOK {
		t.Errorf("a public endpoint does not look at the credential: HTTP %d", answer.Code)
	}
	for _, path := range []string{"/sts/v1/token/", "/sts/v1/other", "/sts/v1"} {
		if answer := send(path, "token-outer"); answer.Code != http.StatusNotFound {
			t.Errorf("%s is matched exactly: HTTP %d", path, answer.Code)
		}
	}
	if public.calls.Load() != 2 || service.calls.Load() != 0 {
		t.Errorf("%d public calls, %d service calls", public.calls.Load(), service.calls.Load())
	}

	contentType, body := batchBody(call{"<sts>", "POST /sts/v1/token HTTP/1.1\nContent-Type: application/x-www-form-urlencoded\n\ngrant_type=x"})
	status, answers := sendBatch(t, router, "/batch", "token-outer", contentType, body)
	if status != http.StatusOK || len(answers) != 1 || answers[0].status != http.StatusNotFound || !strings.Contains(answers[0].body, "no method matches") {
		t.Errorf("a public endpoint inside a batch is an unknown method: HTTP %d %+v", status, answers)
	}
	if public.calls.Load() != 2 {
		t.Error("a batch reached the public endpoint")
	}
}

func TestOpenAPIPublicRoute(t *testing.T) {
	routes := map[string][]Route{
		"sts": {Post("/v1/token", "Exchange an ID token").WithoutCredential("an ID token of an enabled provider")},
		"iam": {Get("/v1/roles", "List the predefined roles")},
	}
	if routes["sts"][0].Access() != "an ID token of an enabled provider" || !routes["sts"][0].Public {
		t.Errorf("access of a public route: %q", routes["sts"][0].Access())
	}
	if bare := Post("/v1/introspect", "Introspect").WithoutCredential(""); bare.Access() != "nothing" {
		t.Errorf("access of a public route without a condition: %q", bare.Access())
	}
	raw, err := OpenAPI("cloud-in-k8s", "v1", routes)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Security []map[string]any `json:"security"`
		Paths    map[string]map[string]struct {
			Security    *[]map[string]any `json:"security"`
			RequestBody struct {
				Content map[string]any `json:"content"`
			} `json:"requestBody"`
			Responses map[string]struct {
				Content map[string]struct {
					Schema map[string]string `json:"schema"`
				} `json:"content"`
			} `json:"responses"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	token := document.Paths["/sts/v1/token"]["post"]
	if token.Security == nil || len(*token.Security) != 0 {
		t.Errorf("the token exchange must state security: [], got %v", token.Security)
	}
	if token.RequestBody.Content["application/x-www-form-urlencoded"] == nil ||
		token.Responses["default"].Content["application/json"].Schema["$ref"] != "#/components/schemas/OAuthError" ||
		document.Components.Schemas["OAuthError"] == nil {
		t.Errorf("token exchange operation: %+v", token)
	}
	if roles := document.Paths["/iam/v1/roles"]["get"]; roles.Security != nil || len(document.Security) != 1 {
		t.Errorf("a method needing a credential keeps the document's bearer requirement: %v", roles.Security)
	}
}
