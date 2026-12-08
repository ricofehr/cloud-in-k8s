package controller_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cdi"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/controller"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

// startStorage starts a test API server with the CDI kind, the simulated CDI and the
// reconcilers of the compute backend. prepare runs before the reconcilers start.
func startStorage(t *testing.T, topology compute.Topology, prepare func(*kubetest.Env)) backend {
	t.Helper()
	env := kubetest.Start(t, kubetest.WithComputeBackend())
	if prepare != nil {
		prepare(env)
	}
	env.StartVolumeSimulator(t)
	env.StartControllers(t, topology)
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: netNamespace}}); err != nil {
		t.Fatal(err)
	}
	return backend{t: t, env: env}
}

func imageVolume(image compute.Image) *cdi.DataVolume {
	return &cdi.DataVolume{ObjectMeta: metav1.ObjectMeta{
		Namespace: kubetest.PlatformNamespace, Name: cdi.ImageVolumeName(image.Project, image.Name, image.Checksum),
	}}
}

func (b backend) imageStatus(image compute.Image) string {
	b.t.Helper()
	status, err := (&store.Images{Client: b.env.Client, Namespace: kubetest.PlatformNamespace}).Status(ctx, image)
	if err != nil {
		b.t.Fatal(err)
	}
	return status
}

func (b backend) disk(name, diskType string, sizeGB int64, image *compute.Image) *v1alpha1.ComputeDisk {
	b.t.Helper()
	disk := &v1alpha1.ComputeDisk{
		ObjectMeta: metav1.ObjectMeta{Name: kubetest.Zone + "." + name},
		Spec:       v1alpha1.ComputeDiskSpec{ID: "7", Name: name, Zone: kubetest.Zone, SizeGB: sizeGB, Type: diskType},
	}
	if image != nil {
		disk.Spec.SourceImage = &v1alpha1.DiskSourceImage{Project: image.Project, Name: image.Name, ID: uintString(image.ID())}
	}
	b.create(disk)
	return disk
}

func uintString(value uint64) string { return strconv.FormatUint(value, 10) }

func gib(size int64) resource.Quantity { return *resource.NewQuantity(size<<30, resource.BinarySI) }

func (b backend) volumeOf(disk *v1alpha1.ComputeDisk) (*cdi.DataVolume, *corev1.PersistentVolumeClaim) {
	b.t.Helper()
	key := metav1.ObjectMeta{Namespace: netNamespace, Name: backendName(disk)}
	volume, claim := &cdi.DataVolume{ObjectMeta: key}, &corev1.PersistentVolumeClaim{ObjectMeta: key}
	if !b.get(volume) || !b.get(claim) {
		b.t.Fatalf("disk %s has no volume or no claim", disk.Name)
	}
	return volume, claim
}

func TestImageImport(t *testing.T) {
	topology := kubetest.ComputeTopology()
	corrupt := topology.Catalog.Images[0]
	corrupt.Name, corrupt.URL = "debian-12-broken", "https://images.example.test/"+kubetest.CorruptImageMarker+".qcow2"
	topology.Catalog.Images = append(topology.Catalog.Images, corrupt)
	first, shadowed := topology.Catalog.Images[0], topology.Catalog.Images[1]

	removed := &cdi.DataVolume{ObjectMeta: metav1.ObjectMeta{
		Namespace: kubetest.PlatformNamespace, Name: "cloud-image-000000000000", Labels: map[string]string{cdi.PlatformImageLabel: "true"},
	}}
	// A volume of an image that left the catalogue while a disk is still being filled from it:
	// the simulated CDI leaves a volume without storage alone, so the copy never finishes.
	inUse := &cdi.DataVolume{ObjectMeta: metav1.ObjectMeta{
		Namespace: kubetest.PlatformNamespace, Name: "cloud-image-111111111111", Labels: map[string]string{cdi.PlatformImageLabel: "true"},
	}}
	copying := &cdi.DataVolume{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "copy-in-progress"},
		Spec:       cdi.DataVolumeSpec{Source: &cdi.Source{PVC: &cdi.SourcePVC{Namespace: kubetest.PlatformNamespace, Name: inUse.Name}}},
	}
	foreign := imageVolume(shadowed)
	foreign.Spec.Source = &cdi.Source{Blank: &cdi.SourceBlank{}}
	unrelated := &cdi.DataVolume{ObjectMeta: metav1.ObjectMeta{Namespace: kubetest.PlatformNamespace, Name: "someone-elses"}}
	// A volume of the platform that downloads without checking: what a CDI too old to know the
	// checksum field would have been given.
	unverified := topology.Catalog.Images[0]
	unverified.Name = "debian-12-unverified"
	topology.Catalog.Images = append(topology.Catalog.Images, unverified)
	unchecked := imageVolume(unverified)
	unchecked.Labels = map[string]string{cdi.PlatformImageLabel: "true"}
	unchecked.Spec = cdi.DataVolumeSpec{Source: &cdi.Source{HTTP: &cdi.SourceHTTP{URL: unverified.URL}}, Storage: &cdi.Storage{
		Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: gib(3)}},
	}}
	b := startStorage(t, topology, func(env *kubetest.Env) {
		for _, volume := range []*cdi.DataVolume{removed, foreign, unrelated, unchecked, inUse, copying} {
			if err := env.Client.Create(ctx, volume); err != nil {
				t.Fatal(err)
			}
		}
	})

	eventually(t, "the first image to be imported", func() bool { return b.imageStatus(first) == compute.StatusReady })
	imported := imageVolume(first)
	if !b.get(imported) {
		t.Fatal("the image has no volume")
	}
	source, storage := imported.Spec.Source, imported.Spec.Storage
	if source == nil || source.HTTP == nil || source.HTTP.URL != first.URL || source.HTTP.Checksum != first.Checksum {
		t.Errorf("the image is not downloaded from its URL against its checksum: %+v", source)
	}
	if size := storage.Resources.Requests[corev1.ResourceStorage]; size.Cmp(gib(first.SizeGB)) != 0 || storage.StorageClassName != nil {
		t.Errorf("image volume storage: %+v", storage)
	}
	if imported.Annotations[cdi.ImmediateBindingAnnotation] != "true" || imported.Annotations[cdi.ImageNameAnnotation] != first.Name ||
		imported.Annotations[cdi.ImageProjectAnnotation] != first.Project {
		t.Errorf("image volume annotations: %v", imported.Annotations)
	}

	eventually(t, "a volume of an image that left the catalogue to be removed", func() bool { return b.gone(removed) })
	eventually(t, "the corrupt image to be reported", func() bool { return b.imageStatus(corrupt) == compute.StatusFailed })
	eventually(t, "the unchecked volume to be populated", func() bool {
		return b.get(unchecked) && unchecked.Status.Phase == cdi.PhaseSucceeded
	})
	if status := b.imageStatus(unverified); status != compute.StatusFailed {
		t.Errorf("an image downloaded without a checksum check is %s, want FAILED", status)
	}
	if status := b.imageStatus(shadowed); status != compute.StatusPending {
		t.Errorf("an image whose volume name is taken by a foreign object is %s, want PENDING", status)
	}
	if !b.get(foreign) || foreign.Spec.Source.Blank == nil || foreign.Labels[cdi.PlatformImageLabel] != "" {
		t.Errorf("the foreign volume must be left untouched: %+v", foreign)
	}
	if !b.get(unrelated) {
		t.Error("a volume the platform did not make was deleted")
	}

	if !b.get(inUse) {
		t.Fatal("the volume of an image that left the catalogue was deleted while a disk was still being filled from it")
	}
	if err := b.env.Client.Delete(ctx, copying); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the volume to be removed once nothing is filled from it", func() bool { return b.gone(inUse) })

	if err := b.env.Client.Delete(ctx, imported); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a deleted image volume to be created again", func() bool {
		again := imageVolume(first)
		return b.get(again) && again.UID != imported.UID
	})
}

func TestImageVolumeNameFollowsContent(t *testing.T) {
	image := kubetest.Catalog().Images[0]
	name := cdi.ImageVolumeName(image.Project, image.Name, image.Checksum)
	if other := cdi.ImageVolumeName(image.Project, image.Name, strings.Replace(image.Checksum, "0", "1", 1)); other == name {
		t.Error("another checksum keeps the same volume name: the new content would never be imported")
	}
	if !strings.HasPrefix(name, "cloud-image-") || len(name) != len("cloud-image-")+12 {
		t.Errorf("volume name %q", name)
	}
}

func TestDiskProvisioning(t *testing.T) {
	topology := kubetest.ComputeTopology()
	image := topology.Catalog.Images[1]
	b := startStorage(t, topology, nil)

	t.Run("blank disk", func(t *testing.T) {
		disk := b.disk("data-1", "pd-standard", 10, nil)
		b.ready(disk)
		volume, claim := b.volumeOf(disk)
		if disk.Status.Volume != claim.Name || volume.Spec.Source == nil || volume.Spec.Source.Blank == nil {
			t.Errorf("blank disk: status %+v, source %+v", disk.Status, volume.Spec.Source)
		}
		if size := volume.Spec.Storage.Resources.Requests[corev1.ResourceStorage]; size.Cmp(gib(10)) != 0 || volume.Spec.Storage.StorageClassName != nil {
			t.Errorf("volume storage: %+v", volume.Spec.Storage)
		}
		if volume.Labels[ownerUID] != string(disk.UID) || volume.Labels[v1alpha1.ProjectIDLabel] != netProject ||
			volume.Annotations[cdi.ImmediateBindingAnnotation] != "true" || !metav1.IsControlledBy(volume, disk) {
			t.Errorf("volume ownership: labels %v, annotations %v, owners %v", volume.Labels, volume.Annotations, volume.OwnerReferences)
		}
	})

	t.Run("disk from an image", func(t *testing.T) {
		disk := b.disk("boot-1", "pd-ssd", 20, &image)
		b.ready(disk)
		volume, _ := b.volumeOf(disk)
		source := volume.Spec.Source
		if source == nil || source.PVC == nil || source.PVC.Namespace != kubetest.PlatformNamespace ||
			source.PVC.Name != cdi.ImageVolumeName(image.Project, image.Name, image.Checksum) {
			t.Errorf("the disk is not cloned from the volume of its image: %+v", source)
		}
		if class := volume.Spec.Storage.StorageClassName; class == nil || *class != kubetest.ExpandableStorageClass {
			t.Errorf("the volume does not use the storage class of its disk type: %v", class)
		}
	})

	t.Run("a disk outlives its image", func(t *testing.T) {
		disk := b.disk("keep-1", "pd-standard", 10, &image)
		b.ready(disk)
		volume, _ := b.volumeOf(disk)
		// A reconciler of an installation whose catalogue no longer names the image.
		without := topology.Catalog
		without.Images = nil
		later := &controller.DiskReconciler{Client: b.env.Client, Catalog: without, PlatformNamespace: kubetest.PlatformNamespace}
		if _, err := later.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(disk)}); err != nil {
			t.Fatal(err)
		}
		condition := b.condition(disk)
		if condition == nil || condition.Status != metav1.ConditionTrue || disk.Status.Volume == "" {
			t.Errorf("a disk whose image left the catalogue must stay ready: %+v", condition)
		}
		if kept, _ := b.volumeOf(disk); kept.UID != volume.UID {
			t.Error("the volume of the disk was replaced")
		}
	})

	t.Run("resize", func(t *testing.T) {
		disk := b.disk("grow-1", "pd-ssd", 10, nil)
		b.ready(disk)
		volume, _ := b.volumeOf(disk)
		disk.Spec.SizeGB = 30
		if err := b.env.Client.Update(ctx, disk); err != nil {
			t.Fatal(err)
		}
		b.ready(disk)
		grown, claim := b.volumeOf(disk)
		requested, capacity := claim.Spec.Resources.Requests[corev1.ResourceStorage], claim.Status.Capacity[corev1.ResourceStorage]
		if requested.Cmp(gib(30)) != 0 || capacity.Cmp(gib(30)) != 0 {
			t.Errorf("claim after the resize: requested %s, capacity %s", requested.String(), capacity.String())
		}
		if grown.UID != volume.UID || grown.Generation != volume.Generation {
			t.Error("the resize replaced or rewrote the volume instead of growing its claim")
		}
	})

	t.Run("a disk cannot shrink", func(t *testing.T) {
		disk := b.disk("shrink-1", "pd-ssd", 10, nil)
		b.ready(disk)
		disk.Spec.SizeGB = 5
		if err := b.env.Client.Update(ctx, disk); err == nil || !strings.Contains(err.Error(), "cannot shrink") {
			t.Errorf("shrinking the stored disk: %v", err)
		}
	})

	t.Run("storage class missing from the cluster", func(t *testing.T) {
		disk := b.disk("lost-1", "pd-extreme", 10, nil)
		if message := b.failed(disk, v1alpha1.ReasonBackendFailed); !strings.Contains(message, kubetest.MissingStorageClass) {
			t.Errorf("failure message: %s", message)
		}
		if disk.Status.Volume != "" {
			t.Errorf("a disk that was never provisioned names a volume: %s", disk.Status.Volume)
		}
		if err := b.env.Client.Delete(ctx, disk); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the failed disk to go", func() bool { return b.gone(disk) })
	})

	t.Run("image that left the catalogue", func(t *testing.T) {
		stale := image
		stale.Checksum = strings.Replace(image.Checksum, "0", "1", 1)
		disk := b.disk("old-1", "pd-standard", 10, &stale)
		if message := b.failed(disk, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "no longer in the catalogue") {
			t.Errorf("failure message: %s", message)
		}
	})

	t.Run("disk type that left the configuration", func(t *testing.T) {
		disk := b.disk("odd-1", "pd-gone", 10, nil)
		if message := b.failed(disk, v1alpha1.ReasonBackendFailed); !strings.Contains(message, "pd-gone") {
			t.Errorf("failure message: %s", message)
		}
	})
}

func TestDiskDeletionRemovesItsVolume(t *testing.T) {
	b := startStorage(t, kubetest.ComputeTopology(), nil)
	disk := b.disk("data-1", "pd-standard", 10, nil)
	b.ready(disk)
	volume, claim := b.volumeOf(disk)

	b.env.PauseSimulator()
	// A pass of the simulator that had already started when it was paused still runs to its end.
	time.Sleep(time.Second)
	if err := b.env.Client.Delete(ctx, disk); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the volume to go", func() bool { return b.gone(volume) })
	if !b.get(claim) || b.gone(disk) {
		t.Fatal("the disk must outlive its claim: a finished delete operation means nothing is left")
	}
	b.env.ResumeSimulator()
	eventually(t, "the disk to go", func() bool { return b.gone(disk) })
	if !b.gone(claim) {
		t.Error("the disk is gone and its claim is still there")
	}
}

func TestDiskVolumesAreNeverAdopted(t *testing.T) {
	topology := kubetest.ComputeTopology()
	stale := topology.Catalog.Images[0]
	stale.Checksum = strings.Replace(stale.Checksum, "0", "1", 1)
	b := startStorage(t, topology, nil)
	// The disk names an image the catalogue does not hold, so its UID, and so the name of its
	// volume, is known while nothing has been created for it yet.
	disk := b.disk("boot-1", "pd-standard", 10, &stale)
	b.failed(disk, v1alpha1.ReasonBackendFailed)
	foreign := &cdi.DataVolume{
		ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: backendName(disk)},
		Spec: cdi.DataVolumeSpec{Source: &cdi.Source{Blank: &cdi.SourceBlank{}}, Storage: &cdi.Storage{
			Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: gib(1)}},
		}},
	}
	if err := b.env.Client.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	// Nothing ties the foreign volume to the disk, so nothing wakes the reconciler up before
	// its next look at a failed disk: touching the disk does.
	if !b.get(disk) {
		t.Fatal("the disk is gone")
	}
	disk.Annotations = map[string]string{"test.cloudk8s.dev/touched": "true"}
	if err := b.env.Client.Update(ctx, disk); err != nil {
		t.Fatal(err)
	}
	if message := b.failed(disk, v1alpha1.ReasonBackendConflict); !strings.Contains(message, foreign.Name) {
		t.Errorf("conflict message: %s", message)
	}
	foreignClaim := &corev1.PersistentVolumeClaim{ObjectMeta: foreign.ObjectMeta}
	eventually(t, "the foreign volume to get its claim", func() bool { return b.get(foreignClaim) })

	if err := b.env.Client.Delete(ctx, disk); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the disk to go", func() bool { return b.gone(disk) })
	if !b.get(foreign) || foreign.Labels[ownerUID] != "" || !b.get(foreignClaim) {
		t.Error("deleting the disk must leave a volume that was not made for it, and its claim, untouched")
	}
	if size := foreignClaim.Spec.Resources.Requests[corev1.ResourceStorage]; size.Cmp(gib(1)) != 0 {
		t.Errorf("the foreign claim was resized to %s", size.String())
	}
}

func TestComputeBackendMissingFromTheCluster(t *testing.T) {
	env := kubetest.Start(t)
	_, err := controller.NewManager(env.Config, controller.Options{
		Scheme: env.Scheme, Namespace: kubetest.PlatformNamespace, AllowDuplicateNames: true, Topology: kubetest.ComputeTopology(),
	})
	if err == nil || !strings.Contains(err.Error(), "compute backend") || !strings.Contains(err.Error(), "DataVolume") {
		t.Errorf("a manager told to use a backend the cluster lacks: %v", err)
	}
}
