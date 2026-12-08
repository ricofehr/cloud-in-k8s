package controller

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cdi"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// DiskReconciler gives each ComputeDisk a DataVolume in its project namespace: blank, or a
// copy of the catalogue image it was created from.
type DiskReconciler struct {
	Client  client.Client
	Catalog compute.Catalog
	// PlatformNamespace is where the volumes of the catalogue images live.
	PlatformNamespace string
}

// SetupWithManager registers the reconciler.
func (r *DiskReconciler) SetupWithManager(manager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(manager).
		For(&v1alpha1.ComputeDisk{}).
		Owns(&cdi.DataVolume{}).
		Complete(r)
}

// Reconcile drives one disk towards its desired state.
func (r *DiskReconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	disk := &v1alpha1.ComputeDisk{}
	if err := r.Client.Get(ctx, request.NamespacedName, disk); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !disk.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, disk)
	}
	if controllerutil.AddFinalizer(disk, computeFinalizer) {
		if err := r.Client.Update(ctx, disk); err != nil {
			return ctrl.Result{}, err
		}
	}
	waitingFor, err := r.provision(ctx, disk)
	retryAfter, err := settle(disk, waitingFor, err)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Client.Status().Update(ctx, disk); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// source says where the content of a new disk comes from.
func (r *DiskReconciler) source(disk *v1alpha1.ComputeDisk) (*cdi.Source, error) {
	from := disk.Spec.SourceImage
	if from == nil {
		return &cdi.Source{Blank: &cdi.SourceBlank{}}, nil
	}
	image, found := r.Catalog.Image(from.Project, from.Name)
	if !found || formatID(image.ID()) != from.ID {
		return nil, failf("image %q of %q is no longer in the catalogue of the installation", from.Name, from.Project)
	}
	claim := cdi.ImageVolumeName(image.Project, image.Name, image.Checksum)
	return &cdi.Source{PVC: &cdi.SourcePVC{Namespace: r.PlatformNamespace, Name: claim}}, nil
}

// ensureVolume creates the volume of a disk, or reads the one it has. CDI acts on a DataVolume
// as created: its source and its storage are never changed afterwards, and the disk grows
// through its claim.
func (r *DiskReconciler) ensureVolume(ctx context.Context, disk *v1alpha1.ComputeDisk, volume *cdi.DataVolume, diskType compute.DiskType) error {
	err := r.Client.Get(ctx, client.ObjectKeyFromObject(volume), volume)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	exists := err == nil
	var source *cdi.Source
	if !exists {
		if source, err = r.source(disk); err != nil {
			return err
		}
	}
	var ownershipErr error
	err = ensure(ctx, r.Client, disk, volume, func() {
		if !exists {
			// The owner annotations are already there: this one is added to them.
			volume.Annotations[cdi.ImmediateBindingAnnotation] = labelTrue
			volume.Spec = cdi.DataVolumeSpec{
				Source: source,
				Storage: &cdi.Storage{
					StorageClassName: storageClass(diskType),
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceStorage: gibibytes(disk.Spec.SizeGB)},
					},
				},
			}
		}
		ownershipErr = controllerutil.SetControllerReference(disk, volume, r.Client.Scheme())
	})
	return firstError(err, ownershipErr)
}

// provision creates what the disk needs and reports what it is still waiting for.
func (r *DiskReconciler) provision(ctx context.Context, disk *v1alpha1.ComputeDisk) (waitingFor string, err error) {
	diskType, offered := r.Catalog.DiskType(disk.Spec.Type)
	if !offered {
		return "", failf("disk type %q is no longer offered by the installation", disk.Spec.Type)
	}
	size := gibibytes(disk.Spec.SizeGB)
	volume := &cdi.DataVolume{ObjectMeta: metav1.ObjectMeta{Namespace: disk.Namespace, Name: backendName(disk)}}
	if err := r.ensureVolume(ctx, disk, volume, diskType); err != nil {
		return "", err
	}
	if message, failed := volume.Failure(); failed {
		return "", failf("the volume of the disk could not be provisioned: %s", message)
	}
	if volume.Status.Phase != cdi.PhaseSucceeded {
		return "the volume of the disk", nil
	}

	claim := &corev1.PersistentVolumeClaim{}
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: disk.Namespace, Name: volume.Name}, claim); err != nil {
		if apierrors.IsNotFound(err) {
			return "the claim of the disk", nil
		}
		return "", err
	}
	if !metav1.IsControlledBy(claim, volume) {
		return "", fmt.Errorf("%w: claim %s exists and does not belong to the volume of the disk", errBackendConflict, claim.Name)
	}
	if requested := claim.Spec.Resources.Requests[corev1.ResourceStorage]; requested.Cmp(size) < 0 {
		before := claim.DeepCopy()
		claim.Spec.Resources.Requests[corev1.ResourceStorage] = size
		if err := r.Client.Patch(ctx, claim, client.MergeFrom(before)); err != nil {
			return "", err
		}
	}
	if capacity := claim.Status.Capacity[corev1.ResourceStorage]; capacity.Cmp(size) < 0 {
		return "the volume of the disk to reach its size", nil
	}
	disk.Status.Volume = claim.Name
	return "", nil
}

// finalize removes the volume of a disk, and releases the disk once its claim is gone.
func (r *DiskReconciler) finalize(ctx context.Context, disk *v1alpha1.ComputeDisk) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(disk, computeFinalizer) {
		return ctrl.Result{}, nil
	}
	volumeGone, err := removeOwned(ctx, r.Client, disk, &cdi.DataVolumeList{}, nil)
	if err != nil {
		return ctrl.Result{}, err
	}
	claimGone, err := r.claimGone(ctx, disk)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !volumeGone || !claimGone {
		return ctrl.Result{RequeueAfter: backendRecheck}, nil
	}
	controllerutil.RemoveFinalizer(disk, computeFinalizer)
	return ctrl.Result{}, r.Client.Update(ctx, disk)
}

// claimGone reports whether nothing is left of the claim of a disk whose volume is gone. A
// volume of the same name that is still there was not made for the disk, and neither was its
// claim: they are not waited for.
func (r *DiskReconciler) claimGone(ctx context.Context, disk *v1alpha1.ComputeDisk) (bool, error) {
	key := client.ObjectKey{Namespace: disk.Namespace, Name: backendName(disk)}
	err := r.Client.Get(ctx, key, &cdi.DataVolume{})
	if err == nil {
		return true, nil
	}
	if !apierrors.IsNotFound(err) {
		return false, err
	}
	claim := &corev1.PersistentVolumeClaim{}
	if err := r.Client.Get(ctx, key, claim); err != nil {
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	}
	return !claimOf(claim, disk), nil
}

// claimOf reports whether a claim was owned by the volume the platform made for a disk, once
// that volume is gone and can no longer be compared with: CDI makes a DataVolume the owner of
// its claim. A claim of that name with another owner is not the disk's, and is not waited for.
func claimOf(claim *corev1.PersistentVolumeClaim, disk *v1alpha1.ComputeDisk) bool {
	for _, owner := range claim.OwnerReferences {
		if owner.Kind == "DataVolume" && owner.Name == backendName(disk) {
			return true
		}
	}
	return false
}
