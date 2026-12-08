package compute

import (
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const testChecksum = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

func testCatalog() Catalog {
	return Catalog{
		Enabled:      true,
		MachineTypes: []MachineType{{Name: "e2-small", CPUs: 2, MemoryMB: 2048, SharedCPU: true}},
		DiskTypes: []DiskType{
			{Name: "pd-standard"},
			{Name: "pd-ssd", StorageClass: "fast", Expandable: true},
		},
		Images: []Image{
			{Project: "debian-cloud", Name: "debian-12-v1", Family: "debian-12", Architecture: ArchitectureX86, SizeGB: 3, URL: "https://images.example.test/v1.qcow2", Checksum: testChecksum},
			{Project: "debian-cloud", Name: "debian-12-v2", Family: "debian-12", Architecture: ArchitectureX86, SizeGB: 3, URL: "https://images.example.test/v2.qcow2", Checksum: testChecksum},
			{Project: "ubuntu-os-cloud", Name: "ubuntu-2404-v1", Family: "ubuntu-2404-lts-amd64", Architecture: ArchitectureX86, SizeGB: 4, URL: "https://images.example.test/u.img", Checksum: testChecksum},
		},
	}
}

func TestCatalogLookups(t *testing.T) {
	catalog := testCatalog()
	if err := catalog.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := catalog.ImageProjects(); len(got) != 2 || got[0] != "debian-cloud" || got[1] != "ubuntu-os-cloud" {
		t.Errorf("image projects: %v", got)
	}
	if !catalog.IsImageProject("debian-cloud") || catalog.IsImageProject("demo-project") {
		t.Error("image project detection is wrong")
	}
	if members := catalog.Family("debian-cloud", "debian-12"); len(members) != 2 || members[0].Name != "debian-12-v2" || members[1].Name != "debian-12-v1" {
		t.Errorf("family members %+v, want both builds, the one listed last first", members)
	}
	if members := catalog.Family("ubuntu-os-cloud", "debian-12"); len(members) != 0 {
		t.Error("a family resolved in another project")
	}
	if images := catalog.ImagesOf("debian-cloud"); len(images) != 2 || images[0].Name != "debian-12-v1" {
		t.Errorf("images of debian-cloud: %+v", images)
	}
	if _, found := catalog.Image("debian-cloud", "ubuntu-2404-v1"); found {
		t.Error("an image was found in another project")
	}
	if _, found := catalog.MachineType("e2-small"); !found {
		t.Error("machine type not found")
	}
	if _, found := catalog.DiskType("pd-balanced"); found {
		t.Error("an unmapped disk type was found")
	}
	if catalog.EffectiveMaxDiskSizeGB() != DefaultMaxDiskSizeGB {
		t.Error("the default maximum disk size is not applied")
	}
}

func TestImageIDIsStableAndFollowsContent(t *testing.T) {
	image := testCatalog().Images[0]
	if image.ID() == 0 || image.ID() != testCatalog().Images[0].ID() {
		t.Error("the id of an image is not stable")
	}
	changed := image
	changed.Checksum = strings.Replace(testChecksum, "0", "1", 1)
	if changed.ID() == image.ID() {
		t.Error("another content keeps the same id")
	}
}

func TestCatalogValidate(t *testing.T) {
	cases := map[string]struct {
		mutate func(*Catalog)
		want   string
	}{
		"no disk type":           {func(c *Catalog) { c.DiskTypes = nil }, "diskTypes"},
		"no machine type":        {func(c *Catalog) { c.MachineTypes = nil }, "machineTypes"},
		"machine type twice":     {func(c *Catalog) { c.MachineTypes = append(c.MachineTypes, c.MachineTypes[0]) }, "listed twice"},
		"machine type too small": {func(c *Catalog) { c.MachineTypes[0].CPUs = 0 }, "at least 1 vCPU"},
		"disk type twice":        {func(c *Catalog) { c.DiskTypes = append(c.DiskTypes, c.DiskTypes[0]) }, "listed twice"},
		"invalid disk type name": {func(c *Catalog) { c.DiskTypes[0].Name = "PD" }, "invalid"},
		"image twice":            {func(c *Catalog) { c.Images = append(c.Images, c.Images[0]) }, "listed twice"},
		"image without checksum": {func(c *Catalog) { c.Images[0].Checksum = "" }, "checksum"},
		"weak checksum":          {func(c *Catalog) { c.Images[0].Checksum = "md5:abcd" }, "checksum"},
		"plain http":             {func(c *Catalog) { c.Images[0].URL = "http://images.example.test/v1.qcow2" }, "https://"},
		"image without size":     {func(c *Catalog) { c.Images[0].SizeGB = 0 }, "diskSizeGb"},
		"image past the maximum": {func(c *Catalog) { c.MaxDiskSizeGB = 2 }, "diskSizeGb"},
		"unknown architecture":   {func(c *Catalog) { c.Images[0].Architecture = "MIPS" }, "architecture"},
		"invalid family":         {func(c *Catalog) { c.Images[0].Family = "Debian" }, "family"},
		"negative maximum":       {func(c *Catalog) { c.MaxDiskSizeGB = -1 }, "maxDiskSizeGb"},
		"absurd maximum":         {func(c *Catalog) { c.MaxDiskSizeGB = 1 << 40 }, "maxDiskSizeGb"},
	}
	for name, tc := range cases {
		catalog := testCatalog()
		tc.mutate(&catalog)
		if err := catalog.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error naming %q", name, err, tc.want)
		}
	}
	disabled := Catalog{}
	if err := disabled.Validate(); err != nil {
		t.Errorf("an empty catalogue without backend is refused: %v", err)
	}
}

func TestParseImageReference(t *testing.T) {
	catalog := testCatalog()
	for raw, want := range map[string]string{
		"projects/debian-cloud/global/images/debian-12-v1":                                                           "debian-12-v1",
		"projects/debian-cloud/global/images/family/debian-12":                                                       "debian-12-v2",
		"https://www.googleapis.com/compute/v1/projects/debian-cloud/global/images/family/debian-12":                 "debian-12-v2",
		"https://cloud.example.test/compute/v1/projects/ubuntu-os-cloud/global/images/ubuntu-2404-v1":                "ubuntu-2404-v1",
		"projects/debian-cloud/zones/-/imageFamilyViews/debian-12":                                                   "debian-12-v2",
		"https://cloud.example.test/compute/v1/projects/debian-cloud/zones/us-central1-a/imageFamilyViews/debian-12": "debian-12-v2",
	} {
		if images, err := catalog.ParseImageReference(raw); err != nil || images[0].Name != want {
			t.Errorf("%s: got %+v, %v; want %q first", raw, images, err, want)
		}
	}
	for raw, want := range map[string]apierror.Status{
		"projects/debian-cloud/global/images/debian-11":            apierror.NotFound,
		"projects/debian-cloud/global/images/family/debian-11":     apierror.NotFound,
		"projects/demo-project/global/images/custom":               apierror.InvalidArgument,
		"global/images/debian-12-v1":                               apierror.InvalidArgument,
		"debian-12-v1":                                             apierror.InvalidArgument,
		"projects/debian-cloud/global/networks/net-a":              apierror.InvalidArgument,
		"projects/debian-cloud/global/images/family/a/b":           apierror.InvalidArgument,
		"projects/debian-cloud/zones/z/disks/d":                    apierror.InvalidArgument,
		"projects/debian-cloud/zones/-/imageFamilyViews/debian-11": apierror.NotFound,
		"projects/demo-project/zones/-/imageFamilyViews/debian-12": apierror.InvalidArgument,
		"zones/-/imageFamilyViews/debian-12":                       apierror.InvalidArgument,
	} {
		if _, err := catalog.ParseImageReference(raw); !apierror.Is(err, want) {
			t.Errorf("%s: got %v, want %s", raw, err, want)
		}
	}
}

func TestParseImageReferenceListsAFamilyNewestFirst(t *testing.T) {
	images, err := testCatalog().ParseImageReference("projects/debian-cloud/global/images/family/debian-12")
	if err != nil || len(images) != 2 || images[0].Name != "debian-12-v2" || images[1].Name != "debian-12-v1" {
		t.Errorf("a family: got %+v, %v", images, err)
	}
	images, err = testCatalog().ParseImageReference("projects/debian-cloud/global/images/debian-12-v1")
	if err != nil || len(images) != 1 {
		t.Errorf("a named image: got %+v, %v", images, err)
	}
}

func TestPrepareDisk(t *testing.T) {
	catalog := testCatalog()
	image := catalog.Images[0]

	blank := Disk{Meta: Meta{Name: "data-1"}}
	if err := catalog.PrepareDisk(&blank, nil); err != nil || blank.Type != DefaultDiskType || blank.SizeGB != DefaultDiskSizeGB {
		t.Errorf("blank disk: %+v, %v", blank, err)
	}
	fromImage := Disk{Meta: Meta{Name: "boot-1"}}
	if err := catalog.PrepareDisk(&fromImage, &image); err != nil || fromImage.SizeGB != image.SizeGB ||
		fromImage.SourceImage != (ImageName{Project: "debian-cloud", Name: "debian-12-v1"}) || fromImage.SourceImageID != image.ID() {
		t.Errorf("disk from an image: %+v, %v", fromImage, err)
	}
	larger := Disk{Meta: Meta{Name: "boot-2"}, SizeGB: 20, Type: "pd-ssd"}
	if err := catalog.PrepareDisk(&larger, &image); err != nil || larger.SizeGB != 20 {
		t.Errorf("larger disk from an image: %+v, %v", larger, err)
	}
	for name, disk := range map[string]Disk{
		"invalid name":           {Meta: Meta{Name: "Data_1"}},
		"unmapped type":          {Meta: Meta{Name: "d"}, Type: "pd-balanced"},
		"past the maximum":       {Meta: Meta{Name: "d"}, SizeGB: 2000},
		"negative size":          {Meta: Meta{Name: "d"}, SizeGB: -1},
		"invalid label":          {Meta: Meta{Name: "d"}, Labels: map[string]string{"Env": "dev"}},
		"overlong description":   {Meta: Meta{Name: "d", Description: strings.Repeat("x", 2049)}},
		"smaller than its image": {Meta: Meta{Name: "d"}, SizeGB: 1},
	} {
		source := &image
		if err := catalog.PrepareDisk(&disk, source); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%s: got %v, want INVALID_ARGUMENT", name, err)
		}
	}
}

func TestCheckResize(t *testing.T) {
	catalog := testCatalog()
	expandable := Disk{Meta: Meta{Name: "d"}, SizeGB: 10, Type: "pd-ssd"}
	if err := catalog.CheckResize(expandable, 20); err != nil {
		t.Errorf("growing an expandable disk: %v", err)
	}
	for name, attempt := range map[string]struct {
		disk Disk
		size int64
		want string
	}{
		"shrink":           {expandable, 5, "only grow"},
		"same size":        {expandable, 10, "only grow"},
		"past maximum":     {expandable, 2000, "between 1 and"},
		"type cannot grow": {Disk{Meta: Meta{Name: "d"}, SizeGB: 10, Type: "pd-standard"}, 20, "pd-standard"},
	} {
		err := catalog.CheckResize(attempt.disk, attempt.size)
		if !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), attempt.want) {
			t.Errorf("%s: got %v, want INVALID_ARGUMENT naming %q", name, err, attempt.want)
		}
	}
}

func TestCheckDiskQuotas(t *testing.T) {
	quotas := Quotas{Disks: 2, DiskSizeGB: 500}
	held := []Disk{{SizeGB: 400}, {SizeGB: 90}}
	if err := CheckDiskQuotas(quotas, held[:1], true, 100); err != nil {
		t.Errorf("a disk that fits is refused: %v", err)
	}
	if err := CheckDiskQuotas(quotas, held, true, 1); !apierror.Is(err, apierror.ResourceExhausted) {
		t.Errorf("one disk past the quota: got %v", err)
	}
	if err := CheckDiskQuotas(quotas, held, false, 20); !apierror.Is(err, apierror.ResourceExhausted) {
		t.Errorf("a resize past the total size: got %v", err)
	}
	if err := CheckDiskQuotas(quotas, held, false, 10); err != nil {
		t.Errorf("a resize up to the total size is refused: %v", err)
	}
}

func TestLabels(t *testing.T) {
	if err := ValidateLabels(map[string]string{"env": "dev", "team_a": ""}); err != nil {
		t.Errorf("valid labels refused: %v", err)
	}
	for _, labels := range []map[string]string{{"1env": "dev"}, {"env": "Dev"}, {"": "x"}} {
		if err := ValidateLabels(labels); !apierror.Is(err, apierror.InvalidArgument) {
			t.Errorf("%v: got %v", labels, err)
		}
	}
	first := LabelFingerprint(map[string]string{"a": "1", "b": "2"})
	if first != LabelFingerprint(map[string]string{"b": "2", "a": "1"}) {
		t.Error("the fingerprint depends on the order of labels")
	}
	if first == LabelFingerprint(map[string]string{"a": "1"}) || first == LabelFingerprint(nil) {
		t.Error("different labels share a fingerprint")
	}
}

func TestDiskStatus(t *testing.T) {
	for want, disk := range map[string]Disk{
		StatusCreating: {},
		StatusReady:    {Volume: "cloud-123"},
		StatusFailed:   {Meta: Meta{Failure: "no such storage class"}},
	} {
		if got := disk.Status(); got != want {
			t.Errorf("status %q, want %q", got, want)
		}
	}
}

func TestParseTopologyCatalog(t *testing.T) {
	raw := []byte(`{
		"regions": [{"name": "us-central1", "zones": ["us-central1-a"], "autoSubnetCidr": "10.128.0.0/20"}],
		"computeBackend": {"enabled": true},
		"machineTypes": [{"name": "e2-micro", "guestCpus": 2, "memoryMb": 1024, "sharedCpu": true}],
		"diskTypes": [{"name": "pd-standard", "storageClass": "", "expandable": false}],
		"images": [{"project": "debian-cloud", "name": "debian-12-v1", "family": "debian-12", "diskSizeGb": 3,
			"url": "https://images.example.test/v1.qcow2", "checksum": "` + testChecksum + `"}],
		"maxDiskSizeGb": 50,
		"quotas": {"disks": 7, "totalDiskSizeGb": 70}
	}`)
	topology, err := ParseTopology(raw)
	if err != nil {
		t.Fatal(err)
	}
	catalog, quotas := topology.Catalog, topology.EffectiveQuotas()
	if !catalog.Enabled || catalog.EffectiveMaxDiskSizeGB() != 50 || quotas.Disks != 7 || quotas.DiskSizeGB != 70 {
		t.Errorf("catalogue or quotas misread: %+v %+v", catalog, quotas)
	}
	if image := catalog.Images[0]; image.Architecture != ArchitectureX86 || image.SizeGB != 3 {
		t.Errorf("image misread: %+v", image)
	}
	if machineType := catalog.MachineTypes[0]; machineType.CPUs != 2 || machineType.MemoryMB != 1024 || !machineType.SharedCPU {
		t.Errorf("machine type misread: %+v", machineType)
	}
	invalid := []byte(strings.Replace(string(raw), `"checksum": "`+testChecksum+`"`, `"checksum": ""`, 1))
	if _, err := ParseTopology(invalid); err == nil || !strings.Contains(err.Error(), "debian-12-v1") {
		t.Errorf("an image without checksum: got %v, want an error naming the image", err)
	}
	if defaults := (Topology{}).EffectiveQuotas(); defaults.Disks != 100 || defaults.DiskSizeGB != 500 {
		t.Errorf("default disk quotas: %+v", defaults)
	}
}
