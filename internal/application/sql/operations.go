package sql

import (
	"cmp"
	"context"
	"slices"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	computedomain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

// Target kinds written into Cloud SQL operations. Restarting, restoring and cloning an instance
// are kinds of their own, a change of the instance that Cloud SQL reports as a RESTART, a
// RESTORE_VOLUME and a CLONE.
const (
	KindInstance  = "SQLInstance"
	KindRestart   = "SQLInstanceRestart"
	KindRestore   = "SQLInstanceRestore"
	KindClone     = "SQLInstanceClone"
	KindDatabase  = "SQLDatabase"
	KindUser      = "SQLUser"
	KindBackupRun = "SQLBackupRun"
)

// operationTypes are Google's operationType of a change, by target kind and verb.
var operationTypes = map[string]map[operation.Verb]string{
	KindInstance:  {operation.VerbCreate: "CREATE", operation.VerbUpdate: "UPDATE", operation.VerbDelete: "DELETE"},
	KindRestart:   {operation.VerbUpdate: "RESTART"},
	KindRestore:   {operation.VerbUpdate: "RESTORE_VOLUME"},
	KindClone:     {operation.VerbCreate: "CLONE"},
	KindDatabase:  {operation.VerbCreate: "CREATE_DATABASE", operation.VerbUpdate: "UPDATE_DATABASE", operation.VerbDelete: "DELETE_DATABASE"},
	KindUser:      {operation.VerbCreate: "CREATE_USER", operation.VerbUpdate: "UPDATE_USER", operation.VerbDelete: "DELETE_USER"},
	KindBackupRun: {operation.VerbCreate: "BACKUP_VOLUME", operation.VerbDelete: "DELETE_BACKUP"},
}

// aboutInstance tells whether operations of a kind are named after the instance they change,
// rather than after something it holds.
func aboutInstance(kind string) bool {
	return kind == KindInstance || kind == KindRestart || kind == KindRestore || kind == KindClone
}

// Operation is a Cloud SQL operation and its state. A freshly started one has the zero state.
type Operation struct {
	Ref   operation.Ref
	State operation.State
	// Target is what the operation is about, as the platform last read it. The platform keeps
	// no operation records, so this is all it knows of when the operation started.
	Target computedomain.Meta
}

// Type returns Google's operationType.
func (o Operation) Type() string { return operationTypes[o.Ref.Kind][o.Ref.Verb] }

// Instance returns the name of the instance the operation is about.
func (o Operation) Instance() string {
	if aboutInstance(o.Ref.Kind) {
		return o.Ref.Name
	}
	instance, _ := computedomain.SplitObjectKey(o.Ref.Name)
	return instance
}

// Resource returns the name of the database, user or backup run the operation is about, empty for one that
// is about an instance.
func (o Operation) Resource() string {
	if aboutInstance(o.Ref.Kind) {
		return ""
	}
	_, name := computedomain.SplitObjectKey(o.Ref.Name)
	return name
}

// started is the operation a change that was just written begins.
func started(verb operation.Verb, kind, location string, meta computedomain.Meta) Operation {
	ref := operation.Ref{
		Verb: verb, Kind: kind, Namespace: meta.ProjectID, Name: computedomain.ObjectKey(location, meta.Name), UID: meta.UID,
	}
	if verb == operation.VerbUpdate {
		ref.Generation = meta.Generation
	}
	return Operation{Ref: ref, Target: meta}
}

// observed is the operation a resource's current generation stands for, with its state.
func observed(kind, location string, meta computedomain.Meta) (Operation, error) {
	verb := operation.VerbUpdate
	switch {
	case meta.Deleting:
		verb = operation.VerbDelete
	case meta.Generation <= 1:
		verb = operation.VerbCreate
	}
	op := started(verb, kind, location, meta)
	state, err := derive(op.Ref, meta, true)
	op.State = state
	return op, err
}

// derive computes the state of an operation from its target.
func derive(ref operation.Ref, meta computedomain.Meta, exists bool) (operation.State, error) {
	snapshot := operation.Snapshot{Exists: exists, UID: meta.UID, Ready: meta.Ready, ObservedGeneration: meta.ObservedGeneration}
	if meta.Failure != "" {
		snapshot.Failure = apierror.New(apierror.FailedPrecondition, "%s", meta.Failure)
	}
	state, err := operation.Derive(ref, snapshot)
	if ref.Kind == KindClone && ref.Verb == operation.VerbCreate && apierror.Is(err, apierror.NotFound) {
		// A clone whose data cannot be recovered is removed by the platform rather than left
		// failed, and the operation that made it ends with the error.
		return operation.State{Done: true, Err: apierror.New(apierror.FailedPrecondition,
			"the instance %s was removed before it was ready: its data could not be recovered, or it was deleted", ref.Name)}, nil
	}
	return state, err
}

// targetMeta reads the target of an operation; exists is false when it is gone.
func (s *Service) targetMeta(ctx context.Context, ref operation.Ref) (meta computedomain.Meta, exists bool, err error) {
	switch ref.Kind {
	case KindInstance, KindRestart, KindRestore, KindClone:
		instance, err := s.Instances.Get(ctx, ref.Namespace, "", ref.Name)
		meta, exists = instance.Meta, err == nil
		if refusal := instance.RefusedRestore; exists && ref.Kind == KindRestore && refusal != nil && refusal.Sequence == ref.Sequence {
			// The instance carries on with its data once it refuses a restore: only the refusal
			// tells that the restore did not happen.
			meta.Failure = refusal.Message
		}
		return meta, exists, notFoundIsGone(err)
	case KindBackupRun:
		instance, name := computedomain.SplitObjectKey(ref.Name)
		run, err := s.BackupRuns.Get(ctx, ref.Namespace, instance, name)
		meta, exists = run.Meta, err == nil
		return meta, exists, notFoundIsGone(err)
	case KindDatabase:
		instance, name := computedomain.SplitObjectKey(ref.Name)
		database, err := s.Databases.Get(ctx, ref.Namespace, instance, name)
		meta, exists = database.Meta, err == nil
		return meta, exists, notFoundIsGone(err)
	case KindUser:
		instance, name := computedomain.SplitObjectKey(ref.Name)
		user, err := s.Users.Get(ctx, ref.Namespace, instance, name)
		meta, exists = user.Meta, err == nil
		return meta, exists, notFoundIsGone(err)
	}
	return computedomain.Meta{}, false, apierror.New(apierror.NotFound, "operation not found")
}

func notFoundIsGone(err error) error {
	if apierror.Is(err, apierror.NotFound) {
		return nil
	}
	return err
}

// GetOperation polls an operation of a project by its name. The caller must be allowed to read
// instances.
func (s *Service) GetOperation(ctx context.Context, caller auth.Principal, projectID, name string) (Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLInstancesGet); err != nil {
		return Operation{}, err
	}
	ref, err := operation.Decode(name)
	if err != nil {
		return Operation{}, err
	}
	if _, known := operationTypes[ref.Kind]; !known || ref.Namespace != projectID {
		return Operation{}, apierror.New(apierror.NotFound, "operation not found")
	}
	meta, exists, err := s.targetMeta(ctx, ref)
	if err != nil {
		return Operation{}, err
	}
	state, err := derive(ref, meta, exists)
	if err != nil {
		return Operation{}, err
	}
	return Operation{Ref: ref, State: state, Target: meta}, nil
}

// ListOperations returns the operations the current generations of an instance, its databases,
// its users and its on-demand backup runs stand for, the newest first. Older ones are not kept.
func (s *Service) ListOperations(ctx context.Context, caller auth.Principal, projectID, instanceName string) ([]Operation, error) {
	if err := s.begin(ctx, caller, projectID, iam.PermSQLInstancesList); err != nil {
		return nil, err
	}
	instance, err := s.Instances.Get(ctx, projectID, "", instanceName)
	if err != nil {
		return nil, err
	}
	databases, err := s.Databases.ListIn(ctx, projectID, instanceName)
	if err != nil {
		return nil, err
	}
	users, err := s.Users.ListIn(ctx, projectID, instanceName)
	if err != nil {
		return nil, err
	}
	runs, err := s.currentRuns(ctx, instance)
	if err != nil {
		return nil, err
	}
	operations := make([]Operation, 0, 1+len(databases)+len(users)+len(runs))
	add := func(kind, location string, meta computedomain.Meta) error {
		op, err := observed(kind, location, meta)
		operations = append(operations, op)
		return err
	}
	if err := add(KindInstance, "", instance.Meta); err != nil {
		return nil, err
	}
	for _, database := range databases {
		if err := add(KindDatabase, instanceName, database.Meta); err != nil {
			return nil, err
		}
	}
	for _, user := range users {
		if err := add(KindUser, instanceName, user.Meta); err != nil {
			return nil, err
		}
	}
	for _, run := range runs {
		if run.Type == domain.BackupOnDemand {
			if err := add(KindBackupRun, instanceName, run.Meta); err != nil {
				return nil, err
			}
		}
	}
	slices.SortStableFunc(operations, func(a, b Operation) int {
		return cmp.Or(b.Target.CreationTime.Compare(a.Target.CreationTime), cmp.Compare(a.Ref.Name, b.Ref.Name))
	})
	return operations, nil
}
