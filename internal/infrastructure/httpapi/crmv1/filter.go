package crmv1

import (
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
)

const (
	labelFieldPrefix = "labels."
	anyValue         = "*"
)

// parseFilter compiles a projects.list filter. It supports the documented form: terms
// "field:value" or "field=value" on id, name, lifecycleState, labels.<key>, parent.type and
// parent.id, joined by
// spaces or AND, with "*" matching any value.
func parseFilter(filter string) (func(domain.Project) bool, error) {
	var terms []func(domain.Project) bool
	for _, word := range strings.Fields(filter) {
		if strings.EqualFold(word, "AND") {
			continue
		}
		separator := strings.IndexAny(word, ":=")
		if separator <= 0 {
			return nil, apierror.New(apierror.InvalidArgument, "unsupported filter term %q", word)
		}
		field, value := word[:separator], strings.Trim(word[separator+1:], `"'`)
		extract, err := fieldExtractor(field)
		if err != nil {
			return nil, err
		}
		terms = append(terms, func(project domain.Project) bool {
			actual, present := extract(project)
			return present && (value == anyValue || strings.EqualFold(actual, value))
		})
	}
	return func(project domain.Project) bool {
		for _, term := range terms {
			if !term(project) {
				return false
			}
		}
		return true
	}, nil
}

func fieldExtractor(field string) (func(domain.Project) (string, bool), error) {
	if key, isLabel := strings.CutPrefix(field, labelFieldPrefix); isLabel {
		return func(project domain.Project) (string, bool) {
			value, present := project.Labels[key]
			return value, present
		}, nil
	}
	switch strings.ToLower(field) {
	case "id", "projectid":
		return func(project domain.Project) (string, bool) { return project.ID, true }, nil
	case "name":
		return func(project domain.Project) (string, bool) { return project.DisplayName, true }, nil
	case "lifecyclestate":
		return func(project domain.Project) (string, bool) { return string(project.State), true }, nil
	case "parent.type":
		return func(project domain.Project) (string, bool) { return string(project.Parent.Type), true }, nil
	case "parent.id":
		return func(project domain.Project) (string, bool) { return project.Parent.ID, true }, nil
	}
	return nil, apierror.New(apierror.InvalidArgument, "unsupported filter field %q", field)
}
