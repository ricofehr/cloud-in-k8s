package compute

import (
	"crypto/sha256"
	"encoding/base64"
	"regexp"
	"slices"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// Statuses of a disk and of an image.
const (
	StatusCreating = "CREATING"
	StatusReady    = "READY"
	StatusFailed   = "FAILED"
	StatusPending  = "PENDING"
)

const (
	// DefaultDiskType is the type of a disk that states none.
	DefaultDiskType = "pd-standard"
	// DefaultDiskSizeGB is the size of a blank disk that states none.
	DefaultDiskSizeGB = 10
	maxLabels         = 64
)

// ImageName designates an image by its image project and its name.
type ImageName struct {
	Project string
	Name    string
}

// Disk is a persistent zonal disk.
type Disk struct {
	Meta
	Zone   string
	SizeGB int64
	Type   string
	// SourceImage is the image the disk was created from, and SourceImageID its identifier at
	// that time; both are zero for a blank disk.
	SourceImage   ImageName
	SourceImageID uint64
	Labels        map[string]string
	// Volume names what backs the disk in the cluster, once it has been provisioned.
	Volume string
	// Users are the instances the disk is attached to.
	Users []string
}

// Status tells where the disk is in its life.
func (d Disk) Status() string {
	switch {
	case d.Failure != "":
		return StatusFailed
	case d.Volume == "":
		return StatusCreating
	}
	return StatusReady
}

var (
	labelKeyPattern   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
	labelValuePattern = regexp.MustCompile(`^[a-z0-9_-]{0,63}$`)
)

// ValidateLabels enforces the label format of Compute resources.
func ValidateLabels(labels map[string]string) error {
	if len(labels) > maxLabels {
		return apierror.New(apierror.InvalidArgument, "a resource holds at most %d labels", maxLabels)
	}
	for key, value := range labels {
		if !labelKeyPattern.MatchString(key) || !labelValuePattern.MatchString(value) {
			return apierror.New(apierror.InvalidArgument,
				"label %q=%q is invalid: keys and values hold lowercase letters, digits, underscores and hyphens, at most 63, and a key starts with a letter", key, value)
		}
	}
	return nil
}

// LabelFingerprint identifies a set of labels, so that a writer can prove which one it read.
func LabelFingerprint(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var canonical strings.Builder
	for _, key := range keys {
		canonical.WriteString(key + "=" + labels[key] + "\n")
	}
	sum := sha256.Sum256([]byte(canonical.String()))
	return base64.URLEncoding.EncodeToString(sum[:8])
}

func (c Catalog) checkDiskSize(sizeGB int64) error {
	if sizeGB < 1 || sizeGB > c.EffectiveMaxDiskSizeGB() {
		return apierror.New(apierror.InvalidArgument,
			"a disk holds between 1 and %d GB on this installation", c.EffectiveMaxDiskSizeGB())
	}
	return nil
}

// PrepareDisk validates a disk about to be created and fills in what it leaves unstated: its
// type, and its size from the image it is created from, nil for a blank disk.
func (c Catalog) PrepareDisk(disk *Disk, image *Image) error {
	if err := ValidateName(disk.Name); err != nil {
		return err
	}
	if err := ValidateLabels(disk.Labels); err != nil {
		return err
	}
	if len(disk.Description) > maxDescriptionLength {
		return apierror.New(apierror.InvalidArgument, "a description holds at most %d characters", maxDescriptionLength)
	}
	if disk.Type == "" {
		disk.Type = DefaultDiskType
	}
	if _, offered := c.DiskType(disk.Type); !offered {
		return apierror.New(apierror.InvalidArgument, "disk type %q is not offered by this installation", disk.Type)
	}
	disk.SourceImage, disk.SourceImageID = ImageName{}, 0
	if image != nil {
		disk.SourceImage, disk.SourceImageID = ImageName{Project: image.Project, Name: image.Name}, image.ID()
	}
	if disk.SizeGB == 0 {
		disk.SizeGB = DefaultDiskSizeGB
		if image != nil {
			disk.SizeGB = image.SizeGB
		}
	}
	if image != nil && disk.SizeGB < image.SizeGB {
		return apierror.New(apierror.InvalidArgument,
			"a disk created from image %q holds at least the %d GB of the image", image.Name, image.SizeGB)
	}
	return c.checkDiskSize(disk.SizeGB)
}

// CheckResize refuses a new size a disk cannot take: one that does not grow it, one past the
// maximum, or any on a disk type that cannot grow.
func (c Catalog) CheckResize(disk Disk, sizeGB int64) error {
	if sizeGB <= disk.SizeGB {
		return apierror.New(apierror.InvalidArgument,
			"disk %q holds %d GB: a disk can only grow, to a size larger than its current one", disk.Name, disk.SizeGB)
	}
	if diskType, _ := c.DiskType(disk.Type); !diskType.Expandable {
		return apierror.New(apierror.InvalidArgument,
			"disks of type %q cannot be resized on this installation: its storage class is not declared expandable", disk.Type)
	}
	return c.checkDiskSize(sizeGB)
}

// CheckDiskQuotas refuses a change that would take a project past its disk quotas: one more
// disk when adding is set, and addedGB more in total.
func CheckDiskQuotas(quotas Quotas, held []Disk, adding bool, addedGB int64) error {
	if adding {
		if err := CheckQuota("disks", len(held), quotas.Disks); err != nil {
			return err
		}
	}
	var total int64
	for _, disk := range held {
		total += disk.SizeGB
	}
	if total+addedGB > int64(quotas.DiskSizeGB) {
		return apierror.New(apierror.ResourceExhausted,
			"quota exceeded: the disks of a project hold at most %d GB in total on this installation, and this project's hold %d GB",
			quotas.DiskSizeGB, total)
	}
	return nil
}
