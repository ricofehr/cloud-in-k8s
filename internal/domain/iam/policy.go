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

// Policy is the set of bindings attached to a project or to the platform.
type Policy struct {
	Bindings []Binding
	// MemberIDs records, for each member that can match a caller, the unique id of what the
	// bindings were granted to: the account of a "serviceAccount:" member, the workforce pool of
	// a "principal://" or "principalSet://" member. A member without an entry, or whose account
	// or pool was since deleted and created again, matches nobody.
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

// AsMember returns a stored identity as a policy member. A member is returned as it is; a bare
// email, which is how projects created before federation record their creator, names a
// service account.
func AsMember(identity string) string {
	if strings.HasPrefix(identity, serviceAccountMember) || strings.HasPrefix(identity, principalScheme) {
		return identity
	}
	return ServiceAccountMember(identity)
}

// Grant builds a policy binding each role to the given identity. It is how the platform
// itself writes policies: project creation and bootstrap.
func Grant(identity Identity, roleNames ...string) Policy {
	member := identity.Member()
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
	if strings.HasPrefix(member, principalScheme) || strings.HasPrefix(member, principalSetScheme) {
		_, ok := WorkforcePoolOfMember(member)
		return ok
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

// Allowed reports whether the caller holds the permission through any of the policies. A
// binding counts for one of the members standing for the caller, and only in a policy that
// granted that member to this very incarnation of the caller: the same account, or a person of
// the same pool.
func Allowed(caller Identity, permission string, policies ...Policy) bool {
	if caller.UniqueID == "" {
		return false
	}
	members := caller.Members()
	for _, policy := range policies {
		for _, binding := range policy.Bindings {
			role, known := LookupRole(binding.Role)
			if !known || !slices.Contains(role.Permissions, permission) {
				continue
			}
			for _, member := range binding.Members {
				if policy.MemberIDs[member] == caller.UniqueID && slices.Contains(members, member) {
					return true
				}
			}
		}
	}
	return false
}

// Granted returns the subset of permissions the caller holds, in the order submitted.
func Granted(caller Identity, permissions []string, policies ...Policy) []string {
	granted := []string{}
	for _, permission := range permissions {
		if Allowed(caller, permission, policies...) {
			granted = append(granted, permission)
		}
	}
	return granted
}
