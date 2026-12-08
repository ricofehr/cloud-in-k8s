package compute_test

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/application/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
)

// instance returns an instance on subnetwork sub-a whose boot disk is to be created.
func instance(name string) domain.Instance {
	return domain.Instance{
		Meta: meta(name), Zone: zone, MachineType: "e2-micro",
		Disks:     []domain.AttachedDisk{{Boot: true, AutoDelete: true}},
		Interface: domain.NetworkInterface{Subnetwork: "sub-a"},
	}
}

func fromFamily() *compute.NewBootDisk { return &compute.NewBootDisk{SourceImage: debianFamily} }

// instanceFixture returns a fixture holding network net-a with subnetwork sub-a, 10.10.0.0/24.
func instanceFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture()
	f.network(t, "net-a", false)
	f.subnetwork(t, "sub-a", "net-a", "10.10.0.0/24")
	return f
}

// run plays the part of the controllers for an instance: its disks are provisioned and the
// instance reaches the power state it was asked for.
func (f *fixture) run(name string) {
	stored := must(f.instances.Get(ctx, project, zone, name))
	for _, attached := range stored.Disks {
		f.disks.Reconcile(project, zone, attached.Disk, func(d *domain.Disk) { d.Volume, d.Users = "cloud-"+attached.Disk, []string{name} })
	}
	f.instances.Reconcile(project, zone, name, func(i *domain.Instance) {
		i.Phase = domain.InstanceTerminated
		if i.Running {
			i.Phase = domain.InstanceRunning
		}
		if i.NetworkIP == "" {
			i.NetworkIP = "10.10.0.2"
			if i.Interface.RequestedIP.IsValid() {
				i.NetworkIP = i.Interface.RequestedIP.String()
			}
		}
	})
}

func (f *fixture) readyDisk(name string) {
	must(f.InsertDisk(ctx, owner, disk(name), ""))
	f.disks.Reconcile(project, zone, name, func(d *domain.Disk) { d.Volume = "cloud-" + name })
}

func (f *fixture) zonalOperation(ref operation.Ref) compute.Operation {
	return must(f.GetOperation(ctx, owner, project, domain.ScopeZones, zone, ref.Encode()))
}

func wantReason(t *testing.T, name string, err error, status apierror.Status, says string) {
	t.Helper()
	if !apierror.Is(err, status) || !strings.Contains(err.Error(), says) {
		t.Errorf("%s: got %v, want %s saying %q", name, err, status, says)
	}
}

// denying refuses one permission to every caller, and asks the fixture's authorizer for the others.
type denying struct {
	inner      compute.Authorizer
	permission string
}

func (d denying) Require(ctx context.Context, caller auth.Principal, projectID, permission string) error {
	if permission == d.permission {
		return apierror.New(apierror.PermissionDenied, "permission %s denied", permission)
	}
	return d.inner.Require(ctx, caller, projectID, permission)
}

func TestInstanceFromImageFamily(t *testing.T) {
	f := instanceFixture(t)
	wanted := instance("vm-1")
	wanted.Interface.AccessConfigs = []domain.AccessConfig{{}}
	wanted.ServiceAccounts, wanted.Scheduling = `[{"email":"default"}]`, `{"automaticRestart":true}`
	ref := must(f.InsertInstance(ctx, instanceAdmin, wanted, fromFamily()))
	if ref.Verb != operation.VerbCreate || ref.Kind != compute.KindInstance || ref.Name != zone+".vm-1" {
		t.Fatalf("unexpected reference %+v", ref)
	}
	created := must(f.GetInstance(ctx, viewer, project, zone, "vm-1"))
	if created.Status() != domain.InstanceProvisioning || !created.Running || created.ID == 0 ||
		created.Interface.Network != "net-a" || created.Interface.Subnetwork != "sub-a" ||
		len(created.Disks) != 1 || created.Disks[0] != (domain.AttachedDisk{Disk: "vm-1", DeviceName: "persistent-disk-0", Boot: true, AutoDelete: true}) ||
		created.Interface.AccessConfigs[0].Type != domain.AccessConfigNAT || created.ServiceAccounts != wanted.ServiceAccounts || created.Scheduling != wanted.Scheduling {
		t.Errorf("created instance: %+v", created)
	}
	boot := must(f.GetDisk(ctx, viewer, project, zone, "vm-1"))
	if boot.SourceImage.Name != "debian-12-v2" || boot.SizeGB != 3 || boot.Status() != domain.StatusCreating {
		t.Errorf("boot disk: %+v", boot)
	}
	if pending := f.zonalOperation(ref); pending.State.Done || pending.Collection != domain.Instances || pending.Name != "vm-1" {
		t.Errorf("pending operation: %+v", pending)
	}
	_, err := f.DeleteDisk(ctx, owner, project, zone, "vm-1")
	wantReason(t, "delete the boot disk before the platform recorded its user", err, apierror.FailedPrecondition, `instance "vm-1"`)

	f.run("vm-1")
	if done := f.zonalOperation(ref); !done.State.Done || done.State.Err != nil {
		t.Errorf("finished operation: %+v", done)
	}
	running := must(f.GetInstance(ctx, viewer, project, zone, "vm-1"))
	if running.Status() != domain.InstanceRunning || running.NetworkIP != "10.10.0.2" {
		t.Errorf("running instance: %+v", running)
	}
	if listed := must(f.ListInstances(ctx, viewer, project, zone)); len(listed) != 1 {
		t.Errorf("list: %+v", listed)
	}
	byZone := must(f.AggregatedInstances(ctx, viewer, project))
	if len(byZone) != 3 || len(byZone[zone]) != 1 || byZone["europe-west1-b"] == nil || len(byZone["europe-west1-b"]) != 0 {
		t.Errorf("aggregated list: %+v", byZone)
	}
	_, err = f.GetInstance(ctx, owner, "other-project", zone, "vm-1")
	wantStatus(t, "instance read through another project", err, apierror.NotFound)
	_, err = f.ListInstances(ctx, viewer, project, "mars-1-a")
	wantStatus(t, "instances of an unknown zone", err, apierror.NotFound)

	_, err = f.InsertFirewall(ctx, instanceAdmin, allowWeb("allow-web", "net-a"))
	wantStatus(t, "an instance administrator creates a firewall rule", err, apierror.PermissionDenied)
}

func TestInstanceThatCannotStart(t *testing.T) {
	f := instanceFixture(t)
	ref := must(f.InsertInstance(ctx, owner, instance("vm-1"), fromFamily()))
	f.instances.Reconcile(project, zone, "vm-1", func(i *domain.Instance) { i.Ready, i.Failure = false, "no node can run the virtual machine" })
	failed := f.zonalOperation(ref)
	if !failed.State.Done || failed.State.Err == nil || !strings.Contains(failed.State.Err.Message, "no node") {
		t.Errorf("operation of an instance that cannot start: %+v", failed.State)
	}
	must(f.DeleteInstance(ctx, owner, project, zone, "vm-1"))
}

func TestInsertInstanceRefusals(t *testing.T) {
	f := instanceFixture(t)
	f.network(t, "auto-net", true)
	f.readyDisk("data-1")
	must(f.InsertInstance(ctx, owner, instance("taken"), fromFamily()))
	f.run("taken")

	cases := []struct {
		name   string
		mutate func(*domain.Instance, *compute.NewBootDisk)
		status apierror.Status
		says   string
	}{
		{"unknown machine type", func(i *domain.Instance, _ *compute.NewBootDisk) { i.MachineType = "n1-standard-1" }, apierror.InvalidArgument, "machine type"},
		{"no disk", func(i *domain.Instance, _ *compute.NewBootDisk) { i.Disks = nil }, apierror.InvalidArgument, "boot disk"},
		{"unknown image", func(_ *domain.Instance, b *compute.NewBootDisk) {
			b.SourceImage = "projects/debian-cloud/global/images/nope"
		}, apierror.NotFound, "image"},
		{"unknown zone", func(i *domain.Instance, _ *compute.NewBootDisk) { i.Zone = "mars-1-a" }, apierror.NotFound, "zone"},
		{"unknown subnetwork", func(i *domain.Instance, _ *compute.NewBootDisk) { i.Interface.Subnetwork = "sub-none" }, apierror.NotFound, "subnetwork"},
		{"subnetwork of another region", func(i *domain.Instance, _ *compute.NewBootDisk) { i.Zone = "europe-west1-b" }, apierror.InvalidArgument, "sub-none"},
		{"subnetwork of another project", func(i *domain.Instance, _ *compute.NewBootDisk) {
			i.Interface.Subnetwork = "projects/other-project/regions/us-central1/subnetworks/sub-a"
		}, apierror.InvalidArgument, "another project"},
		{"subnetwork of another network", func(i *domain.Instance, _ *compute.NewBootDisk) { i.Interface.Network = "auto-net" }, apierror.InvalidArgument, "belongs to network"},
		{"custom mode network alone", func(i *domain.Instance, _ *compute.NewBootDisk) {
			i.Interface = domain.NetworkInterface{Network: "net-a"}
		}, apierror.InvalidArgument, "custom mode"},
		{"network without a subnetwork in the region", func(i *domain.Instance, _ *compute.NewBootDisk) {
			i.Interface = domain.NetworkInterface{Network: "global/networks/auto-net"}
		}, apierror.InvalidArgument, "no subnetwork in region"},
		{"no network and no default one", func(i *domain.Instance, _ *compute.NewBootDisk) { i.Interface = domain.NetworkInterface{} }, apierror.NotFound, "default"},
		{"address outside the range", func(i *domain.Instance, _ *compute.NewBootDisk) {
			i.Interface.RequestedIP = netip.MustParseAddr("10.11.0.5")
		}, apierror.InvalidArgument, "outside the range"},
		{"reserved address", func(i *domain.Instance, _ *compute.NewBootDisk) {
			i.Interface.RequestedIP = netip.MustParseAddr("10.10.0.1")
		}, apierror.InvalidArgument, "reserved"},
		{"address held by another instance", func(i *domain.Instance, _ *compute.NewBootDisk) {
			i.Interface.RequestedIP = netip.MustParseAddr("10.10.0.2")
		}, apierror.InvalidArgument, `instance "taken"`},
		{"disk of another zone", func(i *domain.Instance, _ *compute.NewBootDisk) {
			i.Disks = append(i.Disks, domain.AttachedDisk{Disk: "zones/us-central1-b/disks/data-1"})
		}, apierror.InvalidArgument, "its own zone"},
		{"missing data disk", func(i *domain.Instance, _ *compute.NewBootDisk) {
			i.Disks = append(i.Disks, domain.AttachedDisk{Disk: "data-none"})
		}, apierror.NotFound, "data-none"},
		{"data disk in use", func(i *domain.Instance, _ *compute.NewBootDisk) {
			i.Disks = append(i.Disks, domain.AttachedDisk{Disk: "taken"})
		}, apierror.InvalidArgument, "already attached"},
		{"boot disk name taken", func(_ *domain.Instance, b *compute.NewBootDisk) { b.Disk.Name = "data-1" }, apierror.AlreadyExists, "data-1"},
	}
	for _, tc := range cases {
		wanted, boot := instance("vm-new"), fromFamily()
		if tc.name == "subnetwork of another region" {
			wanted.Interface.Subnetwork = "regions/us-central1/subnetworks/sub-none"
		}
		tc.mutate(&wanted, boot)
		_, err := f.InsertInstance(ctx, owner, wanted, boot)
		wantReason(t, tc.name, err, tc.status, tc.says)
	}
	if apiErr := apierror.From(must2(f.InsertInstance(ctx, owner, withDisk(instance("vm-new"), "taken"), fromFamily()))); apiErr.Reason != domain.ReasonInUse {
		t.Errorf("reason of a disk in use: %q", apiErr.Reason)
	}
	if _, err := f.GetInstance(ctx, owner, project, zone, "vm-new"); !apierror.Is(err, apierror.NotFound) {
		t.Errorf("a refused instance was created: %v", err)
	}
	if _, err := f.GetDisk(ctx, owner, project, zone, "vm-new"); !apierror.Is(err, apierror.NotFound) {
		t.Errorf("a refused instance left its boot disk: %v", err)
	}

	// The instance cannot be created once its boot disk has been: the disk goes again.
	again, boot := instance("taken"), fromFamily()
	boot.Disk.Name = "second-boot"
	_, err := f.InsertInstance(ctx, owner, again, boot)
	wantStatus(t, "instance name taken", err, apierror.AlreadyExists)
	if _, err := f.GetDisk(ctx, owner, project, zone, "second-boot"); !apierror.Is(err, apierror.NotFound) {
		t.Errorf("the boot disk of an instance that could not be created was kept: %v", err)
	}
}

func withDisk(i domain.Instance, name string) domain.Instance {
	i.Disks = append(i.Disks, domain.AttachedDisk{Disk: name})
	return i
}

// must2 returns the error of a call the test expects to fail.
func must2[T any](_ T, err error) error { return err }

func TestInstancePermissions(t *testing.T) {
	f := instanceFixture(t)
	f.readyDisk("data-1")
	inner := f.Authorizer
	for permission, wanted := range map[string]domain.Instance{
		iam.PermInstancesCreate: instance("vm-1"), iam.PermSubnetworksUse: instance("vm-1"), iam.PermDisksCreate: instance("vm-1"),
		iam.PermDisksUse: withDisk(instance("vm-1"), "data-1"),
	} {
		f.Authorizer = denying{inner: inner, permission: permission}
		_, err := f.InsertInstance(ctx, owner, wanted, fromFamily())
		wantStatus(t, "insert without "+permission, err, apierror.PermissionDenied)
	}
	f.Authorizer = inner
	if _, err := f.GetDisk(ctx, owner, project, zone, "vm-1"); !apierror.Is(err, apierror.NotFound) {
		t.Errorf("an instance refused for want of a permission left its boot disk: %v", err)
	}
	for name, caller := range map[string]auth.Principal{"storage admin": storageAdmin, "network user": networkUser, "viewer": viewer} {
		_, err := f.InsertInstance(ctx, caller, instance("vm-1"), fromFamily())
		wantStatus(t, name+" inserts an instance", err, apierror.PermissionDenied)
	}

	// An existing disk as boot disk needs no right to create disks.
	f.readyDisk("boot-1")
	f.Authorizer = denying{inner: inner, permission: iam.PermDisksCreate}
	existing := instance("vm-1")
	existing.Disks = []domain.AttachedDisk{{Disk: "boot-1", Boot: true}}
	must(f.InsertInstance(ctx, owner, existing, nil))
	f.Authorizer = inner
	f.run("vm-1")

	if listed := must(f.ListInstances(ctx, viewer, project, zone)); len(listed) != 1 {
		t.Errorf("a viewer lists instances: %+v", listed)
	}
	must(f.GetSerialPortOutput(ctx, viewer, project, zone, "vm-1", 1, 0))
	_, stopErr := f.StopInstance(ctx, viewer, project, zone, "vm-1")
	_, startErr := f.StartInstance(ctx, viewer, project, zone, "vm-1")
	_, resetErr := f.ResetInstance(ctx, viewer, project, zone, "vm-1")
	_, deleteErr := f.DeleteInstance(ctx, viewer, project, zone, "vm-1")
	_, tagsErr := f.SetInstanceTags(ctx, viewer, project, zone, "vm-1", nil, "")
	_, metadataErr := f.SetInstanceMetadata(ctx, viewer, project, zone, "vm-1", nil, "")
	_, labelsErr := f.SetInstanceLabels(ctx, viewer, project, zone, "vm-1", nil, "")
	_, attachErr := f.AttachDisk(ctx, viewer, project, zone, "vm-1", domain.AttachedDisk{Disk: "data-1"})
	_, detachErr := f.DetachDisk(ctx, viewer, project, zone, "vm-1", "data-1")
	_, getErr := f.GetInstance(ctx, stranger, project, zone, "vm-1")
	_, serialErr := f.GetSerialPortOutput(ctx, stranger, project, zone, "vm-1", 1, 0)
	for name, err := range map[string]error{
		"stop": stopErr, "start": startErr, "reset": resetErr, "delete": deleteErr, "setTags": tagsErr, "setMetadata": metadataErr,
		"setLabels": labelsErr, "attachDisk": attachErr, "detachDisk": detachErr, "get by a stranger": getErr, "serial port by a stranger": serialErr,
	} {
		wantStatus(t, name, err, apierror.PermissionDenied)
	}
	f.Authorizer = denying{inner: inner, permission: iam.PermDisksUse}
	_, err := f.AttachDisk(ctx, owner, project, zone, "vm-1", domain.AttachedDisk{Disk: "data-1"})
	wantStatus(t, "attach without the use of disks", err, apierror.PermissionDenied)
}

func TestInstanceAddressChosenByTheCaller(t *testing.T) {
	f := instanceFixture(t)
	wanted := instance("vm-1")
	wanted.Interface.RequestedIP = netip.MustParseAddr("10.10.0.50")
	must(f.InsertInstance(ctx, owner, wanted, fromFamily()))
	// The address is taken as soon as it is asked for, before the instance holds it.
	other := instance("vm-2")
	other.Interface.RequestedIP = wanted.Interface.RequestedIP
	_, err := f.InsertInstance(ctx, owner, other, fromFamily())
	wantReason(t, "address asked for by another instance", err, apierror.InvalidArgument, `instance "vm-1"`)
	f.run("vm-1")
	if got := must(f.GetInstance(ctx, owner, project, zone, "vm-1")); got.NetworkIP != "10.10.0.50" {
		t.Errorf("address: %q", got.NetworkIP)
	}
}

func TestStartStopReset(t *testing.T) {
	f := instanceFixture(t)
	must(f.InsertInstance(ctx, owner, instance("vm-1"), fromFamily()))
	f.run("vm-1")

	stop := must(f.StopInstance(ctx, instanceAdmin, project, zone, "vm-1"))
	if stop.Verb != operation.VerbUpdate || f.zonalOperation(stop).State.Done {
		t.Errorf("stop operation: %+v", stop)
	}
	f.run("vm-1")
	stopped := must(f.GetInstance(ctx, owner, project, zone, "vm-1"))
	if !f.zonalOperation(stop).State.Done || stopped.Status() != domain.InstanceTerminated || stopped.NetworkIP != "10.10.0.2" || len(stopped.Disks) != 1 {
		t.Errorf("stopped instance: %+v", stopped)
	}
	again := must(f.StopInstance(ctx, instanceAdmin, project, zone, "vm-1"))
	if after := must(f.GetInstance(ctx, owner, project, zone, "vm-1")); !f.zonalOperation(again).State.Done || after.Generation != stopped.Generation {
		t.Errorf("stopping a stopped instance must change nothing and be done at once: generation %d, was %d", after.Generation, stopped.Generation)
	}
	_, err := f.ResetInstance(ctx, instanceAdmin, project, zone, "vm-1")
	wantReason(t, "reset of a stopped instance", err, apierror.FailedPrecondition, "not running")

	start := must(f.StartInstance(ctx, instanceAdmin, project, zone, "vm-1"))
	f.run("vm-1")
	started := must(f.GetInstance(ctx, owner, project, zone, "vm-1"))
	if !f.zonalOperation(start).State.Done || started.Status() != domain.InstanceRunning || started.NetworkIP != "10.10.0.2" {
		t.Errorf("started instance: %+v", started)
	}
	reset := must(f.ResetInstance(ctx, instanceAdmin, project, zone, "vm-1"))
	if after := must(f.GetInstance(ctx, owner, project, zone, "vm-1")); after.ResetCount != 1 || f.zonalOperation(reset).State.Done {
		t.Errorf("reset: count %d", after.ResetCount)
	}
	_, err = f.StopInstance(ctx, owner, project, zone, "vm-none")
	wantStatus(t, "stop a missing instance", err, apierror.NotFound)
}

func TestAttachAndDetachDisk(t *testing.T) {
	f := instanceFixture(t)
	f.readyDisk("data-1")
	f.readyDisk("spare")
	must(f.InsertDisk(ctx, owner, disk("creating"), ""))
	must(f.InsertInstance(ctx, owner, instance("vm-1"), fromFamily()))
	must(f.InsertInstance(ctx, owner, instance("vm-2"), fromFamily()))
	f.run("vm-1")
	f.run("vm-2")

	attach := must(f.AttachDisk(ctx, instanceAdmin, project, zone, "vm-1", domain.AttachedDisk{
		Disk: "projects/" + project + "/zones/" + zone + "/disks/data-1", AutoDelete: true,
	}))
	attached := must(f.GetInstance(ctx, owner, project, zone, "vm-1"))
	if len(attached.Disks) != 2 || attached.Disks[1] != (domain.AttachedDisk{Disk: "data-1", DeviceName: "data-1", AutoDelete: true}) || f.zonalOperation(attach).State.Done {
		t.Errorf("attached: %+v", attached.Disks)
	}
	for name, attempt := range map[string]struct {
		instance string
		disk     domain.AttachedDisk
		status   apierror.Status
	}{
		"disk attached to another instance": {"vm-2", domain.AttachedDisk{Disk: "data-1"}, apierror.InvalidArgument},
		"disk attached twice":               {"vm-1", domain.AttachedDisk{Disk: "data-1", DeviceName: "again"}, apierror.InvalidArgument},
		"boot disk of another instance":     {"vm-2", domain.AttachedDisk{Disk: "vm-1"}, apierror.InvalidArgument},
		"disk of another zone":              {"vm-2", domain.AttachedDisk{Disk: "zones/us-central1-b/disks/data-1"}, apierror.InvalidArgument},
		"disk being created":                {"vm-2", domain.AttachedDisk{Disk: "creating"}, apierror.FailedPrecondition},
		"missing disk":                      {"vm-2", domain.AttachedDisk{Disk: "data-none"}, apierror.NotFound},
		"missing instance":                  {"vm-none", domain.AttachedDisk{Disk: "spare"}, apierror.NotFound},
	} {
		_, err := f.AttachDisk(ctx, owner, project, zone, attempt.instance, attempt.disk)
		wantStatus(t, name, err, attempt.status)
	}
	if untouched := must(f.GetInstance(ctx, owner, project, zone, "vm-2")); len(untouched.Disks) != 1 {
		t.Errorf("a refused attachment changed the instance: %+v", untouched.Disks)
	}

	_, err := f.DetachDisk(ctx, owner, project, zone, "vm-1", "persistent-disk-0")
	wantReason(t, "detach the boot disk", err, apierror.InvalidArgument, "boot disk")
	_, err = f.DetachDisk(ctx, owner, project, zone, "vm-1", "nope")
	wantStatus(t, "detach an unknown device", err, apierror.InvalidArgument)
	must(f.DetachDisk(ctx, instanceAdmin, project, zone, "vm-1", "data-1"))
	if detached := must(f.GetInstance(ctx, owner, project, zone, "vm-1")); len(detached.Disks) != 1 {
		t.Errorf("detached: %+v", detached.Disks)
	}
	must(f.AttachDisk(ctx, owner, project, zone, "vm-2", domain.AttachedDisk{Disk: "data-1", DeviceName: "scratch"}))
}

func TestInstanceMetadataTagsAndLabels(t *testing.T) {
	f := instanceFixture(t)
	wanted := instance("vm-1")
	wanted.Metadata = []domain.MetadataItem{{Key: "startup-script", Value: "#!/bin/sh\ntrue\n"}}
	must(f.InsertInstance(ctx, owner, wanted, fromFamily()))
	f.run("vm-1")
	read := func() domain.Instance { return must(f.GetInstance(ctx, owner, project, zone, "vm-1")) }

	items := []domain.MetadataItem{{Key: "ssh-keys", Value: "alice:ssh-ed25519 AAAA alice@example"}, {Key: "other", Value: "kept"}}
	_, err := f.SetInstanceMetadata(ctx, owner, project, zone, "vm-1", items, "stale")
	wantStatus(t, "metadata with a stale fingerprint", err, apierror.PreconditionFailed)
	must(f.SetInstanceMetadata(ctx, instanceAdmin, project, zone, "vm-1", items, domain.MetadataFingerprint(read().Metadata)))
	if got := read(); len(got.Metadata) != 2 || got.Metadata[1] != items[1] || got.Status() != domain.InstanceRunning {
		t.Errorf("metadata: %+v", got.Metadata)
	}
	large := []domain.MetadataItem{{Key: "startup-script", Value: strings.Repeat("x", domain.MaxMetadataBytes)}}
	_, err = f.SetInstanceMetadata(ctx, owner, project, zone, "vm-1", large, domain.MetadataFingerprint(read().Metadata))
	wantReason(t, "metadata too large", err, apierror.InvalidArgument, "256 KB")

	_, err = f.SetInstanceTags(ctx, owner, project, zone, "vm-1", []string{"web"}, "stale")
	wantStatus(t, "tags with a stale fingerprint", err, apierror.PreconditionFailed)
	if len(read().Tags) != 0 {
		t.Error("a refused change of tags was applied")
	}
	must(f.SetInstanceTags(ctx, instanceAdmin, project, zone, "vm-1", []string{"web", "web", "db"}, domain.TagsFingerprint(nil)))
	if got := read(); len(got.Tags) != 2 || got.Tags[0] != "web" {
		t.Errorf("tags: %v", got.Tags)
	}
	_, err = f.SetInstanceTags(ctx, owner, project, zone, "vm-1", []string{"Web"}, domain.TagsFingerprint(read().Tags))
	wantStatus(t, "invalid tag", err, apierror.InvalidArgument)

	_, err = f.SetInstanceLabels(ctx, owner, project, zone, "vm-1", map[string]string{"env": "dev"}, "stale")
	wantStatus(t, "labels with a stale fingerprint", err, apierror.PreconditionFailed)
	must(f.SetInstanceLabels(ctx, instanceAdmin, project, zone, "vm-1", map[string]string{"env": "dev"}, domain.LabelFingerprint(nil)))
	if got := read(); got.Labels["env"] != "dev" {
		t.Errorf("labels: %v", got.Labels)
	}
	_, err = f.SetInstanceLabels(ctx, owner, project, zone, "vm-1", map[string]string{"Env": "dev"}, domain.LabelFingerprint(read().Labels))
	wantStatus(t, "invalid label", err, apierror.InvalidArgument)
}

func TestSerialPortOutput(t *testing.T) {
	f := instanceFixture(t)
	must(f.InsertInstance(ctx, owner, instance("vm-1"), fromFamily()))
	if before := must(f.GetSerialPortOutput(ctx, owner, project, zone, "vm-1", 1, 0)); before.Contents != "" || before.Next != 0 {
		t.Errorf("output of an instance that has not started: %+v", before)
	}
	f.run("vm-1")
	f.serial["vm-1"] = "booting\n"
	first := must(f.GetSerialPortOutput(ctx, instanceAdmin, project, zone, "vm-1", 1, 0))
	if first.Contents != "booting\n" || first.Start != 0 || first.Next != 8 {
		t.Errorf("first read: %+v", first)
	}
	f.serial["vm-1"] += "login:"
	if second := must(f.GetSerialPortOutput(ctx, viewer, project, zone, "vm-1", 1, first.Next)); second.Contents != "login:" || second.Start != 8 || second.Next != 14 {
		t.Errorf("second read: %+v", second)
	}
	if beyond := must(f.GetSerialPortOutput(ctx, viewer, project, zone, "vm-1", 1, 100)); beyond.Contents != "" || beyond.Next != 14 {
		t.Errorf("read past the end: %+v", beyond)
	}
	_, err := f.GetSerialPortOutput(ctx, owner, project, zone, "vm-1", 2, 0)
	wantReason(t, "another port", err, apierror.InvalidArgument, "port 2")
	_, err = f.GetSerialPortOutput(ctx, owner, project, zone, "vm-1", 1, -1)
	wantStatus(t, "negative start", err, apierror.InvalidArgument)
	_, err = f.GetSerialPortOutput(ctx, owner, project, zone, "vm-none", 1, 0)
	wantStatus(t, "missing instance", err, apierror.NotFound)
}

func TestInstanceQuotas(t *testing.T) {
	f := instanceFixture(t)
	f.Topology.Quotas = domain.Quotas{CPUs: 4}
	must(f.InsertInstance(ctx, owner, instance("vm-1"), fromFamily()))
	must(f.InsertInstance(ctx, owner, instance("vm-2"), fromFamily()))
	must(f.StopInstance(ctx, owner, project, zone, "vm-2"))
	_, err := f.InsertInstance(ctx, owner, instance("vm-3"), fromFamily())
	wantReason(t, "past the vCPU quota, a stopped instance counting", err, apierror.ResourceExhausted, "4 vCPUs")
	if _, err := f.GetDisk(ctx, owner, project, zone, "vm-3"); !apierror.Is(err, apierror.NotFound) {
		t.Errorf("an instance refused by a quota left its boot disk: %v", err)
	}
	f.Topology.Quotas = domain.Quotas{Instances: 2}
	_, err = f.InsertInstance(ctx, owner, instance("vm-3"), fromFamily())
	wantReason(t, "past the instance quota", err, apierror.ResourceExhausted, "2 instances")
}

func TestInstancesNeedBothBackends(t *testing.T) {
	f := instanceFixture(t)
	calls := func() map[string]error {
		_, insertErr := f.InsertInstance(ctx, owner, instance("vm-1"), fromFamily())
		_, getErr := f.GetInstance(ctx, owner, project, zone, "vm-1")
		_, listErr := f.ListInstances(ctx, owner, project, zone)
		_, aggregatedErr := f.AggregatedInstances(ctx, owner, project)
		_, stopErr := f.StopInstance(ctx, owner, project, zone, "vm-1")
		_, serialErr := f.GetSerialPortOutput(ctx, owner, project, zone, "vm-1", 1, 0)
		return map[string]error{"insert": insertErr, "get": getErr, "list": listErr, "aggregated": aggregatedErr, "stop": stopErr, "serial": serialErr}
	}
	f.Topology.NetworkBackend = false
	for name, err := range calls() {
		wantReason(t, name+" without a network backend", err, apierror.Unimplemented, "no network backend")
	}
	// Disks keep being served, and deleted without asking the instances that cannot exist.
	f.instances = nil
	f.Instances = nil
	f.readyDisk("data-1")
	must(f.DeleteDisk(ctx, owner, project, zone, "data-1"))

	f.Topology.NetworkBackend, f.Topology.Catalog.Enabled = true, false
	for name, err := range calls() {
		wantReason(t, name+" without a compute backend", err, apierror.Unimplemented, "no compute backend")
	}
}

func TestDeleteInstanceAndWhatItUses(t *testing.T) {
	f := instanceFixture(t)
	f.readyDisk("data-1")
	must(f.InsertInstance(ctx, owner, withDisk(instance("vm-1"), "data-1"), fromFamily()))

	_, err := f.DeleteDisk(ctx, owner, project, zone, "data-1")
	wantReason(t, "delete a disk an instance names", err, apierror.FailedPrecondition, `instance "vm-1"`)
	_, err = f.DeleteSubnetwork(ctx, owner, project, "us-central1", "sub-a")
	wantReason(t, "delete the subnetwork of an instance", err, apierror.FailedPrecondition, `instance "vm-1"`)
	if apiErr := apierror.From(err); apiErr.Reason != domain.ReasonInUse {
		t.Errorf("reason: %q", apiErr.Reason)
	}

	ref := must(f.DeleteInstance(ctx, instanceAdmin, project, zone, "vm-1"))
	if done := f.zonalOperation(ref); !done.State.Done || ref.Verb != operation.VerbDelete {
		t.Errorf("delete operation: %+v", done)
	}
	_, err = f.GetInstance(ctx, owner, project, zone, "vm-1")
	wantStatus(t, "deleted instance", err, apierror.NotFound)
	_, err = f.DeleteInstance(ctx, owner, project, zone, "vm-1")
	wantStatus(t, "delete twice", err, apierror.NotFound)
	must(f.DeleteDisk(ctx, owner, project, zone, "data-1"))
	must(f.DeleteSubnetwork(ctx, owner, project, "us-central1", "sub-a"))
}

func TestAutoModeNetworkIsHeldByItsInstances(t *testing.T) {
	f := newFixture()
	f.network(t, "auto-net", true)
	must(f.subnetworks.Create(ctx, domain.Subnetwork{
		Meta: meta("auto-net"), Region: "us-central1", Network: "auto-net", Range: netip.MustParsePrefix("10.128.0.0/20"), Automatic: true,
	}))
	wanted := instance("vm-1")
	wanted.Interface = domain.NetworkInterface{Network: "auto-net"}
	must(f.InsertInstance(ctx, owner, wanted, fromFamily()))
	if got := must(f.GetInstance(ctx, owner, project, zone, "vm-1")); got.Interface.Subnetwork != "auto-net" {
		t.Errorf("subnetwork of an instance on an auto mode network: %+v", got.Interface)
	}
	_, err := f.DeleteNetwork(ctx, owner, project, "auto-net")
	wantReason(t, "delete the network of an instance", err, apierror.FailedPrecondition, `instance "vm-1"`)
	must(f.DeleteInstance(ctx, owner, project, zone, "vm-1"))
	must(f.DeleteNetwork(ctx, owner, project, "auto-net"))
}

// failingCreate is an instance store whose creations fail, having stored the instance or not.
type failingCreate struct {
	compute.Store[domain.Instance]
	stores bool
}

func (f failingCreate) Create(ctx context.Context, instance domain.Instance) (domain.Instance, error) {
	if f.stores {
		if _, err := f.Store.Create(ctx, instance); err != nil {
			return domain.Instance{}, err
		}
	}
	return domain.Instance{}, apierror.New(apierror.Unavailable, "the platform datastore is unavailable")
}

func TestBootDiskOfAnInstanceThatCouldNotBeCreated(t *testing.T) {
	f := instanceFixture(t)
	f.Instances = failingCreate{Store: f.instances}
	// The caller is gone by the time the creation fails: the disk is withdrawn all the same.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	_, err := f.InsertInstance(gone, owner, instance("vm-1"), fromFamily())
	wantStatus(t, "creation that fails", err, apierror.Unavailable)
	if _, err := f.GetDisk(ctx, owner, project, zone, "vm-1"); !apierror.Is(err, apierror.NotFound) {
		t.Errorf("the boot disk of an instance that was not created was kept: %v", err)
	}

	// A creation that fails on its way back has created the instance: its disk stays.
	f.Instances = failingCreate{Store: f.instances, stores: true}
	_, err = f.InsertInstance(ctx, owner, instance("vm-2"), fromFamily())
	wantStatus(t, "creation that fails after it was stored", err, apierror.Unavailable)
	if _, err := f.GetDisk(ctx, owner, project, zone, "vm-2"); err != nil {
		t.Errorf("the boot disk of an instance that exists was withdrawn: %v", err)
	}
}
