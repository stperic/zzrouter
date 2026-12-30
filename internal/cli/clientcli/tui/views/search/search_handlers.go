package search

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/stperic/zzrouter/internal/cli/clientcli/shared"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui"
	pkgClient "github.com/stperic/zzrouter/internal/client/utils"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/ui"
)

// pickerKeyNone is the sentinel key for "no filter" in the tag picker.
const pickerKeyNone = "__none__"

// Update handles messages
func (m *SearchTUIModel) Update(msg tea.Msg) (model tea.Model, command tea.Cmd) { //nolint:gocyclo,cyclop // The explicit key, message and rendering cases keep the view flow together.
	defer func() {
		if len(m.preferenceCommands) > 0 {
			// Any command drains the shared FIFO, including changes from earlier
			// Updates whose commands have not started yet.
			command = tea.Batch(command, m.preferenceCommands[0])
			m.preferenceCommands = nil
		}
	}()
	if m.connectionEditor != nil {
		switch msg := msg.(type) {
		case tui.NavBackMsg:
			if !m.NavigationBlocked() {
				m.connectionEditor.Cancel()
				m.connectionEditor = nil
				return m, m.fetchProviderConfigs()
			}
		case tea.WindowSizeMsg:
			m.TermWidth = msg.Width
			if !m.embedded {
				m.TermHeight = msg.Height - shared.TuiTitleBarLines
			}
			m.resizeConnection()
			return m, nil
		case tui.BreadcrumbClickMsg:
			if !m.NavigationBlocked() {
				return m, tui.NavBack()
			}
		}
		_, cmd := m.connectionEditor.Update(msg)
		return m, cmd
	}
	if m.NavigationBlocked() {
		switch msg.(type) {
		case tea.KeyPressMsg, tea.PasteMsg, tea.MouseClickMsg, tea.MouseWheelMsg, tui.BreadcrumbClickMsg:
			return m, nil
		}
	}
	switch msg := msg.(type) {
	case tea.PasteMsg:
		if m.State == stateDirectPull && !m.directPullLoading {
			value := strings.TrimSpace(msg.Content)
			if strings.ContainsAny(value, "\r\n") {
				m.directPullError = "Enter one model ID."
			} else {
				m.directPullInput += value
				m.directPullError = ""
			}
		}
		return m, nil
	case tea.WindowSizeMsg:
		// In embedded mode the parent already set termHeight to the child area
		// before forwarding the message — don't overwrite it.
		// In standalone mode we subtract the title bar ourselves.
		m.TermWidth = msg.Width
		if !m.embedded {
			m.TermHeight = msg.Height - shared.TuiTitleBarLines
		}

		m.resultNav().KeepVisible()
		m.variantNav().KeepVisible()
		m.nodeNav().KeepVisible()
		return m, m.fillResizedCatalog()

	case tea.MouseClickMsg:
		if m.errorPopup != nil {
			return m, nil
		}
		// Right-click = go back one level
		if msg.Button == tea.MouseRight {
			switch m.State {
			case stateDirectPull:
				return m.updateDirectDeploy(tea.KeyPressMsg{Code: tea.KeyEscape})
			case StateDetail:
				return m.updateDetail(tea.KeyPressMsg{Code: tea.KeyEscape})
			case stateVariantSelect:
				return m.updateVariantSelect(tea.KeyPressMsg{Code: tea.KeyEscape})
			case stateNodeSelect:
				return m.updateNodeSelect(tea.KeyPressMsg{Code: tea.KeyEscape})
			case statePickerOverlay:
				return m, m.dismissOverlay()
			case StateList, StateLoading:
				return m, m.backFromCatalog()
			}
			return m, nil
		}

		switch m.State {
		case StateList:
			enter, ok := m.clickTable(msg, &m.cursor, m.listOffset, len(m.results), m.listPageSize(), 0)
			if ok && enter {
				return m, m.openResult()
			}
		case stateVariantSelect:
			enter, ok := m.clickTable(msg, &m.variantCursor, m.variantOffset, len(m.variants), m.variantPageSize(), 0)
			if ok && enter && m.variantCursor < len(m.variants) {
				m.selectedVariant = &m.variants[m.variantCursor]
				m.prevState = stateVariantSelect
				m.State = StateDetail
				return m, m.fetchModelDetails()
			}
		case stateNodeSelect:
			enter, ok := m.clickTable(msg, &m.hostCursor, m.hostOffset, len(m.availableNodes), m.nodePageSize(), shared.RenderedHeight(m.nodeHeading()))
			if ok && enter {
				m.toggleNode()
			}
		}
		return m, nil

	case tea.MouseWheelMsg:
		if m.errorPopup != nil {
			return m, nil
		}
		switch m.State {
		case StateList:
			shared.MouseWheel(msg, &m.cursor, &m.listOffset, len(m.results), m.listPageSize())
		case stateVariantSelect:
			shared.MouseWheel(msg, &m.variantCursor, &m.variantOffset, len(m.variants), m.variantPageSize())
		case stateNodeSelect:
			shared.MouseWheel(msg, &m.hostCursor, &m.hostOffset, len(m.availableNodes), m.nodePageSize())
		case StateDetail:
			shared.DetailMouseWheel(msg, &m.detailScroll)
		}
		return m, nil

	case tea.KeyPressMsg:
		// Modal error popup traps all keys — Esc/Enter/q dismiss, others no-op.
		if m.errorPopup != nil {
			switch msg.String() {
			case "esc", "enter", "q":
				m.errorPopup = nil
			}
			return m, nil
		}
		switch m.State {
		case StateLoading:
			return m, m.updateLoading(msg)
		case StateList:
			return m.updateList(msg)
		case stateVariantSelect:
			return m.updateVariantSelect(msg)
		case StateDetail:
			return m.updateDetail(msg)
		case statePulling:
			return m.updateDeploying(msg)
		case stateNodeSelect:
			return m.updateNodeSelect(msg)
		case statePickerOverlay:
			return m.updatePickerOverlay(msg)
		case stateDirectPull:
			return m.updateDirectDeploy(msg)
		case stateTagAdd:
			m.updateTagAdd(msg)
			return m, nil
		}

	case debounceSearchMsg:
		// Only fire if no newer keystrokes happened since this was scheduled
		if m.active && m.State == StateList && msg.activation == m.activation && msg.sequence == m.debounceSeqNo && msg.query == m.inlineFilter {
			return m, m.applyInlineFilter(false)
		}
		return m, nil

	case searchCompleteMsg:
		if !m.accepts(msg.stamp, false) {
			return m, nil
		}
		visible := filterResultsByName(msg.results, msg.filter)
		if choice := m.pendingSort; choice != "" {
			m.pendingSort, m.State = "", StateList
			if msg.err != nil && len(visible) == 0 {
				m.showCatalogError("Sort unavailable", msg.err)
				return m, nil
			}
			m.sortBy = choice
			m.catalogSort = mapSortToAPI(m.Provider, choice, m.getProviderConfig(m.Provider))
			m.pages = []catalogWindow{{rows: msg.viewportRows}}
			m.cursor, m.listOffset = 0, 0
			m.queueSearchPreferences()
		}
		m.filterPending = false
		target := m.pageTarget
		if target != nil {
			m.pageTarget = nil
			if msg.err != nil && len(visible) == 0 && len(m.results) > 0 && m.getProviderConfig(m.Provider).Registry == constants.RepoHuggingFace {
				m.State = StateList
				m.showCatalogError("Page unavailable", msg.err)
				return m, nil
			}
			m.pages, m.cursor, m.listOffset = target.pages, target.cursor, target.offset
		}
		if m.State != statePickerOverlay {
			m.State = StateList
		}
		m.allResults = msg.results // Cache full results for client-side filtering
		if msg.partialCatalog && m.getProviderConfig(m.Provider).ClientFilter {
			m.allResults = nil
		}
		m.nextPage = msg.nextPage
		m.loadedViewportRows = msg.viewportRows
		m.searchWarning = msg.warning
		m.results = visible
		m.err = msg.err
		m.sortLoadedResults()
		if target != nil && target.modelID != "" {
			for i := range m.results {
				if m.results[i].APIName() == target.modelID {
					m.cursor = i
					break
				}
			}
		}
		m.resultNav().KeepVisible()
		return m, m.fillResizedCatalog()

	case ui.ShimmerTickMsg:
		// Advance shimmer animation when in detail view without deploy status
		if m.State == StateDetail && m.PullStatus == "" {
			m.shimmerFrame++
			return m, ui.ShimmerTickCmd()
		}
		return m, nil

	case hostsLoadedMsg:
		if !m.accepts(msg.stamp, true) {
			return m, nil
		}
		m.detailScroll = 0
		if msg.err != nil {
			m.State = StateDetail
			m.PullStatus = formatErrorMessage("%v", msg.err)
		} else if len(msg.hosts) == 0 {
			m.State = StateDetail
			m.PullStatus = formatErrorMessage("No nodes available for download")
			if m.selectedItem != nil && m.selectedItem.ManualSelection != nil {
				m.PullStatus = formatErrorMessage("No eligible nodes confirmed an installed %s runtime", m.selectedItem.ManualSelection.Runtime)
			}
		} else if m.selectedItem == nil {
			// Safety check: ensure model is still selected
			m.State = StateDetail
			m.PullStatus = formatErrorMessage("No model selected")
		} else {
			m.availableNodes = msg.hosts
			m.hostCursor = 0
			m.hostOffset = 0
			m.selectedNodes = make(map[string]bool)
			for _, h := range msg.hosts {
				m.selectedNodes[h.name] = false
			}

			m.State, m.PullStatus = stateNodeSelect, ""
		}

	case deployValidateMsg:
		if !m.accepts(msg.stamp, true) {
			return m, nil
		}
		m.directPullLoading = false
		m.detailScroll = 0
		if msg.err != nil {
			// Validation failed — show error in overlay (if still in overlay) or detail view
			if m.State == stateDirectPull {
				m.directPullError = msg.err.Error()
			} else {
				m.PullStatus = formatErrorMessage("Deploy failed: %v", msg.err)
			}
			return m, nil
		}

		// Validation succeeded — build synthetic item only for direct deploy
		// (when pressing P from detail view, selectedItem already has full details)
		if msg.selection != nil {
			m.selectedItem = msg.selection
			compatibility := msg.selection.Compatibility
			m.selectedProvider = compatibility.Engine
			if compatibility.Format == metadata.FormatGGUF && (m.selectedVariant == nil || !slices.Contains(compatibility.Files, m.selectedVariant.Filename)) {
				m.selectedVariant = nil
				m.PullStatus = ""
				return m, m.loadVariants()
			}
			if compatibility.Format != metadata.FormatGGUF {
				m.selectedVariant = nil
			}
		} else if m.selectedItem == nil || m.State == stateDirectPull {
			m.selectedItem = &searchResult{
				Provider: msg.provider,
				Name:     msg.modelName,
			}
		}

		if msg.cloud && msg.provider == constants.RepoOllama {
			m.PullStatus = formatErrorMessage("Choose Ollama Cloud in Discover to register hosted version %s", msg.modelName)
			if m.State == stateDirectPull {
				m.directPullError = "Choose Ollama Cloud in Discover to register this hosted version."
			}
			return m, nil
		}
		if msg.provider == constants.RepoOllama && m.State == stateDirectPull {
			m.selectedProvider = constants.AppOllama
			m.State, m.PullStatus = StateDetail, "Reading Ollama version tags..."
			return m, m.loadVariants()
		}
		// Local model → node selection
		m.PullStatus = "Checking available nodes..."
		m.State = StateDetail
		m.directPullInput = ""
		m.directPullError = ""
		return m, m.loadAvailableNodes()

	case deployCompleteMsg:
		if msg.stamp != m.deployStamp {
			return m, nil
		}
		m.deployPending = false
		if msg.deployment != nil && msg.deployment.ID != "" {
			m.LastDeployment = msg.deployment
		}
		if !m.accepts(msg.stamp, true) {
			return m, nil
		}
		m.State, m.detailScroll = StateDetail, 0
		if msg.err == nil && msg.deployment != nil && msg.deployment.ID != "" {
			m.PullStatus = deploymentStatus(msg.deployment)
			if m.selectedItem != nil && m.getProviderConfig(m.selectedItem.Provider).IsCloud && msg.deployment.Status == constants.StatusCompleted && msg.deployment.TargetError() == nil {
				m.PullStatus = fmt.Sprintf("%s Registered %s with %s.", ui.GetCheckEmoji(), m.selectedItem.APIName(), m.selectedItem.Provider)
			}
		} else {
			var refusal *pkgClient.APIError
			if errors.As(msg.err, &refusal) && refusal.StatusCode < 500 {
				m.PullStatus = formatErrorMessage("Deploy refused: %v", msg.err)
			} else {
				m.PullStatus = "Deployment outcome unknown. Check Activity before retrying."
			}
		}

	case modelDetailsMsg:
		if !m.accepts(msg.stamp, true) {
			return m, nil
		}
		if msg.err != nil {
			m.detailScroll = 0
			m.PullStatus = formatErrorMessage("Unable to load model details: %v", msg.err)
			return m, nil
		}
		if msg.err == nil && m.selectedItem != nil {
			if msg.description != "" {
				m.selectedItem.Description = msg.description
			}
			m.selectedItem.Metadata = mergeMetadata(m.selectedItem.Metadata, msg.metadata)
			m.renderedDesc = m.prerenderDescription()
		}
		// Start shimmer animation for "Press P" prompt
		if m.PullStatus == "" {
			m.shimmerFrame = 0
			return m, ui.ShimmerTickCmd()
		}

	case variantsLoadedMsg:
		if !m.accepts(msg.stamp, true) {
			return m, nil
		}
		if m.State == stateDirectPull && m.manualEntry {
			m.directPullLoading = false
			if msg.err != nil {
				m.directPullError = msg.err.Error()
				return m, nil
			}
			m.selectedItem, m.selectedProvider = msg.manualItem, msg.manualItem.ManualSelection.Engine
			m.detailScroll = 0
		}
		m.PullStatus = ""
		m.availableFeatures = msg.features
		if msg.err != nil {
			m.prevState = StateList
			m.State = StateDetail
			m.PullStatus = formatErrorMessage("Unable to load variants: %v", msg.err)
			return m, nil
		} else if len(msg.variants) > 1 {
			// Multiple variants - show selection
			m.variants = msg.variants
			m.variantCursor = 0
			m.variantOffset = 0
			m.State = stateVariantSelect
			return m, nil
		} else if len(msg.variants) == 1 {
			// Single variant - auto-select and go to detail
			m.selectedVariant = &msg.variants[0]
			m.prevState = StateList
			m.State = StateDetail
			return m, m.fetchModelDetails()
		} else {
			// No variants - go to detail
			m.prevState = StateList
			m.State = StateDetail
			return m, m.fetchModelDetails()
		}

	case providerConfigsLoadedMsg:
		if !m.active || msg.stamp.activation != m.activation || msg.stamp.generation != m.providerGeneration {
			return m, nil
		}
		if m.providerCancel != nil {
			m.providerCancel()
			m.providerCancel = nil
		}
		if msg.err != nil {
			m.err = msg.err
			if m.State == StateLoading {
				m.State = StateList
			}
			return m, nil
		}
		m.providerKeys, m.providerConfigs = msg.keys, msg.configs
		if m.State == statePickerOverlay && m.pickerAction == "provider" {
			highlight := m.Provider
			if m.pickerCursor < len(m.pickerKeys) {
				highlight = m.pickerKeys[m.pickerCursor]
			}
			m.rebuildProviderPicker(highlight)
			return m, nil
		}
		if (m.State != StateList && m.State != StateLoading) || m.selectionID != "" {
			return m, nil
		}
		if _, ok := msg.configs[m.Provider]; ok && !rawSearchRegistry(m.Provider) {
			if m.initialFiltersPending {
				m.applyProviderFilters()
			}
			return m, m.showCatalog()
		}
		m.Provider = ""
		m.results, m.allResults = nil, nil
		m.State = StateList
		m.openProviderPicker()
		return m, nil

	}

	// Forward to cursor for blink animation
	var cursorCmd tea.Cmd
	m.filterCursor, cursorCmd = m.filterCursor.Update(msg)
	return m, cursorCmd
}

func deploymentStatus(deployment *pkgClient.Deployment) string {
	if failure := deployment.TargetError(); failure != nil {
		status := formatErrorMessage("%s", failure.Error())
		for _, job := range deployment.ActiveJobs() {
			status += fmt.Sprintf(". %s has job %s", job.Node, job.JobID)
		}
		return status + ". See Activity for details."
	}
	if deployment.Status == constants.StatusCompleted {
		return fmt.Sprintf("%s Deployment completed. See Activity for %s.", ui.GetCheckEmoji(), deployment.ID)
	}
	return fmt.Sprintf("%s Deployment started. See Activity for %s.", ui.GetCheckEmoji(), deployment.ID)
}

func (m *SearchTUIModel) showCatalogError(title string, err error) {
	detail := discoveryRateLimitDetail(err)
	if detail == "" {
		detail = err.Error()
	}
	m.errorPopup = &ui.Popup{Title: title, Message: detail, Severity: ui.PopupError, Hints: "Enter dismiss"}
}

func (m *SearchTUIModel) changeResultPage(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, tui.SearchKeys.PageDown) {
		if m.nextPage != (discoveryPage{}) && m.listOffset+m.listPageSize() >= len(m.results) {
			m.State = StateLoading
			m.pageTarget = &catalogViewPosition{pages: append(slices.Clone(m.pages), catalogWindow{start: m.nextPage})}
			return m.fetchPage(m.nextPage)
		}
		if m.retryCatalogWindow() {
			m.State = StateLoading
			return m.fetchPage(m.pages[len(m.pages)-1].start)
		}
	}
	if key.Matches(msg, tui.SearchKeys.PageUp) && len(m.pages) > 1 && m.listOffset == 0 {
		pages := slices.Clone(m.pages[:len(m.pages)-1])
		previous := pages[len(pages)-1]
		m.State = StateLoading
		offset := max(previous.rows-m.listPageSize(), 0)
		m.pageTarget = &catalogViewPosition{pages: pages, cursor: offset, offset: offset}
		return m.fetchPage(previous.start)
	}
	return nil
}

func (m *SearchTUIModel) retryCatalogWindow() bool {
	return m.err != nil && m.loadedViewportRows > 0 && len(m.pages) > 0 && len(m.results) == 0
}

func (m *SearchTUIModel) fillResizedCatalog() tea.Cmd {
	cfg := m.getProviderConfig(m.Provider)
	if cfg.Registry != constants.RepoHuggingFace || !cfg.canBrowse() {
		return nil
	}
	if !m.active || m.State != StateList || m.NavigationBlocked() || m.errorPopup != nil || m.selectionID != "" || m.err != nil || m.loadedViewportRows == 0 || m.nextPage.cursor == "" || len(m.pages) == 0 ||
		m.listPageSize() <= max(m.loadedViewportRows, len(m.results)) {
		return nil
	}
	m.State = StateLoading
	pages := slices.Clone(m.pages)
	m.pageTarget = &catalogViewPosition{pages: pages, cursor: m.cursor, offset: m.listOffset}
	if m.cursor >= 0 && m.cursor < len(m.results) {
		m.pageTarget.modelID = m.results[m.cursor].APIName()
	}
	window := &pages[len(pages)-1]
	window.rows = 0
	return m.fetchPage(window.start)
}

// Shortcuts use Ctrl+ modifiers to avoid clashing with filter input.
func (m *SearchTUIModel) updateList(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.needsProviders() {
		return m, m.updateProviderPrompt(msg)
	}
	if cfg := m.getProviderConfig(m.Provider); cfg.unavailable() {
		return m, m.updateUnavailableProvider(msg, cfg)
	}
	if cmd := m.changeResultPage(msg); cmd != nil {
		return m, cmd
	}
	switch {
	case key.Matches(msg, tui.SearchKeys.Quit):
		return m, m.quitOrBack()

	case key.Matches(msg, tui.SearchKeys.Back):
		return m, m.backFromCatalog()

	// Direct deploy — always available, even on search error
	case key.Matches(msg, tui.SearchKeys.DirectPull):
		cfg := m.getProviderConfig(m.Provider)
		if cfg.directAction(m.Provider) != "" {
			m.openDirect(false)
			return m, nil
		}

	case key.Matches(msg, tui.SearchKeys.AdvancedImport):
		if m.getProviderConfig(m.Provider).ManualHuggingFace {
			m.openDirect(true)
		}

	default:
		nav := m.resultNav()
		if nav.Navigate(msg, tui.SearchKeys.Up, tui.SearchKeys.Down, tui.SearchKeys.PageUp, tui.SearchKeys.PageDown, tui.SearchKeys.Home, tui.SearchKeys.End) {
			return m, nil
		}

		switch {
		case key.Matches(msg, tui.SearchKeys.Provider):
			m.openProviderPicker()

		case key.Matches(msg, tui.SearchKeys.Tags):
			if !m.getProviderConfig(m.Provider).HasTags {
				break
			}

			items := []string{"All (no filter)"}
			keys := []string{pickerKeyNone}

			if m.Provider == constants.RepoOllama {
				// Ollama: built-in cloud/local filter (no HF tag presets)
				items = append(items, "No hosted versions", "Includes hosted versions")
				keys = append(keys, "local", "cloud")
			} else {
				// User-defined tag presets from config (HuggingFace, etc.)
				for _, p := range m.tagPresets {
					items = append(items, strings.Join(p.Tags, ", "))
					keys = append(keys, strings.Join(p.Tags, ","))
				}
			}

			if len(items) <= 1 {
				break // Only "All" — nothing to pick
			}

			m.pickerTitle = "Tag Filter"
			m.pickerItems = items
			m.pickerKeys = keys
			m.pickerCursor = max(m.tagPresetIndex+1, 0)
			m.pickerAction = "tags"
			m.invalidateSearch()
			m.invalidateSelection()
			m.prevState = m.State
			m.State = statePickerOverlay

		case key.Matches(msg, tui.SearchKeys.Sort):
			cfg := m.getProviderConfig(m.Provider)
			m.pickerTitle = "Sort by"
			m.pickerItems = sortPickerLabels(m.Provider, cfg)
			m.pickerKeys = cfg.SortOptions
			m.pickerCursor = max(slices.Index(cfg.SortOptions, m.sortBy), 0)
			m.pickerAction = "sort"
			m.invalidateSearch()
			m.invalidateSelection()
			m.prevState = m.State
			m.State = statePickerOverlay

		case key.Matches(msg, tui.SearchKeys.Enter):
			return m, m.openResult()

		case key.Matches(msg, tui.SearchKeys.Backspace):
			if len(m.inlineFilter) > 0 {
				m.inlineFilter = m.inlineFilter[:len(m.inlineFilter)-1]
				return m, m.applyInlineFilter(true)
			}

		default:
			// All printable characters go to the inline filter
			ch := msg.String()
			if len(ch) == 1 && ch[0] >= 32 && ch[0] < 127 {
				m.inlineFilter += ch
				return m, m.applyInlineFilter(true)
			}
		}
	}

	return m, nil
}

// scheduleDebounceSearch schedules a debounced search after 500ms
func (m *SearchTUIModel) scheduleDebounceSearch() tea.Cmd {
	m.invalidateSearch()
	m.invalidateSelection()
	sequence, activation := m.debounceSeqNo, m.activation
	currentFilter := m.inlineFilter
	return tea.Tick(500*time.Millisecond, func(_ time.Time) tea.Msg {
		return debounceSearchMsg{query: currentFilter, sequence: sequence, activation: activation}
	})
}

// updateDetail handles detail view key presses
func (m *SearchTUIModel) updateDetail(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, tui.SearchSubKeys.Quit):
		return m, m.quitOrBack()

	case key.Matches(msg, tui.SearchSubKeys.Back):
		if m.prevState == stateVariantSelect && len(m.variants) > 1 {
			m.invalidateSelection()
			m.State = stateVariantSelect
			m.selectedVariant = nil
			m.PullStatus = ""
		} else {
			return m, m.leaveSelection()
		}

	default:
		// Scroll navigation (up/down/pgup/pgdn/home/end)
		if shared.DetailScroll(&m.detailScroll, shared.VisibleRows(m.TermHeight, shared.StdListFooter(m.styles)),
			msg, tui.SearchSubKeys.Up, tui.SearchSubKeys.Down, tui.SearchSubKeys.PageUp, tui.SearchSubKeys.PageDown, tui.SearchSubKeys.Home, tui.SearchSubKeys.End) {
			return m, nil
		}

		ch := msg.String()
		switch ch {
		case "p", "P":
			if m.selectedItem == nil {
				break
			}
			if m.getProviderConfig(m.selectedItem.Provider).IsCloud {
				return m, m.deployModelToNodes(nil)
			}
			if m.selectedItem.ManualSelection != nil {
				m.PullStatus = "Checking available nodes..."
				return m, m.loadAvailableNodes()
			}
			if m.selectedItem.Provider == constants.RepoOllama && m.selectedVariant == nil {
				return m, m.loadVariants()
			}
			m.PullStatus = "Validating model..."
			return m, m.validateModelForDeploy(m.selectedItem.cardProvider(), m.ollamaModelID())
		case "m", "M":
			if m.embedded {
				return m, func() tea.Msg { return tui.SwitchToModelsMsg{} }
			}
		}
	}

	return m, nil
}

// updateVariantSelect handles variant selection view
func (m *SearchTUIModel) updateVariantSelect(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, tui.SearchSubKeys.Quit):
		return m, m.quitOrBack()

	case key.Matches(msg, tui.SearchSubKeys.Back):
		m.variantCursor = 0
		m.variantOffset = 0
		return m, m.leaveSelection()

	default:
		nav := m.variantNav()
		if nav.Navigate(msg, tui.SearchSubKeys.Up, tui.SearchSubKeys.Down, tui.SearchSubKeys.PageUp, tui.SearchSubKeys.PageDown, tui.SearchSubKeys.Home, tui.SearchSubKeys.End) {
			return m, nil
		}

		switch {
		case key.Matches(msg, tui.SearchSubKeys.Enter):
			if m.variantCursor < len(m.variants) {
				m.selectedVariant = &m.variants[m.variantCursor]
				m.prevState = stateVariantSelect
				m.State = StateDetail
				return m, m.fetchModelDetails()
			}

		case key.Matches(msg, tui.SearchKeys.Sort):
			sortOptions := []string{"recommended", "name", "size"}
			m.pickerTitle = "Sort variants"
			m.pickerItems = sortOptions
			m.pickerKeys = sortOptions
			m.pickerCursor = 0
			current := m.variantSort
			if current == "" {
				current = "recommended"
			}
			for i, s := range sortOptions {
				if s == current {
					m.pickerCursor = i
					break
				}
			}
			m.pickerAction = "variant-sort"
			m.prevState = m.State
			m.State = statePickerOverlay
		}
	}

	return m, nil
}

// updateDeploying handles pulling state
func (m *SearchTUIModel) updateDeploying(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if key.Matches(msg, tui.SearchSubKeys.Quit) {
		return m, m.quitOrBack()
	}
	return m, nil
}

// updateNodeSelect handles host selection state
func (m *SearchTUIModel) updateNodeSelect(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if len(m.availableNodes) == 0 {
		if key.Matches(msg, tui.SearchSubKeys.Quit) {
			return m, m.quitOrBack()
		}
		if key.Matches(msg, tui.SearchSubKeys.Back) {
			m.State = StateDetail
			return m, nil
		}
		return m, nil
	}

	nav := m.nodeNav()
	if nav.Navigate(msg, tui.SearchKeys.Up, tui.SearchKeys.Down, tui.SearchKeys.PageUp, tui.SearchKeys.PageDown, tui.SearchKeys.Home, tui.SearchKeys.End) {
		return m, nil
	}

	switch {
	case key.Matches(msg, tui.SearchSubKeys.Quit):
		return m, m.quitOrBack()

	case key.Matches(msg, tui.SearchSubKeys.Back):
		m.invalidateSelection()
		m.State = StateDetail
		m.PullStatus = ""
		return m, nil

	case key.Matches(msg, tui.SearchSubKeys.Space):
		m.toggleNode()

	case key.Matches(msg, tui.SearchSubKeys.Enter):
		if m.selectedItem == nil {
			m.State = StateDetail
			m.PullStatus = formatErrorMessage("No model selected")
			return m, nil
		}
		var nodes []string
		for _, h := range m.availableNodes {
			if m.selectedNodes[h.name] {
				nodes = append(nodes, h.name)
			}
		}
		if len(nodes) == 0 {
			m.PullStatus = formatErrorMessage("No nodes selected")
			return m, nil
		}
		m.State = statePulling
		return m, m.deployModelToNodes(nodes)
	}

	return m, nil
}

func (m *SearchTUIModel) toggleNode() {
	if m.hostCursor >= 0 && m.hostCursor < len(m.availableNodes) {
		name := m.availableNodes[m.hostCursor].name
		m.selectedNodes[name] = !m.selectedNodes[name]
		m.PullStatus = ""
	}
}
