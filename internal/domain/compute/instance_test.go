package compute

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

var instanceCatalog = Catalog{
	Enabled: true,
	MachineTypes: []MachineType{
		{Name: "e2-micro", CPUs: 2, MemoryMB: 1024, SharedCPU: true},
		{Name: "e2-standard-8", CPUs: 8, MemoryMB: 32768},
	},
}

func validInstance() Instance {
	return Instance{
		Meta: Meta{ProjectID: "demo-project", Name: "vm-1"}, Zone: "r1-a", MachineType: "e2-micro",
		Disks:     []AttachedDisk{{Disk: "vm-1", Boot: true, AutoDelete: true}},
		Interface: NetworkInterface{Network: "net-a", Subnetwork: "sub-a"},
	}
}

func TestPrepareInstance(t *testing.T) {
	instance := validInstance()
	instance.Disks = append(instance.Disks, AttachedDisk{Disk: "data-1"}, AttachedDisk{Disk: "data-2", DeviceName: "scratch"})
	instance.Tags = []string{"web", "db", "web"}
	instance.Interface.AccessConfigs = []AccessConfig{{}}
	if err := instanceCatalog.PrepareInstance(&instance); err != nil {
		t.Fatal(err)
	}
	if instance.Disks[0].DeviceName != "persistent-disk-0" || instance.Disks[1].DeviceName != "persistent-disk-1" || instance.Disks[2].DeviceName != "scratch" {
		t.Errorf("device names: %+v", instance.Disks)
	}
	if len(instance.Tags) != 2 || instance.Tags[0] != "web" || instance.Tags[1] != "db" {
		t.Errorf("tags: %v", instance.Tags)
	}
	if config := instance.Interface.AccessConfigs[0]; config.Type != AccessConfigNAT || config.Name != DefaultAccessConfigName {
		t.Errorf("access configuration: %+v", config)
	}
	if instance.Status() != InstanceProvisioning || instance.Disks[0].Disk != "vm-1" || !instance.Uses("data-2") || instance.Uses("other") {
		t.Errorf("status %s, disks %+v", instance.Status(), instance.Disks)
	}
}

func TestPrepareInstanceRefuses(t *testing.T) {
	manyDisks := []AttachedDisk{{Disk: "boot", Boot: true}}
	for range MaxDisksPerInstance {
		manyDisks = append(manyDisks, AttachedDisk{Disk: "data" + strings.Repeat("x", len(manyDisks))})
	}
	manyTags := make([]string, 0, maxTags+1)
	for range maxTags + 1 {
		manyTags = append(manyTags, "t"+strings.Repeat("a", len(manyTags)%60)+string(rune('a'+len(manyTags)/60)))
	}
	cases := []struct {
		name   string
		mutate func(*Instance)
		status apierror.Status
		says   string
	}{
		{"invalid name", func(i *Instance) { i.Name = "VM_1" }, apierror.InvalidArgument, "name"},
		{"long description", func(i *Instance) { i.Description = strings.Repeat("d", maxDescriptionLength+1) }, apierror.InvalidArgument, "description"},
		{"unknown machine type", func(i *Instance) { i.MachineType = "n1-standard-1" }, apierror.InvalidArgument, "machine type"},
		{"no disk", func(i *Instance) { i.Disks = nil }, apierror.InvalidArgument, "boot disk"},
		{"no boot disk", func(i *Instance) { i.Disks[0].Boot = false }, apierror.InvalidArgument, "boot disk"},
		{"two boot disks", func(i *Instance) { i.Disks = append(i.Disks, AttachedDisk{Disk: "other", Boot: true}) }, apierror.InvalidArgument, "exactly one boot disk"},
		{"too many disks", func(i *Instance) { i.Disks = manyDisks }, apierror.InvalidArgument, "at most 16 disks"},
		{"disk twice", func(i *Instance) { i.Disks = append(i.Disks, AttachedDisk{Disk: "vm-1"}) }, apierror.InvalidArgument, "stated twice"},
		{"device name twice", func(i *Instance) {
			i.Disks[0].DeviceName = "dev"
			i.Disks = append(i.Disks, AttachedDisk{Disk: "data", DeviceName: "dev"})
		}, apierror.InvalidArgument, "two disks"},
		{"invalid device name", func(i *Instance) { i.Disks[0].DeviceName = "Dev_0" }, apierror.InvalidArgument, "device name"},
		{"invalid disk name", func(i *Instance) { i.Disks[0].Disk = "Bad" }, apierror.InvalidArgument, "disk name"},
		{"two access configurations", func(i *Instance) { i.Interface.AccessConfigs = []AccessConfig{{}, {}} }, apierror.InvalidArgument, "at most one"},
		{"other access type", func(i *Instance) { i.Interface.AccessConfigs = []AccessConfig{{Type: "DIRECT_IPV6"}} }, apierror.Unimplemented, "DIRECT_IPV6"},
		{"invalid tag", func(i *Instance) { i.Tags = []string{"Web"} }, apierror.InvalidArgument, "tag"},
		{"too many tags", func(i *Instance) { i.Tags = manyTags }, apierror.InvalidArgument, "at most 64 tags"},
		{"invalid metadata key", func(i *Instance) { i.Metadata = []MetadataItem{{Key: "a key"}} }, apierror.InvalidArgument, "metadata key"},
		{"metadata key twice", func(i *Instance) { i.Metadata = []MetadataItem{{Key: "k"}, {Key: "k"}} }, apierror.InvalidArgument, "twice"},
		{"metadata too large", func(i *Instance) {
			i.Metadata = []MetadataItem{{Key: "startup-script", Value: strings.Repeat("x", MaxMetadataBytes)}}
		}, apierror.InvalidArgument, "256 KB"},
		{"invalid label", func(i *Instance) { i.Labels = map[string]string{"Env": "dev"} }, apierror.InvalidArgument, "label"},
	}
	for _, tc := range cases {
		instance := validInstance()
		tc.mutate(&instance)
		err := instanceCatalog.PrepareInstance(&instance)
		if !apierror.Is(err, tc.status) || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: got %v, want %s saying %q", tc.name, err, tc.status, tc.says)
		}
	}
	items := make([]MetadataItem, 0, maxMetadataItems+1)
	for range maxMetadataItems + 1 {
		items = append(items, MetadataItem{Key: "k" + strings.Repeat("x", len(items)%100) + string(rune('a'+len(items)/100))})
	}
	if err := ValidateMetadata(items); !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), "512") {
		t.Errorf("too many metadata keys: got %v", err)
	}
}

func TestFingerprints(t *testing.T) {
	if TagsFingerprint([]string{"a", "b"}) == TagsFingerprint([]string{"ab"}) || TagsFingerprint(nil) != TagsFingerprint([]string{}) {
		t.Error("tag fingerprints do not tell lists apart")
	}
	one, other := []MetadataItem{{Key: "a", Value: "b"}}, []MetadataItem{{Key: "a", Value: "c"}}
	same := []MetadataItem{{Key: "a", Value: "b"}}
	if MetadataFingerprint(one) == MetadataFingerprint(other) || MetadataFingerprint(one) != MetadataFingerprint(same) {
		t.Error("metadata fingerprints do not tell values apart")
	}
}

func TestCheckAddress(t *testing.T) {
	subnetwork := Subnetwork{Meta: Meta{Name: "sub-a"}, Network: "net-a", Range: netip.MustParsePrefix("10.10.0.0/24")}
	others := []Instance{
		{Meta: Meta{Name: "asked"}, Interface: NetworkInterface{Network: "net-a", RequestedIP: netip.MustParseAddr("10.10.0.50")}},
		{Meta: Meta{Name: "holds"}, Interface: NetworkInterface{Network: "net-a"}, NetworkIP: "10.10.0.60"},
		{Meta: Meta{Name: "elsewhere"}, Interface: NetworkInterface{Network: "net-b"}, NetworkIP: "10.10.0.70"},
	}
	for _, free := range []string{"10.10.0.2", "10.10.0.70", "10.10.0.253"} {
		if err := CheckAddress(subnetwork, netip.MustParseAddr(free), others); err != nil {
			t.Errorf("%s refused: %v", free, err)
		}
	}
	for address, says := range map[string]string{
		"10.10.1.5": "outside the range", "10.10.0.0": "reserved", "10.10.0.1": "reserved", "10.10.0.254": "reserved",
		"10.10.0.255": "reserved", "10.10.0.50": `instance "asked"`, "10.10.0.60": `instance "holds"`,
	} {
		err := CheckAddress(subnetwork, netip.MustParseAddr(address), others)
		if !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: got %v, want INVALID_ARGUMENT saying %q", address, err, says)
		}
	}
}

func TestCheckAttachable(t *testing.T) {
	ready := Disk{Meta: Meta{Name: "data-1"}, Zone: "r1-a", Volume: "claim"}
	user := validInstance()
	user.Disks = append(user.Disks, AttachedDisk{Disk: "data-1"})
	otherZone := user
	otherZone.Zone = "r1-b"
	if err := CheckAttachable(ready, []Instance{validInstance(), otherZone}); err != nil {
		t.Errorf("a free disk was refused: %v", err)
	}
	var inUse *apierror.Error
	err := CheckAttachable(ready, []Instance{user})
	if !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), `instance "vm-1"`) {
		t.Errorf("disk in use: got %v", err)
	} else if inUse = apierror.From(err); inUse.Reason != ReasonInUse {
		t.Errorf("reason of a disk in use: %q", inUse.Reason)
	}
	creating, failed, deleting := ready, ready, ready
	creating.Volume, failed.Failure, deleting.Deleting = "", "no storage", true
	for name, disk := range map[string]Disk{"CREATING": creating, "FAILED": failed, "being deleted": deleting} {
		if err := CheckAttachable(disk, nil); !apierror.Is(err, apierror.FailedPrecondition) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s disk: got %v", name, err)
		}
	}
}

func TestAttachDetach(t *testing.T) {
	instance := validInstance()
	if err := instanceCatalog.PrepareInstance(&instance); err != nil {
		t.Fatal(err)
	}
	if err := instance.Attach(AttachedDisk{Disk: "data-1", Boot: true}); err != nil {
		t.Fatal(err)
	}
	if attached := instance.Disks[1]; attached.DeviceName != "data-1" || attached.Boot {
		t.Errorf("attached disk: %+v", attached)
	}
	again := instance
	if err := again.Attach(AttachedDisk{Disk: "data-1", DeviceName: "other"}); !apierror.Is(err, apierror.InvalidArgument) {
		t.Errorf("attaching a disk twice: got %v", err)
	}
	if err := instance.Detach("persistent-disk-0"); !apierror.Is(err, apierror.InvalidArgument) || !strings.Contains(err.Error(), "boot disk") {
		t.Errorf("detaching the boot disk: got %v", err)
	}
	if err := instance.Detach("nope"); !apierror.Is(err, apierror.InvalidArgument) {
		t.Errorf("detaching an unknown device: got %v", err)
	}
	if err := instance.Detach("data-1"); err != nil || len(instance.Disks) != 1 {
		t.Errorf("detach: %v, disks %+v", err, instance.Disks)
	}
}

func TestCheckInstanceQuotas(t *testing.T) {
	quotas := Quotas{Instances: 3, CPUs: 12}
	micro, large := instanceCatalog.MachineTypes[0], instanceCatalog.MachineTypes[1]
	held := []Instance{{MachineType: "e2-micro"}, {MachineType: "e2-standard-8"}}
	if err := instanceCatalog.CheckInstanceQuotas(quotas, held, micro); err != nil {
		t.Errorf("within the quotas: %v", err)
	}
	if err := instanceCatalog.CheckInstanceQuotas(quotas, held, large); !apierror.Is(err, apierror.ResourceExhausted) || !strings.Contains(err.Error(), "12 vCPUs") {
		t.Errorf("past the vCPU quota: got %v", err)
	}
	held = append(held, Instance{MachineType: "gone"})
	if err := instanceCatalog.CheckInstanceQuotas(quotas, held, micro); !apierror.Is(err, apierror.ResourceExhausted) || !strings.Contains(err.Error(), "3 instances") {
		t.Errorf("past the instance quota: got %v", err)
	}
}
