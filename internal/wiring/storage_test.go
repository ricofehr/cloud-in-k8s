package wiring_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cdi"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

// TestComputeBackend drives images, machine types, disk types and disks through the gateway,
// the stores and the reconcilers, against a simulated CDI.
func TestComputeBackend(t *testing.T) {
	env := kubetest.Start(t, kubetest.WithComputeBackend())
	env.StartVolumeSimulator(t)
	p := startPlatformOn(t, env, kubetest.ComputeTopology())
	admin := p.token(p.adminKey())
	p.createProject(admin, "project-a")
	projectAPI := computeAPI + "/projects/project-a"
	zoneAPI := projectAPI + "/zones/" + kubetest.Zone
	imagesAPI := computeAPI + "/projects/debian-cloud/global/images"
	family := "projects/debian-cloud/global/images/family/debian-12"

	guestKey := p.newAccountKey(admin, "project-a", "guest-reader")
	guest := p.token(guestKey)
	storageKey := p.newAccountKey(admin, "project-a", "storage-admin")
	p.want("bind the storage role", p.bind(admin, "roles/compute.storageAdmin", storageKey.ClientEmail), http.StatusOK, "")
	storage := p.token(storageKey)

	t.Run("images are public, read-only and imported ahead of use", func(t *testing.T) {
		deadlineReached := true
		for range 100 {
			newest := p.call(guest, http.MethodGet, imagesAPI+"/family/debian-12", nil)
			p.want("family read without any role", newest, http.StatusOK, "")
			if newest.body["name"] != "debian-12-v2" {
				t.Fatalf("family resolves to %v", newest.body["name"])
			}
			if newest.body["status"] == "READY" {
				deadlineReached = false
				break
			}
			if newest.body["status"] != "PENDING" {
				t.Fatalf("an image being imported is %v", newest.body["status"])
			}
			sleepBriefly()
		}
		if deadlineReached {
			t.Fatal("the image was never imported")
		}
		listed := p.call(guest, http.MethodGet, imagesAPI, nil)
		if items, _ := listed.body["items"].([]any); listed.status != http.StatusOK || len(items) != 2 {
			t.Errorf("images of debian-cloud: %d %v", listed.status, listed.body)
		}
		p.want("no credential", p.call("", http.MethodGet, imagesAPI, nil), http.StatusUnauthorized, "UNAUTHENTICATED")
		p.want("insert an image", p.call(admin, http.MethodPost, projectAPI+"/global/images", map[string]any{"name": "custom"}), http.StatusNotImplemented, "UNIMPLEMENTED")
		p.want("disks of an image project", p.call(guest, http.MethodGet, computeAPI+"/projects/debian-cloud/zones/"+kubetest.Zone+"/disks", nil), http.StatusForbidden, "PERMISSION_DENIED")
		p.want("machine types without a role", p.call(guest, http.MethodGet, zoneAPI+"/machineTypes", nil), http.StatusForbidden, "PERMISSION_DENIED")
	})

	t.Run("an image project id cannot be taken by a project", func(t *testing.T) {
		refused := p.call(admin, http.MethodPost, crmAPI+"/projects", map[string]any{"projectId": "debian-cloud"})
		p.want("project named like an image project", refused, http.StatusBadRequest, "INVALID_ARGUMENT")
	})

	t.Run("machine and disk types", func(t *testing.T) {
		machineTypes := p.call(storage, http.MethodGet, zoneAPI+"/machineTypes", nil)
		if items, _ := machineTypes.body["items"].([]any); machineTypes.status != http.StatusOK || len(items) != 2 {
			t.Errorf("machine types: %d %v", machineTypes.status, machineTypes.body)
		}
		diskTypes := p.call(storage, http.MethodGet, projectAPI+"/aggregated/diskTypes", nil)
		p.want("aggregated disk types", diskTypes, http.StatusOK, "")
	})

	t.Run("disk from an image, grown, labelled and deleted", func(t *testing.T) {
		p.want("network as storage admin", p.call(storage, http.MethodPost, projectAPI+"/global/networks", map[string]any{"name": "net-a"}), http.StatusForbidden, "PERMISSION_DENIED")
		p.finished(storage, p.call(storage, http.MethodPost, zoneAPI+"/disks",
			map[string]any{"name": "boot-1", "sourceImage": family, "type": "zones/" + kubetest.Zone + "/diskTypes/pd-ssd", "sizeGb": "10"}))
		boot := p.call(storage, http.MethodGet, zoneAPI+"/disks/boot-1", nil)
		sourceImage, _ := boot.body["sourceImage"].(string)
		if boot.body["status"] != "READY" || boot.body["sizeGb"] != "10" || !strings.HasSuffix(sourceImage, "/projects/debian-cloud/global/images/debian-12-v2") {
			t.Fatalf("disk from a family: %v", boot.body)
		}

		object := &v1alpha1.ComputeDisk{}
		namespace := v1alpha1.ProjectNamespace("project-a")
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: kubetest.Zone + ".boot-1"}, object); err != nil {
			t.Fatal(err)
		}
		volume, claim := &cdi.DataVolume{}, &corev1.PersistentVolumeClaim{}
		volumeKey := client.ObjectKey{Namespace: namespace, Name: object.Status.Volume}
		if err := env.Client.Get(ctx, volumeKey, volume); err != nil || volume.Spec.Source.PVC == nil || volume.Spec.Source.PVC.Namespace != kubetest.PlatformNamespace {
			t.Fatalf("the disk is not backed by a clone of its image: %+v, %v", volume.Spec.Source, err)
		}

		p.finished(storage, p.call(storage, http.MethodPost, zoneAPI+"/disks/boot-1/resize", map[string]any{"sizeGb": "20"}))
		if err := env.Client.Get(ctx, volumeKey, claim); err != nil {
			t.Fatal(err)
		}
		if capacity := claim.Status.Capacity[corev1.ResourceStorage]; capacity.Value() != 20<<30 {
			t.Errorf("after the resize the volume offers %s", capacity.String())
		}
		if grown := p.call(storage, http.MethodGet, zoneAPI+"/disks/boot-1", nil); grown.body["sizeGb"] != "20" {
			t.Errorf("resized disk: %v", grown.body)
		}

		fingerprint := p.call(storage, http.MethodGet, zoneAPI+"/disks/boot-1", nil).body["labelFingerprint"]
		p.finished(storage, p.call(storage, http.MethodPost, zoneAPI+"/disks/boot-1/setLabels",
			map[string]any{"labels": map[string]string{"env": "dev"}, "labelFingerprint": fingerprint}))
		stale := p.call(storage, http.MethodPost, zoneAPI+"/disks/boot-1/setLabels",
			map[string]any{"labels": map[string]string{"env": "prod"}, "labelFingerprint": fingerprint})
		if stale.status != http.StatusPreconditionFailed {
			t.Errorf("stale fingerprint: %d %v", stale.status, stale.body)
		}

		p.finished(storage, p.call(storage, http.MethodDelete, zoneAPI+"/disks/boot-1", nil))
		p.want("deleted disk", p.call(storage, http.MethodGet, zoneAPI+"/disks/boot-1", nil), http.StatusNotFound, "NOT_FOUND")
		volumes, claims := &cdi.DataVolumeList{}, &corev1.PersistentVolumeClaimList{}
		if err := env.Client.List(ctx, volumes, client.InNamespace(namespace)); err != nil || len(volumes.Items) != 0 {
			t.Errorf("volumes left once the delete operation is done: %d, %v", len(volumes.Items), err)
		}
		if err := env.Client.List(ctx, claims, client.InNamespace(namespace)); err != nil || len(claims.Items) != 0 {
			t.Errorf("claims left once the delete operation is done: %d, %v", len(claims.Items), err)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		p.finished(storage, p.call(storage, http.MethodPost, zoneAPI+"/disks", map[string]any{"name": "data-1"}))
		p.want("resize on a type that cannot grow", p.call(storage, http.MethodPost, zoneAPI+"/disks/data-1/resize", map[string]any{"sizeGb": 20}), http.StatusBadRequest, "INVALID_ARGUMENT")
		p.want("past the maximum", p.call(storage, http.MethodPost, zoneAPI+"/disks", map[string]any{"name": "huge-1", "sizeGb": 2000}), http.StatusBadRequest, "INVALID_ARGUMENT")
		p.want("from a snapshot", p.call(storage, http.MethodPost, zoneAPI+"/disks", map[string]any{"name": "snap-1", "sourceSnapshot": "global/snapshots/s"}), http.StatusNotImplemented, "UNIMPLEMENTED")

		started := p.call(storage, http.MethodPost, zoneAPI+"/disks", map[string]any{"name": "lost-1", "type": "pd-extreme"})
		p.want("insert on a storage class the cluster lacks", started, http.StatusOK, "")
		selfLink, _ := started.body["selfLink"].(string)
		path := strings.TrimPrefix(selfLink, p.url)
		failed := false
		for range 100 {
			polled := p.call(storage, http.MethodGet, path, nil)
			if polled.body["status"] == "DONE" {
				failed = polled.body["error"] != nil
				break
			}
			sleepBriefly()
		}
		if !failed {
			t.Fatal("the operation of a disk that cannot be provisioned must end with an error")
		}
		if lost := p.call(storage, http.MethodGet, zoneAPI+"/disks/lost-1", nil); lost.body["status"] != "FAILED" {
			t.Errorf("disk that cannot be provisioned: %v", lost.body)
		}
		p.finished(storage, p.call(storage, http.MethodDelete, zoneAPI+"/disks/lost-1", nil))
	})
}

func TestComputeWithoutComputeBackend(t *testing.T) {
	p := startPlatform(t)
	admin := p.token(p.adminKey())
	p.createProject(admin, "plain-project")
	zoneAPI := computeAPI + "/projects/plain-project/zones/" + kubetest.Zone
	for name, attempt := range map[string]response{
		"insert a disk":      p.call(admin, http.MethodPost, zoneAPI+"/disks", map[string]any{"name": "data-1"}),
		"list disks":         p.call(admin, http.MethodGet, zoneAPI+"/disks", nil),
		"list machine types": p.call(admin, http.MethodGet, zoneAPI+"/machineTypes", nil),
		"list disk types":    p.call(admin, http.MethodGet, zoneAPI+"/diskTypes", nil),
		"list images":        p.call(admin, http.MethodGet, computeAPI+"/projects/plain-project/global/images", nil),
	} {
		p.want(name, attempt, http.StatusNotImplemented, "UNIMPLEMENTED")
		detail, _ := attempt.body["error"].(map[string]any)
		if message, _ := detail["message"].(string); !strings.Contains(message, "no compute backend") {
			t.Errorf("%s: the answer must name the missing backend: %v", name, attempt.body)
		}
	}
}

func sleepBriefly() { time.Sleep(100 * time.Millisecond) }
