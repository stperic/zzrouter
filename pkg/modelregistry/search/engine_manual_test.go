package search

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualVLLMSelectionIsSeparateFromCatalog(t *testing.T) {
	// Reduced public Hub responses at the SHAs in the fixture. The first native
	// class is absent from our release catalog. The second uses GPTQ I32/F16.
	data, err := os.ReadFile("testdata/manual_checkpoints.json")
	require.NoError(t, err)
	var fixtures []checkpointFixture
	require.NoError(t, json.Unmarshal(data, &fixtures))
	manual, err := NewManualEngineProfile("vllm")
	require.NoError(t, err)
	catalog, err := NewEngineProfile("vllm", vllmRelease, "")
	require.NoError(t, err)
	for _, f := range fixtures {
		t.Run(f.Row.ID, func(t *testing.T) {
			c, listings := serveCheckpoint(t, f, manual.Format())
			page, err := c.SearchEngineModels(t.Context(), SearchParams{Search: f.Row.ID}, catalog)
			require.NoError(t, err)
			assert.Empty(t, page.Results)
			verified, err := c.CheckEngineModel(t.Context(), f.Row.ID, "", catalog)
			require.NoError(t, err)
			assert.Nil(t, verified)

			var cfg checkpointConfig
			require.NoError(t, json.Unmarshal(f.Config, &cfg))
			fromHead, err := c.CheckManualEngineModel(t.Context(), f.Row.ID, "", manual)
			require.NoError(t, err)
			require.NotNil(t, fromHead)
			assert.Equal(t, &metadata.DiscoveryCompatibility{RepositoryID: f.Row.ID, Engine: "vllm", Runtime: "vllm", Revision: f.Row.SHA,
				Format: metadata.FormatSafetensors, Architecture: cfg.ModelType}, fromHead)
			pinned, err := c.CheckManualEngineModel(t.Context(), f.Row.ID, fromHead.Revision, manual)
			require.NoError(t, err)
			assert.Equal(t, fromHead, pinned)
			expected := 4
			if f.Row.ID == "Qwen/Qwen2.5-0.5B-Instruct-GPTQ-Int4" {
				expected = 3 // Catalog rejects the packed ranking entry before reading its files.
			}
			assert.EqualValues(t, expected, listings.Load())
		})
	}
}

func TestManualAndCatalogProfilesCannotBeInterchanged(t *testing.T) {
	_, err := NewManualEngineProfile("ollama")
	require.Error(t, err)
	manual, err := NewManualEngineProfile("vllm")
	require.NoError(t, err)
	verified, err := NewEngineProfile("vllm", vllmRelease, "")
	require.NoError(t, err)
	c := NewClient(ClientOptions{BaseURL: "http://invalid"})
	_, err = c.CheckEngineModel(t.Context(), "org/model", "", manual)
	require.ErrorContains(t, err, "release profile")
	_, err = c.SearchEngineModels(t.Context(), SearchParams{}, manual)
	require.ErrorContains(t, err, "discovery profile")
	_, err = c.CheckManualEngineModel(t.Context(), "org/model", "", verified)
	require.ErrorContains(t, err, "manual engine profile")
	_, err = c.CheckManualEngineModel(t.Context(), "org/model", "main", manual)
	require.ErrorContains(t, err, "revision")
}

func TestDirectoryIncludesSecondaryWeightIndexes(t *testing.T) {
	const first = "pytorch_model-00001-of-00002.bin"
	const second = "pytorch_model-00002-of-00002.bin"
	cases := []struct {
		name, indexDir string
		weightMap      map[string]string
		siblings       []string
		want, lfs      bool
	}{
		{"parallel PyTorch release", "", map[string]string{"a": first, "b": second}, []string{first, second}, true, false},
		{"LFS secondary index", "", map[string]string{"a": first, "b": second}, []string{first, second}, true, true},
		{"nested release", "pytorch/", map[string]string{"a": first, "b": second}, []string{"pytorch/" + first, "pytorch/" + second}, true, false},
		{"missing relative shard", "pytorch/", map[string]string{"a": first, "b": second}, []string{first, second}, false, false},
		{"incomplete set in index", "", map[string]string{"a": first}, []string{first}, false, false},
		{"empty secondary index", "", nil, []string{first, second}, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := checkpoints(t)[0]
			index := tc.indexDir + "pytorch_model.bin.index.json"
			f.Row.Siblings = append(f.Row.Siblings, hfSibling{Rfilename: index, Size: 200})
			for _, name := range tc.siblings {
				f.Row.Siblings = append(f.Row.Siblings, hfSibling{Rfilename: name, Size: 80})
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/models/" + f.Row.ID + "/revision/" + f.Row.SHA:
					_ = json.NewEncoder(w).Encode(f.Row)
				case "/" + f.Row.ID + "/raw/" + f.Row.SHA + "/config.json":
					_, _ = w.Write(f.Config)
				case "/" + f.Row.ID + "/raw/" + f.Row.SHA + "/" + index:
					if tc.lfs {
						_, _ = w.Write([]byte("version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("a", 64) + "\nsize 200\n"))
						return
					}
					_ = json.NewEncoder(w).Encode(checkpointIndex{Weights: tc.weightMap})
				case "/" + f.Row.ID + "/resolve/" + f.Row.SHA + "/" + index:
					assert.True(t, tc.lfs)
					assert.Equal(t, fmt.Sprintf("bytes=0-%d", weightIndexLimit), r.Header.Get("Range"))
					w.WriteHeader(http.StatusPartialContent)
					_ = json.NewEncoder(w).Encode(checkpointIndex{Weights: tc.weightMap})
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			c := NewClient(ClientOptions{BaseURL: srv.URL + "/api/models"})
			profile, err := NewManualEngineProfile("vllm")
			require.NoError(t, err)
			got, err := c.CheckManualEngineModel(t.Context(), f.Row.ID, f.Row.SHA, profile)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got != nil)

			verified, err := NewEngineProfile("vllm", vllmRelease, "")
			require.NoError(t, err)
			got, err = c.CheckEngineModel(t.Context(), f.Row.ID, f.Row.SHA, verified)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got != nil)
		})
	}
}

func TestSecondaryIndexWorkIsBounded(t *testing.T) {
	row := &ModelInfo{ID: "org/model", SHA: strings.Repeat("c", 40), Siblings: []hfSibling{{Rfilename: "tensor.bin", Size: 20}}}
	for i := range maxSecondaryWeightIndexes + 2 {
		row.Siblings = append(row.Siblings, hfSibling{Rfilename: fmt.Sprintf("extra%d.bin.index.json", i), Size: 40})
	}
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_ = json.NewEncoder(w).Encode(checkpointIndex{Weights: map[string]string{"a": "tensor.bin"}})
	}))
	defer srv.Close()
	c := NewClient(ClientOptions{BaseURL: srv.URL + "/api/models"})
	ok, err := c.extraIndexesComplete(t.Context(), row)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.LessOrEqual(t, requests.Load(), int32(maxSecondaryWeightIndexes))
}

func TestManualCheckpointLayout(t *testing.T) {
	cases := []struct {
		name, engine, runtime string
		fixture               int
		allowedFamilies       []string
		change                func(*checkpointFixture)
	}{
		{name: "restricted provider", engine: "vllm", allowedFamilies: []string{"llama"}},
		{name: "native Transformers lookup can use model_type", engine: "vllm", runtime: "vllm", change: func(f *checkpointFixture) {
			f.Config = json.RawMessage(`{"model_type":"unlisted","auto_map":{"AutoModel":"model.Model"}}`)
		}},
		{name: "MLX text", engine: "mlx", fixture: 1, runtime: "mlx"},
		{name: "MLX vision", engine: "mlx", fixture: 2, runtime: "mlx-vlm"},
		{name: "MLX vision with an ancillary feature file", engine: "mlx", fixture: 2, runtime: "mlx-vlm", change: func(f *checkpointFixture) {
			f.Row.Siblings = append(f.Row.Siblings, hfSibling{Rfilename: "tools.json", Size: 4})
		}},
		{name: "unlisted MLX text and packing", engine: "mlx", fixture: 1, runtime: "mlx", change: func(f *checkpointFixture) {
			f.Row.ID, f.Row.LibraryName, f.Row.Tags = "org/unlisted", "transformers", nil
			f.Config = json.RawMessage(`{"model_type":"next_family","quantization":{"bits":4,"group_size":16,"mode":"nvfp4","layer.1":{"bits":8}}}`)
		}},
		{name: "MLX custom model module", engine: "mlx", fixture: 1, change: func(f *checkpointFixture) {
			f.Config = json.RawMessage(`{"model_type":"qwen2","model_file":"model.py"}`)
		}},
		{name: "MLX vision missing processor", engine: "mlx", fixture: 2, change: func(f *checkpointFixture) {
			f.Row.Siblings = slices.DeleteFunc(f.Row.Siblings, func(s hfSibling) bool { return s.Rfilename == "preprocessor_config.json" })
		}},
		{name: "MLX checkpoint sent to vLLM", engine: "vllm", fixture: 1},
		{name: "packed MLX without tags sent to vLLM", engine: "vllm", fixture: 1, change: func(f *checkpointFixture) {
			f.Row.ID, f.Row.LibraryName, f.Row.Tags = "org/unlisted", "", nil
		}},
		{name: "U32 MLX packing without Transformers quant method", engine: "vllm", fixture: 1, change: func(f *checkpointFixture) {
			f.Row.ID, f.Row.LibraryName, f.Row.Tags = "org/unlisted", "", nil
			f.Config = json.RawMessage(`{"model_type":"qwen2","quantization_config":{"bits":4,"group_size":64}}`)
		}},
		{name: "ordinary Transformers weights sent to MLX", engine: "mlx"},
		{name: "malformed pack declaration", engine: "vllm", change: func(f *checkpointFixture) {
			f.Config = json.RawMessage(`{"model_type":"qwen2","quantization_config":"gptq"}`)
		}},
		{name: "adapter-only", engine: "vllm", change: func(f *checkpointFixture) {
			f.Row.Siblings = append(f.Row.Siblings, hfSibling{Rfilename: "adapter_config.json", Size: 200})
		}},
		{name: "mixed directory", engine: "vllm", change: func(f *checkpointFixture) {
			f.Row.Siblings = append(f.Row.Siblings, hfSibling{Rfilename: "other.gguf", Size: 300})
		}},
		{name: "omitted shard", engine: "mlx", fixture: 1, change: func(f *checkpointFixture) {
			for i := range f.Row.Siblings {
				if f.Row.Siblings[i].Rfilename == "model.safetensors" {
					f.Row.Siblings[i].Rfilename = "model-00001-of-00002.safetensors"
				}
			}
			f.Index = json.RawMessage(`{"weight_map":{"layer":"model-00001-of-00002.safetensors"}}`)
		}},
		{name: "index references missing file", engine: "mlx", fixture: 1, change: func(f *checkpointFixture) {
			f.Index = json.RawMessage(`{"weight_map":{"layer":"absent.safetensors"}}`)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := checkpoints(t)[tc.fixture]
			if tc.change != nil {
				tc.change(&f)
			}
			profile, err := NewManualEngineProfile(tc.engine, tc.allowedFamilies...)
			require.NoError(t, err)
			c, _ := serveCheckpoint(t, f, profile.Format())
			got, err := c.CheckManualEngineModel(t.Context(), f.Row.ID, f.Row.SHA, profile)
			require.NoError(t, err)
			if tc.runtime == "" {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tc.runtime, got.Runtime)
			if tc.runtime == "mlx-vlm" {
				assert.Equal(t, "vision", got.RequiredFeature)
			} else {
				assert.Empty(t, got.RequiredFeature)
			}
			assert.Equal(t, tc.engine, got.Engine)
			assert.Equal(t, f.Row.SHA, got.Revision)
			assert.Empty(t, got.Version)
		})
	}
}

func TestManualGGUFUsesFileIdentityAndProviderRestrictions(t *testing.T) {
	valid, err := os.ReadFile("testdata/qwen3_bf16_header.bin")
	require.NoError(t, err)
	header := bytes.Replace(valid, []byte("qwen3"), []byte("nova7"), 1)
	const validFile = "nested/model-Q4.gguf"
	row := ModelInfo{ID: "org/new-gguf", SHA: strings.Repeat("b", 40), GGUF: map[string]any{"architecture": "llama"},
		Siblings: []hfSibling{{Rfilename: validFile, Size: 1024}, {Rfilename: "missing-00001-of-00002.gguf", Size: 256},
			{Rfilename: "projector.gguf", Size: 1024}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/" + row.ID + "/revision/" + row.SHA:
			_ = json.NewEncoder(w).Encode(row)
		case "/" + row.ID + "/resolve/" + row.SHA + "/" + validFile:
			_, _ = w.Write(header)
		case "/" + row.ID + "/resolve/" + row.SHA + "/projector.gguf":
			_, _ = w.Write(bytes.Replace(header, []byte("model"), []byte("other"), 1))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewClient(ClientOptions{BaseURL: srv.URL + "/api/models"})
	p, err := NewManualEngineProfile("llamacpp")
	require.NoError(t, err)
	result, err := c.CheckManualEngineModel(t.Context(), row.ID, row.SHA, p)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Empty(t, result.Version)
	assert.Equal(t, []string{validFile}, result.Files)
	assert.Equal(t, map[string]string{validFile: "nova7"}, result.FileArchitectures)
	assert.False(t, p.acceptsGGUF("clip", 1))
	catalog, err := NewEngineProfile("llamacpp", llamacppRelease, "")
	require.NoError(t, err)
	result, err = c.CheckEngineModel(t.Context(), row.ID, row.SHA, catalog)
	require.NoError(t, err)
	assert.Nil(t, result)
	strata, err := NewManualEngineProfile("strata", "qwen4exp")
	require.NoError(t, err)
	assert.True(t, strata.acceptsGGUF("qwen4exp", 1), "a new quantization is an operator choice")
	result, err = c.CheckManualEngineModel(t.Context(), row.ID, row.SHA, strata)
	require.NoError(t, err)
	assert.Nil(t, result, "the repository summary cannot override the provider's architecture declaration")
}

func TestManualGGUFFileOutsideDefaultPreview(t *testing.T) {
	header, err := os.ReadFile("testdata/qwen3_bf16_header.bin")
	require.NoError(t, err)
	const target = "other/model-extra.gguf"
	const auxiliary = "separate/vision.gguf"
	row := ModelInfo{ID: "org/many-variants", SHA: strings.Repeat("a", 40), Siblings: []hfSibling{
		{Rfilename: target, Size: 1500}, {Rfilename: auxiliary, Size: 1500}, {Rfilename: "mmproj-f16.gguf", Size: 1500},
		{Rfilename: "split-00001-of-00002.gguf", Size: 1500}, {Rfilename: "other-00002-of-00002.gguf", Size: 1500},
	}}
	for i := range ggufDetailProbes + 1 {
		row.Siblings = append(row.Siblings, hfSibling{Rfilename: fmt.Sprintf("choice-%02d-Q4_K_M.gguf", i), Size: 1500})
	}
	var probes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/models/"+row.ID, r.URL.Path == "/api/models/"+row.ID+"/revision/"+row.SHA:
			_ = json.NewEncoder(w).Encode(row)
		case strings.HasPrefix(r.URL.Path, "/"+row.ID+"/resolve/"+row.SHA+"/"):
			probes.Add(1)
			if strings.HasSuffix(r.URL.Path, "/"+auxiliary) {
				_, _ = w.Write(bytes.Replace(header, []byte("model"), []byte("other"), 1))
			} else {
				_, _ = w.Write(header)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewClient(ClientOptions{BaseURL: srv.URL + "/api/models"})
	profile, err := NewManualEngineProfile("llamacpp")
	require.NoError(t, err)
	page, err := c.CheckManualEngineModel(t.Context(), row.ID, "", profile)
	require.NoError(t, err)
	require.NotNil(t, page)
	assert.NotContains(t, page.Files, target)
	assert.EqualValues(t, ggufDetailProbes, probes.Swap(0))
	for _, rev := range []string{"", row.SHA} {
		chosen, err := c.CheckManualEngineFile(t.Context(), row.ID, rev, profile, target)
		require.NoError(t, err)
		require.NotNil(t, chosen)
		assert.Equal(t, []string{target}, chosen.Files)
		assert.Equal(t, "qwen3", chosen.FileArchitectures[target])
		assert.Equal(t, row.SHA, chosen.Revision)
		assert.EqualValues(t, 1, probes.Swap(0), "probe only the requested file")
	}
	for _, file := range []string{"other/model-EXTRA.gguf", "mmproj-f16.gguf", "split-00001-of-00002.gguf", "other-00002-of-00002.gguf"} {
		chosen, err := c.CheckManualEngineFile(t.Context(), row.ID, row.SHA, profile, file)
		require.NoError(t, err)
		assert.Nil(t, chosen)
	}
	assert.Zero(t, probes.Load())
	chosen, err := c.CheckManualEngineFile(t.Context(), row.ID, row.SHA, profile, auxiliary)
	require.NoError(t, err)
	assert.Nil(t, chosen)
	assert.EqualValues(t, 1, probes.Swap(0))
	strata, err := NewManualEngineProfile("strata", "qwen4exp")
	require.NoError(t, err)
	chosen, err = c.CheckManualEngineFile(t.Context(), row.ID, row.SHA, strata, target)
	require.NoError(t, err)
	assert.Nil(t, chosen)
	assert.EqualValues(t, 1, probes.Swap(0))
	for _, file := range []string{"", "../other/model-extra.gguf", "config.json"} {
		_, err := c.CheckManualEngineFile(t.Context(), row.ID, row.SHA, profile, file)
		require.ErrorContains(t, err, "file path")
	}
	vllm, err := NewManualEngineProfile("vllm")
	require.NoError(t, err)
	_, err = c.CheckManualEngineFile(t.Context(), row.ID, row.SHA, vllm, target)
	require.ErrorContains(t, err, "GGUF")
}
