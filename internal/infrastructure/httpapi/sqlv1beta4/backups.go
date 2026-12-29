package sqlv1beta4

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	appsql "github.com/ricofehr/cloud-in-k8s/internal/application/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

// backupKindPhysical is what Cloud SQL calls a backup of the files of the database, which every
// backup here is.
const backupKindPhysical = "PHYSICAL"

// backupRunBody is a backup run as the API returns it.
type backupRunBody struct {
	Kind            string              `json:"kind"`
	Status          string              `json:"status"`
	EnqueuedTime    string              `json:"enqueuedTime"`
	ID              string              `json:"id"`
	StartTime       string              `json:"startTime,omitempty"`
	EndTime         string              `json:"endTime,omitempty"`
	WindowStartTime string              `json:"windowStartTime,omitempty"`
	Type            string              `json:"type"`
	Description     string              `json:"description,omitempty"`
	Error           *operationErrorBody `json:"error,omitempty"`
	Instance        string              `json:"instance"`
	SelfLink        string              `json:"selfLink"`
	BackupKind      string              `json:"backupKind"`
}

func formatTime(moment time.Time) string {
	if moment.IsZero() {
		return ""
	}
	return moment.UTC().Format(time.RFC3339Nano)
}

func (h *Handler) renderBackupRun(project string, run domain.BackupRun) backupRunBody {
	id := strconv.FormatInt(run.ID, 10)
	body := backupRunBody{
		Kind: "sql#backupRun", Status: run.Status, EnqueuedTime: formatTime(time.UnixMilli(run.ID)), ID: id,
		StartTime: formatTime(run.StartTime), EndTime: formatTime(run.EndTime), WindowStartTime: formatTime(run.StartTime),
		Type: run.Type, Description: run.Description, Instance: run.Instance, BackupKind: backupKindPhysical,
		SelfLink: h.instanceURL(project, run.Instance) + "/" + backupRunsCollection + "/" + id,
	}
	if run.ErrorMessage != "" {
		body.Error = &operationErrorBody{Kind: "sql#operationError", Code: string(apierror.Internal), Message: run.ErrorMessage}
	}
	return body
}

type backupRunsList struct {
	Kind          string          `json:"kind"`
	Items         []backupRunBody `json:"items,omitempty"`
	NextPageToken string          `json:"nextPageToken,omitempty"`
}

func (h *Handler) matchBackupRuns(method, project, instance string, rest []string) endpoint {
	switch {
	case len(rest) == 0 && method == http.MethodPost:
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			return h.insertBackupRun(w, r, project, instance)
		}
	case len(rest) == 0 && method == http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return h.listBackupRuns(r, project, instance)
		}
	case len(rest) != 1:
		return nil
	}
	id := rest[0]
	switch method {
	case http.MethodGet:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return h.getBackupRun(r, project, instance, id)
		}
	case http.MethodDelete:
		return func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return h.deleteBackupRun(r, project, instance, id)
		}
	}
	return nil
}

func (h *Handler) insertBackupRun(w http.ResponseWriter, r *http.Request, project, instance string) (any, error) {
	var body struct {
		Description string `json:"description"`
	}
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	op, err := h.SQL.InsertBackupRun(r.Context(), caller(r), project, instance, body.Description)
	return h.started(r, op, err)
}

func (h *Handler) getBackupRun(r *http.Request, project, instance, id string) (any, error) {
	run, err := h.SQL.GetBackupRun(r.Context(), caller(r), project, instance, id)
	if err != nil {
		return nil, err
	}
	return h.renderBackupRun(project, run), nil
}

func (h *Handler) listBackupRuns(r *http.Request, project, instance string) (any, error) {
	runs, err := h.SQL.ListBackupRuns(r.Context(), caller(r), project, instance)
	if err != nil {
		return nil, err
	}
	page, next, err := httpapi.PaginateBy(runs, r.URL.Query(), "maxResults")
	if err != nil {
		return nil, err
	}
	list := backupRunsList{Kind: "sql#backupRunsList", NextPageToken: next}
	for _, run := range page {
		list.Items = append(list.Items, h.renderBackupRun(project, run))
	}
	return list, nil
}

func (h *Handler) deleteBackupRun(r *http.Request, project, instance, id string) (any, error) {
	op, err := h.SQL.DeleteBackupRun(r.Context(), caller(r), project, instance, id)
	return h.started(r, op, err)
}

// restoreBackupBody is what instances.restoreBackup sends. The id of the run is an int64,
// which clients write as a string or a number.
type restoreBackupBody struct {
	RestoreBackupContext struct {
		BackupRunID json.Number `json:"backupRunId"`
		InstanceID  string      `json:"instanceId"`
		Project     string      `json:"project"`
	} `json:"restoreBackupContext"`
}

func (h *Handler) restoreBackup(w http.ResponseWriter, r *http.Request, project, instance string) (any, error) {
	var body restoreBackupBody
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	context := body.RestoreBackupContext
	if context.BackupRunID == "" {
		return nil, apierror.New(apierror.InvalidArgument, "restoreBackupContext.backupRunId is required")
	}
	op, err := h.SQL.RestoreBackup(r.Context(), caller(r), project, instance,
		appsql.RestoreRequest{Project: context.Project, Instance: context.InstanceID, BackupRunID: context.BackupRunID.String()})
	return h.started(r, op, err)
}

// cloneBody is what instances.clone sends.
type cloneBody struct {
	CloneContext struct {
		DestinationInstanceName string          `json:"destinationInstanceName"`
		PointInTime             string          `json:"pointInTime"`
		AllocatedIPRange        string          `json:"allocatedIpRange"`
		DatabaseNames           []string        `json:"databaseNames"`
		BinLogCoordinates       json.RawMessage `json:"binLogCoordinates"`
	} `json:"cloneContext"`
}

func (h *Handler) cloneInstance(w http.ResponseWriter, r *http.Request, project, source string) (any, error) {
	var body cloneBody
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	context := body.CloneContext
	if present(context.BinLogCoordinates) {
		return nil, apierror.New(apierror.InvalidArgument, "binLogCoordinates is not supported: use pointInTime")
	}
	request := domain.CloneRequest{
		Destination: context.DestinationInstanceName, AllocatedIPRange: context.AllocatedIPRange, DatabaseNames: context.DatabaseNames,
	}
	if context.PointInTime != "" {
		moment, err := time.Parse(time.RFC3339, context.PointInTime)
		if err != nil {
			return nil, apierror.New(apierror.InvalidArgument, "cloneContext.pointInTime %q must be an RFC 3339 time", context.PointInTime)
		}
		request.PointInTime = moment
	}
	op, err := h.SQL.CloneInstance(r.Context(), caller(r), project, source, request)
	return h.started(r, op, err)
}
