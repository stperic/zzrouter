package search

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	client "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdvancedHuggingFaceImportReviewsWeightsThenDownloadsToSelectedNodes(t *testing.T) {
	for _, tc := range []struct {
		engine, runtime, format string
		catalogAvailable        bool
	}{
		{"vllm", "vllm", "safetensors", true},
		{"mlx", "mlx", "mlx", true},
		{"mlx", "mlx-vlm", "mlx", false},
		{"llamacpp", "llamacpp", "gguf", true},
		{"strata", "strata", "gguf", false},
	} {
		t.Run(tc.runtime, func(t *testing.T) {
			t.Setenv("ZZROUTER_TEST_HOME", t.TempDir())
			const model, architecture = "Publisher/Unlisted-Model", "future_model"
			reference := "https://huggingface.co/" + strings.ToLower(model)
			revision := strings.Repeat("a", 40)
			selection := &metadata.DiscoveryCompatibility{Engine: tc.engine, Runtime: tc.runtime, Format: tc.format, Revision: revision, Architecture: architecture}
			preview := metadata.HuggingFaceVariantsResponse{ModelID: model, ManualSelection: selection, TotalSizeBytes: 3_000_000_000}
			if tc.runtime == "mlx-vlm" {
				selection.RequiredFeature = "vision"
				preview.Features = []metadata.FeatureFile{{Feature: "tools", File: "tools.json"}}
			}
			file := ""
			fileLink := tc.engine == "llamacpp"
			if tc.format == "gguf" {
				file = "quant/Model-Q8.gguf"
				selection.Files = []string{"model-q4.gguf", file}
				selection.Architecture = ""
				preview.Variants = []metadata.GGUFVariant{{File: selection.Files[0], Architecture: architecture, Recommended: true}, {File: file, Architecture: architecture, SizeHuman: "450 MB"}, {File: "not-offered.gguf"}}
				if fileLink {
					reference += "/blob/main/" + file
					selection.Files = []string{file}
					preview.Variants = preview.Variants[1:2]
				}
			}

			writes := make(chan client.DeployRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				var data any
				switch r.URL.Path {
				case apipath.Search:
					if q.Get("type") == "providers" {
						data = map[string]any{"results": []metadata.SearchProvider{{Name: tc.engine, Registry: "huggingface", ManualHuggingFace: true, WeightFormat: tc.format, DiscoveryAvailable: &tc.catalogAvailable}}}
					} else {
						assert.True(t, tc.catalogAvailable)
						assert.Equal(t, tc.engine, q.Get("provider"))
						assert.False(t, q.Has("manual"))
						data = metadata.SearchPage{}
					}
				case apipath.RegistriesHuggingFaceVariants:
					assert.Equal(t, http.MethodGet, r.Method)
					assert.Equal(t, reference, q.Get("id"))
					assert.Equal(t, tc.engine, q.Get("engine"))
					assert.Equal(t, "true", q.Get("manual"))
					data = preview
				case apipath.Nodes:
					var nodes []client.NodeWithProviders
					for _, name := range []string{"chosen-worker", "missing-runtime", "ineligible"} {
						nodes = append(nodes, client.NodeWithProviders{Name: name, HealthStatus: "healthy", Providers: []client.ProviderWithFormats{{Key: tc.engine, State: "live"}}})
					}
					data = nodes
				case apipath.NodesCompatible:
					assert.Equal(t, model, q.Get("model"))
					assert.Equal(t, tc.format, q.Get("format"))
					assert.Equal(t, tc.engine, q.Get("provider"))
					assert.Equal(t, architecture, q.Get("architecture"))
					assert.Equal(t, tc.format != "gguf", q.Has("pinned_files"))
					_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"assessments": []client.NodeAssessment{
						{Node: "chosen-worker", Provider: tc.engine, Status: "fit"},
						{Node: "missing-runtime", Provider: tc.engine, Status: "fit"},
						{Node: "ineligible", Provider: tc.engine, Status: "unknown", UnknownCause: "provider_not_eligible"},
					}}})
					return
				case apipath.Provider(tc.engine) + "/status", apipath.Provider(tc.engine) + "/environment":
					installed := q.Get("node") == "chosen-worker"
					if tc.runtime != tc.engine {
						assert.Equal(t, apipath.Provider("mlx")+"/environment", r.URL.Path)
						assert.Equal(t, tc.runtime, q.Get("runtime"))
					} else {
						assert.Equal(t, apipath.Provider(tc.engine)+"/status", r.URL.Path)
					}
					data = map[string]any{"provider": tc.engine, "runtime": tc.runtime, "node": q.Get("node"), "installed": installed, "version": "local-build", "installed_manifest": map[string]string{"version": "local-build"}}
				case apipath.Deployments:
					assert.Equal(t, http.MethodPost, r.Method)
					var req client.DeployRequest
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
					writes <- req
					data = client.Deployment{ID: "manual-download", Status: "completed"}
				default:
					t.Errorf("unexpected request %s", r.URL)
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			}))
			t.Cleanup(server.Close)

			m := activeSearch(t, &discoveryFixture{})
			m.client, m.Provider = client.NewClient(config.ClientNodeConfig{Address: server.URL}), ""
			m.Update(m.fetchProviderConfigs()())
			require.Equal(t, statePickerOverlay, m.State)
			cmd := searchKey(m, tea.KeyEnter)
			if tc.catalogAvailable {
				m.Update(cmd().(tea.BatchMsg)[0]())
				require.Empty(t, m.results)
			}
			require.Equal(t, StateList, m.State)
			require.Contains(t, ansi.Strip(m.ViewContent()), "Advanced import")
			m.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
			require.Equal(t, stateDirectPull, m.State)
			require.Contains(t, ansi.Strip(m.ViewContent()), "Advanced import for "+tc.engine)
			if tc.format == "gguf" {
				require.Contains(t, ansi.Strip(m.ViewContent()), "GGUF file link")
			}
			m.Update(tea.PasteMsg{Content: reference})
			m.Update(selectSearchVariants(t, m))
			if file != "" && !fileLink {
				require.Equal(t, stateVariantSelect, m.State)
				require.Len(t, m.variants, 2)
				_ = searchKey(m, tea.KeyDown)
				_ = searchKey(m, tea.KeyEnter)
			}
			require.Equal(t, StateDetail, m.State)
			detail := ansi.Strip(m.ViewContent())
			if file != "" {
				require.Equal(t, file, m.selectedVariant.Filename)
				require.Contains(t, detail, file)
				require.Contains(t, detail, "450 MB")
				require.NotContains(t, detail, "Repository size")
			} else {
				require.Contains(t, detail, "Repository size: 3.0 GB")
			}
			for _, value := range []string{model, tc.runtime, tc.format, architecture, revision, "Runtime compatibility is unverified"} {
				require.Contains(t, detail, value)
			}
			if selection.RequiredFeature != "" {
				require.Contains(t, detail, "Feature enabled for this download: vision")
			}
			require.Empty(t, writes)
			m.Update(searchKey(m, 'p')())
			require.Equal(t, stateNodeSelect, m.State)
			require.Len(t, m.availableNodes, 1)
			require.Equal(t, "chosen-worker", m.availableNodes[0].name)
			require.Contains(t, ansi.Strip(m.ViewContent()), "Runtime compatibility is unverified")
			if selection.RequiredFeature != "" {
				require.Contains(t, ansi.Strip(m.ViewContent()), "This download enables vision for this checkpoint.")
			}
			require.Nil(t, searchKey(m, tea.KeyEnter))
			require.Empty(t, writes)
			_ = searchKey(m, ' ')
			m.Update(searchKey(m, tea.KeyEnter)())
			require.Len(t, writes, 1)
			require.Equal(t, client.DeployRequest{Manual: true, Registry: "huggingface", Model: model, Provider: tc.engine, DiscoveryRevision: revision, Format: tc.format, Nodes: []string{"chosen-worker"}, File: file}, <-writes)
			require.Equal(t, "manual-download", m.LastDeployment.ID)
			require.Contains(t, ansi.Strip(m.ViewContent()), "Deployment completed")
		})
	}
}

func TestAdvancedImportResumesTheTypedQueryOnItsFirstPage(t *testing.T) {
	for _, stage := range []string{"before debounce", "request in flight"} {
		t.Run(stage, func(t *testing.T) {
			t.Setenv("ZZROUTER_TEST_HOME", t.TempDir())
			const current = "org/z-current"
			started := make(chan struct{}, 1)
			cards := make(chan string, 1)
			queries := make(chan string, 4)
			var attempts atomic.Int32
			record := func(id string) metadata.DiscoveryResult {
				return metadata.DiscoveryResult{Discovery: metadata.Discovery{Provider: "huggingface", APIID: id, DisplayName: id,
					Compatibility: &metadata.DiscoveryCompatibility{Engine: "vllm", Runtime: "vllm", Version: "1", Format: "safetensors", Revision: strings.Repeat("a", 40)}}}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data any
				if r.URL.Path == apipath.Search {
					q := r.URL.Query()
					queries <- q.Get("name_pattern") + "/" + q.Get("cursor")
					page := metadata.SearchPage{Results: []metadata.DiscoveryResult{record("org/older")}}
					if q.Get("name_pattern") == "z" {
						if attempts.Add(1) == 1 && stage == "request in flight" {
							started <- struct{}{}
							<-r.Context().Done()
							return
						}
						page.Results = []metadata.DiscoveryResult{record(current)}
					} else if q.Get("cursor") == "" {
						page.Pagination = metadata.SearchPagination{HasNext: true, Cursor: &metadata.SearchCursor{Next: "old-next"}}
					}
					data = page
				} else {
					cards <- r.URL.Path
					data = record(current)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			}))
			t.Cleanup(server.Close)
			m := activeSearch(t, &discoveryFixture{})
			m.client, m.Provider = client.NewClient(config.ClientNodeConfig{Address: server.URL}), "vllm"
			m.providerConfigs = map[string]searchProviderConfig{"vllm": {Registry: "huggingface", Enabled: true, ManualHuggingFace: true}}
			loadCatalogWindow(t, m, m.showCatalog())
			require.Equal(t, "/", <-queries)
			loadCatalogWindow(t, m, searchKey(m, tea.KeyPgDown))
			require.Equal(t, "/old-next", <-queries)
			require.Equal(t, "org/older", m.results[0].APIName())

			debounce := searchKey(m, 'z')
			require.NotNil(t, debounce)
			require.Nil(t, searchKey(m, tea.KeyEnter), "the previous row cannot open under the new query")
			require.Nil(t, searchKey(m, tea.KeyPgUp), "the previous query owns its cursors")
			tick := debounceSearchMsg{query: "z", activation: m.activation, sequence: m.debounceSeqNo}
			late := make(chan tea.Msg, 1)
			if stage == "request in flight" {
				_, request := m.Update(tick)
				require.NotNil(t, request)
				go func() { late <- request() }()
				<-started
				require.Equal(t, "z/", <-queries)
			}
			m.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
			require.Equal(t, stateDirectPull, m.State)
			resume := searchKey(m, tea.KeyEscape)
			require.NotNil(t, resume)
			if stage == "request in flight" {
				m.Update(<-late)
			} else {
				_, retired := m.Update(tick)
				require.Nil(t, retired)
			}
			require.Nil(t, searchKey(m, tea.KeyEnter))
			m.Update(resume())
			require.Equal(t, "z/", <-queries)
			require.Len(t, m.results, 1)
			require.Equal(t, current, m.results[0].APIName())
			_, card := m.Update(selectSearchVariants(t, m))
			require.NotNil(t, card)
			m.Update(card())
			require.Equal(t, apipath.ModelCard("vllm", current), <-cards)
		})
	}
}

func TestAdvancedImportRequiresExplicitChoiceAndIgnoresCanceledPreview(t *testing.T) {
	const reference = "https://huggingface.co/org/model"
	var previews int
	var previewContext context.Context
	f := &discoveryFixture{
		card: func(context.Context, string, string) (*metadata.DiscoveryResult, error) {
			return nil, errors.New("outside the verified catalog")
		},
		variants: func(ctx context.Context, _, _ string) (*metadata.HuggingFaceVariantsResponse, error) {
			previewContext = ctx
			previews++
			return &metadata.HuggingFaceVariantsResponse{ModelID: "org/model", ManualSelection: &metadata.DiscoveryCompatibility{Engine: "vllm", Format: "safetensors", Revision: strings.Repeat("a", 40)}}, nil
		},
	}
	m := activeSearch(t, f)
	m.Provider = "vllm"
	m.providerConfigs = map[string]searchProviderConfig{"vllm": {Enabled: true, Registry: "huggingface", WeightFormat: "safetensors"}}
	m.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	require.Equal(t, StateList, m.State)
	require.NotContains(t, ansi.Strip(m.ViewContent()), "Advanced import")
	cfg := m.providerConfigs["vllm"]
	cfg.ManualHuggingFace = true
	m.providerConfigs["vllm"] = cfg
	m.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	m.Update(tea.PasteMsg{Content: "org/model"})
	m.Update(searchKey(m, tea.KeyEnter)())
	require.Contains(t, m.directPullError, "outside the verified catalog")
	require.Zero(t, previews)
	searchKey(m, tea.KeyEscape)

	m.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	m.Update(tea.PasteMsg{Content: reference + "\nother/repo"})
	require.NotEmpty(t, m.directPullError)
	require.Empty(t, m.directPullInput)
	m.Update(tea.PasteMsg{Content: reference})
	late := searchKey(m, tea.KeyEnter)()
	require.True(t, m.directPullLoading)
	require.Nil(t, searchKey(m, tea.KeyEnter))
	searchKey(m, tea.KeyEscape)
	require.ErrorIs(t, previewContext.Err(), context.Canceled)
	m.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	m.Update(late)
	require.Equal(t, stateDirectPull, m.State)
	require.Nil(t, m.selectedItem)
	require.Empty(t, m.directPullInput)
	f.variants = func(context.Context, string, string) (*metadata.HuggingFaceVariantsResponse, error) {
		return nil, errors.New("repository unavailable")
	}
	m.Update(tea.PasteMsg{Content: reference})
	m.Update(searchKey(m, tea.KeyEnter)())
	require.Equal(t, reference, m.directPullInput)
	require.Contains(t, m.directPullError, "repository unavailable")
	require.False(t, m.directPullLoading)
}

func TestAdvancedImportInterruptsAndResumesThePendingCatalogPage(t *testing.T) {
	started := make(chan context.Context, 1)
	f := &discoveryFixture{search: func(ctx context.Context, _ metadata.SearchQuery) (*metadata.SearchPage, error) {
		started <- ctx
		<-ctx.Done()
		return &metadata.SearchPage{}, nil
	}}
	m := activeSearch(t, f)
	m.Provider, m.State = "vllm", StateLoading
	m.providerKeys = []string{"vllm"}
	m.providerConfigs = map[string]searchProviderConfig{"vllm": {Registry: "huggingface", ManualHuggingFace: true}}
	page := discoveryPage{cursor: "selected-page"}
	m.pages = []catalogWindow{{}, {start: page}}
	request := m.fetchPage(page)
	late := make(chan tea.Msg, 1)
	go func() { late <- request() }()
	ctx := <-started
	require.Contains(t, ansi.Strip(m.ViewContent()), "^A Advanced import")
	m.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	require.Equal(t, stateDirectPull, m.State)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	m.Update(tea.PasteMsg{Content: "publisher/model"})
	m.Update(<-late)
	require.Equal(t, stateDirectPull, m.State)
	require.Equal(t, "publisher/model", m.directPullInput)

	f.search = func(_ context.Context, query metadata.SearchQuery) (*metadata.SearchPage, error) {
		require.Equal(t, page.cursor, query.Cursor)
		return &metadata.SearchPage{}, nil
	}
	resumed := searchKey(m, tea.KeyEscape)
	require.Equal(t, StateLoading, m.State)
	require.NotNil(t, resumed)
	m.Update(resumed())
	require.Equal(t, StateList, m.State)
}
