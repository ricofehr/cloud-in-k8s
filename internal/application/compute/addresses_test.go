package compute_test

import (
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
)

const region = "us-central1"

// reservedIP is the IP the controller gives the address reserve inserts.
const reservedIP = "203.0.113.10"

// reserve inserts an address and plays the part of the controller, which gives it reservedIP.
func (f *fixture) reserve(name string) {
	must(f.InsertAddress(ctx, owner, domain.Address{Meta: meta(name), Region: region}))
	f.addresses.Reconcile(project, region, name, func(a *domain.Address) { a.IP = reservedIP })
}

func TestAddressLifecycle(t *testing.T) {
	f := newFixture()
	ref := must(f.InsertAddress(ctx, netAdmin, domain.Address{Meta: meta("web"), Region: region, Labels: map[string]string{"env": "dev"}}))
	if ref.Verb != operation.VerbCreate || ref.Kind != "ComputeAddress" {
		t.Errorf("insert operation: %+v", ref)
	}
	reserving := must(f.GetAddress(ctx, viewer, project, region, "web"))
	if reserving.Status() != domain.AddressReserving || reserving.NetworkTier != domain.NetworkTierPremium || reserving.ID == 0 {
		t.Errorf("address before it holds an IP: %+v", reserving)
	}
	polled := must(f.GetOperation(ctx, owner, project, domain.ScopeRegions, region, ref.Encode()))
	if polled.State.Done || polled.Collection != domain.Addresses {
		t.Errorf("operation of an address being reserved: %+v", polled)
	}
	f.addresses.Reconcile(project, region, "web", func(a *domain.Address) { a.IP = "203.0.113.10" })
	if reserved := must(f.GetAddress(ctx, viewer, project, region, "web")); reserved.Status() != domain.AddressReserved || reserved.IP != "203.0.113.10" {
		t.Errorf("reserved address: %+v", reserved)
	}

	byRegion := must(f.AggregatedAddresses(ctx, viewer, project))
	if len(byRegion) != 2 || len(byRegion[region]) != 1 || len(byRegion["europe-west1"]) != 0 {
		t.Errorf("aggregated list: %+v", byRegion)
	}
	if listed := must(f.ListAddresses(ctx, viewer, project, "europe-west1")); len(listed) != 0 {
		t.Errorf("addresses of another region: %+v", listed)
	}
	_, err := f.ListAddresses(ctx, viewer, project, "mars-north1")
	wantStatus(t, "list in an unknown region", err, apierror.NotFound)

	_, err = f.SetAddressLabels(ctx, netAdmin, project, region, "web", map[string]string{"env": "prod"}, "stale")
	wantStatus(t, "labels with a stale fingerprint", err, apierror.PreconditionFailed)
	current := domain.LabelFingerprint(map[string]string{"env": "dev"})
	must(f.SetAddressLabels(ctx, netAdmin, project, region, "web", map[string]string{"env": "prod"}, current))
	if got := must(f.GetAddress(ctx, viewer, project, region, "web")); got.Labels["env"] != "prod" {
		t.Errorf("labels: %+v", got.Labels)
	}

	_, err = f.InsertAddress(ctx, owner, domain.Address{Meta: meta("web"), Region: region})
	wantStatus(t, "insert twice", err, apierror.AlreadyExists)
	_, err = f.InsertAddress(ctx, owner, domain.Address{Meta: meta("Bad_Name"), Region: region})
	wantStatus(t, "invalid name", err, apierror.InvalidArgument)
	_, err = f.InsertAddress(ctx, owner, domain.Address{Meta: meta("tiered"), Region: region, NetworkTier: "GOLD"})
	wantStatus(t, "unknown network tier", err, apierror.InvalidArgument)

	deleted := must(f.DeleteAddress(ctx, netAdmin, project, region, "web"))
	if deleted.Verb != operation.VerbDelete {
		t.Errorf("delete operation: %+v", deleted)
	}
	_, err = f.GetAddress(ctx, viewer, project, region, "web")
	wantStatus(t, "get after delete", err, apierror.NotFound)
}

func TestAddressPermissions(t *testing.T) {
	f := newFixture()
	f.reserve("web")
	for name, caller := range map[string]auth.Principal{"viewer": viewer, "network user": networkUser, "instance admin": instanceAdmin, "security admin": secAdmin} {
		_, err := f.InsertAddress(ctx, caller, domain.Address{Meta: meta("other"), Region: region})
		wantStatus(t, name+" inserts an address", err, apierror.PermissionDenied)
		_, err = f.DeleteAddress(ctx, caller, project, region, "web")
		wantStatus(t, name+" deletes an address", err, apierror.PermissionDenied)
		_, err = f.SetAddressLabels(ctx, caller, project, region, "web", nil, "")
		wantStatus(t, name+" sets the labels of an address", err, apierror.PermissionDenied)
	}
	for name, caller := range map[string]auth.Principal{"viewer": viewer, "network user": networkUser, "instance admin": instanceAdmin} {
		if _, err := f.GetAddress(ctx, caller, project, region, "web"); err != nil {
			t.Errorf("%s reads an address: %v", name, err)
		}
		if _, err := f.AggregatedAddresses(ctx, caller, project); err != nil {
			t.Errorf("%s lists addresses: %v", name, err)
		}
	}
	_, err := f.GetAddress(ctx, stranger, project, region, "web")
	wantStatus(t, "a stranger reads an address", err, apierror.PermissionDenied)
}

func TestStaticAddressQuota(t *testing.T) {
	f := newFixture()
	f.Topology.Quotas = domain.Quotas{StaticAddresses: 1}
	f.reserve("first")
	_, err := f.InsertAddress(ctx, owner, domain.Address{Meta: meta("second"), Region: region})
	wantReason(t, "past the static address quota", err, apierror.ResourceExhausted, "1 static addresses")
}

func TestAddressInUseCannotBeDeleted(t *testing.T) {
	f := instanceFixture(t)
	f.reserve("web")
	wanted := instance("vm-1")
	wanted.Interface.AccessConfigs = []domain.AccessConfig{{NatIP: "203.0.113.10"}}
	must(f.InsertInstance(ctx, owner, wanted, fromFamily()))
	// Named by the instance before the platform recorded the instance among its users.
	_, err := f.DeleteAddress(ctx, owner, project, region, "web")
	wantReason(t, "delete an address an instance names", err, apierror.FailedPrecondition, `instance "vm-1"`)
	f.addresses.Reconcile(project, region, "web", func(a *domain.Address) { a.Users = []string{domain.ObjectKey(zone, "vm-1")} })
	_, err = f.DeleteAddress(ctx, owner, project, region, "web")
	wantReason(t, "delete an address in use", err, apierror.FailedPrecondition, `instance "vm-1"`)
	if apiErr := apierror.From(err); apiErr == nil || apiErr.Reason != domain.ReasonInUse {
		t.Errorf("reason of the refusal: %+v", apiErr)
	}
}

func TestInstancesOnStaticAddresses(t *testing.T) {
	f := instanceFixture(t)
	f.reserve("web")
	onAddress := func(name, ip string) domain.Instance {
		wanted := instance(name)
		wanted.Interface.AccessConfigs = []domain.AccessConfig{{NatIP: ip}}
		return wanted
	}
	must(f.InsertInstance(ctx, instanceAdmin, onAddress("vm-1", "203.0.113.10"), fromFamily()))
	if got := must(f.GetInstance(ctx, owner, project, zone, "vm-1")); got.Interface.AccessConfigs[0].NatIP != "203.0.113.10" ||
		got.Interface.AccessConfigs[0].Name != domain.DefaultAccessConfigName || got.Interface.AccessConfigs[0].Type != domain.AccessConfigNAT {
		t.Errorf("access configuration on a static address: %+v", got.Interface.AccessConfigs)
	}
	_, err := f.InsertInstance(ctx, owner, onAddress("vm-2", "203.0.113.10"), fromFamily())
	wantReason(t, "an address another instance names", err, apierror.FailedPrecondition, `instance "vm-1"`)
	_, err = f.InsertInstance(ctx, owner, onAddress("vm-2", "203.0.113.99"), fromFamily())
	wantStatus(t, "an IP that is no address of the project", err, apierror.InvalidArgument)
	_, err = f.InsertInstance(ctx, owner, onAddress("vm-2", "not-an-ip"), fromFamily())
	wantStatus(t, "a natIP that is no IP", err, apierror.InvalidArgument)

	must(f.InsertAddress(ctx, owner, domain.Address{Meta: meta("far"), Region: "europe-west1"}))
	f.addresses.Reconcile(project, "europe-west1", "far", func(a *domain.Address) { a.IP = "203.0.113.11" })
	_, err = f.InsertInstance(ctx, owner, onAddress("vm-2", "203.0.113.11"), fromFamily())
	wantStatus(t, "an address of another region", err, apierror.InvalidArgument)
	if _, err := f.GetDisk(ctx, owner, project, zone, "vm-2"); !apierror.Is(err, apierror.NotFound) {
		t.Errorf("a refused instance left its boot disk: %v", err)
	}
}

func TestExternalAccessPermissions(t *testing.T) {
	f := instanceFixture(t)
	f.reserve("web")
	inner := f.Authorizer
	ephemeral, static := instance("vm-1"), instance("vm-1")
	ephemeral.Interface.AccessConfigs = []domain.AccessConfig{{}}
	static.Interface.AccessConfigs = []domain.AccessConfig{{NatIP: "203.0.113.10"}}
	for name, refused := range map[string]struct {
		permission string
		instance   domain.Instance
	}{
		"ephemeral without useExternalIp": {iam.PermSubnetworksUseExternalIP, ephemeral},
		"static without useExternalIp":    {iam.PermSubnetworksUseExternalIP, static},
		"static without addresses.use":    {iam.PermAddressesUse, static},
	} {
		f.Authorizer = denying{inner: inner, permission: refused.permission}
		_, err := f.InsertInstance(ctx, owner, refused.instance, fromFamily())
		wantStatus(t, name, err, apierror.PermissionDenied)
	}
	// An instance without access configuration needs neither.
	f.Authorizer = denying{inner: inner, permission: iam.PermSubnetworksUseExternalIP}
	must(f.InsertInstance(ctx, owner, instance("vm-2"), fromFamily()))
	f.Authorizer = inner
	must(f.InsertInstance(ctx, instanceAdmin, static, fromFamily()))

	_, err := f.AddAccessConfig(ctx, viewer, project, zone, "vm-2", domain.AccessConfig{})
	wantStatus(t, "a viewer adds an access configuration", err, apierror.PermissionDenied)
	_, err = f.DeleteAccessConfig(ctx, viewer, project, zone, "vm-1", domain.DefaultAccessConfigName)
	wantStatus(t, "a viewer deletes an access configuration", err, apierror.PermissionDenied)
	f.Authorizer = denying{inner: inner, permission: iam.PermSubnetworksUseExternalIP}
	_, err = f.AddAccessConfig(ctx, owner, project, zone, "vm-2", domain.AccessConfig{})
	wantStatus(t, "an access configuration added without useExternalIp", err, apierror.PermissionDenied)
}

func TestAddAndDeleteAccessConfig(t *testing.T) {
	f := instanceFixture(t)
	must(f.InsertInstance(ctx, owner, instance("vm-1"), fromFamily()))
	f.run("vm-1")
	before := must(f.GetInstance(ctx, owner, project, zone, "vm-1"))
	added := must(f.AddAccessConfig(ctx, instanceAdmin, project, zone, "vm-1", domain.AccessConfig{Name: "external-nat"}))
	got := must(f.GetInstance(ctx, owner, project, zone, "vm-1"))
	if added.Verb != operation.VerbUpdate || got.Generation != before.Generation+1 || len(got.Interface.AccessConfigs) != 1 ||
		got.Interface.AccessConfigs[0].Name != "external-nat" || got.Interface.AccessConfigs[0].Type != domain.AccessConfigNAT {
		t.Errorf("added access configuration: %+v, operation %+v", got.Interface.AccessConfigs, added)
	}
	_, err := f.AddAccessConfig(ctx, owner, project, zone, "vm-1", domain.AccessConfig{})
	wantReason(t, "a second access configuration", err, apierror.InvalidArgument, "at most one")
	_, err = f.DeleteAccessConfig(ctx, owner, project, zone, "vm-1", "other")
	wantStatus(t, "delete an access configuration the interface does not have", err, apierror.InvalidArgument)
	must(f.DeleteAccessConfig(ctx, instanceAdmin, project, zone, "vm-1", "external-nat"))
	if got := must(f.GetInstance(ctx, owner, project, zone, "vm-1")); len(got.Interface.AccessConfigs) != 0 {
		t.Errorf("access configurations after the deletion: %+v", got.Interface.AccessConfigs)
	}
}

func TestInUseAddressQuota(t *testing.T) {
	f := instanceFixture(t)
	f.Topology.Quotas = domain.Quotas{InUseAddresses: 1}
	external := func(name string) domain.Instance {
		wanted := instance(name)
		wanted.Interface.AccessConfigs = []domain.AccessConfig{{}}
		return wanted
	}
	must(f.InsertInstance(ctx, owner, external("vm-1"), fromFamily()))
	_, err := f.InsertInstance(ctx, owner, external("vm-2"), fromFamily())
	wantReason(t, "past the quota of addresses in use", err, apierror.ResourceExhausted, "external addresses in use")
	// Without an access configuration an instance takes no address.
	must(f.InsertInstance(ctx, owner, instance("vm-3"), fromFamily()))
	_, err = f.AddAccessConfig(ctx, owner, project, zone, "vm-3", domain.AccessConfig{})
	wantStatus(t, "an access configuration added past the quota", err, apierror.ResourceExhausted)

	// The ephemeral address of a stopped instance does not count.
	must(f.StopInstance(ctx, owner, project, zone, "vm-1"))
	must(f.InsertInstance(ctx, owner, external("vm-2"), fromFamily()))
	_, err = f.StartInstance(ctx, owner, project, zone, "vm-1")
	wantStatus(t, "a start past the quota", err, apierror.ResourceExhausted)
	if got := must(f.GetInstance(ctx, owner, project, zone, "vm-1")); got.Running {
		t.Error("an instance refused a start must stay stopped")
	}
}
