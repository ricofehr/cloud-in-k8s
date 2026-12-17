package store_test

import (
	"net/netip"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

const computeProject = "compute-project"

func computeMeta(name string, id uint64) domain.Meta {
	return domain.Meta{ProjectID: computeProject, Name: name, ID: id, Description: "described"}
}

func TestComputeStores(t *testing.T) {
	env := kubetest.Start(t)
	namespaceName := v1alpha1.ProjectNamespace(computeProject)
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespaceName}}); err != nil {
		t.Fatal(err)
	}

	t.Run("networks", func(t *testing.T) {
		networks := store.NewNetworks(env.Client)
		created, err := networks.Create(ctx, domain.Network{Meta: computeMeta("net-a", 42), AutoCreateSubnetworks: true, RoutingMode: "REGIONAL", MTU: 1460})
		if err != nil || created.UID == "" || created.Generation != 1 || created.Ready || created.CreationTime.IsZero() {
			t.Fatalf("create: %+v, %v", created, err)
		}
		_, err = networks.Create(ctx, domain.Network{Meta: computeMeta("net-a", 43), RoutingMode: "REGIONAL", MTU: 1460})
		wantStatus(t, "duplicate", err, apierror.AlreadyExists)
		_, err = networks.Create(ctx, domain.Network{Meta: domain.Meta{ProjectID: "no-such-project", Name: "net-a", ID: 1}, RoutingMode: "REGIONAL", MTU: 1460})
		wantStatus(t, "project without a namespace", err, apierror.NotFound)

		got, err := networks.Get(ctx, computeProject, "", "net-a")
		if err != nil || got.ID != 42 || got.Description != "described" || !got.AutoCreateSubnetworks || got.MTU != 1460 || got.Name != "net-a" || got.ProjectID != computeProject {
			t.Errorf("get: %+v, %v", got, err)
		}
		for _, name := range []string{"net-none", "Net_A", "us-central1.net-a", ""} {
			_, err = networks.Get(ctx, computeProject, "", name)
			wantStatus(t, "get "+name, err, apierror.NotFound)
		}
		_, err = networks.Get(ctx, "Bad_Project", "", "net-a")
		wantStatus(t, "invalid project", err, apierror.NotFound)
		if listed, err := networks.List(ctx, computeProject); err != nil || len(listed) != 1 {
			t.Errorf("list: %+v, %v", listed, err)
		}
		if listed, err := networks.List(ctx, "Bad_Project"); err != nil || len(listed) != 0 {
			t.Errorf("list of an invalid project: %+v, %v", listed, err)
		}

		object := &v1alpha1.ComputeNetwork{}
		key := client.ObjectKey{Namespace: namespaceName, Name: "net-a"}
		if err := env.Client.Get(ctx, key, object); err != nil {
			t.Fatal(err)
		}
		object.Spec.ID = "43"
		if err := env.Client.Update(ctx, object); !apierrors.IsInvalid(err) {
			t.Errorf("changing the id must be refused by the API server, got %v", err)
		}

		setCondition := func(status metav1.ConditionStatus, reason, message string) domain.Network {
			t.Helper()
			if err := env.Client.Get(ctx, key, object); err != nil {
				t.Fatal(err)
			}
			object.Status.ObservedGeneration = object.Generation
			apimeta.SetStatusCondition(&object.Status.Conditions, metav1.Condition{
				Type: v1alpha1.ConditionReady, Status: status, Reason: reason, Message: message,
			})
			if err := env.Client.Status().Update(ctx, object); err != nil {
				t.Fatal(err)
			}
			network, err := networks.Get(ctx, computeProject, "", "net-a")
			if err != nil {
				t.Fatal(err)
			}
			return network
		}
		if network := setCondition(metav1.ConditionFalse, v1alpha1.ReasonProvisioning, "waiting"); network.Ready || network.Failure != "" || network.ObservedGeneration != 1 {
			t.Errorf("provisioning: %+v", network.Meta)
		}
		if network := setCondition(metav1.ConditionFalse, v1alpha1.ReasonBackendFailed, "the backend said no"); network.Ready || network.Failure != "the backend said no" {
			t.Errorf("failed: %+v", network.Meta)
		}
		if network := setCondition(metav1.ConditionTrue, v1alpha1.ReasonProvisioned, "done"); !network.Ready || network.Failure != "" {
			t.Errorf("ready: %+v", network.Meta)
		}

		if err := networks.Delete(ctx, computeProject, "", "net-a"); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, "delete twice", networks.Delete(ctx, computeProject, "", "net-a"), apierror.NotFound)
	})

	t.Run("subnetworks", func(t *testing.T) {
		subnetworks := store.NewSubnetworks(env.Client)
		subnetwork := domain.Subnetwork{
			Meta: computeMeta("sub-a", 7), Region: "us-central1", Network: "net-a", Range: netip.MustParsePrefix("10.10.0.0/24"), Automatic: true,
		}
		if _, err := subnetworks.Create(ctx, subnetwork); err != nil {
			t.Fatal(err)
		}
		// The same name is free in another region.
		elsewhere := subnetwork
		elsewhere.Region, elsewhere.ID = "europe-west1", 8
		if _, err := subnetworks.Create(ctx, elsewhere); err != nil {
			t.Fatal(err)
		}
		got, err := subnetworks.Get(ctx, computeProject, "us-central1", "sub-a")
		if err != nil || got.Name != "sub-a" || got.Region != "us-central1" || got.Network != "net-a" || got.Range.String() != "10.10.0.0/24" || !got.Automatic || got.ID != 7 {
			t.Errorf("get: %+v, %v", got, err)
		}
		_, err = subnetworks.Get(ctx, computeProject, "", "sub-a")
		wantStatus(t, "regional resource read as global", err, apierror.NotFound)
		_, err = subnetworks.Get(ctx, computeProject, "Bad_Region", "sub-a")
		wantStatus(t, "invalid region", err, apierror.NotFound)
		if listed, err := subnetworks.List(ctx, computeProject); err != nil || len(listed) != 2 {
			t.Errorf("list: %+v, %v", listed, err)
		}

		object := &v1alpha1.ComputeSubnetwork{}
		key := client.ObjectKey{Namespace: namespaceName, Name: "us-central1.sub-a"}
		if err := env.Client.Get(ctx, key, object); err != nil {
			t.Fatal(err)
		}
		object.Status.AddressesInUse = 3
		if err := env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
		if got, _ := subnetworks.Get(ctx, computeProject, "us-central1", "sub-a"); got.AddressesInUse != 3 {
			t.Errorf("addresses in use: %+v", got)
		}
		object.Spec.IPCIDRRange = "10.11.0.0/24"
		if err := env.Client.Update(ctx, object); !apierrors.IsInvalid(err) {
			t.Errorf("changing the range must be refused by the API server, got %v", err)
		}
	})

	t.Run("firewalls", func(t *testing.T) {
		firewalls := store.NewFirewalls(env.Client)
		firewall := domain.Firewall{
			Meta: computeMeta("allow-web", 9), Network: "net-a", Direction: domain.Ingress, Priority: 900,
			Allowed:      []domain.ProtocolPorts{{Protocol: "tcp", Ports: []string{"80", "8000-8100"}}},
			SourceRanges: []string{"10.0.0.0/8"}, SourceTags: []string{"web"}, TargetTags: []string{"db"},
		}
		created, err := firewalls.Create(ctx, firewall)
		if err != nil {
			t.Fatal(err)
		}
		updated, err := firewalls.Update(ctx, computeProject, "", "allow-web", func(f *domain.Firewall) error {
			f.Disabled, f.Allowed, f.Denied = true, nil, []domain.ProtocolPorts{{Protocol: "all"}}
			return nil
		})
		if err != nil || updated.Generation != created.Generation+1 {
			t.Fatalf("update: %+v, %v", updated.Meta, err)
		}
		got, err := firewalls.Get(ctx, computeProject, "", "allow-web")
		if err != nil || !got.Disabled || len(got.Allowed) != 0 || got.Denied[0].Protocol != "all" || got.Priority != 900 ||
			got.SourceTags[0] != "web" || got.TargetTags[0] != "db" || got.SourceRanges[0] != "10.0.0.0/8" || got.Direction != domain.Ingress {
			t.Errorf("get: %+v, %v", got, err)
		}
		refusal := apierror.New(apierror.InvalidArgument, "refused")
		_, err = firewalls.Update(ctx, computeProject, "", "allow-web", func(*domain.Firewall) error { return refusal })
		wantStatus(t, "refused change", err, apierror.InvalidArgument)
		_, err = firewalls.Update(ctx, computeProject, "", "none", func(*domain.Firewall) error { return nil })
		wantStatus(t, "update of an unknown rule", err, apierror.NotFound)
	})

	t.Run("routers", func(t *testing.T) {
		routers := store.NewRouters(env.Client)
		router := domain.Router{
			Meta: computeMeta("router-a", 11), Region: "us-central1", Network: "net-a", BGP: `{"asn":64514}`,
			NATs: []domain.NAT{{
				Name: "nat-a", Subnetworks: []string{"sub-a", "sub-b"}, PrimaryRangeOnly: []string{"sub-b"}, Settings: `{"minPortsPerVm":64}`,
			}},
		}
		if _, err := routers.Create(ctx, router); err != nil {
			t.Fatal(err)
		}
		object := &v1alpha1.ComputeRouter{}
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: namespaceName, Name: "us-central1.router-a"}, object); err != nil {
			t.Fatal(err)
		}
		object.Status.NATAddress = "203.0.113.7"
		if err := env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
		got, err := routers.Get(ctx, computeProject, "us-central1", "router-a")
		if err != nil || got.Name != "router-a" || got.BGP != `{"asn":64514}` || len(got.NATs) != 1 || got.NATs[0].Settings != `{"minPortsPerVm":64}` ||
			got.NATs[0].Subnetworks[0] != "sub-a" || len(got.NATs[0].PrimaryRangeOnly) != 1 || got.NATs[0].PrimaryRangeOnly[0] != "sub-b" || got.NATAddress != "203.0.113.7" {
			t.Errorf("get: %+v, %v", got, err)
		}
		two := []domain.NAT{{Name: "nat-a", AllSubnetworks: true}, {Name: "nat-b", AllSubnetworks: true}}
		_, err = routers.Update(ctx, computeProject, "us-central1", "router-a", func(r *domain.Router) error { r.NATs = two; return nil })
		wantStatus(t, "second NAT refused by the API server", err, apierror.InvalidArgument)
	})

	t.Run("addresses", func(t *testing.T) {
		addresses := store.NewAddresses(env.Client)
		created, err := addresses.Create(ctx, domain.Address{
			Meta: computeMeta("web", 80), Region: "us-central1", NetworkTier: "PREMIUM", Labels: map[string]string{"env": "dev"},
		})
		if err != nil || created.UID == "" || created.Status() != domain.AddressReserving {
			t.Fatalf("create: %+v, %v", created, err)
		}
		object := &v1alpha1.ComputeAddress{}
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: namespaceName, Name: "us-central1.web"}, object); err != nil {
			t.Fatal(err)
		}
		object.Status.Address, object.Status.Users = "203.0.113.20", []string{"us-central1-a.vm-1"}
		if err := env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
		got, err := addresses.Get(ctx, computeProject, "us-central1", "web")
		if err != nil || got.Name != "web" || got.Region != "us-central1" || got.IP != "203.0.113.20" || got.Status() != domain.AddressInUse ||
			got.Labels["env"] != "dev" || got.NetworkTier != "PREMIUM" || got.Description != "described" || got.ID != 80 {
			t.Errorf("get: %+v, %v", got, err)
		}
		object.Status.Address = "203.0.113.21"
		if err := env.Client.Status().Update(ctx, object); !apierrors.IsInvalid(err) {
			t.Errorf("an address changed its IP: %v", err)
		}
		for field, mutate := range map[string]func(*v1alpha1.ComputeAddress){
			"id":     func(a *v1alpha1.ComputeAddress) { a.Spec.ID = "81" },
			"name":   func(a *v1alpha1.ComputeAddress) { a.Spec.Name = "other" },
			"region": func(a *v1alpha1.ComputeAddress) { a.Spec.Region = "europe-west1" },
		} {
			changed := &v1alpha1.ComputeAddress{}
			if err := env.Client.Get(ctx, client.ObjectKey{Namespace: namespaceName, Name: "us-central1.web"}, changed); err != nil {
				t.Fatal(err)
			}
			mutate(changed)
			if err := env.Client.Update(ctx, changed); !apierrors.IsInvalid(err) {
				t.Errorf("change of %s accepted: %v", field, err)
			}
		}
		relabelled, err := addresses.Update(ctx, computeProject, "us-central1", "web", func(a *domain.Address) error {
			a.Labels = map[string]string{"env": "prod"}
			return nil
		})
		if err != nil || relabelled.Labels["env"] != "prod" || relabelled.IP != "203.0.113.20" {
			t.Errorf("labels: %+v, %v", relabelled, err)
		}
	})

	t.Run("disks", func(t *testing.T) {
		disks := store.NewDisks(env.Client)
		image := domain.ImageName{Project: "debian-cloud", Name: "debian-12-v1"}
		created, err := disks.Create(ctx, domain.Disk{
			Meta: computeMeta("boot-1", 70), Zone: "us-central1-a", SizeGB: 10, Type: "pd-standard",
			SourceImage: image, SourceImageID: 9000000000000000001, Labels: map[string]string{"env": "dev"},
		})
		if err != nil || created.UID == "" || created.Generation != 1 || created.Status() != domain.StatusCreating {
			t.Fatalf("create: %+v, %v", created, err)
		}
		if _, err := disks.Create(ctx, domain.Disk{Meta: computeMeta("data-1", 71), Zone: "us-central1-a", SizeGB: 1, Type: "pd-standard"}); err != nil {
			t.Fatalf("create a blank disk: %v", err)
		}
		got, err := disks.Get(ctx, computeProject, "us-central1-a", "boot-1")
		if err != nil || got.Name != "boot-1" || got.Zone != "us-central1-a" || got.SizeGB != 10 || got.Type != "pd-standard" ||
			got.SourceImage != image || got.SourceImageID != 9000000000000000001 || got.Labels["env"] != "dev" || got.Description != "described" {
			t.Errorf("get: %+v, %v", got, err)
		}
		if blank, err := disks.Get(ctx, computeProject, "us-central1-a", "data-1"); err != nil || blank.SourceImage != (domain.ImageName{}) || blank.SourceImageID != 0 {
			t.Errorf("blank disk: %+v, %v", blank, err)
		}
		_, err = disks.Get(ctx, computeProject, "us-central1-b", "boot-1")
		wantStatus(t, "get in another zone", err, apierror.NotFound)
		if listed, err := disks.List(ctx, computeProject); err != nil || len(listed) != 2 {
			t.Errorf("list: %+v, %v", listed, err)
		}

		grown, err := disks.Update(ctx, computeProject, "us-central1-a", "boot-1", func(d *domain.Disk) error { d.SizeGB = 20; return nil })
		if err != nil || grown.SizeGB != 20 || grown.Generation != 2 {
			t.Errorf("grow: %+v, %v", grown, err)
		}
		_, err = disks.Update(ctx, computeProject, "us-central1-a", "boot-1", func(d *domain.Disk) error { d.SizeGB = 5; return nil })
		wantStatus(t, "shrink refused by the API server", err, apierror.InvalidArgument)
		_, err = disks.Update(ctx, computeProject, "us-central1-a", "boot-1", func(d *domain.Disk) error { d.Type = "pd-ssd"; return nil })
		wantStatus(t, "type change refused by the API server", err, apierror.InvalidArgument)

		object := &v1alpha1.ComputeDisk{}
		key := client.ObjectKey{Namespace: namespaceName, Name: "us-central1-a.boot-1"}
		if err := env.Client.Get(ctx, key, object); err != nil {
			t.Fatal(err)
		}
		object.Spec.ID = "72"
		if err := env.Client.Update(ctx, object); !apierrors.IsInvalid(err) {
			t.Errorf("changing the id must be refused by the API server, got %v", err)
		}
		if err := env.Client.Get(ctx, key, object); err != nil {
			t.Fatal(err)
		}
		object.Status.Volume, object.Status.Users = "cloud-0123456789ab", []string{"instance vm-1"}
		if err := env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
		provisioned, err := disks.Get(ctx, computeProject, "us-central1-a", "boot-1")
		if err != nil || provisioned.Volume != "cloud-0123456789ab" || len(provisioned.Users) != 1 || provisioned.Status() != domain.StatusReady {
			t.Errorf("provisioned disk: %+v, %v", provisioned, err)
		}
		if err := disks.Delete(ctx, computeProject, "us-central1-a", "data-1"); err != nil {
			t.Errorf("delete: %v", err)
		}
	})

	t.Run("unavailable backend", func(t *testing.T) {
		unavailable := store.Unavailable[domain.Network]{Reason: "networks need a backend"}
		_, createErr := unavailable.Create(ctx, domain.Network{})
		_, getErr := unavailable.Get(ctx, computeProject, "", "net-a")
		_, listErr := unavailable.List(ctx, computeProject)
		_, updateErr := unavailable.Update(ctx, computeProject, "", "net-a", nil)
		deleteErr := unavailable.Delete(ctx, computeProject, "", "net-a")
		for name, err := range map[string]error{"create": createErr, "get": getErr, "list": listErr, "update": updateErr, "delete": deleteErr} {
			wantStatus(t, name, err, apierror.Unimplemented)
		}
	})
}
