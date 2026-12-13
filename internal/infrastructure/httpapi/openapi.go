package httpapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

const (
	openAPIPath     = "/openapi.json"
	swaggerPath     = "/swagger"
	swaggerInitPath = "/swagger/init.js"

	// Swagger UI is loaded from a public CDN at one pinned version, each file with the hash
	// of its content: a file that changed is not run. To move to another version, change the
	// version and both hashes together (sha384 of the file, base64).
	swaggerUIVersion  = "5.36.0"
	swaggerUIBase     = "https://cdn.jsdelivr.net/npm/swagger-ui-dist@" + swaggerUIVersion + "/"
	swaggerScriptHash = "sha384-fUpRgC19yPykTqzdrUbdAg8NTiu16NEKf9U12J+IJWCg8/1mEI8f2+PEIz60Wyd+"
	swaggerStyleHash  = "sha384-z/AtSaOHGn5MJ5auAHXUypohywlIWLBZo1jeGmhdpVIbCnFhxAH92cwdV41oyINc"

	swaggerPage = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>cloud-in-k8s API</title>
  <link rel="stylesheet" href="` + swaggerUIBase + `swagger-ui.css" integrity="` + swaggerStyleHash + `" crossorigin="anonymous">
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="` + swaggerUIBase + `swagger-ui-bundle.js" integrity="` + swaggerScriptHash + `" crossorigin="anonymous"></script>
  <script src="` + swaggerInitPath + `"></script>
</body>
</html>
`
	swaggerInit = `window.ui = SwaggerUIBundle({ url: "` + openAPIPath + `", dom_id: "#swagger-ui", validatorUrl: null });
`
	// Swagger UI styles itself inline and draws its icons from data URLs; nothing else is
	// allowed besides the gateway itself and the pinned version of Swagger UI on the CDN.
	swaggerPolicy = "default-src 'none'; script-src 'self' " + swaggerUIBase + "; style-src 'self' 'unsafe-inline' " + swaggerUIBase +
		"; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
)

type object = map[string]any

func operationID(service string, route Route) string {
	words := strings.FieldsFunc(route.Path, func(r rune) bool { return r == '/' || r == '{' || r == '}' || r == ':' })
	return service + "." + strings.ToLower(route.Method) + "." + strings.Join(words[1:], ".")
}

// OpenAPI describes the methods of the services as an OpenAPI 3 document. It lists paths,
// methods and the permission each requires; the resources themselves are Google's and are
// described as plain objects.
func OpenAPI(title, version string, services map[string][]Route) ([]byte, error) {
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	slices.Sort(names)

	errorResponse := object{
		"description": "Error, in the Google error format",
		"content":     object{"application/json": object{"schema": object{"$ref": "#/components/schemas/Error"}}},
	}
	paths, tags := object{}, []object{}
	for _, service := range names {
		tags = append(tags, object{"name": service})
		for _, route := range services[service] {
			operation := object{
				"operationId": operationID(service, route),
				"tags":        []string{service},
				"summary":     route.Summary,
				"description": "Requires: " + route.Access() + ".",
				"responses": object{
					"200": object{
						"description": "Success",
						"content":     object{"application/json": object{"schema": object{"type": "object"}}},
					},
					"default": errorResponse,
				},
			}
			if len(route.Permissions) > 0 {
				operation["x-required-permissions"] = route.Permissions
			}
			if parameters := route.Parameters(); len(parameters) > 0 {
				described := make([]object, 0, len(parameters))
				for _, name := range parameters {
					described = append(described, object{"name": name, "in": "path", "required": true, "schema": object{"type": "string"}})
				}
				operation["parameters"] = described
			}
			if route.Method != http.MethodGet && route.Method != http.MethodDelete {
				operation["requestBody"] = object{"content": object{"application/json": object{"schema": object{"type": "object"}}}}
			}
			if route.Public {
				describePublic(operation)
			}
			path := "/" + service + route.Path
			item, known := paths[path].(object)
			if !known {
				item = object{}
				paths[path] = item
			}
			item[strings.ToLower(route.Method)] = operation
		}
	}
	return json.MarshalIndent(object{
		"openapi": "3.0.3",
		"info": object{
			"title": title, "version": version,
			"description": "Google Cloud compatible REST API. Each service is served below a path prefix equal to its Google service name; " +
				"point the endpoint override of gcloud or of the Terraform Google provider at that prefix.",
		},
		"tags":     tags,
		"paths":    paths,
		"security": []object{{"bearer": []string{}}},
		"components": object{
			"securitySchemes": object{"bearer": object{
				"type": "http", "scheme": "bearer",
				"description": "Access token of a service account, obtained from /token with the JWT-bearer grant, " +
					"or of a federated person, obtained from /sts/v1/token with the token-exchange grant.",
			}},
			"schemas": object{
				"Error": object{
					"type": "object",
					"properties": object{"error": object{
						"type": "object",
						"properties": object{
							"code": object{"type": "integer"}, "message": object{"type": "string"}, "status": object{"type": "string"},
						},
					}},
				},
				"OAuthError": object{
					"type":       "object",
					"properties": object{"error": object{"type": "string"}, "error_description": object{"type": "string"}},
				},
			},
		},
	}, "", "  ")
}

// describePublic marks an operation as taking no credential, which overrides the bearer
// scheme the document requires everywhere else. Such an operation is an OAuth 2.0 endpoint: it
// takes a form, and answers its errors in the OAuth format.
func describePublic(operation object) {
	operation["security"] = []object{}
	schema := object{"schema": object{"type": "object"}}
	operation["requestBody"] = object{"content": object{"application/x-www-form-urlencoded": schema, "application/json": schema}}
	responses, _ := operation["responses"].(object)
	responses["default"] = object{
		"description": "Error, in the OAuth 2.0 format",
		"content":     object{"application/json": object{"schema": object{"$ref": "#/components/schemas/OAuthError"}}},
	}
}

// description serves the description of the API and the page that renders it. Both are
// public: they say which methods exist, and hold no data.
func (rt *Router) description(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || len(rt.Description) == 0 {
		WriteUnmatched(w, r)
		return
	}
	header := w.Header()
	header.Set("X-Content-Type-Options", "nosniff")
	switch r.URL.Path {
	case openAPIPath:
		header.Set("Content-Type", "application/json; charset=UTF-8")
		_, _ = w.Write(rt.Description)
	case swaggerInitPath:
		header.Set("Content-Type", "text/javascript; charset=UTF-8")
		_, _ = w.Write([]byte(swaggerInit))
	default:
		header.Set("Content-Type", "text/html; charset=UTF-8")
		header.Set("Content-Security-Policy", swaggerPolicy)
		header.Set("Referrer-Policy", "no-referrer")
		_, _ = w.Write([]byte(swaggerPage))
	}
}
