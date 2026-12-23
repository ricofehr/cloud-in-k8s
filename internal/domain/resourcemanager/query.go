package resourcemanager

import "strings"

// QueryTerms splits a search query or filter on the spaces that are not inside double quotes,
// so that `displayName="Example Corp"` stays one term.
func QueryTerms(query string) []string {
	var terms []string
	var term strings.Builder
	quoted := false
	for _, r := range query {
		switch {
		case r == '"':
			quoted = !quoted
			term.WriteRune(r)
		case r == ' ' && !quoted:
			if term.Len() > 0 {
				terms = append(terms, term.String())
				term.Reset()
			}
		default:
			term.WriteRune(r)
		}
	}
	if term.Len() > 0 {
		terms = append(terms, term.String())
	}
	return terms
}
