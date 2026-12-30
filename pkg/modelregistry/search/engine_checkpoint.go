package search

import (
	"bytes"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
)

type checkpointConfig struct {
	QuantizeActivations bool            `json:"quantize_activations"`
	Architectures       []string        `json:"architectures"`
	ModelType           string          `json:"model_type"`
	ModelFile           string          `json:"model_file"`
	AutoMap             map[string]any  `json:"auto_map"`
	VisionConfig        map[string]any  `json:"vision_config"`
	Quantization        json.RawMessage `json:"quantization"`
	QuantConfig         json.RawMessage `json:"quantization_config"`
}

// Directory checkpoints must have a root loader config, tokenizer and concrete
// weights. A projector, an adapter or a nested conversion cannot supply them.
func directoryWeights(row *ModelInfo) bool {
	if repoFileSize(row, "adapter_config.json") >= 0 {
		return false
	}
	return directoryWeightLayout(func(name string) bool {
		if name == "model.safetensors" {
			return repoFileSize(row, name) > 8
		}
		return hasRepoFile(row, name)
	})
}

func directoryWeightLayout(has func(string) bool) bool {
	return has("config.json") &&
		(has("tokenizer.json") || has("tokenizer.model") || has("spiece.model") || has("vocab.json") && has("merges.txt")) &&
		(has("model.safetensors") || has("model.safetensors.index.json"))
}

func compatibleCheckpoint(row *ModelInfo, cfg checkpointConfig, profile EngineProfile, proof *metadata.DiscoveryCompatibility) bool {
	// Pinned MLX loaders can import model_file when constructing the model.
	// A direct selection never opts an operator into that behavior.
	if strings.TrimSpace(cfg.ModelType) == "" || !profile.acceptsFamily(cfg.ModelType) || cfg.ModelFile != "" {
		return false
	}
	if !profile.manual && (len(cfg.Architectures) == 0 || len(cfg.AutoMap) > 0) {
		return false
	}
	if !checkpointProcessorPresent(row, cfg, profile) {
		return false
	}
	mlxPublished := row.LibraryName == "mlx" || slices.Contains(row.Tags, "mlx") || strings.HasPrefix(row.ID, "mlx-community/")
	quantized := presentJSON(cfg.Quantization)
	packed, valid := tensorDtypes(row.Safetensors, profile.manual, quantized || presentJSON(cfg.QuantConfig))
	if !valid {
		return false
	}
	if profile.manual {
		return manualCheckpoint(cfg, proof, mlxPublished, packed)
	}
	switch profile.engine {
	case "vllm":
		// Engine-wide discovery has no target accelerator. Quantized CUDA kernels
		// require hardware-specific checks before they can enter this catalog.
		return !mlxPublished && !packed && !quantized && !presentJSON(cfg.QuantConfig) &&
			slices.ContainsFunc(cfg.Architectures, vllmArchitecture)
	case "mlx":
		if !mlxPublished || cfg.QuantizeActivations || packed != quantized || !mlxQuantization(cfg, false) {
			return false
		}
		if cfg.VisionConfig != nil {
			if profile.visionVersion == "" || !mlxVisionArchitecture(cfg.ModelType) {
				return false
			}
			proof.Runtime, proof.Version, proof.RequiredFeature = "mlx-vlm", profile.visionVersion, "vision"
			return true
		}
		return profile.version != "" && mlxArchitecture(cfg.ModelType)
	}
	return false
}

func checkpointProcessorPresent(row *ModelInfo, cfg checkpointConfig, profile EngineProfile) bool {
	if cfg.VisionConfig == nil && row.PipelineTag != "image-text-to-text" && row.PipelineTag != "image-to-text" &&
		!slices.ContainsFunc(cfg.Architectures, multimodalArchitecture) {
		return true
	}
	if !hasRepoFile(row, "preprocessor_config.json") && !hasRepoFile(row, "processor_config.json") {
		return false
	}
	// vLLM also serves multimodal Transformers layouts without a vision_config,
	// for example speech models. MLX uses that key to select its vision runtime.
	return len(cfg.VisionConfig) != 0 || profile.manual && profile.engine == "vllm" && cfg.VisionConfig == nil
}

func manualCheckpoint(cfg checkpointConfig, proof *metadata.DiscoveryCompatibility, mlxPublished, packed bool) bool {
	quantized := presentJSON(cfg.Quantization)
	switch proof.Engine {
	case "vllm":
		// Transformers publishes quantization_config. MLX conversions use
		// quantization and can be recognized even without an MLX Hub tag.
		if mlxPublished || quantized {
			return false
		}
		if !presentJSON(cfg.QuantConfig) {
			return !packed
		}
		var q struct {
			Method string `json:"quant_method"`
		}
		return json.Unmarshal(cfg.QuantConfig, &q) == nil && (!packed || q.Method != "")
	case "mlx":
		if len(cfg.AutoMap) > 0 || !mlxPublished && !quantized || packed != quantized || !mlxQuantization(cfg, true) {
			return false
		}
		if cfg.VisionConfig != nil {
			proof.Runtime, proof.RequiredFeature = "mlx-vlm", "vision"
		}
		return true
	}
	return false
}

func presentJSON(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }

// Normal discovery certifies only its known inference dtypes. A direct import
// can also use Hub-parsed hardware-specific weights, including GPTQ and FP8.
func tensorDtypes(metadata any, manual, quantized bool) (packed, valid bool) {
	summary, _ := metadata.(map[string]any)
	parameters, _ := summary["parameters"].(map[string]any)
	var floating bool
	var countSum float64
	for dtype, count := range parameters {
		n, _ := count.(float64)
		if dtype == "" || n < 1 {
			return false, false
		}
		countSum += n
		switch dtype {
		case "BF16", "F16", "F32":
			floating = true
		case "U32":
			packed = true
		case "BOOL", "I8", "U8", "I16", "U16", "I32", "I64", "U64", "C64":
			if !manual {
				return false, false
			}
		case "F4", "F6_E2M3", "F6_E3M2", "F8_E5M2", "F8_E4M3", "F8_E8M0", "F8_E4M3FNUZ", "F8_E5M2FNUZ", "F64":
			if !manual {
				return false, false
			}
			floating = true
		default:
			return false, false
		}
	}
	total, _ := summary["total"].(float64)
	return packed, (floating || manual && quantized) && total > 0 && countSum == total
}

type mlxPacking struct {
	Bits      int    `json:"bits"`
	GroupSize int    `json:"group_size"`
	Mode      string `json:"mode"`
}

func mlxQuantization(cfg checkpointConfig, manual bool) bool {
	if !presentJSON(cfg.Quantization) {
		return !presentJSON(cfg.QuantConfig)
	}
	decode := func(raw json.RawMessage) (mlxPacking, bool) {
		var q mlxPacking
		decoder := json.NewDecoder(bytes.NewReader(raw))
		if !manual {
			decoder.DisallowUnknownFields()
		}
		err := decoder.Decode(&q)
		if q.Mode == "" {
			q.Mode = "affine"
		}
		if manual {
			// Bits, group size, mode and per-layer overrides are runtime
			// choices. Require a packing declaration with consistent mirrors.
			return q, err == nil && q.Bits > 0 && q.GroupSize > 0
		}
		return q, err == nil && q.Mode == "affine" && slices.Contains([]int{2, 3, 4, 5, 6, 8}, q.Bits) &&
			slices.Contains([]int{32, 64, 128}, q.GroupSize)
	}
	q, valid := decode(cfg.Quantization)
	if !valid || !presentJSON(cfg.QuantConfig) {
		return valid
	}
	mirror, valid := decode(cfg.QuantConfig)
	return valid && mirror == q
}

func unambiguousDirectory(row *ModelInfo, files map[string]bool) bool {
	for _, sibling := range row.Siblings {
		name := sibling.Rfilename
		if strings.EqualFold(path.Ext(name), ".gguf") {
			return false
		}
		if strings.HasPrefix(path.Base(name), "adapter_model.") {
			return false
		}
		if path.Base(name) == name && strings.HasSuffix(name, ".safetensors") && !files[name] {
			return false
		}
	}
	return true
}

var tensorShardName = regexp.MustCompile(`^(.+)-(\d{5})-of-(\d{5})\.(?:safetensors|bin)$`)

func completeTensorSets(files map[string]bool) bool {
	type family struct{ total, found int }
	sets := map[string]family{}
	for name := range files {
		m := tensorShardName.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		index, _ := strconv.Atoi(m[2])
		total, _ := strconv.Atoi(m[3])
		set := sets[m[1]]
		if index < 1 || index > total || set.found > 0 && set.total != total {
			return false
		}
		sets[m[1]] = family{total, set.found + 1}
	}
	for _, set := range sets {
		if set.found != set.total {
			return false
		}
	}
	return true
}
