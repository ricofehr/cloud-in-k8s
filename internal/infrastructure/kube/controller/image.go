package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cdi"
)

// DefaultImageSyncInterval is how often the image importer compares the catalogue with the
// cluster: the catalogue only changes with the installation, the interval repairs what was
// removed by hand.
const DefaultImageSyncInterval = time.Minute

const labelTrue = "true"

// gibibytes converts a size in GB, as the Compute API counts them, into a quantity.
func gibibytes(sizeGB int64) resource.Quantity {
	return *resource.NewQuantity(sizeGB<<30, resource.BinarySI)
}

// storageClass turns the storage class of a disk type into what a volume asks for: nil lets
// the cluster pick its default class.
func storageClass(diskType compute.DiskType) *string {
	if diskType.StorageClass == "" {
		return nil
	}
	return &diskType.StorageClass
}

// ImageImporter keeps one DataVolume per image of the catalogue in the platform namespace, so
// that the content of every image is in the cluster before anyone creates a disk from it.
type ImageImporter struct {
	Client  client.Client
	Catalog compute.Catalog
	// Namespace is the platform namespace.
	Namespace string
	// Interval is the pause between two comparisons; zero means the default.
	Interval time.Duration
}

// Start runs the importer until the context ends. The manager starts it once it leads.
func (i *ImageImporter) Start(ctx context.Context) error {
	interval := i.Interval
	if interval == 0 {
		interval = DefaultImageSyncInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := i.Sync(ctx); err != nil && ctx.Err() == nil {
			log.FromContext(ctx).Error(err, "image import: the catalogue could not be compared with the cluster")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Sync makes the image volumes of the platform namespace match the catalogue: it creates the
// missing ones and deletes those the catalogue no longer names. A volume the platform did not
// make is never touched. One image that cannot be handled does not stop the others.
func (i *ImageImporter) Sync(ctx context.Context) error {
	var failures []error
	wanted := map[string]bool{}
	for _, image := range i.Catalog.Images {
		name := cdi.ImageVolumeName(image.Project, image.Name, image.Checksum)
		wanted[name] = true
		failures = append(failures, i.ensure(ctx, name, image))
	}
	volumes := &cdi.DataVolumeList{}
	if err := i.Client.List(ctx, volumes, client.InNamespace(i.Namespace), client.MatchingLabels{cdi.PlatformImageLabel: labelTrue}); err != nil {
		return errors.Join(append(failures, err)...)
	}
	var stale []*cdi.DataVolume
	for index := range volumes.Items {
		if volume := &volumes.Items[index]; !wanted[volume.Name] && volume.DeletionTimestamp.IsZero() {
			stale = append(stale, volume)
		}
	}
	if len(stale) == 0 {
		return errors.Join(failures...)
	}
	copying, err := i.sourcesBeingCopied(ctx)
	if err != nil {
		return errors.Join(append(failures, err)...)
	}
	for _, volume := range stale {
		// A disk still being filled from the image keeps its source until it is done.
		if copying[volume.Name] {
			continue
		}
		failures = append(failures, client.IgnoreNotFound(i.Client.Delete(ctx, volume)))
	}
	return errors.Join(failures...)
}

// sourcesBeingCopied names the volumes of the platform namespace that a volume elsewhere is
// still being filled from.
func (i *ImageImporter) sourcesBeingCopied(ctx context.Context) (map[string]bool, error) {
	all := &cdi.DataVolumeList{}
	if err := i.Client.List(ctx, all); err != nil {
		return nil, err
	}
	copying := map[string]bool{}
	for index := range all.Items {
		volume := &all.Items[index]
		source := volume.Spec.Source
		if source != nil && source.PVC != nil && source.PVC.Namespace == i.Namespace && volume.Status.Phase != cdi.PhaseSucceeded {
			copying[source.PVC.Name] = true
		}
	}
	return copying, nil
}

func (i *ImageImporter) ensure(ctx context.Context, name string, image compute.Image) error {
	existing := &cdi.DataVolume{}
	err := i.Client.Get(ctx, client.ObjectKey{Namespace: i.Namespace, Name: name}, existing)
	if err == nil {
		if existing.Labels[cdi.PlatformImageLabel] != labelTrue {
			log.FromContext(ctx).Info("image import: a volume the platform did not make holds the name of an image; the image stays unavailable",
				"volume", name, "image", image.Name, "imageProject", image.Project)
		}
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	volume := &cdi.DataVolume{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: i.Namespace, Name: name,
			Labels: map[string]string{cdi.PlatformImageLabel: labelTrue},
			Annotations: map[string]string{
				cdi.ImageProjectAnnotation: image.Project, cdi.ImageNameAnnotation: image.Name,
				cdi.ImmediateBindingAnnotation: labelTrue,
			},
		},
		Spec: cdi.DataVolumeSpec{
			Source: &cdi.Source{HTTP: &cdi.SourceHTTP{URL: image.URL, Checksum: image.Checksum}},
			Storage: &cdi.Storage{
				StorageClassName: i.imageStorageClass(),
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: gibibytes(image.SizeGB)},
				},
			},
		},
	}
	if err := i.Client.Create(ctx, volume); err != nil {
		return client.IgnoreAlreadyExists(err)
	}
	// An API server drops the fields its version of a kind does not know. A CDI too old to
	// check a download against a checksum would import the image unverified: nothing is kept.
	if volume.Spec.Source == nil || volume.Spec.Source.HTTP == nil || volume.Spec.Source.HTTP.Checksum != image.Checksum {
		if err := i.Client.Delete(ctx, volume); client.IgnoreNotFound(err) != nil {
			return err
		}
		return fmt.Errorf("the CDI of this cluster does not verify the checksum of a download: image %q of %q is not imported", image.Name, image.Project)
	}
	return nil
}

// imageStorageClass is the class images are kept on: the one of the first disk type.
func (i *ImageImporter) imageStorageClass() *string {
	if len(i.Catalog.DiskTypes) == 0 {
		return nil
	}
	return storageClass(i.Catalog.DiskTypes[0])
}
