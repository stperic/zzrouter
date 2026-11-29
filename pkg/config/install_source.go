package config

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// InstallSource pins a release-owned source tree for a managed Python runtime.
type InstallSource struct {
	Version         string `yaml:"version" json:"version"`
	URL             string `yaml:"url" json:"url"`
	SHA256          string `yaml:"sha256" json:"sha256"`
	StripComponents int    `yaml:"strip_components" json:"strip_components"`
	Requirements    string `yaml:"requirements" json:"requirements"`
	Entrypoint      string `yaml:"entrypoint" json:"entrypoint"`
}

var (
	sourceVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	sourceSHA256Pattern  = regexp.MustCompile(`^[a-f0-9]{64}$`)
	componentIDPattern   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)
)

func (r InstallRecipe) validateComponents() error {
	if len(r.Components) == 0 {
		return nil
	}
	if r.Source == nil || len(r.Components) > 16 {
		return fmt.Errorf("components: at most 16 components on a source recipe")
	}
	members := map[string]bool{r.Source.Requirements: true}
	for _, id := range slices.Sorted(maps.Keys(r.Components)) {
		component := r.Components[id]
		if !componentIDPattern.MatchString(id) {
			return fmt.Errorf("components.%s: lowercase component ID required", id)
		}
		if strings.TrimSpace(component.Description) == "" || len(component.Description) > 256 || strings.ContainsAny(component.Description, "\r\n\x00") {
			return fmt.Errorf("components.%s.description: bounded single-line description required", id)
		}
		file := component.Requirements
		if len(file) > 256 || !validProviderDirectory(file) || members[file] {
			return fmt.Errorf("components.%s.requirements: distinct contained requirements file required", id)
		}
		members[file] = true
	}
	return nil
}

func (s InstallSource) validate() error {
	if len(s.Version) > 128 || !sourceVersionPattern.MatchString(s.Version) {
		return fmt.Errorf("source.version: bounded release identity required")
	}
	if err := ValidateInstallIndex(s.URL); err != nil {
		return fmt.Errorf("source.url: %w", err)
	}
	if !strings.HasSuffix(s.URL, ".tar.gz") {
		return fmt.Errorf("source.url: tar.gz release archive required")
	}
	if !sourceSHA256Pattern.MatchString(s.SHA256) {
		return fmt.Errorf("source.sha256: lowercase SHA256 required")
	}
	if s.StripComponents != 1 {
		return fmt.Errorf("source.strip_components: must be 1")
	}
	for name, file := range map[string]string{"requirements": s.Requirements, "entrypoint": s.Entrypoint} {
		if len(file) > 256 || !validProviderDirectory(file) {
			return fmt.Errorf("source.%s: contained relative file required", name)
		}
	}
	return nil
}

// BaseInstallSource returns the source declaration for the provider's base runtime.
func (s ServiceConfig) BaseInstallSource() *InstallSource {
	if s.Install == nil {
		return nil
	}
	return s.Install.Runtimes[s.Name].Source
}

// InstallVersion returns the declared version used for a fresh base-runtime install.
func (s ServiceConfig) InstallVersion() string {
	if source := s.BaseInstallSource(); source != nil {
		return source.Version
	}
	return s.PinnedVersion
}

func (s ServiceConfig) validateSourceExecution(runtime string, source *InstallSource) error {
	execution := s.RuntimeExecution(runtime)
	if execution == nil || execution.Type != "python" || len(execution.Args) == 0 || execution.Args[0] != source.Entrypoint {
		return fmt.Errorf("source.entrypoint: must match the Python execution's first argument")
	}
	return s.Runtime.ValidateSourceDirectory(execution.WorkingDir)
}

// ValidateSourceDirectory checks source ownership against installation and data paths.
func (prc *AppRuntimeConfig) ValidateSourceDirectory(directory string) error {
	dir := strings.ToLower(directory)
	if !validProviderDirectory(dir) {
		return fmt.Errorf("source: contained execution.working_dir required")
	}
	reserved := []string{SubdirBin, SubdirVenv, SubdirCandidate, SubdirPrevious, ProviderManagedName, ProviderVersionName, ProviderManifestName, ProviderManifestTemp, SubdirPython}
	if prc != nil && prc.DataDir != "" {
		reserved = append(reserved, strings.ToLower(prc.DataDir))
	}
	for _, other := range reserved {
		if dir == other || strings.HasPrefix(dir, other+"/") || strings.HasPrefix(other, dir+"/") {
			return fmt.Errorf("source: execution.working_dir overlaps reserved path %q", other)
		}
	}
	return nil
}

// RuntimeExecution selects the configured base or feature execution for a runtime.
func (s ServiceConfig) RuntimeExecution(runtime string) *ExecutionConfig {
	var execution *ExecutionConfig
	if runtime == s.Name && s.Runtime != nil {
		execution = &s.Runtime.Execution
	}
	for _, name := range slices.Sorted(maps.Keys(s.Features)) {
		feature := s.Features[name]
		if feature.Runtime == runtime {
			execution = feature.Execution
		}
	}
	return execution
}
