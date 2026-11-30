package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/modelregistry"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const discoveryTestSHA = "0123456789abcdef0123456789abcdef01234567"

func TestEngineDiscoverySearchAndCard(t *testing.T) {
	const repo = "org/Qwen"
	const other = "org/unrecognized"
	hubRow := func(id string) map[string]any {
		return map[string]any{
			"id": id, "sha": discoveryTestSHA, "library_name": "transformers", "pipeline_tag": "text-generation",
			"tags":        []string{"transformers", "safetensors"},
			"safetensors": map[string]any{"parameters": map[string]int{"F16": 48}, "total": 48},
			"siblings":    []map[string]any{{"rfilename": "config.json", "size": 80}, {"rfilename": "model.safetensors", "size": 128}, {"rfilename": "tokenizer.json", "size": 16}},
		}
	}
	var failed atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models":
			if r.URL.Query().Get("cursor") == "empty-page" {
				_ = json.NewEncoder(w).Encode([]any{hubRow(other)})
				return
			}
			w.Header().Set("Link", `<https://huggingface.co/api/models?cursor=empty-page>; rel="next"`)
			_ = json.NewEncoder(w).Encode([]any{hubRow(strings.ToLower(repo)), hubRow(other)})
		case "/api/models/" + strings.ToLower(repo), "/api/models/" + strings.ToLower(repo) + "/revision/" + discoveryTestSHA,
			"/api/models/" + repo, "/api/models/" + repo + "/revision/" + discoveryTestSHA:
			if failed.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_ = json.NewEncoder(w).Encode(hubRow(repo))
		case "/api/models/" + other, "/api/models/" + other + "/revision/" + discoveryTestSHA:
			_ = json.NewEncoder(w).Encode(hubRow(other))
		case "/" + repo + "/raw/" + discoveryTestSHA + "/config.json":
			_, _ = fmt.Fprint(w, `{"model_type":"qwen2","architectures":["Qwen2ForCausalLM"],"torch_dtype":"float16"}`)
		case "/" + other + "/raw/" + discoveryTestSHA + "/config.json":
			_, _ = fmt.Fprint(w, `{"model_type":"unknown","architectures":["UnknownModel"],"torch_dtype":"float16"}`)
		case "/" + repo + "/resolve/" + discoveryTestSHA + "/README.md":
			_, _ = fmt.Fprint(w, "# Verified checkpoint\nA pinned card.")
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	cfg := featureTestConfig(t)
	require.NoError(t, cfg.UpdateApp("huggingface", func(svc *config.ServiceConfig) error {
		svc.Runtime.Endpoint = upstream.URL
		svc.Connection = nil
		svc.Runtime.API = nil
		return nil
	}))
	get := func() *config.AppsConfig { return cfg }
	service := NewModelSearchService(get, nil)
	client := discoveryHTTPClient(t, service)
	providers, err := client.GetSearchProviders(t.Context())
	require.NoError(t, err)
	byName := make(map[string]metadata.SearchProvider)
	for _, provider := range providers {
		byName[provider.Name] = provider
	}
	for provider, format := range map[string]string{"vllm": "safetensors", "llamacpp": "gguf", "mlx": "mlx"} {
		assert.Equal(t, "huggingface", byName[provider].Registry)
		assert.Equal(t, format, byName[provider].WeightFormat)
		require.NotNil(t, byName[provider].DiscoveryAvailable)
		assert.True(t, *byName[provider].DiscoveryAvailable)
		assert.True(t, byName[provider].ManualHuggingFace)
	}
	assert.False(t, byName["openai"].ManualHuggingFace)
	query := metadata.SearchQuery{Provider: "vllm", Query: "qwen", Limit: 2}
	page, err := client.SearchModels(t.Context(), query)
	require.NoError(t, err)
	require.Equal(t, "vllm", page.Provider)
	require.Len(t, page.Results, 1)
	d := page.Results[0].Discovery
	assert.Equal(t, repo, d.APIID)
	assert.Equal(t, "huggingface", d.Provider)
	require.NotNil(t, d.Compatibility)
	assert.Equal(t, discoveryTestSHA, d.Compatibility.Revision)
	assert.Equal(t, "vllm", d.Compatibility.Engine)
	assert.Equal(t, "safetensors", d.Compatibility.Format)
	assert.Equal(t, "qwen2", d.Compatibility.Architecture)
	require.NotNil(t, page.Pagination.Cursor)
	assert.True(t, page.Pagination.HasNext)
	query.Cursor = page.Pagination.Cursor.Next
	next, err := client.SearchModels(t.Context(), query)
	require.NoError(t, err)
	assert.Empty(t, next.Results)
	assert.False(t, next.Pagination.HasNext)

	card, err := client.GetModelCard(t.Context(), "vllm", strings.ToLower(repo))
	require.NoError(t, err)
	assert.Equal(t, repo, card.Discovery.APIID)
	assert.Equal(t, d.Compatibility, card.Discovery.Compatibility)
	assert.Contains(t, card.Discovery.README, "pinned card")
	_, err = service.checkEngineModel(t.Context(), "vllm", repo, strings.Repeat("f", 40), weightInspection{})
	var routed *RoutedError
	require.ErrorAs(t, err, &routed)
	assert.Equal(t, http.StatusConflict, routed.StatusCode)
	failed.Store(true)
	_, err = service.checkEngineModel(t.Context(), "vllm", repo, discoveryTestSHA, weightInspection{})
	require.ErrorAs(t, err, &routed)
	assert.Equal(t, http.StatusBadGateway, routed.StatusCode)
	failed.Store(false)
	require.NoError(t, cfg.UpdateApp("vllm", func(svc *config.ServiceConfig) error {
		svc.Capabilities.Architectures = []string{"llama"}
		return nil
	}))
	query.Cursor = ""
	excluded, err := client.SearchModels(t.Context(), query)
	require.NoError(t, err)
	assert.Empty(t, excluded.Results, "changing the provider's family restriction invalidates the search cache")
	require.NoError(t, cfg.UpdateApp("vllm", func(svc *config.ServiceConfig) error {
		svc.PinnedVersion = "custom"
		return nil
	}))
	for _, row := range service.engineDiscoveryProviders(cfg) {
		if row["name"] == "vllm" {
			assert.Equal(t, false, row["discovery_available"])
			assert.Equal(t, true, row["manual_huggingface"])
			return
		}
	}
	t.Fatal("vLLM must remain available for a direct model import")
}

func TestScopedVariantsFilterUnverifiedFilesAndRecommendAgain(t *testing.T) {
	t.Setenv("ZZROUTER_TEST_HOME", t.TempDir())
	t.Setenv("ZZROUTER_MODEL_DIR", t.TempDir())
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/models/org/model/revision/"+discoveryTestSHA, r.URL.Path)
		assert.Equal(t, "true", r.URL.Query().Get("blobs"))
		_, _ = fmt.Fprintf(w, `{"id":"org/model","sha":"%s","gguf":{"architecture":"qwen2"},"siblings":[{"rfilename":"unchecked-Q4_K_M.gguf","size":10},{"rfilename":"model-Q8_0.gguf","size":20},{"rfilename":"mmproj-F16.gguf","size":3}]}`, discoveryTestSHA)
	}))
	defer hub.Close()
	cfg := featureTestConfig(t)
	require.NoError(t, cfg.UpdateApp("huggingface", func(svc *config.ServiceConfig) error {
		svc.Runtime.Endpoint = hub.URL
		svc.Connection = nil
		svc.Runtime.API = nil
		return nil
	}))
	get := func() *config.AppsConfig { return cfg }
	reg, err := modelregistry.NewRegistry(get)
	require.NoError(t, err)
	t.Cleanup(reg.Stop)
	ctrl := NewRegistriesController(func() *modelregistry.Registry { return reg }, get)
	var expected weightInspection
	ctrl.checkDiscovery = func(_ context.Context, engine, repo, sha string, selection weightInspection) (*metadata.DiscoveryCompatibility, error) {
		assert.Equal(t, expected, selection)
		assert.Equal(t, "llamacpp", engine)
		assert.Equal(t, "org/model", repo)
		assert.Equal(t, discoveryTestSHA, sha)
		return &metadata.DiscoveryCompatibility{RepositoryID: repo, Engine: engine, Runtime: engine, Format: "gguf", Revision: sha, Files: []string{"model-Q8_0.gguf"},
			FileArchitectures: map[string]string{"model-Q8_0.gguf": "llama"}}, nil
	}
	engine := gin.New()
	ctrl.RegisterPublicRoutes(engine.Group(apipath.Base))
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, apipath.RegistriesHuggingFaceVariants+"?id=org/model&engine=llamacpp&revision="+discoveryTestSHA, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out struct {
		Data metadata.HuggingFaceVariantsResponse
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Len(t, out.Data.Variants, 1)
	assert.Equal(t, "model-Q8_0.gguf", out.Data.Variants[0].File)
	assert.True(t, out.Data.Variants[0].Recommended)
	assert.Equal(t, "llama", out.Data.Variants[0].Architecture)
	assert.Empty(t, out.Data.Architecture, "the repository's qwen2 hint cannot represent the selected file")
	require.NotNil(t, out.Data.Compatibility)
	assert.Equal(t, discoveryTestSHA, out.Data.Compatibility.Revision)
	expected = weightInspection{manual: true, file: "model-Q8_0.gguf"}
	query := url.Values{"id": {"https://huggingface.co/org/model/blob/main/model-Q8_0.gguf"}, "engine": {"llamacpp"}, "revision": {discoveryTestSHA}, "manual": {"true"}}
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, apipath.RegistriesHuggingFaceVariants+"?"+query.Encode(), nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	out.Data = metadata.HuggingFaceVariantsResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Nil(t, out.Data.Compatibility)
	require.NotNil(t, out.Data.ManualSelection)
	assert.Equal(t, []string{expected.file}, out.Data.ManualSelection.Files)
}
