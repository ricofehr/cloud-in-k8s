package httpapi

import (
	"encoding/json"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/iam"
)

// Policy is the JSON form of an IAM policy, shared by every service that exposes one.
type Policy struct {
	Version  int       `json:"version"`
	Etag     string    `json:"etag,omitempty"`
	Bindings []Binding `json:"bindings,omitempty"`
}

// Binding is the JSON form of a policy binding.
type Binding struct {
	Role      string          `json:"role"`
	Members   []string        `json:"members,omitempty"`
	Condition json.RawMessage `json:"condition,omitempty"`
}

// PolicyFromDomain renders a policy.
func PolicyFromDomain(policy iam.Policy) Policy {
	bindings := make([]Binding, 0, len(policy.Bindings))
	for _, binding := range policy.Bindings {
		bindings = append(bindings, Binding{Role: binding.Role, Members: binding.Members})
	}
	return Policy{Version: policy.Version(), Etag: policy.Etag, Bindings: bindings}
}

// ToDomain converts a submitted policy, recording which bindings carry a condition.
func (p Policy) ToDomain() iam.Policy {
	bindings := make([]iam.Binding, 0, len(p.Bindings))
	for _, binding := range p.Bindings {
		bindings = append(bindings, iam.Binding{
			Role: binding.Role, Members: binding.Members,
			HasCondition: len(binding.Condition) > 0 && string(binding.Condition) != "null",
		})
	}
	return iam.Policy{Bindings: bindings, Etag: p.Etag}
}
