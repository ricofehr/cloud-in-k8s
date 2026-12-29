package sqlv1beta4

import (
	"encoding/json"
	"net/http"
	"time"

	appsql "github.com/ricofehr/cloud-in-k8s/internal/application/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	computedomain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

type ipMapping struct {
	Type      string `json:"type"`
	IPAddress string `json:"ipAddress"`
}

type sslCertBody struct {
	Kind             string `json:"kind"`
	Cert             string `json:"cert,omitempty"`
	CommonName       string `json:"commonName,omitempty"`
	SHA1Fingerprint  string `json:"sha1Fingerprint,omitempty"`
	CertSerialNumber string `json:"certSerialNumber,omitempty"`
	ExpirationTime   string `json:"expirationTime,omitempty"`
}

// instanceBody is a Cloud SQL instance as the API returns it.
type instanceBody struct {
	Kind             string         `json:"kind"`
	State            string         `json:"state"`
	DatabaseVersion  string         `json:"databaseVersion"`
	Settings         map[string]any `json:"settings"`
	InstanceType     string         `json:"instanceType"`
	BackendType      string         `json:"backendType"`
	IPAddresses      []ipMapping    `json:"ipAddresses,omitempty"`
	ServerCaCert     *sslCertBody   `json:"serverCaCert,omitempty"`
	Project          string         `json:"project"`
	Name             string         `json:"name"`
	Region           string         `json:"region"`
	GCEZone          string         `json:"gceZone,omitempty"`
	SecondaryGCEZone string         `json:"secondaryGceZone,omitempty"`
	ConnectionName   string         `json:"connectionName"`
	CreateTime       string         `json:"createTime,omitempty"`
	SelfLink         string         `json:"selfLink"`
}

// instanceRequest is what an insert, a patch or an update sends: the members the platform
// reads, and the ones it refuses.
type instanceRequest struct {
	Name            string          `json:"name"`
	Region          string          `json:"region"`
	DatabaseVersion string          `json:"databaseVersion"`
	Settings        json.RawMessage `json:"settings"`

	RootPassword                string          `json:"rootPassword"`
	MasterInstanceName          string          `json:"masterInstanceName"`
	ReplicaNames                []string        `json:"replicaNames"`
	FailoverReplica             *struct{}       `json:"failoverReplica"`
	DiskEncryptionConfiguration json.RawMessage `json:"diskEncryptionConfiguration"`
	ReplicaConfiguration        json.RawMessage `json:"replicaConfiguration"`
	OnPremisesConfiguration     json.RawMessage `json:"onPremisesConfiguration"`
}

func present(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null" && string(raw) != "{}"
}

// refuseUnsupported refuses the members of an instance that ask for a feature the platform does
// not have.
func (r instanceRequest) refuseUnsupported() error {
	switch {
	case present(r.DiskEncryptionConfiguration):
		return apierror.New(apierror.InvalidArgument, "diskEncryptionConfiguration is not supported: customer-managed encryption keys are not available")
	case present(r.ReplicaConfiguration):
		return apierror.New(apierror.InvalidArgument, "replicaConfiguration is not supported: read replicas are not available")
	case present(r.OnPremisesConfiguration):
		return apierror.New(apierror.InvalidArgument, "onPremisesConfiguration is not supported")
	}
	return nil
}

func (h *Handler) renderInstance(instance domain.Instance) instanceBody {
	body := instanceBody{
		Kind: "sql#instance", State: instance.ReportedState(), DatabaseVersion: instance.DatabaseVersion,
		Settings: renderSettings(instance.Settings), InstanceType: domain.InstanceType, BackendType: domain.BackendType,
		Project: instance.ProjectID, Name: instance.Name, Region: instance.Region,
		GCEZone: instance.GCEZone, SecondaryGCEZone: instance.SecondaryGCEZone,
		ConnectionName: instance.ProjectID + ":" + instance.Region + ":" + instance.Name,
		SelfLink:       h.instanceURL(instance.ProjectID, instance.Name),
	}
	if !instance.CreationTime.IsZero() {
		body.CreateTime = instance.CreationTime.UTC().Format(time.RFC3339Nano)
	}
	for _, address := range instance.IPAddresses {
		body.IPAddresses = append(body.IPAddresses, ipMapping{Type: address.Type, IPAddress: address.Address})
	}
	if ca := instance.ServerCA; ca != nil {
		body.ServerCaCert = &sslCertBody{
			Kind: "sql#sslCert", Cert: ca.Cert, CommonName: ca.CommonName, SHA1Fingerprint: ca.SHA1Fingerprint,
			CertSerialNumber: ca.CertSerialNumber, ExpirationTime: ca.ExpirationTime.UTC().Format(time.RFC3339Nano),
		}
	}
	return body
}

func (h *Handler) insertInstance(w http.ResponseWriter, r *http.Request, project string) (any, error) {
	var body instanceRequest
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	if err := body.refuseUnsupported(); err != nil {
		return nil, err
	}
	var settings domain.Settings
	if len(body.Settings) > 0 {
		var err error
		if settings, err = decodeSettings(body.Settings); err != nil {
			return nil, err
		}
	}
	request := domain.InsertRequest{
		Instance: domain.Instance{
			Meta: computedomain.Meta{ProjectID: project, Name: body.Name}, Region: body.Region,
			DatabaseVersion: body.DatabaseVersion, Settings: settings,
		},
		RootPassword: body.RootPassword, MasterInstanceName: body.MasterInstanceName, ReplicaNames: body.ReplicaNames,
	}
	if body.FailoverReplica != nil {
		request.FailoverReplica = "set"
	}
	op, err := h.SQL.InsertInstance(r.Context(), caller(r), request)
	return h.started(r, op, err)
}

func (h *Handler) getInstance(r *http.Request, project, name string) (any, error) {
	instance, err := h.SQL.GetInstance(r.Context(), caller(r), project, name)
	if err != nil {
		return nil, err
	}
	return h.renderInstance(instance), nil
}

type instancesList struct {
	Kind          string         `json:"kind"`
	Items         []instanceBody `json:"items,omitempty"`
	NextPageToken string         `json:"nextPageToken,omitempty"`
}

func (h *Handler) listInstances(r *http.Request, project string) (any, error) {
	instances, err := h.SQL.ListInstances(r.Context(), caller(r), project)
	if err != nil {
		return nil, err
	}
	page, next, err := httpapi.PaginateBy(instances, r.URL.Query(), "maxResults")
	if err != nil {
		return nil, err
	}
	list := instancesList{Kind: "sql#instancesList", NextPageToken: next}
	for _, instance := range page {
		list.Items = append(list.Items, h.renderInstance(instance))
	}
	return list, nil
}

// patchInstance merges the settings of the body onto the current ones.
func (h *Handler) patchInstance(w http.ResponseWriter, r *http.Request, project, name string) (any, error) {
	var body instanceRequest
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	if err := body.refuseUnsupported(); err != nil {
		return nil, err
	}
	propose := func(current domain.Settings) (domain.Settings, error) { return current, nil }
	if len(body.Settings) > 0 {
		propose = func(current domain.Settings) (domain.Settings, error) { return patchSettings(current, body.Settings) }
	}
	op, err := h.SQL.UpdateInstance(r.Context(), caller(r), project, name,
		appsql.Update{DatabaseVersion: body.DatabaseVersion, Region: body.Region, Settings: propose})
	return h.started(r, op, err)
}

// updateInstance replaces the settings with the ones of the body.
func (h *Handler) updateInstance(w http.ResponseWriter, r *http.Request, project, name string) (any, error) {
	var body instanceRequest
	if err := httpapi.DecodeJSON(w, r, &body); err != nil {
		return nil, err
	}
	if err := body.refuseUnsupported(); err != nil {
		return nil, err
	}
	if len(body.Settings) == 0 {
		return nil, apierror.New(apierror.InvalidArgument, "settings are required to update an instance")
	}
	propose := func(domain.Settings) (domain.Settings, error) { return decodeSettings(body.Settings) }
	op, err := h.SQL.UpdateInstance(r.Context(), caller(r), project, name,
		appsql.Update{DatabaseVersion: body.DatabaseVersion, Region: body.Region, Settings: propose})
	return h.started(r, op, err)
}

func (h *Handler) deleteInstance(r *http.Request, project, name string) (any, error) {
	op, err := h.SQL.DeleteInstance(r.Context(), caller(r), project, name)
	return h.started(r, op, err)
}

func (h *Handler) restartInstance(r *http.Request, project, name string) (any, error) {
	op, err := h.SQL.RestartInstance(r.Context(), caller(r), project, name)
	return h.started(r, op, err)
}

type connectSettingsBody struct {
	Kind            string       `json:"kind"`
	ServerCaCert    *sslCertBody `json:"serverCaCert,omitempty"`
	IPAddresses     []ipMapping  `json:"ipAddresses,omitempty"`
	Region          string       `json:"region"`
	DatabaseVersion string       `json:"databaseVersion"`
	BackendType     string       `json:"backendType"`
	PSCEnabled      bool         `json:"pscEnabled"`
}

func (h *Handler) connectSettings(r *http.Request, project, name string) (any, error) {
	instance, err := h.SQL.ConnectSettings(r.Context(), caller(r), project, name)
	if err != nil {
		return nil, err
	}
	rendered := h.renderInstance(instance)
	return connectSettingsBody{
		Kind: "sql#connectSettings", ServerCaCert: rendered.ServerCaCert, IPAddresses: rendered.IPAddresses,
		Region: instance.Region, DatabaseVersion: instance.DatabaseVersion, BackendType: domain.BackendType,
	}, nil
}
