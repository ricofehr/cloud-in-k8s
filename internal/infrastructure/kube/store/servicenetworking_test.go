package store_test

import (
	"net/netip"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

func TestServiceNetworkingStores(t *testing.T) {
	env := kubetest.Start(t)
	namespaceName := v1alpha1.ProjectNamespace(computeProject)
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespaceName}}); err != nil {
		t.Fatal(err)
	}

	t.Run("global addresses", func(t *testing.T) {
		addresses := store.NewGlobalAddresses(env.Client)
		stated := domain.GlobalAddress{Meta: computeMeta("sql-range", 7), Network: "net-a", PrefixLength: 16,
			Requested: netip.MustParseAddr("10.60.0.0"), Labels: map[string]string{"env": "dev"}}
		created, err := addresses.Create(ctx, stated)
		if err != nil || created.UID == "" || created.Range.IsValid() || created.Status() != domain.AddressReserving {
			t.Fatalf("create: %+v, %v", created, err)
		}
		if _, err := addresses.Create(ctx, domain.GlobalAddress{Meta: computeMeta("auto-range", 8), Network: "net-a", PrefixLength: 20}); err != nil {
			t.Fatal(err)
		}
		object := &v1alpha1.ComputeGlobalAddress{}
		key := client.ObjectKey{Namespace: namespaceName, Name: "sql-range"}
		if err := env.Client.Get(ctx, key, object); err != nil {
			t.Fatal(err)
		}
		object.Status.Address = "10.60.0.0"
		if err := env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
		got, err := addresses.Get(ctx, computeProject, "", "sql-range")
		if err != nil || got.Range != netip.MustParsePrefix("10.60.0.0/16") || got.Network != "net-a" || got.Labels["env"] != "dev" || got.ID != 7 {
			t.Errorf("get: %+v, %v", got, err)
		}
		automatic, err := addresses.Get(ctx, computeProject, "", "auto-range")
		if err != nil || automatic.Requested.IsValid() || automatic.PrefixLength != 20 {
			t.Errorf("get without an address: %+v, %v", automatic, err)
		}
		for name, change := range map[string]func(*v1alpha1.ComputeGlobalAddress){
			"network":       func(o *v1alpha1.ComputeGlobalAddress) { o.Spec.Network = "net-b" },
			"prefix length": func(o *v1alpha1.ComputeGlobalAddress) { o.Spec.PrefixLength = 17 },
			"address":       func(o *v1alpha1.ComputeGlobalAddress) { o.Spec.Address = "10.61.0.0" },
		} {
			if err := env.Client.Get(ctx, key, object); err != nil {
				t.Fatal(err)
			}
			change(object)
			if err := env.Client.Update(ctx, object); !apierrors.IsInvalid(err) {
				t.Errorf("changing the %s must be refused by the API server, got %v", name, err)
			}
		}
		updated, err := addresses.Update(ctx, computeProject, "", "sql-range", func(a *domain.GlobalAddress) error {
			a.Labels = map[string]string{"env": "prod"}
			return nil
		})
		if err != nil || updated.Labels["env"] != "prod" {
			t.Errorf("label update: %+v, %v", updated, err)
		}
		if listed, err := addresses.List(ctx, computeProject); err != nil || len(listed) != 2 {
			t.Errorf("list: %+v, %v", listed, err)
		}
	})

	t.Run("connections", func(t *testing.T) {
		connections := store.NewConnections(env.Client)
		created, err := connections.Create(ctx, servicenetworking.Connection{Meta: domain.Meta{ProjectID: computeProject, Name: "net-a"},
			Network: "net-a", ReservedRanges: []string{"sql-range"}})
		if err != nil || created.UID == "" || created.Network != "net-a" {
			t.Fatalf("create: %+v, %v", created, err)
		}
		_, err = connections.Create(ctx, servicenetworking.Connection{Meta: domain.Meta{ProjectID: computeProject, Name: "net-a"},
			Network: "net-a", ReservedRanges: []string{"other"}})
		wantStatus(t, "second connection of a network", err, apierror.AlreadyExists)
		updated, err := connections.Update(ctx, computeProject, "", "net-a", func(c *servicenetworking.Connection) error {
			c.ReservedRanges = append(c.ReservedRanges, "more-range")
			return nil
		})
		if err != nil || len(updated.ReservedRanges) != 2 || updated.Generation != 2 {
			t.Errorf("range update: %+v, %v", updated, err)
		}
		object := &v1alpha1.ServiceNetworkingConnection{}
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: namespaceName, Name: "net-a"}, object); err != nil {
			t.Fatal(err)
		}
		if object.Spec.Service != servicenetworking.ServiceName {
			t.Errorf("service: %q", object.Spec.Service)
		}
		index := int32(3)
		object.Status.EndpointIndex = &index
		if err := env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
		other := int32(4)
		object.Status.EndpointIndex = &other
		if err := env.Client.Status().Update(ctx, object); !apierrors.IsInvalid(err) {
			t.Errorf("changing the peering link must be refused, got %v", err)
		}
	})

	t.Run("producer subnetworks", func(t *testing.T) {
		owner := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespaceName, Name: "owner"}}
		if err := env.Client.Create(ctx, owner); err != nil {
			t.Fatal(err)
		}
		blocks := store.NewProducerSubnetworks(env.Client)
		created, err := blocks.Create(ctx, servicenetworking.ProducerSubnetwork{
			Meta: domain.Meta{ProjectID: computeProject, Name: "sql-a"}, Connection: "net-a", Region: "us-central1",
			Request: servicenetworking.BlockRequest{PrefixLength: 24, Range: "sql-range"},
			Owner:   servicenetworking.Owner{Kind: "Owner", Name: owner.Name, UID: string(owner.UID)},
		})
		if err != nil || created.Owner.UID != string(owner.UID) || created.Request.PrefixLength != 24 || created.Block.IsValid() {
			t.Fatalf("create: %+v, %v", created, err)
		}
		object := &v1alpha1.ProducerSubnetwork{}
		key := client.ObjectKey{Namespace: namespaceName, Name: "sql-a"}
		if err := env.Client.Get(ctx, key, object); err != nil {
			t.Fatal(err)
		}
		object.Status.CIDR, object.Status.Range, object.Status.Gateway, object.Status.Attachment = "10.60.0.0/24", "sql-range", "10.60.0.1", "cloud-abc"
		if err := env.Client.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
		got, err := blocks.Get(ctx, computeProject, "", "sql-a")
		if err != nil || got.Block.String() != "10.60.0.0/24" || got.Range != "sql-range" || got.Gateway.String() != "10.60.0.1" ||
			got.Attachment != namespaceName+"/cloud-abc" {
			t.Errorf("get: %+v, %v", got, err)
		}
		object.Spec.Connection = "net-b"
		if err := env.Client.Update(ctx, object); !apierrors.IsInvalid(err) {
			t.Errorf("changing the connection must be refused, got %v", err)
		}
		if err := blocks.Delete(ctx, computeProject, "", "sql-a"); err != nil {
			t.Fatal(err)
		}
	})
}
