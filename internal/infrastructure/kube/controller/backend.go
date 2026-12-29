package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

const (
	// computeFinalizer keeps a Compute resource until the backend objects made for it are gone.
	computeFinalizer = "cloudk8s.dev/compute"

	// Backend objects are cluster-scoped, so they cannot be owned through owner references:
	// these labels and annotations tie each one to the resource it was made for.
	ownerUIDLabel            = v1alpha1.OwnerUIDLabel
	ownerKindLabel           = "cloudk8s.dev/owner-kind"
	ownerNamespaceAnnotation = "cloudk8s.dev/owner-namespace"
	ownerNameAnnotation      = "cloudk8s.dev/owner-name"

	backendPrefix     = "cloud-"
	backendNameDigits = 12
	suffixDigits      = 8

	// backendRecheck is how long a reconciler waits before looking again at something the
	// backend is still working on and whose progress no watch reports.
	backendRecheck = 2 * time.Second
	// failureRecheck is how long a reconciler waits before trying again something the backend
	// refused: what failed may be put right outside the resource.
	failureRecheck = 30 * time.Second
	// rightsGrace is how long a new instance waits for the rights of the controller in its
	// project namespace: far longer than an API server takes to learn of a binding.
	rightsGrace = time.Minute
)

// errBackendConflict reports that the name of a backend object is taken by an object the
// platform did not make for the resource being reconciled. Nothing is ever adopted.
var errBackendConflict = errors.New("backend object conflict")

// backendName derives the name of the backend objects of a resource from its UID, so that a
// resource created again under the same name never meets what its predecessor left.
func backendName(owner client.Object) string {
	return backendPrefix + strings.ReplaceAll(string(owner.GetUID()), "-", "")[:backendNameDigits]
}

// suffixedName names one of several backend objects of the same kind made for one resource.
func suffixedName(owner client.Object, discriminator string) string {
	digest := sha256.Sum256([]byte(discriminator))
	return backendName(owner) + "-" + hex.EncodeToString(digest[:])[:suffixDigits]
}

func ownerKind(owner client.Object) string {
	return strings.TrimPrefix(fmt.Sprintf("%T", owner), "*v1alpha1.")
}

func ownerSelector(owner client.Object) client.MatchingLabels {
	return client.MatchingLabels{ownerUIDLabel: string(owner.GetUID())}
}

// ensure creates a backend object of a resource, or brings an existing one to its desired
// state. mutate sets the desired state on the object, which holds the current state when it
// exists already. An existing object is changed by a patch of the fields that differ, never
// replaced: the Go types mirror only part of each kind, and the backend writes fields of its own
// into these objects.
func ensure(ctx context.Context, kubeClient client.Client, owner, object client.Object, mutate func()) error {
	return ensureFrom(ctx, kubeClient, kubeClient, owner, object, mutate)
}

// ensureFrom is ensure for a kind read through another reader than the client that writes it:
// the cluster itself, for a kind the reconcilers keep no cache of.
func ensureFrom(ctx context.Context, reader client.Reader, kubeClient client.Client, owner, object client.Object, mutate func()) error {
	_, err := ensureChanged(ctx, reader, kubeClient, owner, object, mutate)
	return err
}

// ensureChanged is ensureFrom that also reports whether it wrote the object, for a backend that
// takes a moment to notice a change to what it runs.
func ensureChanged(ctx context.Context, reader client.Reader, kubeClient client.Client, owner, object client.Object, mutate func()) (written bool, err error) {
	err = reader.Get(ctx, client.ObjectKeyFromObject(object), object)
	if apierrors.IsNotFound(err) {
		markOwned(owner, object)
		mutate()
		return true, kubeClient.Create(ctx, object)
	}
	if err != nil {
		return false, err
	}
	if object.GetLabels()[ownerUIDLabel] != string(owner.GetUID()) {
		return false, fmt.Errorf("%w: %T %s exists and was not made for %s %s/%s",
			errBackendConflict, object, object.GetName(), ownerKind(owner), owner.GetNamespace(), owner.GetName())
	}
	before := object.DeepCopyObject().(client.Object)
	markOwned(owner, object)
	mutate()
	if equality.Semantic.DeepEqual(before, object) {
		return false, nil
	}
	return true, kubeClient.Patch(ctx, object, client.MergeFrom(before))
}

// ownerMarks returns the labels and the annotations that tie a backend object to the resource
// it is made for.
func ownerMarks(owner client.Object) (labels, annotations map[string]string) {
	project, _ := v1alpha1.ProjectOfNamespace(owner.GetNamespace())
	labels = map[string]string{v1alpha1.ProjectIDLabel: project, ownerUIDLabel: string(owner.GetUID()), ownerKindLabel: ownerKind(owner)}
	annotations = map[string]string{ownerNamespaceAnnotation: owner.GetNamespace(), ownerNameAnnotation: owner.GetName()}
	return labels, annotations
}

// markOwned ties a backend object to the resource it is made for.
func markOwned(owner, object client.Object) {
	ownerLabels, ownerAnnotations := ownerMarks(owner)
	labels := object.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	for key, value := range ownerLabels {
		labels[key] = value
	}
	object.SetLabels(labels)
	annotations := object.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	for key, value := range ownerAnnotations {
		annotations[key] = value
	}
	object.SetAnnotations(annotations)
}

// ownerRequest maps a backend object to the reconcile request of the resource it was made for.
func ownerRequest(kind string) func(context.Context, client.Object) []reconcile.Request {
	return func(_ context.Context, object client.Object) []reconcile.Request {
		annotations := object.GetAnnotations()
		if object.GetLabels()[ownerKindLabel] != kind || annotations[ownerNameAnnotation] == "" {
			return nil
		}
		return []reconcile.Request{{NamespacedName: types.NamespacedName{
			Namespace: annotations[ownerNamespaceAnnotation], Name: annotations[ownerNameAnnotation],
		}}}
	}
}

// removeOwned deletes the backend objects of the listed kind made for a resource, and reports
// whether none is left.
func removeOwned(ctx context.Context, kubeClient client.Client, owner client.Object, list client.ObjectList, keep func(client.Object) bool) (gone bool, err error) {
	return removeOwnedFrom(ctx, kubeClient, kubeClient, owner, list, keep)
}

// removeOwnedFrom is removeOwned for a kind read through another reader than the client that
// deletes it: the cluster itself, for a kind the reconcilers keep no cache of. The options narrow
// the listing, to the namespace of the resource where the platform may read nothing wider.
func removeOwnedFrom(ctx context.Context, reader client.Reader, kubeClient client.Client, owner client.Object, list client.ObjectList, keep func(client.Object) bool, options ...client.ListOption) (gone bool, err error) {
	if err := reader.List(ctx, list, append([]client.ListOption{ownerSelector(owner)}, options...)...); err != nil {
		return false, err
	}
	gone = true
	err = apimeta.EachListItem(list, func(item runtime.Object) error {
		object := item.(client.Object)
		if keep != nil && keep(object) {
			return nil
		}
		gone = false
		if !object.GetDeletionTimestamp().IsZero() {
			return nil
		}
		return client.IgnoreNotFound(kubeClient.Delete(ctx, object))
	})
	return gone, err
}

// computeObject is a Compute custom resource, as the reconcilers see it.
type computeObject interface {
	client.Object
	StatusRef() *v1alpha1.ComputeStatus
}

// setCondition records the outcome of acting on the current generation of a resource. It
// reports whether the status changed.
func setCondition(object computeObject, status metav1.ConditionStatus, reason, message string) bool {
	state := object.StatusRef()
	changed := state.ObservedGeneration != object.GetGeneration()
	state.ObservedGeneration = object.GetGeneration()
	return apimeta.SetStatusCondition(&state.Conditions, metav1.Condition{
		Type: v1alpha1.ConditionReady, Status: status, Reason: reason, Message: message, ObservedGeneration: object.GetGeneration(),
	}) || changed
}

func markReady(object computeObject, message string) bool {
	return setCondition(object, metav1.ConditionTrue, v1alpha1.ReasonProvisioned, message)
}

func markProvisioning(object computeObject, message string) bool {
	return setCondition(object, metav1.ConditionFalse, v1alpha1.ReasonProvisioning, message)
}

// markFailed records that the backend cannot serve the resource as it is. The reconciler
// keeps trying: what failed may be put right outside the resource.
func markFailed(object computeObject, cause error) bool {
	reason := v1alpha1.ReasonBackendFailed
	if errors.Is(cause, errBackendConflict) {
		reason = v1alpha1.ReasonBackendConflict
	}
	return setCondition(object, metav1.ConditionFalse, reason, cause.Error())
}

// backendFailure is a failure of the backend that the resource reports to its caller.
type backendFailure struct{ message string }

func (f backendFailure) Error() string { return f.message }

func failf(format string, args ...any) error {
	return backendFailure{message: fmt.Sprintf(format, args...)}
}

// reportable tells whether an error says something about the resource, to be recorded on it,
// rather than about a call that may simply be retried.
func reportable(err error) bool {
	var failure backendFailure
	return errors.Is(err, errBackendConflict) || errors.As(err, &failure) ||
		apierrors.IsInvalid(err) || apierrors.IsForbidden(err) || apierrors.IsBadRequest(err)
}

// settle records on a resource what provisioning it gave: in force, still waited for (and
// what for), or refused by the backend. It returns how long to wait before looking at the
// resource again, and the error when it is one of a call that is simply to be retried.
func settle(object computeObject, waitingFor string, err error) (time.Duration, error) {
	switch {
	case err != nil && !reportable(err):
		return 0, err
	case err != nil:
		markFailed(object, err)
		return failureRecheck, nil
	case waitingFor != "":
		markProvisioning(object, "waiting for "+waitingFor)
		return backendRecheck, nil
	}
	markReady(object, "provisioned")
	return 0, nil
}
