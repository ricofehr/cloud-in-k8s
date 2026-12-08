package iamv1

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/iam"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/httpapi"
)

type serviceAccount struct {
	Name           string `json:"name,omitempty"`
	ProjectID      string `json:"projectId,omitempty"`
	UniqueID       string `json:"uniqueId,omitempty"`
	Email          string `json:"email,omitempty"`
	DisplayName    string `json:"displayName,omitempty"`
	Description    string `json:"description,omitempty"`
	OAuth2ClientID string `json:"oauth2ClientId,omitempty"`
	Disabled       bool   `json:"disabled,omitempty"`
}

func accountName(account domain.ServiceAccount) string {
	return "projects/" + account.ProjectID + "/serviceAccounts/" + account.Email()
}

func renderAccount(account domain.ServiceAccount) serviceAccount {
	return serviceAccount{
		Name: accountName(account), ProjectID: account.ProjectID, UniqueID: account.UniqueID,
		Email: account.Email(), DisplayName: account.DisplayName, Description: account.Description,
		OAuth2ClientID: account.UniqueID, Disabled: account.Disabled,
	}
}

func (h *Handler) createAccount(w http.ResponseWriter, r *http.Request, projectID string) (any, error) {
	var request struct {
		AccountID      string         `json:"accountId"`
		ServiceAccount serviceAccount `json:"serviceAccount"`
	}
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return nil, err
	}
	account, err := h.IAM.CreateServiceAccount(r.Context(), httpapi.Caller(r), domain.ServiceAccount{
		ProjectID: projectID, AccountID: request.AccountID,
		DisplayName: request.ServiceAccount.DisplayName, Description: request.ServiceAccount.Description,
	})
	if err != nil {
		return nil, err
	}
	return renderAccount(account), nil
}

func (h *Handler) getAccount(r *http.Request, ref accountRef) (any, error) {
	account, err := h.IAM.GetServiceAccount(r.Context(), httpapi.Caller(r), ref.projectID, ref.account)
	if err != nil {
		return nil, err
	}
	return renderAccount(account), nil
}

func (h *Handler) listAccounts(r *http.Request, projectID string) (any, error) {
	accounts, err := h.IAM.ListServiceAccounts(r.Context(), httpapi.Caller(r), projectID)
	if err != nil {
		return nil, err
	}
	page, next, err := httpapi.Paginate(accounts, r.URL.Query())
	if err != nil {
		return nil, err
	}
	response := struct {
		Accounts      []serviceAccount `json:"accounts,omitempty"`
		NextPageToken string           `json:"nextPageToken,omitempty"`
	}{NextPageToken: next}
	for _, account := range page {
		response.Accounts = append(response.Accounts, renderAccount(account))
	}
	return response, nil
}

// patchAccount implements serviceAccounts.patch: only the fields named in updateMask change.
func (h *Handler) patchAccount(w http.ResponseWriter, r *http.Request, ref accountRef) (any, error) {
	var request struct {
		ServiceAccount serviceAccount `json:"serviceAccount"`
		UpdateMask     string         `json:"updateMask"`
	}
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return nil, err
	}
	var patch iam.ServiceAccountPatch
	for _, field := range strings.Split(request.UpdateMask, ",") {
		switch strings.TrimSpace(field) {
		case "displayName", "display_name":
			patch.DisplayName = &request.ServiceAccount.DisplayName
		case "description":
			patch.Description = &request.ServiceAccount.Description
		default:
			return nil, invalidArgument("updateMask must list displayName and/or description, got %q", request.UpdateMask)
		}
	}
	account, err := h.IAM.PatchServiceAccount(r.Context(), httpapi.Caller(r), ref.projectID, ref.account, patch)
	if err != nil {
		return nil, err
	}
	return renderAccount(account), nil
}

// updateAccount implements serviceAccounts.update, which replaces the display name and description.
func (h *Handler) updateAccount(w http.ResponseWriter, r *http.Request, ref accountRef) (any, error) {
	var request serviceAccount
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return nil, err
	}
	patch := iam.ServiceAccountPatch{DisplayName: &request.DisplayName, Description: &request.Description}
	account, err := h.IAM.PatchServiceAccount(r.Context(), httpapi.Caller(r), ref.projectID, ref.account, patch)
	if err != nil {
		return nil, err
	}
	return renderAccount(account), nil
}

const (
	credentialsFile  = "TYPE_GOOGLE_CREDENTIALS_FILE"
	rsa2048          = "KEY_ALG_RSA_2048"
	publicKeyX509    = "TYPE_X509_PEM_FILE"
	publicKeyRaw     = "TYPE_RAW_PUBLIC_KEY"
	keyTypeUser      = "USER_MANAGED"
	keyTypeSystem    = "SYSTEM_MANAGED"
	unspecifiedValue = "_UNSPECIFIED"
)

type serviceAccountKey struct {
	Name            string `json:"name"`
	PrivateKeyType  string `json:"privateKeyType,omitempty"`
	PrivateKeyData  string `json:"privateKeyData,omitempty"`
	PublicKeyData   string `json:"publicKeyData,omitempty"`
	KeyAlgorithm    string `json:"keyAlgorithm"`
	KeyOrigin       string `json:"keyOrigin"`
	KeyType         string `json:"keyType"`
	ValidAfterTime  string `json:"validAfterTime"`
	ValidBeforeTime string `json:"validBeforeTime"`
}

func renderKey(key domain.Key) serviceAccountKey {
	return serviceAccountKey{
		Name:         "projects/" + key.ProjectID + "/serviceAccounts/" + domain.Email(key.AccountID, key.ProjectID) + "/keys/" + key.ID,
		KeyAlgorithm: rsa2048, KeyOrigin: "GOOGLE_PROVIDED", KeyType: keyTypeUser,
		ValidAfterTime:  key.ValidAfter.UTC().Format(time.RFC3339),
		ValidBeforeTime: key.ValidBefore.UTC().Format(time.RFC3339),
	}
}

func unspecified(value string) bool { return value == "" || strings.HasSuffix(value, unspecifiedValue) }

func (h *Handler) createKey(w http.ResponseWriter, r *http.Request, ref accountRef) (any, error) {
	var request struct {
		PrivateKeyType string `json:"privateKeyType"`
		KeyAlgorithm   string `json:"keyAlgorithm"`
	}
	if err := httpapi.DecodeJSON(w, r, &request); err != nil {
		return nil, err
	}
	if !unspecified(request.PrivateKeyType) && request.PrivateKeyType != credentialsFile {
		return nil, httpapi.Unimplemented("private key type " + request.PrivateKeyType)
	}
	if !unspecified(request.KeyAlgorithm) && request.KeyAlgorithm != rsa2048 {
		return nil, httpapi.Unimplemented("key algorithm " + request.KeyAlgorithm)
	}
	created, err := h.IAM.CreateKey(r.Context(), httpapi.Caller(r), ref.projectID, ref.account)
	if err != nil {
		return nil, err
	}
	response := renderKey(created.Key)
	response.PrivateKeyType = credentialsFile
	response.PrivateKeyData = base64.StdEncoding.EncodeToString(created.KeyFile)
	return response, nil
}

func (h *Handler) getKey(r *http.Request, ref accountRef, keyID string) (any, error) {
	key, err := h.IAM.GetKey(r.Context(), httpapi.Caller(r), ref.projectID, ref.account, keyID)
	if err != nil {
		return nil, err
	}
	response := renderKey(key)
	switch publicKeyType := r.URL.Query().Get("publicKeyType"); {
	case unspecified(publicKeyType) || publicKeyType == "TYPE_NONE":
	case publicKeyType == publicKeyX509:
		response.PublicKeyData = base64.StdEncoding.EncodeToString(key.CertificatePEM)
	case publicKeyType == publicKeyRaw:
		rawPEM, err := rawPublicKey(key.CertificatePEM)
		if err != nil {
			return nil, err
		}
		response.PublicKeyData = base64.StdEncoding.EncodeToString(rawPEM)
	default:
		return nil, invalidArgument("unknown publicKeyType %q", publicKeyType)
	}
	return response, nil
}

func (h *Handler) listKeys(r *http.Request, ref accountRef) (any, error) {
	keys, err := h.IAM.ListKeys(r.Context(), httpapi.Caller(r), ref.projectID, ref.account)
	if err != nil {
		return nil, err
	}
	response := struct {
		Keys []serviceAccountKey `json:"keys,omitempty"`
	}{}
	if wanted := r.URL.Query()["keyTypes"]; len(wanted) > 0 && !slices.Contains(wanted, keyTypeUser) {
		if !slices.Contains(wanted, keyTypeSystem) {
			return nil, invalidArgument("unknown keyTypes %q", wanted)
		}
		return response, nil
	}
	for _, key := range keys {
		response.Keys = append(response.Keys, renderKey(key))
	}
	return response, nil
}

// rawPublicKey extracts the PEM-encoded public key of a certificate.
func rawPublicKey(certificatePEM []byte) ([]byte, error) {
	block, _ := pem.Decode(certificatePEM)
	if block == nil {
		return nil, errors.New("stored key certificate is not PEM encoded")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKIXPublicKey(certificate.PublicKey)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}
