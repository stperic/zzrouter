package search

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stperic/zzrouter/pkg/config/templates"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestEngineCatalogTracksProviderReleasePins(t *testing.T) {
	for engine, version := range map[string]string{"vllm": vllmRelease, "llamacpp": llamacppRelease, "mlx": mlxRelease, "strata": strataRelease} {
		data, err := templates.AppsFS.ReadFile("files/providers/on-demand/" + engine + "/config.yaml")
		require.NoError(t, err)
		var provider struct {
			Pin     string `yaml:"pinned_version"`
			Install struct {
				Runtimes map[string]struct {
					Pin string `yaml:"pinned_version"`
				} `yaml:"runtimes"`
			} `yaml:"install"`
		}
		require.NoError(t, yaml.Unmarshal(data, &provider))
		assert.Equal(t, provider.Pin, version, "%s pin changed; run go generate ./pkg/modelregistry/search", engine)
		if engine == "mlx" {
			assert.Equal(t, provider.Install.Runtimes["mlx-vlm"].Pin, mlxVLMRelease, "regenerate MLX-VLM discovery support")
		}
	}
	for _, engine := range []string{"mlx", "vllm", "llamacpp", "strata", "unknown"} {
		_, err := NewEngineProfile(engine, "unrecognized", "", "qwen4exp")
		require.Error(t, err)
	}
	for _, tc := range []struct{ base, vision string }{{mlxRelease, ""}, {"unknown", mlxVLMRelease}} {
		_, err := NewEngineProfile("mlx", tc.base, tc.vision)
		require.NoError(t, err)
	}
}

type checkpointFixture struct {
	Row    ModelInfo       `json:"row"`
	Config json.RawMessage `json:"config"`
	Index  json.RawMessage `json:"index"`
}

// Captured public Hub fields at each model's recorded SHA. Irrelevant sibling
// files and tensors sharing an index shard are removed from the fixture.
func checkpoints(t *testing.T) []checkpointFixture {
	t.Helper()
	data, err := os.ReadFile("testdata/engine_checkpoints.json")
	require.NoError(t, err)
	var fixtures []checkpointFixture
	require.NoError(t, json.Unmarshal(data, &fixtures))
	return fixtures
}

func serveCheckpoint(t *testing.T, f checkpointFixture, queryFilter string) (*Client, *atomic.Int32) {
	t.Helper()
	listings := new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models":
			assert.Contains(t, r.URL.Query()["filter"], queryFilter)
			assert.Contains(t, r.URL.Query()["expand"], "sha")
			w.Header().Set("Link", `<https://huggingface.co/api/models?cursor=continue>; rel="next"`)
			_ = json.NewEncoder(w).Encode([]ModelInfo{f.Row})
		case "/api/models/" + f.Row.ID + "/revision/" + f.Row.SHA, "/api/models/" + f.Row.ID:
			listings.Add(1)
			assert.Equal(t, "true", r.URL.Query().Get("blobs"))
			_ = json.NewEncoder(w).Encode(f.Row)
		case "/" + f.Row.ID + "/raw/" + f.Row.SHA + "/config.json":
			_, _ = w.Write(f.Config)
		case "/" + f.Row.ID + "/raw/" + f.Row.SHA + "/model.safetensors.index.json":
			_, _ = w.Write(f.Index)
		default:
			t.Errorf("unexpected model metadata request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return NewClient(ClientOptions{BaseURL: srv.URL + "/api/models"}), listings
}

func TestSearchAndInspectPublishedCheckpoints(t *testing.T) {
	fixtures := checkpoints(t)
	for i, engine := range []string{"vllm", "mlx", "mlx"} {
		f := fixtures[i]
		t.Run(f.Row.ID, func(t *testing.T) {
			p, err := NewEngineProfile(engine, map[string]string{"vllm": vllmRelease, "mlx": mlxRelease}[engine], mlxVLMRelease)
			require.NoError(t, err)
			client, hits := serveCheckpoint(t, f, p.Format())
			page, err := client.SearchEngineModels(t.Context(), SearchParams{Search: f.Row.ID}, p)
			require.NoError(t, err)
			require.Len(t, page.Results, 1)
			proof := page.Results[0].Compatibility
			require.NotNil(t, proof)
			assert.Equal(t, f.Row.SHA, proof.Revision)
			assert.Equal(t, []string{"vllm", "mlx", "mlx-vlm"}[i], proof.Runtime)
			assert.Equal(t, []string{"", "", "vision"}[i], proof.RequiredFeature)
			assert.Equal(t, []string{vllmRelease, mlxRelease, mlxVLMRelease}[i], proof.Version)
			var cfg checkpointConfig
			require.NoError(t, json.Unmarshal(f.Config, &cfg))
			assert.Equal(t, cfg.ModelType, proof.Architecture)
			assert.Empty(t, proof.Files)
			fresh, err := client.CheckEngineModel(t.Context(), f.Row.ID, proof.Revision, p)
			require.NoError(t, err)
			assert.Equal(t, proof, fresh)
			assert.EqualValues(t, 2, hits.Load())
			restricted, err := NewEngineProfile(engine, p.version, mlxVLMRelease, "llama")
			require.NoError(t, err)
			excluded, err := client.CheckEngineModel(t.Context(), f.Row.ID, f.Row.SHA, restricted)
			require.NoError(t, err)
			assert.Nil(t, excluded, "none of these Qwen checkpoints can be selected by a llama-only provider")
		})
	}
}

func TestDirectoryEvidenceRefusals(t *testing.T) {
	release := map[string]string{"mlx": mlxRelease, "vllm": vllmRelease}
	cases := []struct {
		name, engine string
		fixture      int
		mutate       func(*checkpointFixture)
	}{
		{"raw MLX text sent to vLLM", "vllm", 1, func(*checkpointFixture) {}},
		{"MLX vision cannot use its text runtime", "mlx", 2, func(*checkpointFixture) {}},
		{"unrecognized architecture", "vllm", 0, func(f *checkpointFixture) {
			f.Config = json.RawMessage(`{"architectures":["FutureModel"],"model_type":"qwen2"}`)
		}},
		{"unsupported quantization", "vllm", 0, func(f *checkpointFixture) {
			f.Config = json.RawMessage(`{"architectures":["Qwen2ForCausalLM"],"model_type":"qwen2","quantization_config":{"quant_method":"awq"}}`)
		}},
		{"unknown quant scheme", "mlx", 1, func(f *checkpointFixture) {
			f.Config = json.RawMessage(`{"architectures":["Qwen2ForCausalLM"],"model_type":"qwen2","quantization":{"group_size":64,"bits":7}}`)
		}},
		{"case-colliding checkpoint files", "mlx", 1, func(f *checkpointFixture) {
			f.Row.Siblings = append(f.Row.Siblings, hfSibling{Rfilename: "CONFIG.json", Size: 117})
		}},
		{"unsupported activation quantization", "mlx", 1, func(f *checkpointFixture) {
			f.Config = json.RawMessage(`{"architectures":["Qwen2ForCausalLM"],"model_type":"qwen2","quantization":{"group_size":64,"bits":4},"quantize_activations":true}`)
		}},
		{"indexed weight outside the MLX loader glob", "mlx", 1, func(f *checkpointFixture) {
			for i := range f.Row.Siblings {
				if f.Row.Siblings[i].Rfilename == "model.safetensors" {
					f.Row.Siblings[i].Rfilename = "weights.safetensors"
				}
			}
			f.Index = json.RawMessage(`{"weight_map":{"layer":"weights.safetensors"}}`)
		}},
		{"per-layer override", "mlx", 1, func(f *checkpointFixture) {
			f.Config = json.RawMessage(`{"architectures":["Qwen2ForCausalLM"],"model_type":"qwen2","quantization":{"group_size":64,"bits":4,"layer.1":{"mode":"unknown"}}}`)
		}},
		{"conflicting quantization config", "mlx", 1, func(f *checkpointFixture) {
			f.Config = json.RawMessage(`{"architectures":["Qwen2ForCausalLM"],"model_type":"qwen2","quantization":{"group_size":64,"bits":4},"quantization_config":{"bits":8,"group_size":64}}`)
		}},
		{"adapter-only", "vllm", 0, func(f *checkpointFixture) {
			f.Row.Siblings = append(f.Row.Siblings, hfSibling{Rfilename: "adapter_config.json", Size: 15})
		}},
		{"mixed GGUF", "vllm", 0, func(f *checkpointFixture) {
			f.Row.Siblings = append(f.Row.Siblings, hfSibling{Rfilename: "converted/other.gguf", Size: 75})
		}},
		{"weights were empty", "vllm", 0, func(f *checkpointFixture) {
			for i := range f.Row.Siblings {
				if f.Row.Siblings[i].Rfilename == "model.safetensors" {
					f.Row.Siblings[i].Size = 0
				}
			}
		}},
		{"weights only in a subdirectory", "vllm", 0, func(f *checkpointFixture) {
			for i := range f.Row.Siblings {
				if f.Row.Siblings[i].Rfilename == "model.safetensors" {
					f.Row.Siblings[i].Rfilename = "half/model.safetensors"
				}
			}
		}},
		{"index names a missing shard", "mlx", 1, func(f *checkpointFixture) {
			f.Index = json.RawMessage(`{"weight_map":{"layer":"missing.safetensors"}}`)
		}},
		{"omitted numbered shard", "mlx", 1, func(f *checkpointFixture) {
			for i := range f.Row.Siblings {
				if f.Row.Siblings[i].Rfilename == "model.safetensors" {
					f.Row.Siblings[i].Rfilename = "model-00001-of-00003.safetensors"
				}
			}
			f.Index = json.RawMessage(`{"weight_map":{"layer":"model-00001-of-00003.safetensors"}}`)
		}},
		{"no tokenizer", "vllm", 0, func(f *checkpointFixture) {
			f.Row.Siblings = slices.DeleteFunc(f.Row.Siblings, func(s hfSibling) bool { return s.Rfilename == "tokenizer.json" })
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := checkpoints(t)[tc.fixture]
			tc.mutate(&f)
			p, err := NewEngineProfile(tc.engine, release[tc.engine], "")
			require.NoError(t, err)
			client, _ := serveCheckpoint(t, f, p.Format())
			page, err := client.SearchEngineModels(t.Context(), SearchParams{}, p)
			require.NoError(t, err)
			assert.Empty(t, page.Results)
			require.NotNil(t, page.Cursor)
			assert.True(t, page.HasMore)
			assert.Equal(t, "continue", page.Cursor.Next)
			proof, err := client.CheckEngineModel(t.Context(), f.Row.ID, "", p)
			require.NoError(t, err)
			assert.Nil(t, proof)
		})
	}
}

func TestEngineLookupFailures(t *testing.T) {
	f := checkpoints(t)[0]
	p, err := NewEngineProfile("vllm", vllmRelease, "")
	require.NoError(t, err)
	for _, tc := range []struct {
		code    int
		wantErr bool
	}{{403, false}, {404, false}, {429, true}, {503, true}} {
		t.Run(fmt.Sprint(tc.code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.code) }))
			defer server.Close()
			c := NewClient(ClientOptions{BaseURL: server.URL + "/api/models"})
			proof, err := c.CheckEngineModel(t.Context(), f.Row.ID, f.Row.SHA, p)
			assert.Equal(t, tc.wantErr, err != nil)
			assert.Nil(t, proof)
		})
	}
	for _, rev := range []string{"main", "../../../api", strings.Repeat("G", 40)} {
		_, err := NewClient(ClientOptions{}).CheckEngineModel(t.Context(), f.Row.ID, rev, p)
		require.Error(t, err)
	}
	require.False(t, ValidDiscoveryRevision(""))
	assert.Equal(t, metadata.FormatSafetensors, p.Format())
}

func TestEngineSearchIgnoresUpstreamCompatibility(t *testing.T) {
	f := checkpoints(t)[0]
	f.Row.SHA = "main"
	f.Row.Compatibility = &metadata.DiscoveryCompatibility{Engine: "vllm", Runtime: "vllm", Revision: "main"}
	p, err := NewEngineProfile("vllm", vllmRelease, "")
	require.NoError(t, err)
	client, hits := serveCheckpoint(t, f, p.Format())
	page, err := client.SearchEngineModels(t.Context(), SearchParams{}, p)
	require.NoError(t, err)
	assert.Empty(t, page.Results)
	assert.Zero(t, hits.Load())
}
