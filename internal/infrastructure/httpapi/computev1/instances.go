package computev1

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/application/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

const (
	interfaceName  = "nic0"
	stackIPv4      = "IPV4_ONLY"
	diskPersistent = "PERSISTENT"
	diskReadWrite  = "READ_WRITE"
	diskInterface  = "SCSI"
	// defaultScheduling is what Compute reports for an instance created without scheduling options.
	defaultScheduling = `{"onHostMaintenance":"MIGRATE","automaticRestart":true,"preemptible":false,"provisioningModel":"STANDARD"}`
)

type instanceTags struct {
	Items       []string `json:"items,omitempty"`
	Fingerprint string   `json:"fingerprint"`
}

type metadataItem struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type instanceMetadata struct {
	Kind        string         `json:"kind"`
	Fingerprint string         `json:"fingerprint"`
	Items       []metadataItem `json:"items,omitempty"`
}

type accessConfig struct {
	Kind        string `json:"kind"`
	Type        string `json:"type"`
	Name        string `json:"name"`
	NetworkTier string `json:"networkTier,omitempty"`
	NatIP       string `json:"natIP,omitempty"`
}

type networkInterface struct {
	Kind          string         `json:"kind"`
	Name          string         `json:"name"`
	Network       string         `json:"network"`
	Subnetwork    string         `json:"subnetwork"`
	NetworkIP     string         `json:"networkIP,omitempty"`
	AccessConfigs []accessConfig `json:"accessConfigs,omitempty"`
	StackType     string         `json:"stackType"`
	Fingerprint   string         `json:"fingerprint"`
}

type attachedDisk struct {
	Kind       string `json:"kind"`
	Type       string `json:"type"`
	Mode       string `json:"mode"`
	Source     string `json:"source"`
	DeviceName string `json:"deviceName"`
	Index      int    `json:"index"`
	Boot       bool   `json:"boot"`
	AutoDelete bool   `json:"autoDelete"`
	Interface  string `json:"interface"`
}

type instance struct {
	Kind               string             `json:"kind"`
	ID                 string             `json:"id"`
	CreationTimestamp  string             `json:"creationTimestamp"`
	Name               string             `json:"name"`
	Description        string             `json:"description,omitempty"`
	Tags               instanceTags       `json:"tags"`
	MachineType        string             `json:"machineType"`
	Status             string             `json:"status"`
	Zone               string             `json:"zone"`
	CanIPForward       bool               `json:"canIpForward"`
	NetworkInterfaces  []networkInterface `json:"networkInterfaces"`
	Disks              []attachedDisk     `json:"disks"`
	Metadata           instanceMetadata   `json:"metadata"`
	ServiceAccounts    json.RawMessage    `json:"serviceAccounts,omitempty"`
	Scheduling         json.RawMessage    `json:"scheduling"`
	Labels             map[string]string  `json:"labels,omitempty"`
	LabelFingerprint   string             `json:"labelFingerprint"`
	DeletionProtection bool               `json:"deletionProtection"`
	StartRestricted    bool               `json:"startRestricted"`
	Fingerprint        string             `json:"fingerprint"`
	SelfLink           string             `json:"selfLink"`
}

func (h *Handler) renderInstance(i domain.Instance) instance {
	at := scope{project: i.ProjectID, zone: i.Zone}
	global := scope{project: i.ProjectID}
	zone, _ := h.Compute.Topology.Zone(i.Zone)
	nic := networkInterface{
		Kind: "compute#networkInterface", Name: interfaceName, NetworkIP: i.NetworkIP, StackType: stackIPv4,
		Network:     h.resourceURL(global, domain.Networks, i.Interface.Network),
		Subnetwork:  h.resourceURL(scope{project: i.ProjectID, region: zone.Region}, domain.Subnetworks, i.Interface.Subnetwork),
		Fingerprint: domain.TagsFingerprint([]string{i.Interface.Network, i.Interface.Subnetwork, i.NetworkIP}),
	}
	for _, config := range i.Interface.AccessConfigs {
		natIP := config.NatIP
		if config.Ephemeral() {
			natIP = i.ExternalIP
		}
		nic.AccessConfigs = append(nic.AccessConfigs, accessConfig{
			Kind: "compute#accessConfig", Type: config.Type, Name: config.Name, NetworkTier: config.NetworkTier, NatIP: natIP,
		})
	}
	rendered := instance{
		Kind: "compute#instance", ID: formatID(i.ID), CreationTimestamp: formatTime(i.CreationTime), Name: i.Name,
		Description: i.Description, Tags: instanceTags{Items: i.Tags, Fingerprint: domain.TagsFingerprint(i.Tags)},
		MachineType: h.typeURL(i.ProjectID, i.Zone, machineTypes, i.MachineType), Status: i.Status(),
		Zone: h.zoneURL(i.ProjectID, i.Zone), NetworkInterfaces: []networkInterface{nic}, Disks: []attachedDisk{},
		Metadata:   instanceMetadata{Kind: "compute#metadata", Fingerprint: domain.MetadataFingerprint(i.Metadata)},
		Scheduling: json.RawMessage(defaultScheduling), Labels: i.Labels, LabelFingerprint: domain.LabelFingerprint(i.Labels),
		// Clients read a fingerprint as bytes written in base64: it tells one state of the
		// instance from the next, which its generation does.
		Fingerprint: domain.TagsFingerprint([]string{strconv.FormatInt(i.Generation, 10)}),
		SelfLink:    h.resourceURL(at, domain.Instances, i.Name),
	}
	for index, disk := range i.Disks {
		rendered.Disks = append(rendered.Disks, attachedDisk{
			Kind: "compute#attachedDisk", Type: diskPersistent, Mode: diskReadWrite, Interface: diskInterface,
			Source: h.resourceURL(at, domain.Disks, disk.Disk), DeviceName: disk.DeviceName, Index: index,
			Boot: disk.Boot, AutoDelete: disk.AutoDelete,
		})
	}
	for _, item := range i.Metadata {
		rendered.Metadata.Items = append(rendered.Metadata.Items, metadataItem(item))
	}
	if i.ServiceAccounts != "" {
		rendered.ServiceAccounts = json.RawMessage(i.ServiceAccounts)
	}
	if i.Scheduling != "" {
		rendered.Scheduling = json.RawMessage(i.Scheduling)
	}
	return rendered
}

// parseZonalType reads a machine type or a disk type given as a bare name or as a path or URL
// ending in <collection>/<name>, in the zone of the resource that names it.
func parseZonalType(raw, zone, collection string) (string, error) {
	if raw == "" || !strings.Contains(raw, "/") {
		return raw, nil
	}
	segments := strings.Split(strings.Trim(raw, "/"), "/")
	count := len(segments)
	if count < 4 || segments[count-2] != collection || segments[count-4] != domain.ScopeZones || segments[count-3] != zone {
		return "", apierror.New(apierror.InvalidArgument, "%q does not name one of the %s of zone %q", raw, collection, zone)
	}
	return segments[count-1], nil
}

// stored returns the JSON of a field the platform keeps as it is, compacted; empty when the
// body does not state it. opening is the character such a value starts with: the platform does
// not read it, and still returns what clients expect there, a list or an object.
func (f fields) stored(name string, opening byte) (string, error) {
	raw, stated := f[name]
	if !stated || string(raw) == "null" {
		return "", nil
	}
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, raw); err != nil || compacted.Bytes()[0] != opening {
		return "", apierror.New(apierror.InvalidArgument, "field %q has an invalid value", name)
	}
	return compacted.String(), nil
}

// instanceFeatures are the fields of an instance whose feature the platform does not implement.
var instanceFeatures = map[string]string{
	"guestAccelerators": "guest accelerators", "canIpForward": "IP forwarding", "minCpuPlatform": "a minimum CPU platform",
	"shieldedInstanceConfig": "shielded instances", "shieldedInstanceIntegrityPolicy": "shielded instances",
	"confidentialInstanceConfig": "confidential computing", "sourceMachineImage": "machine images",
	"sourceMachineImageEncryptionKey": "machine images", "deletionProtection": "deletion protection",
	"resourcePolicies": "resource policies", "advancedMachineFeatures": "advanced machine features",
	"networkPerformanceConfig": "network performance tiers", "displayDevice": "display devices",
	"hostname": "custom host names", "instanceEncryptionKey": "customer-supplied encryption keys",
	"privateIpv6GoogleAccess": "IPv6", "partnerMetadata": "partner metadata",
}

func (h *Handler) insertInstance(w http.ResponseWriter, r *http.Request, at scope) (any, error) {
	for parameter, feature := range map[string]string{"sourceInstanceTemplate": "instance templates", "sourceMachineImage": "machine images"} {
		if r.URL.Query().Get(parameter) != "" {
			return nil, httpapi.Unimplemented(feature)
		}
	}
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	if err := body.refuse(instanceFeatures); err != nil {
		return nil, err
	}
	if err := refuseReservation(body); err != nil {
		return nil, err
	}
	created := domain.Instance{Meta: domain.Meta{ProjectID: at.project}, Zone: at.zone}
	var (
		machineTypeRef string
		tags           instanceTags
		metadata       instanceMetadata
		disks          []fields
		interfaces     []fields
	)
	for name, target := range map[string]any{
		"name": &created.Name, "description": &created.Description, "machineType": &machineTypeRef, "labels": &created.Labels,
		"tags": &tags, "metadata": &metadata, "disks": &disks, "networkInterfaces": &interfaces,
	} {
		if err := body.read(name, target); err != nil {
			return nil, err
		}
	}
	if created.MachineType, err = parseZonalType(machineTypeRef, at.zone, machineTypes); err != nil {
		return nil, err
	}
	if created.ServiceAccounts, err = body.stored("serviceAccounts", '['); err != nil {
		return nil, err
	}
	if created.Scheduling, err = body.stored("scheduling", '{'); err != nil {
		return nil, err
	}
	created.Tags = tags.Items
	for _, item := range metadata.Items {
		created.Metadata = append(created.Metadata, domain.MetadataItem(item))
	}
	if created.Interface, err = readInterfaces(interfaces); err != nil {
		return nil, err
	}
	boot, err := readDisks(disks, at.zone, &created)
	if err != nil {
		return nil, err
	}
	ref, err := h.Compute.InsertInstance(r.Context(), httpapi.Caller(r), created, boot)
	return h.started(r, at, ref, err)
}

// refuseReservation accepts the reservation affinities that consume no specific reservation.
func refuseReservation(body fields) error {
	var affinity struct {
		Consume string `json:"consumeReservationType"`
	}
	if err := body.read("reservationAffinity", &affinity); err != nil {
		return err
	}
	switch affinity.Consume {
	case "", "ANY_RESERVATION", "NO_RESERVATION":
		return nil
	}
	return httpapi.Unimplemented("consuming a reservation")
}

func readInterfaces(interfaces []fields) (domain.NetworkInterface, error) {
	switch {
	case len(interfaces) == 0:
		return domain.NetworkInterface{}, apierror.New(apierror.InvalidArgument, "an instance needs a network interface")
	case len(interfaces) > 1:
		return domain.NetworkInterface{}, httpapi.Unimplemented("an instance with several network interfaces")
	}
	body := interfaces[0]
	if err := body.refuse(map[string]string{
		"aliasIpRanges": "alias IP ranges", "ipv6AccessConfigs": "IPv6", "ipv6Address": "IPv6", "internalIpv6PrefixLength": "IPv6",
		"networkAttachment": "network attachments", "parentNicName": "dynamic network interfaces", "vlan": "dynamic network interfaces",
	}); err != nil {
		return domain.NetworkInterface{}, err
	}
	if err := body.accept("stackType", "stack type", stackIPv4); err != nil {
		return domain.NetworkInterface{}, err
	}
	var (
		nic     domain.NetworkInterface
		address string
		configs []fields
	)
	for name, target := range map[string]any{"network": &nic.Network, "subnetwork": &nic.Subnetwork, "networkIP": &address, "accessConfigs": &configs} {
		if err := body.read(name, target); err != nil {
			return domain.NetworkInterface{}, err
		}
	}
	if address != "" {
		parsed, err := netip.ParseAddr(address)
		if err != nil || !parsed.Is4() {
			return domain.NetworkInterface{}, apierror.New(apierror.InvalidArgument,
				"networkIP %q must be an IPv4 address: reserved addresses are not supported by this platform", address)
		}
		nic.RequestedIP = parsed
	}
	for _, config := range configs {
		read, err := readAccessConfig(config)
		if err != nil {
			return domain.NetworkInterface{}, err
		}
		nic.AccessConfigs = append(nic.AccessConfigs, read)
	}
	return nic, nil
}

// readAccessConfig reads an access configuration of an interface, with the IP of the static
// address it asks for, and refuses what the platform does not implement.
func readAccessConfig(config fields) (domain.AccessConfig, error) {
	if err := config.refuse(map[string]string{
		"setPublicPtr": "public DNS records", "publicPtrDomainName": "public DNS records",
		"externalIpv6": "IPv6", "securityPolicy": "security policies",
	}); err != nil {
		return domain.AccessConfig{}, err
	}
	var read domain.AccessConfig
	for name, target := range map[string]any{"name": &read.Name, "type": &read.Type, "networkTier": &read.NetworkTier, "natIP": &read.NatIP} {
		if err := config.read(name, target); err != nil {
			return domain.AccessConfig{}, err
		}
	}
	return read, nil
}

// readAttachedDisk reads what an instance says of one of its disks, new or existing, and
// refuses the kinds of disk and of attachment the platform does not implement.
func readAttachedDisk(body fields) (domain.AttachedDisk, error) {
	if err := body.refuse(map[string]string{
		"diskEncryptionKey": "customer-supplied encryption keys", "shieldedInstanceInitialState": "shielded instances",
		"forceAttach": "forced attachment of regional disks",
	}); err != nil {
		return domain.AttachedDisk{}, err
	}
	if err := body.accept("type", "a disk of type", diskPersistent); err != nil {
		return domain.AttachedDisk{}, err
	}
	if err := body.accept("mode", "a disk attached in mode", diskReadWrite); err != nil {
		return domain.AttachedDisk{}, err
	}
	var attached domain.AttachedDisk
	for name, target := range map[string]any{
		"source": &attached.Disk, "deviceName": &attached.DeviceName, "boot": &attached.Boot, "autoDelete": &attached.AutoDelete,
	} {
		if err := body.read(name, target); err != nil {
			return domain.AttachedDisk{}, err
		}
	}
	return attached, nil
}

// readDisks reads the disks of a new instance into it, the boot disk first, and returns the
// description of the boot disk to create when the instance does not name an existing one.
func readDisks(disks []fields, zone string, created *domain.Instance) (*compute.NewBootDisk, error) {
	var boot *compute.NewBootDisk
	for _, body := range disks {
		attached, err := readAttachedDisk(body)
		if err != nil {
			return nil, err
		}
		var params fields
		if err := body.read("initializeParams", &params); err != nil {
			return nil, err
		}
		switch {
		case params != nil && attached.Disk != "":
			return nil, apierror.New(apierror.InvalidArgument, "a disk states either a source or initializeParams, not both")
		case params == nil && attached.Disk == "":
			return nil, apierror.New(apierror.InvalidArgument, "a disk states a source, or initializeParams for a new boot disk")
		case params != nil && !attached.Boot:
			return nil, httpapi.Unimplemented("creating a disk other than the boot disk with an instance")
		case params != nil && boot != nil:
			return nil, apierror.New(apierror.InvalidArgument, "an instance has exactly one boot disk")
		case params != nil:
			if boot, err = readBootDisk(params, zone); err != nil {
				return nil, err
			}
		}
		created.Disks = append(created.Disks, attached)
	}
	// A new boot disk takes the first place, whatever the order the disks were stated in.
	slices.SortStableFunc(created.Disks, func(a, b domain.AttachedDisk) int { return boolRank(b.Boot) - boolRank(a.Boot) })
	return boot, nil
}

func boolRank(value bool) int {
	if value {
		return 1
	}
	return 0
}

func readBootDisk(params fields, zone string) (*compute.NewBootDisk, error) {
	if err := params.refuse(map[string]string{
		"sourceSnapshot": "snapshots", "sourceInstantSnapshot": "instant snapshots", "resourcePolicies": "resource policies",
		"provisionedIops": "provisioned IOPS", "provisionedThroughput": "provisioned throughput",
		"sourceImageEncryptionKey": "customer-supplied encryption keys", "sourceSnapshotEncryptionKey": "customer-supplied encryption keys",
		"replicaZones": "regional disks", "storagePool": "storage pools", "licenses": "licenses",
	}); err != nil {
		return nil, err
	}
	boot := &compute.NewBootDisk{}
	var diskTypeRef string
	for name, target := range map[string]any{
		"sourceImage": &boot.SourceImage, "diskName": &boot.Disk.Name, "diskType": &diskTypeRef,
		"labels": &boot.Disk.Labels, "description": &boot.Disk.Description,
	} {
		if err := params.read(name, target); err != nil {
			return nil, err
		}
	}
	if boot.SourceImage == "" {
		return nil, apierror.New(apierror.InvalidArgument, "the initializeParams of a boot disk name the image it is created from, in sourceImage")
	}
	var err error
	if boot.Disk.SizeGB, err = params.readSize("diskSizeGb"); err != nil {
		return nil, err
	}
	if boot.Disk.Type, err = parseZonalType(diskTypeRef, zone, diskTypes); err != nil {
		return nil, err
	}
	return boot, nil
}

func (h *Handler) matchInstances(method string, at scope, rest []string) endpoint {
	caller := httpapi.Caller
	switch {
	case len(rest) == 0 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			instances, err := h.Compute.ListInstances(r.Context(), caller(r), at.project, at.zone)
			if err != nil {
				return nil, err
			}
			return page(h, r, "compute#instanceList", h.collectionURL(at, domain.Instances), instances, h.renderInstance)
		}
	case len(rest) == 0 && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.insertInstance(w, r, at) }
	case len(rest) == 1 && method == http.MethodPost && rest[0] == "bulkInsert":
		return unsupported("creating instances in bulk")
	case len(rest) == 1 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.GetInstance(r.Context(), caller(r), at.project, at.zone, rest[0])
			if err != nil {
				return nil, err
			}
			return h.renderInstance(found), nil
		}
	case len(rest) == 1 && method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			ref, err := h.Compute.DeleteInstance(r.Context(), caller(r), at.project, at.zone, rest[0])
			return h.started(r, at, ref, err)
		}
	case len(rest) == 1 && (method == http.MethodPatch || method == http.MethodPut):
		return unsupported("changing an instance other than by start, stop, reset, setMetadata, setLabels, setTags, attachDisk and detachDisk")
	case len(rest) == 2 && method == http.MethodGet:
		return h.matchInstanceRead(at, rest[0], rest[1])
	case len(rest) == 2 && (method == http.MethodPost || method == http.MethodPatch):
		return h.matchInstanceAction(at, rest[0], rest[1])
	}
	return nil
}

func (h *Handler) matchInstanceRead(at scope, name, what string) endpoint {
	switch what {
	case "serialPort":
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return h.serialPort(r, at, name) }
	case "screenshot":
		return unsupported("screenshots")
	case "getGuestAttributes":
		return unsupported("guest attributes")
	case "getEffectiveFirewalls":
		return unsupported("listing the effective firewall rules of an instance")
	case "getShieldedInstanceIdentity":
		return unsupported("shielded instances")
	case "getIamPolicy":
		return unsupported("IAM policies on instances")
	case "referrers":
		return unsupported("listing the referrers of an instance")
	}
	return nil
}

// unsupportedInstanceActions names the feature behind each method of an instance the platform
// does not implement.
var unsupportedInstanceActions = map[string]string{
	"setMachineType": "changing the machine type of an instance", "setMachineResources": "guest accelerators",
	"setMinCpuPlatform": "a minimum CPU platform", "setServiceAccount": "changing the service account of an instance",
	"setScheduling": "changing the scheduling of an instance", "updateShieldedInstanceConfig": "shielded instances",
	"setShieldedInstanceIntegrityPolicy": "shielded instances", "suspend": "suspending an instance", "resume": "suspending an instance",
	"simulateMaintenanceEvent": "maintenance events", "performMaintenance": "maintenance events",
	"setDeletionProtection": "deletion protection", "updateAccessConfig": "changing an access configuration in place", "updateNetworkInterface": "changing the network interface of an instance",
	"setDiskAutoDelete": "changing whether a disk is deleted with its instance", "setName": "renaming an instance",
	"addResourcePolicies": "resource policies", "removeResourcePolicies": "resource policies",
	"startWithEncryptionKey": "customer-supplied encryption keys", "updateDisplayDevice": "display devices",
	"sendDiagnosticInterrupt": "diagnostic interrupts", "setIamPolicy": "IAM policies on instances",
	"testIamPermissions": "IAM policies on instances", "setSecurityPolicy": "security policies",
	"addNetworkInterface": "an instance with several network interfaces", "deleteNetworkInterface": "an instance with several network interfaces",
	"reportHostAsFaulty": "maintenance events",
}

func (h *Handler) matchInstanceAction(at scope, name, action string) endpoint {
	power := func(change func(*http.Request) (any, error)) endpoint {
		return func(_ http.ResponseWriter, r *http.Request) (any, error) { return change(r) }
	}
	caller := httpapi.Caller
	switch action {
	case "start":
		return power(func(r *http.Request) (any, error) {
			ref, err := h.Compute.StartInstance(r.Context(), caller(r), at.project, at.zone, name)
			return h.started(r, at, ref, err)
		})
	case "stop":
		return power(func(r *http.Request) (any, error) {
			ref, err := h.Compute.StopInstance(r.Context(), caller(r), at.project, at.zone, name)
			return h.started(r, at, ref, err)
		})
	case "reset":
		return power(func(r *http.Request) (any, error) {
			ref, err := h.Compute.ResetInstance(r.Context(), caller(r), at.project, at.zone, name)
			return h.started(r, at, ref, err)
		})
	case "detachDisk":
		return power(func(r *http.Request) (any, error) {
			ref, err := h.Compute.DetachDisk(r.Context(), caller(r), at.project, at.zone, name, r.URL.Query().Get("deviceName"))
			return h.started(r, at, ref, err)
		})
	case "attachDisk":
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.attachDisk(w, r, at, name) }
	case "addAccessConfig":
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.addAccessConfig(w, r, at, name) }
	case "deleteAccessConfig":
		return power(func(r *http.Request) (any, error) {
			query := r.URL.Query()
			if err := checkInterfaceName(query.Get("networkInterface")); err != nil {
				return nil, err
			}
			ref, err := h.Compute.DeleteAccessConfig(r.Context(), caller(r), at.project, at.zone, name, query.Get("accessConfig"))
			return h.started(r, at, ref, err)
		})
	case "setMetadata":
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.setInstanceMetadata(w, r, at, name)
		}
	case "setTags":
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.setInstanceTags(w, r, at, name) }
	case "setLabels":
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.setInstanceLabels(w, r, at, name) }
	}
	if feature, known := unsupportedInstanceActions[action]; known {
		return unsupported(feature)
	}
	return nil
}

func (h *Handler) attachDisk(w http.ResponseWriter, r *http.Request, at scope, name string) (any, error) {
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	if err := body.refuse(map[string]string{"initializeParams": "creating a disk while attaching it"}); err != nil {
		return nil, err
	}
	attached, err := readAttachedDisk(body)
	if err != nil {
		return nil, err
	}
	switch {
	case attached.Disk == "":
		return nil, apierror.New(apierror.InvalidArgument, "field %q is required", "source")
	case attached.Boot:
		return nil, apierror.New(apierror.InvalidArgument, "an instance keeps the boot disk it was created with")
	}
	ref, err := h.Compute.AttachDisk(r.Context(), httpapi.Caller(r), at.project, at.zone, name, attached)
	return h.started(r, at, ref, err)
}

func (h *Handler) addAccessConfig(w http.ResponseWriter, r *http.Request, at scope, name string) (any, error) {
	if err := checkInterfaceName(r.URL.Query().Get("networkInterface")); err != nil {
		return nil, err
	}
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	config, err := readAccessConfig(body)
	if err != nil {
		return nil, err
	}
	ref, err := h.Compute.AddAccessConfig(r.Context(), httpapi.Caller(r), at.project, at.zone, name, config)
	return h.started(r, at, ref, err)
}

// checkInterfaceName refuses an interface other than the one an instance has.
func checkInterfaceName(nic string) error {
	if nic != interfaceName {
		return apierror.New(apierror.InvalidArgument, "an instance has one network interface, %q, not %q", interfaceName, nic)
	}
	return nil
}

func (h *Handler) setInstanceMetadata(w http.ResponseWriter, r *http.Request, at scope, name string) (any, error) {
	var body instanceMetadata
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	items := make([]domain.MetadataItem, 0, len(body.Items))
	for _, item := range body.Items {
		items = append(items, domain.MetadataItem(item))
	}
	ref, err := h.Compute.SetInstanceMetadata(r.Context(), httpapi.Caller(r), at.project, at.zone, name, items, body.Fingerprint)
	return h.started(r, at, ref, err)
}

func (h *Handler) setInstanceTags(w http.ResponseWriter, r *http.Request, at scope, name string) (any, error) {
	var body instanceTags
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	ref, err := h.Compute.SetInstanceTags(r.Context(), httpapi.Caller(r), at.project, at.zone, name, body.Items, body.Fingerprint)
	return h.started(r, at, ref, err)
}

func (h *Handler) setInstanceLabels(w http.ResponseWriter, r *http.Request, at scope, name string) (any, error) {
	var body struct {
		Labels           map[string]string `json:"labels"`
		LabelFingerprint string            `json:"labelFingerprint"`
	}
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	ref, err := h.Compute.SetInstanceLabels(r.Context(), httpapi.Caller(r), at.project, at.zone, name, body.Labels, body.LabelFingerprint)
	return h.started(r, at, ref, err)
}

type serialPortOutput struct {
	Kind     string `json:"kind"`
	Contents string `json:"contents"`
	Start    string `json:"start"`
	Next     string `json:"next"`
	SelfLink string `json:"selfLink"`
}

// queryNumber reads a whole number from a query parameter that states one.
func queryNumber(r *http.Request, name string, fallback int64) (int64, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, apierror.New(apierror.InvalidArgument, "parameter %q must be a whole number", name)
	}
	return value, nil
}

// enterConsole counts one more serial port read of a caller and reports whether the caller is
// within its share. The matching leaveConsole must follow in every case.
func (h *Handler) enterConsole(caller string) bool {
	h.consoleMutex.Lock()
	defer h.consoleMutex.Unlock()
	if h.reading == nil {
		h.reading = map[string]int{}
	}
	h.reading[caller]++
	return h.reading[caller] <= maxConsoleReadsPerCaller
}

func (h *Handler) leaveConsole(caller string) {
	h.consoleMutex.Lock()
	defer h.consoleMutex.Unlock()
	if h.reading[caller]--; h.reading[caller] == 0 {
		delete(h.reading, caller)
	}
}

func (h *Handler) serialPort(r *http.Request, at scope, name string) (any, error) {
	port, err := queryNumber(r, "port", compute.SerialPort)
	if err != nil {
		return nil, err
	}
	start, err := queryNumber(r, "start", 0)
	if err != nil {
		return nil, err
	}
	caller := httpapi.Caller(r).UniqueID
	defer h.leaveConsole(caller)
	if !h.enterConsole(caller) {
		return nil, apierror.New(apierror.ResourceExhausted,
			"too many reads of serial ports at once: a caller reads at most %d at a time", maxConsoleReadsPerCaller)
	}
	output, err := h.Compute.GetSerialPortOutput(r.Context(), httpapi.Caller(r), at.project, at.zone, name, int(port), start)
	if err != nil {
		return nil, err
	}
	return serialPortOutput{
		Kind: "compute#serialPortOutput", Contents: output.Contents, Start: formatInt(output.Start), Next: formatInt(output.Next),
		SelfLink: h.resourceURL(at, domain.Instances, name) + "/serialPort",
	}, nil
}

func (h *Handler) aggregatedInstances(r *http.Request, at scope) (any, error) {
	byZone, err := h.Compute.AggregatedInstances(r.Context(), httpapi.Caller(r), at.project)
	if err != nil {
		return nil, err
	}
	return aggregateByZone(h, at, "compute#instanceAggregatedList", string(domain.Instances), func(zone string) []instance {
		rendered := make([]instance, 0, len(byZone[zone]))
		for _, item := range byZone[zone] {
			rendered = append(rendered, h.renderInstance(item))
		}
		return rendered
	}), nil
}
