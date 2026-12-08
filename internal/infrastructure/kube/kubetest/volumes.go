package kubetest

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cdi"
)

const (
	// MissingStorageClass is a storage class the simulated cluster does not have: a volume
	// asking for it is never provisioned.
	MissingStorageClass = "missing"
	// ExpandableStorageClass is a storage class of the simulated cluster.
	ExpandableStorageClass = "expandable"
	// CorruptImageMarker, in the URL of an image, makes the simulated download deliver a
	// content that does not match the checksum.
	CorruptImageMarker = "corrupt"

	imageChecksum = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
)

// Catalog returns the catalogue tests run with: a compute backend, two machine types, a disk
// type on the default storage class that cannot grow, one that can, one on a storage class the
// cluster lacks, and two images of one family.
func Catalog() compute.Catalog {
	image := func(name string) compute.Image {
		return compute.Image{
			Project: "debian-cloud", Name: name, Family: "debian-12", Description: "test image", Architecture: compute.ArchitectureX86,
			SizeGB: 3, URL: "https://images.example.test/" + name + ".qcow2", Checksum: imageChecksum,
		}
	}
	return compute.Catalog{
		Enabled: true,
		MachineTypes: []compute.MachineType{
			{Name: "e2-micro", Description: "micro", CPUs: 2, MemoryMB: 1024, SharedCPU: true},
			{Name: "e2-small", Description: "small", CPUs: 2, MemoryMB: 2048, SharedCPU: true},
		},
		DiskTypes: []compute.DiskType{
			{Name: "pd-standard", Description: "standard"},
			{Name: "pd-ssd", Description: "ssd", StorageClass: ExpandableStorageClass, Expandable: true},
			{Name: "pd-extreme", Description: "on a storage class the cluster lacks", StorageClass: MissingStorageClass},
		},
		Images: []compute.Image{image("debian-12-v1"), image("debian-12-v2")},
	}
}

// StartVolumeSimulator plays the part of CDI and of the storage of the cluster, which the test
// API server lacks: it gives every DataVolume its claim and reports it populated, and lets a
// claim reach the size it asks for. It copies no data. It needs WithComputeBackend.
func (e *Env) StartVolumeSimulator(t testing.TB) {
	t.Helper()
	// The API server only lets a claim grow on a storage class that allows it.
	expansion := true
	expandable := &storagev1.StorageClass{
		ObjectMeta: metav1.ObjectMeta{Name: ExpandableStorageClass}, Provisioner: "test.cloudk8s.dev/simulated", AllowVolumeExpansion: &expansion,
	}
	if err := e.Client.Create(context.Background(), expandable); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(simulatorInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !e.simulatorPaused.Load() {
					e.simulateVolumes(ctx)
				}
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
}

// volumeFailure says why the simulated CDI cannot populate a volume; empty when it can.
func volumeFailure(volume *cdi.DataVolume) string {
	storage, source := volume.Spec.Storage, volume.Spec.Source
	switch {
	case storage != nil && storage.StorageClassName != nil && *storage.StorageClassName == MissingStorageClass:
		return `storageclass.storage.k8s.io "` + MissingStorageClass + `" not found`
	case source != nil && source.HTTP != nil && strings.Contains(source.HTTP.URL, CorruptImageMarker):
		return "checksum mismatch: the downloaded content does not match " + source.HTTP.Checksum
	}
	return ""
}

// simulateVolumes makes one pass over the DataVolumes and their claims. Errors are left for
// the next pass: they come from racing with the reconcilers, or from the test ending.
func (e *Env) simulateVolumes(ctx context.Context) {
	volumes := &cdi.DataVolumeList{}
	_ = e.Client.List(ctx, volumes)
	for i := range volumes.Items {
		volume := &volumes.Items[i]
		if !volume.DeletionTimestamp.IsZero() || volume.Spec.Storage == nil {
			continue
		}
		if failure := volumeFailure(volume); failure != "" {
			if volume.Status.RestartCount == 0 {
				volume.Status.RestartCount = 3
				volume.Status.Conditions = []cdi.Condition{{Type: cdi.ConditionRunning, Status: corev1.ConditionFalse, Reason: "Error", Message: failure}}
				_ = e.Client.Status().Update(ctx, volume)
			}
			continue
		}
		claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: volume.Namespace, Name: volume.Name}}
		err := e.Client.Get(ctx, client.ObjectKeyFromObject(claim), claim)
		if apierrors.IsNotFound(err) {
			claim.Spec = corev1.PersistentVolumeClaimSpec{
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				StorageClassName: volume.Spec.Storage.StorageClassName,
				Resources:        volume.Spec.Storage.Resources,
			}
			// The owner reference is how CDI ties a claim to its DataVolume, and what removes
			// the claim with it.
			if controllerutil.SetControllerReference(volume, claim, e.Scheme) != nil || e.Client.Create(ctx, claim) != nil {
				continue
			}
		} else if err != nil {
			continue
		}
		if volume.Status.Phase != cdi.PhaseSucceeded {
			volume.Status.Phase, volume.Status.ClaimName = cdi.PhaseSucceeded, claim.Name
			_ = e.Client.Status().Update(ctx, volume)
		}
	}
	e.simulateClaims(ctx)
}

// simulateClaims lets every claim reach the size it asks for, and removes the claims whose
// DataVolume is gone, as the garbage collector of a cluster does.
func (e *Env) simulateClaims(ctx context.Context) {
	claims := &corev1.PersistentVolumeClaimList{}
	_ = e.Client.List(ctx, claims)
	for i := range claims.Items {
		claim := &claims.Items[i]
		owner := metav1.GetControllerOf(claim)
		if owner == nil || owner.Kind != "DataVolume" {
			continue
		}
		volume := &cdi.DataVolume{}
		err := e.Client.Get(ctx, client.ObjectKey{Namespace: claim.Namespace, Name: owner.Name}, volume)
		if apierrors.IsNotFound(err) || err == nil && volume.UID != owner.UID {
			if controllerutil.RemoveFinalizer(claim, "kubernetes.io/pvc-protection") {
				_ = e.Client.Update(ctx, claim)
			}
			_ = e.Client.Delete(ctx, claim)
			continue
		}
		requested, capacity := claim.Spec.Resources.Requests[corev1.ResourceStorage], claim.Status.Capacity[corev1.ResourceStorage]
		if capacity.Cmp(requested) != 0 {
			claim.Status.Phase = corev1.ClaimBound
			claim.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: requested}
			_ = e.Client.Status().Update(ctx, claim)
		}
	}
}
