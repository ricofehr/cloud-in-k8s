package store

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cdi"
)

// Images reports the state of the import of the catalogue's images, read from the volumes the
// controller keeps for them in the platform namespace.
type Images struct {
	Client client.Reader
	// Namespace is the platform namespace.
	Namespace string
}

// Status tells whether the content of an image is in the cluster. A volume the platform did
// not make, whatever its state, is not the image's.
func (s *Images) Status(ctx context.Context, image domain.Image) (string, error) {
	volume := &cdi.DataVolume{}
	key := client.ObjectKey{Namespace: s.Namespace, Name: cdi.ImageVolumeName(image.Project, image.Name, image.Checksum)}
	if err := s.Client.Get(ctx, key, volume); err != nil {
		if apierrors.IsNotFound(err) {
			return domain.StatusPending, nil
		}
		return "", mapError(err, "image "+image.Name)
	}
	if volume.Labels[cdi.PlatformImageLabel] != "true" {
		return domain.StatusPending, nil
	}
	// A volume that was not asked to check the content it downloads against the checksum of
	// the catalogue holds a content nobody verified.
	source := volume.Spec.Source
	if source == nil || source.HTTP == nil || source.HTTP.Checksum != image.Checksum {
		return domain.StatusFailed, nil
	}
	if _, failed := volume.Failure(); failed {
		return domain.StatusFailed, nil
	}
	if volume.Status.Phase == cdi.PhaseSucceeded {
		return domain.StatusReady, nil
	}
	return domain.StatusPending, nil
}
