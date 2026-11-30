package modelregistry

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stperic/zzrouter/pkg/model/gguf"
	"github.com/stperic/zzrouter/pkg/model/layout"

	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/modelregistry/source/filesystem"
	"github.com/stperic/zzrouter/pkg/modelregistry/source/huggingface"
	"github.com/stperic/zzrouter/pkg/modelregistry/source/ollama"
	sourceopenai "github.com/stperic/zzrouter/pkg/modelregistry/source/openai"
	"github.com/stperic/zzrouter/pkg/security"
	"github.com/stperic/zzrouter/pkg/utils"
)

// ListAllModels returns models from all external daemons and local sources.
//
// Backed by an EventCache: the underlying scan (Ollama API + filesystem)
// runs once and its result is reused until InvalidateScanCache is called.
// Concurrent callers coalesce onto a single in-flight scan via the write
// lock, so a burst of requests costs one scan, not N.
//
// The returned slice is shared with the cache — callers that need to
// sort or mutate the result must copy first (see ListAllModelsCopy).
func (r *Registry) ListAllModels() ([]*metadata.ModelMetadata, error) {
	models, _, err := r.ModelSnapshot(context.Background())
	return models, err
}

// ModelSnapshot captures models and failed provider inventories from the same scan.
func (r *Registry) ModelSnapshot(ctx context.Context) ([]*metadata.ModelMetadata, map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	r.scanMu.RLock()
	if r.scanValid {
		models := r.scanModels
		failures := maps.Clone(r.scanFailures)
		r.scanMu.RUnlock()
		return models, failures, nil
	}
	r.scanMu.RUnlock()

	r.scanMu.Lock()
	defer r.scanMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	// Double-check after upgrading: another goroutine may have scanned
	// between our RUnlock and Lock.
	if r.scanValid {
		return r.scanModels, maps.Clone(r.scanFailures), nil
	}

	models, err := r.buildModelList(ctx)
	if err != nil {
		// Leave the cache invalid so the next call retries. Callers
		// that get the error should surface it; future calls won't be
		// poisoned with a partial result.
		return nil, nil, err
	}
	r.scanModels = models
	r.scanValid = true
	return models, maps.Clone(r.scanFailures), nil
}

// InvalidateScanCache marks the scan cache stale. The next ListAllModels
// call will re-scan all sources. Cheap (takes the scan write lock only
// long enough to flip a flag) and safe to call from any goroutine.
//
// Call this after any mutation that changes the model catalog:
// pull completion, model delete, apps-config reload. The server layer
// cascades this from its ModelCache invalidation path — external callers
// outside the server generally don't need to call it directly.
func (r *Registry) InvalidateScanCache() {
	r.scanMu.Lock()
	r.scanModels = nil
	r.scanFailures = nil
	r.scanValid = false
	r.scanMu.Unlock()
}

// FileAlias returns the previous stem for a published GGUF when it is unique.
// Reading the local registry snapshot also works while the cluster cache is being built.
func (r *Registry) FileAlias(name string) string {
	if !strings.Contains(name, "#") {
		return ""
	}
	models, err := r.ListAllModels()
	if err != nil {
		return ""
	}
	// ModelSnapshot publishes immutable rows sorted by their catalog name.
	index, _ := slices.BinarySearchFunc(models, name, func(m *metadata.ModelMetadata, name string) int {
		return strings.Compare(m.Name, name)
	})
	for ; index < len(models) && models[index].Name == name; index++ {
		if models[index].FileAlias != "" {
			return models[index].FileAlias
		}
	}
	return ""
}

// buildModelList builds the model list from all sources.
// Called under r.scanMu held for writing — not safe to call from elsewhere.
func (r *Registry) buildModelList(ctx context.Context) ([]*metadata.ModelMetadata, error) {
	var allModels []*metadata.ModelMetadata
	r.scanFailures = make(map[string]string)

	// 1. Read each enabled external daemon through its declared protocol.
	// Every remote model is assigned to its own provider before catalog
	// deduplication, so same-name entries on different backends survive.
	scanCtx, cancel := context.WithTimeout(ctx, ollama.APITimeout)
	defer cancel()
	if cfg := r.appsConfigFn(); cfg != nil {
		resolver := r.backendResolver()
		for name, p := range cfg.ExternalProviders() {
			if p.Protocol != config.ProtocolOllama && p.Protocol != config.ProtocolOpenAI {
				continue
			}
			daemon, ok := resolver.Resolve(name)
			if !ok {
				continue
			}
			var models []*metadata.ModelMetadata
			var err error
			switch p.Protocol {
			case config.ProtocolOllama:
				models, err = r.ollamaConnector.ListTags(scanCtx, daemon, name)
			case config.ProtocolOpenAI:
				models, err = sourceopenai.ListModels(scanCtx, daemon, name)
			}
			if err != nil {
				reason := utils.SanitizeErrorMessage(security.RedactSensitive(err.Error()))
				if len(reason) > 1024 {
					reason = reason[:1024]
				}
				utils.LogWarnf("Failed to list %s models from %s: %s", p.Protocol, name, reason)
				r.scanFailures[name] = reason
				continue
			}
			allModels = append(allModels, models...)
		}
	}

	local := scanLocalModels(r.modelsRoot, r.modelsRoot)
	nameGGUFEntries(r.modelsRoot, local)
	allModels = append(allModels, local...)
	allModels = deduplicateByFullPath(allModels)

	// 5. Auto-assign apps for models without assignments
	r.autoAssignApps(allModels)

	// Sort by name for consistent output
	sortModels(allModels, SortByName, true)

	return allModels, nil
}

// scanLocalModels applies one set of catalog rules to the whole store or selected subtrees.
func scanLocalModels(root string, scopes ...string) []*metadata.ModelMetadata {
	var models []*metadata.ModelMetadata
	hf := huggingface.NewConnector(root, nil)
	for _, scope := range scopes {
		repos, err := hf.ScanSubtree(scope)
		if err != nil {
			utils.LogWarnf("Failed to scan HuggingFace models: %v", err)
		}
		owned := make(map[string]bool)
		for _, m := range repos {
			owned[filepath.Join(root, filepath.FromSlash(m.SourceID))] = true
		}
		standalone, err := filesystem.ScanSubtree(root, scope, owned)
		if err != nil {
			utils.LogWarnf("Failed to scan standalone models: %v", err)
		}
		models = append(models, repos...)
		models = append(models, standalone...)
	}
	return deduplicateByFullPath(models)
}

// LocalAliasPath resolves a legacy short name against catalog ownership. A miss
// walks filenames once; only potential owners need to open manifests and inspect weights.
func LocalAliasPath(root, name string) string {
	scopes := aliasScopes(root, name)
	if len(scopes) == 0 {
		return ""
	}
	rows := scanLocalModels(root, scopes...)
	// Compare source stems before qualification so ambiguous GGUFs cannot
	// fall through to an unrelated checkpoint's directory basename.
	for _, literal := range []bool{true, false} {
		match := ""
		for _, m := range rows {
			if (literal && m.MatchesName(name)) || (!literal && strings.EqualFold(filepath.Base(m.FullPath), name)) {
				if match != "" && match != m.FullPath {
					return ""
				}
				match = m.FullPath
			}
		}
		if match != "" {
			return match
		}
	}
	return ""
}

// aliasScopes identifies every potential owner of a file or split-set name.
// Standalone leaves above the owner/repository level can be scanned individually.
func aliasScopes(root, name string) []string {
	scopes := make(map[string]bool)
	splitPrefix := strings.ToLower(name) + "-"
	_ = filepath.WalkDir(root, func(p string, entry os.DirEntry, _ error) error {
		if entry == nil || p == root {
			return nil
		}
		base := entry.Name()
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		if !strings.EqualFold(base, name) && !strings.EqualFold(stem, name) && !(layout.IsGGUF(base) && strings.HasPrefix(strings.ToLower(stem), splitPrefix)) {
			return nil
		}
		if !entry.IsDir() && !layout.IsGGUF(base) && !filesystem.IsStandaloneFile(p) {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		parts := strings.SplitN(filepath.ToSlash(rel), "/", 3)
		if len(parts) == 3 {
			p = filepath.Join(root, parts[0], parts[1])
		}
		if len(parts) >= 2 || !entry.IsDir() {
			scopes[p] = true
		}
		return nil
	})
	return slices.Collect(maps.Keys(scopes))
}

// deduplicateByFullPath removes duplicate models from a list based on FullPath.
// Also matches by Name+SourceID for HuggingFace models to catch cases where
// the same model has different FullPath values (e.g., directory vs file path).
func deduplicateByFullPath(models []*metadata.ModelMetadata) []*metadata.ModelMetadata {
	if len(models) == 0 {
		return models
	}

	type identity struct{ path, source, provider, name string }
	seenByPath := make(map[identity]bool, len(models))
	seenByNameAndSource := make(map[string]bool) // Key: "Name|SourceID|SourceRepo"
	result := make([]*metadata.ModelMetadata, 0, len(models))

	for _, m := range models {
		if m == nil {
			continue
		}

		// Primary deduplication: Use FullPath as the unique key
		pathKey := identity{path: m.FullPath}
		if m.FullPath == "" {
			pathKey = identity{source: m.SourceRepo, provider: m.AssignedApp, name: m.Name}
		}

		// Secondary deduplication: For HuggingFace models, also check Name+SourceID
		// This catches cases where the same model has different FullPath values
		// (e.g., directory path from scanner vs file path from index)
		nameSourceKey := ""
		if m.SourceRepo == metadata.SourceHuggingFace && m.Name != "" && m.SourceID != "" && !layout.IsGGUF(m.FullPath) {
			nameSourceKey = fmt.Sprintf("%s|%s|%s", m.Name, m.SourceID, m.SourceRepo)
		}

		seen := seenByPath[pathKey]
		if !seen && nameSourceKey != "" {
			seen = seenByNameAndSource[nameSourceKey]
		}

		if !seen {
			seenByPath[pathKey] = true
			if nameSourceKey != "" {
				seenByNameAndSource[nameSourceKey] = true
			}
			result = append(result, m)
		}
		// Skip duplicates (keep first occurrence)
	}

	return result
}

// nameGGUFEntries publishes the exact first file of a managed GGUF, even when
// it is the only variant. Adding or deleting a neighbour cannot retarget a name.
func nameGGUFEntries(root string, models []*metadata.ModelMetadata) {
	counts := make(map[string]int)
	for _, m := range models {
		counts[strings.ToLower(m.Name)]++
	}
	for _, m := range models {
		if m.SourceRepo != metadata.SourceHuggingFace || !metadata.ValidHuggingFaceID(m.SourceID) || !layout.IsGGUF(m.FullPath) {
			continue
		}
		file, err := filepath.Rel(filepath.Join(root, filepath.FromSlash(m.SourceID)), m.FullPath)
		file = filepath.ToSlash(file)
		if err != nil || !metadata.ValidHuggingFaceGGUFPath(file) {
			continue
		}
		if counts[strings.ToLower(m.Name)] == 1 {
			m.FileAlias = m.Name
		}
		m.Name = metadata.GGUFFileReference(m.SourceID, file)
	}
}

// ListAllModelsCopy returns a defensive copy of all models.
// Use this if you need to modify the returned slice.
// Note: This is slower than ListAllModels() due to the copy operation.
func (r *Registry) ListAllModelsCopy() ([]*metadata.ModelMetadata, error) {
	models, err := r.ListAllModels()
	if err != nil {
		return nil, err
	}

	result := make([]*metadata.ModelMetadata, len(models))
	copy(result, models)
	return result, nil
}

// withModels gets models and applies a function.
// DRY helper that avoids repeating the ListAllModels() call and error pattern.
func (r *Registry) withModels(fn func([]*metadata.ModelMetadata) error) error {
	models, err := r.ListAllModels()
	if err != nil {
		return err
	}
	if models == nil {
		models = []*metadata.ModelMetadata{} // Ensure non-nil slice
	}
	return fn(models)
}

// filterModels gets models and filters them, returning the filtered results.
// DRY helper paired with withModels.
func (r *Registry) filterModels(filter func(*metadata.ModelMetadata) bool) ([]*metadata.ModelMetadata, error) {
	models, err := r.ListAllModels()
	if err != nil {
		return nil, err
	}

	if len(models) == 0 {
		return []*metadata.ModelMetadata{}, nil
	}

	// Pre-allocate with estimated capacity (assume ~50% match rate).
	// Use at least 4 to avoid tiny allocations.
	capacity := max(len(models)/2, 4)
	result := make([]*metadata.ModelMetadata, 0, capacity)
	for _, m := range models {
		if m != nil && filter(m) {
			result = append(result, m)
		}
	}
	return result, nil
}

// ListModels returns all models in the registry (alias for ListAllModels).
func (r *Registry) ListModels() ([]*metadata.ModelMetadata, error) {
	return r.ListAllModels()
}

// Rescan performs a full filesystem rescan (invalidates the scan cache;
// the next ListAllModels will re-scan Ollama + HF + standalone). Server
// callers (e.g., RescanLocal) should additionally invalidate the
// cluster-join ModelCache so the new scan result propagates to readers.
func (r *Registry) Rescan() error {
	r.InvalidateScanCache()
	return nil
}

// autoAssignApps automatically assigns apps to models based on format.
// AutoAssignProvider handles all validation and logging.
func (r *Registry) autoAssignApps(models []*metadata.ModelMetadata) {
	if r.appsConfigFn == nil || r.appsConfigFn() == nil {
		return
	}

	for _, model := range models {
		// Skip if already assigned (e.g., Ollama models are pre-assigned).
		if model.AssignedApp != "" {
			continue
		}

		// Assignment may use hints; source format evidence stays unchanged.
		format := model.Format
		if format == "" {
			format = DetectFormatFromName(model.Name)
		}
		if format == "" {
			format = DetectFormatFromTags(extractTagsFromExtra(model.Extra))
		}
		details, _ := model.Extra["details"].(map[string]any)
		if format == metadata.FormatGGUF {
			if f, err := os.Open(model.FullPath); err == nil {
				architecture, err := gguf.ReadArchitecture(f)
				_ = f.Close()
				if err == nil && architecture != "" {
					if model.Extra == nil {
						model.Extra = map[string]any{}
					}
					if details == nil {
						details = map[string]any{}
						model.Extra["details"] = details
					}
					details["family"] = architecture
					details["families"] = []string{architecture}
				}
			}
		}
		architecture, _ := details["family"].(string)
		provider, host := AutoAssignProvider(model.Name, format, architecture, r.appsConfigFn(), model.FileAlias)
		if provider != "" {
			model.AssignedApp = provider
			model.AssignedNode = host
			model.AssignmentSource = "auto"
			model.AssignedAt = utils.Now()
		}
	}
}

// extractTagsFromExtra extracts HuggingFace tags from model Extra metadata.
// Tags are stored at Extra["huggingface"]["tags"] as []any (string elements).
func extractTagsFromExtra(extra map[string]any) []string {
	if extra == nil {
		return nil
	}
	hf, ok := extra["huggingface"].(map[string]any)
	if !ok {
		return nil
	}
	rawTags, ok := hf["tags"].([]any)
	if !ok {
		return nil
	}
	tags := make([]string, 0, len(rawTags))
	for _, t := range rawTags {
		if s, ok := t.(string); ok {
			tags = append(tags, s)
		}
	}
	return tags
}
