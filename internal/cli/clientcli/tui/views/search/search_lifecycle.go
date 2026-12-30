package search

import (
	"context"
	"slices"

	pkgConfig "github.com/stperic/zzrouter/pkg/config"

	tea "charm.land/bubbletea/v2"
	pkgClient "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
)

type discoveryClient interface {
	SearchModels(context.Context, metadata.SearchQuery) (*metadata.SearchPage, error)
	GetSearchProviders(context.Context) ([]metadata.SearchProvider, error)
	GetModelCardAtRevision(context.Context, string, string, string) (*metadata.DiscoveryResult, error)
	GetHuggingFaceVariants(context.Context, string, string) (*metadata.HuggingFaceVariantsResponse, error)
	GetDiscoveryVariants(context.Context, string, string, string) (*metadata.HuggingFaceVariantsResponse, error)
	GetManualHuggingFaceVariants(context.Context, string, string, string) (*metadata.HuggingFaceVariantsResponse, error)
	GetOllamaTags(context.Context, string) (*metadata.OllamaTags, error)
	GetNodeInventory(context.Context) ([]pkgClient.NodeWithProviders, error)
	DiscoveryNodes(context.Context, []pkgClient.NodeWithProviders, *pkgClient.CompatibleNodes, *metadata.DiscoveryCompatibility) []pkgClient.NodeWithProviders
	GetCompatibleNodesForWeights(context.Context, string, string, string, string, string, *metadata.DiscoveryCompatibility) (*pkgClient.CompatibleNodes, error)
	Deploy(context.Context, pkgClient.DeployRequest) (*pkgClient.Deployment, error)
}

type requestStamp struct {
	activation uint64
	generation uint64
	identity   string
}

// Activate gives the off-stack singleton a new request lifetime on every entry.
func (m *SearchTUIModel) Activate() tea.Cmd {
	if m.active {
		return nil
	}
	m.providerKeys, m.providerConfigs = nil, nil
	if m.embedded {
		m.Provider = ""
	}
	if m.Provider == "" {
		m.State = StateLoading
		m.results, m.allResults = nil, nil
	}
	m.active = true
	m.activation++
	m.ctx, m.cancel = context.WithCancel(context.Background())
	return tea.Batch(m.fetchProviderConfigs(), m.filterCursor.Focus())
}

func rawSearchRegistry(provider string) bool {
	return provider == constants.RepoHuggingFace || provider == constants.RepoHFAlias || provider == "all"
}

func (m *SearchTUIModel) openProviderPicker() {
	highlight := m.Provider
	if highlight == "" {
		highlight = m.preferredProvider
	}
	m.rebuildProviderPicker(highlight)
	m.pickerTitle = "Choose an inference provider"
	m.pickerAction = "provider"
	m.invalidateSearch()
	m.invalidateSelection()
	m.prevState, m.State = m.State, statePickerOverlay
}

func (m *SearchTUIModel) rebuildProviderPicker(highlight string) {
	m.pickerKeys, m.pickerItems = nil, nil
	for _, name := range m.providerKeys {
		cfg := m.getProviderConfig(name)
		if !rawSearchRegistry(name) {
			m.pickerKeys = append(m.pickerKeys, name)
			m.pickerItems = append(m.pickerItems, cfg.Icon+" "+cfg.DisplayName+" · "+cfg.status())
		}
	}
	m.pickerCursor = max(slices.Index(m.pickerKeys, highlight), 0)
}

func (m *SearchTUIModel) openResult() tea.Cmd {
	if m.cursor < 0 || m.cursor >= len(m.results) {
		return nil
	}
	m.selectedItem = &m.results[m.cursor]
	m.PullStatus = ""
	m.selectedVariant = nil
	m.selectedProvider = ""
	if m.selectedItem.Provider == constants.RepoOllama || m.getProviderConfig(m.selectedItem.Provider).IsCloud {
		m.selectedProvider = m.selectedItem.Provider
	}
	m.detailScroll = 0
	if c := m.selectedItem.Compatibility; c != nil {
		m.selectedProvider = c.Engine
	}
	return m.loadVariants()
}

// NavigationBlocked keeps discovery present until a deployment request responds.
func (m *SearchTUIModel) NavigationBlocked() bool {
	return m.deployPending || m.connectionEditor != nil && m.connectionEditor.NavigationBlocked()
}

// Deactivate tears down view requests after navigation guards or forced exit.
// Accepted server jobs keep running.
func (m *SearchTUIModel) Deactivate() {
	if m == nil {
		return
	}
	if m.connectionEditor != nil {
		m.connectionEditor.Cancel()
		m.connectionEditor = nil
	}
	if m.deployPending {
		m.PullStatus = "Deployment outcome unknown. Check Activity before retrying."
		m.deployPending = false
	}
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.providerCancel = nil
	m.pendingSort = ""
	m.pageTarget = nil
	m.invalidateSelection()
	m.invalidateSearch()
	m.filterCursor.Blur()
	m.active = false
	m.activation++
}

// Cancel satisfies the same teardown contract as stacked terminal views.
func (m *SearchTUIModel) Cancel() { m.Deactivate() }

// invalidateSearch retires both delayed input and in-flight list requests. A
// newer selection must remain authoritative even if canceled work replies late.
func (m *SearchTUIModel) invalidateSearch() {
	if m.searchCancel != nil {
		m.searchCancel()
		m.searchCancel = nil
	}
	m.searchGeneration++
	m.debounceSeqNo++
}

func (m *SearchTUIModel) invalidateSelection() {
	if m.selectionCancel != nil {
		m.selectionCancel()
		m.selectionCancel = nil
	}
	m.selectionGeneration++
	m.selectionID = ""
	m.directPullLoading = false
}

func (m *SearchTUIModel) beginSelection(identity string) (context.Context, requestStamp) {
	m.invalidateSearch()
	m.invalidateSelection()
	m.selectionID = identity
	ctx, cancel := context.WithCancel(m.ctx)
	m.selectionCancel = cancel
	return ctx, requestStamp{activation: m.activation, generation: m.selectionGeneration, identity: identity}
}

func (m *SearchTUIModel) accepts(stamp requestStamp, selection bool) bool {
	if !m.active || stamp.activation != m.activation {
		return false
	}
	if selection {
		return stamp.generation == m.selectionGeneration && stamp.identity == m.selectionID
	}
	return stamp.generation == m.searchGeneration
}

func (m *SearchTUIModel) selectionIdentity() string {
	if m.selectedItem == nil {
		return ""
	}
	id := m.selectedItem.cardProvider() + "\x00" + m.selectedItem.APIName()
	if m.selectedVariant != nil {
		id += "\x00" + m.selectedVariant.Filename
	}
	return id
}

// OwnsMessage identifies asynchronous replies even while this singleton is off-stack.
func (m *SearchTUIModel) OwnsMessage(msg tea.Msg) bool {
	switch msg.(type) {
	case debounceSearchMsg, searchCompleteMsg, deployCompleteMsg, modelDetailsMsg, variantsLoadedMsg, hostsLoadedMsg, providerConfigsLoadedMsg, deployValidateMsg:
		return true
	}
	return false
}

func (m *SearchTUIModel) queueSearchPreferences() {
	registry, sort, tags := m.Provider, m.sortBy, slices.Clone(m.tagFilter)
	if m.registryPrefs == nil {
		m.registryPrefs = make(map[string]pkgConfig.SearchRegistryPrefs)
	}
	m.registryPrefs[registry] = pkgConfig.SearchRegistryPrefs{Sort: sort, Tags: tags}
	m.preferenceCommands = append(m.preferenceCommands, m.preferenceWriter.enqueue(func(store searchPreferenceStore) error {
		return store.SetSearchPrefs(registry, sort, tags)
	}))
}

func (m *SearchTUIModel) queueTagPreferences() {
	presets := slices.Clone(m.tagPresets)
	for i := range presets {
		presets[i].Tags = slices.Clone(presets[i].Tags)
	}
	tags := make([]pkgConfig.TagFilter, len(presets))
	for i, preset := range presets {
		tags[i] = pkgConfig.TagFilter{Tags: preset.Tags, Logic: preset.Logic}
	}
	m.preferenceCommands = append(m.preferenceCommands, m.preferenceWriter.enqueue(func(store searchPreferenceStore) error {
		return store.SetModelTags(tags)
	}))
}
