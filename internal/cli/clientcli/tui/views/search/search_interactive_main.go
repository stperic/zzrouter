package search

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/cursor"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui/views"
	pkgClient "github.com/stperic/zzrouter/internal/client/utils"
	pkgConfig "github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/ui"
)

// NewSearchTUIModel creates a new SearchTUIModel with all tag-preset loading logic.
// When embedded is true, ctrl+c and esc-at-root return tuiBackMsg instead of tea.Quit.
func NewSearchTUIModel(client *pkgClient.Client, styles ui.Styles, query, provider, tagsStr, tagLogic, sortBy string, embedded bool) *SearchTUIModel {
	// Load client config to get search tag presets (non-fatal if it fails)
	clientConfig, cfgErr := pkgConfig.LoadClientConfig("zzrouter")
	var tagPresets []TagPreset
	tagDefaultLogic := "AND"
	if cfgErr == nil && clientConfig != nil {
		searchPrefs := clientConfig.Preferences.Search
		if searchPrefs.DefaultLogic != "" {
			tagDefaultLogic = strings.ToUpper(searchPrefs.DefaultLogic)
			if tagDefaultLogic != "AND" && tagDefaultLogic != "OR" {
				tagDefaultLogic = "AND"
			}
		}
		for _, tf := range searchPrefs.ModelTags {
			logic := strings.ToUpper(tf.Logic)
			if logic != "AND" && logic != "OR" {
				logic = tagDefaultLogic
			}
			if len(tf.Tags) == 0 {
				continue
			}
			tagPresets = append(tagPresets, TagPreset{
				Tags:  tf.Tags,
				Logic: logic,
			})
		}
	}

	// A saved choice highlights the picker. Only an explicit CLI provider opens a catalog directly.
	provider = pkgClient.DiscoveryProviderKey(provider)
	var preferredProvider string
	if clientConfig != nil {
		preferredProvider = pkgClient.DiscoveryProviderKey(clientConfig.Preferences.Search.DefaultRegistry)
	}

	// Keep explicit filters until the coordinator confirms the initial provider.
	var initialTags []string
	initialLogic := tagDefaultLogic
	if logic := strings.ToUpper(tagLogic); logic == "AND" || logic == "OR" {
		initialLogic = logic
	}
	if tagsStr != "" {
		initialTags = strings.Split(tagsStr, ",")
		for i := range initialTags {
			initialTags[i] = strings.TrimSpace(initialTags[i])
		}
	}

	fc := cursor.New()
	fc.SetChar(" ")

	registryPrefs := make(map[string]pkgConfig.SearchRegistryPrefs)
	if clientConfig != nil {
		for key, prefs := range clientConfig.Preferences.Search.RegistryPrefs {
			prefs.Tags = slices.Clone(prefs.Tags)
			registryPrefs[key] = prefs
		}
	}
	return &SearchTUIModel{
		newConnectionEditor: func(name string) *views.ProvidersViewModel {
			return views.NewProviderConnectionEditor(client, styles, name)
		},
		initialFiltersPending: true,
		preferredProvider:     preferredProvider,
		registryPrefs:         registryPrefs,
		client:                client,
		styles:                styles,
		embedded:              embedded,
		query:                 query,
		Provider:              provider,
		sortBy:                sortBy,
		tagFilter:             initialTags,
		tagLogic:              initialLogic,
		tagPresets:            tagPresets,
		tagPresetIndex:        -1,
		tagDefaultLogic:       tagDefaultLogic,
		inlineFilter:          query,
		State:                 StateLoading,
		listOffset:            0,
		cursor:                0,
		TermWidth:             0,
		TermHeight:            0,
		filterCursor:          fc,
	}
}

func (m *SearchTUIModel) applyProviderFilters() {
	prefs := m.registryPrefs[m.Provider]
	if !m.initialFiltersPending || m.sortBy == "" {
		m.sortBy = prefs.Sort
	}
	if !m.initialFiltersPending || len(m.tagFilter) == 0 {
		m.tagFilter = slices.Clone(prefs.Tags)
	}
	if !m.initialFiltersPending {
		m.tagLogic = m.tagDefaultLogic
	}
	m.tagPresetIndex = -1
	m.initialFiltersPending = false
}
