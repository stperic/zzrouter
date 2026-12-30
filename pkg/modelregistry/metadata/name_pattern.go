package metadata

import "strings"

// ModelNameSearchTerm extracts the words an upstream catalog can use to narrow a name pattern.
func ModelNameSearchTerm(pattern string) string {
	return strings.Join(modelNameParts(pattern), " ")
}

// ModelNameSearchAnchor is the longest literal fragment contained in every match.
func ModelNameSearchAnchor(pattern string) string {
	var longest string
	for _, part := range modelNameParts(pattern) {
		if len(part) > len(longest) {
			longest = part
		}
	}
	return strings.ToLower(longest)
}

// MatchesModelName matches case-insensitive substrings in order, separated by *.
func MatchesModelName(name, pattern string) bool {
	name = strings.ToLower(name)
	for _, part := range modelNameParts(strings.ToLower(pattern)) {
		index := strings.Index(name, part)
		if index < 0 {
			return false
		}
		name = name[index+len(part):]
	}
	return true
}

func modelNameParts(pattern string) []string {
	var parts []string
	for part := range strings.SplitSeq(strings.TrimPrefix(strings.TrimSpace(pattern), "~"), "*") {
		if part = strings.TrimSpace(strings.ReplaceAll(part, "?", "")); part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}
