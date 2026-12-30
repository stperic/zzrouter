package search

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	client "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/require"
)

func TestEngineDiscoverUsesTheSameColumnLayoutAcrossProviders(t *testing.T) {
	m := activeSearch(t, &discoveryFixture{})
	for _, width := range []int{120, 80, 30} {
		m.TermWidth = width
		var header string
		for _, engine := range []struct{ name, version, format, repo, sort string }{
			{"vllm", "0.29.0", "safetensors", "Qwen/Qwen3", "downloads"},
			{"llamacpp", "b10549", "gguf", "publisher/" + strings.Repeat("long-name-", 14), "popular"},
			{"strata", "0.1.44.1", "gguf", "publisher/shorter-gguf", "createdAt"},
		} {
			m.Provider, m.sortBy = engine.name, engine.sort
			m.providerConfigs = map[string]searchProviderConfig{engine.name: {Enabled: true, Registry: "huggingface"}}
			m.results = []searchResult{{Provider: "huggingface", Name: engine.repo, RawID: engine.repo,
				Downloads: 3520, Likes: 179, TrendingScore: 61, ModifiedAt: "2026-11-01T00:00:00Z",
				Compatibility: &metadata.DiscoveryCompatibility{Runtime: engine.name, Version: engine.version, Format: engine.format},
			}}
			view := ansi.Strip(m.ViewContent())
			line, _, _ := strings.Cut(view, "\n")
			if header == "" {
				header = line
			}
			require.Equal(t, header, line, "engine %s at %d columns", engine.name, width)
			if width == 120 {
				require.Equal(t, []string{"REPOSITORY", "RUNTIME", "FORMAT", "SIZE", "TREND", "DOWNLOADS", "LIKES", "UPDATED"}, strings.Fields(line))
				require.Contains(t, view, "3.5K")
				require.Contains(t, view, "179")
			}
		}
	}
}

func TestEngineDiscoverShowsRegistryMetricsAfterSortingAndResizing(t *testing.T) {
	const repo = "org/verified-model"
	var sorts []string
	m := activeSearch(t, &discoveryFixture{search: func(_ context.Context, query metadata.SearchQuery) (*metadata.SearchPage, error) {
		sorts = append(sorts, query.Sort)
		return &metadata.SearchPage{Results: []metadata.DiscoveryResult{{Discovery: metadata.Discovery{
			Provider: "huggingface", APIID: repo, DisplayName: repo, Downloads: 3300, Likes: 179, TrendingScore: 61,
			CreatedAt: "2026-09-01T00:00:00Z", ModifiedAt: "2026-11-01T00:00:00Z",
			Compatibility: &metadata.DiscoveryCompatibility{Engine: "vllm", Runtime: "vllm", Version: "0.29.0", Revision: strings.Repeat("1", 40), Format: "safetensors"},
		}}}}, nil
	}})
	m.Provider, m.providerKeys = "vllm", []string{"vllm"}
	m.providerConfigs = map[string]searchProviderConfig{"vllm": {Enabled: true, Registry: "huggingface", SortOptions: []string{"downloads", "likes", "createdAt"}}}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m.Update(m.showCatalog()())
	require.Contains(t, m.ViewContent(), "DOWNLOADS")
	require.Contains(t, m.ViewContent(), "3.3K")
	require.Contains(t, m.ViewContent(), "LIKES")
	require.Contains(t, m.ViewContent(), "179")
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	searchKey(m, tea.KeyDown)
	sorting := searchKey(m, tea.KeyEnter)
	require.Contains(t, m.ViewContent(), "Loading likes order")
	m.Update(sorting())
	require.Equal(t, []string{"", "likes"}, sorts)
	m.Update(tea.WindowSizeMsg{Width: 30, Height: 24})
	require.Contains(t, m.ViewContent(), "LIKES")
	require.Contains(t, m.ViewContent(), "179")
}

func TestDiscoverWithEngineKeepsVerifiedWeightsThroughDeployment(t *testing.T) {
	for _, tc := range []struct{ engine, runtime, version, format, file, architecture string }{
		{"llamacpp", "llamacpp", "b10549", "gguf", "model-q4.gguf", "llama"},
		{"strata", "strata", "0.1.44.1", "gguf", "qwen4-iq3.gguf", "qwen4exp"},
		{"vllm", "vllm", "0.29.0", "safetensors", "", "llama"},
		{"mlx", "mlx", "0.31.3", "mlx", "", "qwen2"}, {"mlx", "mlx-vlm", "0.7.6", "mlx", "", "qwen2_vl"},
	} {
		t.Run(tc.runtime, func(t *testing.T) {
			t.Setenv("ZZROUTER_TEST_HOME", t.TempDir())
			const model = "org/model"
			proof := &metadata.DiscoveryCompatibility{Engine: tc.engine, Runtime: tc.runtime, Version: tc.version, Format: tc.format, Revision: strings.Repeat("1", 40)}
			if tc.runtime == "mlx-vlm" {
				proof.RequiredFeature = "vision"
			}
			if tc.file == "" {
				proof.Architecture = tc.architecture
			}
			full := *proof
			if tc.file != "" {
				proof.Files = []string{"search-sample.gguf"}
				full.Files = []string{proof.Files[0], tc.file}
			}
			record := metadata.DiscoveryResult{Discovery: metadata.Discovery{Provider: "huggingface", APIID: model, DisplayName: model, Compatibility: proof}}
			browse := ""
			if tc.engine == "strata" {
				browse = "Qwen3.8-Flash-Next"
			}
			card := record
			card.Discovery.Compatibility = &full
			card.Discovery.URL = "https://hub.example.test/org/model"
			card.Native = map[string]any{"siblings": []any{map[string]any{"rfilename": "generation_config.json"}}}
			writes := make(chan client.DeployRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data any
				q := r.URL.Query()
				switch r.URL.Path {
				case apipath.Search:
					if q.Get("type") == "providers" {
						yes := true
						data = map[string]any{"results": []metadata.SearchProvider{{Name: "huggingface", Enabled: true}, {Name: tc.engine, Registry: "huggingface", BrowseQuery: browse, WeightFormat: tc.format, DiscoveryAvailable: &yes}}}
					} else {
						require.Equal(t, tc.engine, q.Get("provider"))
						if q.Get("cursor") == "" {
							data = metadata.SearchPage{Pagination: metadata.SearchPagination{HasNext: true, Cursor: &metadata.SearchCursor{Next: "next+/="}}}
						} else {
							require.Equal(t, "next+/=", q.Get("cursor"))
							data = metadata.SearchPage{Results: []metadata.DiscoveryResult{record}}
						}
					}
				case apipath.ModelCard(tc.engine, model):
					require.Equal(t, proof.Revision, q.Get("revision"))
					data = card
				case apipath.RegistriesHuggingFaceVariants:
					require.NotEmpty(t, tc.file)
					require.Equal(t, tc.engine, q.Get("engine"))
					require.Equal(t, proof.Revision, q.Get("revision"))
					data = metadata.HuggingFaceVariantsResponse{ModelID: model, Compatibility: &full, Architecture: "repository-hint", Variants: []metadata.GGUFVariant{{File: proof.Files[0], Architecture: tc.architecture, Quantization: "Q4"}, {File: tc.file, Architecture: tc.architecture, Quantization: "Q4"}, {File: "unknown.gguf"}}}
				case apipath.Nodes:
					var nodes []client.NodeWithProviders
					for _, node := range []string{"worker", "unsupported", "outdated-release"} {
						version := ""
						if node == "outdated-release" || tc.runtime == "mlx-vlm" {
							version = "old"
						}
						nodes = append(nodes, client.NodeWithProviders{Name: node, HealthStatus: "healthy", Providers: []client.ProviderWithFormats{{Key: tc.engine, State: "live", Version: version}}})
					}
					data = nodes
				case apipath.Provider(tc.engine) + "/status":
					require.Equal(t, "worker", q.Get("node"))
					data = map[string]any{"installed": true}
				case apipath.Provider(tc.engine) + "/environment":
					require.Equal(t, "mlx-vlm", q.Get("runtime"))
					node := q.Get("node")
					require.Contains(t, []string{"worker", "outdated-release"}, node)
					version := proof.Version
					if node == "outdated-release" {
						version = "old"
					}
					data = map[string]any{"provider": tc.engine, "runtime": proof.Runtime, "installed": true, "installed_manifest": map[string]any{"version": version}}
				case apipath.NodesCompatible:
					require.Equal(t, tc.engine, q.Get("provider"))
					require.Equal(t, "huggingface", q.Get("registry"))
					require.Equal(t, tc.format, q.Get("format"))
					require.Equal(t, tc.architecture, q.Get("architecture"))
					if tc.file == "" {
						require.Equal(t, "true", q.Get("pinned_files"))
					} else {
						require.False(t, q.Has("pinned_files"))
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"assessments": []client.NodeAssessment{
						{Node: "worker", Provider: tc.engine, Status: "unknown", UnknownCause: "budget_not_sized"},
						{Node: "unsupported", Provider: tc.engine, Status: "unknown", UnknownCause: "provider_not_eligible"},
						{Node: "outdated-release", Provider: tc.engine, Status: "fit"},
					}}})
					return
				case apipath.Deployments:
					var request client.DeployRequest
					require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
					writes <- request
					data = client.Deployment{ID: "job"}
				default:
					t.Errorf("unexpected request %s", r.URL)
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			}))
			t.Cleanup(server.Close)

			m := activeSearch(t, &discoveryFixture{})
			m.client = client.NewClient(config.ClientNodeConfig{Address: server.URL})
			m.Provider = ""
			_, cmd := m.Update(m.fetchProviderConfigs()())
			require.Nil(t, cmd)
			require.Equal(t, statePickerOverlay, m.State)
			require.Equal(t, []string{tc.engine}, m.pickerKeys)
			require.Contains(t, m.ViewContent(), map[string]string{"gguf": "GGUF files", "safetensors": "Safetensors checkpoint", "mlx": "MLX checkpoint"}[tc.format])
			commands := searchKey(m, tea.KeyEnter)().(tea.BatchMsg)
			loadCatalogWindow(t, m, commands[0])
			require.Contains(t, m.ViewContent(), "Hugging Face")
			if browse != "" {
				require.Contains(t, m.ViewContent(), browse)
			}
			require.Empty(t, m.results)
			require.Equal(t, "next+/=", m.nextPage.cursor)
			loadCatalogWindow(t, m, searchKey(m, tea.KeyPgDown))
			require.Len(t, m.results, 1)
			require.Contains(t, m.ViewContent(), "Showing 1-1 of 1 on this page")
			_, detail := m.Update(selectSearchVariants(t, m))
			if tc.file != "" {
				require.Equal(t, stateVariantSelect, m.State)
				require.Len(t, m.variants, 2)
				require.Contains(t, m.ViewContent(), tc.file)
				require.Contains(t, m.ViewContent(), tc.architecture)
				searchKey(m, tea.KeyDown)
				detail = searchKey(m, tea.KeyEnter)
				require.Equal(t, tc.file, m.selectedVariant.Filename)
			}
			require.Equal(t, StateDetail, m.State)
			m.Update(detail())
			require.Contains(t, m.ViewContent(), tc.engine)
			require.Contains(t, m.ViewContent(), tc.runtime+" "+tc.version)
			require.Contains(t, m.ViewContent(), proof.Revision)
			if tc.file == "" {
				require.Contains(t, m.ViewContent(), "Whole checkpoint")
			}
			if tc.engine == "vllm" {
				for _, file := range []string{"config.json", "generation_config.json"} {
					require.Contains(t, m.ViewContent(), card.Discovery.URL+"/blob/"+proof.Revision+"/"+file)
				}
				require.Contains(t, m.ViewContent(), "Uses the configured vLLM settings.")
			}
			_, nodes := m.Update(searchKey(m, 'p')())
			m.Update(nodes())
			require.Equal(t, stateNodeSelect, m.State)
			require.Len(t, m.availableNodes, 1)
			require.Contains(t, m.ViewContent(), "Requires "+proof.Runtime+" "+proof.Version)
			if proof.RequiredFeature != "" {
				require.Contains(t, m.ViewContent(), "This download enables vision for this checkpoint.")
			}
			require.Nil(t, searchKey(m, tea.KeyEnter))
			require.Contains(t, m.ViewContent(), "No nodes selected")
			_ = searchKey(m, ' ')
			require.NotContains(t, m.ViewContent(), "No nodes selected")
			m.Update(searchKey(m, tea.KeyEnter)())
			require.Len(t, writes, 1)
			require.Equal(t, client.DeployRequest{Model: model, Registry: "huggingface", Provider: tc.engine, DiscoveryRevision: proof.Revision, Format: tc.format, File: tc.file, Nodes: []string{"worker"}}, <-writes)
		})
	}
}
