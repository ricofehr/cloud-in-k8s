package controller_test

import (
	"maps"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/controller"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

func TestSQLZonesOf(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		zones        []string
		availability sql.Availability
		primary      string
		standby      string
	}{
		"zonal":                       {[]string{"r-a", "r-b", "r-c"}, sql.Zonal, "r-a", ""},
		"regional":                    {[]string{"r-a", "r-b", "r-c"}, sql.Regional, "r-a", "r-b"},
		"regional in a single zone":   {[]string{"r-a"}, sql.Regional, "r-a", "r-a"},
		"a region without zones":      {nil, sql.Regional, "", ""},
		"zonal in a single zone":      {[]string{"r-a"}, sql.Zonal, "r-a", ""},
		"regional with two zones too": {[]string{"r-a", "r-b"}, sql.Regional, "r-a", "r-b"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			primary, standby := controller.ZonesOf(compute.Region{Name: "r", Zones: test.zones}, test.availability)
			if primary != test.primary || standby != test.standby {
				t.Errorf("zones = %q, %q, want %q, %q", primary, standby, test.primary, test.standby)
			}
		})
	}
}

func sqlInstanceFlags(t *testing.T, b backend) {
	instance := b.sqlInstance("flagged", "31", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Settings.DatabaseFlags = []v1alpha1.SQLDatabaseFlag{{Name: "max_connections", Value: "200"}}
	})
	b.ready(instance)

	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Settings.DatabaseFlags = []v1alpha1.SQLDatabaseFlag{{Name: "log_connections", Value: "on"}, {Name: "timezone", Value: "UTC"}}
	})
	b.ready(instance)
	// The parameter CloudNativePG's admission set stays; the flag no longer asked goes.
	want := map[string]string{"log_connections": "on", "timezone": "UTC", "archive_mode": "on"}
	if got := b.cluster(instance).Spec.PostgresConfiguration.Parameters; !maps.Equal(got, want) {
		t.Errorf("parameters = %v, want %v", got, want)
	}

	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.DatabaseFlags = nil })
	b.ready(instance)
	want = map[string]string{"archive_mode": "on"}
	if got := b.cluster(instance).Spec.PostgresConfiguration.Parameters; !maps.Equal(got, want) {
		t.Errorf("parameters = %v after the flags were removed, want %v", got, want)
	}
}

// waitsFor waits until an instance reports, at its current generation, that it is not ready
// and still waits for what a message says.
func (b backend) waitsFor(instance *v1alpha1.SQLInstance, what string) {
	b.t.Helper()
	eventually(b.t, "the instance to wait for "+what, func() bool {
		condition := b.condition(instance)
		return condition != nil && condition.Status == metav1.ConditionFalse && strings.Contains(condition.Message, what)
	})
}

func (b backend) serverPods(instance *v1alpha1.SQLInstance) []corev1.Pod {
	b.t.Helper()
	pods := &corev1.PodList{}
	selector := client.MatchingLabels{cnpg.ClusterLabel: instance.Spec.BackendName, cnpg.PodRoleLabel: cnpg.PodRoleInstance}
	if err := b.env.Client.List(ctx, pods, client.InNamespace(netNamespace), selector); err != nil {
		b.t.Fatal(err)
	}
	return pods.Items
}

func (b backend) dataVolumes(instance *v1alpha1.SQLInstance) []corev1.PersistentVolumeClaim {
	b.t.Helper()
	claims := &corev1.PersistentVolumeClaimList{}
	selector := client.MatchingLabels{cnpg.ClusterLabel: instance.Spec.BackendName, cnpg.PVCRoleLabel: cnpg.PVCRoleData}
	if err := b.env.Client.List(ctx, claims, client.InNamespace(netNamespace), selector); err != nil {
		b.t.Fatal(err)
	}
	return claims.Items
}

// TestSQLSettingsChangesEndWhenTheClusterReportsThem changes the settings of one instance step
// by step while the simulated CloudNativePG is paused. CloudNativePG has no observed generation:
// a paused one keeps reporting the cluster healthy and fully ready, as the real one does for a
// moment after every change, so what the instance waits for is what the pods and the volumes
// show.
func TestSQLSettingsChangesEndWhenTheClusterReportsThem(t *testing.T) {
	t.Parallel()
	b := startSQL(t)
	instance := b.sqlInstance("tuned", "17", nil)
	b.ready(instance)
	if pods, claims := b.serverPods(instance), b.dataVolumes(instance); len(pods) != 1 || len(claims) != 1 {
		t.Fatalf("pods = %d, volumes = %d, want one of each", len(pods), len(claims))
	}

	t.Run("tier", func(t *testing.T) {
		b := backend{t: t, env: b.env}
		b.env.PauseCNPG(true)
		b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.Tier = "db-g1-small" })
		b.waitsFor(instance, "the database servers to run with the resources of the tier")
		memory := b.cluster(instance).Spec.Resources.Limits[corev1.ResourceMemory]
		if want := resource.NewQuantity(1745879040, resource.BinarySI); memory.Cmp(*want) != 0 {
			t.Errorf("memory limit = %s, want the tier's %s", memory.String(), want.String())
		}
		b.env.PauseCNPG(false)
		b.ready(instance)
		container := b.serverPods(instance)[0].Spec.Containers[0]
		if got := container.Resources.Limits[corev1.ResourceMemory]; got.Cmp(memory) != 0 {
			t.Errorf("the server runs with %s of memory, want %s", got.String(), memory.String())
		}
	})

	t.Run("disk", func(t *testing.T) {
		b := backend{t: t, env: b.env}
		b.env.PauseCNPG(true)
		b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.DataDiskSizeGB = 20 })
		b.waitsFor(instance, "the volumes of the database servers to grow")
		if got := b.cluster(instance).Spec.StorageConfiguration.Size; got != "20Gi" {
			t.Errorf("storage size = %q, want 20Gi", got)
		}
		b.env.PauseCNPG(false)
		b.ready(instance)
		capacity := b.dataVolumes(instance)[0].Status.Capacity[corev1.ResourceStorage]
		if want := resource.MustParse("20Gi"); capacity.Cmp(want) != 0 {
			t.Errorf("the volume holds %s, want %s", capacity.String(), want.String())
		}
	})

	t.Run("regional", func(t *testing.T) {
		b := backend{t: t, env: b.env}
		b.env.PauseCNPG(true)
		b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.AvailabilityType = string(sql.Regional) })
		b.waitsFor(instance, "the database servers (1 of 2 ready)")
		b.env.PauseCNPG(false)
		b.ready(instance)
		cluster := b.cluster(instance)
		if cluster.Spec.Instances != 2 || len(b.serverPods(instance)) != 2 || len(b.dataVolumes(instance)) != 2 {
			t.Errorf("servers = %d, pods = %d, volumes = %d, want 2", cluster.Spec.Instances, len(b.serverPods(instance)), len(b.dataVolumes(instance)))
		}
		affinity := cluster.Spec.Affinity
		if affinity.PodAntiAffinityType != cnpg.PodAntiAffinityPreferred || affinity.TopologyKey != "kubernetes.io/hostname" {
			t.Errorf("affinity = %+v, want a preference for other hosts", affinity)
		}
		b.get(instance)
		if instance.Status.GCEZone != kubetest.Zone || instance.Status.SecondaryGCEZone == "" {
			t.Errorf("zones = %q, %q, want a primary and a standby", instance.Status.GCEZone, instance.Status.SecondaryGCEZone)
		}
	})

	t.Run("zonal again", func(t *testing.T) {
		b := backend{t: t, env: b.env}
		b.env.PauseCNPG(true)
		b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.AvailabilityType = string(sql.Zonal) })
		b.waitsFor(instance, "the database servers (2 of 1 running)")
		b.env.PauseCNPG(false)
		b.ready(instance)
		if cluster := b.cluster(instance); cluster.Spec.Instances != 1 || len(b.serverPods(instance)) != 1 || len(b.dataVolumes(instance)) != 1 {
			t.Errorf("servers = %d, pods = %d, volumes = %d, want 1", cluster.Spec.Instances, len(b.serverPods(instance)), len(b.dataVolumes(instance)))
		}
		if b.get(instance); instance.Status.SecondaryGCEZone != "" {
			t.Errorf("secondary zone = %q on a zonal instance", instance.Status.SecondaryGCEZone)
		}
	})

	t.Run("activation policy", func(t *testing.T) {
		b := backend{t: t, env: b.env}
		b.env.PauseCNPG(true)
		b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.ActivationPolicy = string(sql.Never) })
		b.waitsFor(instance, "the database cluster to stop")
		b.env.PauseCNPG(false)
		b.ready(instance)
		if pods, claims := b.serverPods(instance), b.dataVolumes(instance); len(pods) != 0 || len(claims) != 1 {
			t.Errorf("a stopped instance has %d pods and %d volumes, want none and its data", len(pods), len(claims))
		}

		b.env.PauseCNPG(true)
		b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.ActivationPolicy = string(sql.Always) })
		b.waitsFor(instance, "the database cluster to start")
		b.env.PauseCNPG(false)
		b.ready(instance)
		if pods := b.serverPods(instance); len(pods) != 1 {
			t.Errorf("a started instance has %d pods, want 1", len(pods))
		}
	})
}
