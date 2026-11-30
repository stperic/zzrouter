package metadata

import (
	"errors"
	"io/fs"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/stperic/zzrouter/pkg/model/layout"
)

var hubName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,95}$`)
var fileRefEscapes = strings.NewReplacer("@", "%40", "$", "%24", "&", "%26", "=", "%3D")

// GGUFFileReference names one installed Hugging Face entrypoint across nodes.
// Escape each filename component so #file and @node remain routing syntax.
func GGUFFileReference(repo, file string) string {
	parts := strings.Split(file, "/")
	for i, part := range parts {
		parts[i] = fileRefEscapes.Replace(url.PathEscape(part))
	}
	return repo + "#" + strings.Join(parts, "/")
}

// ParseGGUFFileReference accepts only canonical references produced by GGUFFileReference.
func ParseGGUFFileReference(ref string) (repo, file string, ok bool) {
	repo, encoded, ok := strings.Cut(ref, "#")
	if !ok || !strings.HasSuffix(strings.ToLower(encoded), ".gguf") {
		return "", "", false
	}
	if canonical, _, err := ParseHuggingFaceReference(repo); err != nil || canonical != repo {
		return "", "", false
	}
	file, err := url.PathUnescape(encoded)
	if err != nil || !ValidHuggingFaceGGUFPath(file) || GGUFFileReference(repo, file) != ref {
		return "", "", false
	}
	return repo, file, true
}

// GGUFFileStem returns a managed file's historical catalog name, which can be shared by multiple files.
func GGUFFileStem(ref string) string {
	_, file, ok := ParseGGUFFileReference(ref)
	if !ok {
		return ""
	}
	return layout.GGUFStem(file)
}

// MatchesPhysicalName includes historical GGUF stems so callers can select within their
// node, provider and source constraints. Multiple matches require disambiguation.
func MatchesPhysicalName(catalogName, requested string) bool {
	if strings.EqualFold(catalogName, requested) {
		return ModelNameKey(catalogName) == ModelNameKey(requested)
	}
	stem := GGUFFileStem(catalogName)
	return stem != "" && strings.EqualFold(stem, requested)
}

// ModelNameKey keeps exact repository file paths distinct in otherwise case-insensitive indexes.
func ModelNameKey(name string) string {
	if _, _, ok := ParseGGUFFileReference(name); ok {
		return name
	}
	return strings.ToLower(name)
}

// ModelWithoutHint strips a legacy quant pattern while preserving an exact GGUF identity.
func ModelWithoutHint(name string) string {
	if _, _, ok := ParseGGUFFileReference(name); ok {
		return name
	}
	base, _, _ := strings.Cut(name, "#")
	return base
}

// ModelWeights separates a download's repository and exact, decoded file or legacy hint.
func ModelWeights(name string) (string, string) {
	if repo, file, ok := ParseGGUFFileReference(name); ok {
		return repo, file
	}
	repo, hint, _ := strings.Cut(name, "#")
	return repo, hint
}

// ParseHuggingFaceReference extracts an owner/repo and optional GGUF entrypoint.
// The supplied URL is never a fetch target.
func ParseHuggingFaceReference(reference string) (string, string, error) {
	id := strings.TrimSpace(reference)
	var file string
	invalid := errors.New("enter a Hugging Face model page, GGUF file link on main, or owner/repo model ID")
	if strings.Contains(id, "://") {
		u, err := url.Parse(id)
		if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "huggingface.co") || u.User != nil {
			return "", "", invalid
		}
		parts := strings.SplitN(strings.TrimSuffix(strings.TrimPrefix(u.EscapedPath(), "/"), "/"), "/", 3)
		if len(parts) < 2 {
			return "", "", invalid
		}
		id = parts[0] + "/" + parts[1]
		if len(parts) == 3 && parts[2] != "tree/main" {
			kind, rest, _ := strings.Cut(parts[2], "/")
			filename, main := strings.CutPrefix(rest, "main/")
			if (kind != "blob" && kind != "resolve") || !main || strings.Contains(strings.ToLower(filename), "%2f") {
				return "", "", invalid
			}
			file, err = url.PathUnescape(filename)
			if err != nil || !ValidHuggingFaceGGUFPath(file) {
				return "", "", invalid
			}
		}
	}
	if !ValidHuggingFaceID(id) {
		return "", "", invalid
	}
	owner, repo, _ := strings.Cut(id, "/")
	switch strings.ToLower(owner) {
	case "datasets", "spaces", "collections", "organizations", "api":
		return "", "", invalid
	}
	for _, part := range []string{owner, repo} {
		if !hubName.MatchString(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, "-") || strings.Contains(part, "--") || strings.Contains(part, "..") {
			return "", "", invalid
		}
	}
	if strings.HasSuffix(repo, ".git") {
		return "", "", invalid
	}
	return id, file, nil
}

// ValidHuggingFaceGGUFPath accepts a relative, portable GGUF path from a Hub listing.
func ValidHuggingFaceGGUFPath(file string) bool {
	return fs.ValidPath(file) && strings.HasSuffix(strings.ToLower(file), ".gguf") &&
		!strings.ContainsAny(file, "\\:") && strings.IndexFunc(file, unicode.IsControl) < 0
}

// ValidHuggingFaceID permits one repository owner and name, never URL syntax.
func ValidHuggingFaceID(id string) bool {
	return len(id) <= 512 && fs.ValidPath(id) && strings.Count(id, "/") == 1 && !strings.ContainsAny(id, "\\:@?#%") && strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

// SameHuggingFaceID accepts ASCII casing differences in Hub repository IDs.
func SameHuggingFaceID(a, b string) bool {
	return a == b || strings.EqualFold(a, b) && !strings.ContainsFunc(a+b, func(r rune) bool { return r > unicode.MaxASCII })
}

// ValidHuggingFaceRevision identifies an immutable Hub commit.
func ValidHuggingFaceRevision(revision string) bool {
	return len(revision) == 40 && strings.Trim(revision, "0123456789abcdef") == ""
}
