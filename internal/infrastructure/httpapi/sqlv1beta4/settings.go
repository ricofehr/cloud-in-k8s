package sqlv1beta4

import (
	"encoding/json"
	"strconv"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

// maxUnusedBytes is what the custom resource holds of the settings that mean nothing here.
const maxUnusedBytes = 16384

// int64String is an int64 as Google's JSON carries it: a string, though a number is read too.
type int64String int64

func (n int64String) MarshalJSON() ([]byte, error) {
	return json.Marshal(strconv.FormatInt(int64(n), 10))
}

func (n *int64String) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		text = string(data)
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return apierror.New(apierror.InvalidArgument, "%s is not an integer", string(data))
	}
	*n = int64String(value)
	return nil
}

// int32Number is an int32 as Google's JSON carries it: a number, though a string is read too.
type int32Number int64

func (n int32Number) MarshalJSON() ([]byte, error) {
	return json.Marshal(int64(n))
}

func (n *int32Number) UnmarshalJSON(data []byte) error {
	var value int64String
	if err := value.UnmarshalJSON(data); err != nil {
		return err
	}
	*n = int32Number(value)
	return nil
}

type flagBody struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type aclEntry struct {
	Kind  string `json:"kind,omitempty"`
	Name  string `json:"name,omitempty"`
	Value string `json:"value"`
}

type ipConfigurationBody struct {
	IPv4Enabled        *bool      `json:"ipv4Enabled"`
	PrivateNetwork     string     `json:"privateNetwork,omitempty"`
	AllocatedIPRange   string     `json:"allocatedIpRange,omitempty"`
	AuthorizedNetworks []aclEntry `json:"authorizedNetworks,omitempty"`
	SSLMode            string     `json:"sslMode,omitempty"`
	RequireSSL         bool       `json:"requireSsl,omitempty"`
}

type retentionBody struct {
	RetentionUnit   string      `json:"retentionUnit,omitempty"`
	RetainedBackups int32Number `json:"retainedBackups,omitempty"`
}

type backupConfigurationBody struct {
	Kind                        string         `json:"kind,omitempty"`
	Enabled                     bool           `json:"enabled"`
	StartTime                   string         `json:"startTime,omitempty"`
	PointInTimeRecoveryEnabled  bool           `json:"pointInTimeRecoveryEnabled,omitempty"`
	TransactionLogRetentionDays int32Number    `json:"transactionLogRetentionDays,omitempty"`
	BackupRetentionSettings     *retentionBody `json:"backupRetentionSettings,omitempty"`
}

// settingsBody is the part of Google's Settings the platform acts on.
type settingsBody struct {
	Kind                      string                   `json:"kind,omitempty"`
	SettingsVersion           int64String              `json:"settingsVersion,omitempty"`
	Tier                      string                   `json:"tier,omitempty"`
	AvailabilityType          domain.Availability      `json:"availabilityType,omitempty"`
	ActivationPolicy          domain.ActivationPolicy  `json:"activationPolicy,omitempty"`
	DataDiskSizeGB            int64String              `json:"dataDiskSizeGb,omitempty"`
	DatabaseFlags             []flagBody               `json:"databaseFlags,omitempty"`
	DeletionProtectionEnabled bool                     `json:"deletionProtectionEnabled"`
	IPConfiguration           *ipConfigurationBody     `json:"ipConfiguration,omitempty"`
	BackupConfiguration       *backupConfigurationBody `json:"backupConfiguration,omitempty"`
	UserLabels                map[string]string        `json:"userLabels,omitempty"`
}

// nestedSettings are the objects of the settings whose own unknown members are kept too.
var nestedSettings = []string{"ipConfiguration", "backupConfiguration"}

// settingsDefaults are the values Google reports for settings this platform keeps no state for,
// when the caller never sent them.
var settingsDefaults = map[string]any{
	"storageAutoResize":      true,
	"storageAutoResizeLimit": "0",
	"dataDiskType":           "PD_SSD",
	"pricingPlan":            "PER_USE",
	"replicationType":        "SYNCHRONOUS",
}

// decodeSettings reads the settings an insert, a patch or an update carries. What the platform
// does not act on is kept as sent, and what it cannot honour is refused.
func decodeSettings(raw json.RawMessage) (domain.Settings, error) {
	var body settingsBody
	if err := json.Unmarshal(raw, &body); err != nil {
		return domain.Settings{}, apierror.New(apierror.InvalidArgument, "settings is not valid: %v", err)
	}
	if err := refuseUnsupported(raw); err != nil {
		return domain.Settings{}, err
	}
	unused, err := unusedSettings(raw)
	if err != nil {
		return domain.Settings{}, err
	}
	settings := domain.Settings{
		Tier: body.Tier, AvailabilityType: body.AvailabilityType, ActivationPolicy: body.ActivationPolicy,
		DataDiskSizeGB: int64(body.DataDiskSizeGB), DeletionProtection: body.DeletionProtectionEnabled,
		UserLabels: body.UserLabels, SettingsVersion: int64(body.SettingsVersion), Unused: unused,
	}
	for _, flag := range body.DatabaseFlags {
		settings.DatabaseFlags = append(settings.DatabaseFlags, domain.DatabaseFlag(flag))
	}
	settings.IPConfiguration = decodeIPConfiguration(body.IPConfiguration)
	if backup := body.BackupConfiguration; backup != nil {
		settings.BackupConfiguration = domain.BackupConfiguration{
			Enabled: backup.Enabled, StartTime: backup.StartTime, PointInTimeRecoveryEnabled: backup.PointInTimeRecoveryEnabled,
			TransactionLogRetentionDays: int64(backup.TransactionLogRetentionDays),
		}
		if retention := backup.BackupRetentionSettings; retention != nil {
			settings.BackupConfiguration.RetainedBackups = int64(retention.RetainedBackups)
		}
	}
	return settings, nil
}

// decodeIPConfiguration reads the addresses setting. An instance gets a public address unless
// the caller turns it off.
func decodeIPConfiguration(body *ipConfigurationBody) domain.IPConfiguration {
	if body == nil {
		return domain.IPConfiguration{IPv4Enabled: true}
	}
	config := domain.IPConfiguration{
		IPv4Enabled: body.IPv4Enabled == nil || *body.IPv4Enabled, PrivateNetwork: body.PrivateNetwork,
		AllocatedIPRange: body.AllocatedIPRange, SSLMode: body.SSLMode, RequireSSL: body.RequireSSL,
	}
	for _, network := range body.AuthorizedNetworks {
		config.AuthorizedNetworks = append(config.AuthorizedNetworks, domain.AuthorizedNetwork{Name: network.Name, Value: network.Value})
	}
	return config
}

// refuseUnsupported refuses the settings that ask for a feature the platform does not have,
// instead of keeping them silently unused.
func refuseUnsupported(raw json.RawMessage) error {
	var features struct {
		ConnectorEnforcement     string `json:"connectorEnforcement"`
		DataAPIAccess            string `json:"dataApiAccess"`
		PasswordValidationPolicy struct {
			Enabled bool `json:"enablePasswordPolicy"`
		} `json:"passwordValidationPolicy"`
		ConnectionPoolConfig struct {
			Enabled bool `json:"connectionPoolingEnabled"`
		} `json:"connectionPoolConfig"`
		IPConfiguration struct {
			PSC struct {
				Enabled bool `json:"pscEnabled"`
			} `json:"pscConfig"`
		} `json:"ipConfiguration"`
	}
	if err := json.Unmarshal(raw, &features); err != nil {
		return apierror.New(apierror.InvalidArgument, "settings is not valid: %v", err)
	}
	switch {
	case features.IPConfiguration.PSC.Enabled:
		return apierror.New(apierror.InvalidArgument, "settings.ipConfiguration.pscConfig.pscEnabled is not supported: use private services access")
	case features.PasswordValidationPolicy.Enabled:
		return apierror.New(apierror.InvalidArgument, "settings.passwordValidationPolicy.enablePasswordPolicy is not supported")
	case features.ConnectorEnforcement == "REQUIRED":
		return apierror.New(apierror.InvalidArgument, "settings.connectorEnforcement REQUIRED is not supported: there is no Cloud SQL connector")
	case features.DataAPIAccess == "ALLOW_DATA_API":
		return apierror.New(apierror.InvalidArgument, "settings.dataApiAccess ALLOW_DATA_API is not supported")
	case features.ConnectionPoolConfig.Enabled:
		return apierror.New(apierror.InvalidArgument, "settings.connectionPoolConfig is not supported: connection pooling is not available")
	}
	return nil
}

// unusedSettings returns, as JSON, the members of the settings the platform does not know:
// those of the settings themselves and those of their ipConfiguration and backupConfiguration.
func unusedSettings(raw json.RawMessage) (string, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return "", apierror.New(apierror.InvalidArgument, "settings is not a JSON object")
	}
	unused := map[string]any{}
	for key, value := range top {
		switch key {
		case "kind", "settingsVersion", "tier", "availabilityType", "activationPolicy", "dataDiskSizeGb", "databaseFlags",
			"deletionProtectionEnabled", "userLabels":
		case "ipConfiguration":
			if err := keepUnknown(unused, key, value, "ipv4Enabled", "privateNetwork", "allocatedIpRange", "authorizedNetworks", "sslMode", "requireSsl"); err != nil {
				return "", err
			}
		case "backupConfiguration":
			if err := keepUnknown(unused, key, value, "kind", "enabled", "startTime", "pointInTimeRecoveryEnabled",
				"transactionLogRetentionDays", "backupRetentionSettings"); err != nil {
				return "", err
			}
		default:
			unused[key] = value
		}
	}
	if len(unused) == 0 {
		return "", nil
	}
	encoded, err := json.Marshal(unused)
	if err != nil {
		return "", apierror.New(apierror.InvalidArgument, "settings cannot be kept: %v", err)
	}
	if len(encoded) > maxUnusedBytes {
		return "", apierror.New(apierror.InvalidArgument, "settings carry more than %d bytes of members this platform does not use", maxUnusedBytes)
	}
	return string(encoded), nil
}

// keepUnknown copies into unused, under key, the members of the object in value that are not in
// known.
func keepUnknown(unused map[string]any, key string, value json.RawMessage, known ...string) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(value, &members); err != nil {
		return apierror.New(apierror.InvalidArgument, "settings.%s is not a JSON object", key)
	}
	rest := map[string]json.RawMessage{}
	for name, member := range members {
		if !contains(known, name) {
			rest[name] = member
		}
	}
	if len(rest) > 0 {
		unused[key] = rest
	}
	return nil
}

func contains(names []string, name string) bool {
	for _, candidate := range names {
		if candidate == name {
			return true
		}
	}
	return false
}

// renderSettings writes the settings of an instance as Google's JSON object: what the platform
// stores, then the members it kept as sent, then the defaults of the ones never sent.
func renderSettings(settings domain.Settings) map[string]any {
	body := settingsBody{
		Kind: "sql#settings", SettingsVersion: int64String(settings.SettingsVersion), Tier: settings.Tier,
		AvailabilityType: settings.AvailabilityType, ActivationPolicy: settings.ActivationPolicy,
		DataDiskSizeGB: int64String(settings.DataDiskSizeGB), DeletionProtectionEnabled: settings.DeletionProtection,
		UserLabels: settings.UserLabels, IPConfiguration: renderIPConfiguration(settings.IPConfiguration),
		BackupConfiguration: renderBackupConfiguration(settings.BackupConfiguration),
	}
	for _, flag := range settings.DatabaseFlags {
		body.DatabaseFlags = append(body.DatabaseFlags, flagBody(flag))
	}
	object := toObject(body)
	var unused map[string]any
	// What is stored was written by decodeSettings, so it parses.
	_ = json.Unmarshal([]byte(settings.Unused), &unused)
	for key, value := range unused {
		if nested, isNested := object[key].(map[string]any); isNested && contains(nestedSettings, key) {
			for name, member := range value.(map[string]any) {
				nested[name] = member
			}
			continue
		}
		object[key] = value
	}
	for key, value := range settingsDefaults {
		if _, sent := object[key]; !sent {
			object[key] = value
		}
	}
	return object
}

func renderIPConfiguration(config domain.IPConfiguration) *ipConfigurationBody {
	enabled := config.IPv4Enabled
	body := &ipConfigurationBody{
		IPv4Enabled: &enabled, PrivateNetwork: config.PrivateNetwork, AllocatedIPRange: config.AllocatedIPRange,
		SSLMode: config.SSLMode, RequireSSL: config.RequireSSL,
	}
	for _, network := range config.AuthorizedNetworks {
		body.AuthorizedNetworks = append(body.AuthorizedNetworks, aclEntry{Kind: "sql#aclEntry", Name: network.Name, Value: network.Value})
	}
	return body
}

func renderBackupConfiguration(config domain.BackupConfiguration) *backupConfigurationBody {
	body := &backupConfigurationBody{
		Kind: "sql#backupConfiguration", Enabled: config.Enabled, StartTime: config.StartTime,
		PointInTimeRecoveryEnabled:  config.PointInTimeRecoveryEnabled,
		TransactionLogRetentionDays: int32Number(config.TransactionLogRetentionDays),
	}
	if config.RetainedBackups > 0 {
		body.BackupRetentionSettings = &retentionBody{RetentionUnit: "COUNT", RetainedBackups: int32Number(config.RetainedBackups)}
	}
	return body
}

// toObject turns a value into the generic JSON object it marshals to. The values given are
// plain structs, which always marshal.
func toObject(value any) map[string]any {
	encoded, _ := json.Marshal(value)
	var object map[string]any
	_ = json.Unmarshal(encoded, &object)
	return object
}

// patchSettings applies a patch, in the sense of RFC 7386, to the current settings: members the
// patch names replace the current ones, null removes one, and the rest stays.
func patchSettings(current domain.Settings, patch json.RawMessage) (domain.Settings, error) {
	var changes any
	if err := json.Unmarshal(patch, &changes); err != nil {
		return domain.Settings{}, apierror.New(apierror.InvalidArgument, "settings is not valid: %v", err)
	}
	merged := mergePatch(renderSettings(current), changes)
	dropRecoveryWithBackups(merged, changes)
	encoded, err := json.Marshal(merged)
	if err != nil {
		return domain.Settings{}, apierror.New(apierror.InvalidArgument, "settings cannot be merged: %v", err)
	}
	return decodeSettings(encoded)
}

// dropRecoveryWithBackups turns point-in-time recovery off in the merged settings when the patch
// turns backups off without saying anything about recovery: gcloud --no-backup sends only
// enabled, and recovery cannot outlive the backups it replays on. A patch that asks for both is
// left to be refused.
func dropRecoveryWithBackups(merged, patch any) {
	sent := backupConfigurationOf(patch)
	if enabled, isBool := sent["enabled"].(bool); !isBool || enabled {
		return
	}
	if _, asked := sent["pointInTimeRecoveryEnabled"]; asked {
		return
	}
	if backups := backupConfigurationOf(merged); backups != nil {
		backups["pointInTimeRecoveryEnabled"] = false
	}
}

func backupConfigurationOf(settings any) map[string]any {
	object, _ := settings.(map[string]any)
	backups, _ := object["backupConfiguration"].(map[string]any)
	return backups
}

func mergePatch(target, patch any) any {
	changes, isObject := patch.(map[string]any)
	if !isObject {
		return patch
	}
	object, isObject := target.(map[string]any)
	if !isObject {
		object = map[string]any{}
	}
	for key, change := range changes {
		if change == nil {
			delete(object, key)
			continue
		}
		object[key] = mergePatch(object[key], change)
	}
	return object
}
