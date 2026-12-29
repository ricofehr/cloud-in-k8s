package compute

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
)

// KindInstance is the target kind written into the operations of instances.
const KindInstance = "ComputeInstance"

// rollbackTimeout bounds the withdrawal of what was made for a creation that failed.
const rollbackTimeout = 10 * time.Second

// SerialPort is the one serial port of an instance the platform keeps the output of.
const SerialPort = 1

// SerialConsole reads what the guest of an instance wrote to its first serial port since it
// last booted.
type SerialConsole interface {
	// Output returns a bounded part of that output starting at the byte offset start, and the
	// offset to read on from. An instance that is not running has no output.
	Output(ctx context.Context, instance domain.Instance, start int64) (contents string, next int64, err error)
}

// NewBootDisk describes the boot disk to create with an instance, and the image it is made from.
type NewBootDisk struct {
	// Disk holds what the caller stated; its name defaults to the name of the instance.
	Disk        domain.Disk
	SourceImage string
}

// SerialOutput is a part of the serial port output of an instance.
type SerialOutput struct {
	Contents string
	Start    int64
	Next     int64
}

// instanceBackend answers UNIMPLEMENTED on an installation that cannot run instances, naming
// the backend it lacks.
func (s *Service) instanceBackend() error {
	missing := ""
	switch {
	case !s.Topology.Catalog.Enabled:
		missing = "compute"
	case !s.Topology.NetworkBackend:
		missing = "network"
	default:
		return nil
	}
	return apierror.New(apierror.Unimplemented,
		"this installation has no %s backend, which instances need: instances are not supported by this platform", missing)
}

// instanceAccess checks what every call on the instances of a zone needs.
func (s *Service) instanceAccess(ctx context.Context, caller auth.Principal, projectID, zone string, permissions ...string) error {
	if err := s.instanceBackend(); err != nil {
		return err
	}
	if err := s.require(ctx, caller, projectID, permissions...); err != nil {
		return err
	}
	return s.zone(zone)
}

// resolveInterface finds the subnetwork an interface names, directly or through its network,
// in the region of the instance, and writes both names into the interface.
func (s *Service) resolveInterface(ctx context.Context, projectID, region string, nic *domain.NetworkInterface) (domain.Subnetwork, error) {
	var subnetwork domain.Subnetwork
	if nic.Subnetwork != "" {
		reference, err := domain.ParseReference(nic.Subnetwork, domain.Subnetworks, projectID, region)
		if err != nil {
			return domain.Subnetwork{}, err
		}
		if reference.Region != region {
			return domain.Subnetwork{}, apierror.New(apierror.InvalidArgument,
				"subnetwork %q is in region %q: an instance uses a subnetwork of the region of its zone, %q", reference.Name, reference.Region, region)
		}
		if subnetwork, err = s.Subnetworks.Get(ctx, projectID, region, reference.Name); err != nil {
			return domain.Subnetwork{}, err
		}
		if nic.Network != "" {
			network, err := domain.ParseReference(nic.Network, domain.Networks, projectID, "")
			if err != nil {
				return domain.Subnetwork{}, err
			}
			if network.Name != subnetwork.Network {
				return domain.Subnetwork{}, apierror.New(apierror.InvalidArgument,
					"subnetwork %q belongs to network %q, not to %q", subnetwork.Name, subnetwork.Network, network.Name)
			}
		}
	} else {
		reference := nic.Network
		if reference == "" {
			reference = domain.DefaultNetwork
		}
		network, err := s.network(ctx, projectID, reference)
		if err != nil {
			return domain.Subnetwork{}, err
		}
		if !network.AutoCreateSubnetworks {
			return domain.Subnetwork{}, apierror.New(apierror.InvalidArgument,
				"network %q is in custom mode: name the subnetwork of region %q the instance uses", network.Name, region)
		}
		members, err := s.subnetworksOf(ctx, network)
		if err != nil {
			return domain.Subnetwork{}, err
		}
		found := false
		for _, member := range members {
			if member.Region == region && member.Automatic {
				subnetwork, found = member, true
			}
		}
		if !found {
			return domain.Subnetwork{}, apierror.New(apierror.InvalidArgument,
				"network %q has no subnetwork in region %q yet", network.Name, region)
		}
	}
	if subnetwork.Deleting {
		return domain.Subnetwork{}, apierror.New(apierror.FailedPrecondition, "subnetwork %q is being deleted", subnetwork.Name)
	}
	nic.Network, nic.Subnetwork = subnetwork.Network, subnetwork.Name
	return subnetwork, nil
}

// diskOfZone resolves a reference to a disk an instance of a zone is to use.
func diskOfZone(projectID, zone, reference string) (string, error) {
	parsed, err := domain.ParseReference(reference, domain.Disks, projectID, zone)
	if err != nil {
		return "", err
	}
	if parsed.Region != zone {
		return "", apierror.New(apierror.InvalidArgument,
			"disk %q is in zone %q: an instance uses disks of its own zone, %q", parsed.Name, parsed.Region, zone)
	}
	return parsed.Name, nil
}

// attachable reads a disk an instance is about to use and checks that it can.
func (s *Service) attachable(ctx context.Context, projectID, zone, name string, instances []domain.Instance) error {
	disk, err := s.Disks.Get(ctx, projectID, zone, name)
	if err != nil {
		return err
	}
	return domain.CheckAttachable(disk, instances)
}

// InsertInstance starts the creation of an instance. Its interface and its disks name what
// they use by references in any accepted form; boot, when set, describes a boot disk to create
// with it, which then takes the place of the first of its disks.
func (s *Service) InsertInstance(ctx context.Context, caller auth.Principal, instance domain.Instance, boot *NewBootDisk) (operation.Ref, error) {
	permissions := []string{iam.PermInstancesCreate, iam.PermSubnetworksUse}
	existing := instance.Disks
	if boot != nil {
		permissions = append(permissions, iam.PermDisksCreate)
		if len(existing) > 0 {
			existing = existing[1:]
		}
	}
	if len(existing) > 0 {
		permissions = append(permissions, iam.PermDisksUse)
	}
	permissions = append(permissions, externalPermissions(instance.Interface.AccessConfigs)...)
	if err := s.instanceAccess(ctx, caller, instance.ProjectID, instance.Zone, permissions...); err != nil {
		return operation.Ref{}, err
	}
	zone, _ := s.Topology.Zone(instance.Zone)
	subnetwork, err := s.resolveInterface(ctx, instance.ProjectID, zone.Region, &instance.Interface)
	if err != nil {
		return operation.Ref{}, err
	}
	for index := range existing {
		if existing[index].Disk, err = diskOfZone(instance.ProjectID, instance.Zone, existing[index].Disk); err != nil {
			return operation.Ref{}, err
		}
	}
	if boot != nil && len(instance.Disks) > 0 {
		if boot.Disk.Name == "" {
			boot.Disk.Name = instance.Name
		}
		instance.Disks[0].Disk = boot.Disk.Name
	}
	if err := s.Topology.Catalog.PrepareInstance(&instance); err != nil {
		return operation.Ref{}, err
	}
	held, err := s.Instances.List(ctx, instance.ProjectID)
	if err != nil {
		return operation.Ref{}, err
	}
	// Refused here, before a boot disk is made for an instance that cannot be.
	if slices.ContainsFunc(held, func(other domain.Instance) bool { return other.Zone == instance.Zone && other.Name == instance.Name }) {
		return operation.Ref{}, apierror.New(apierror.AlreadyExists, "instance %q already exists", instance.Name)
	}
	if requested := instance.Interface.RequestedIP; requested.IsValid() {
		if err := domain.CheckAddress(subnetwork, requested, held); err != nil {
			return operation.Ref{}, err
		}
	}
	machineType, _ := s.Topology.Catalog.MachineType(instance.MachineType)
	if err := s.Topology.Catalog.CheckInstanceQuotas(s.Topology.EffectiveQuotas(), held, machineType); err != nil {
		return operation.Ref{}, err
	}
	instance.Running = true
	if err := s.checkExternalAccess(ctx, instance, held); err != nil {
		return operation.Ref{}, err
	}
	for _, attached := range existing {
		if err := s.attachable(ctx, instance.ProjectID, instance.Zone, attached.Disk, held); err != nil {
			return operation.Ref{}, err
		}
	}
	if instance.ID, err = s.NewID(); err != nil {
		return operation.Ref{}, err
	}
	instance.ResetCount, instance.Phase, instance.NetworkIP, instance.ExternalIP = 0, "", "", ""
	if boot == nil {
		return s.createInstance(ctx, instance)
	}
	boot.Disk.ProjectID, boot.Disk.Zone = instance.ProjectID, instance.Zone
	disk, err := s.createDisk(ctx, boot.Disk, boot.SourceImage)
	if err != nil {
		return operation.Ref{}, err
	}
	ref, err := s.createInstance(ctx, instance)
	if err != nil {
		return operation.Ref{}, errors.Join(err, s.withdrawBootDisk(ctx, instance, disk))
	}
	return ref, nil
}

// withdrawBootDisk deletes the boot disk made for an instance that could not be created. It
// does not depend on the caller still being there, and leaves the disk alone when the instance
// turns out to exist: a creation can fail on the way back from the datastore.
func (s *Service) withdrawBootDisk(ctx context.Context, instance domain.Instance, disk domain.Disk) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()
	stored, err := s.Instances.Get(ctx, instance.ProjectID, instance.Zone, instance.Name)
	if err == nil && stored.ID == instance.ID {
		return nil
	}
	if err := s.Disks.Delete(ctx, disk.ProjectID, disk.Zone, disk.Name); err != nil {
		return fmt.Errorf("boot disk %q of the instance that could not be created is left behind: %w", disk.Name, err)
	}
	return nil
}

func (s *Service) createInstance(ctx context.Context, instance domain.Instance) (operation.Ref, error) {
	created, err := s.Instances.Create(ctx, instance)
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbCreate, KindInstance, created.Meta, created.Zone), nil
}

// GetInstance returns an instance.
func (s *Service) GetInstance(ctx context.Context, caller auth.Principal, projectID, zone, name string) (domain.Instance, error) {
	if err := s.instanceAccess(ctx, caller, projectID, zone, iam.PermInstancesGet); err != nil {
		return domain.Instance{}, err
	}
	return s.Instances.Get(ctx, projectID, zone, name)
}

// ListInstances returns the instances of a project in one zone, ordered by name.
func (s *Service) ListInstances(ctx context.Context, caller auth.Principal, projectID, zone string) ([]domain.Instance, error) {
	if err := s.zone(zone); err != nil {
		return nil, err
	}
	byZone, err := s.AggregatedInstances(ctx, caller, projectID)
	return byZone[zone], err
}

// AggregatedInstances returns the instances of a project per zone, every zone of the
// installation being present.
func (s *Service) AggregatedInstances(ctx context.Context, caller auth.Principal, projectID string) (map[string][]domain.Instance, error) {
	if err := s.instanceBackend(); err != nil {
		return nil, err
	}
	if err := s.require(ctx, caller, projectID, iam.PermInstancesList); err != nil {
		return nil, err
	}
	all, err := s.Instances.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	sortByName(all, func(i domain.Instance) string { return i.Name })
	byZone := map[string][]domain.Instance{}
	for _, zone := range s.Topology.Zones() {
		byZone[zone.Name] = []domain.Instance{}
	}
	for _, instance := range all {
		byZone[instance.Zone] = append(byZone[instance.Zone], instance)
	}
	return byZone, nil
}

// changeInstance applies a change to a stored instance and returns the operation tracking it.
func (s *Service) changeInstance(ctx context.Context, projectID, zone, name string, change func(*domain.Instance) error) (operation.Ref, error) {
	updated, err := s.Instances.Update(ctx, projectID, zone, name, change)
	if err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbUpdate, KindInstance, updated.Meta, zone), nil
}

// setPower starts turning an instance on or off. An instance already asked to be in that
// state is left as it is, and the operation returned ends with what was last asked of it.
func (s *Service) setPower(ctx context.Context, caller auth.Principal, projectID, zone, name, permission string, running bool) (operation.Ref, error) {
	if err := s.instanceAccess(ctx, caller, projectID, zone, permission); err != nil {
		return operation.Ref{}, err
	}
	instance, err := s.Instances.Get(ctx, projectID, zone, name)
	if err != nil {
		return operation.Ref{}, err
	}
	if instance.Running == running {
		return operationRef(operation.VerbUpdate, KindInstance, instance.Meta, zone), nil
	}
	var held []domain.Instance
	if running {
		if held, err = s.Instances.List(ctx, projectID); err != nil {
			return operation.Ref{}, err
		}
	}
	return s.changeInstance(ctx, projectID, zone, name, func(stored *domain.Instance) error {
		stored.Running = running
		if running {
			return s.checkExternalAccess(ctx, *stored, held)
		}
		return nil
	})
}

// externalPermissions returns what asking for the external addresses of access
// configurations needs beyond the call itself.
func externalPermissions(configs []domain.AccessConfig) []string {
	if len(configs) == 0 {
		return nil
	}
	if configs[0].NatIP != "" {
		return []string{iam.PermSubnetworksUseExternalIP, iam.PermAddressesUse}
	}
	return []string{iam.PermSubnetworksUseExternalIP}
}

// checkExternalAccess checks that an instance may hold the external address its access
// configuration asks for, among the instances of its project: the static address it names
// must be free for it, and the project must stay within its quota of addresses in use.
func (s *Service) checkExternalAccess(ctx context.Context, instance domain.Instance, held []domain.Instance) error {
	if !instance.HoldsExternalAddress() {
		return nil
	}
	others := slices.DeleteFunc(slices.Clone(held), func(other domain.Instance) bool {
		return other.Zone == instance.Zone && other.Name == instance.Name
	})
	if ip := instance.Interface.AccessConfigs[0].NatIP; ip != "" {
		zone, _ := s.Topology.Zone(instance.Zone)
		if err := s.staticAddress(ctx, instance.ProjectID, zone.Region, ip, others, domain.ObjectKey(instance.Zone, instance.Name)); err != nil {
			return err
		}
	}
	return domain.CheckInUseAddressQuota(s.Topology.EffectiveQuotas(), others, 0)
}

// AddAccessConfig starts giving the interface of an instance, running or not, an access
// configuration and the external address it asks for.
func (s *Service) AddAccessConfig(ctx context.Context, caller auth.Principal, projectID, zone, name string, config domain.AccessConfig) (operation.Ref, error) {
	permissions := append([]string{iam.PermInstancesAddAccessConfig}, externalPermissions([]domain.AccessConfig{config})...)
	if err := s.instanceAccess(ctx, caller, projectID, zone, permissions...); err != nil {
		return operation.Ref{}, err
	}
	held, err := s.Instances.List(ctx, projectID)
	if err != nil {
		return operation.Ref{}, err
	}
	return s.changeInstance(ctx, projectID, zone, name, func(instance *domain.Instance) error {
		if err := instance.AddAccessConfig(config); err != nil {
			return err
		}
		return s.checkExternalAccess(ctx, *instance, held)
	})
}

// DeleteAccessConfig starts removing the access configuration of an interface, which lets go
// of its external address.
func (s *Service) DeleteAccessConfig(ctx context.Context, caller auth.Principal, projectID, zone, name, configName string) (operation.Ref, error) {
	if err := s.instanceAccess(ctx, caller, projectID, zone, iam.PermInstancesDeleteAccessConfig); err != nil {
		return operation.Ref{}, err
	}
	return s.changeInstance(ctx, projectID, zone, name, func(instance *domain.Instance) error {
		return instance.DeleteAccessConfig(configName)
	})
}

// StartInstance starts a stopped instance.
func (s *Service) StartInstance(ctx context.Context, caller auth.Principal, projectID, zone, name string) (operation.Ref, error) {
	return s.setPower(ctx, caller, projectID, zone, name, iam.PermInstancesStart, true)
}

// StopInstance stops a running instance, which keeps its disks, its address and its settings.
func (s *Service) StopInstance(ctx context.Context, caller auth.Principal, projectID, zone, name string) (operation.Ref, error) {
	return s.setPower(ctx, caller, projectID, zone, name, iam.PermInstancesStop, false)
}

// ResetInstance powers a running instance off and on again.
func (s *Service) ResetInstance(ctx context.Context, caller auth.Principal, projectID, zone, name string) (operation.Ref, error) {
	if err := s.instanceAccess(ctx, caller, projectID, zone, iam.PermInstancesReset); err != nil {
		return operation.Ref{}, err
	}
	return s.changeInstance(ctx, projectID, zone, name, func(instance *domain.Instance) error {
		if !instance.Running || instance.Status() == domain.InstanceTerminated {
			return apierror.New(apierror.FailedPrecondition, "instance %q is not running: only a running instance can be reset", name)
		}
		instance.ResetCount++
		return nil
	})
}

func staleFingerprint(what, name, field string) error {
	return apierror.New(apierror.PreconditionFailed,
		"the %s of instance %q changed since they were read: read the instance again and use its %s", what, name, field)
}

// SetInstanceMetadata replaces the metadata of an instance, which its guest reads at its next
// boot. The fingerprint must be the one of the metadata the caller last read.
func (s *Service) SetInstanceMetadata(ctx context.Context, caller auth.Principal, projectID, zone, name string, items []domain.MetadataItem, fingerprint string) (operation.Ref, error) {
	if err := s.instanceAccess(ctx, caller, projectID, zone, iam.PermInstancesSetMetadata); err != nil {
		return operation.Ref{}, err
	}
	if err := domain.ValidateMetadata(items); err != nil {
		return operation.Ref{}, err
	}
	return s.changeInstance(ctx, projectID, zone, name, func(instance *domain.Instance) error {
		if fingerprint != domain.MetadataFingerprint(instance.Metadata) {
			return staleFingerprint("metadata", name, "metadata.fingerprint")
		}
		instance.Metadata = items
		return nil
	})
}

// SetInstanceTags replaces the network tags of an instance. The fingerprint must be the one of
// the tags the caller last read.
func (s *Service) SetInstanceTags(ctx context.Context, caller auth.Principal, projectID, zone, name string, tags []string, fingerprint string) (operation.Ref, error) {
	if err := s.instanceAccess(ctx, caller, projectID, zone, iam.PermInstancesSetTags); err != nil {
		return operation.Ref{}, err
	}
	tags, err := domain.NormalizeTags(tags)
	if err != nil {
		return operation.Ref{}, err
	}
	return s.changeInstance(ctx, projectID, zone, name, func(instance *domain.Instance) error {
		if fingerprint != domain.TagsFingerprint(instance.Tags) {
			return staleFingerprint("tags", name, "tags.fingerprint")
		}
		instance.Tags = tags
		return nil
	})
}

// SetInstanceLabels replaces the labels of an instance. The fingerprint must be the one of the
// labels the caller last read.
func (s *Service) SetInstanceLabels(ctx context.Context, caller auth.Principal, projectID, zone, name string, labels map[string]string, fingerprint string) (operation.Ref, error) {
	if err := s.instanceAccess(ctx, caller, projectID, zone, iam.PermInstancesSetLabels); err != nil {
		return operation.Ref{}, err
	}
	if err := domain.ValidateLabels(labels); err != nil {
		return operation.Ref{}, err
	}
	return s.changeInstance(ctx, projectID, zone, name, func(instance *domain.Instance) error {
		if fingerprint != domain.LabelFingerprint(instance.Labels) {
			return staleFingerprint("labels", name, "labelFingerprint")
		}
		instance.Labels = labels
		return nil
	})
}

// AttachDisk starts attaching a disk of the zone to an instance, running or not. The disk is
// named by a reference in any accepted form.
func (s *Service) AttachDisk(ctx context.Context, caller auth.Principal, projectID, zone, name string, attached domain.AttachedDisk) (operation.Ref, error) {
	if err := s.instanceAccess(ctx, caller, projectID, zone, iam.PermInstancesAttachDisk, iam.PermDisksUse); err != nil {
		return operation.Ref{}, err
	}
	var err error
	if attached.Disk, err = diskOfZone(projectID, zone, attached.Disk); err != nil {
		return operation.Ref{}, err
	}
	instances, err := s.Instances.List(ctx, projectID)
	if err != nil {
		return operation.Ref{}, err
	}
	if err := s.attachable(ctx, projectID, zone, attached.Disk, instances); err != nil {
		return operation.Ref{}, err
	}
	return s.changeInstance(ctx, projectID, zone, name, func(instance *domain.Instance) error {
		return instance.Attach(attached)
	})
}

// DetachDisk starts detaching from an instance the disk it knows by a device name.
func (s *Service) DetachDisk(ctx context.Context, caller auth.Principal, projectID, zone, name, deviceName string) (operation.Ref, error) {
	if err := s.instanceAccess(ctx, caller, projectID, zone, iam.PermInstancesDetachDisk); err != nil {
		return operation.Ref{}, err
	}
	return s.changeInstance(ctx, projectID, zone, name, func(instance *domain.Instance) error {
		return instance.Detach(deviceName)
	})
}

// DeleteInstance starts the deletion of an instance, running or not.
func (s *Service) DeleteInstance(ctx context.Context, caller auth.Principal, projectID, zone, name string) (operation.Ref, error) {
	if err := s.instanceAccess(ctx, caller, projectID, zone, iam.PermInstancesDelete); err != nil {
		return operation.Ref{}, err
	}
	instance, err := s.Instances.Get(ctx, projectID, zone, name)
	if err != nil {
		return operation.Ref{}, err
	}
	if err := s.Instances.Delete(ctx, projectID, zone, name); err != nil {
		return operation.Ref{}, err
	}
	return operationRef(operation.VerbDelete, KindInstance, instance.Meta, zone), nil
}

// GetSerialPortOutput returns what an instance wrote to its first serial port since it last
// booted, from the byte offset start.
func (s *Service) GetSerialPortOutput(ctx context.Context, caller auth.Principal, projectID, zone, name string, port int, start int64) (SerialOutput, error) {
	if err := s.instanceAccess(ctx, caller, projectID, zone, iam.PermInstancesGetSerialPortOutput); err != nil {
		return SerialOutput{}, err
	}
	if port != SerialPort {
		return SerialOutput{}, apierror.New(apierror.InvalidArgument, "port %d: only serial port %d is kept by this platform", port, SerialPort)
	}
	if start < 0 {
		return SerialOutput{}, apierror.New(apierror.InvalidArgument, "start must not be negative")
	}
	instance, err := s.Instances.Get(ctx, projectID, zone, name)
	if err != nil {
		return SerialOutput{}, err
	}
	contents, next, err := s.Serial.Output(ctx, instance, start)
	if err != nil {
		return SerialOutput{}, err
	}
	return SerialOutput{Contents: contents, Start: next - int64(len(contents)), Next: next}, nil
}

// instancesUsing returns the instances of a project when the installation can hold any, for
// the checks that keep what an instance uses from being deleted under it.
func (s *Service) instancesUsing(ctx context.Context, projectID string) ([]domain.Instance, error) {
	if !s.Topology.InstancesServed() {
		return nil, nil
	}
	return s.Instances.List(ctx, projectID)
}
