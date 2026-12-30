package search

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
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

func TestEngineBrowseUsesHubCandidateScope(t *testing.T) {
	for _, tc := range []struct{ engine, version, query string }{
		{"vllm", vllmRelease, ""},
		{"llamacpp", llamacppRelease, ""},
		{"strata", strataRelease, "Qwen3.8-Flash-Next"},
		{"mlx", mlxRelease, ""},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			profile, err := NewEngineProfile(tc.engine, tc.version, "", "qwen4exp")
			require.NoError(t, err)
			requests := make(chan *http.Request, 4)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- r
				_, _ = w.Write([]byte(`[]`))
			}))
			t.Cleanup(srv.Close)
			client := NewClient(ClientOptions{BaseURL: srv.URL + "/api/models"})
			for _, params := range []SearchParams{
				{}, {Pagination: PaginationParams{Cursor: "next"}}, {Search: "owner/exact-model", Sort: "likes"}, {Author: "publisher", Filter: []string{"text-generation"}},
			} {
				_, err := client.SearchEngineModels(t.Context(), params, profile)
				require.NoError(t, err)
				q := (<-requests).URL.Query()
				assert.False(t, q.Has("apps"))
				assert.Contains(t, q["filter"], profile.Format())
				assert.Equal(t, params.Pagination.Cursor, q.Get("cursor"))
				expectedSort := "trendingScore"
				if tc.engine == "vllm" {
					expectedSort = "downloads"
				}
				if params.Sort != "" {
					expectedSort = params.Sort
				}
				assert.Equal(t, expectedSort, q.Get("sort"))
				if params.Search == "" && params.Author == "" && len(params.Filter) == 0 {
					assert.Equal(t, tc.query, q.Get("search"))
				} else {
					assert.Equal(t, params.Search, q.Get("search"))
					assert.Equal(t, params.Author, q.Get("author"))
				}
			}
		})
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

func TestEnginePageRejectsCursorCycle(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next := "A"
		if r.URL.Query().Get("cursor") == "A" {
			next = "B"
		}
		w.Header().Set("Link", fmt.Sprintf(`<https://huggingface.co/api/models?cursor=%s>; rel="next"`, next))
		_, _ = w.Write([]byte("[]"))
	}))
	defer hub.Close()
	profile, err := NewEngineProfile("vllm", vllmRelease, "")
	require.NoError(t, err)
	client := NewClient(ClientOptions{BaseURL: hub.URL + "/api/models"})
	_, err = client.SearchEngineModels(t.Context(), SearchParams{Pagination: PaginationParams{Cursor: "A"}}, profile)
	require.ErrorContains(t, err, "repeated discovery cursor")
}

func TestEnginePageFillsFromHubContinuationWithORTags(t *testing.T) {
	f := checkpoints(t)[0]
	embedding, generation, ignored := f.Row, f.Row, f.Row
	embedding.ID, embedding.Tags = "org/embedding", []string{"feature-extraction"}
	generation.ID, generation.Tags = "org/generation", []string{"text-generation"}
	ignored.ID, ignored.Tags = "org/ignored", []string{"fill-mask"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/models" {
			query := r.URL.Query()
			assert.Equal(t, []string{metadata.FormatSafetensors}, query["filter"])
			var rows []ModelInfo
			var next string
			switch cursor := query.Get("cursor"); cursor {
			case "":
				assert.Equal(t, "2", query.Get("limit"))
				rows = []ModelInfo{ignored, embedding}
				next = "2"
			case "8":
				assert.Equal(t, "1", query.Get("limit"))
				rows = []ModelInfo{generation}
				next = "tail"
			case "tail":
				assert.Equal(t, "2", query.Get("limit"))
				rows = []ModelInfo{ignored}
			default:
				assert.Equal(t, "1", query.Get("limit"))
				batch, err := strconv.Atoi(cursor)
				if err != nil || batch < 2 || batch > 7 {
					t.Errorf("unexpected Hub query %s", query.Encode())
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				rows, next = []ModelInfo{ignored}, strconv.Itoa(batch+1)
			}
			if next != "" {
				w.Header().Set("Link", fmt.Sprintf(`<https://huggingface.co/api/models?cursor=%s>; rel="next"`, next))
			}
			_ = json.NewEncoder(w).Encode(rows)
			return
		}
		for _, row := range []ModelInfo{embedding, generation} {
			switch r.URL.Path {
			case "/api/models/" + row.ID + "/revision/" + row.SHA:
				_ = json.NewEncoder(w).Encode(row)
				return
			case "/" + row.ID + "/raw/" + row.SHA + "/config.json":
				_, _ = w.Write(f.Config)
				return
			case "/" + row.ID + "/raw/" + row.SHA + "/model.safetensors.index.json":
				_, _ = w.Write(f.Index)
				return
			}
		}
		t.Errorf("unexpected verification request %s", r.URL.Path)
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	client := NewClient(ClientOptions{BaseURL: server.URL + "/api/models"})
	profile, err := NewEngineProfile("vllm", vllmRelease, "")
	require.NoError(t, err)
	params := SearchParams{Filter: []string{"feature-extraction", "text-generation"}, TagLogic: "OR", Pagination: PaginationParams{Limit: 2}}
	page, err := client.SearchEngineModels(t.Context(), params, profile)
	require.NoError(t, err)
	require.Len(t, page.Results, 2)
	assert.Equal(t, embedding.ID, page.Results[0].ID)
	assert.Equal(t, generation.ID, page.Results[1].ID)
	assert.Equal(t, 2, page.Total)
	assert.False(t, page.IsTotalExact)
	require.True(t, page.HasMore)
	params.Pagination.Cursor = page.Cursor.Next
	assert.Equal(t, "tail", params.Pagination.Cursor)
	next, err := client.SearchEngineModels(t.Context(), params, profile)
	require.NoError(t, err)
	assert.Empty(t, next.Results)
	assert.False(t, next.HasMore)
}

func serveCheckpoint(t *testing.T, f checkpointFixture, queryFilter string, topUpStatus ...int) (*Client, *atomic.Int32) {
	t.Helper()
	listings := new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models":
			assert.Contains(t, r.URL.Query()["filter"], queryFilter)
			assert.Contains(t, r.URL.Query()["expand"], "sha")
			if len(topUpStatus) > 0 {
				if r.URL.Query().Get("cursor") == "continuation" {
					w.WriteHeader(topUpStatus[0])
					return
				}
				w.Header().Set("Link", `<https://huggingface.co/api/models?cursor=continuation>; rel="next"`)
			}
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

func TestEngineSearchPreservesVerifiedPrefixOnTopUpFailure(t *testing.T) {
	f := checkpoints(t)[0]
	profile, err := NewEngineProfile("vllm", vllmRelease, "")
	require.NoError(t, err)
	client, _ := serveCheckpoint(t, f, profile.Format(), http.StatusTooManyRequests)
	page, err := client.SearchEngineModels(t.Context(), SearchParams{Pagination: PaginationParams{Limit: 2}}, profile)
	var rateLimit *HubRateLimitError
	require.ErrorAs(t, err, &rateLimit)
	require.NotNil(t, page)
	require.Len(t, page.Results, 1)
	require.Equal(t, "continuation", page.Cursor.Next)
}

func TestEngineSearchFillsTallPageInGlobalRankOrder(t *testing.T) {
	const viewportRows = 58
	const candidates = 128
	sha := strings.Repeat("e", 40)
	record := func(index int) ModelInfo {
		if index == 18 {
			index = 0 // The next Hub batch repeats the first repository.
		}
		dtype := "BF16"
		if index%3 == 1 {
			dtype = "I8"
		}
		return ModelInfo{ID: fmt.Sprintf("org/model-%03d", index), SHA: sha,
			Safetensors: map[string]any{"parameters": map[string]int{dtype: 16}, "total": 16},
			Siblings:    []hfSibling{{Rfilename: "config.json", Size: 64}, {Rfilename: "tokenizer.json", Size: 64}, {Rfilename: "model.safetensors", Size: 128}}}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/models":
			q := r.URL.Query()
			assert.Equal(t, "trendingScore", q.Get("sort"))
			if q.Has("search") {
				assert.Equal(t, "model", q.Get("search"))
			}
			limit, _ := strconv.Atoi(q.Get("limit"))
			start, _ := strconv.Atoi(q.Get("cursor"))
			end := min(start+limit, candidates)
			rows := make([]ModelInfo, 0, end-start)
			for i := start; i < end; i++ {
				rows = append(rows, record(i))
			}
			if end < candidates {
				w.Header().Set("Link", fmt.Sprintf(`<https://huggingface.co/api/models?cursor=%d>; rel="next"`, end))
			}
			_ = json.NewEncoder(w).Encode(rows)
		case strings.HasPrefix(r.URL.Path, "/api/models/org/model-"):
			id := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/models/org/model-"), "/")[0]
			index, _ := strconv.Atoi(id)
			_ = json.NewEncoder(w).Encode(record(index))
		case strings.HasSuffix(r.URL.Path, "/config.json"):
			_, _ = fmt.Fprint(w, `{"architectures":["Qwen2ForCausalLM"],"model_type":"qwen2"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := NewClient(ClientOptions{BaseURL: server.URL + "/api/models"})
	profile, err := NewEngineProfile("vllm", vllmRelease, "")
	require.NoError(t, err)
	query := SearchParams{Sort: "popular", Pagination: PaginationParams{Limit: viewportRows}}
	page, err := client.SearchEngineModels(t.Context(), query, profile)
	require.NoError(t, err)
	require.Len(t, page.Results, viewportRows)
	require.NotEmpty(t, page.Cursor.Next)
	var ranked []string
	for i := range candidates {
		if i%3 != 1 && i != 18 {
			ranked = append(ranked, record(i).ID)
		}
	}
	query.Pagination.Cursor = page.Cursor.Next
	next, err := client.SearchEngineModels(t.Context(), query, profile)
	require.NoError(t, err)
	for i, row := range append(page.Results, next.Results...) {
		require.Equal(t, ranked[i], row.ID)
		require.NotNil(t, row.Compatibility)
	}
	require.Len(t, next.Results, len(ranked)-viewportRows)
	require.False(t, next.HasMore)

	query.NamePattern = "MODEL*003"
	query.Pagination = PaginationParams{Limit: 1}
	filtered, err := client.SearchEngineModels(t.Context(), query, profile)
	require.NoError(t, err)
	require.Len(t, filtered.Results, 1)
	require.Equal(t, record(3).ID, filtered.Results[0].ID)
	require.Equal(t, "4", filtered.Cursor.Next)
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
			assert.False(t, page.HasMore)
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

func TestEngineSearchSkipsVLLMEvidenceForUnsupportedRankedWeights(t *testing.T) {
	f := checkpoints(t)[0]
	f.Row.Safetensors = map[string]any{
		"parameters": map[string]any{"F16": 1024, "I8": 128},
		"total":      1152,
	}
	profile, err := NewEngineProfile("vllm", vllmRelease, "")
	require.NoError(t, err)
	client, hits := serveCheckpoint(t, f, profile.Format())
	page, err := client.SearchEngineModels(t.Context(), SearchParams{}, profile)
	require.NoError(t, err)
	require.Empty(t, page.Results)
	require.Zero(t, hits.Load(), "the ranked summary already disproves eligibility")
}
