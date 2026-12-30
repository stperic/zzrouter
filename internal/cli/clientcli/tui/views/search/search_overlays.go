package search

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/stperic/zzrouter/internal/cli/clientcli/shared"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/ui"
)

func sortPickerLabels(provider string, cfg searchProviderConfig) []string {
	if cfg.Registry != constants.RepoHuggingFace {
		return cfg.SortOptions
	}
	labels := slices.Clone(cfg.SortOptions)
	for i, sortBy := range cfg.SortOptions {
		if cfg.sortsLocally(provider, sortBy) {
			labels[i] += " (this page)"
		}
	}
	return labels
}

// rebuildTagPickerItems rebuilds pickerItems and pickerKeys from tagPresets.
// Used after adding or deleting a tag preset.
func (m *SearchTUIModel) rebuildTagPickerItems() {
	m.pickerItems = []string{"All (no filter)"}
	m.pickerKeys = []string{pickerKeyNone}
	for _, p := range m.tagPresets {
		m.pickerItems = append(m.pickerItems, strings.Join(p.Tags, ", "))
		m.pickerKeys = append(m.pickerKeys, strings.Join(p.Tags, ","))
	}
}

func (m *SearchTUIModel) dismissOverlay() tea.Cmd {
	if m.State == statePickerOverlay && m.pickerAction == "provider" && m.Provider == "" {
		return m.quitOrBack()
	}
	m.invalidateSelection()
	m.State = m.prevState
	if m.State == StateLoading {
		if m.pageTarget != nil {
			return m.fetchPage(m.pageTarget.pages[len(m.pageTarget.pages)-1].start)
		}
		if len(m.pages) > 0 {
			return m.fetchPage(m.pages[len(m.pages)-1].start)
		}
		return m.fetchProviderConfigs()
	}
	if m.State == StateList && m.filterPending {
		return m.fetchResults()
	}
	return nil
}

// updatePickerOverlay handles input in the picker popup.
func (m *SearchTUIModel) updatePickerOverlay(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) { //nolint:gocyclo,cyclop // The explicit key, message and rendering cases keep the view flow together.
	switch {
	case key.Matches(msg, tui.SearchSubKeys.Quit):
		return m, m.quitOrBack()

	case key.Matches(msg, tui.SearchSubKeys.Back):
		return m, m.dismissOverlay()

	case key.Matches(msg, tui.SearchSubKeys.Up):
		if m.pickerCursor > 0 {
			m.pickerCursor--
		}

	case key.Matches(msg, tui.SearchSubKeys.Down):
		if m.pickerCursor < len(m.pickerItems)-1 {
			m.pickerCursor++
		}

	case key.Matches(msg, tui.SearchSubKeys.Enter):
		if m.pickerCursor >= len(m.pickerKeys) {
			break
		}
		switch m.pickerAction {
		case "sort":
			choice := m.pickerKeys[m.pickerCursor]
			cfg := m.getProviderConfig(m.Provider)
			if cfg.Registry == constants.RepoHuggingFace && !cfg.sortsLocally(m.Provider, choice) && !m.filterPending {
				if choice == m.sortBy || m.sortBy == "" && choice == cfg.defaultSort() {
					m.State = m.prevState
					return m, nil
				}
				m.pendingSort, m.State = choice, StateLoading
				return m, m.fetchPage(discoveryPage{})
			}
			m.sortBy = choice
			m.cursor = 0
			m.listOffset = 0
			m.State = m.prevState
			m.queueSearchPreferences()
			if !m.filterPending && cfg.sortsLocally(m.Provider, m.sortBy) {
				m.sortLoadedResults()
			} else {
				m.State = StateLoading
				return m, m.fetchResults()
			}
		case "provider":
			m.Provider = m.pickerKeys[m.pickerCursor]
			m.preferredProvider = m.Provider
			m.results, m.allResults = nil, nil
			m.selectedItem, m.selectedVariant = nil, nil
			m.variants, m.availableFeatures = nil, nil
			m.selectedProvider = ""
			m.query = metadata.ModelNameSearchTerm(m.inlineFilter)
			m.State = StateLoading
			m.cursor = 0
			m.listOffset = 0
			m.applyProviderFilters()
			m.queueSearchPreferences()
			return m, m.showCatalog()

		case "tags":
			selected := m.pickerKeys[m.pickerCursor]
			if selected == pickerKeyNone {
				m.tagPresetIndex = -1
				m.tagFilter = nil
				m.tagLogic = m.tagDefaultLogic
			} else if selected == "local" || selected == "cloud" {
				// Ollama built-in cloud/local filter
				m.tagPresetIndex = m.pickerCursor - 1
				m.tagFilter = []string{selected}
				m.tagLogic = "AND"
			} else {
				// User-defined tag presets from config
				// Offset: skip "All" + any built-in tags (Ollama has 2)
				builtinCount := 0
				if m.Provider == constants.RepoOllama {
					builtinCount = 2
				}
				presetIdx := m.pickerCursor - 1 - builtinCount
				m.tagPresetIndex = m.pickerCursor - 1
				if presetIdx >= 0 && presetIdx < len(m.tagPresets) {
					preset := m.tagPresets[presetIdx]
					m.tagFilter = append([]string(nil), preset.Tags...)
					m.tagLogic = preset.Logic
				}
			}
			m.State = StateLoading
			m.cursor = 0
			m.listOffset = 0
			m.queueSearchPreferences()
			return m, m.fetchResults()

		case "variant-sort":
			m.variantSort = m.pickerKeys[m.pickerCursor]
			if m.variantSort != "recommended" {
				sortVariantsByField(m.variants, m.variantSort)
			} else {
				sortVariants(m.variants)
			}
			m.variantCursor = 0
			m.variantOffset = 0
			m.State = m.prevState
		}

	default:
		// Tag preset management: 'a' to add, 'd' to delete
		if m.pickerAction == "tags" {
			ch := msg.String()
			switch ch {
			case "a", "A":
				m.tagAddInput = ""
				m.State = stateTagAdd
				return m, nil
			case "d", "D", "x", "X":
				// Can't delete "All (no filter)" or Ollama built-ins
				if m.pickerCursor == 0 {
					break
				}
				builtinCount := 0
				if m.Provider == constants.RepoOllama {
					builtinCount = 2
					if m.pickerCursor <= builtinCount {
						break
					}
				}
				presetIdx := m.pickerCursor - 1 - builtinCount
				if presetIdx >= 0 && presetIdx < len(m.tagPresets) {
					m.tagPresets = append(m.tagPresets[:presetIdx], m.tagPresets[presetIdx+1:]...)
					m.queueTagPreferences()
					m.rebuildTagPickerItems()
					if m.pickerCursor >= len(m.pickerItems) {
						m.pickerCursor = len(m.pickerItems) - 1
					}
					// Reset active filter if we deleted it
					if m.tagPresetIndex == presetIdx {
						m.tagPresetIndex = -1
						m.tagFilter = nil
						m.tagLogic = m.tagDefaultLogic
					} else if m.tagPresetIndex > presetIdx {
						m.tagPresetIndex--
					}
				}
				return m, nil
			}
		}
	}

	return m, nil
}

// updateDirectDeploy handles the direct deploy overlay (Ctrl+D).
// User types a full model name and presses Enter to validate, then deploy.
func (m *SearchTUIModel) updateDirectDeploy(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, tui.SearchSubKeys.Quit):
		return m, m.quitOrBack()

	case key.Matches(msg, tui.SearchSubKeys.Back):
		m.directPullInput = ""
		m.directPullError = ""
		return m, m.dismissOverlay()

	default:
		if m.directPullLoading {
			return m, nil
		}
		ch := msg.String()
		switch ch {
		case "enter":
			modelName := strings.TrimSpace(m.directPullInput)
			if modelName == "" {
				break
			}
			m.directPullError = ""
			if m.manualEntry {
				return m, m.previewManualImport(modelName)
			}
			if m.getProviderConfig(m.Provider).manualCloudID() {
				return m, m.registerCloudID(modelName)
			}
			return m, m.validateModelForDeploy(m.Provider, modelName)

		case "backspace":
			if len(m.directPullInput) > 0 {
				m.directPullInput = m.directPullInput[:len(m.directPullInput)-1]
				m.directPullError = "" // Clear error on edit
			}
		default:
			if len(ch) == 1 && ch[0] >= 32 {
				m.directPullInput += ch
				m.directPullError = "" // Clear error on edit
			}
		}
	}
	return m, nil
}

// updateTagAdd handles text input for adding a new tag preset.
func (m *SearchTUIModel) updateTagAdd(msg tea.KeyPressMsg) {
	switch {
	case key.Matches(msg, tui.SearchSubKeys.Back):
		m.invalidateSelection()
		// Cancel — return to picker
		m.State = statePickerOverlay
		m.tagAddInput = ""

	case key.Matches(msg, tui.SearchSubKeys.Enter):
		tag := strings.TrimSpace(m.tagAddInput)
		if tag != "" {
			m.tagPresets = append(m.tagPresets, TagPreset{Tags: []string{tag}, Logic: m.tagDefaultLogic})
			m.queueTagPreferences()
			m.rebuildTagPickerItems()
			m.pickerCursor = len(m.pickerItems) - 1 // select the newly added tag
		}
		m.State = statePickerOverlay
		m.tagAddInput = ""

	default:
		ch := msg.String()
		if ch == "backspace" {
			if len(m.tagAddInput) > 0 {
				m.tagAddInput = m.tagAddInput[:len(m.tagAddInput)-1]
			}
		} else if len(ch) == 1 && ch >= " " {
			m.tagAddInput += ch
		}
	}
}

// renderPopupOverList renders a styled popup box centered over the list view.
// popupContent is the rendered content inside the box; popupWidth is the desired box width.
func (m *SearchTUIModel) renderPopupOverList(popupContent string, popupWidth int) string {
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.styles.Theme.Primary).
		BorderBackground(m.styles.Theme.Mantle).
		Background(m.styles.Theme.Mantle).
		Padding(1, 2).
		Width(popupWidth).
		Render(popupContent)
	return ui.OverlayPopup(m.styles, m.viewList(), box, m.TermWidth, m.TermHeight)
}

func (m *SearchTUIModel) viewPicker() string {
	var popup strings.Builder
	providerMenu := m.pickerAction == "provider"
	width := m.TermWidth
	if width <= 0 {
		width = 80
	}
	popup.WriteString(m.styles.Title.Render(shared.TruncateText(m.pickerTitle, width)) + "\n\n")
	if providerMenu && len(m.pickerItems) == 0 {
		popup.WriteString(m.styles.Help.Render("No searchable providers available.") + "\n")
	}

	hints := []string{tui.Hint(tui.SearchSubKeys.Up, "navigate"), tui.Hint(tui.SearchSubKeys.Enter, "select")}
	if m.pickerAction == "tags" {
		hints = append(hints, "a add", "d delete")
	}
	back := "cancel"
	if providerMenu {
		back = "back"
	}
	hints = append(hints, tui.Hint(tui.SearchSubKeys.Back, back))
	footer := shared.RenderViewFooter(m.styles, width, tui.JoinHints(hints...))
	visible := max(m.TermHeight-9, 1)
	if providerMenu {
		visible = shared.VisibleRows(m.TermHeight, footer)
	}
	first := max(m.pickerCursor-visible+1, 0)
	for i := first; i < min(first+visible, len(m.pickerItems)); i++ {
		item := m.pickerItems[i]
		prefix := "  "
		if i == m.pickerCursor {
			prefix = "\u25b8 " // ▸
		}
		line := prefix + item
		if providerMenu {
			line = shared.TruncateText(line, width)
		}
		if i == m.pickerCursor {
			popup.WriteString(m.styles.Selected.Render(line) + "\n")
		} else {
			popup.WriteString(m.styles.Normal.Render(line) + "\n")
		}
	}

	if providerMenu {
		return m.padToBottom(popup.String(), footer)
	}
	popup.WriteString("\n" + m.styles.Help.Render(tui.JoinHints(hints...)))

	// Calculate popup Width: widest line + padding, clamped to terminal
	maxLineWidth := lipgloss.Width(m.pickerTitle) + 4
	for _, item := range m.pickerItems {
		w := lipgloss.Width(item) + 4 // prefix + padding
		if w > maxLineWidth {
			maxLineWidth = w
		}
	}
	popupWidth := max(
		// border + generous inner padding
		maxLineWidth+16, 40)
	if popupWidth > m.TermWidth-4 && m.TermWidth > 10 {
		popupWidth = m.TermWidth - 4
	}

	return m.renderPopupOverList(popup.String(), popupWidth)
}

// viewTagAdd renders the add-tag text input popup over the list view.
func (m *SearchTUIModel) viewTagAdd() string {
	var popup strings.Builder
	popup.WriteString(m.styles.Title.Render("Add Tag Filter") + "\n\n")
	popup.WriteString(" " + m.styles.DetailKey.Render("Tag:") + " " + m.tagAddInput + "█\n")
	popup.WriteString("\n" + m.styles.Help.Render(tui.JoinHints(
		tui.Hint(tui.SearchSubKeys.Enter, "add"),
		tui.Hint(tui.SearchSubKeys.Back, "cancel"),
	)))

	popupWidth := 40
	if m.TermWidth > 50 {
		popupWidth = 44
	}

	return m.renderPopupOverList(popup.String(), popupWidth)
}

// viewDirectDeploy renders the direct deploy overlay popup.
func (m *SearchTUIModel) viewDirectDeploy() string {
	var popup strings.Builder

	cfg := m.getProviderConfig(m.Provider)
	title, help, action := "Find a checkpoint", "Enter a Hugging Face repository as owner/model.", "inspect"
	if m.manualEntry {
		title, action = "Advanced import for "+cfg.DisplayName, "preview"
		help = "Paste a Hugging Face model link or enter owner/model."
		if cfg.WeightFormat == metadata.FormatGGUF {
			help = "Paste a Hugging Face model or GGUF file link, or enter owner/model."
		}
		help += " This skips the provider catalog. Runtime compatibility is unverified."
	} else if cfg.IsCloud {
		title, help, action = "Register with "+cfg.DisplayName, "Enter the exact model or deployment ID from your provider.", "register"
	} else if m.Provider == constants.RepoOllama {
		title, help = "Find an Ollama version", "Enter a local model and optional version tag, for example llama3:8b."
	}
	popupWidth := 60
	if m.TermWidth > 80 {
		popupWidth = 70
	}
	popupWidth = min(popupWidth, max(m.TermWidth-6, 1))
	contentWidth := max(popupWidth-6, 1)
	popup.WriteString(m.styles.Title.Render(title) + "\n\n")
	popup.WriteString(m.styles.Help.Render(shared.WrapText(help, contentWidth)) + "\n\n")

	// Input field with cursor
	input := m.directPullInput
	cursorChar := m.styles.Accent.Render("█")
	popup.WriteString(shared.WrapIndent(input+cursorChar, "  ", contentWidth) + "\n\n")

	// Error or loading state
	if m.directPullLoading {
		popup.WriteString(m.styles.Help.Render("  Validating model...") + "\n\n")
	} else if m.directPullError != "" {
		popup.WriteString(m.styles.Error.Render(shared.WrapIndent("✗ "+m.directPullError, "  ", contentWidth)) + "\n\n")
	}

	// Footer hints
	popup.WriteString(m.styles.Help.Render("  Enter "+action+"  Esc cancel") + "\n")

	return m.renderPopupOverList(popup.String(), popupWidth)
}
