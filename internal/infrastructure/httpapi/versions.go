package httpapi

import (
	"net/http"
	"strings"
)

// ByVersion hands a request to the handler of its API version, the first segment of its path:
// one service can serve its versions from different handlers.
type ByVersion map[string]http.Handler

func (v ByVersion) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	version, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	handler, found := v[version]
	if !found {
		WriteUnmatched(w, r)
		return
	}
	handler.ServeHTTP(w, r)
}
