package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/config/backend"
	"github.com/stperic/zzrouter/pkg/modelregistry"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/modelregistry/search"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const discoveryTestSHA = "0123456789abcdef0123456789abcdef01234567"

func TestEngineDiscoverySearchAndCard(t *testing.T) {
	const repo = "org/Qwen"
	const other = "org/unrecognized"
	t.Setenv("TEST_DISCOVERY_TOKEN", "external-hugging-face-fixture")
	var expectedAuth atomic.Value
	expectedAuth.Store("Bearer saved-hugging-face-fixture")
	var gated atomic.Bool
	hubRow := func(id string) map[string]any {
		var access any = false
		if gated.Load() {
			access = "manual"
		}
		return map[string]any{
			"id": id, "sha": discoveryTestSHA, "library_name": "transformers", "pipeline_tag": "text-generation",
			"private": false, "gated": access,
			"tags":        []string{"transformers", "safetensors"},
			"safetensors": map[string]any{"parameters": map[string]int{"F16": 48}, "total": 48},
			"siblings":    []map[string]any{{"rfilename": "config.json", "size": 80}, {"rfilename": "model.safetensors", "size": 128}, {"rfilename": "tokenizer.json", "size": 16}},
		}
	}
	var failed, unavailable atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !assert.Equal(t, expectedAuth.Load().(string), r.Header.Get("Authorization"), "Hub request: %s", r.URL.Path) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/models":
			if r.URL.Query().Get("sort") == "lastModified" && r.URL.Query().Get("cursor") == "2" {
				w.Header().Set("Retry-After", "90")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			rows := []any{hubRow(other)}
			var next string
			switch r.URL.Query().Get("cursor") {
			case "":
				rows = []any{hubRow(strings.ToLower(repo)), hubRow(other)}
				next = "2"
			case "17": // First batch of the next visible page.
			default:
				batch, err := strconv.Atoi(r.URL.Query().Get("cursor"))
				if !assert.NoError(t, err) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				next = strconv.Itoa(batch + 1)
			}
			if next != "" {
				w.Header().Set("Link", fmt.Sprintf(`<https://huggingface.co/api/models?cursor=%s>; rel="next"`, next))
			}
			_ = json.NewEncoder(w).Encode(rows)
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
			if unavailable.Load() {
				w.WriteHeader(http.StatusForbidden)
				return
			}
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
	dir := t.TempDir()
	seedTestProviders(t, dir, []string{"llamacpp", "mlx", "vllm", "strata", "huggingface", "openai"}, nil)
	cfg, err := config.LoadAppsConfig(dir)
	require.NoError(t, err)
	require.NoError(t, cfg.UpdateApp("huggingface", func(svc *config.ServiceConfig) error {
		svc.Runtime.Endpoint = upstream.URL
		svc.Connection = &config.ConnectionConfig{Fields: []config.ConnectionField{{
			ID: "token", Label: "Access token", Type: "text", Secret: true, Env: "TEST_DISCOVERY_TOKEN",
		}}}
		svc.Runtime.API = &config.APIConfig{AuthType: config.AuthTypeBearer, Token: "${TEST_DISCOVERY_TOKEN}"}
		return nil
	}))
	get := func() *config.AppsConfig { return cfg }
	vault, err := openProviderConnectionStore(config.CredentialsConfig{}, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = vault.Close() })
	resolver := backend.NewResolver(get, vault)
	connections := &ProviderConnectionService{resolver: resolver, store: vault, coordinator: func() bool { return true }}
	saved, err := connections.Save(t.Context(), "huggingface", 0, map[string]string{"token": "saved-hugging-face-fixture"}, false)
	require.NoError(t, err)
	require.True(t, saved.Saved)
	require.NotContains(t, saved.Connection.Values, "token")
	service := NewModelSearchService(get, nil, resolver)
	client := discoveryHTTPClient(t, service)
	providers, err := client.GetSearchProviders(t.Context())
	require.NoError(t, err)
	byName := make(map[string]metadata.SearchProvider)
	for _, provider := range providers {
		byName[provider.Name] = provider
	}
	for provider, format := range map[string]string{"vllm": "safetensors", "llamacpp": "gguf", "mlx": "mlx", "strata": "gguf"} {
		assert.Equal(t, "huggingface", byName[provider].Registry)
		assert.Equal(t, format, byName[provider].WeightFormat)
		require.NotNil(t, byName[provider].DiscoveryAvailable)
		assert.True(t, *byName[provider].DiscoveryAvailable)
		assert.True(t, byName[provider].ManualHuggingFace)
	}
	require.NotEmpty(t, byName["vllm"].SortOptions)
	assert.Equal(t, "downloads", byName["vllm"].SortOptions[0])
	assert.Equal(t, "Qwen3.8-Flash-Next", byName["strata"].BrowseQuery)
	assert.False(t, byName["openai"].ManualHuggingFace)
	query := metadata.SearchQuery{Provider: "vllm", Query: "qwen", Limit: 2}
	unavailable.Store(true)
	inconclusive, err := client.SearchModels(t.Context(), query)
	require.NoError(t, err)
	require.Empty(t, inconclusive.Results)
	unavailable.Store(false)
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
	assert.Equal(t, "17", page.Pagination.Cursor.Next)
	query.Cursor = page.Pagination.Cursor.Next
	next, err := client.SearchModels(t.Context(), query)
	require.NoError(t, err)
	assert.Empty(t, next.Results)
	assert.False(t, next.Pagination.HasNext)

	tallTerminal := metadata.SearchQuery{Provider: "vllm", Query: "qwen", Limit: 300}
	tallPage, err := client.SearchModels(t.Context(), tallTerminal)
	require.NoError(t, err)
	require.Equal(t, metadata.MaxVerifiedSearchPageSize, tallPage.Pagination.Limit)
	failed.Store(true)
	tallTerminal.Limit, tallTerminal.Sort, tallTerminal.Full = 500, "downloads", true
	cachedPage, err := client.SearchModels(t.Context(), tallTerminal)
	require.NoError(t, err, "equivalent engine searches must reuse the verified page")
	require.Equal(t, tallPage, cachedPage)
	tallTerminal.Sort = "likes"
	byLikes, err := client.SearchModels(t.Context(), tallTerminal)
	require.NoError(t, err, "a different sort can reuse public compatibility evidence")
	require.Equal(t, tallPage, byLikes)
	gated.Store(true)
	tallTerminal.Sort = "popular"
	_, err = client.SearchModels(t.Context(), tallTerminal)
	require.ErrorContains(t, err, "HTTP 502", "gated repositories must recheck their evidence")
	gated.Store(false)
	failed.Store(false)

	card, err := client.GetModelCard(t.Context(), "vllm", strings.ToLower(repo))
	require.NoError(t, err)
	assert.Equal(t, repo, card.Discovery.APIID)
	assert.Equal(t, d.Compatibility, card.Discovery.Compatibility)
	assert.Contains(t, card.Discovery.README, "pinned card")
	rotated, err := connections.Save(t.Context(), "huggingface", saved.Connection.Revision, map[string]string{"token": "rotated-hugging-face-fixture"}, false)
	require.NoError(t, err)
	expectedAuth.Store("Bearer rotated-hugging-face-fixture")
	refreshed, err := client.SearchModels(t.Context(), tallTerminal)
	require.NoError(t, err)
	require.Len(t, refreshed.Results, 1)
	_, err = client.GetModelCard(t.Context(), "vllm", repo)
	require.NoError(t, err)
	partialQuery := metadata.SearchQuery{Provider: "vllm", Sort: "lastModified", Limit: 2}
	partial, err := client.SearchModels(t.Context(), partialQuery)
	require.NoError(t, err)
	require.Len(t, partial.Results, 1)
	require.NotNil(t, partial.Warning)
	assert.Equal(t, "registry_rate_limited", partial.Warning.Code)
	assert.Equal(t, 90, partial.Warning.RetryAfter)
	require.NotNil(t, partial.Pagination.Cursor)
	assert.Equal(t, "2", partial.Pagination.Cursor.Next)
	partialQuery.Cursor = partial.Pagination.Cursor.Next
	_, err = client.SearchModels(t.Context(), partialQuery)
	require.ErrorContains(t, err, "status 429")
	_, err = connections.Remove(t.Context(), "huggingface", rotated.Connection.Revision)
	require.NoError(t, err)
	expectedAuth.Store("")
	public := metadata.SearchQuery{Provider: "vllm", Query: "qwen", Limit: 2}
	anonymous, err := client.SearchModels(t.Context(), public)
	require.NoError(t, err)
	require.Len(t, anonymous.Results, 1)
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
	t.Setenv("TEST_DISCOVERY_TOKEN", "external-variants-fixture")
	var requests atomic.Int32
	var limited atomic.Bool
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Equal(t, "Bearer saved-variants-fixture", r.Header.Get("Authorization"))
		if limited.Load() {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		assert.Equal(t, "/api/models/org/model/revision/"+discoveryTestSHA, r.URL.Path)
		assert.Equal(t, "true", r.URL.Query().Get("blobs"))
		_, _ = fmt.Fprintf(w, `{"id":"org/model","sha":"%s","gguf":{"architecture":"qwen2"},"siblings":[{"rfilename":"unchecked-Q4_K_M.gguf","size":10},{"rfilename":"model-Q8_0.gguf","size":20},{"rfilename":"mmproj-F16.gguf","size":3}]}`, discoveryTestSHA)
	}))
	defer hub.Close()
	cfg := featureTestConfig(t)
	require.NoError(t, cfg.UpdateApp("huggingface", func(svc *config.ServiceConfig) error {
		svc.Runtime.Endpoint = hub.URL
		svc.Connection = &config.ConnectionConfig{Fields: []config.ConnectionField{{
			ID: "token", Label: "Access token", Type: "text", Secret: true, Env: "TEST_DISCOVERY_TOKEN",
		}}}
		svc.Runtime.API = &config.APIConfig{AuthType: config.AuthTypeBearer, Token: "${TEST_DISCOVERY_TOKEN}"}
		return nil
	}))
	get := func() *config.AppsConfig { return cfg }
	vault, err := openProviderConnectionStore(config.CredentialsConfig{}, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = vault.Close() })
	//nolint:gosec // G101: this fixture value exercises the managed credential path.
	_, err = vault.Replace(t.Context(), "huggingface", 0, map[string]string{
		"token": "saved-variants-fixture", backend.ConnectionEndpointField: hub.URL,
	})
	require.NoError(t, err)
	reg, err := modelregistry.NewRegistry(get, backend.NewResolver(get, vault))
	require.NoError(t, err)
	t.Cleanup(reg.Stop)
	ctrl := NewRegistriesController(func() *modelregistry.Registry { return reg }, get)
	ctrl.hubDiscovery = search.NewHubDiscovery()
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
	limited.Store(true)
	for range 2 {
		w = httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, apipath.RegistriesHuggingFaceVariants+"?"+query.Encode(), nil))
		require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
		require.Equal(t, "60", w.Header().Get("Retry-After"))
	}
	require.Equal(t, int32(3), requests.Load(), "variant inspection must honor the registry cooldown")
}
