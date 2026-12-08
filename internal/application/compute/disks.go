package compute

import (
	"context"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
)

// KindDisk is the target kind written into the operations of disks.
const KindDisk = "ComputeDisk"

// sourceImage resolves the image a disk is created from and checks that its content is there.
func (s *Service) sourceImage(ctx context.Context, reference string) (*domain.Image, error) {
	candidates, err := s.Topology.Catalog.ParseImageReference(reference)
	if err != nil {
		return nil, err
	}
	image, err := s.preferred(ctx, candidates)
	if err != nil {
		return nil, err
	}
	if image.Status != domain.StatusReady {
		return nil, apierror.New(apierror.FailedPrecondition,
			"image %q is %s: a disk can be created from it once it is %s", image.Name, image.Status, domain.StatusReady)
	}
	return &image.Image, nil
}

// InsertDisk starts the creation of a disk, blank or holding the content of the image that
// sourceImage refers to.
func (s *Service) InsertDisk(ctx context.Context, caller auth.Principal, disk domain.Disk, sourceImage string) (operation.Ref, error) {
	if err := s.computeBackend(); err != nil {
		return operation.Ref{}, err
	}
	if err := s.require(ctx, caller, disk.ProjectID, iam.PermDisksCreate); err != nil {
		return operation.Ref{}, err
	}
	if err := s.zone(disk.Zone); err != nil {
		return operation.Ref{}, err
	}
	created, err := s.createDisk(ctx, disk, sourceImage)
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbCreate, KindDisk, created.Meta, created.Zone), nil
}

// createDisk validates and stores a new disk for a caller already allowed to create it in the
// zone it names.
func (s *Service) createDisk(ctx context.Context, disk domain.Disk, sourceImage string) (domain.Disk, error) {
	var image *domain.Image
	if sourceImage != "" {
		var err error
		if image, err = s.sourceImage(ctx, sourceImage); err != nil {
			return domain.Disk{}, err
		}
	}
	if err := s.Topology.Catalog.PrepareDisk(&disk, image); err != nil {
		return domain.Disk{}, err
	}
	held, err := s.Disks.List(ctx, disk.ProjectID)
	if err != nil {
		return domain.Disk{}, err
	}
	if err := domain.CheckDiskQuotas(s.Topology.EffectiveQuotas(), held, true, disk.SizeGB); err != nil {
		return domain.Disk{}, err
	}
	if disk.ID, err = s.NewID(); err != nil {
		return domain.Disk{}, err
	}
	disk.Volume, disk.Users = "", nil
	return s.Disks.Create(ctx, disk)
}

// diskAccess checks what every call on the disks of a zone needs.
func (s *Service) diskAccess(ctx context.Context, caller auth.Principal, projectID, zone, permission string) error {
	if err := s.computeBackend(); err != nil {
		return err
	}
	if err := s.require(ctx, caller, projectID, permission); err != nil {
		return err
	}
	return s.zone(zone)
}

// GetDisk returns a disk.
func (s *Service) GetDisk(ctx context.Context, caller auth.Principal, projectID, zone, name string) (domain.Disk, error) {
	if err := s.diskAccess(ctx, caller, projectID, zone, iam.PermDisksGet); err != nil {
		return domain.Disk{}, err
	}
	return s.Disks.Get(ctx, projectID, zone, name)
}

// ListDisks returns the disks of a project in one zone, ordered by name.
func (s *Service) ListDisks(ctx context.Context, caller auth.Principal, projectID, zone string) ([]domain.Disk, error) {
	if err := s.zone(zone); err != nil {
		return nil, err
	}
	byZone, err := s.AggregatedDisks(ctx, caller, projectID)
	return byZone[zone], err
}

// AggregatedDisks returns the disks of a project per zone, every zone of the installation
// being present.
func (s *Service) AggregatedDisks(ctx context.Context, caller auth.Principal, projectID string) (map[string][]domain.Disk, error) {
	if err := s.computeBackend(); err != nil {
		return nil, err
	}
	if err := s.require(ctx, caller, projectID, iam.PermDisksList); err != nil {
		return nil, err
	}
	all, err := s.Disks.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	sortByName(all, func(d domain.Disk) string { return d.Name })
	byZone := map[string][]domain.Disk{}
	for _, zone := range s.Topology.Zones() {
		byZone[zone.Name] = []domain.Disk{}
	}
	for _, disk := range all {
		byZone[disk.Zone] = append(byZone[disk.Zone], disk)
	}
	return byZone, nil
}

// ResizeDisk starts growing a disk to sizeGB.
func (s *Service) ResizeDisk(ctx context.Context, caller auth.Principal, projectID, zone, name string, sizeGB int64) (operation.Ref, error) {
	if err := s.diskAccess(ctx, caller, projectID, zone, iam.PermDisksResize); err != nil {
		return operation.Ref{}, err
	}
	held, err := s.Disks.List(ctx, projectID)
	if err != nil {
		return operation.Ref{}, err
	}
	updated, err := s.Disks.Update(ctx, projectID, zone, name, func(disk *domain.Disk) error {
		if err := s.Topology.Catalog.CheckResize(*disk, sizeGB); err != nil {
			return err
		}
		if err := domain.CheckDiskQuotas(s.Topology.EffectiveQuotas(), held, false, sizeGB-disk.SizeGB); err != nil {
			return err
		}
		disk.SizeGB = sizeGB
		return nil
	})
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbUpdate, KindDisk, updated.Meta, zone), nil
}

// SetDiskLabels starts replacing the labels of a disk. The fingerprint must be the one of the
// labels the caller last read.
func (s *Service) SetDiskLabels(ctx context.Context, caller auth.Principal, projectID, zone, name string, labels map[string]string, fingerprint string) (operation.Ref, error) {
	if err := s.diskAccess(ctx, caller, projectID, zone, iam.PermDisksSetLabels); err != nil {
		return operation.Ref{}, err
	}
	if err := domain.ValidateLabels(labels); err != nil {
		return operation.Ref{}, err
	}
	updated, err := s.Disks.Update(ctx, projectID, zone, name, func(disk *domain.Disk) error {
		if fingerprint != domain.LabelFingerprint(disk.Labels) {
			return apierror.New(apierror.PreconditionFailed,
				"the labels of disk %q changed since they were read: read the disk again and use its labelFingerprint", name)
		}
		disk.Labels = labels
		return nil
	})
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbUpdate, KindDisk, updated.Meta, zone), nil
}

// DeleteDisk starts the deletion of a disk nothing uses.
func (s *Service) DeleteDisk(ctx context.Context, caller auth.Principal, projectID, zone, name string) (operation.Ref, error) {
	if err := s.diskAccess(ctx, caller, projectID, zone, iam.PermDisksDelete); err != nil {
		return operation.Ref{}, err
	}
	disk, err := s.Disks.Get(ctx, projectID, zone, name)
	if err != nil {
		return operation.Ref{}, err
	}
	if len(disk.Users) > 0 {
		return operation.Ref{}, domain.InUse("disk %q is in use by instance %q", name, disk.Users[0])
	}
	// An instance names its disks before the platform has recorded it among their users.
	instances, err := s.instancesUsing(ctx, projectID)
	if err != nil {
		return operation.Ref{}, err
	}
	if user, used := domain.DiskUser(instances, zone, name); used {
		return operation.Ref{}, domain.InUse("disk %q is in use by instance %q", name, user.Name)
	}
	if err := s.Disks.Delete(ctx, projectID, zone, name); err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbDelete, KindDisk, disk.Meta, zone), nil
}
