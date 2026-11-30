package search

import (
	"fmt"
	"slices"

	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
)

//go:generate python3 generate_engine_catalog.py
//go:generate gofmt -w engine_catalog_generated.go

// EngineProfile carries provider restrictions for catalog discovery or a direct import.
type EngineProfile struct {
	engine        string
	version       string
	visionVersion string
	architectures []string
	manual        bool
}

// SupportsEngine reports whether discovery can evaluate this provider's native weights.
func SupportsEngine(engine string) bool {
	switch engine {
	case "vllm", "mlx", "llamacpp", "strata":
		return true
	}
	return false
}

// NewManualEngineProfile selects a provider without certifying one of its releases.
func NewManualEngineProfile(engine string, architectures ...string) (EngineProfile, error) {
	if !SupportsEngine(engine) {
		return EngineProfile{}, fmt.Errorf("no direct Hugging Face import for %s", engine)
	}
	profile := EngineProfile{engine: engine, architectures: slices.Clone(architectures), manual: true}
	slices.Sort(profile.architectures)
	return profile, nil
}

// NewEngineProfile resolves a configured pin against the shipped support catalog.
// MLX-LM and MLX-VLM release support is independent.
func NewEngineProfile(engine, version, visionVersion string, architectures ...string) (EngineProfile, error) {
	profile := EngineProfile{engine: engine, version: version, architectures: slices.Clone(architectures)}
	slices.Sort(profile.architectures)
	switch engine {
	case "vllm":
		if version == vllmRelease {
			return profile, nil
		}
	case "mlx":
		if version != mlxRelease {
			profile.version = ""
		}
		if visionVersion == mlxVLMRelease {
			profile.visionVersion = visionVersion
		}
		if profile.version != "" || profile.visionVersion != "" {
			return profile, nil
		}
	case "llamacpp", "strata":
		if engine == "llamacpp" && version == llamacppRelease ||
			engine == "strata" && version == strataRelease && slices.Contains(profile.architectures, "qwen4exp") {
			return profile, nil
		}
	}
	return EngineProfile{}, fmt.Errorf("no discovery compatibility profile for %s release %q", engine, version)
}

// CacheKey identifies all runtime and configuration decisions made by a profile.
func (p EngineProfile) CacheKey() string {
	return fmt.Sprintf("%q/%q/%q/%q", p.engine, p.version, p.visionVersion, p.architectures)
}

// ValidDiscoveryRevision reports whether a Hub revision is an immutable commit SHA.
func ValidDiscoveryRevision(revision string) bool {
	return metadata.ValidHuggingFaceRevision(revision)
}

// Format returns the model format a successful match can be deployed with.
func (p EngineProfile) Format() string {
	switch p.engine {
	case "mlx":
		return "mlx"
	case "llamacpp", "strata":
		return "gguf"
	case "vllm":
		return "safetensors"
	}
	return ""
}

func (p EngineProfile) acceptsFamily(arch string) bool {
	return len(p.architectures) == 0 || slices.Contains(p.architectures, arch)
}

func (p EngineProfile) acceptsGGUF(arch string, quant uint32) bool {
	if !p.acceptsFamily(arch) {
		return false
	}
	if p.manual {
		// Legacy vision projectors can carry a model-shaped GGUF header with
		// architecture "clip" even when their filenames omit "mmproj".
		return p.Format() == metadata.FormatGGUF && arch != "clip"
	}
	if p.engine == "strata" {
		return arch == "qwen4exp" && strataFileType(quant)
	}
	return p.engine == "llamacpp" && llamaArchitecture(arch) && llamaFileType(quant)
}
