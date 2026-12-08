// Package store implements the application's persistence ports on Kubernetes custom resources.
package store

import (
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// validNames reports whether every name can be a Kubernetes object or namespace name. Names
// come from request paths and from unverified credentials: one that cannot name an object
// names nothing, and must be answered as "not found" rather than sent to the API server, whose
// client refuses it with an error indistinguishable from an outage.
func validNames(names ...string) bool {
	for _, name := range names {
		if len(validation.IsDNS1123Label(name)) > 0 {
			return false
		}
	}
	return true
}

func notFound(resource string) error {
	return apierror.New(apierror.NotFound, "%s not found", resource)
}

func unimplemented(reason string) error {
	return apierror.New(apierror.Unimplemented, "%s are not supported", reason)
}

// mapError translates a Kubernetes API error about the named resource into an API error.
// Anything unexpected becomes UNAVAILABLE and keeps its cause for the logs only.
func mapError(err error, resource string) error {
	switch {
	case err == nil:
		return nil
	case apierrors.IsNotFound(err):
		return apierror.New(apierror.NotFound, "%s not found", resource)
	case apierrors.IsAlreadyExists(err):
		return apierror.New(apierror.AlreadyExists, "%s already exists", resource)
	case apierrors.IsConflict(err):
		return apierror.New(apierror.Aborted, "%s was changed concurrently, read it again and retry", resource)
	case apierrors.HasStatusCause(err, corev1.NamespaceTerminatingCause):
		return apierror.New(apierror.FailedPrecondition, "the project is being deleted")
	case apierrors.IsInvalid(err):
		return apierror.Wrap(apierror.InvalidArgument, err, "%s is invalid", resource)
	default:
		return apierror.Wrap(apierror.Unavailable, err, "the platform datastore is unavailable")
	}
}
