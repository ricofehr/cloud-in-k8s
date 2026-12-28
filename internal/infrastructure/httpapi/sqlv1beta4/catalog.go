package sqlv1beta4

import (
	"net/http"
	"strconv"

	"github.com/ricofehr/cloud-in-k8s/internal/application/sql"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

const bytesPerGB = 1_000_000_000

type tierBody struct {
	Kind      string   `json:"kind"`
	Tier      string   `json:"tier"`
	RAM       string   `json:"RAM"`
	DiskQuota string   `json:"DiskQuota"`
	Region    []string `json:"region"`
}

type tiersList struct {
	Kind  string     `json:"kind"`
	Items []tierBody `json:"items,omitempty"`
}

func (h *Handler) listTiers(r *http.Request, project string) (any, error) {
	tiers, err := h.SQL.ListTiers(r.Context(), caller(r), project)
	if err != nil {
		return nil, err
	}
	list := tiersList{Kind: "sql#tiersList"}
	for _, tier := range tiers {
		list.Items = append(list.Items, tierBody{
			Kind: "sql#tier", Tier: tier.Name, RAM: strconv.FormatInt(tier.RAMBytes, 10),
			DiskQuota: strconv.FormatInt(tier.DiskQuotaGB*bytesPerGB, 10), Region: tier.Regions,
		})
	}
	return list, nil
}

type flagBodyOut struct {
	Kind                string   `json:"kind"`
	Name                string   `json:"name"`
	Type                string   `json:"type"`
	AppliesTo           []string `json:"appliesTo"`
	AllowedStringValues []string `json:"allowedStringValues,omitempty"`
	MinValue            string   `json:"minValue,omitempty"`
	MaxValue            string   `json:"maxValue,omitempty"`
	RequiresRestart     bool     `json:"requiresRestart"`
}

type flagsList struct {
	Kind  string        `json:"kind"`
	Items []flagBodyOut `json:"items,omitempty"`
}

// flagTypes are the types Google gives the flags of each type of the catalogue: an enum is a
// string with its allowed values.
var flagTypes = map[domain.FlagType]string{
	domain.FlagBoolean: "BOOLEAN", domain.FlagString: "STRING", domain.FlagEnum: "STRING", domain.FlagInteger: "INTEGER",
}

func (h *Handler) listFlags(_ http.ResponseWriter, r *http.Request) (any, error) {
	flags, err := h.SQL.ListFlags(r.Context(), caller(r), r.URL.Query().Get("databaseVersion"))
	if err != nil {
		return nil, err
	}
	list := flagsList{Kind: "sql#flagsList"}
	for _, flag := range flags {
		list.Items = append(list.Items, renderFlag(flag))
	}
	return list, nil
}

func renderFlag(flag sql.Flag) flagBodyOut {
	body := flagBodyOut{
		Kind: "sql#flag", Name: flag.Name, Type: flagTypes[flag.Type], AppliesTo: flag.AppliesTo,
		AllowedStringValues: flag.Allowed, RequiresRestart: flag.RequiresRestart,
	}
	if flag.Type == domain.FlagInteger {
		body.MinValue = strconv.FormatInt(flag.Min, 10)
		if flag.Max != 0 {
			body.MaxValue = strconv.FormatInt(flag.Max, 10)
		}
	}
	return body
}
