package compute

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// Phases of an instance, as Compute reports them in its status.
const (
	InstanceProvisioning = "PROVISIONING"
	InstanceStaging      = "STAGING"
	InstanceRunning      = "RUNNING"
	InstanceStopping     = "STOPPING"
	InstanceTerminated   = "TERMINATED"
)

const (
	// AccessConfigNAT is the only type of access configuration Compute defines.
	AccessConfigNAT = "ONE_TO_ONE_NAT"
	// DefaultAccessConfigName names an access configuration that states no name.
	DefaultAccessConfigName = "External NAT"
	// DefaultNetwork is the network of an interface that names neither a network nor a subnetwork.
	DefaultNetwork = "default"

	// MaxDisksPerInstance bounds the disks one instance takes.
	MaxDisksPerInstance = 16
	maxTags             = 64
	maxMetadataItems    = 512
	// MaxMetadataBytes bounds the total size of the metadata keys and values of an instance.
	MaxMetadataBytes = 256 * 1024

	// Metadata keys the platform hands to the guest.
	MetadataSSHKeys       = "ssh-keys"
	MetadataStartupScript = "startup-script"
	MetadataUserData      = "user-data"
)

// AttachedDisk is a disk of the instance's zone, as the instance uses it.
type AttachedDisk struct {
	// Disk is the name of the disk.
	Disk string
	// DeviceName is the name the instance knows the disk by, unique among its disks.
	DeviceName string
	Boot       bool
	// AutoDelete deletes the disk with the instance.
	AutoDelete bool
}

// AccessConfig asks for an external address on an interface.
type AccessConfig struct {
	Name        string
	Type        string
	NetworkTier string
	// NatIP is the IP of the static address the caller chose; empty for an ephemeral address.
	NatIP string
}

// Ephemeral reports whether the access configuration takes an address only for as long as the
// instance runs.
func (a AccessConfig) Ephemeral() bool { return a.NatIP == "" }

// NetworkInterface is the one interface of an instance.
type NetworkInterface struct {
	// Network and Subnetwork are names; the subnetwork is one of the region of the instance's zone.
	Network    string
	Subnetwork string
	// RequestedIP is the internal address the caller chose; the zero address when the platform
	// chooses.
	RequestedIP   netip.Addr
	AccessConfigs []AccessConfig
}

// MetadataItem is one key of the metadata of an instance.
type MetadataItem struct {
	Key   string
	Value string
}

// Instance is a virtual machine.
type Instance struct {
	Meta
	Zone        string
	MachineType string
	// Disks lists the disks of the instance, the boot disk first.
	Disks     []AttachedDisk
	Interface NetworkInterface
	Tags      []string
	Metadata  []MetadataItem
	Labels    map[string]string
	// ServiceAccounts and Scheduling are kept as the JSON the caller sent: the platform returns
	// them and acts on neither.
	ServiceAccounts string
	Scheduling      string
	// Running is the power state asked for, and ResetCount how many resets were asked for.
	Running    bool
	ResetCount int64
	// Phase is where the platform saw the virtual machine last, and NetworkIP the internal
	// address it holds; both are empty until the platform has acted.
	Phase     string
	NetworkIP string
	// ExternalIP is the external address the instance holds, empty while it holds none.
	ExternalIP string
}

// HoldsExternalAddress reports whether the instance counts against the quota of external
// addresses in use: one with an access configuration, unless it is an ephemeral one of an
// instance asked to stop.
func (i Instance) HoldsExternalAddress() bool {
	configs := i.Interface.AccessConfigs
	return len(configs) > 0 && (i.Running || !configs[0].Ephemeral())
}

// Status tells where the instance is in its life.
func (i Instance) Status() string {
	if i.Phase == "" {
		return InstanceProvisioning
	}
	return i.Phase
}

// Uses reports whether the instance lists the named disk.
func (i Instance) Uses(disk string) bool {
	return slices.ContainsFunc(i.Disks, func(attached AttachedDisk) bool { return attached.Disk == disk })
}

func fingerprint(parts []string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return base64.URLEncoding.EncodeToString(sum[:8])
}

// TagsFingerprint identifies a list of tags, so that a writer can prove which one it read.
func TagsFingerprint(tags []string) string { return fingerprint(tags) }

// MetadataFingerprint identifies the metadata of an instance, so that a writer can prove which
// one it read.
func MetadataFingerprint(items []MetadataItem) string {
	parts := make([]string, 0, 2*len(items))
	for _, item := range items {
		parts = append(parts, item.Key, item.Value)
	}
	return fingerprint(parts)
}

// NormalizeTags validates the network tags of an instance and returns them without duplicates.
func NormalizeTags(tags []string) ([]string, error) {
	normalized := make([]string, 0, len(tags))
	for _, tag := range tags {
		if !ValidName(tag) {
			return nil, apierror.New(apierror.InvalidArgument,
				"tag %q must be 1 to 63 lowercase letters, digits or hyphens, start with a letter and not end with a hyphen", tag)
		}
		if !slices.Contains(normalized, tag) {
			normalized = append(normalized, tag)
		}
	}
	if len(normalized) > maxTags {
		return nil, apierror.New(apierror.InvalidArgument, "an instance holds at most %d tags", maxTags)
	}
	return normalized, nil
}

var metadataKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// ValidateMetadata enforces the format and the size of the metadata of an instance.
func ValidateMetadata(items []MetadataItem) error {
	if len(items) > maxMetadataItems {
		return apierror.New(apierror.InvalidArgument, "an instance holds at most %d metadata keys", maxMetadataItems)
	}
	total := 0
	seen := map[string]bool{}
	for _, item := range items {
		if !metadataKeyPattern.MatchString(item.Key) {
			return apierror.New(apierror.InvalidArgument,
				"metadata key %q is invalid: a key holds 1 to 128 letters, digits, underscores and hyphens", item.Key)
		}
		if seen[item.Key] {
			return apierror.New(apierror.InvalidArgument, "metadata key %q is stated twice", item.Key)
		}
		seen[item.Key] = true
		total += len(item.Key) + len(item.Value)
	}
	if total > MaxMetadataBytes {
		return apierror.New(apierror.InvalidArgument,
			"the metadata of an instance holds at most %d KB in total, and this one holds %d KB", MaxMetadataBytes/1024, total/1024)
	}
	return nil
}

func (i *Instance) prepareDisks() error {
	if len(i.Disks) == 0 || !i.Disks[0].Boot {
		return apierror.New(apierror.InvalidArgument, "an instance needs a boot disk, stated first among its disks")
	}
	if len(i.Disks) > MaxDisksPerInstance {
		return apierror.New(apierror.InvalidArgument, "an instance takes at most %d disks", MaxDisksPerInstance)
	}
	for index := range i.Disks {
		disk := &i.Disks[index]
		if index > 0 && disk.Boot {
			return apierror.New(apierror.InvalidArgument, "an instance has exactly one boot disk")
		}
		if !ValidName(disk.Disk) {
			return apierror.New(apierror.InvalidArgument, "%q is not a valid disk name", disk.Disk)
		}
		if disk.DeviceName == "" {
			disk.DeviceName = fmt.Sprintf("persistent-disk-%d", index)
		}
		if !ValidName(disk.DeviceName) {
			return apierror.New(apierror.InvalidArgument,
				"device name %q must be 1 to 63 lowercase letters, digits or hyphens and start with a letter", disk.DeviceName)
		}
		for _, other := range i.Disks[:index] {
			if other.Disk == disk.Disk {
				return apierror.New(apierror.InvalidArgument, "disk %q is stated twice", disk.Disk)
			}
			if other.DeviceName == disk.DeviceName {
				return apierror.New(apierror.InvalidArgument, "device name %q is used by two disks", disk.DeviceName)
			}
		}
	}
	return nil
}

func (i *Instance) prepareAccessConfigs() error {
	configs := i.Interface.AccessConfigs
	if len(configs) > 1 {
		return apierror.New(apierror.InvalidArgument, "an interface holds at most one access configuration")
	}
	for index := range configs {
		if err := prepareAccessConfig(&configs[index]); err != nil {
			return err
		}
	}
	return nil
}

func prepareAccessConfig(config *AccessConfig) error {
	if config.Type == "" {
		config.Type = AccessConfigNAT
	}
	if config.Type != AccessConfigNAT {
		return apierror.New(apierror.Unimplemented, "access configurations of type %s are not supported by this platform", config.Type)
	}
	if config.Name == "" {
		config.Name = DefaultAccessConfigName
	}
	if config.NatIP != "" {
		ip, err := netip.ParseAddr(config.NatIP)
		if err != nil || !ip.Is4() {
			return apierror.New(apierror.InvalidArgument, "natIP %q is not an IPv4 address", config.NatIP)
		}
		config.NatIP = ip.String()
	}
	tier, err := normalizeNetworkTier(config.NetworkTier)
	config.NetworkTier = tier
	return err
}

// AddAccessConfig gives the interface of the instance an access configuration, which it must
// not hold already.
func (i *Instance) AddAccessConfig(config AccessConfig) error {
	if len(i.Interface.AccessConfigs) > 0 {
		return apierror.New(apierror.InvalidArgument,
			"the interface of instance %q already holds access configuration %q: an interface holds at most one",
			i.Name, i.Interface.AccessConfigs[0].Name)
	}
	if err := prepareAccessConfig(&config); err != nil {
		return err
	}
	i.Interface.AccessConfigs = []AccessConfig{config}
	return nil
}

// DeleteAccessConfig removes the access configuration of the interface that has a name.
func (i *Instance) DeleteAccessConfig(name string) error {
	if !slices.ContainsFunc(i.Interface.AccessConfigs, func(config AccessConfig) bool { return config.Name == name }) {
		return apierror.New(apierror.InvalidArgument, "the interface of instance %q has no access configuration %q", i.Name, name)
	}
	i.Interface.AccessConfigs = nil
	return nil
}

// ExternalAddressUser finds, among the instances of a project, one that names a static address
// by its IP, which no other address holds.
func ExternalAddressUser(instances []Instance, ip string) (Instance, bool) {
	for _, instance := range instances {
		configs := instance.Interface.AccessConfigs
		if len(configs) > 0 && configs[0].NatIP == ip {
			return instance, true
		}
	}
	return Instance{}, false
}

// CheckInUseAddressQuota refuses one more external address in use when the other instances of
// a project, and the addresses that foreign holders such as its SQL instances keep, hold their
// quota of them.
func CheckInUseAddressQuota(quotas Quotas, others []Instance, foreign int) error {
	held := foreign
	for _, other := range others {
		if other.HoldsExternalAddress() {
			held++
		}
	}
	return CheckQuota("external addresses in use", held, quotas.InUseAddresses)
}

// PrepareInstance validates an instance about to be created, whose interface names its
// subnetwork already, and fills in what it leaves unstated.
func (c Catalog) PrepareInstance(instance *Instance) error {
	if err := ValidateName(instance.Name); err != nil {
		return err
	}
	if len(instance.Description) > maxDescriptionLength {
		return apierror.New(apierror.InvalidArgument, "a description holds at most %d characters", maxDescriptionLength)
	}
	if _, offered := c.MachineType(instance.MachineType); !offered {
		return apierror.New(apierror.InvalidArgument, "machine type %q is not offered by this installation", instance.MachineType)
	}
	if err := instance.prepareDisks(); err != nil {
		return err
	}
	if err := instance.prepareAccessConfigs(); err != nil {
		return err
	}
	tags, err := NormalizeTags(instance.Tags)
	if err != nil {
		return err
	}
	instance.Tags = tags
	if err := ValidateMetadata(instance.Metadata); err != nil {
		return err
	}
	return ValidateLabels(instance.Labels)
}

// CheckAddress refuses an internal address an instance cannot take on a subnetwork: one outside
// its range, one the platform keeps for itself, or one another instance asked for or holds.
func CheckAddress(subnetwork Subnetwork, address netip.Addr, others []Instance) error {
	if !subnetwork.Range.Contains(address) {
		return apierror.New(apierror.InvalidArgument,
			"address %s is outside the range %s of subnetwork %q", address, subnetwork.Range, subnetwork.Name)
	}
	if address == subnetwork.Range.Addr() || slices.Contains(ReservedAddresses(subnetwork.Range), address) {
		return apierror.New(apierror.InvalidArgument, "address %s of subnetwork %q is reserved by the platform", address, subnetwork.Name)
	}
	for _, other := range others {
		if other.Interface.Network != subnetwork.Network {
			continue
		}
		if other.Interface.RequestedIP == address || other.NetworkIP == address.String() {
			return apierror.New(apierror.InvalidArgument, "address %s is in use by instance %q", address, other.Name)
		}
	}
	return nil
}

// DiskUser finds, among the instances of a project, the one that lists a disk of a zone.
func DiskUser(instances []Instance, zone, disk string) (Instance, bool) {
	for _, instance := range instances {
		if instance.Zone == zone && instance.Uses(disk) {
			return instance, true
		}
	}
	return Instance{}, false
}

// CheckAttachable refuses to attach a disk that is not ready for it: one that failed or is
// still being created, one on its way out, or one another instance of the project uses.
func CheckAttachable(disk Disk, instances []Instance) error {
	if disk.Deleting {
		return apierror.New(apierror.FailedPrecondition, "disk %q is being deleted", disk.Name)
	}
	if status := disk.Status(); status != StatusReady {
		return apierror.New(apierror.FailedPrecondition, "disk %q is %s: a disk can be attached once it is %s", disk.Name, status, StatusReady)
	}
	if user, used := DiskUser(instances, disk.Zone, disk.Name); used {
		return attachedElsewhere(disk.Name, user.Name)
	}
	return nil
}

func attachedElsewhere(disk, instance string) error {
	err := apierror.New(apierror.InvalidArgument, "disk %q is already attached to instance %q", disk, instance)
	err.Reason = ReasonInUse
	return err
}

// Attach adds a disk to the instance.
func (i *Instance) Attach(attached AttachedDisk) error {
	attached.Boot = false
	if attached.DeviceName == "" {
		attached.DeviceName = attached.Disk
	}
	i.Disks = append(i.Disks, attached)
	return i.prepareDisks()
}

// Detach removes from the instance the disk it knows by a device name.
func (i *Instance) Detach(deviceName string) error {
	index := slices.IndexFunc(i.Disks, func(attached AttachedDisk) bool { return attached.DeviceName == deviceName })
	switch {
	case index < 0:
		return apierror.New(apierror.InvalidArgument, "instance %q has no disk with device name %q", i.Name, deviceName)
	case i.Disks[index].Boot:
		return apierror.New(apierror.InvalidArgument, "the boot disk of an instance cannot be detached")
	}
	i.Disks = slices.Delete(slices.Clone(i.Disks), index, index+1)
	return nil
}

// CheckInstanceQuotas refuses one more instance of a machine type when it would take a project
// past its quota of instances or of vCPUs. Stopped instances count.
func (c Catalog) CheckInstanceQuotas(quotas Quotas, held []Instance, machineType MachineType) error {
	if err := CheckQuota("instances", len(held), quotas.Instances); err != nil {
		return err
	}
	cpus := 0
	for _, instance := range held {
		// A machine type the installation no longer offers still counts for what it was.
		if heldType, offered := c.MachineType(instance.MachineType); offered {
			cpus += heldType.CPUs
		}
	}
	if cpus+machineType.CPUs > quotas.CPUs {
		return apierror.New(apierror.ResourceExhausted,
			"quota exceeded: the instances of a project hold at most %d vCPUs in total on this installation, and this project's hold %d",
			quotas.CPUs, cpus)
	}
	return nil
}
