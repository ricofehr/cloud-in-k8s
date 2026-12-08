package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var sampleRoutes = map[string][]Route{
	"compute": {
		Get("/v1/projects/{project}/global/networks", "List the networks of a project", "compute.networks.list"),
		Post("/v1/projects/{project}/global/networks", "Create a network", "compute.networks.create", "compute.networks.updatePolicy"),
		Delete("/v1/projects/{project}/global/networks/{network}", "Delete a network", "compute.networks.delete"),
		Post("/v1/projects/{project}/global/operations/{operation}/wait", "Wait for an operation").Requiring("read access"),
	},
	"cloudresourcemanager": {
		Post("/v1/projects/{project}:getIamPolicy", "Get the IAM policy of a project", "resourcemanager.projects.getIamPolicy"),
		Get("/v1/projects", "List projects"),
	},
	"iam": {
		Post("/v1/projects/{project}/serviceAccounts/{account}:disable", "Disable a service account", "iam.serviceAccounts.disable"),
		Patch("/v1/projects/{project}/serviceAccounts/{account}", "Change a service account", "iam.serviceAccounts.update"),
		Put("/v1/projects/{project}/serviceAccounts/{account}", "Replace a service account", "iam.serviceAccounts.update"),
	},
}

func TestRouteMatches(t *testing.T) {
	matching := map[string]string{
		"GET /compute/v1/projects/demo/global/networks":                                                   "compute.networks.list",
		"POST /compute/v1/projects/demo/global/networks":                                                  "compute.networks.create, compute.networks.updatePolicy",
		"DELETE /compute/v1/projects/demo/global/networks/net-a":                                          "compute.networks.delete",
		"POST /compute/v1/projects/demo/global/operations/operation-abc/wait":                             "read access",
		"POST /cloudresourcemanager/v1/projects/demo:getIamPolicy":                                        "resourcemanager.projects.getIamPolicy",
		"GET /cloudresourcemanager/v1/projects":                                                           "",
		"POST /iam/v1/projects/-/serviceAccounts/builder@demo.iam.gserviceaccount.com:disable":            "iam.serviceAccounts.disable",
		"PATCH /iam/v1/projects/demo/serviceAccounts/builder@demo.iam.gserviceaccount.com":                "iam.serviceAccounts.update",
		"PUT /iam/v1/projects/demo/serviceAccounts/builder@demo.iam.gserviceaccount.com?alt=json-ignored": "",
	}
	for request, permission := range matching {
		method, path, _ := strings.Cut(request, " ")
		path, _, _ = strings.Cut(path, "?")
		_, route, found := MatchRoute(sampleRoutes, method, path)
		if !found || (permission != "" && route.Access() != permission) {
			t.Errorf("%s: matched %+v, %v", request, route, found)
		}
	}
	for _, request := range []string{
		"PUT /compute/v1/projects/demo/global/networks", "GET /compute/v1/projects/demo/global/networks/net-a",
		"GET /compute/v1/projects/demo/global", "GET /compute/v1/projects//global/networks",
		"POST /cloudresourcemanager/v1/projects/demo:setIamPolicy", "POST /cloudresourcemanager/v1/projects/demo",
		"POST /iam/v1/projects/demo/serviceAccounts/builder:enable", "GET /storage/v1/b", "GET /compute",
		"DELETE /compute/v1/projects/demo/global/networks/net-a:custom",
	} {
		method, path, _ := strings.Cut(request, " ")
		if _, route, found := MatchRoute(sampleRoutes, method, path); found {
			t.Errorf("%s: matched %+v", request, route)
		}
	}
}

func TestRouteExampleIsACallOfTheRoute(t *testing.T) {
	for service, routes := range sampleRoutes {
		for _, route := range routes {
			if !route.Matches(route.Method, route.Example()) || strings.ContainsAny(route.Example(), "{}") {
				t.Errorf("%s %s %s: example %s", service, route.Method, route.Path, route.Example())
			}
		}
	}
	wait := sampleRoutes["compute"][3]
	if !slices.Equal(wait.Parameters(), []string{"project", "operation"}) {
		t.Errorf("parameters: %v", wait.Parameters())
	}
	if sampleRoutes["cloudresourcemanager"][1].Access() != "any authenticated caller" || wait.Access() != "read access" {
		t.Error("access wording")
	}
}

func TestOpenAPIDocument(t *testing.T) {
	raw, err := OpenAPI("cloud-in-k8s", "v1", sampleRoutes)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		OpenAPI string `json:"openapi"`
		Paths   map[string]map[string]struct {
			OperationID string           `json:"operationId"`
			Summary     string           `json:"summary"`
			Description string           `json:"description"`
			Permissions []string         `json:"x-required-permissions"`
			Tags        []string         `json:"tags"`
			Parameters  []map[string]any `json:"parameters"`
			RequestBody map[string]any   `json:"requestBody"`
			Responses   map[string]any   `json:"responses"`
		} `json:"paths"`
		Components struct {
			SecuritySchemes map[string]any `json:"securitySchemes"`
			Schemas         map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(document.OpenAPI, "3.0.") || len(document.Paths) != 7 {
		t.Fatalf("version %q, %d paths", document.OpenAPI, len(document.Paths))
	}
	networks := document.Paths["/compute/v1/projects/{project}/global/networks"]
	list, create := networks["get"], networks["post"]
	if len(networks) != 2 || !slices.Equal(list.Permissions, []string{"compute.networks.list"}) ||
		!slices.Equal(create.Permissions, []string{"compute.networks.create", "compute.networks.updatePolicy"}) ||
		!strings.Contains(create.Description, "compute.networks.create, compute.networks.updatePolicy") ||
		!strings.Contains(list.Description, "compute.networks.list") || list.Summary == "" || !slices.Equal(list.Tags, []string{"compute"}) ||
		len(list.Parameters) != 1 || list.Parameters[0]["name"] != "project" || list.RequestBody != nil || create.RequestBody == nil ||
		list.Responses["200"] == nil || list.Responses["default"] == nil {
		t.Errorf("networks path: %+v", networks)
	}
	account := document.Paths["/iam/v1/projects/{project}/serviceAccounts/{account}"]
	if len(account) != 2 || account["patch"].OperationID == account["put"].OperationID {
		t.Errorf("two methods of one path need two operations: %+v", account)
	}
	ids := map[string]bool{}
	for path, item := range document.Paths {
		for method, operation := range item {
			if ids[operation.OperationID] || operation.OperationID == "" {
				t.Errorf("%s %s: operation id %q is empty or taken", method, path, operation.OperationID)
			}
			ids[operation.OperationID] = true
		}
	}
	anyone := document.Paths["/cloudresourcemanager/v1/projects"]["get"]
	wait := document.Paths["/compute/v1/projects/{project}/global/operations/{operation}/wait"]["post"]
	if wait.Permissions != nil || !strings.Contains(wait.Description, "read access") {
		t.Errorf("a condition in words is not published as a permission: %+v", wait)
	}
	if anyone.Permissions != nil || !strings.Contains(anyone.Description, "any authenticated caller") {
		t.Errorf("a method without a permission: %+v", anyone)
	}
	if document.Components.SecuritySchemes["bearer"] == nil || document.Components.Schemas["Error"] == nil {
		t.Error("security scheme or error schema missing")
	}
}

func TestDescriptionEndpoints(t *testing.T) {
	description, _ := OpenAPI("cloud-in-k8s", "v1", sampleRoutes)
	router := &Router{Authenticator: tokens{}, Ready: func(context.Context) error { return nil }, Description: description}
	get := func(method, path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(method, path, nil))
		return recorder
	}

	document := get(http.MethodGet, "/openapi.json")
	if document.Code != http.StatusOK || !strings.HasPrefix(document.Header().Get("Content-Type"), "application/json") ||
		document.Body.String() != string(description) || document.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("document without a credential: HTTP %d, %s", document.Code, document.Header().Get("Content-Type"))
	}

	page := get(http.MethodGet, "/swagger")
	html := page.Body.String()
	if page.Code != http.StatusOK || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") || !strings.Contains(html, `src="/swagger/init.js"`) {
		t.Fatalf("page: HTTP %d\n%s", page.Code, html)
	}
	assets := regexp.MustCompile(`(?:src|href)="(https://[^"]+)"([^>]*)`).FindAllStringSubmatch(html, -1)
	if len(assets) != 2 {
		t.Fatalf("expected one script and one stylesheet from the CDN, found %d", len(assets))
	}
	pinned := regexp.MustCompile(`^https://cdn\.jsdelivr\.net/npm/swagger-ui-dist@\d+\.\d+\.\d+/swagger-ui[-a-z.]*$`)
	for _, asset := range assets {
		if !pinned.MatchString(asset[1]) || !strings.Contains(asset[2], `integrity="sha384-`) || !strings.Contains(asset[2], `crossorigin="anonymous"`) {
			t.Errorf("asset not pinned to an exact version with an integrity hash: %s%s", asset[1], asset[2])
		}
	}
	policy := page.Header().Get("Content-Security-Policy")
	if !strings.Contains(policy, "default-src 'none'") || !regexp.MustCompile(`script-src 'self' https://cdn\.jsdelivr\.net/npm/swagger-ui-dist@\d+\.\d+\.\d+/;`).MatchString(policy) ||
		strings.Contains(policy, "jsdelivr.net;") || strings.Contains(policy, "jsdelivr.net ") ||
		strings.Contains(strings.SplitN(policy, "style-src", 2)[0], "unsafe-inline") || page.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("content security policy: %q", policy)
	}
	if strings.Contains(html, "<script>") {
		t.Error("the page must hold no inline script: the policy forbids it")
	}

	init := get(http.MethodGet, "/swagger/init.js")
	if init.Code != http.StatusOK || !strings.Contains(init.Body.String(), `url: "/openapi.json"`) || !strings.Contains(init.Body.String(), "validatorUrl: null") ||
		!strings.HasPrefix(init.Header().Get("Content-Type"), "text/javascript") {
		t.Errorf("init script: HTTP %d %s", init.Code, init.Body.String())
	}

	if post := get(http.MethodPost, "/openapi.json"); post.Code != http.StatusNotFound {
		t.Errorf("POST: HTTP %d", post.Code)
	}
	bare := &Router{Authenticator: tokens{}, Ready: func(context.Context) error { return nil }}
	recorder := httptest.NewRecorder()
	bare.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/swagger", nil))
	if recorder.Code != http.StatusNotFound {
		t.Errorf("a gateway without a description: HTTP %d", recorder.Code)
	}
}
