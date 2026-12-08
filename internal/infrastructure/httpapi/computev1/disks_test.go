package computev1_test

import (
	"net/http"
	"strings"
	"testing"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

const (
	zoneName     = "us-central1-a"
	zone         = project + "/zones/" + zoneName
	imageProject = "/v1/projects/debian-cloud"
	imageBase    = "https://cloud.example.test/compute/v1/projects/debian-cloud"
	testChecksum = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
)

func testCatalog() domain.Catalog {
	image := func(project, name, family string) domain.Image {
		return domain.Image{
			Project: project, Name: name, Family: family, Description: "test image", Architecture: domain.ArchitectureX86,
			SizeGB: 3, URL: "https://images.example.test/" + name, Checksum: testChecksum,
		}
	}
	return domain.Catalog{
		Enabled: true,
		MachineTypes: []domain.MachineType{
			{Name: "e2-small", Description: "small", CPUs: 2, MemoryMB: 2048, SharedCPU: true},
			{Name: "e2-micro", Description: "micro", CPUs: 2, MemoryMB: 1024, SharedCPU: true},
		},
		DiskTypes: []domain.DiskType{{Name: "pd-standard"}, {Name: "pd-ssd", StorageClass: "fast", Expandable: true}},
		Images: []domain.Image{
			image("debian-cloud", "debian-12-v1", "debian-12"), image("debian-cloud", "debian-12-v2", "debian-12"),
			image("ubuntu-os-cloud", "ubuntu-2404-v1", "ubuntu-2404-lts-amd64"),
		},
	}
}

func (h *harness) provision(name string) {
	h.disks.Reconcile("demo-project", zoneName, name, func(d *domain.Disk) { d.Volume = "cloud-0123456789ab" })
}

func TestImages(t *testing.T) {
	h := newHarness(t)
	h.images["debian-12-v1"] = domain.StatusPending

	listed := h.call(stranger, http.MethodGet, imageProject+"/global/images", "")
	h.want("list images without any role", listed, http.StatusOK, "")
	if items := listed.items(); len(items) != 2 || listed.body["kind"] != "compute#imageList" {
		t.Fatalf("images of debian-cloud: %v", listed.body)
	}
	first := listed.items()[0].(map[string]any)
	if first["name"] != "debian-12-v1" || first["status"] != "PENDING" || first["family"] != "debian-12" ||
		first["diskSizeGb"] != "3" || first["selfLink"] != imageBase+"/global/images/debian-12-v1" || first["kind"] != "compute#image" {
		t.Errorf("image: %v", first)
	}

	got := h.call(stranger, http.MethodGet, imageProject+"/global/images/debian-12-v2", "")
	h.want("get an image", got, http.StatusOK, "")
	if got.str("status") != "READY" || got.str("architecture") != "X86_64" || got.str("id") == "" {
		t.Errorf("image: %v", got.body)
	}
	again := h.call(stranger, http.MethodGet, imageProject+"/global/images/debian-12-v2", "")
	if again.str("id") != got.str("id") {
		t.Error("the id of an image changes between calls")
	}
	fromFamily := h.call(stranger, http.MethodGet, imageProject+"/global/images/family/debian-12", "")
	if fromFamily.status != http.StatusOK || fromFamily.str("name") != "debian-12-v2" {
		t.Errorf("family: %d %v", fromFamily.status, fromFamily.body)
	}

	h.want("image the catalogue does not name", h.call(owner, http.MethodGet, imageProject+"/global/images/debian-11", ""), http.StatusNotFound, "notFound")
	h.want("unknown family", h.call(owner, http.MethodGet, imageProject+"/global/images/family/debian-11", ""), http.StatusNotFound, "notFound")
	h.want("insert an image", h.call(owner, http.MethodPost, project+"/global/images", `{"name":"custom"}`), http.StatusNotImplemented, "notImplemented")
	h.want("delete an image", h.call(owner, http.MethodDelete, imageProject+"/global/images/debian-12-v1", ""), http.StatusNotImplemented, "notImplemented")
	own := h.call(viewer, http.MethodGet, project+"/global/images", "")
	if own.status != http.StatusOK || len(own.items()) != 0 {
		t.Errorf("images of an ordinary project: %d %v", own.status, own.body)
	}
	h.want("images of an ordinary project without permission", h.call(stranger, http.MethodGet, project+"/global/images", ""), http.StatusForbidden, "forbidden")
	h.want("networks of an image project", h.call(stranger, http.MethodGet, imageProject+"/global/networks", ""), http.StatusForbidden, "forbidden")
	h.want("disks of an image project", h.call(stranger, http.MethodGet, imageProject+"/zones/"+zoneName+"/disks", ""), http.StatusForbidden, "forbidden")
}

func TestMachineAndDiskTypes(t *testing.T) {
	h := newHarness(t)
	listed := h.call(viewer, http.MethodGet, zone+"/machineTypes", "")
	h.want("list machine types", listed, http.StatusOK, "")
	if items := listed.items(); len(items) != 2 || items[0].(map[string]any)["name"] != "e2-micro" || listed.body["kind"] != "compute#machineTypeList" {
		t.Errorf("machine types: %v", listed.body)
	}
	small := h.call(viewer, http.MethodGet, zone+"/machineTypes/e2-small", "")
	if small.body["guestCpus"] != float64(2) || small.body["memoryMb"] != float64(2048) || small.body["isSharedCpu"] != true ||
		small.str("zone") != zoneName || small.str("selfLink") != base+"/zones/"+zoneName+"/machineTypes/e2-small" {
		t.Errorf("e2-small: %v", small.body)
	}
	diskTypes := h.call(viewer, http.MethodGet, zone+"/diskTypes", "")
	if items := diskTypes.items(); diskTypes.status != http.StatusOK || len(items) != 2 || items[0].(map[string]any)["name"] != "pd-ssd" {
		t.Errorf("disk types: %d %v", diskTypes.status, diskTypes.body)
	}
	standard := h.call(viewer, http.MethodGet, zone+"/diskTypes/pd-standard", "")
	if standard.str("validDiskSize") != "1GB-100GB" || standard.str("defaultDiskSizeGb") != "10" || standard.str("zone") != base+"/zones/"+zoneName {
		t.Errorf("pd-standard: %v", standard.body)
	}

	h.want("unknown machine type", h.call(viewer, http.MethodGet, zone+"/machineTypes/n2-standard-64", ""), http.StatusNotFound, "notFound")
	h.want("unmapped disk type", h.call(viewer, http.MethodGet, zone+"/diskTypes/pd-balanced", ""), http.StatusNotFound, "notFound")
	h.want("machine types of an unknown zone", h.call(viewer, http.MethodGet, project+"/zones/europe-west9-z/machineTypes", ""), http.StatusNotFound, "notFound")
	h.want("machine types without permission", h.call(stranger, http.MethodGet, zone+"/machineTypes", ""), http.StatusForbidden, "forbidden")

	for collection, kind := range map[string]string{"machineTypes": "compute#machineTypeAggregatedList", "diskTypes": "compute#diskTypeAggregatedList"} {
		aggregated := h.call(viewer, http.MethodGet, project+"/aggregated/"+collection, "")
		scoped, _ := aggregated.at("items", "zones/"+zoneName, collection).([]any)
		if aggregated.status != http.StatusOK || aggregated.body["kind"] != kind || len(scoped) != 2 {
			t.Errorf("aggregated %s: %d %v", collection, aggregated.status, aggregated.body)
		}
	}
}

func TestDiskLifecycleOverHTTP(t *testing.T) {
	h := newHarness(t)
	started := h.call(owner, http.MethodPost, zone+"/disks",
		`{"name":"data-1","sizeGb":"20","type":"zones/us-central1-a/diskTypes/pd-ssd","labels":{"env":"dev"},"description":"scratch"}`)
	h.want("insert a disk", started, http.StatusOK, "")
	if started.str("operationType") != "insert" || started.str("status") != "RUNNING" ||
		started.str("zone") != base+"/zones/"+zoneName || started.str("targetLink") != base+"/zones/"+zoneName+"/disks/data-1" ||
		!strings.HasPrefix(started.str("selfLink"), base+"/zones/"+zoneName+"/operations/operation-") || started.str("region") != "" {
		t.Errorf("zonal operation: %v", started.body)
	}
	operation := strings.TrimPrefix(started.str("selfLink"), "https://cloud.example.test/compute")

	creating := h.call(viewer, http.MethodGet, zone+"/disks/data-1", "")
	h.want("get a disk", creating, http.StatusOK, "")
	if creating.str("status") != "CREATING" || creating.str("sizeGb") != "20" || creating.str("kind") != "compute#disk" ||
		creating.str("type") != base+"/zones/"+zoneName+"/diskTypes/pd-ssd" || creating.str("zone") != base+"/zones/"+zoneName ||
		creating.str("selfLink") != base+"/zones/"+zoneName+"/disks/data-1" || creating.str("labels", "env") != "dev" ||
		creating.str("labelFingerprint") == "" || creating.str("description") != "scratch" || creating.str("sourceImage") != "" {
		t.Errorf("disk being provisioned: %v", creating.body)
	}
	if running := h.call(viewer, http.MethodGet, operation, ""); running.str("status") != "RUNNING" {
		t.Errorf("operation before provisioning: %v", running.body)
	}
	h.provision("data-1")
	waited := h.call(owner, http.MethodPost, operation+"/wait", "")
	if waited.status != http.StatusOK || waited.str("status") != "DONE" || waited.body["error"] != nil {
		t.Errorf("waited zonal operation: %d %v", waited.status, waited.body)
	}
	if ready := h.call(viewer, http.MethodGet, zone+"/disks/data-1", ""); ready.str("status") != "READY" {
		t.Errorf("provisioned disk: %v", ready.body)
	}

	elsewhere := strings.Replace(operation, "/zones/"+zoneName+"/", "/zones/us-central1-b/", 1)
	h.want("zonal operation in another zone", h.call(owner, http.MethodGet, elsewhere, ""), http.StatusNotFound, "notFound")
	asRegional := strings.Replace(operation, "/zones/"+zoneName+"/", "/regions/"+zoneName+"/", 1)
	h.want("zonal operation asked as regional", h.call(owner, http.MethodGet, asRegional, ""), http.StatusNotFound, "notFound")
	asGlobal := strings.Replace(operation, "/zones/"+zoneName+"/", "/global/", 1)
	h.want("zonal operation asked as global", h.call(owner, http.MethodGet, asGlobal, ""), http.StatusNotFound, "notFound")
	h.want("zonal operation without access", h.call(stranger, http.MethodGet, operation, ""), http.StatusForbidden, "forbidden")

	resized := h.call(owner, http.MethodPost, zone+"/disks/data-1/resize", `{"sizeGb":30}`)
	h.want("resize", resized, http.StatusOK, "")
	if resized.str("operationType") != "patch" {
		t.Errorf("resize operation: %v", resized.body)
	}
	if grown := h.call(viewer, http.MethodGet, zone+"/disks/data-1", ""); grown.str("sizeGb") != "30" {
		t.Errorf("resized disk: %v", grown.body)
	}
	h.want("shrink", h.call(owner, http.MethodPost, zone+"/disks/data-1/resize", `{"sizeGb":"10"}`), http.StatusBadRequest, "invalid")
	h.want("resize without size", h.call(owner, http.MethodPost, zone+"/disks/data-1/resize", `{}`), http.StatusBadRequest, "invalid")
	h.want("viewer resizes", h.call(viewer, http.MethodPost, zone+"/disks/data-1/resize", `{"sizeGb":40}`), http.StatusForbidden, "forbidden")

	current := h.call(viewer, http.MethodGet, zone+"/disks/data-1", "").str("labelFingerprint")
	labelled := h.call(owner, http.MethodPost, zone+"/disks/data-1/setLabels", `{"labels":{"env":"prod"},"labelFingerprint":"`+current+`"}`)
	h.want("set labels", labelled, http.StatusOK, "")
	after := h.call(viewer, http.MethodGet, zone+"/disks/data-1", "")
	if after.str("labels", "env") != "prod" || after.str("labelFingerprint") == current {
		t.Errorf("labelled disk: %v", after.body)
	}
	stale := h.call(owner, http.MethodPost, zone+"/disks/data-1/setLabels", `{"labels":{"env":"x"},"labelFingerprint":"`+current+`"}`)
	h.want("stale fingerprint", stale, http.StatusPreconditionFailed, "conditionNotMet")

	listed := h.call(viewer, http.MethodGet, zone+"/disks", "")
	if len(listed.items()) != 1 || listed.body["kind"] != "compute#diskList" {
		t.Errorf("disks of the zone: %v", listed.body)
	}
	aggregated := h.call(viewer, http.MethodGet, project+"/aggregated/disks", "")
	if scoped, _ := aggregated.at("items", "zones/"+zoneName, "disks").([]any); len(scoped) != 1 || aggregated.body["kind"] != "compute#diskAggregatedList" {
		t.Errorf("aggregated disks: %v", aggregated.body)
	}

	deleted := h.call(owner, http.MethodDelete, zone+"/disks/data-1", "")
	h.want("delete", deleted, http.StatusOK, "")
	if deleted.str("operationType") != "delete" {
		t.Errorf("delete operation: %v", deleted.body)
	}
	h.want("deleted disk", h.call(owner, http.MethodGet, zone+"/disks/data-1", ""), http.StatusNotFound, "notFound")
	empty := h.call(viewer, http.MethodGet, project+"/aggregated/disks", "")
	if scoped, present := empty.at("items").(map[string]any)["zones/"+zoneName]; !present || len(scoped.(map[string]any)) != 0 {
		t.Errorf("a zone without disks must still appear in the aggregated list: %v", empty.body)
	}
}

func TestDiskFromImageOverHTTP(t *testing.T) {
	h := newHarness(t)
	family := "https://www.googleapis.com/compute/v1/projects/debian-cloud/global/images/family/debian-12"
	h.want("insert from a family", h.call(owner, http.MethodPost, zone+"/disks", `{"name":"boot-1","sourceImage":"`+family+`"}`), http.StatusOK, "")
	boot := h.call(owner, http.MethodGet, zone+"/disks/boot-1", "")
	if boot.str("sourceImage") != imageBase+"/global/images/debian-12-v2" || boot.str("sourceImageId") == "" || boot.str("sizeGb") != "3" {
		t.Errorf("disk from a family: %v", boot.body)
	}
	byQuery := h.call(owner, http.MethodPost, zone+"/disks?sourceImage=projects/debian-cloud/global/images/debian-12-v1", `{"name":"boot-2","sizeGb":5}`)
	h.want("insert with the image in the query", byQuery, http.StatusOK, "")
	if second := h.call(owner, http.MethodGet, zone+"/disks/boot-2", ""); second.str("sourceImage") != imageBase+"/global/images/debian-12-v1" || second.str("sizeGb") != "5" {
		t.Errorf("disk from an image named in the query: %v", second.body)
	}

	h.images["ubuntu-2404-v1"] = domain.StatusPending
	for name, attempt := range map[string]struct {
		body   string
		status int
		reason string
	}{
		"smaller than the image":       {`{"name":"d","sizeGb":1,"sourceImage":"` + family + `"}`, http.StatusBadRequest, "invalid"},
		"unknown image":                {`{"name":"d","sourceImage":"projects/debian-cloud/global/images/debian-11"}`, http.StatusNotFound, "notFound"},
		"image of an ordinary project": {`{"name":"d","sourceImage":"projects/demo-project/global/images/custom"}`, http.StatusBadRequest, "invalid"},
		"image not ready":              {`{"name":"d","sourceImage":"projects/ubuntu-os-cloud/global/images/ubuntu-2404-v1"}`, http.StatusBadRequest, "failedPrecondition"},
		"from a snapshot":              {`{"name":"d","sourceSnapshot":"global/snapshots/s"}`, http.StatusNotImplemented, "notImplemented"},
		"from another disk":            {`{"name":"d","sourceDisk":"zones/us-central1-a/disks/boot-1"}`, http.StatusNotImplemented, "notImplemented"},
		"with an encryption key":       {`{"name":"d","diskEncryptionKey":{"rawKey":"abc"}}`, http.StatusNotImplemented, "notImplemented"},
		"unmapped disk type":           {`{"name":"d","type":"zones/us-central1-a/diskTypes/pd-balanced"}`, http.StatusBadRequest, "invalid"},
		"disk type of another zone":    {`{"name":"d","type":"zones/us-central1-b/diskTypes/pd-ssd"}`, http.StatusBadRequest, "invalid"},
		"past the maximum":             {`{"name":"d","sizeGb":"2000"}`, http.StatusBadRequest, "invalid"},
		"size that is not a number":    {`{"name":"d","sizeGb":"large"}`, http.StatusBadRequest, "invalid"},
		"invalid name":                 {`{"name":"Data_1"}`, http.StatusBadRequest, "invalid"},
		"duplicate name":               {`{"name":"boot-1"}`, http.StatusConflict, "alreadyExists"},
	} {
		h.want(name, h.call(owner, http.MethodPost, zone+"/disks", attempt.body), attempt.status, attempt.reason)
	}
	h.want("unknown zone", h.call(owner, http.MethodPost, project+"/zones/europe-west9-z/disks", `{"name":"d"}`), http.StatusNotFound, "notFound")
	h.want("viewer inserts", h.call(viewer, http.MethodPost, zone+"/disks", `{"name":"d"}`), http.StatusForbidden, "forbidden")
	h.want("snapshot of a disk", h.call(owner, http.MethodPost, zone+"/disks/boot-1/createSnapshot", `{}`), http.StatusNotImplemented, "notImplemented")
	if listed := h.call(owner, http.MethodGet, zone+"/disks", ""); len(listed.items()) != 2 {
		t.Errorf("a refused insert created a disk: %v", listed.body)
	}
}

func TestDiskRefusalsOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.handler.Compute.Topology.Quotas = domain.Quotas{Disks: 1, DiskSizeGB: 500}
	h.want("insert", h.call(owner, http.MethodPost, zone+"/disks", `{"name":"boot-1"}`), http.StatusOK, "")
	quota := h.call(owner, http.MethodPost, zone+"/disks", `{"name":"boot-2"}`)
	h.want("one disk past the quota", quota, http.StatusTooManyRequests, "quotaExceeded")
	if quota.str("error", "status") != "RESOURCE_EXHAUSTED" {
		t.Errorf("quota refusal: %v", quota.body)
	}
	h.want("resize of a type that cannot grow", h.call(owner, http.MethodPost, zone+"/disks/boot-1/resize", `{"sizeGb":20}`), http.StatusBadRequest, "invalid")

	h.disks.Reconcile("demo-project", zoneName, "boot-1", func(d *domain.Disk) { d.Users = []string{"instance vm-1"} })
	inUse := h.call(owner, http.MethodDelete, zone+"/disks/boot-1", "")
	h.want("delete a disk in use", inUse, http.StatusBadRequest, "resourceInUseByAnotherResource")

	h.handler.Compute.Topology.Catalog.Enabled = false
	for name, attempt := range map[string]response{
		"disks":         h.call(owner, http.MethodGet, zone+"/disks", ""),
		"insert a disk": h.call(owner, http.MethodPost, zone+"/disks", `{"name":"d"}`),
		"machine types": h.call(owner, http.MethodGet, zone+"/machineTypes", ""),
		"disk types":    h.call(owner, http.MethodGet, project+"/aggregated/diskTypes", ""),
		"images":        h.call(owner, http.MethodGet, imageProject+"/global/images", ""),
	} {
		h.want(name+" without a compute backend", attempt, http.StatusNotImplemented, "notImplemented")
		if !strings.Contains(attempt.str("error", "message"), "no compute backend") {
			t.Errorf("%s: the answer must name the missing backend: %v", name, attempt.body)
		}
	}
}

// want checks the HTTP status of an answer and, for an error, its Compute reason.
func (h *harness) want(name string, got response, status int, reason string) {
	h.t.Helper()
	if status != http.StatusOK {
		h.wantError(name, got, status, reason)
		return
	}
	if got.status != status {
		h.t.Errorf("%s: got HTTP %d with %v, want HTTP %d", name, got.status, got.body, status)
	}
}
