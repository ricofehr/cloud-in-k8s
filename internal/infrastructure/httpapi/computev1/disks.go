package computev1

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/ricofehr/gcp-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/gcp-in-k8s/internal/domain/compute"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/httpapi"
)

const blockSize = "4096"

type disk struct {
	Kind              string            `json:"kind"`
	ID                string            `json:"id"`
	CreationTimestamp string            `json:"creationTimestamp"`
	Name              string            `json:"name"`
	Description       string            `json:"description,omitempty"`
	SizeGB            string            `json:"sizeGb"`
	Zone              string            `json:"zone"`
	Status            string            `json:"status"`
	Type              string            `json:"type"`
	SourceImage       string            `json:"sourceImage,omitempty"`
	SourceImageID     string            `json:"sourceImageId,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	LabelFingerprint  string            `json:"labelFingerprint"`
	Users             []string          `json:"users,omitempty"`
	BlockSize         string            `json:"physicalBlockSizeBytes"`
	SelfLink          string            `json:"selfLink"`
}

func formatInt(value int64) string { return strconv.FormatInt(value, 10) }

func (h *Handler) renderDisk(d domain.Disk) disk {
	at := scope{project: d.ProjectID, zone: d.Zone}
	rendered := disk{
		Kind: "compute#disk", ID: formatID(d.ID), CreationTimestamp: formatTime(d.CreationTime), Name: d.Name,
		Description: d.Description, SizeGB: formatInt(d.SizeGB), Zone: h.zoneURL(d.ProjectID, d.Zone), Status: d.Status(),
		Type: h.typeURL(d.ProjectID, d.Zone, diskTypes, d.Type), Labels: d.Labels,
		LabelFingerprint: domain.LabelFingerprint(d.Labels), Users: d.Users, BlockSize: blockSize,
		SelfLink: h.resourceURL(at, domain.Disks, d.Name),
	}
	if d.SourceImage.Name != "" {
		rendered.SourceImage = h.imageURL(d.SourceImage.Project, d.SourceImage.Name)
		rendered.SourceImageID = formatID(d.SourceImageID)
	}
	return rendered
}

// readSize decodes a size field, which clients send as a number or as a decimal string.
func (f fields) readSize(name string) (int64, error) {
	raw, stated := f[name]
	if !stated || string(raw) == "null" {
		return 0, nil
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return 0, apierror.New(apierror.InvalidArgument, "field %q has an invalid value", name)
	}
	size, err := strconv.ParseInt(number.String(), 10, 64)
	if err != nil || size < 1 {
		return 0, apierror.New(apierror.InvalidArgument, "field %q must be a whole number of GB, at least 1", name)
	}
	return size, nil
}

// parseDiskType reads a disk type given as a bare name or as a path or URL ending in
// diskTypes/<name>, in the zone of the disk.
func parseDiskType(raw, zone string) (string, error) {
	if raw == "" || !strings.Contains(raw, "/") {
		return raw, nil
	}
	segments := strings.Split(strings.Trim(raw, "/"), "/")
	count := len(segments)
	if count < 4 || segments[count-2] != diskTypes || segments[count-4] != domain.ScopeZones || segments[count-3] != zone {
		return "", apierror.New(apierror.InvalidArgument, "%q is not a disk type of zone %q", raw, zone)
	}
	return segments[count-1], nil
}

func (h *Handler) matchDisks(method string, at scope, rest []string) endpoint {
	switch {
	case len(rest) == 0 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			disks, err := h.Compute.ListDisks(r.Context(), httpapi.Caller(r), at.project, at.zone)
			if err != nil {
				return nil, err
			}
			return page(h, r, "compute#diskList", h.collectionURL(at, domain.Disks), disks, h.renderDisk)
		}
	case len(rest) == 0 && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.insertDisk(w, r, at) }
	case len(rest) == 1 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			found, err := h.Compute.GetDisk(r.Context(), httpapi.Caller(r), at.project, at.zone, rest[0])
			if err != nil {
				return nil, err
			}
			return h.renderDisk(found), nil
		}
	case len(rest) == 1 && method == http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			ref, err := h.Compute.DeleteDisk(r.Context(), httpapi.Caller(r), at.project, at.zone, rest[0])
			return h.started(r, at, ref, err)
		}
	case len(rest) == 1 && method == http.MethodPatch:
		return unsupported("changing a disk other than by resize and setLabels")
	case len(rest) == 2 && method == http.MethodPost:
		return h.matchDiskAction(at, rest[0], rest[1])
	}
	return nil
}

func (h *Handler) matchDiskAction(at scope, name, action string) endpoint {
	switch action {
	case "resize":
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.resizeDisk(w, r, at, name) }
	case "setLabels":
		return func(w http.ResponseWriter, r *http.Request) (any, error) { return h.setDiskLabels(w, r, at, name) }
	case "createSnapshot":
		return unsupported("snapshots")
	case "addResourcePolicies", "removeResourcePolicies":
		return unsupported("resource policies")
	case "setIamPolicy", "testIamPermissions":
		return unsupported("IAM policies on disks")
	}
	return nil
}

func (h *Handler) insertDisk(w http.ResponseWriter, r *http.Request, at scope) (any, error) {
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	created := domain.Disk{Meta: domain.Meta{ProjectID: at.project}, Zone: at.zone}
	var diskTypeRef string
	sourceImage := r.URL.Query().Get("sourceImage")
	for name, target := range map[string]any{
		"name": &created.Name, "description": &created.Description, "type": &diskTypeRef,
		"sourceImage": &sourceImage, "labels": &created.Labels,
	} {
		if err := body.read(name, target); err != nil {
			return nil, err
		}
	}
	if err := body.refuse(map[string]string{
		"sourceDisk": "creating a disk from another disk", "sourceSnapshot": "snapshots",
		"sourceInstantSnapshot": "instant snapshots", "sourceStorageObject": "creating a disk from a storage object",
		"diskEncryptionKey": "customer-supplied encryption keys", "sourceImageEncryptionKey": "customer-supplied encryption keys",
		"replicaZones": "regional disks", "resourcePolicies": "resource policies", "licenses": "licenses",
		"provisionedIops": "provisioned IOPS", "provisionedThroughput": "provisioned throughput",
		"storagePool": "storage pools", "asyncPrimaryDisk": "disk replication", "multiWriter": "multi-writer disks",
	}); err != nil {
		return nil, err
	}
	if err := body.accept("physicalBlockSizeBytes", "physical block size", blockSize); err != nil {
		return nil, err
	}
	if created.SizeGB, err = body.readSize("sizeGb"); err != nil {
		return nil, err
	}
	if created.Type, err = parseDiskType(diskTypeRef, at.zone); err != nil {
		return nil, err
	}
	ref, err := h.Compute.InsertDisk(r.Context(), httpapi.Caller(r), created, sourceImage)
	return h.started(r, at, ref, err)
}

func (h *Handler) resizeDisk(w http.ResponseWriter, r *http.Request, at scope, name string) (any, error) {
	body, err := decodeFields(w, r)
	if err != nil {
		return nil, err
	}
	size, err := body.readSize("sizeGb")
	if err != nil {
		return nil, err
	}
	if size == 0 {
		return nil, apierror.New(apierror.InvalidArgument, "field %q is required", "sizeGb")
	}
	ref, err := h.Compute.ResizeDisk(r.Context(), httpapi.Caller(r), at.project, at.zone, name, size)
	return h.started(r, at, ref, err)
}

func (h *Handler) setDiskLabels(w http.ResponseWriter, r *http.Request, at scope, name string) (any, error) {
	var body struct {
		Labels           map[string]string `json:"labels"`
		LabelFingerprint string            `json:"labelFingerprint"`
	}
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	ref, err := h.Compute.SetDiskLabels(r.Context(), httpapi.Caller(r), at.project, at.zone, name, body.Labels, body.LabelFingerprint)
	return h.started(r, at, ref, err)
}

func (h *Handler) aggregatedDisks(r *http.Request, at scope) (any, error) {
	byZone, err := h.Compute.AggregatedDisks(r.Context(), httpapi.Caller(r), at.project)
	if err != nil {
		return nil, err
	}
	return aggregateByZone(h, at, "compute#diskAggregatedList", string(domain.Disks), func(zone string) []disk {
		rendered := make([]disk, 0, len(byZone[zone]))
		for _, item := range byZone[zone] {
			rendered = append(rendered, h.renderDisk(item))
		}
		return rendered
	}), nil
}
