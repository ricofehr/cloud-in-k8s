package compute

import (
	"errors"
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// MachineType is a size of instance the installation offers.
type MachineType struct {
	Name        string
	Description string
	CPUs        int
	MemoryMB    int
	SharedCPU   bool
}

// DiskType is a kind of disk the installation offers and the storage class that backs it.
type DiskType struct {
	Name        string
	Description string
	// StorageClass names the class of the cluster; empty means the cluster's default one.
	StorageClass string
	// Expandable reports that the storage class can grow a volume.
	Expandable bool
}

// Image is a public operating system image of the installation.
type Image struct {
	// Project is the image project that holds the image, such as "debian-cloud".
	Project      string
	Name         string
	Family       string
	Description  string
	Architecture string
	SizeGB       int64
	// URL is where the content is downloaded from and Checksum what it must match, written
	// "<algorithm>:<hex>".
	URL      string
	Checksum string
}

// ID is the numeric identifier of the image: stable across restarts, and different for
// another content under the same name.
func (i Image) ID() uint64 { return StableID(i.Project, i.Name, i.Checksum) }

// StableID derives a positive identifier from what identifies something that stores none.
func StableID(parts ...string) uint64 {
	hash := fnv.New64a()
	// Writing to a hash never fails.
	_, _ = hash.Write([]byte(strings.Join(parts, "/")))
	return hash.Sum64() >> 1
}

// Architectures an image can declare.
const (
	ArchitectureX86 = "X86_64"
	ArchitectureARM = "ARM64"
)

const (
	// DefaultMaxDiskSizeGB is the largest disk of an installation that sets no maximum.
	DefaultMaxDiskSizeGB = 100
	// MaxDiskSizeLimitGB is the largest maximum an installation can set: 64 TB, as at Google.
	MaxDiskSizeLimitGB = 65536
	// maxDescriptionLength bounds the description of a resource.
	maxDescriptionLength = 2048
)

// Catalog is what an installation offers to build instances from: machine types, disk types
// and public images, and whether the cluster can back disks at all.
type Catalog struct {
	// Enabled reports whether the cluster has a compute backend.
	Enabled      bool
	MachineTypes []MachineType
	DiskTypes    []DiskType
	Images       []Image
	// MaxDiskSizeGB is the largest disk as configured; read it through EffectiveMaxDiskSizeGB.
	MaxDiskSizeGB int64
}

// EffectiveMaxDiskSizeGB returns the largest size a disk may have, default applied.
func (c Catalog) EffectiveMaxDiskSizeGB() int64 {
	if c.MaxDiskSizeGB == 0 {
		return DefaultMaxDiskSizeGB
	}
	return c.MaxDiskSizeGB
}

// MachineType finds a machine type by name.
func (c Catalog) MachineType(name string) (MachineType, bool) {
	index := slices.IndexFunc(c.MachineTypes, func(m MachineType) bool { return m.Name == name })
	if index < 0 {
		return MachineType{}, false
	}
	return c.MachineTypes[index], true
}

// DiskType finds a disk type by name.
func (c Catalog) DiskType(name string) (DiskType, bool) {
	index := slices.IndexFunc(c.DiskTypes, func(d DiskType) bool { return d.Name == name })
	if index < 0 {
		return DiskType{}, false
	}
	return c.DiskTypes[index], true
}

// IsImageProject reports whether a project id is one of the catalogue's image projects.
func (c Catalog) IsImageProject(projectID string) bool {
	return slices.ContainsFunc(c.Images, func(i Image) bool { return i.Project == projectID })
}

// ImageProjects returns the ids of the image projects, ordered by name.
func (c Catalog) ImageProjects() []string {
	var projects []string
	for _, image := range c.Images {
		if !slices.Contains(projects, image.Project) {
			projects = append(projects, image.Project)
		}
	}
	slices.Sort(projects)
	return projects
}

// ImagesOf returns the images of an image project, ordered by name.
func (c Catalog) ImagesOf(projectID string) []Image {
	images := []Image{}
	for _, image := range c.Images {
		if image.Project == projectID {
			images = append(images, image)
		}
	}
	slices.SortFunc(images, func(a, b Image) int { return strings.Compare(a.Name, b.Name) })
	return images
}

// Image finds an image of an image project by name.
func (c Catalog) Image(projectID, name string) (Image, bool) {
	index := slices.IndexFunc(c.Images, func(i Image) bool { return i.Project == projectID && i.Name == name })
	if index < 0 {
		return Image{}, false
	}
	return c.Images[index], true
}

// Family returns the members of an image family of an image project, newest first: the
// catalogue lists the builds of a family in the order they were added.
func (c Catalog) Family(projectID, family string) []Image {
	var members []Image
	for _, image := range slices.Backward(c.Images) {
		if image.Project == projectID && image.Family == family {
			members = append(members, image)
		}
	}
	return members
}

var checksumPattern = regexp.MustCompile(`^(sha256:[0-9a-f]{64}|sha512:[0-9a-f]{128})$`)

// Validate checks that the catalogue is usable.
func (c Catalog) Validate() error {
	if c.MaxDiskSizeGB < 0 || c.MaxDiskSizeGB > MaxDiskSizeLimitGB {
		return fmt.Errorf("maxDiskSizeGb must be between 1 and %d", MaxDiskSizeLimitGB)
	}
	if c.Enabled && len(c.DiskTypes) == 0 {
		return errors.New("with the compute backend enabled, diskTypes must map at least one disk type to a storage class")
	}
	if c.Enabled && len(c.MachineTypes) == 0 {
		return errors.New("with the compute backend enabled, machineTypes must name at least one machine type")
	}
	for i, machineType := range c.MachineTypes {
		if !ValidName(machineType.Name) {
			return fmt.Errorf("machine type name %q is invalid", machineType.Name)
		}
		if slices.ContainsFunc(c.MachineTypes[:i], func(other MachineType) bool { return other.Name == machineType.Name }) {
			return fmt.Errorf("machine type %q is listed twice", machineType.Name)
		}
		if machineType.CPUs < 1 || machineType.MemoryMB < 256 {
			return fmt.Errorf("machine type %q needs at least 1 vCPU and 256 MB of memory", machineType.Name)
		}
	}
	for i, diskType := range c.DiskTypes {
		if !ValidName(diskType.Name) {
			return fmt.Errorf("disk type name %q is invalid", diskType.Name)
		}
		if slices.ContainsFunc(c.DiskTypes[:i], func(other DiskType) bool { return other.Name == diskType.Name }) {
			return fmt.Errorf("disk type %q is listed twice", diskType.Name)
		}
	}
	for i, image := range c.Images {
		if err := c.validateImage(image); err != nil {
			return fmt.Errorf("image %q of %q: %w", image.Name, image.Project, err)
		}
		if slices.ContainsFunc(c.Images[:i], func(other Image) bool { return other.Project == image.Project && other.Name == image.Name }) {
			return fmt.Errorf("image %q of %q is listed twice", image.Name, image.Project)
		}
	}
	return nil
}

func (c Catalog) validateImage(image Image) error {
	switch {
	case !ValidName(image.Project) || !ValidName(image.Name):
		return errors.New("the project and the name must be valid resource names")
	case image.Family != "" && !ValidName(image.Family):
		return fmt.Errorf("family %q is not a valid name", image.Family)
	case !strings.HasPrefix(image.URL, "https://"):
		return errors.New("the url must start with https://")
	case !checksumPattern.MatchString(image.Checksum):
		return errors.New("the checksum must be written sha256:<64 hex digits> or sha512:<128 hex digits>")
	case image.SizeGB < 1 || image.SizeGB > c.EffectiveMaxDiskSizeGB():
		return fmt.Errorf("diskSizeGb must be between 1 and the maximum disk size, %d", c.EffectiveMaxDiskSizeGB())
	case image.Architecture != ArchitectureX86 && image.Architecture != ArchitectureARM:
		return fmt.Errorf("architecture must be %s or %s", ArchitectureX86, ArchitectureARM)
	}
	return nil
}

// imageFamilyViews is the collection through which Compute resolves an image family in a zone;
// gcloud names a family that way when it creates a disk.
const imageFamilyViews = "imageFamilyViews"

// ParseImageReference reads the reference to the image a disk is created from: an image or an
// image family of an image project, written as a full URL or a path starting at "projects/".
// A family is named global/images/family/<family> or zones/<zone>/imageFamilyViews/<family>,
// which mean the same here: every zone offers the same images. It is the one reference that
// may leave the project of the resource that carries it. It returns the images the reference
// can stand for, the preferred one first: one image, or the members of a family, newest first.
func (c Catalog) ParseImageReference(raw string) ([]Image, error) {
	invalid := apierror.New(apierror.InvalidArgument,
		"%q is not a valid reference to an image: name an image or a family of an image project, as projects/<project>/global/images/<image>", raw)
	project, segments, valid := referencePath(raw)
	if !valid || project == "" {
		return nil, invalid
	}
	name, family := "", ""
	switch {
	case len(segments) == 3 && segments[0] == ScopeGlobal && segments[1] == string(Images):
		name = segments[2]
	case len(segments) == 4 && segments[0] == ScopeGlobal && segments[1] == string(Images) && segments[2] == "family":
		family = segments[3]
	case len(segments) == 4 && segments[0] == ScopeZones && segments[2] == imageFamilyViews:
		family = segments[3]
	default:
		return nil, invalid
	}
	if !c.IsImageProject(project) {
		return nil, apierror.New(apierror.InvalidArgument,
			"%q does not name an image project: disks are created from the public images of %s",
			raw, strings.Join(c.ImageProjects(), ", "))
	}
	candidates := c.Family(project, family)
	if image, found := c.Image(project, name); found {
		candidates = []Image{image}
	}
	if len(candidates) == 0 {
		return nil, apierror.New(apierror.NotFound, "image %q not found", raw)
	}
	return candidates, nil
}
