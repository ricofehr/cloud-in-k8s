package iam

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// IdentityKind tells apart the two kinds of caller: a service account holding a key, and a
// person federated from an identity provider through a workforce pool.
type IdentityKind int

const (
	// ServiceAccountIdentity is the zero kind, so that an identity built from an email and a
	// unique id alone is a service account.
	ServiceAccountIdentity IdentityKind = iota
	// WorkforceIdentity is a person of a workforce pool.
	WorkforceIdentity
)

const (
	principalScheme    = "principal://"
	principalSetScheme = "principalSet://"
	workforcePoolsPath = "iam.googleapis.com/locations/global/workforcePools/"
	subjectSelector    = "/subject/"
	groupSelector      = "group/"
	attributeSelector  = "attribute."
	wholePoolSelector  = "*"

	// MaxSubjectLength bounds, in bytes, the subject of a federated person.
	MaxSubjectLength = 127
	// MaxGroups bounds the groups a federated person carries.
	MaxGroups = 100
	// MaxAttributes bounds the custom attributes a federated person carries.
	MaxAttributes = 50
	// maxMemberValueLength bounds, in bytes, a group or an attribute value written in a member.
	maxMemberValueLength = 2048
)

var (
	workforcePoolIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{4,61}[a-z0-9]$`)
	attributeNamePattern   = regexp.MustCompile(`^[a-z0-9_]{1,50}$`)
)

// Identity is a caller as authorization sees it. UniqueID tells apart two incarnations of what
// carried the same name at different times: the unique id of a service account, the UID of the
// workforce pool of a federated person.
type Identity struct {
	Kind     IdentityKind
	Email    string
	UniqueID string
	// Pool, Subject, Groups and Attributes describe a federated person.
	Pool       string
	Subject    string
	Groups     []string
	Attributes map[string]string
}

// Member returns the policy member naming this very identity: "serviceAccount:<email>", or the
// principal identifier of a federated person.
func (i Identity) Member() string {
	if i.Kind == WorkforceIdentity {
		return WorkforceSubjectMember(i.Pool, i.Subject)
	}
	return ServiceAccountMember(i.Email)
}

// Members returns every policy member that stands for this identity: its own member and, for a
// federated person, the member of each of its groups, of each of its attributes and of its
// whole pool.
func (i Identity) Members() []string {
	members := []string{i.Member()}
	if i.Kind != WorkforceIdentity {
		return members
	}
	for _, group := range i.Groups {
		members = append(members, WorkforceGroupMember(i.Pool, group))
	}
	for _, name := range sortedKeys(i.Attributes) {
		members = append(members, WorkforceAttributeMember(i.Pool, name, i.Attributes[name]))
	}
	return append(members, WorkforcePoolMember(i.Pool))
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// WorkforceSubjectMember formats the principal identifier of one person of a pool.
func WorkforceSubjectMember(pool, subject string) string {
	return principalScheme + workforcePoolsPath + pool + subjectSelector + subject
}

// WorkforceGroupMember formats the member standing for the people of a pool holding a group.
func WorkforceGroupMember(pool, group string) string {
	return principalSetScheme + workforcePoolsPath + pool + "/" + groupSelector + group
}

// WorkforceAttributeMember formats the member standing for the people of a pool whose mapped
// attribute has the value.
func WorkforceAttributeMember(pool, name, value string) string {
	return principalSetScheme + workforcePoolsPath + pool + "/" + attributeSelector + name + "/" + value
}

// WorkforcePoolMember formats the member standing for every person of a pool.
func WorkforcePoolMember(pool string) string {
	return principalSetScheme + workforcePoolsPath + pool + "/" + wholePoolSelector
}

// WorkforcePoolOfMember returns the pool a "principal://" or "principalSet://" member names,
// provided the member is a workforce pool subject, group, attribute or whole-pool identifier.
func WorkforcePoolOfMember(member string) (string, bool) {
	if pool, _, ok := ParseWorkforceSubjectMember(member); ok {
		return pool, true
	}
	rest, isSet := strings.CutPrefix(member, principalSetScheme+workforcePoolsPath)
	if !isSet {
		return "", false
	}
	pool, selector, found := strings.Cut(rest, "/")
	if !found || !ValidWorkforcePoolID(pool) {
		return "", false
	}
	if selector == wholePoolSelector {
		return pool, true
	}
	if group, isGroup := strings.CutPrefix(selector, groupSelector); isGroup {
		return pool, validMemberValue(group, maxMemberValueLength)
	}
	if attribute, isAttribute := strings.CutPrefix(selector, attributeSelector); isAttribute {
		name, value, found := strings.Cut(attribute, "/")
		return pool, found && attributeNamePattern.MatchString(name) && validMemberValue(value, maxMemberValueLength)
	}
	return "", false
}

// ParseWorkforceSubjectMember splits the principal identifier of one person into its pool and
// its subject.
func ParseWorkforceSubjectMember(member string) (pool, subject string, ok bool) {
	rest, isPrincipal := strings.CutPrefix(member, principalScheme+workforcePoolsPath)
	if !isPrincipal {
		return "", "", false
	}
	pool, subject, found := strings.Cut(rest, subjectSelector)
	if !found || !ValidWorkforcePoolID(pool) || !ValidSubject(subject) {
		return "", "", false
	}
	return pool, subject, true
}

// ValidWorkforcePoolID reports whether an id follows Google's rules for workforce pools: 6 to
// 63 lowercase letters, digits or hyphens, starting with a letter, not ending with a hyphen,
// and not starting with the reserved "gcp-".
func ValidWorkforcePoolID(id string) bool {
	return workforcePoolIDPattern.MatchString(id) && !strings.HasPrefix(id, reservedIDPrefix)
}

// ValidSubject reports whether a subject can name a federated person.
func ValidSubject(subject string) bool {
	return validMemberValue(subject, MaxSubjectLength)
}

// validMemberValue accepts a non-empty UTF-8 value of at most maxBytes bytes, without control
// characters.
func validMemberValue(value string, maxBytes int) bool {
	if value == "" || len(value) > maxBytes || !utf8.ValidString(value) {
		return false
	}
	return !strings.ContainsFunc(value, unicode.IsControl)
}
