package iam

import (
	"errors"
	"fmt"
	"strings"
)

// MappedIdentity is what a provider's attribute mapping makes of the claims of an ID token.
type MappedIdentity struct {
	Subject     string
	DisplayName string
	Groups      []string
	Attributes  map[string]string
}

// MapClaims applies an attribute mapping to the claims of a verified ID token. It refuses,
// rather than truncates or skips, whatever the platform could only use in part: a missing or
// unusable subject, more than MaxGroups groups, a group, display name or attribute that is not
// a usable string. A claim the mapping names but the token lacks is left out, except the
// subject. The errors name the mapping key at fault, never the value of the claim.
func MapClaims(mapping map[string]string, claims map[string]any) (MappedIdentity, error) {
	var mapped MappedIdentity
	subject, err := mappedString(mapping, MappingSubject, claims, MaxSubjectLength)
	if err != nil {
		return MappedIdentity{}, err
	}
	if subject == "" {
		return MappedIdentity{}, fmt.Errorf("%s maps to no claim of the token, or to an empty one", MappingSubject)
	}
	mapped.Subject = subject
	if mapped.DisplayName, err = mappedString(mapping, MappingDisplayName, claims, maxMemberValueLength); err != nil {
		return MappedIdentity{}, err
	}
	if mapped.Groups, err = mappedGroups(mapping, claims); err != nil {
		return MappedIdentity{}, err
	}
	if mapped.Attributes, err = mappedAttributes(mapping, claims); err != nil {
		return MappedIdentity{}, err
	}
	return mapped, nil
}

// mappedString returns the claim a mapping key selects, empty when the mapping or the token
// lacks it.
func mappedString(mapping map[string]string, key string, claims map[string]any, maxBytes int) (string, error) {
	value, present := mappedClaim(mapping, key, claims)
	if !present {
		return "", nil
	}
	text, isString := value.(string)
	if !isString || (text != "" && !validMemberValue(text, maxBytes)) {
		return "", fmt.Errorf("%s does not map to a string of at most %d bytes without control characters", key, maxBytes)
	}
	return text, nil
}

func mappedClaim(mapping map[string]string, key string, claims map[string]any) (any, bool) {
	claim, mapped := MappedClaim(mapping[key])
	if !mapped {
		return nil, false
	}
	value, present := claims[claim]
	return value, present && value != nil
}

// mappedGroups reads the groups claim: a list of strings, or a single string.
func mappedGroups(mapping map[string]string, claims map[string]any) ([]string, error) {
	value, present := mappedClaim(mapping, MappingGroups, claims)
	if !present {
		return nil, nil
	}
	var raw []any
	switch typed := value.(type) {
	case string:
		raw = []any{typed}
	case []any:
		raw = typed
	default:
		return nil, errors.New(MappingGroups + " maps to neither a string nor a list of strings")
	}
	if len(raw) > MaxGroups {
		return nil, fmt.Errorf("%s maps to %d groups, more than the %d a person may carry", MappingGroups, len(raw), MaxGroups)
	}
	groups := make([]string, 0, len(raw))
	for _, item := range raw {
		group, isString := item.(string)
		if !isString || !validMemberValue(group, maxMemberValueLength) {
			return nil, fmt.Errorf("%s holds a group that is not a non-empty string without control characters", MappingGroups)
		}
		groups = append(groups, group)
	}
	return groups, nil
}

func mappedAttributes(mapping map[string]string, claims map[string]any) (map[string]string, error) {
	var attributes map[string]string
	for _, key := range sortedKeys(mapping) {
		name, isAttribute := strings.CutPrefix(key, mappingAttribute)
		if !isAttribute {
			continue
		}
		value, err := mappedString(mapping, key, claims, maxMemberValueLength)
		if err != nil {
			return nil, err
		}
		if value == "" {
			continue
		}
		if attributes == nil {
			attributes = map[string]string{}
		}
		attributes[name] = value
	}
	if len(attributes) > MaxAttributes {
		return nil, fmt.Errorf("the mapping yields %d attributes, more than %d", len(attributes), MaxAttributes)
	}
	return attributes, nil
}
