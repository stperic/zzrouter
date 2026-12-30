package search

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stperic/zzrouter/internal/cli/clientcli/shared"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui"
	pkgClient "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/ui"
	"github.com/stretchr/testify/require"
)

func loadCatalogWindow(t *testing.T, m *SearchTUIModel, cmd tea.Cmd) {
	t.Helper()
	require.NotNil(t, cmd)
	for cmd != nil {
		msg := cmd()
		require.IsType(t, searchCompleteMsg{}, msg)
		_, cmd = m.Update(msg)
	}
}

func TestCatalogSortRetainsPreviousPageUntilCoordinatorReplies(t *testing.T) {
	requests := make(chan metadata.SearchQuery, 6)
	releaseRankedPage := make(chan struct{})
	reply := make(chan tea.Msg, 1)
	record := func(id string) metadata.DiscoveryResult {
		return metadata.DiscoveryResult{Discovery: metadata.Discovery{Provider: "huggingface", APIID: id, DisplayName: id,
			Compatibility: &metadata.DiscoveryCompatibility{Engine: "vllm", Runtime: "vllm", Version: "0.29.0", Revision: strings.Repeat("d", 40), Format: "safetensors"}}}
	}
	m := activeSearch(t, &discoveryFixture{search: func(ctx context.Context, query metadata.SearchQuery) (*metadata.SearchPage, error) {
		requests <- query
		page := &metadata.SearchPage{}
		switch query.Cursor {
		case "":
			if query.Sort == "likes" {
				page.Results = []metadata.DiscoveryResult{record("owner/liked")}
				break
			}
			select {
			case <-releaseRankedPage:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			for i := range query.Limit {
				page.Results = append(page.Results, record(fmt.Sprintf("owner/trending-%02d", i+1)))
			}
			page.Pagination = metadata.SearchPagination{HasNext: true, Cursor: &metadata.SearchCursor{Next: "popular-next-page"}}
		case "popular-next-page":
			page.Results = []metadata.DiscoveryResult{record("owner/next-page")}
		}
		return page, nil
	}})
	m.Provider, m.sortBy = "vllm", "likes"
	m.providerConfigs = map[string]searchProviderConfig{"vllm": {Enabled: true, Registry: "huggingface", SortOptions: []string{"likes", "popular"}}}
	m.TermWidth, m.TermHeight = 125, 23
	loadCatalogWindow(t, m, m.showCatalog())
	require.Equal(t, "likes", (<-requests).Sort)
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	searchKey(m, tea.KeyDown)
	load := searchKey(m, tea.KeyEnter)
	require.NotNil(t, load)
	go func() { reply <- load() }()
	first := <-requests
	require.Equal(t, "popular", first.Sort)
	require.Empty(t, first.Cursor)
	require.Equal(t, m.listPageSize(), first.Limit)
	require.Equal(t, "likes", m.sortBy)
	require.Len(t, m.results, 1)
	require.Contains(t, m.ViewContent(), "owner/liked")
	require.Contains(t, m.ViewContent(), "Loading popular order")
	require.NotContains(t, m.ViewContent(), "owner/trending-01")
	close(releaseRankedPage)
	m.Update(<-reply)
	require.Equal(t, "popular", m.sortBy)
	require.Len(t, m.results, m.listPageSize())
	require.Equal(t, "owner/trending-01", m.results[0].APIName())
	require.Empty(t, requests, "a coordinator page is one request")
	loadCatalogWindow(t, m, searchKey(m, tea.KeyPgDown))
	next := <-requests
	require.Equal(t, "popular", next.Sort)
	require.Equal(t, "popular-next-page", next.Cursor)
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	require.Nil(t, searchKey(m, tea.KeyEnter), "reselecting the active sort keeps the current page")
	require.Equal(t, "owner/next-page", m.results[0].APIName())
}

func TestEngineCatalogFillsTallViewportAndKeepsCursorBoundaries(t *testing.T) {
	const total = 80
	var requests []metadata.SearchQuery
	m := activeSearch(t, &discoveryFixture{search: func(_ context.Context, query metadata.SearchQuery) (*metadata.SearchPage, error) {
		requests = append(requests, query)
		require.Equal(t, "likes", query.Sort)
		start := 0
		if query.Cursor != "" {
			var err error
			start, err = strconv.Atoi(query.Cursor)
			require.NoError(t, err)
		}
		page := &metadata.SearchPage{}
		end := min(start+query.Limit, total)
		for i := start; i < end; i++ {
			id := fmt.Sprintf("owner/model-%02d", i)
			page.Results = append(page.Results, metadata.DiscoveryResult{Discovery: metadata.Discovery{
				Provider: "huggingface", APIID: id, DisplayName: id, Likes: total - i, TrendingScore: float64(i),
				Compatibility: &metadata.DiscoveryCompatibility{Engine: "llamacpp", Runtime: "llamacpp", Version: "b10549", Revision: strings.Repeat("c", 40), Format: "gguf", Files: []string{"model.gguf"}},
			}})
		}
		if end < total {
			page.Pagination = metadata.SearchPagination{HasNext: true, Cursor: &metadata.SearchCursor{Next: strconv.Itoa(end)}}
		}
		return page, nil
	}})
	m.Provider, m.sortBy, m.embedded = "llamacpp", "likes", true
	m.providerConfigs = map[string]searchProviderConfig{"llamacpp": {Enabled: true, Registry: "huggingface", SortOptions: []string{"likes", "popular"}}}
	m.TermWidth, m.TermHeight = 120, 72
	loadCatalogWindow(t, m, m.showCatalog())
	firstRows := m.listPageSize()
	require.Greater(t, firstRows, 50)
	require.Len(t, m.results, firstRows)
	require.Len(t, requests, 1)
	require.Equal(t, firstRows, requests[0].Limit)
	require.Equal(t, strconv.Itoa(firstRows), m.nextPage.cursor)
	require.Contains(t, ansi.Strip(m.ViewContent()), fmt.Sprintf("Showing 1-%d of %d on this page", firstRows, firstRows))
	loadCatalogWindow(t, m, searchKey(m, tea.KeyPgDown))
	require.Len(t, m.results, total-firstRows)
	require.Equal(t, fmt.Sprintf("owner/model-%02d", firstRows), m.results[0].APIName())
	tallHeight := m.TermHeight
	m.TermHeight = 30
	_, resized := m.Update(tea.WindowSizeMsg{Width: 120, Height: m.TermHeight + shared.TuiTitleBarLines + shared.TuiBreadcrumbLines})
	require.Nil(t, resized)
	loadCatalogWindow(t, m, searchKey(m, tea.KeyPgUp))
	require.Len(t, m.results, firstRows)
	require.Equal(t, "owner/model-00", m.results[0].APIName())
	require.Equal(t, firstRows-m.listPageSize(), m.listOffset)
	loadCatalogWindow(t, m, searchKey(m, tea.KeyPgDown))
	require.Equal(t, fmt.Sprintf("owner/model-%02d", firstRows), m.results[0].APIName())
	loadCatalogWindow(t, m, searchKey(m, tea.KeyPgUp))

	m.TermHeight = tallHeight + 4 // The embedded parent supplies the new content height before forwarding the message.
	_, resized = m.Update(tea.WindowSizeMsg{Width: 120, Height: m.TermHeight + shared.TuiTitleBarLines + shared.TuiBreadcrumbLines})
	require.NotNil(t, resized)
	loadCatalogWindow(t, m, resized)
	require.Len(t, m.results, firstRows+4)
	require.Equal(t, strconv.Itoa(firstRows+4), m.nextPage.cursor)

	open := searchKey(m, tea.KeyEnter)
	require.NotNil(t, open)
	selection := m.selectionID
	require.NotEmpty(t, selection)
	m.TermHeight++
	_, resized = m.Update(tea.WindowSizeMsg{Width: 120, Height: m.TermHeight + shared.TuiTitleBarLines + shared.TuiBreadcrumbLines})
	require.Nil(t, resized)
	require.Equal(t, selection, m.selectionID, "expanding the list must not cancel a model the user is opening")
}

func TestCatalogResizeKeepsSelectionAndStopsAtUnavailableProvider(t *testing.T) {
	m := activeSearch(t, &discoveryFixture{search: func(_ context.Context, query metadata.SearchQuery) (*metadata.SearchPage, error) {
		page := &metadata.SearchPage{Pagination: metadata.SearchPagination{HasNext: true, Cursor: &metadata.SearchCursor{Next: "more"}}}
		for _, id := range []string{"org/Z", "org/Y", "org/A"} {
			page.Results = append(page.Results, metadata.DiscoveryResult{Discovery: metadata.Discovery{Provider: "huggingface", APIID: id, DisplayName: id,
				Compatibility: &metadata.DiscoveryCompatibility{Engine: "vllm", Runtime: "vllm", Version: "0.29.0", Revision: strings.Repeat("d", 40), Format: "safetensors"}}})
		}
		return page, nil
	}})
	m.Provider, m.sortBy = "vllm", "name"
	m.providerConfigs = map[string]searchProviderConfig{
		"vllm":  {Enabled: true, Registry: "huggingface", ClientSorts: map[string]bool{"name": true}},
		"azure": {IsCloud: true, DiscoveryAvailable: new(false)},
	}
	m.results = []searchResult{{Name: "org/Y"}, {Name: "org/Z"}}
	m.pages, m.loadedViewportRows, m.nextPage = []catalogWindow{{rows: 2}}, 2, discoveryPage{cursor: "more"}
	_, resize := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	loadCatalogWindow(t, m, resize)
	require.Len(t, m.results, 3)
	require.Equal(t, "org/Y", m.results[m.cursor].APIName())
	m.Provider = "azure"
	require.Nil(t, m.showCatalog())
	_, resize = m.Update(tea.WindowSizeMsg{Width: 100, Height: 55})
	require.Nil(t, resize)
	require.Empty(t, m.nextPage)
}

func TestEngineCatalogCanRetryFailedContinuationMoreThanOnce(t *testing.T) {
	const rateLimitDetail = "Hugging Face is rate limiting model discovery. Try again in 1m30s."
	var attempts int
	m := activeSearch(t, &discoveryFixture{search: func(_ context.Context, query metadata.SearchQuery) (*metadata.SearchPage, error) {
		id := "owner/first"
		if query.Cursor != "" {
			require.Equal(t, "continue", query.Cursor)
			attempts++
			if attempts < 3 {
				return nil, &pkgClient.APIError{StatusCode: http.StatusTooManyRequests, Message: rateLimitDetail}
			}
			id = "owner/second"
		}
		page := &metadata.SearchPage{Results: []metadata.DiscoveryResult{{Discovery: metadata.Discovery{Provider: "huggingface", APIID: id, DisplayName: id,
			Compatibility: &metadata.DiscoveryCompatibility{Engine: "vllm", Runtime: "vllm", Version: "0.29.0", Revision: strings.Repeat("d", 40), Format: "safetensors"}}}}}
		if query.Cursor == "" {
			page.Pagination = metadata.SearchPagination{HasNext: true, Cursor: &metadata.SearchCursor{Next: "continue"}}
			page.Warning = &metadata.SearchWarning{Detail: rateLimitDetail}
		}
		return page, nil
	}})
	m.Provider = "vllm"
	m.providerConfigs = map[string]searchProviderConfig{"vllm": {Enabled: true, Registry: "huggingface"}}
	m.TermWidth = 80
	loadCatalogWindow(t, m, m.showCatalog())
	require.Len(t, m.results, 1)
	require.Contains(t, m.ViewContent(), "PgDn for more")
	require.Contains(t, m.ViewContent(), rateLimitDetail)
	require.Zero(t, attempts, "a partial page waits for explicit continuation")
	for range 2 {
		next := searchKey(m, tea.KeyPgDown)
		require.Contains(t, m.ViewContent(), "Loading page...")
		m.Update(next())
		require.Len(t, m.results, 1)
		require.Len(t, m.pages, 1)
		require.Contains(t, m.ViewContent(), "Page unavailable")
		require.Contains(t, m.ViewContent(), rateLimitDetail)
		require.Nil(t, searchKey(m, tea.KeyEnter))
	}
	loadCatalogWindow(t, m, searchKey(m, tea.KeyPgDown))
	require.Len(t, m.results, 1)
	require.Equal(t, "owner/second", m.results[0].APIName())
	require.Len(t, m.pages, 2)
}

func TestExhaustedEmptyPageAcceptsNavigation(t *testing.T) {
	m := activeSearch(t, &discoveryFixture{search: func(_ context.Context, q metadata.SearchQuery) (*metadata.SearchPage, error) {
		return &metadata.SearchPage{Pagination: metadata.SearchPagination{HasNext: q.Offset == 0, Limit: 250}}, nil
	}})
	m.Provider = "ollama"
	m.providerConfigs = map[string]searchProviderConfig{"ollama": {Enabled: true}}
	m.Update(m.showCatalog()())
	m.Update(searchKey(m, tea.KeyPgDown)())
	require.Contains(t, m.ViewContent(), "No models found")
	require.Nil(t, searchKey(m, tea.KeyPgDown))
	require.Nil(t, searchKey(m, tea.KeyEnter))
	require.Equal(t, StateList, m.State)
	require.NotNil(t, searchKey(m, tea.KeyPgUp))
}

func TestInitialProviderFailureCanRetryExplicitSelection(t *testing.T) {
	attempts := 0
	m := activeSearch(t, &discoveryFixture{
		providers: func(context.Context) ([]metadata.SearchProvider, error) {
			attempts++
			if attempts == 1 {
				return nil, errors.New("coordinator unavailable")
			}
			return []metadata.SearchProvider{{Name: "ollama", Enabled: true}}, nil
		},
		search: func(_ context.Context, q metadata.SearchQuery) (*metadata.SearchPage, error) {
			require.Equal(t, "ollama", q.Provider)
			return &metadata.SearchPage{}, nil
		},
	})
	m.Provider, m.State = "ollama", StateLoading
	m.Update(m.fetchProviderConfigs()())
	require.Contains(t, m.ViewContent(), "Enter reload discovery providers")
	retry := searchKey(m, tea.KeyEnter)
	require.NotNil(t, retry)
	_, catalog := m.Update(retry())
	require.NotNil(t, catalog)
	m.Update(catalog())
	require.NoError(t, m.err)
	require.Equal(t, StateList, m.State)
}

func TestDismissingProviderPickerResumesTheInterruptedPage(t *testing.T) {
	for _, offset := range []int{0, 250} {
		for _, back := range []tea.Msg{tea.KeyPressMsg{Code: tea.KeyEscape}, tea.MouseClickMsg{Button: tea.MouseRight}} {
			t.Run(fmt.Sprintf("offset-%d/%T", offset, back), func(t *testing.T) {
				var requests []int
				m := activeSearch(t, &discoveryFixture{search: func(_ context.Context, q metadata.SearchQuery) (*metadata.SearchPage, error) {
					requests = append(requests, q.Offset)
					name := fmt.Sprintf("model-%d-%d", q.Offset, len(requests))
					return &metadata.SearchPage{
						Results:    []metadata.DiscoveryResult{{Discovery: metadata.Discovery{Provider: q.Provider, APIID: name, DisplayName: name}}},
						Pagination: metadata.SearchPagination{HasNext: q.Offset == 0, Offset: q.Offset, Limit: 250},
					}, nil
				}})
				m.Provider, m.providerKeys = "ollama", []string{"ollama"}
				m.providerConfigs = map[string]searchProviderConfig{"ollama": {Enabled: true}}
				pending := m.showCatalog()
				if offset != 0 {
					m.Update(pending())
					pending = searchKey(m, tea.KeyPgDown)
				}
				late := pending()
				m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
				_, resume := m.Update(back)
				require.Equal(t, StateLoading, m.State)
				require.NotNil(t, resume)
				m.Update(resume())
				m.Update(late)
				require.Equal(t, offset, requests[len(requests)-1])
				require.Len(t, m.results, 1)
				require.Equal(t, fmt.Sprintf("model-%d-%d", offset, len(requests)), m.results[0].Name)
				require.Equal(t, offset, m.pages[len(m.pages)-1].start.offset)
			})
		}
	}
}

func TestResizeKeepsTheResultAndVersionOpenedByEnterVisible(t *testing.T) {
	for _, state := range []viewState{StateList, stateVariantSelect} {
		t.Run(fmt.Sprint(state), func(t *testing.T) {
			m := activeSearch(t, &discoveryFixture{})
			m.styles, m.State = ui.NewStyles(ui.CatppuccinMocha()), state
			m.Provider = "ollama"
			m.providerConfigs = map[string]searchProviderConfig{"ollama": {Enabled: true}}
			m.selectedItem = &searchResult{Provider: "ollama", Name: "family"}
			for i := range 40 {
				name := fmt.Sprintf("model-%02d", i)
				m.results = append(m.results, searchResult{Provider: "ollama", Name: name})
				m.variants = append(m.variants, ModelVariant{Filename: name})
			}
			m.Update(tea.WindowSizeMsg{Width: 90, Height: 44})
			for range 22 {
				searchKey(m, tea.KeyDown)
			}
			m.Update(tea.WindowSizeMsg{Width: 90, Height: 16})
			require.Contains(t, ansi.Strip(m.ViewContent()), "model-22")
			if state == StateList {
				m.Update(searchCompleteMsg{stamp: requestStamp{activation: m.activation, generation: m.searchGeneration},
					results: []searchResult{{Provider: "ollama", Name: "only-model"}}})
				require.Contains(t, ansi.Strip(m.ViewContent()), "only-model")
				require.NotNil(t, searchKey(m, tea.KeyEnter))
				require.Equal(t, "only-model", m.selectedItem.Name)
			} else {
				require.NotNil(t, searchKey(m, tea.KeyEnter))
				require.Equal(t, "model-22", m.selectedVariant.Filename)
			}
		})
	}
}

func TestNodeMouseHitMatchesRenderedTargetAfterResize(t *testing.T) {
	for _, embedded := range []bool{true, false} {
		for _, width := range []int{42, 110} {
			t.Run(fmt.Sprintf("embedded-%t-width-%d", embedded, width), func(t *testing.T) {
				m := activeSearch(t, &discoveryFixture{})
				m.styles = ui.NewStyles(ui.CatppuccinMocha())
				m.embedded = embedded
				m.Provider = "mlx"
				m.State = stateNodeSelect
				m.selectedItem = &searchResult{Name: "organization/long-directory-checkpoint", Provider: "huggingface", Compatibility: &metadata.DiscoveryCompatibility{Engine: "mlx", Runtime: "mlx-vlm", Version: "0.7.6"}}
				m.selectedNodes = map[string]bool{}
				for i := range 8 {
					m.availableNodes = append(m.availableNodes, hostWithProviders{name: fmt.Sprintf("worker-%d", i), capacity: "fit"})
				}
				m.TermHeight = 32
				m.Update(tea.WindowSizeMsg{Width: width, Height: 36})
				view := m.View()
				if embedded {
					view = shared.RenderChildView(m.styles, width, m.Breadcrumb(), m.ViewContent())
				}
				lines := strings.Split(ansi.Strip(view.Content), "\n")
				targetY := -1
				for y, line := range lines {
					if strings.Contains(line, "worker-1") {
						targetY = y
						break
					}
				}
				require.Positive(t, targetY)
				click := tea.MouseClickMsg{X: 3, Y: targetY, Button: tea.MouseLeft}
				m.Update(click)
				m.Update(click)
				require.Equal(t, map[string]bool{"worker-1": true}, m.selectedNodes)
				m.Update(tea.MouseClickMsg{X: 3, Y: targetY - 3, Button: tea.MouseLeft})
				require.Equal(t, 1, m.hostCursor, "clicking the header cannot select a worker")
			})
		}
	}
}

func TestNativeCatalogPagingAndCanonicalIDSearch(t *testing.T) {
	for _, provider := range []string{"openrouter", "ollama"} {
		t.Run(provider, func(t *testing.T) {
			var requests []metadata.SearchQuery
			fixture := &discoveryFixture{search: func(_ context.Context, q metadata.SearchQuery) (*metadata.SearchPage, error) {
				requests = append(requests, q)
				page := metadata.SearchPage{Pagination: metadata.SearchPagination{Limit: 250, Offset: q.Offset}}
				if q.Query == "" && q.Offset == 0 {
					page.Pagination.HasNext = true
					return &page, nil
				}
				page.Results = []metadata.DiscoveryResult{
					{Discovery: metadata.Discovery{Provider: "other", APIID: "owner/model-wrong-source", IsCloud: true}},
					{Discovery: metadata.Discovery{Provider: provider, APIID: "owner/model", DisplayName: "Friendly name", IsCloud: provider != "ollama"}},
				}
				if provider != "ollama" {
					page.Results = append(page.Results, metadata.DiscoveryResult{Discovery: metadata.Discovery{Provider: provider, APIID: "owner/model-not-cloud"}})
				}
				return &page, nil
			}}
			m := activeSearch(t, fixture)
			m.Provider = provider
			m.providerConfigs = map[string]searchProviderConfig{provider: {IsCloud: provider != "ollama", ClientFilter: true, Enabled: true}}
			m.Update(m.fetchResults()())
			require.Contains(t, m.ViewContent(), "PgDn")
			m.Update(searchKey(m, tea.KeyPgDown)())
			require.Equal(t, 250, requests[1].Offset)
			require.Len(t, m.results, 1)
			m.Update(searchKey(m, tea.KeyPgUp)())
			require.Zero(t, requests[2].Offset)
			m.inlineFilter = "owner/model"
			_, search := m.Update(debounceSearchMsg{activation: m.activation, sequence: m.debounceSeqNo, query: m.inlineFilter})
			require.NotNil(t, search)
			m.Update(search())
			require.Equal(t, "owner/model", requests[3].Query)
			require.Len(t, m.results, 1)
			require.Equal(t, "Friendly name", m.results[0].Name)
		})
	}
}

func TestPendingCatalogNavigationIgnoresLatePage(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		for _, key := range []tea.KeyPressMsg{{Code: tea.KeyEscape}, {Code: 'c', Mod: tea.ModCtrl}, {Code: 'p', Mod: tea.ModCtrl}} {
			t.Run(fmt.Sprintf("embedded=%t/%s", embedded, key.String()), func(t *testing.T) {
				entered := make(chan context.Context, 1)
				late := make(chan tea.Msg, 1)
				f := &discoveryFixture{search: func(ctx context.Context, q metadata.SearchQuery) (*metadata.SearchPage, error) {
					if q.Provider == "ollama" {
						entered <- ctx
						<-ctx.Done()
					}
					return &metadata.SearchPage{Results: []metadata.DiscoveryResult{{Discovery: metadata.Discovery{Provider: q.Provider, APIID: q.Provider, DisplayName: q.Provider, IsCloud: q.Provider == "openrouter"}}}}, nil
				}}
				m := activeSearch(t, f)
				m.Provider, m.embedded = "ollama", embedded
				m.providerKeys = []string{"ollama", "openrouter"}
				m.providerConfigs = map[string]searchProviderConfig{"ollama": {Enabled: true}, "openrouter": {Enabled: true, IsCloud: true}}
				m.nextPage = discoveryPage{offset: 250}
				load := searchKey(m, tea.KeyPgDown)
				require.NotNil(t, load)
				require.Equal(t, StateLoading, m.State)
				go func() { late <- load() }()
				old := <-entered
				_, nav := m.Update(key)
				require.ErrorIs(t, old.Err(), context.Canceled)
				if key.String() == "ctrl+p" {
					require.Equal(t, statePickerOverlay, m.State)
					searchKey(m, tea.KeyDown)
					fetch := searchKey(m, tea.KeyEnter)().(tea.BatchMsg)[0]
					m.Update(fetch())
					m.Update(<-late)
					require.Equal(t, StateList, m.State)
					require.Len(t, m.results, 1)
					require.Equal(t, "openrouter", m.results[0].Provider)
				} else {
					if key.Code == tea.KeyEscape {
						require.Nil(t, nav)
						m.Update(<-late)
						require.Equal(t, statePickerOverlay, m.State)
						require.Equal(t, "ollama", m.pickerKeys[m.pickerCursor])
						require.Empty(t, m.Provider)
						require.True(t, m.active)
						nav = searchKey(m, tea.KeyEscape)
					} else {
						m.Update(<-late)
					}
					require.NotNil(t, nav)
					if embedded {
						require.IsType(t, tui.TuiBackMsg{}, nav())
					} else {
						require.IsType(t, tea.QuitMsg{}, nav())
					}
					require.False(t, m.active)
					require.Empty(t, m.results)
				}
			})
		}
	}
}

func TestLateProviderRefreshUpdatesTheChooserAfterLeavingCatalog(t *testing.T) {
	m := activeSearch(t, &discoveryFixture{})
	m.Provider, m.providerKeys = "vllm", []string{"llamacpp", "vllm"}
	m.providerConfigs = map[string]searchProviderConfig{"vllm": {Enabled: true}, "llamacpp": {Enabled: true}}
	require.Nil(t, searchKey(m, tea.KeyEscape))
	require.Equal(t, "vllm", m.pickerKeys[m.pickerCursor])
	_, cmd := m.Update(providerConfigsLoadedMsg{
		stamp: requestStamp{activation: m.activation, generation: m.providerGeneration},
		keys:  []string{"llamacpp"}, configs: map[string]searchProviderConfig{"llamacpp": {Enabled: true}},
	})
	require.Nil(t, cmd)
	require.Equal(t, []string{"llamacpp"}, m.pickerKeys)
	require.Equal(t, "llamacpp", m.pickerKeys[m.pickerCursor])
	require.IsType(t, tea.QuitMsg{}, searchKey(m, tea.KeyEscape)())
}

func TestLatestProviderRefreshOwnsConnectionReadiness(t *testing.T) {
	for _, staleFails := range []bool{false, true} {
		t.Run(fmt.Sprintf("old-error=%t", staleFails), func(t *testing.T) {
			entered := make(chan context.Context, 1)
			late := make(chan tea.Msg, 1)
			var count atomic.Int32
			no := false
			f := &discoveryFixture{providers: func(ctx context.Context) ([]metadata.SearchProvider, error) {
				ready := count.Add(1) == 2
				if !ready {
					entered <- ctx
					<-ctx.Done()
					if staleFails {
						return nil, errors.New("stale connection failure")
					}
				}
				return []metadata.SearchProvider{{Name: "bedrock", IsCloud: true, ConnectionReady: &ready, DiscoveryAvailable: &no}}, nil
			}}
			m := activeSearch(t, f)
			m.Provider = "bedrock"
			m.providerConfigs = map[string]searchProviderConfig{"bedrock": {IsCloud: true, DiscoveryAvailable: &no}}
			refresh := tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl}
			_, old := m.Update(refresh)
			go func() { late <- old() }()
			ctx := <-entered
			_, latest := m.Update(refresh)
			require.ErrorIs(t, ctx.Err(), context.Canceled)
			m.Update(latest())
			require.True(t, m.getProviderConfig("bedrock").manualCloudID())
			m.Update(<-late)
			require.True(t, m.getProviderConfig("bedrock").manualCloudID())
			require.NoError(t, m.err)
			require.Contains(t, m.ViewContent(), "register by ID")
		})
	}
}

func TestNativeSortRestartsTheGlobalCatalog(t *testing.T) {
	for _, provider := range []string{"ollama", "openrouter"} {
		for _, sort := range []string{"name", "newest"} {
			t.Run(provider+"/"+sort, func(t *testing.T) {
				var queries []metadata.SearchQuery
				m := activeSearch(t, &discoveryFixture{search: func(_ context.Context, q metadata.SearchQuery) (*metadata.SearchPage, error) {
					queries = append(queries, q)
					return &metadata.SearchPage{Pagination: metadata.SearchPagination{HasNext: q.Offset == 0, Limit: 250, Offset: q.Offset}}, nil
				}})
				m.Provider = provider
				m.providerConfigs = map[string]searchProviderConfig{provider: {Enabled: true, IsCloud: provider != "ollama", ClientSorts: map[string]bool{"name": true, "newest": true}, SortOptions: []string{"name", "newest"}}}
				m.Update(m.fetchResults()())
				m.Update(searchKey(m, tea.KeyPgDown)())
				require.Equal(t, 250, queries[1].Offset)
				m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
				if sort == "newest" {
					searchKey(m, tea.KeyDown)
				}
				batch := searchKey(m, tea.KeyEnter)().(tea.BatchMsg)
				m.Update(batch[0]())
				require.Len(t, queries, 3)
				q := queries[2]
				require.Zero(t, q.Offset)
				require.Empty(t, q.Cursor)
				require.Len(t, m.pages, 1)
				if sort == "name" {
					require.Equal(t, "name", q.Sort)
					require.Equal(t, "asc", q.Order)
				} else {
					want := "newest"
					if provider != "ollama" {
						want = "date"
					}
					require.Equal(t, want, q.Sort)
					require.Equal(t, "desc", q.Order)
				}
			})
		}
	}
}
