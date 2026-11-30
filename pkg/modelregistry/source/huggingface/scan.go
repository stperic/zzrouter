package huggingface

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stperic/zzrouter/pkg/model/integrity"
	"github.com/stperic/zzrouter/pkg/model/layout"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/modelregistry/source/filesystem"
)

// ModelExists checks if a model exists on HuggingFace.
// Returns true if the model exists, false for 404/401.
func (hfc *Connector) ModelExists(ctx context.Context, modelID string) (bool, error) {
	apiURL := fmt.Sprintf("%s%s", hfc.apiBase, modelID)

	req, err := hfc.newGet(ctx, apiURL)
	if err != nil {
		return false, err
	}
	client := hfc.httpClient(httpTimeout)
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound, http.StatusUnauthorized:
		return false, nil
	}
	return false, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
}

// ScanModels scans the models directory for downloaded HuggingFace
// models. HuggingFace models are identified by having config.json or
// .gitattributes files, or a retained manifest before weights arrive.
// Variant subdirectories (onnx/, openvino/, etc.)
// are skipped to avoid duplicates. Returns one ModelMetadata per model
// directory (not per file) — except for GGUF repos, where one entry is
// created per .gguf variant so users can pick a quantization.
func (hfc *Connector) ScanModels() ([]*metadata.ModelMetadata, error) {
	return hfc.ScanSubtree(hfc.modelsDir)
}

// ScanSubtree reads the catalog below scope using identifiers relative to the full model store.
func (hfc *Connector) ScanSubtree(scope string) ([]*metadata.ModelMetadata, error) {
	var models []*metadata.ModelMetadata
	err := filepath.WalkDir(scope, func(dir string, entry os.DirEntry, _ error) error {
		if entry == nil || !entry.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(hfc.modelsDir, dir)
		name := filepath.ToSlash(rel)
		parts := strings.Split(name, "/")
		if len(parts) < 2 {
			return nil
		}
		for _, part := range parts[2:] {
			switch part {
			case "onnx", "openvino", "coreml", "tflite":
				return filepath.SkipDir
			}
		}
		for _, marker := range []string{"config.json", ".gitattributes", integrity.ManifestFileName} {
			if info, err := os.Stat(filepath.Join(dir, marker)); err == nil && !info.IsDir() {
				rows := scanRepository(dir, name, marker == integrity.ManifestFileName)
				if len(rows) > 0 {
					models = append(models, rows...)
					return filepath.SkipDir
				}
				break
			}
		}
		return nil
	})
	return models, err
}

// scanRepository publishes the checkpoint directory or each complete GGUF variant.
func scanRepository(dir, name string, manifestOnly bool) []*metadata.ModelMetadata {
	info, err := os.Stat(dir)
	if err != nil {
		return nil
	}
	size, hasWeights, hasGGUF := repositoryContents(dir)
	format := detectModelFormat(dir, name)
	var files []layout.File
	if format == metadata.FormatGGUF || manifestOnly {
		files, err = layout.OnDisk(dir)
		if err == nil {
			hasGGUF = slices.ContainsFunc(files, func(file layout.File) bool { return layout.IsGGUF(file.Path) })
		}
	}
	// A downloaded GGUF often has no config or .gitattributes. Its manifest
	// establishes repository ownership. Unmarked tensor files and unreadable
	// manifests retain standalone file discovery.
	if manifestOnly && (hasWeights || hasGGUF) {
		manifest, readErr := integrity.ReadManifest(dir)
		if err != nil || !hasGGUF || readErr != nil || manifest == nil || manifest.ModelName != name {
			return nil
		}
	}
	base := metadata.ModelMetadata{
		Name: name, FullPath: dir, Format: format, Size: size,
		SourceRepo: metadata.SourceHuggingFace, SourceID: name,
		Modified: info.ModTime(), AddedAt: info.ModTime(),
		Extra: parseHuggingFaceConfig(filepath.Join(dir, "config.json")),
	}
	var rows []*metadata.ModelMetadata
	for _, variant := range layout.GGUFVariants(files) {
		row := base
		row.Name = variant.Name
		row.FullPath = filepath.Join(dir, filepath.FromSlash(variant.Files[0].Path))
		row.Format = metadata.FormatGGUF
		row.Quantization = metadata.ExtractQuantization(variant.Files[0].Path)
		row.Size = variant.Size()
		row.Extra = maps.Clone(base.Extra)
		if details, ok := row.Extra["details"].(map[string]any); ok {
			row.Extra["details"] = maps.Clone(details)
		}
		rows = append(rows, &row)
	}
	if len(rows) > 0 {
		return rows
	}
	complete, err := layout.Complete(dir)
	base.Incomplete = err != nil || !complete
	return []*metadata.ModelMetadata{&base}
}

// repositoryContents retains size and file evidence even when a manifest is unreadable.
func repositoryContents(dir string) (size int64, hasWeights, hasGGUF bool) {
	_ = filepath.Walk(dir, func(p string, entry os.FileInfo, err error) error {
		if err == nil && !entry.IsDir() {
			size += entry.Size()
			if layout.IsGGUF(p) {
				hasGGUF = true
			} else {
				hasWeights = hasWeights || filesystem.IsModelFile(p) || strings.EqualFold(filepath.Ext(p), ".npz")
			}
		}
		return nil
	})
	return size, hasWeights, hasGGUF
}

// detectModelFormat returns the concrete format of a HuggingFace model
// directory. A completed, verified directory carries its selected format.
// Other installations use their historical file and name hints.
func detectModelFormat(modelDir, modelName string) string {
	if manifest, err := integrity.ReadManifest(modelDir); err == nil && manifest != nil &&
		manifest.ModelName == modelName && len(manifest.Pending) == 0 && manifest.Discovery != nil {
		switch manifest.Discovery.Format {
		case metadata.FormatMLX, metadata.FormatSafetensors:
			return manifest.Discovery.Format
		}
	}
	upper := strings.ToUpper(modelName)
	if strings.Contains(upper, "-MLX") || strings.Contains(upper, "MLX-") {
		return metadata.FormatMLX
	}
	if strings.Contains(upper, "-GGUF") || strings.Contains(upper, "GGUF-") {
		return metadata.FormatGGUF
	}

	hasMLXFiles := false
	hasGGUFFiles := false

	_ = filepath.Walk(modelDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil //nolint:nilerr // best-effort scan: keep walking past per-entry errors
		}
		basename := filepath.Base(path)
		ext := strings.ToLower(filepath.Ext(basename))

		if ext == ".npz" || basename == "mlx_model.safetensors" {
			hasMLXFiles = true
			return filepath.SkipDir
		}
		if ext == ".gguf" {
			hasGGUFFiles = true
			return filepath.SkipDir
		}
		return nil
	})

	if hasMLXFiles {
		return metadata.FormatMLX
	}
	if hasGGUFFiles {
		return metadata.FormatGGUF
	}
	return metadata.FormatHuggingFace
}

// parseHuggingFaceConfig parses config.json to extract Ollama-compatible
// metadata. Returns an empty map if the file is missing or unparseable.
func parseHuggingFaceConfig(configPath string) map[string]any {
	extra := make(map[string]any)

	data, err := os.ReadFile(configPath)
	if err != nil {
		return extra
	}

	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		return extra
	}

	details := make(map[string]any)
	if vision, exists := config["vision_config"]; exists {
		details["vision"] = vision != nil
	}

	// model_type → family (e.g. "llama", "qwen2", "mistral").
	if modelType, ok := config["model_type"].(string); ok {
		details["family"] = modelType
		details["families"] = []string{modelType}
	} else if architectures, ok := config["architectures"].([]any); ok && len(architectures) > 0 {
		if arch, ok := architectures[0].(string); ok {
			family := extractFamilyFromArchitecture(arch)
			details["family"] = family
			details["families"] = []string{family}
		}
	}

	// torch_dtype → quantization_level (e.g. "bfloat16", "float16", "int8").
	if torchDtype, ok := config["torch_dtype"].(string); ok {
		details["quantization_level"] = torchDtype
	}

	// Rough parameter size estimate from (hidden_size * num_hidden_layers * vocab_size * 2) / 1e9.
	if hiddenSize, ok := config["hidden_size"].(float64); ok {
		if numLayers, ok := config["num_hidden_layers"].(float64); ok {
			if vocabSize, ok := config["vocab_size"].(float64); ok {
				params := (hiddenSize * numLayers * vocabSize * 2) / 1e9
				details["parameter_size"] = fmt.Sprintf("%.1fB", params)
			}
		}
	}

	if parentModel, ok := config["_name_or_path"].(string); ok {
		details["parent_model"] = parentModel
	} else {
		details["parent_model"] = ""
	}

	extra["details"] = details
	return extra
}

// extractFamilyFromArchitecture extracts the model family from an
// architecture name, e.g. "LlamaForCausalLM" → "llama",
// "Qwen2ForCausalLM" → "qwen2".
func extractFamilyFromArchitecture(arch string) string {
	arch = strings.TrimSuffix(arch, "ForCausalLM")
	arch = strings.TrimSuffix(arch, "ForConditionalGeneration")
	arch = strings.TrimSuffix(arch, "Model")
	return strings.ToLower(arch)
}
