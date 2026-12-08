package computev1_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

const (
	instances = zone + "/instances"
	family    = "projects/debian-cloud/global/images/family/debian-12"
	zoneBase  = base + "/zones/" + zoneName
)

// instanceHarness returns a harness holding network net-a with subnetwork sub-a, 10.10.0.0/24.
func instanceHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.network("net-a", false)
	h.subnetwork("sub-a", "net-a", "10.10.0.0/24")
	return h
}

// run plays the part of the controllers for an instance.
func (h *harness) run(name string) {
	stored, err := h.instances.Get(context.Background(), "demo-project", zoneName, name)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, attached := range stored.Disks {
		h.disks.Reconcile("demo-project", zoneName, attached.Disk, func(d *domain.Disk) { d.Volume, d.Users = "cloud-"+attached.Disk, []string{name} })
	}
	h.instances.Reconcile("demo-project", zoneName, name, func(i *domain.Instance) {
		i.NetworkIP, i.Phase = "10.10.0.2", domain.InstanceTerminated
		if i.Running {
			i.Phase = domain.InstanceRunning
		}
	})
}

// gcloudInstance is the body `gcloud compute instances create` sends, to the fields it adds by default.
const gcloudInstance = `{
  "canIpForward": false, "deletionProtection": false, "description": "a test instance",
  "disks": [{"autoDelete": true, "boot": true, "deviceName": "vm-1", "mode": "READ_WRITE", "type": "PERSISTENT",
    "initializeParams": {"sourceImage": "` + family + `", "diskSizeGb": "5",
      "diskType": "https://compute.googleapis.com/compute/v1/projects/demo-project/zones/us-central1-a/diskTypes/pd-ssd"}}],
  "labels": {"env": "dev"},
  "machineType": "https://compute.googleapis.com/compute/v1/projects/demo-project/zones/us-central1-a/machineTypes/e2-micro",
  "metadata": {"items": [{"key": "startup-script", "value": "#!/bin/sh\necho hello\n"}]},
  "name": "vm-1",
  "networkInterfaces": [{"accessConfigs": [{"name": "external-nat", "type": "ONE_TO_ONE_NAT", "networkTier": "PREMIUM"}],
    "stackType": "IPV4_ONLY", "subnetwork": "projects/demo-project/regions/us-central1/subnetworks/sub-a"}],
  "reservationAffinity": {"consumeReservationType": "ANY_RESERVATION"},
  "scheduling": {"automaticRestart": true, "provisioningModel": "STANDARD"},
  "serviceAccounts": [{"email": "default", "scopes": ["https://www.googleapis.com/auth/devstorage.read_only"]}],
  "shieldedInstanceConfig": {"enableIntegrityMonitoring": false, "enableSecureBoot": false, "enableVtpm": false},
  "tags": {"items": ["web"]}
}`

func TestInstanceLifecycleOverHTTP(t *testing.T) {
	h := instanceHarness(t)
	inserted := h.call(owner, http.MethodPost, instances, gcloudInstance)
	h.want("insert", inserted, http.StatusOK, "")
	operation := strings.TrimPrefix(inserted.str("selfLink"), "https://cloud.example.test/compute")
	if inserted.str("kind") != "compute#operation" || inserted.str("operationType") != "insert" || inserted.str("status") != "RUNNING" ||
		inserted.str("targetLink") != zoneBase+"/instances/vm-1" || inserted.str("zone") != zoneBase {
		t.Errorf("insert operation: %v", inserted.body)
	}

	created := h.call(viewer, http.MethodGet, instances+"/vm-1", "")
	h.want("get", created, http.StatusOK, "")
	nic, _ := created.at("networkInterfaces").([]any)[0].(map[string]any)
	bootDisk, _ := created.at("disks").([]any)[0].(map[string]any)
	if created.str("kind") != "compute#instance" || created.str("status") != "PROVISIONING" || created.str("id") == "" ||
		created.str("machineType") != zoneBase+"/machineTypes/e2-micro" || created.str("zone") != zoneBase ||
		created.str("selfLink") != zoneBase+"/instances/vm-1" || created.str("description") != "a test instance" ||
		created.str("labels", "env") != "dev" || created.str("labelFingerprint") == "" || created.body["canIpForward"] != false {
		t.Errorf("instance: %v", created.body)
	}
	if nic["network"] != base+"/global/networks/net-a" || nic["subnetwork"] != base+"/regions/us-central1/subnetworks/sub-a" ||
		nic["name"] != "nic0" || nic["kind"] != "compute#networkInterface" || nic["networkIP"] != nil {
		t.Errorf("interface: %v", nic)
	}
	access, _ := nic["accessConfigs"].([]any)[0].(map[string]any)
	if access["name"] != "external-nat" || access["type"] != "ONE_TO_ONE_NAT" || access["networkTier"] != "PREMIUM" || access["natIP"] != nil {
		t.Errorf("access configuration: %v", access)
	}
	if bootDisk["source"] != zoneBase+"/disks/vm-1" || bootDisk["boot"] != true || bootDisk["autoDelete"] != true ||
		bootDisk["deviceName"] != "vm-1" || bootDisk["type"] != "PERSISTENT" || bootDisk["mode"] != "READ_WRITE" || bootDisk["index"] != float64(0) {
		t.Errorf("boot disk: %v", bootDisk)
	}
	if items, _ := created.at("tags", "items").([]any); len(items) != 1 || items[0] != "web" || created.str("tags", "fingerprint") == "" {
		t.Errorf("tags: %v", created.at("tags"))
	}
	if items, _ := created.at("metadata", "items").([]any); len(items) != 1 || created.str("metadata", "fingerprint") == "" || created.str("metadata", "kind") != "compute#metadata" {
		t.Errorf("metadata: %v", created.at("metadata"))
	}
	if accounts, _ := created.at("serviceAccounts").([]any); len(accounts) != 1 || accounts[0].(map[string]any)["email"] != "default" {
		t.Errorf("service accounts: %v", created.at("serviceAccounts"))
	}
	if created.at("scheduling", "automaticRestart") != true || created.str("scheduling", "provisioningModel") != "STANDARD" {
		t.Errorf("scheduling: %v", created.at("scheduling"))
	}
	disk := h.call(viewer, http.MethodGet, zone+"/disks/vm-1", "")
	if disk.str("sizeGb") != "5" || disk.str("type") != zoneBase+"/diskTypes/pd-ssd" || !strings.HasSuffix(disk.str("sourceImage"), "/debian-12-v2") {
		t.Errorf("boot disk created with the instance: %v", disk.body)
	}

	if pending := h.call(viewer, http.MethodGet, operation, ""); pending.str("status") != "RUNNING" {
		t.Errorf("operation before the instance runs: %v", pending.body)
	}
	h.run("vm-1")
	if done := h.call(viewer, http.MethodGet, operation, ""); done.str("status") != "DONE" || done.at("error") != nil {
		t.Errorf("operation once the instance runs: %v", done.body)
	}
	running := h.call(viewer, http.MethodGet, instances+"/vm-1", "")
	if running.str("status") != "RUNNING" || running.at("networkInterfaces").([]any)[0].(map[string]any)["networkIP"] != "10.10.0.2" {
		t.Errorf("running instance: %v", running.body)
	}
	if users, _ := h.call(viewer, http.MethodGet, zone+"/disks/vm-1", "").at("users").([]any); len(users) != 1 || users[0] != zoneBase+"/instances/vm-1" {
		t.Errorf("users of the boot disk: %v", users)
	}
	h.want("delete the boot disk of an instance", h.call(owner, http.MethodDelete, zone+"/disks/vm-1", ""), http.StatusBadRequest, "resourceInUseByAnotherResource")

	listed := h.call(viewer, http.MethodGet, instances, "")
	if len(listed.items()) != 1 || listed.body["kind"] != "compute#instanceList" {
		t.Errorf("list: %v", listed.body)
	}
	aggregated := h.call(viewer, http.MethodGet, project+"/aggregated/instances", "")
	if scoped, _ := aggregated.at("items", "zones/"+zoneName, "instances").([]any); len(scoped) != 1 || aggregated.body["kind"] != "compute#instanceAggregatedList" {
		t.Errorf("aggregated list: %v", aggregated.body)
	}

	stopped := h.call(owner, http.MethodPost, instances+"/vm-1/stop", "")
	h.want("stop", stopped, http.StatusOK, "")
	h.run("vm-1")
	if after := h.call(viewer, http.MethodGet, instances+"/vm-1", ""); after.str("status") != "TERMINATED" {
		t.Errorf("stopped instance: %v", after.body)
	}
	h.want("reset of a stopped instance", h.call(owner, http.MethodPost, instances+"/vm-1/reset", ""), http.StatusBadRequest, "failedPrecondition")
	h.want("start", h.call(owner, http.MethodPost, instances+"/vm-1/start", ""), http.StatusOK, "")
	h.run("vm-1")
	h.want("reset", h.call(owner, http.MethodPost, instances+"/vm-1/reset", ""), http.StatusOK, "")
	h.want("viewer stops", h.call(viewer, http.MethodPost, instances+"/vm-1/stop", ""), http.StatusForbidden, "forbidden")
	h.want("stranger reads", h.call(stranger, http.MethodGet, instances+"/vm-1", ""), http.StatusForbidden, "forbidden")
	h.want("instance of another zone", h.call(owner, http.MethodGet, project+"/zones/us-central1-b/instances/vm-1", ""), http.StatusNotFound, "notFound")

	deleted := h.call(owner, http.MethodDelete, instances+"/vm-1", "")
	h.want("delete", deleted, http.StatusOK, "")
	if deleted.str("operationType") != "delete" {
		t.Errorf("delete operation: %v", deleted.body)
	}
	h.want("deleted instance", h.call(owner, http.MethodGet, instances+"/vm-1", ""), http.StatusNotFound, "notFound")
}

func TestInstanceSettingsOverHTTP(t *testing.T) {
	h := instanceHarness(t)
	h.ok(http.MethodPost, instances, gcloudInstance)
	h.run("vm-1")
	read := func() response { return h.call(viewer, http.MethodGet, instances+"/vm-1", "") }

	tags := read().str("tags", "fingerprint")
	h.want("set tags", h.call(owner, http.MethodPost, instances+"/vm-1/setTags", `{"items":["web","db"],"fingerprint":"`+tags+`"}`), http.StatusOK, "")
	if items, _ := read().at("tags", "items").([]any); len(items) != 2 {
		t.Errorf("tags: %v", items)
	}
	h.want("stale tags fingerprint", h.call(owner, http.MethodPost, instances+"/vm-1/setTags", `{"items":[],"fingerprint":"`+tags+`"}`), http.StatusPreconditionFailed, "conditionNotMet")
	h.want("invalid tag", h.call(owner, http.MethodPost, instances+"/vm-1/setTags", `{"items":["Web"],"fingerprint":"`+read().str("tags", "fingerprint")+`"}`), http.StatusBadRequest, "invalid")

	metadata := read().str("metadata", "fingerprint")
	body := `{"kind":"compute#metadata","fingerprint":"` + metadata + `","items":[{"key":"ssh-keys","value":"alice:ssh-ed25519 AAAA alice@example"},{"key":"empty"}]}`
	h.want("set metadata", h.call(owner, http.MethodPost, instances+"/vm-1/setMetadata", body), http.StatusOK, "")
	after := read()
	if items, _ := after.at("metadata", "items").([]any); len(items) != 2 || items[0].(map[string]any)["key"] != "ssh-keys" || after.str("status") != "RUNNING" {
		t.Errorf("metadata: %v", after.at("metadata"))
	}
	h.want("stale metadata fingerprint", h.call(owner, http.MethodPost, instances+"/vm-1/setMetadata", body), http.StatusPreconditionFailed, "conditionNotMet")
	large := `{"fingerprint":"` + after.str("metadata", "fingerprint") + `","items":[{"key":"startup-script","value":"` + strings.Repeat("x", domain.MaxMetadataBytes) + `"}]}`
	h.want("metadata too large", h.call(owner, http.MethodPost, instances+"/vm-1/setMetadata", large), http.StatusBadRequest, "invalid")

	labels := read().str("labelFingerprint")
	h.want("set labels", h.call(owner, http.MethodPost, instances+"/vm-1/setLabels", `{"labels":{"env":"prod"},"labelFingerprint":"`+labels+`"}`), http.StatusOK, "")
	if relabelled := read(); relabelled.str("labels", "env") != "prod" || relabelled.str("labelFingerprint") == labels {
		t.Errorf("labels: %v", relabelled.body)
	}
	h.want("stale label fingerprint", h.call(owner, http.MethodPost, instances+"/vm-1/setLabels", `{"labels":{},"labelFingerprint":"`+labels+`"}`), http.StatusPreconditionFailed, "conditionNotMet")

	h.serial["vm-1"] = "booting\nlogin:"
	console := h.call(viewer, http.MethodGet, instances+"/vm-1/serialPort?port=1", "")
	h.want("serial port", console, http.StatusOK, "")
	if console.str("contents") != "booting\nlogin:" || console.str("start") != "0" || console.str("next") != "14" ||
		console.str("kind") != "compute#serialPortOutput" || console.str("selfLink") != zoneBase+"/instances/vm-1/serialPort" {
		t.Errorf("serial port output: %v", console.body)
	}
	if rest := h.call(viewer, http.MethodGet, instances+"/vm-1/serialPort?start=8", ""); rest.str("contents") != "login:" || rest.str("start") != "8" {
		t.Errorf("serial port output from an offset: %v", rest.body)
	}
	h.want("another serial port", h.call(viewer, http.MethodGet, instances+"/vm-1/serialPort?port=2", ""), http.StatusBadRequest, "invalid")
	h.want("start that is not a number", h.call(viewer, http.MethodGet, instances+"/vm-1/serialPort?start=abc", ""), http.StatusBadRequest, "invalid")
	h.want("serial port without access", h.call(stranger, http.MethodGet, instances+"/vm-1/serialPort", ""), http.StatusForbidden, "forbidden")
}

func TestAttachedDisksOverHTTP(t *testing.T) {
	h := instanceHarness(t)
	h.ok(http.MethodPost, zone+"/disks", `{"name":"data-1"}`)
	h.ok(http.MethodPost, zone+"/disks", `{"name":"boot-2"}`)
	h.provision("data-1")
	h.provision("boot-2")

	// What the Terraform provider sends: an existing boot disk and an attached data disk, in
	// the order it likes, the machine type as a path.
	existing := `{"name":"vm-2","machineType":"zones/us-central1-a/machineTypes/e2-small",
	  "disks":[{"source":"` + zoneBase + `/disks/data-1","deviceName":"data","mode":"READ_WRITE"},
	           {"source":"projects/demo-project/zones/us-central1-a/disks/boot-2","boot":true,"autoDelete":false}],
	  "networkInterfaces":[{"subnetwork":"regions/us-central1/subnetworks/sub-a","networkIP":"10.10.0.50"}],
	  "scheduling":{"onHostMaintenance":"MIGRATE"},"canIpForward":false,"deletionProtection":false}`
	h.want("instance from existing disks", h.call(owner, http.MethodPost, instances, existing), http.StatusOK, "")
	created := h.call(viewer, http.MethodGet, instances+"/vm-2", "")
	disks, _ := created.at("disks").([]any)
	if len(disks) != 2 || disks[0].(map[string]any)["source"] != zoneBase+"/disks/boot-2" || disks[0].(map[string]any)["boot"] != true ||
		disks[1].(map[string]any)["deviceName"] != "data" || disks[1].(map[string]any)["index"] != float64(1) {
		t.Errorf("disks: %v", disks)
	}
	if created.at("serviceAccounts") != nil || created.str("scheduling", "onHostMaintenance") != "MIGRATE" {
		t.Errorf("instance without service account: %v", created.body)
	}
	h.run("vm-2")

	h.want("detach", h.call(owner, http.MethodPost, instances+"/vm-2/detachDisk?deviceName=data", ""), http.StatusOK, "")
	if after, _ := h.call(viewer, http.MethodGet, instances+"/vm-2", "").at("disks").([]any); len(after) != 1 {
		t.Errorf("disks after the detachment: %v", after)
	}
	h.want("detach the boot disk", h.call(owner, http.MethodPost, instances+"/vm-2/detachDisk?deviceName=persistent-disk-0", ""), http.StatusBadRequest, "invalid")
	h.want("detach without a device name", h.call(owner, http.MethodPost, instances+"/vm-2/detachDisk", ""), http.StatusBadRequest, "invalid")
	// The reconciler has not cleared the users of the disk yet, as right after a detachment.
	h.disks.Reconcile("demo-project", zoneName, "data-1", func(d *domain.Disk) { d.Users = nil })

	attach := `{"source":"` + zoneBase + `/disks/data-1","deviceName":"scratch","autoDelete":true,"type":"PERSISTENT","mode":"READ_WRITE"}`
	h.want("attach", h.call(owner, http.MethodPost, instances+"/vm-2/attachDisk", attach), http.StatusOK, "")
	after, _ := h.call(viewer, http.MethodGet, instances+"/vm-2", "").at("disks").([]any)
	if len(after) != 2 || after[1].(map[string]any)["deviceName"] != "scratch" || after[1].(map[string]any)["autoDelete"] != true {
		t.Errorf("disks after the attachment: %v", after)
	}
	h.want("attach twice", h.call(owner, http.MethodPost, instances+"/vm-2/attachDisk", attach), http.StatusBadRequest, "resourceInUseByAnotherResource")
	for name, body := range map[string]string{
		"attach without a source":   `{"deviceName":"x"}`,
		"attach a boot disk":        `{"source":"data-1","boot":true}`,
		"attach of another zone":    `{"source":"projects/demo-project/zones/us-central1-b/disks/data-1"}`,
		"attach of another project": `{"source":"projects/other-project/zones/us-central1-a/disks/data-1"}`,
	} {
		h.want(name, h.call(owner, http.MethodPost, instances+"/vm-2/attachDisk", body), http.StatusBadRequest, "invalid")
	}
	for name, body := range map[string]string{
		"attach read-only": `{"source":"data-1","mode":"READ_ONLY"}`, "attach a scratch disk": `{"source":"data-1","type":"SCRATCH"}`,
		"attach a new disk": `{"initializeParams":{"diskSizeGb":"5"}}`, "attach with an encryption key": `{"source":"data-1","diskEncryptionKey":{"rawKey":"abc"}}`,
	} {
		h.want(name, h.call(owner, http.MethodPost, instances+"/vm-2/attachDisk", body), http.StatusNotImplemented, "notImplemented")
	}
}

func TestInsertInstanceRefusalsOverHTTP(t *testing.T) {
	h := instanceHarness(t)
	minimal := func(extra string) string {
		return `{"name":"vm-1","machineType":"e2-micro","disks":[{"boot":true,"initializeParams":{"sourceImage":"` + family + `"}}],
		  "networkInterfaces":[{"subnetwork":"sub-a"}]` + extra + `}`
	}
	with := func(old, replacement string) string { return strings.Replace(minimal(""), old, replacement, 1) }
	disksOf := `"disks":[{"boot":true,"initializeParams":{"sourceImage":"` + family + `"}}]`
	nicOf := `"networkInterfaces":[{"subnetwork":"sub-a"}]`

	invalid := map[string]string{
		"no interface":                  with(nicOf, `"networkInterfaces":[]`),
		"no disk":                       with(disksOf, `"disks":[]`),
		"no boot disk":                  with(disksOf, `"disks":[{"source":"data-1"}]`),
		"source and initializeParams":   with(`"boot":true,`, `"boot":true,"source":"data-1",`),
		"boot disk without an image":    with(`"sourceImage":"`+family+`"`, `"diskSizeGb":"10"`),
		"unknown machine type":          with(`"e2-micro"`, `"n1-standard-1"`),
		"machine type of another zone":  with(`"e2-micro"`, `"zones/us-central1-b/machineTypes/e2-micro"`),
		"address that is a name":        with(`"subnetwork":"sub-a"`, `"subnetwork":"sub-a","networkIP":"my-address"`),
		"address outside the range":     with(`"subnetwork":"sub-a"`, `"subnetwork":"sub-a","networkIP":"10.99.0.5"`),
		"reserved address":              with(`"subnetwork":"sub-a"`, `"subnetwork":"sub-a","networkIP":"10.10.0.1"`),
		"custom mode network alone":     with(`"subnetwork":"sub-a"`, `"network":"global/networks/net-a"`),
		"subnetwork of another project": with(`"subnetwork":"sub-a"`, `"subnetwork":"projects/other-project/regions/us-central1/subnetworks/sub-a"`),
		"invalid name":                  with(`"name":"vm-1"`, `"name":"VM_1"`),
		"two boot disks":                with(disksOf, `"disks":[{"boot":true,"initializeParams":{"sourceImage":"`+family+`"}},{"boot":true,"initializeParams":{"sourceImage":"`+family+`"}}]`),
		"body that is not JSON":         `{"name":`,
	}
	for name, body := range invalid {
		h.want(name, h.call(owner, http.MethodPost, instances, body), http.StatusBadRequest, "invalid")
	}
	unimplemented := map[string]string{
		"two interfaces":               with(nicOf, `"networkInterfaces":[{"subnetwork":"sub-a"},{"subnetwork":"sub-a"}]`),
		"address chosen by the caller": with(`"subnetwork":"sub-a"`, `"subnetwork":"sub-a","accessConfigs":[{"type":"ONE_TO_ONE_NAT","natIP":"203.0.113.9"}]`),
		"other access type":            with(`"subnetwork":"sub-a"`, `"subnetwork":"sub-a","accessConfigs":[{"type":"DIRECT_IPV6"}]`),
		"alias range":                  with(`"subnetwork":"sub-a"`, `"subnetwork":"sub-a","aliasIpRanges":[{"ipCidrRange":"/24"}]`),
		"IPv6":                         with(`"subnetwork":"sub-a"`, `"subnetwork":"sub-a","stackType":"IPV4_IPV6"`),
		"GPU":                          minimal(`,"guestAccelerators":[{"acceleratorType":"nvidia-t4","acceleratorCount":1}]`),
		"IP forwarding":                minimal(`,"canIpForward":true`),
		"minimum CPU platform":         minimal(`,"minCpuPlatform":"Intel Skylake"`),
		"shielded instance":            minimal(`,"shieldedInstanceConfig":{"enableSecureBoot":true}`),
		"confidential instance":        minimal(`,"confidentialInstanceConfig":{"enableConfidentialCompute":true}`),
		"reservation":                  minimal(`,"reservationAffinity":{"consumeReservationType":"SPECIFIC_RESERVATION","key":"k","values":["r"]}`),
		"machine image":                minimal(`,"sourceMachineImage":"global/machineImages/image-1"`),
		"deletion protection":          minimal(`,"deletionProtection":true`),
		"local SSD":                    with(disksOf, `"disks":[{"boot":true,"initializeParams":{"sourceImage":"`+family+`"}},{"type":"SCRATCH","initializeParams":{"diskType":"local-ssd"}}]`),
		"new data disk":                with(disksOf, `"disks":[{"boot":true,"initializeParams":{"sourceImage":"`+family+`"}},{"initializeParams":{"diskSizeGb":"10"}}]`),
		"boot disk from a snapshot":    with(`"sourceImage":"`+family+`"`, `"sourceImage":"`+family+`","sourceSnapshot":"global/snapshots/snap-1"`),
	}
	for name, body := range unimplemented {
		h.want(name, h.call(owner, http.MethodPost, instances, body), http.StatusNotImplemented, "notImplemented")
	}
	h.want("instance template", h.call(owner, http.MethodPost, instances+"?sourceInstanceTemplate=global/instanceTemplates/t", minimal("")), http.StatusNotImplemented, "notImplemented")
	h.want("unknown subnetwork", h.call(owner, http.MethodPost, instances, with(`"sub-a"`, `"sub-none"`)), http.StatusNotFound, "notFound")
	h.want("viewer inserts", h.call(viewer, http.MethodPost, instances, minimal("")), http.StatusForbidden, "forbidden")

	if listed := h.call(owner, http.MethodGet, instances, ""); len(listed.items()) != 0 {
		t.Errorf("a refused instance was created: %v", listed.body)
	}
	if disks := h.call(owner, http.MethodGet, zone+"/disks", ""); len(disks.items()) != 0 {
		t.Errorf("a refused instance left a disk: %v", disks.body)
	}

	for _, method := range []string{
		"setMachineType", "setServiceAccount", "setScheduling", "updateShieldedInstanceConfig", "suspend", "resume",
		"simulateMaintenanceEvent", "addAccessConfig", "setDeletionProtection", "setDiskAutoDelete",
	} {
		h.want(method, h.call(owner, http.MethodPost, instances+"/vm-1/"+method, "{}"), http.StatusNotImplemented, "notImplemented")
	}
	h.want("bulk insert", h.call(owner, http.MethodPost, instances+"/bulkInsert", "{}"), http.StatusNotImplemented, "notImplemented")
	h.want("patch", h.call(owner, http.MethodPatch, instances+"/vm-1", "{}"), http.StatusNotImplemented, "notImplemented")
	h.want("screenshot", h.call(owner, http.MethodGet, instances+"/vm-1/screenshot", ""), http.StatusNotImplemented, "notImplemented")
	h.want("unknown action", h.call(owner, http.MethodPost, instances+"/vm-1/teleport", "{}"), http.StatusNotFound, "notFound")

	// The default instance of gcloud, with an access configuration and no address, is accepted.
	h.want("minimal instance", h.call(owner, http.MethodPost, instances, minimal(`,"networkInterfaces":[]`)), http.StatusBadRequest, "invalid")
	h.want("accepted instance", h.call(owner, http.MethodPost, instances, minimal("")), http.StatusOK, "")
	if boot := h.call(owner, http.MethodGet, zone+"/disks/vm-1", ""); boot.status != http.StatusOK || boot.str("sizeGb") != "3" {
		t.Errorf("boot disk named after the instance: %d %v", boot.status, boot.body)
	}
}

func TestInstancesWithoutBothBackendsOverHTTP(t *testing.T) {
	h := instanceHarness(t)
	h.handler.Compute.Topology.NetworkBackend = false
	refused := h.call(owner, http.MethodPost, instances, gcloudInstance)
	h.want("insert without a network backend", refused, http.StatusNotImplemented, "notImplemented")
	if !strings.Contains(refused.str("error", "message"), "network backend") {
		t.Errorf("the answer must name the missing backend: %v", refused.body)
	}
	h.want("list without a network backend", h.call(owner, http.MethodGet, instances, ""), http.StatusNotImplemented, "notImplemented")
	h.want("a disk is still created", h.call(owner, http.MethodPost, zone+"/disks", `{"name":"data-1"}`), http.StatusOK, "")
}

func TestComputeProjectOverHTTP(t *testing.T) {
	h := newHarness(t)
	got := h.call(viewer, http.MethodGet, project, "")
	h.want("project as Compute describes it", got, http.StatusOK, "")
	if got.str("kind") != "compute#project" || got.str("name") != "demo-project" || got.str("selfLink") != base ||
		got.str("commonInstanceMetadata", "kind") != "compute#metadata" || got.str("id") == "" {
		t.Errorf("project: %v", got.body)
	}
	h.want("project read by a stranger", h.call(stranger, http.MethodGet, project, ""), http.StatusForbidden, "forbidden")
	h.want("project deleted through Compute", h.call(owner, http.MethodDelete, project, ""), http.StatusNotFound, "notFound")
}

// blockedConsole is a serial console whose reads last until released.
type blockedConsole struct {
	entered chan struct{}
	release chan struct{}
}

func (c blockedConsole) Output(context.Context, domain.Instance, int64) (string, int64, error) {
	c.entered <- struct{}{}
	<-c.release
	return "", 0, nil
}

func TestSerialPortReadsAreLimitedPerCaller(t *testing.T) {
	h := instanceHarness(t)
	h.ok(http.MethodPost, instances, gcloudInstance)
	h.run("vm-1")
	console := blockedConsole{entered: make(chan struct{}), release: make(chan struct{})}
	h.handler.Compute.Serial = console

	const held = 2
	finished := make(chan int, held)
	for range held {
		go func() { finished <- h.call(viewer, http.MethodGet, instances+"/vm-1/serialPort", "").status }()
		<-console.entered
	}
	h.want("one read too many at once", h.call(viewer, http.MethodGet, instances+"/vm-1/serialPort", ""), http.StatusTooManyRequests, "quotaExceeded")
	// Another caller is not held back by the reads of the first.
	go func() { finished <- h.call(owner, http.MethodGet, instances+"/vm-1/serialPort", "").status }()
	<-console.entered
	close(console.release)
	// From here on reads are no longer held: nothing waits for them to start either.
	go func() {
		for range console.entered {
		}
	}()
	t.Cleanup(func() { close(console.entered) })
	for range held + 1 {
		if status := <-finished; status != http.StatusOK {
			t.Errorf("a read within the limit answered HTTP %d", status)
		}
	}
	h.want("a read once the others are over", h.call(viewer, http.MethodGet, instances+"/vm-1/serialPort", ""), http.StatusOK, "")
}
