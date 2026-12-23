package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"math"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const (
	hierarchyLeaseName = "hierarchy"
	// DefaultLeaseDuration bounds how long a gateway that died holding the lock blocks the
	// changes of the hierarchy.
	DefaultLeaseDuration = 15 * time.Second
	// DefaultLockWait bounds how long a change waits for the lock before giving up.
	DefaultLockWait  = 5 * time.Second
	lockRetryPeriod  = 100 * time.Millisecond
	releaseTimeout   = 5 * time.Second
	holderSuffixSize = 8
)

// HierarchyLock serializes the changes of the resource hierarchy across every gateway with a
// Lease in the platform namespace. A Lease whose holder stopped renewing it for its duration is
// taken over.
type HierarchyLock struct {
	Client    client.Client
	Namespace string
	// Holder names this gateway in the Lease; each acquisition appends a random suffix.
	Holder   string
	Duration time.Duration
	Wait     time.Duration
	Now      func() time.Time
}

// Lock waits for the Lease and returns the function that releases it. It gives up with ABORTED
// once Wait is over.
func (l *HierarchyLock) Lock(ctx context.Context) (func(), error) {
	holder, err := l.holderID()
	if err != nil {
		return nil, err
	}
	deadline := l.Now().Add(l.Wait)
	for {
		held, err := l.tryAcquire(ctx, holder)
		if err != nil {
			return nil, err
		}
		if held != nil {
			return func() { l.release(held) }, nil
		}
		if l.Now().After(deadline) {
			return nil, apierror.New(apierror.Aborted, "another change of the resource hierarchy is in progress, retry")
		}
		select {
		case <-ctx.Done():
			return nil, apierror.Wrap(apierror.Aborted, ctx.Err(), "gave up waiting for the resource hierarchy lock")
		case <-time.After(lockRetryPeriod):
		}
	}
}

// tryAcquire creates the Lease, or takes over an expired one. It returns the Lease it now
// holds, or nil when another holder has it.
func (l *HierarchyLock) tryAcquire(ctx context.Context, holder string) (*coordinationv1.Lease, error) {
	now := metav1.NewMicroTime(l.Now())
	seconds := leaseSeconds(l.Duration)
	lease := &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Namespace: l.Namespace, Name: hierarchyLeaseName},
		Spec: coordinationv1.LeaseSpec{
			HolderIdentity: &holder, LeaseDurationSeconds: &seconds, AcquireTime: &now, RenewTime: &now,
		},
	}
	err := l.Client.Create(ctx, lease)
	if err == nil {
		return lease, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return nil, mapError(err, "the resource hierarchy lock")
	}
	current := &coordinationv1.Lease{}
	if err := l.Client.Get(ctx, client.ObjectKeyFromObject(lease), current); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, mapError(err, "the resource hierarchy lock")
	}
	if !l.expired(current) {
		return nil, nil
	}
	current.Spec = lease.Spec
	if err := l.Client.Update(ctx, current); err != nil {
		if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, mapError(err, "the resource hierarchy lock")
	}
	return current, nil
}

// leaseSeconds is a duration as the Lease states it: whole seconds, within what an int32 holds.
func leaseSeconds(duration time.Duration) int32 {
	whole := int64(duration / time.Second)
	return int32(min(max(whole, 0), math.MaxInt32))
}

func (l *HierarchyLock) expired(lease *coordinationv1.Lease) bool {
	if lease.Spec.RenewTime == nil || lease.Spec.LeaseDurationSeconds == nil {
		return true
	}
	duration := time.Duration(*lease.Spec.LeaseDurationSeconds) * time.Second
	return l.Now().After(lease.Spec.RenewTime.Add(duration))
}

// release deletes the Lease only if it is still the one acquired: a holder that overran its
// duration and was taken over must not drop the new holder's Lease. A failed release leaves the
// Lease to expire.
func (l *HierarchyLock) release(held *coordinationv1.Lease) {
	ctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
	defer cancel()
	version := held.ResourceVersion
	err := l.Client.Delete(ctx, held, client.Preconditions{UID: &held.UID, ResourceVersion: &version})
	if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
		slog.WarnContext(ctx, "the resource hierarchy lock was not released, it will expire", "error", err.Error())
	}
}

func (l *HierarchyLock) holderID() (string, error) {
	suffix := make([]byte, holderSuffixSize)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}
	return l.Holder + "-" + hex.EncodeToString(suffix), nil
}
