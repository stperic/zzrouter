package search

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stperic/zzrouter/internal/cli/clientcli/shared"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/ui"
	"github.com/stretchr/testify/require"
)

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
				require.Equal(t, offset, m.pages[len(m.pages)-1].offset)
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
					require.NotNil(t, nav)
					if embedded {
						require.IsType(t, tui.TuiBackMsg{}, nav())
					} else {
						require.IsType(t, tea.QuitMsg{}, nav())
					}
					m.Update(<-late)
					require.False(t, m.active)
					require.Empty(t, m.results)
				}
			})
		}
	}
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
