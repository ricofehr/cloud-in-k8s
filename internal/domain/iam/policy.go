package iam

import (
	"slices"
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const (
	maxPolicyMembers      = 1500
	serviceAccountMember  = "serviceAccount:"
	policyVersion         = 1
	allUsers              = "allUsers"
	allAuthenticatedUsers = "allAuthenticatedUsers"
)

var memberPrefixes = []string{serviceAccountMember, "user:", "group:", "domain:"}

// Binding grants one role to a list of members.
type Binding struct {
	Role    string
	Members []string
	// HasCondition records that the caller attached an IAM condition, which is not supported.
	HasCondition bool
}

// Identity is a service account as authorization sees it. The unique id tells apart two
// accounts that carried the same email at different times.
type Identity struct {
	Email    string
	UniqueID string
}

// Policy is the set of bindings attached to a project or to the platform.
type Policy struct {
	Bindings []Binding
	// MemberIDs records, for each "serviceAccount:" member, the unique id of the account the
	// bindings were granted to. A member without an entry, or whose account was since deleted
	// and created again, matches nobody.
	MemberIDs map[string]string
	// Etag guards against lost updates; empty means "not read before writing".
	Etag string
}

// Version is the only policy schema version the platform produces.
func (p Policy) Version() int { return policyVersion }

// ServiceAccountMember formats a service account email as a policy member.
func ServiceAccountMember(email string) string { return serviceAccountMember + email }

// ServiceAccountEmail extracts the email of a "serviceAccount:" member.
func ServiceAccountEmail(member string) (string, bool) {
	return strings.CutPrefix(member, serviceAccountMember)
}

// Grant builds a policy binding each role to the given identities. It is how the platform
// itself writes policies: project creation and bootstrap.
func Grant(identity Identity, roleNames ...string) Policy {
	member := ServiceAccountMember(identity.Email)
	policy := Policy{MemberIDs: map[string]string{member: identity.UniqueID}}
	for _, role := range roleNames {
		policy.Bindings = append(policy.Bindings, Binding{Role: role, Members: []string{member}})
	}
	return policy
}

func validMember(member string) bool {
	if member == allUsers || member == allAuthenticatedUsers {
		return true
	}
	for _, prefix := range memberPrefixes {
		if value, ok := strings.CutPrefix(member, prefix); ok {
			return value != ""
		}
	}
	return false
}

// Validate checks a policy submitted by a caller.
func (p Policy) Validate() error {
	members := 0
	for _, binding := range p.Bindings {
		if binding.HasCondition {
			return apierror.New(apierror.InvalidArgument, "IAM conditions are not supported (role %q)", binding.Role)
		}
		if _, known := LookupRole(binding.Role); !known {
			return apierror.New(apierror.InvalidArgument, "role %q is not supported", binding.Role)
		}
		for _, member := range binding.Members {
			if !validMember(member) {
				return apierror.New(apierror.InvalidArgument, "invalid member %q", member)
			}
		}
		members += len(binding.Members)
	}
	if members > maxPolicyMembers {
		return apierror.New(apierror.InvalidArgument, "a policy can hold at most %d members", maxPolicyMembers)
	}
	return nil
}

// Allowed reports whether the service account holds the permission through any of the policies.
// Only "serviceAccount:" members can match a caller, and only in a policy that granted the
// member to this very account.
func Allowed(caller Identity, permission string, policies ...Policy) bool {
	member := ServiceAccountMember(caller.Email)
	for _, policy := range policies {
		if grantedTo, recorded := policy.MemberIDs[member]; !recorded || grantedTo == "" || grantedTo != caller.UniqueID {
			continue
		}
		for _, binding := range policy.Bindings {
			if !slices.Contains(binding.Members, member) {
				continue
			}
			if role, known := LookupRole(binding.Role); known && slices.Contains(role.Permissions, permission) {
				return true
			}
		}
	}
	return false
}

// Granted returns the subset of permissions the service account holds, in the order submitted.
func Granted(caller Identity, permissions []string, policies ...Policy) []string {
	granted := []string{}
	for _, permission := range permissions {
		if Allowed(caller, permission, policies...) {
			granted = append(granted, permission)
		}
	}
	return granted
}
