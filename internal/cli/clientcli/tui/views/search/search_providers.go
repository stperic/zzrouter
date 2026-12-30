package search

import (
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/stperic/zzrouter/internal/cli/clientcli/shared"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
)

func (m *SearchTUIModel) showCatalog() tea.Cmd {
	m.err = nil
	m.filterPending = false
	m.loadedViewportRows, m.nextPage, m.searchWarning = 0, discoveryPage{}, ""
	if !m.getProviderConfig(m.Provider).canBrowse() {
		m.pendingSort, m.pageTarget, m.pages = "", nil, nil
		m.State = StateList
		return nil
	}
	m.State = StateLoading
	return m.fetchResults()
}

func (m *SearchTUIModel) backFromCatalog() tea.Cmd {
	if m.Provider == "" || len(m.providerKeys) == 0 {
		return m.quitOrBack()
	}
	m.openProviderPicker()
	m.Provider = ""
	m.results, m.allResults = nil, nil
	m.pendingSort, m.pageTarget = "", nil
	return nil
}

func (cfg searchProviderConfig) unavailable() bool {
	return !cfg.canBrowse() && (cfg.DiscoveryAvailable != nil || cfg.IsCloud)
}

func (cfg searchProviderConfig) directAction(provider string) string {
	if cfg.manualCloudID() {
		return "register by ID"
	}
	if provider == constants.RepoOllama || provider == constants.RepoHuggingFace || cfg.Registry == constants.RepoHuggingFace {
		return "model by ID"
	}
	return ""
}

func (m *SearchTUIModel) openDirect(manual bool) {
	if m.State == StateLoading || m.State == StateList {
		m.resumeCatalogOnBack = m.State == StateLoading
	}
	m.invalidateSearch()
	m.invalidateSelection()
	m.selectedItem, m.selectedVariant = nil, nil
	m.variants, m.availableFeatures = nil, nil
	m.selectedProvider, m.renderedDesc = "", ""
	m.directPullInput, m.directPullError = "", ""
	m.manualEntry, m.PullStatus = manual, ""
	m.prevState, m.State = StateList, stateDirectPull
	if m.resumeCatalogOnBack {
		m.prevState = StateLoading
	}
}

func (m *SearchTUIModel) leaveSelection() tea.Cmd {
	if m.selectedItem != nil && m.selectedItem.ManualSelection != nil {
		reference := m.directPullInput
		m.openDirect(true)
		m.directPullInput = reference
		return nil
	}
	m.invalidateSelection()
	m.State = StateList
	m.selectedItem, m.selectedVariant = nil, nil
	m.renderedDesc, m.PullStatus = "", ""
	if m.filterPending {
		return m.fetchResults()
	}
	return nil
}

func (m *SearchTUIModel) updateUnavailableProvider(msg tea.KeyPressMsg, cfg searchProviderConfig) tea.Cmd {
	switch {
	case key.Matches(msg, tui.SearchKeys.Provider):
		m.openProviderPicker()
	case key.Matches(msg, tui.SearchKeys.Back):
		return m.backFromCatalog()
	case key.Matches(msg, tui.SearchKeys.Quit):
		return m.quitOrBack()
	case msg.String() == "ctrl+r":
		return m.fetchProviderConfigs()
	case key.Matches(msg, tui.SearchKeys.AdvancedImport) && cfg.ManualHuggingFace:
		m.openDirect(true)
	case key.Matches(msg, tui.SearchKeys.Enter), key.Matches(msg, tui.SearchKeys.DirectPull):
		if cfg.manualCloudID() {
			m.openDirect(false)
		} else if cfg.ManualHuggingFace && key.Matches(msg, tui.SearchKeys.Enter) {
			m.openDirect(true)
		} else if cfg.IsCloud && key.Matches(msg, tui.SearchKeys.Enter) {
			m.connectionEditor = m.newConnectionEditor(m.Provider)
			m.resizeConnection()
			return m.connectionEditor.Init()
		}
	}
	return nil
}

func (m *SearchTUIModel) resizeConnection() {
	_, _ = m.connectionEditor.Update(tea.WindowSizeMsg{Width: m.TermWidth, Height: m.TermHeight + shared.TuiTitleBarLines + shared.TuiBreadcrumbLines})
}

func (m *SearchTUIModel) viewUnavailableProvider(cfg searchProviderConfig) string {
	action := "^R refresh  ^P providers"
	var message string
	switch {
	case cfg.manualCloudID():
		message = "Enter the model or deployment ID used by " + cfg.DisplayName + ". This provider has no available model list."
		action = "Enter register by ID  " + action
	case cfg.IsCloud:
		message = "Open the coordinator connection for " + cfg.DisplayName + " to check its configuration."
		action = "Enter connection settings  " + action
	case cfg.ManualHuggingFace:
		message = cfg.DisplayName + " has no available catalog. Use Advanced import to inspect a Hugging Face repository for this provider."
		action = "Enter Advanced import  " + action
	case cfg.DiscoverySupported != nil && !*cfg.DiscoverySupported:
		message = "The configured release of " + cfg.DisplayName + " has no supported discovery profile."
	default:
		message = "The " + cfg.DisplayName + " catalog is unavailable. Check the registry connection in Providers."
	}
	return m.padToBottom(shared.WrapIndent(message, " ", m.TermWidth)+"\n", shared.RenderViewFooter(m.styles, m.TermWidth, action))
}

func (m *SearchTUIModel) registerCloudID(id string) tea.Cmd {
	m.selectedItem = &searchResult{Provider: m.Provider, RawID: id, Name: id}
	m.selectedVariant = nil
	m.selectedProvider = m.Provider
	m.directPullInput = ""
	return m.deployModelToNodes(nil)
}

func (m *SearchTUIModel) ollamaModelID() string {
	model := m.selectedItem.APIName()
	if m.selectedItem.Provider == constants.RepoOllama && m.selectedVariant != nil {
		family, _, _ := strings.Cut(model, ":")
		return family + ":" + m.selectedVariant.Filename
	}
	return model
}

func (m *SearchTUIModel) weightsFormat() string {
	if selection := m.selectedItem.weights(); selection != nil {
		return selection.Format
	}
	if m.selectedItem.Provider == constants.RepoOllama && m.selectedVariant != nil && m.selectedVariant.IsMLX {
		return metadata.FormatMLX
	}
	return ""
}

func (m *SearchTUIModel) clickTable(msg tea.MouseClickMsg, cursor *int, offset, total, visible, headingRows int) (bool, bool) {
	start := shared.TuiTitleBarLines + shared.TuiTableHeaderAdd + headingRows
	if m.embedded {
		start += shared.TuiBreadcrumbLines
	}
	if msg.Button != tea.MouseLeft || msg.Y < start || msg.Y >= start+visible {
		return false, false
	}
	return shared.TableClick(msg, cursor, offset, total, start)
}

func (m *SearchTUIModel) updateLoading(msg tea.KeyPressMsg) tea.Cmd {
	if (m.pendingSort != "" || m.showingPreviousPage()) && key.Matches(msg, tui.SearchKeys.AdvancedImport, tui.SearchKeys.Provider) {
		m.pendingSort, m.State = "", StateList
		m.pageTarget = nil
		m.invalidateSearch()
	}
	switch {
	case key.Matches(msg, tui.SearchKeys.Quit):
		return m.quitOrBack()
	case key.Matches(msg, tui.SearchKeys.Back):
		return m.backFromCatalog()
	case key.Matches(msg, tui.SearchKeys.AdvancedImport):
		if m.Provider != "" && m.getProviderConfig(m.Provider).ManualHuggingFace {
			m.openDirect(true)
		}
	case key.Matches(msg, tui.SearchKeys.Provider):
		if len(m.providerKeys) > 0 {
			m.openProviderPicker()
		} else {
			// Show the chooser as soon as the first provider request finishes.
			m.Provider, m.State = "", StateList
			m.invalidateSearch()
			if m.providerCancel == nil {
				return m.fetchProviderConfigs()
			}
		}
	}
	return nil
}

func (m *SearchTUIModel) updateProviderPrompt(msg tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(msg, tui.SearchKeys.Quit), key.Matches(msg, tui.SearchKeys.Back):
		return m.quitOrBack()
	case key.Matches(msg, tui.SearchKeys.Enter), key.Matches(msg, tui.SearchKeys.Provider):
		if len(m.providerKeys) == 0 {
			return m.fetchProviderConfigs()
		}
		m.openProviderPicker()
	}
	return nil
}

func (m *SearchTUIModel) needsProviders() bool {
	return m.Provider == "" || m.providerConfigs == nil && m.err != nil
}
