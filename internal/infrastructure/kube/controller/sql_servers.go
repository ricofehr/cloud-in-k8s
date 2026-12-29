package controller

import (
	"context"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// zonesOf says the zones an instance reports: its primary's, and for a regional instance its
// standby's. The servers are placed by the scheduler, which only prefers other hosts and zones,
// so the zones are the region's first two, the standby's the same as the primary's in a region
// that has a single one.
func zonesOf(region compute.Region, availability sql.Availability) (primary, standby string) {
	if len(region.Zones) == 0 {
		return "", ""
	}
	primary = region.Zones[0]
	if availability != sql.Regional {
		return primary, ""
	}
	if len(region.Zones) > 1 {
		return primary, region.Zones[1]
	}
	return primary, primary
}

// serversWait says what the servers of a running Cluster still have to do before they run as
// the instance asks, empty once they do.
//
// CloudNativePG reports no observed generation: right after a change of the spec its status
// still describes the previous one, healthy and fully ready. So the change is read where it
// lands: the pods that run, which are replaced to take other resources, added or removed to take
// another count, and restarted one after the other; and the volumes, whose capacity grows once
// the storage is expanded. What a change leaves no trace of, a flag that PostgreSQL reloads,
// is only ever waited for until the Cluster has taken it and is healthy again.
func (r *SQLInstanceReconciler) serversWait(ctx context.Context, instance *v1alpha1.SQLInstance, cluster *cnpg.Cluster) (string, error) {
	pods := &corev1.PodList{}
	err := r.APIReader.List(ctx, pods, client.InNamespace(cluster.Namespace),
		client.MatchingLabels{cnpg.ClusterLabel: cluster.Name, cnpg.PodRoleLabel: cnpg.PodRoleInstance})
	if err != nil {
		return "", err
	}
	if waitingFor := podsWait(r.restartValue(instance, cluster), cluster, pods.Items); waitingFor != "" {
		return waitingFor, nil
	}
	claims := &corev1.PersistentVolumeClaimList{}
	err = r.APIReader.List(ctx, claims, client.InNamespace(cluster.Namespace),
		client.MatchingLabels{cnpg.ClusterLabel: cluster.Name, cnpg.PVCRoleLabel: cnpg.PVCRoleData})
	if err != nil {
		return "", err
	}
	return volumesWait(cluster, claims.Items)
}

// podsWait says what the pods of a Cluster still have to do: be as many as the Cluster has
// servers, run with its resources, and carry the restart the instance asked for, when it asked.
func podsWait(restart string, cluster *cnpg.Cluster, pods []corev1.Pod) string {
	if len(pods) != cluster.Spec.Instances {
		return fmt.Sprintf("the database servers (%d of %d running)", len(pods), cluster.Spec.Instances)
	}
	if slices.ContainsFunc(pods, func(pod corev1.Pod) bool { return !runsWith(pod, cluster.Spec.Resources) }) {
		return "the database servers to run with the resources of the tier"
	}
	if restart == "" {
		return ""
	}
	if slices.ContainsFunc(pods, func(pod corev1.Pod) bool { return pod.Annotations[cnpg.RestartAnnotation] != restart }) {
		return "the database servers to restart"
	}
	return ""
}

// runsWith tells whether the PostgreSQL container of a pod runs with the given resources.
func runsWith(pod corev1.Pod, resources corev1.ResourceRequirements) bool {
	index := slices.IndexFunc(pod.Spec.Containers, func(container corev1.Container) bool { return container.Name == cnpg.PostgresContainer })
	return index >= 0 && equality.Semantic.DeepEqual(pod.Spec.Containers[index].Resources, resources)
}

// volumesWait says whether the data volumes of a Cluster are as large as it asks. A volume
// reports the capacity it has, which is the old one until its expansion is done.
func volumesWait(cluster *cnpg.Cluster, claims []corev1.PersistentVolumeClaim) (string, error) {
	want, err := resource.ParseQuantity(cluster.Spec.StorageConfiguration.Size)
	if err != nil {
		return "", failf("the storage size %q of the database cluster is not a quantity", cluster.Spec.StorageConfiguration.Size)
	}
	for i := range claims {
		if capacity := claims[i].Status.Capacity[corev1.ResourceStorage]; capacity.Cmp(want) < 0 {
			return "the volumes of the database servers to grow", nil
		}
	}
	return "", nil
}
