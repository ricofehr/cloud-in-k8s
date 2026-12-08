package compute_test

import (
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

const (
	zone         = "us-central1-a"
	testChecksum = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	debianFamily = "projects/debian-cloud/global/images/family/debian-12"
)

func testCatalog() domain.Catalog {
	image := func(project, name, family string) domain.Image {
		return domain.Image{
			Project: project, Name: name, Family: family, Architecture: domain.ArchitectureX86, SizeGB: 3,
			URL: "https://images.example.test/" + name, Checksum: testChecksum,
		}
	}
	return domain.Catalog{
		Enabled: true,
		MachineTypes: []domain.MachineType{
			{Name: "e2-small", CPUs: 2, MemoryMB: 2048, SharedCPU: true}, {Name: "e2-micro", CPUs: 2, MemoryMB: 1024, SharedCPU: true},
		},
		DiskTypes: []domain.DiskType{{Name: "pd-standard"}, {Name: "pd-ssd", StorageClass: "fast", Expandable: true}},
		Images: []domain.Image{
			image("debian-cloud", "debian-12-v1", "debian-12"), image("debian-cloud", "debian-12-v2", "debian-12"),
			image("ubuntu-os-cloud", "ubuntu-2404-v1", "ubuntu-2404-lts-amd64"),
		},
	}
}

func disk(name string) domain.Disk {
	return domain.Disk{Meta: domain.Meta{ProjectID: project, Name: name}, Zone: zone}
}

func TestMachineAndDiskTypes(t *testing.T) {
	f := newFixture()
	machineTypes := must(f.ListMachineTypes(ctx, viewer, project, zone))
	if len(machineTypes) != 2 || machineTypes[0].Name != "e2-micro" {
		t.Errorf("machine types are not all listed in name order: %+v", machineTypes)
	}
	if got := must(f.GetMachineType(ctx, viewer, project, zone, "e2-small")); got.CPUs != 2 || got.MemoryMB != 2048 {
		t.Errorf("e2-small: %+v", got)
	}
	if diskTypes := must(f.ListDiskTypes(ctx, storageAdmin, project, zone)); len(diskTypes) != 2 || diskTypes[0].Name != "pd-ssd" {
		t.Errorf("disk types: %+v", diskTypes)
	}
	if aggregated := must(f.ListMachineTypes(ctx, viewer, project, "")); len(aggregated) != 2 {
		t.Errorf("machine types for an aggregated list: %+v", aggregated)
	}

	_, err := f.GetMachineType(ctx, viewer, project, zone, "n2-standard-64")
	wantStatus(t, "unknown machine type", err, apierror.NotFound)
	_, err = f.GetDiskType(ctx, viewer, project, zone, "pd-balanced")
	wantStatus(t, "unmapped disk type", err, apierror.NotFound)
	_, err = f.ListMachineTypes(ctx, viewer, project, "europe-west9-z")
	wantStatus(t, "machine types of an unknown zone", err, apierror.NotFound)
	_, err = f.GetDiskType(ctx, viewer, project, "europe-west9-z", "pd-standard")
	wantStatus(t, "disk type of an unknown zone", err, apierror.NotFound)
	_, err = f.ListMachineTypes(ctx, stranger, project, zone)
	wantStatus(t, "machine types without permission", err, apierror.PermissionDenied)
	_, err = f.ListDiskTypes(ctx, netAdmin, project, zone)
	wantStatus(t, "disk types as network admin", err, apierror.PermissionDenied)
}

func TestImages(t *testing.T) {
	f := newFixture()
	f.images["debian-12-v1"] = domain.StatusPending

	images := must(f.ListImages(ctx, stranger, "debian-cloud"))
	if len(images) != 2 || images[0].Name != "debian-12-v1" || images[0].Status != domain.StatusPending || images[1].Status != domain.StatusReady {
		t.Errorf("images of debian-cloud, read without any role: %+v", images)
	}
	if got := must(f.GetImage(ctx, stranger, "ubuntu-os-cloud", "ubuntu-2404-v1")); got.Family != "ubuntu-2404-lts-amd64" {
		t.Errorf("image: %+v", got)
	}
	if newest := must(f.GetImageFromFamily(ctx, stranger, "debian-cloud", "debian-12")); newest.Name != "debian-12-v2" {
		t.Errorf("family resolves to %q", newest.Name)
	}
	f.images["debian-12-v2"] = domain.StatusPending
	if none := must(f.GetImageFromFamily(ctx, stranger, "debian-cloud", "debian-12")); none.Name != "debian-12-v2" || none.Status != domain.StatusPending {
		t.Errorf("a family with no ready member resolves to %+v, want its newest member and its state", none)
	}
	f.images["debian-12-v1"] = domain.StatusReady
	if usable := must(f.GetImageFromFamily(ctx, stranger, "debian-cloud", "debian-12")); usable.Name != "debian-12-v1" || usable.Status != domain.StatusReady {
		t.Errorf("a family whose newest member is still imported resolves to %+v, want the build before it", usable)
	}
	delete(f.images, "debian-12-v2")
	if own := must(f.ListImages(ctx, viewer, project)); len(own) != 0 {
		t.Errorf("an ordinary project holds images: %+v", own)
	}

	_, err := f.GetImage(ctx, stranger, "debian-cloud", "debian-11-v1")
	wantStatus(t, "image the catalogue does not name", err, apierror.NotFound)
	_, err = f.GetImageFromFamily(ctx, stranger, "debian-cloud", "debian-11")
	wantStatus(t, "unknown family", err, apierror.NotFound)
	_, err = f.GetImage(ctx, viewer, project, "debian-12-v1")
	wantStatus(t, "catalogue image asked in an ordinary project", err, apierror.NotFound)
	_, err = f.ListImages(ctx, stranger, project)
	wantStatus(t, "images of an ordinary project without permission", err, apierror.PermissionDenied)
	wantStatus(t, "image change", f.RefuseImageChange(), apierror.Unimplemented)
}

func TestComputeBackendMissing(t *testing.T) {
	f := newFixture()
	f.Topology.Catalog.Enabled = false
	_, listErr := f.ListMachineTypes(ctx, owner, project, zone)
	_, typeErr := f.GetDiskType(ctx, owner, project, zone, "pd-standard")
	_, imageErr := f.ListImages(ctx, owner, "debian-cloud")
	_, insertErr := f.InsertDisk(ctx, owner, disk("data-1"), "")
	_, aggregatedErr := f.AggregatedDisks(ctx, owner, project)
	_, getErr := f.GetDisk(ctx, owner, project, zone, "data-1")
	for name, err := range map[string]error{
		"machine types": listErr, "disk type": typeErr, "images": imageErr, "insert a disk": insertErr,
		"aggregated disks": aggregatedErr, "get a disk": getErr, "image change": f.RefuseImageChange(),
	} {
		wantStatus(t, name, err, apierror.Unimplemented)
		if !strings.Contains(err.Error(), "no compute backend") {
			t.Errorf("%s: the answer must name the missing backend: %v", name, err)
		}
	}
}

func TestDiskLifecycle(t *testing.T) {
	f := newFixture()
	blank := disk("data-1")
	blank.SizeGB, blank.Labels = 20, map[string]string{"env": "dev"}
	ref := must(f.InsertDisk(ctx, storageAdmin, blank, ""))

	created := must(f.GetDisk(ctx, viewer, project, zone, "data-1"))
	if created.SizeGB != 20 || created.Type != domain.DefaultDiskType || created.Status() != domain.StatusCreating || created.ID == 0 {
		t.Errorf("created disk: %+v", created)
	}
	if running := must(f.GetOperation(ctx, viewer, project, domain.ScopeZones, zone, ref.Encode())); running.State.Done {
		t.Error("the insert operation is done before the disk is provisioned")
	}
	f.disks.Reconcile(project, zone, "data-1", func(d *domain.Disk) { d.Volume = "cloud-0123456789ab" })
	done := must(f.GetOperation(ctx, viewer, project, domain.ScopeZones, zone, ref.Encode()))
	if !done.State.Done || done.Collection != domain.Disks || done.Region != zone || done.Name != "data-1" {
		t.Errorf("finished insert operation: %+v", done)
	}
	if ready := must(f.GetDisk(ctx, viewer, project, zone, "data-1")); ready.Status() != domain.StatusReady {
		t.Errorf("provisioned disk has status %s", ready.Status())
	}
	_, err := f.GetOperation(ctx, viewer, project, domain.ScopeRegions, zone, ref.Encode())
	wantStatus(t, "zonal operation asked as regional", err, apierror.NotFound)
	_, err = f.GetOperation(ctx, viewer, project, domain.ScopeZones, "us-central1-b", ref.Encode())
	wantStatus(t, "zonal operation asked in another zone", err, apierror.NotFound)
	_, err = f.GetOperation(ctx, netAdmin, project, domain.ScopeZones, zone, ref.Encode())
	wantStatus(t, "operation polled without read access to disks", err, apierror.PermissionDenied)

	must(f.InsertDisk(ctx, owner, disk("data-0"), ""))
	inZone := must(f.ListDisks(ctx, viewer, project, zone))
	if len(inZone) != 2 || inZone[0].Name != "data-0" {
		t.Errorf("disks of the zone: %+v", inZone)
	}
	byZone := must(f.AggregatedDisks(ctx, viewer, project))
	if len(byZone) != 3 || len(byZone[zone]) != 2 || byZone["europe-west1-b"] == nil || len(byZone["europe-west1-b"]) != 0 {
		t.Errorf("aggregated disks: %+v", byZone)
	}

	elsewhere := disk("only-b")
	elsewhere.ProjectID = "other-project"
	if _, err := f.Disks.Create(ctx, elsewhere); err != nil {
		t.Fatal(err)
	}
	_, err = f.GetDisk(ctx, viewer, project, zone, "only-b")
	wantStatus(t, "disk that exists only in another project", err, apierror.NotFound)
	if inZone := must(f.ListDisks(ctx, viewer, project, zone)); len(inZone) != 2 {
		t.Errorf("the disk of another project is listed: %+v", inZone)
	}

	removal := must(f.DeleteDisk(ctx, storageAdmin, project, zone, "data-1"))
	if gone := must(f.GetOperation(ctx, viewer, project, domain.ScopeZones, zone, removal.Encode())); !gone.State.Done {
		t.Error("the delete operation is not done once the disk is gone")
	}
	_, err = f.GetDisk(ctx, viewer, project, zone, "data-1")
	wantStatus(t, "deleted disk", err, apierror.NotFound)
}

func TestInsertDiskRefusals(t *testing.T) {
	f := newFixture()
	unknownZone := disk("data-1")
	unknownZone.Zone = "europe-west9-z"
	unmapped := disk("data-1")
	unmapped.Type = "pd-balanced"
	huge := disk("data-1")
	huge.SizeGB = 2000
	small := disk("data-1")
	small.SizeGB = 1
	f.images["ubuntu-2404-v1"] = domain.StatusPending

	for name, attempt := range map[string]struct {
		disk  domain.Disk
		image string
		want  apierror.Status
	}{
		"unknown zone":              {disk: unknownZone, want: apierror.NotFound},
		"unmapped disk type":        {disk: unmapped, want: apierror.InvalidArgument},
		"past the maximum":          {disk: huge, want: apierror.InvalidArgument},
		"invalid name":              {disk: disk("Data_1"), want: apierror.InvalidArgument},
		"smaller than its image":    {disk: small, image: debianFamily, want: apierror.InvalidArgument},
		"unknown image":             {disk: disk("data-1"), image: "projects/debian-cloud/global/images/debian-11", want: apierror.NotFound},
		"image of ordinary project": {disk: disk("data-1"), image: "projects/demo-project/global/images/custom", want: apierror.InvalidArgument},
		"image not ready":           {disk: disk("data-1"), image: "projects/ubuntu-os-cloud/global/images/ubuntu-2404-v1", want: apierror.FailedPrecondition},
	} {
		_, err := f.InsertDisk(ctx, owner, attempt.disk, attempt.image)
		wantStatus(t, name, err, attempt.want)
	}
	_, err := f.InsertDisk(ctx, viewer, disk("data-1"), "")
	wantStatus(t, "viewer inserts a disk", err, apierror.PermissionDenied)
	if disks := must(f.AggregatedDisks(ctx, owner, project)); len(disks[zone]) != 0 {
		t.Errorf("a refused insert created something: %+v", disks)
	}

	must(f.InsertDisk(ctx, owner, disk("data-1"), ""))
	_, err = f.InsertDisk(ctx, owner, disk("data-1"), "")
	wantStatus(t, "duplicate name", err, apierror.AlreadyExists)
}

func TestDiskFromImage(t *testing.T) {
	f := newFixture()
	must(f.InsertDisk(ctx, owner, disk("boot-1"), "https://www.googleapis.com/compute/v1/"+debianFamily))
	boot := must(f.GetDisk(ctx, owner, project, zone, "boot-1"))
	newest, _ := f.Topology.Catalog.Image("debian-cloud", "debian-12-v2")
	if boot.SourceImage != (domain.ImageName{Project: "debian-cloud", Name: "debian-12-v2"}) || boot.SourceImageID != newest.ID() || boot.SizeGB != 3 {
		t.Errorf("disk from a family: %+v", boot)
	}
}

func TestDiskFromFamilyWhoseNewestBuildIsStillImported(t *testing.T) {
	f := newFixture()
	f.images["debian-12-v2"] = domain.StatusPending
	must(f.InsertDisk(ctx, owner, disk("boot-1"), debianFamily))
	if boot := must(f.GetDisk(ctx, owner, project, zone, "boot-1")); boot.SourceImage.Name != "debian-12-v1" {
		t.Errorf("the disk was created from %q, want the newest ready build", boot.SourceImage.Name)
	}
	_, err := f.InsertDisk(ctx, owner, disk("boot-2"), "projects/debian-cloud/global/images/debian-12-v2")
	wantStatus(t, "the image still imported, named itself", err, apierror.FailedPrecondition)
	f.images["debian-12-v1"] = domain.StatusFailed
	_, err = f.InsertDisk(ctx, owner, disk("boot-3"), debianFamily)
	wantStatus(t, "a family with no ready member", err, apierror.FailedPrecondition)
}

func TestResizeDisk(t *testing.T) {
	f := newFixture()
	expandable := disk("data-1")
	expandable.Type, expandable.SizeGB = "pd-ssd", 10
	must(f.InsertDisk(ctx, owner, expandable, ""))
	f.disks.Reconcile(project, zone, "data-1", func(d *domain.Disk) { d.Volume = "cloud-0123456789ab" })

	change := must(f.ResizeDisk(ctx, storageAdmin, project, zone, "data-1", 20))
	if running := must(f.GetOperation(ctx, owner, project, domain.ScopeZones, zone, change.Encode())); running.State.Done {
		t.Error("the resize operation is done before the volume has grown")
	}
	f.disks.Reconcile(project, zone, "data-1", nil)
	if done := must(f.GetOperation(ctx, owner, project, domain.ScopeZones, zone, change.Encode())); !done.State.Done {
		t.Error("the resize operation is not done once the volume has grown")
	}
	if grown := must(f.GetDisk(ctx, owner, project, zone, "data-1")); grown.SizeGB != 20 {
		t.Errorf("resized disk holds %d GB", grown.SizeGB)
	}

	_, err := f.ResizeDisk(ctx, owner, project, zone, "data-1", 10)
	wantStatus(t, "shrink", err, apierror.InvalidArgument)
	_, err = f.ResizeDisk(ctx, viewer, project, zone, "data-1", 30)
	wantStatus(t, "viewer resizes", err, apierror.PermissionDenied)
	_, err = f.ResizeDisk(ctx, owner, project, zone, "missing", 30)
	wantStatus(t, "resize of a missing disk", err, apierror.NotFound)

	must(f.InsertDisk(ctx, owner, disk("fixed-1"), ""))
	_, err = f.ResizeDisk(ctx, owner, project, zone, "fixed-1", 20)
	wantStatus(t, "disk type that cannot grow", err, apierror.InvalidArgument)
	if err == nil || !strings.Contains(err.Error(), "pd-standard") {
		t.Errorf("the refusal must name the disk type: %v", err)
	}
	if unchanged := must(f.GetDisk(ctx, owner, project, zone, "fixed-1")); unchanged.SizeGB != domain.DefaultDiskSizeGB {
		t.Errorf("a refused resize changed the disk: %+v", unchanged)
	}
}

func TestDiskQuotas(t *testing.T) {
	f := newFixture()
	f.Topology.Quotas = domain.Quotas{Disks: 2, DiskSizeGB: 50}
	first := disk("data-1")
	first.Type, first.SizeGB = "pd-ssd", 20
	must(f.InsertDisk(ctx, owner, first, ""))

	tooLarge := disk("data-2")
	tooLarge.SizeGB = 40
	_, err := f.InsertDisk(ctx, owner, tooLarge, "")
	wantStatus(t, "insert past the total size", err, apierror.ResourceExhausted)
	_, err = f.ResizeDisk(ctx, owner, project, zone, "data-1", 60)
	wantStatus(t, "resize past the total size", err, apierror.ResourceExhausted)
	if unchanged := must(f.GetDisk(ctx, owner, project, zone, "data-1")); unchanged.SizeGB != 20 {
		t.Errorf("a refused resize changed the disk: %+v", unchanged)
	}

	must(f.InsertDisk(ctx, owner, disk("data-2"), ""))
	third := disk("data-3")
	third.SizeGB = 1
	_, err = f.InsertDisk(ctx, owner, third, "")
	wantStatus(t, "one disk past the quota", err, apierror.ResourceExhausted)

	elsewhere := disk("data-1")
	elsewhere.ProjectID = "other-project"
	if _, err := f.Disks.Create(ctx, elsewhere); err != nil {
		t.Fatalf("quotas are per project, a disk of another project must not count: %v", err)
	}
}

func TestDiskLabels(t *testing.T) {
	f := newFixture()
	must(f.InsertDisk(ctx, owner, disk("data-1"), ""))
	current := must(f.GetDisk(ctx, owner, project, zone, "data-1"))

	labels := map[string]string{"env": "dev"}
	must(f.SetDiskLabels(ctx, storageAdmin, project, zone, "data-1", labels, domain.LabelFingerprint(current.Labels)))
	labelled := must(f.GetDisk(ctx, owner, project, zone, "data-1"))
	if labelled.Labels["env"] != "dev" || domain.LabelFingerprint(labelled.Labels) == domain.LabelFingerprint(current.Labels) {
		t.Errorf("labelled disk: %+v", labelled)
	}

	_, err := f.SetDiskLabels(ctx, owner, project, zone, "data-1", map[string]string{"env": "prod"}, domain.LabelFingerprint(current.Labels))
	wantStatus(t, "stale fingerprint", err, apierror.PreconditionFailed)
	if unchanged := must(f.GetDisk(ctx, owner, project, zone, "data-1")); unchanged.Labels["env"] != "dev" {
		t.Errorf("a refused label change was applied: %+v", unchanged.Labels)
	}
	_, err = f.SetDiskLabels(ctx, owner, project, zone, "data-1", map[string]string{"Env": "x"}, domain.LabelFingerprint(labelled.Labels))
	wantStatus(t, "invalid label", err, apierror.InvalidArgument)
	_, err = f.SetDiskLabels(ctx, viewer, project, zone, "data-1", labels, domain.LabelFingerprint(labelled.Labels))
	wantStatus(t, "viewer sets labels", err, apierror.PermissionDenied)
}

func TestDeleteDiskInUse(t *testing.T) {
	f := newFixture()
	must(f.InsertDisk(ctx, owner, disk("boot-1"), ""))
	f.disks.Reconcile(project, zone, "boot-1", func(d *domain.Disk) { d.Users = []string{"instance vm-1"} })

	_, err := f.DeleteDisk(ctx, owner, project, zone, "boot-1")
	wantStatus(t, "delete a disk in use", err, apierror.FailedPrecondition)
	if apiErr := apierror.From(err); apiErr.Reason != domain.ReasonInUse || !strings.Contains(apiErr.Message, "vm-1") {
		t.Errorf("the refusal must carry the in-use reason and name the user: %+v", apiErr)
	}
	_, err = f.DeleteDisk(ctx, viewer, project, zone, "boot-1")
	wantStatus(t, "viewer deletes", err, apierror.PermissionDenied)
	_, err = f.DeleteDisk(ctx, owner, project, zone, "missing")
	wantStatus(t, "delete a missing disk", err, apierror.NotFound)
}

func TestDiskProvisioningFailure(t *testing.T) {
	f := newFixture()
	ref := must(f.InsertDisk(ctx, owner, disk("data-1"), ""))
	f.disks.Reconcile(project, zone, "data-1", func(d *domain.Disk) {
		d.Ready, d.Failure = false, `storage class "missing" not found`
	})
	failed := must(f.GetOperation(ctx, owner, project, domain.ScopeZones, zone, ref.Encode()))
	if !failed.State.Done || failed.State.Err == nil || !strings.Contains(failed.State.Err.Message, "missing") {
		t.Errorf("operation of a disk that could not be provisioned: %+v", failed.State)
	}
	if status := must(f.GetDisk(ctx, owner, project, zone, "data-1")).Status(); status != domain.StatusFailed {
		t.Errorf("failed disk has status %s", status)
	}
	must(f.DeleteDisk(ctx, owner, project, zone, "data-1"))
}
