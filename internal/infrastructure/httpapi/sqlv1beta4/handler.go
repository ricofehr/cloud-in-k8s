package sqlv1beta4

import (
	"net/http"
	"slices"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	appsql "github.com/ricofehr/cloud-in-k8s/internal/application/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

// ServiceName is the path prefix and endpoint-override name of the API.
const ServiceName = "sql"

const (
	apiVersion = "v1beta4"
	// instancesCollection and the other segments name the collections of the paths.
	instancesCollection  = "instances"
	databasesCollection  = "databases"
	usersCollection      = "users"
	backupRunsCollection = "backupRuns"
	operationsCollection = "operations"
	tiersCollection      = "tiers"
	flagsCollection      = "flags"
)

// unsupportedActions are the methods of an instance that exist at Google and not here: they
// answer UNIMPLEMENTED.
var unsupportedActions = []string{
	"sslCerts", "createEphemeral", "failover", "switchover", "import", "export",
	"promoteReplica", "startReplica", "stopReplica", "demoteMaster", "demote", "resetSslConfig", "rotateServerCa",
	"truncateLog", "reencrypt", "performDiskShrink", "getDiskShrinkConfig", "resetReplicaSize",
	"verifyExternalSyncSettings", "startExternalSync", "rescheduleMaintenance", "getLatestRecoveryTime", "addServerCa",
	"addServerCertificate", "listServerCas", "listServerCertificates", "rotateServerCertificate", "rotateEntraIdCertificate",
	"addEntraIdCertificate", "listEntraIdCertificates", "executeSql", "executeSqlReadOnly", "acquireSsrsLease",
	"releaseSsrsLease", "preCheckMajorVersionUpgrade", "customerManagedCertificates", "workloadCaptures",
}

// unsupportedVerbs are the custom verbs of an instance that are not served either.
var unsupportedVerbs = []string{"start", "stop", "generateEphemeralCert", "reconcileNetworking"}

// Handler serves Cloud SQL Admin v1beta4.
type Handler struct {
	SQL *appsql.Service
	// ExternalURL is the public base URL of the gateway, without trailing slash.
	ExternalURL string
}

type endpoint func(w http.ResponseWriter, r *http.Request) (any, error)

var reasons = map[apierror.Status]string{
	apierror.InvalidArgument:    "invalid",
	apierror.FailedPrecondition: "invalidState",
	apierror.Unauthenticated:    "required",
	apierror.PermissionDenied:   "forbidden",
	apierror.NotFound:           "notFound",
	apierror.AlreadyExists:      "conflict",
	apierror.Aborted:            "conflict",
	apierror.ResourceExhausted:  "quotaExceeded",
	apierror.Internal:           "internalError",
	apierror.Unimplemented:      "notImplemented",
	apierror.Unavailable:        "backendError",
	apierror.PreconditionFailed: "conditionNotMet",
}

// reason gives the Cloud SQL reason of an error.
func reason(err *apierror.Error) string {
	if err.Reason != "" {
		return err.Reason
	}
	return reasons[err.Status]
}

// ServeHTTP routes a request whose path no longer carries the service prefix.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	segments, verb := httpapi.SplitPath(r.URL.Path)
	handle := h.match(r.Method, segments, verb)
	if handle == nil {
		httpapi.WriteUnmatchedWithReason(w, r, reason)
		return
	}
	body, err := handle(w, r)
	if err != nil {
		httpapi.WriteErrorWithReason(w, r, err, reason)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (h *Handler) match(method string, segments []string, verb string) endpoint {
	if len(segments) < 2 || segments[0] != apiVersion {
		return nil
	}
	if segments[1] == flagsCollection {
		if len(segments) == 2 && verb == "" && method == http.MethodGet {
			return h.listFlags
		}
		return nil
	}
	if segments[1] != "projects" || len(segments) < 4 {
		return nil
	}
	project, collection, rest := segments[2], segments[3], segments[4:]
	switch collection {
	case instancesCollection:
		return h.matchInstances(method, project, rest, verb)
	case operationsCollection:
		return h.matchOperations(method, project, rest, verb)
	case tiersCollection:
		if len(rest) == 0 && verb == "" && method == http.MethodGet {
			return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.listTiers(r, project) }
		}
	case "backups", "locations":
		return unimplemented(collection)
	}
	return nil
}

func unimplemented(feature string) endpoint {
	return func(http.ResponseWriter, *http.Request) (any, error) {
		return nil, httpapi.Unimplemented("Cloud SQL " + feature)
	}
}

func (h *Handler) matchInstances(method, project string, rest []string, verb string) endpoint {
	switch {
	case len(rest) == 0 && verb == "":
		switch method {
		case http.MethodPost:
			return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.insertInstance(w, r, project) }
		case http.MethodGet:
			return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.listInstances(r, project) }
		}
	case len(rest) == 1 && verb != "":
		if slices.Contains(unsupportedVerbs, verb) {
			return unimplemented(verb)
		}
	case len(rest) == 1:
		return h.matchInstance(method, project, rest[0])
	case len(rest) >= 2 && slices.Contains(unsupportedActions, rest[1]):
		return unimplemented(rest[1])
	case verb != "":
		// A custom verb on anything but an instance is not served.
	case len(rest) == 2 && rest[1] == "restart" && method == http.MethodPost:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return h.restartInstance(r, project, rest[0])
		}
	case len(rest) == 2 && rest[1] == "restoreBackup" && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.restoreBackup(w, r, project, rest[0])
		}
	case len(rest) == 2 && rest[1] == "clone" && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.cloneInstance(w, r, project, rest[0])
		}
	case len(rest) == 2 && rest[1] == "connectSettings" && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return h.connectSettings(r, project, rest[0])
		}
	case rest[1] == databasesCollection:
		return h.matchDatabases(method, project, rest[0], rest[2:])
	case rest[1] == usersCollection:
		return h.matchUsers(method, project, rest[0], rest[2:])
	case rest[1] == backupRunsCollection:
		return h.matchBackupRuns(method, project, rest[0], rest[2:])
	}
	return nil
}

func (h *Handler) matchInstance(method, project, name string) endpoint {
	switch method {
	case http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.getInstance(r, project, name) }
	case http.MethodPatch:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.patchInstance(w, r, project, name) }
	case http.MethodPut:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.updateInstance(w, r, project, name)
		}
	case http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.deleteInstance(r, project, name) }
	}
	return nil
}

func (h *Handler) matchDatabases(method, project, instance string, rest []string) endpoint {
	switch {
	case len(rest) == 0 && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.insertDatabase(w, r, project, instance)
		}
	case len(rest) == 0 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return h.listDatabases(r, project, instance)
		}
	case len(rest) != 1:
		return nil
	}
	name := rest[0]
	switch method {
	case http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return h.getDatabase(r, project, instance, name)
		}
	case http.MethodPatch, http.MethodPut:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.updateDatabase(w, r, project, instance, name)
		}
	case http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return h.deleteDatabase(r, project, instance, name)
		}
	}
	return nil
}

func (h *Handler) matchUsers(method, project, instance string, rest []string) endpoint {
	switch {
	case len(rest) == 1 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return h.getUser(r, project, instance, rest[0])
		}
	case len(rest) != 0:
		return nil
	}
	switch method {
	case http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.insertUser(w, r, project, instance)
		}
	case http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.listUsers(r, project, instance) }
	case http.MethodPut:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.updateUser(w, r, project, instance)
		}
	case http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.deleteUser(r, project, instance) }
	}
	return nil
}

func (h *Handler) matchOperations(method, project string, rest []string, verb string) endpoint {
	switch {
	case verb != "":
		// Operations have no custom verb.
	case len(rest) == 0 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.listOperations(r, project) }
	case len(rest) == 1 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.getOperation(r, project, rest[0]) }
	case len(rest) == 2 && rest[1] == "cancel" && method == http.MethodPost:
		return unimplemented("operation cancel")
	}
	return nil
}

func caller(r *http.Request) auth.Principal { return httpapi.Caller(r) }

func (h *Handler) projectURL(project string) string {
	return h.ExternalURL + "/" + ServiceName + "/" + apiVersion + "/projects/" + project
}

func (h *Handler) instanceURL(project, name string) string {
	return h.projectURL(project) + "/" + instancesCollection + "/" + name
}
