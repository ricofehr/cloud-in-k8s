// Package sql holds the Cloud SQL use cases: the instances of a project, their databases and
// users, the tiers and flags the installation offers, and the operations that track changes.
// The gateway computes nothing about the cluster here: it checks a request against the
// catalogue, writes the custom resource, and leaves the rest to the controllers.
package sql

import (
	"context"
	"fmt"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	computedomain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

// Store persists the resources of one Cloud SQL collection. Instances live in no location; the
// databases and users of an instance are addressed by the instance name as their location.
type Store[T any] interface {
	Create(ctx context.Context, resource T) (T, error)
	Get(ctx context.Context, projectID, location, name string) (T, error)
	List(ctx context.Context, projectID string) ([]T, error)
	// Update applies mutate to the stored resource and writes it back, failing with ABORTED
	// if the resource changed in between.
	Update(ctx context.Context, projectID, location, name string, mutate func(*T) error) (T, error)
	Delete(ctx context.Context, projectID, location, name string) error
}

// ChildStore is the store of what an instance holds.
type ChildStore[T any] interface {
	Store[T]
	// ListIn lists the resources of a project that belong to one instance.
	ListIn(ctx context.Context, projectID, instance string) ([]T, error)
}

// BackupRunStore persists the backup runs of the instances. A run lives in the instance that
// was backed up, which is its location.
type BackupRunStore interface {
	Create(ctx context.Context, run domain.BackupRun) (domain.BackupRun, error)
	Get(ctx context.Context, projectID, instance, name string) (domain.BackupRun, error)
	ListIn(ctx context.Context, projectID, instance string) ([]domain.BackupRun, error)
	Delete(ctx context.Context, projectID, instance, name string) error
}

// Authorizer checks that a caller holds a permission on a project.
type Authorizer interface {
	Require(ctx context.Context, caller auth.Principal, projectID, permission string) error
}

// Service implements the Cloud SQL use cases. Every method checks the caller's permission first.
type Service struct {
	Instances Store[domain.Instance]
	Databases ChildStore[domain.Database]
	Users     ChildStore[domain.User]
	// BackupRuns holds the runs that were asked for and the ones the schedule made.
	BackupRuns BackupRunStore
	// Catalog is what the installation offers.
	Catalog domain.Catalog
	// InstanceQuota is how many instances one project may hold.
	InstanceQuota int
	// Topology names the regions an instance may live in.
	Topology   computedomain.Topology
	Authorizer Authorizer
	// NewID draws the numeric id of a new instance.
	NewID func() (uint64, error)
	// Now tells the time, which gives a backup run its id and bounds a point in time.
	Now func() time.Time
	// Unavailable, when set, says what the installation lacks to serve Cloud SQL: every call
	// answers UNIMPLEMENTED with it.
	Unavailable string
}

// begin checks that the installation serves Cloud SQL, then that the caller holds the
// permissions on the project.
func (s *Service) begin(ctx context.Context, caller auth.Principal, projectID string, permissions ...string) error {
	if err := s.backend(); err != nil {
		return err
	}
	for _, permission := range permissions {
		if err := s.Authorizer.Require(ctx, caller, projectID, permission); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) backend() error {
	if s.Unavailable != "" {
		return apierror.New(apierror.Unimplemented, "%s", s.Unavailable)
	}
	return nil
}

func refuseDeleting(instance domain.Instance) error {
	if instance.Deleting {
		return apierror.New(apierror.FailedPrecondition, "the instance %s is being deleted", instance.Name)
	}
	return nil
}

// changeable reads an instance and refuses it when it is being deleted or stopped.
func (s *Service) changeable(ctx context.Context, projectID, name string) (domain.Instance, error) {
	instance, err := s.Instances.Get(ctx, projectID, "", name)
	if err != nil {
		return domain.Instance{}, err
	}
	if err := refuseDeleting(instance); err != nil {
		return domain.Instance{}, err
	}
	return instance, domain.CheckRunning(instance)
}

// backendName derives the name of what runs an instance in the cluster from the instance's id,
// which is unique and never reused: the instance name can be 98 characters long, the object
// names derived from the backend name are limited to 32.
func backendName(id uint64) string { return fmt.Sprintf("db-%d", id) }
