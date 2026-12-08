package compute

import (
	"context"
	"slices"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
)

// ImageStatus tells whether the content of a catalogue image is available in the cluster:
// domain.StatusReady, domain.StatusPending or domain.StatusFailed.
type ImageStatus interface {
	Status(ctx context.Context, image domain.Image) (string, error)
}

// Image is a catalogue image and the state of its import.
type Image struct {
	domain.Image
	Status string
}

// computeBackend answers UNIMPLEMENTED on an installation that cannot back disks.
func (s *Service) computeBackend() error {
	if !s.Topology.Catalog.Enabled {
		return apierror.New(apierror.Unimplemented,
			"this installation has no compute backend: images, machine types, disk types and disks are not supported by this platform")
	}
	return nil
}

func (s *Service) zone(name string) error {
	if _, found := s.Topology.Zone(name); !found {
		return apierror.New(apierror.NotFound, "zone %q not found", name)
	}
	return nil
}

// catalogRead checks what every read of a zonal catalogue needs: the backend, the permission
// and, unless empty, the zone.
func (s *Service) catalogRead(ctx context.Context, caller auth.Principal, projectID, permission, zone string) error {
	if err := s.computeBackend(); err != nil {
		return err
	}
	if err := s.require(ctx, caller, projectID, permission); err != nil {
		return err
	}
	if zone == "" {
		return nil
	}
	return s.zone(zone)
}

// ListMachineTypes returns the machine types of a zone, ordered by name. They are the same in
// every zone, so an empty zone lists them for an aggregated answer.
func (s *Service) ListMachineTypes(ctx context.Context, caller auth.Principal, projectID, zone string) ([]domain.MachineType, error) {
	if err := s.catalogRead(ctx, caller, projectID, iam.PermMachineTypesList, zone); err != nil {
		return nil, err
	}
	machineTypes := slices.Clone(s.Topology.Catalog.MachineTypes)
	sortByName(machineTypes, func(m domain.MachineType) string { return m.Name })
	return machineTypes, nil
}

// GetMachineType returns one machine type of a zone.
func (s *Service) GetMachineType(ctx context.Context, caller auth.Principal, projectID, zone, name string) (domain.MachineType, error) {
	if err := s.catalogRead(ctx, caller, projectID, iam.PermMachineTypesGet, zone); err != nil {
		return domain.MachineType{}, err
	}
	machineType, found := s.Topology.Catalog.MachineType(name)
	if !found {
		return domain.MachineType{}, apierror.New(apierror.NotFound, "machine type %q not found", name)
	}
	return machineType, nil
}

// ListDiskTypes returns the disk types of a zone, ordered by name; an empty zone lists them
// for an aggregated answer.
func (s *Service) ListDiskTypes(ctx context.Context, caller auth.Principal, projectID, zone string) ([]domain.DiskType, error) {
	if err := s.catalogRead(ctx, caller, projectID, iam.PermDiskTypesList, zone); err != nil {
		return nil, err
	}
	diskTypes := slices.Clone(s.Topology.Catalog.DiskTypes)
	sortByName(diskTypes, func(d domain.DiskType) string { return d.Name })
	return diskTypes, nil
}

// GetDiskType returns one disk type of a zone.
func (s *Service) GetDiskType(ctx context.Context, caller auth.Principal, projectID, zone, name string) (domain.DiskType, error) {
	if err := s.catalogRead(ctx, caller, projectID, iam.PermDiskTypesGet, zone); err != nil {
		return domain.DiskType{}, err
	}
	diskType, found := s.Topology.Catalog.DiskType(name)
	if !found {
		return domain.DiskType{}, apierror.New(apierror.NotFound, "disk type %q not found", name)
	}
	return diskType, nil
}

// imageRead checks what a read of images needs. The images of an image project are public:
// any authenticated caller reads them. An ordinary project requires the permission, and holds
// no image.
func (s *Service) imageRead(ctx context.Context, caller auth.Principal, projectID, permission string) error {
	if err := s.computeBackend(); err != nil {
		return err
	}
	if s.Topology.Catalog.IsImageProject(projectID) {
		return nil
	}
	return s.require(ctx, caller, projectID, permission)
}

func (s *Service) withStatus(ctx context.Context, image domain.Image) (Image, error) {
	status, err := s.Images.Status(ctx, image)
	return Image{Image: image, Status: status}, err
}

// ListImages returns the images of a project, ordered by name.
func (s *Service) ListImages(ctx context.Context, caller auth.Principal, projectID string) ([]Image, error) {
	if err := s.imageRead(ctx, caller, projectID, iam.PermImagesList); err != nil {
		return nil, err
	}
	images := []Image{}
	for _, image := range s.Topology.Catalog.ImagesOf(projectID) {
		withStatus, err := s.withStatus(ctx, image)
		if err != nil {
			return nil, err
		}
		images = append(images, withStatus)
	}
	return images, nil
}

// GetImage returns one image of a project.
func (s *Service) GetImage(ctx context.Context, caller auth.Principal, projectID, name string) (Image, error) {
	if err := s.imageRead(ctx, caller, projectID, iam.PermImagesGet); err != nil {
		return Image{}, err
	}
	image, found := s.Topology.Catalog.Image(projectID, name)
	if !found {
		return Image{}, apierror.New(apierror.NotFound, "image %q not found", name)
	}
	return s.withStatus(ctx, image)
}

// preferred picks, among images listed by order of preference, the first whose content is in
// the cluster. When none is ready it returns the first, with its state: a family whose newest
// build is still being imported keeps resolving to the build before it.
func (s *Service) preferred(ctx context.Context, candidates []domain.Image) (Image, error) {
	var first Image
	for index, candidate := range candidates {
		image, err := s.withStatus(ctx, candidate)
		if err != nil {
			return Image{}, err
		}
		if image.Status == domain.StatusReady {
			return image, nil
		}
		if index == 0 {
			first = image
		}
	}
	return first, nil
}

// GetImageFromFamily returns the newest usable image of a family of a project.
func (s *Service) GetImageFromFamily(ctx context.Context, caller auth.Principal, projectID, family string) (Image, error) {
	if err := s.imageRead(ctx, caller, projectID, iam.PermImagesGet); err != nil {
		return Image{}, err
	}
	members := s.Topology.Catalog.Family(projectID, family)
	if len(members) == 0 {
		return Image{}, apierror.New(apierror.NotFound, "no image belongs to family %q", family)
	}
	return s.preferred(ctx, members)
}

// RefuseImageChange answers a call that would create, change or delete an image: the
// catalogue is the installation's, and the API never changes it.
func (s *Service) RefuseImageChange() error {
	if err := s.computeBackend(); err != nil {
		return err
	}
	return apierror.New(apierror.Unimplemented,
		"creating, changing or deleting images is not supported by this platform: images come from the catalogue of the installation, in %s",
		strings.Join(s.Topology.Catalog.ImageProjects(), ", "))
}
