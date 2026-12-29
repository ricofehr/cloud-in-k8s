// Package operation models long-running operations without storing them: an operation name
// carries a reference to its target, and its state is derived from the target's current state.
package operation

import (
	"encoding/base64"
	"encoding/json"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// Verb is the change an operation tracks.
type Verb string

const (
	VerbCreate Verb = "create"
	VerbDelete Verb = "delete"
	VerbUpdate Verb = "update"
)

// Ref identifies the target of an operation and the change applied to it.
type Ref struct {
	Verb      Verb   `json:"v"`
	Kind      string `json:"k"`
	Namespace string `json:"ns,omitempty"`
	Name      string `json:"n"`
	// UID pins the operation to one incarnation of the target.
	UID string `json:"u"`
	// Generation is the version of the target an update produced; zero for other verbs.
	Generation int64 `json:"g,omitempty"`
	// Sequence numbers the request of an update for the targets that count them, such as the
	// restores of an instance: the outcome of the request is told by the sequence, which later
	// changes of the target do not move.
	Sequence int64 `json:"s,omitempty"`
}

// Encode returns the opaque identifier of the operation.
func (r Ref) Encode() string {
	// Marshalling a struct of strings cannot fail.
	raw, _ := json.Marshal(r)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// Decode parses an operation identifier. Anything the platform could not have issued is NOT_FOUND.
func Decode(id string) (Ref, error) {
	notFound := apierror.New(apierror.NotFound, "operation not found")
	raw, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil {
		return Ref{}, notFound
	}
	var ref Ref
	if err := json.Unmarshal(raw, &ref); err != nil {
		return Ref{}, notFound
	}
	knownVerb := ref.Verb == VerbCreate || ref.Verb == VerbDelete || ref.Verb == VerbUpdate
	if !knownVerb || ref.Kind == "" || ref.Name == "" || ref.UID == "" {
		return Ref{}, notFound
	}
	if (ref.Verb == VerbUpdate) != (ref.Generation > 0) {
		return Ref{}, notFound
	}
	return ref, nil
}

// Snapshot is the state of an operation's target at polling time.
type Snapshot struct {
	Exists bool
	UID    string
	Ready  bool
	// ObservedGeneration is the newest version of the target the platform has acted on.
	ObservedGeneration int64
	// Failure is set when the platform gave up applying the change.
	Failure *apierror.Error
}

// State is the outcome of polling an operation.
type State struct {
	Done bool
	Err  *apierror.Error
}

// Derive computes the state of an operation from a snapshot of its target.
func Derive(ref Ref, target Snapshot) (State, error) {
	sameIncarnation := target.Exists && target.UID == ref.UID
	if ref.Verb == VerbDelete {
		return State{Done: !sameIncarnation}, nil
	}
	if !sameIncarnation {
		return State{}, apierror.New(apierror.NotFound, "operation not found")
	}
	if ref.Verb == VerbUpdate && target.ObservedGeneration < ref.Generation {
		// Whatever the target reports still describes the version before the update.
		return State{}, nil
	}
	if target.Failure != nil {
		//nolint:nilerr // The failure is the outcome of the operation, not of polling it.
		return State{Done: true, Err: target.Failure}, nil
	}
	return State{Done: target.Ready}, nil
}
