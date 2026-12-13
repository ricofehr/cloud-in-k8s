package httpapi

import (
	"net/http"
	"strings"
)

// Route describes one method a service implements. Each service declares its routes next to
// its handler; the description of the API and the documentation are built from them.
type Route struct {
	Method string
	// Path is the path below the service prefix, with parameters in braces:
	// "/v1/projects/{project}:getIamPolicy".
	Path    string
	Summary string
	// Permissions are the IAM permissions the method requires, all of them; none when what
	// it requires is not a fixed permission.
	Permissions []string
	// Condition says in words what the method requires when that is not a fixed permission.
	Condition string
	// Public marks a method that takes no bearer credential.
	Public bool
}

const (
	anyCaller = "any authenticated caller"
	noCaller  = "nothing"
)

// Access says in words what a caller needs to call the route.
func (r Route) Access() string {
	switch {
	case len(r.Permissions) > 0:
		return strings.Join(r.Permissions, ", ")
	case r.Condition != "":
		return r.Condition
	case r.Public:
		return noCaller
	}
	return anyCaller
}

// Requiring returns the route with, instead of fixed permissions, a condition in words.
func (r Route) Requiring(condition string) Route {
	r.Permissions, r.Condition = nil, condition
	return r
}

// WithoutCredential returns the route marked as taking no bearer credential, with what it
// requires instead in words, if anything.
func (r Route) WithoutCredential(condition string) Route {
	r = r.Requiring(condition)
	r.Public = true
	return r
}

func isParameter(segment string) bool {
	return strings.HasPrefix(segment, "{")
}

// splitVerb cuts the custom verb off a path segment: "{project}:getIamPolicy" gives
// "{project}" and "getIamPolicy".
func splitVerb(segment string) (resource, verb string) {
	if isParameter(segment) {
		end := strings.Index(segment, "}")
		return segment[:end+1], strings.TrimPrefix(segment[end+1:], ":")
	}
	resource, verb, _ = strings.Cut(segment, ":")
	return resource, verb
}

// Matches reports whether a request, given by its method and its path below the service
// prefix, is a call of the route.
func (r Route) Matches(method, path string) bool {
	if method != r.Method {
		return false
	}
	want, got := strings.Split(strings.Trim(r.Path, "/"), "/"), strings.Split(strings.Trim(path, "/"), "/")
	if len(want) != len(got) {
		return false
	}
	for i := range want {
		wantResource, wantVerb := splitVerb(want[i])
		gotResource, gotVerb := got[i], ""
		if i == len(got)-1 {
			// Only the last segment of a request can carry a custom verb; a resource name
			// such as an email may itself hold other punctuation, but no colon.
			gotResource, gotVerb, _ = strings.Cut(got[i], ":")
		}
		if wantVerb != gotVerb || gotResource == "" || (!isParameter(wantResource) && wantResource != gotResource) {
			return false
		}
	}
	return true
}

// Parameters returns the names of the parameters of the route's path, in order.
func (r Route) Parameters() []string {
	var names []string
	for _, segment := range strings.Split(r.Path, "/") {
		if resource, _ := splitVerb(segment); isParameter(resource) {
			names = append(names, strings.Trim(resource, "{}"))
		}
	}
	return names
}

// Example returns a path that is a call of the route, each parameter replaced by a
// placeholder value.
func (r Route) Example() string {
	path := r.Path
	for _, name := range r.Parameters() {
		path = strings.Replace(path, "{"+name+"}", "example-"+strings.ToLower(name), 1)
	}
	return path
}

// MatchRoute finds, among the routes of the services, the one a request is a call of.
func MatchRoute(services map[string][]Route, method, path string) (service string, route Route, found bool) {
	service, rest, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	for _, candidate := range services[service] {
		if candidate.Matches(method, "/"+rest) {
			return service, candidate, true
		}
	}
	return service, Route{}, false
}

// Shorthands for declaring routes, each with the permissions the method requires.

func route(method, path, summary string, permissions []string) Route {
	return Route{Method: method, Path: path, Summary: summary, Permissions: permissions}
}

func Get(path, summary string, permissions ...string) Route {
	return route(http.MethodGet, path, summary, permissions)
}

func Post(path, summary string, permissions ...string) Route {
	return route(http.MethodPost, path, summary, permissions)
}

func Put(path, summary string, permissions ...string) Route {
	return route(http.MethodPut, path, summary, permissions)
}

func Patch(path, summary string, permissions ...string) Route {
	return route(http.MethodPatch, path, summary, permissions)
}

func Delete(path, summary string, permissions ...string) Route {
	return route(http.MethodDelete, path, summary, permissions)
}
