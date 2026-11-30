package search

import (
	"fmt"
	"strings"

	"github.com/stperic/zzrouter/internal/cli/clientcli/shared"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui"

	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/glamour/v2/styles"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/ui"
)

// View implements tea.Model for standalone use.
func (m *SearchTUIModel) View() tea.View {
	titleBar := shared.RenderTitleBar(m.styles, m.TermWidth)
	v := shared.NewAltScreenView(titleBar+"\n"+m.ViewContent(), m.styles.Theme)
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

// selectedModelName returns the selected model's name, or "model" as a fallback.
func (m *SearchTUIModel) selectedModelName() string {
	if m.selectedItem != nil {
		return m.selectedItem.Name
	}
	return "model"
}

// breadcrumb returns navigation segments for the breadcrumb bar.
func (m *SearchTUIModel) Breadcrumb() []string {
	if m.connectionEditor != nil {
		return []string{"Discover", m.getProviderConfig(m.Provider).DisplayName, "Connection"}
	}
	if m.Provider == "" {
		return []string{"Discover", "Choose provider"}
	}
	cfg := m.getProviderConfig(m.Provider)
	prov := cfg.DisplayName

	switch m.State {
	case StateDetail, statePulling:
		return []string{"Discover", prov, m.selectedModelName()}
	case stateVariantSelect:
		return []string{"Discover", prov, m.selectedModelName(), "Versions"}
	case stateNodeSelect:
		return []string{"Discover", prov, m.selectedModelName(), "Select Node"}
	case stateDirectPull:
		if m.manualEntry {
			return []string{"Discover", prov, "Advanced import"}
		}
		if cfg.IsCloud {
			return []string{"Discover", prov, "Register by ID"}
		}
		return []string{"Discover", prov, "Direct Deploy"}
	default:
		return []string{"Discover", prov}
	}
}

// viewContent returns the view body without the title bar.
// The parent TUI renders the shared title bar and breadcrumb; this just returns the child content.
func (m *SearchTUIModel) ViewContent() string {
	if m.connectionEditor != nil {
		return m.connectionEditor.ConnectionContent(m.TermWidth, m.TermHeight)
	}
	content := m.viewContentInner()
	if m.errorPopup != nil {
		// Overlay covers the child content area. termHeight is already the
		// child area in embedded mode; in standalone it excludes the title
		// bar, which is fine — we overlay only the child content.
		h := m.TermHeight
		if h <= 0 {
			h = 24
		}
		content = ui.RenderAndOverlayPopup(m.styles, content, m.TermWidth, h, *m.errorPopup)
	}
	return content
}

func (m *SearchTUIModel) viewContentInner() string {
	switch m.State {
	case StateLoading:
		return m.viewLoading()
	case StateList:
		return m.viewList()
	case stateVariantSelect:
		return m.viewVariantSelect()
	case StateDetail:
		return m.viewDetail()
	case statePulling:
		return m.viewDeploying()
	case stateNodeSelect:
		return m.viewNodeSelect()
	case statePickerOverlay:
		return m.viewPickerOverlay()
	case stateTagAdd:
		return m.viewTagAdd()
	case stateDirectPull:
		return m.viewDirectDeploy()
	}
	return ""
}

// prerenderDescription renders the model description with glamour once (cached).
func (m *SearchTUIModel) prerenderDescription() string {
	if m.selectedItem == nil || m.selectedItem.Description == "" {
		return ""
	}

	descContent := m.selectedItem.Description
	if len(descContent) > 10000 {
		descContent = descContent[:10000] + "\n\n..."
	}

	wrapWidth := max(m.TermWidth-4, 40)

	mdStyle := styles.DarkStyleConfig
	noMargin := uint(0)
	mdStyle.Document.Margin = &noMargin
	mdStyle.Document.BlockPrefix = ""
	mdStyle.Document.BlockSuffix = ""
	mdStyle.CodeBlock.Margin = &noMargin
	renderer, err := glamour.NewTermRenderer(
		glamour.WithStyles(mdStyle),
		glamour.WithWordWrap(wrapWidth),
		glamour.WithEmoji(),
	)
	var rendered string
	if err == nil {
		rendered, err = renderer.Render(descContent)
	}
	if err != nil || strings.TrimSpace(rendered) == "" {
		// Fallback to plain text
		desc := renderHTMLForTerminal(descContent)
		if len(desc) > 10000 {
			desc = desc[:10000] + "..."
		}
		return desc
	}
	return strings.TrimRight(rendered, "\n")
}

// viewLoading renders loading state
func (m *SearchTUIModel) viewLoading() string {
	message := "Loading discovery providers..."
	hints := "^P providers  Esc cancel"
	if m.Provider != "" && len(m.providerKeys) > 0 {
		cfg := m.getProviderConfig(m.Provider)
		message = "Searching " + cfg.DisplayName + "..."
		if cfg.ManualHuggingFace {
			hints = tui.Hint(tui.SearchKeys.AdvancedImport, "Advanced import") + "  " + hints
		}
	}
	return m.padToBottom(m.styles.Title.Render(message)+"\n", shared.RenderViewFooter(m.styles, m.TermWidth, hints))
}

// viewList renders the results list
func (m *SearchTUIModel) viewList() string { //nolint:gocyclo,cyclop // The explicit key, message and rendering cases keep the view flow together.
	if m.State == statePickerOverlay && m.Provider == "" {
		return ""
	}
	var b strings.Builder
	cfg := m.getProviderConfig(m.Provider)

	// Error state — show error but keep footer so user can use Ctrl+D for direct deploy
	if m.err != nil {
		b.WriteString(" " + m.styles.Error.Render("✗ "+m.err.Error()) + "\n")
		if m.needsProviders() {
			return m.padToBottom(b.String(), shared.RenderViewFooter(m.styles, m.TermWidth, "Enter reload discovery providers  Esc back"))
		} else if cfg.ManualHuggingFace {
			b.WriteString(" " + m.styles.Help.Render("Use ^A to import a Hugging Face model link or ID.") + "\n")
		} else if m.Provider == constants.RepoOllama || m.Provider == constants.RepoHuggingFace || cfg.Registry == constants.RepoHuggingFace {
			b.WriteString(" " + m.styles.Help.Render("Use ^D to deploy a model by name directly.") + "\n")
		}
		return m.padToBottom(b.String(), m.renderFooter(""))
	}
	if m.Provider == "" {
		return m.styles.Help.Render(" Press Enter to choose an inference provider.")
	}
	if cfg.unavailable() {
		return m.viewUnavailableProvider(cfg)
	}

	// Empty results — show message but keep TUI alive
	if len(m.results) == 0 {
		if m.filterPending {
			b.WriteString(m.styles.Help.Render(" Searching for matching models...") + "\n")
		} else if m.nextPage != (discoveryPage{}) {
			b.WriteString(m.styles.Help.Render(" No matches on this page. Press PgDn for the next page.") + "\n")
		} else {
			b.WriteString(m.styles.Help.Render(" No models found matching your search.") + "\n")
		}
		return m.padToBottom(b.String(), m.renderFooter(""))
	}

	// Determine metric column header based on sort
	metricHeader := "DOWNLOADS"
	switch m.sortBy {
	case "likes":
		metricHeader = "LIKES"
	case "createdAt", "created":
		metricHeader = "CREATED"
	}

	// Column layout per provider (driven by registry, not hardcoded names)
	isOllama := m.Provider == constants.RepoOllama
	isHuggingFace := m.Provider == constants.RepoHuggingFace || cfg.Registry == constants.RepoHuggingFace
	isCloud := cfg.IsCloud

	vis := m.listPageSize()

	tableWidth := max(m.TermWidth, 1)

	var headers []string
	if isCloud {
		headers = []string{"MODEL NAME", "CONTEXT", "PRICE", "ADDED"}
	} else if cfg.Registry == constants.RepoHuggingFace {
		headers = []string{"REPOSITORY", "RUNTIME", "FORMAT", "SIZE"}
	} else if isHuggingFace {
		headers = []string{"MODEL NAME", "SIZE", "TREND", "DOWNLOADS", "LIKES", "UPDATED"}
	} else if isOllama {
		headers = []string{"MODEL NAME", "SIZE", "DOWNLOADS", "UPDATED"}
	} else {
		headers = []string{"MODEL NAME", metricHeader}
	}

	// Pre-build all rows for stable column sizing across pages
	allRowStrs := make([][]string, len(m.results))
	for i, result := range m.results {
		modelName := result.Name
		if result.VariantCount > 0 {
			modelName += fmt.Sprintf(" [%d]", result.VariantCount)
		}

		metricDisplay := shared.FormatSearchDownloads(result.Downloads)
		switch m.sortBy {
		case "likes":
			metricDisplay = shared.FormatSearchDownloads(result.Likes)
		case "createdAt", "created":
			metricDisplay = result.CreatedAt
			if len(metricDisplay) > 10 {
				metricDisplay = metricDisplay[:10]
			}
		}

		if isCloud {
			ctxDisplay := result.ContextWindow
			if ctxDisplay == "" {
				ctxDisplay = shared.EmptyValue
			}
			priceDisp := shared.FormatCloudPrice(result.PricePrompt, result.PriceComplete)
			addedDisplay := shared.EmptyValue
			if result.CreatedAt != "" {
				addedDisplay = FormatRelativeTimeFromISO(result.CreatedAt)
			}
			allRowStrs[i] = []string{modelName, ctxDisplay, priceDisp, addedDisplay}
		} else if c := result.Compatibility; cfg.Registry == constants.RepoHuggingFace && c != nil {
			allRowStrs[i] = []string{result.APIName(), c.Runtime + " " + c.Version, c.Format, result.SizeDisplay}
		} else if isHuggingFace {
			sizeDisplay := result.SizeDisplay
			if sizeDisplay == "" {
				sizeDisplay = "*"
			}
			trendDisplay := shared.EmptyValue
			if result.TrendingScore > 0 {
				trendDisplay = fmt.Sprintf("%.0f", result.TrendingScore)
			}
			downloadsDisplay := shared.FormatSearchDownloads(result.Downloads)
			likesDisplay := shared.FormatSearchDownloads(result.Likes)
			updatedDisplay := result.ModifiedAt
			if updatedDisplay == "" {
				updatedDisplay = result.CreatedAt
			}
			if result.Provider == constants.RepoHuggingFace {
				updatedDisplay = FormatRelativeTimeFromISO(updatedDisplay)
			}
			if updatedDisplay == "" {
				updatedDisplay = shared.EmptyValue
			}
			if result.Provider != constants.RepoHuggingFace {
				likesDisplay = shared.EmptyValue
			}
			allRowStrs[i] = []string{modelName, sizeDisplay, trendDisplay, downloadsDisplay, likesDisplay, updatedDisplay}
		} else if isOllama {
			sizeDisplay := result.SizeDisplay
			if sizeDisplay == "" {
				sizeDisplay = "*"
			}
			downloadsDisplay := shared.FormatSearchDownloads(result.Downloads)
			updatedDisplay := result.ModifiedAt
			if updatedDisplay == "" {
				updatedDisplay = shared.EmptyValue
			}
			allRowStrs[i] = []string{modelName, sizeDisplay, downloadsDisplay, updatedDisplay}
		} else {
			allRowStrs[i] = []string{modelName, metricDisplay}
		}
	}

	start, end := shared.TableSliceBounds(m.listOffset, vis, len(m.results))

	t := shared.NewScrollTable(shared.ScrollTableConfig{
		Headers:   headers,
		Width:     tableWidth,
		Vis:       vis,
		Cursor:    m.cursor,
		Offset:    m.listOffset,
		Styles:    m.styles,
		StatusCol: -1,
		AllRows:   allRowStrs,
	})

	for _, row := range allRowStrs[start:end] {
		t.Row(row...)
	}

	b.WriteString(t.Render() + "\n")

	visEnd := end
	pageInfo := fmt.Sprintf("Showing %d-%d of %d", start+1, visEnd, len(m.results))
	if m.nextPage != (discoveryPage{}) {
		pageInfo += " | PgDn for more"
	}

	sortName := m.sortBy
	if sortName == "" {
		sortName = cfg.defaultSort()
	}
	pageInfo += " | Sort: " + sortName

	if cfg.HasTags {
		if len(m.tagFilter) > 0 {
			pageInfo += " | Tags: " + strings.Join(m.tagFilter, ",")
		} else {
			pageInfo += " | Tags: all"
		}
	}

	// Show size legend if any sizes are missing
	if isHuggingFace || isOllama {
		hasMissing := false
		for _, r := range m.results {
			if r.SizeDisplay == "" {
				hasMissing = true
				break
			}
		}
		if hasMissing {
			pageInfo += " | * click model to see size"
		}
	}

	return m.padToBottom(b.String(), m.renderFooter(pageInfo))
}

// renderFooter builds the fixed footer:
// ─── separator ───
// Search (100)  Page 1/5 | Showing 1-22 of 100 results
// ─── separator ───
// 🔍 Type to filter ...
// ─── separator ───
// ↑/↓ navigate  PgUp/Dn page  Enter details ...
func (m *SearchTUIModel) renderFooter(pageInfo string) string {
	var f strings.Builder
	w := m.TermWidth
	if w <= 0 {
		w = 80
	}
	sep := shared.Hrule(m.styles, w) + "\n"
	cfg := m.getProviderConfig(m.Provider)

	// Separator + status info
	f.WriteString(sep)
	left := " Search"
	if len(m.results) > 0 && pageInfo != "" {
		left = " " + pageInfo
	}
	if cfg.ManualHuggingFace {
		left = " " + tui.Hint(tui.SearchKeys.AdvancedImport, "Advanced import") + "   " + strings.TrimSpace(left)
	}
	f.WriteString(m.styles.HintsBar.Render(shared.TruncateText(left, w)) + "\n")

	// Separator + filter bar with blinking cursor
	f.WriteString(sep)
	cur := m.filterCursor.View()
	if m.inlineFilter == "" {
		f.WriteString(fmt.Sprintf(" %s%s\n", cur, m.styles.Help.Render("Type to filter (use ~prefix for broad search)...")))
	} else {
		f.WriteString(fmt.Sprintf(" %s%s\n", m.inlineFilter, cur))
	}

	// Shared footer: separator + hints (hide tags for providers that don't support them)
	hints := tui.SearchKeys.ListHintsString(cfg.HasTags, cfg.directAction(m.Provider))
	f.WriteString(shared.RenderViewFooter(m.styles, w, hints))
	f.WriteString("\n")

	return f.String()
}

// padToBottom takes content and footer strings and pads the content area
// so the footer is always pinned to the bottom of the terminal.
func (m *SearchTUIModel) padToBottom(content, footer string) string {
	if m.TermHeight <= 0 {
		return content + footer
	}

	contentLines := strings.Count(content, "\n")
	footerLines := strings.Count(footer, "\n")
	totalLines := contentLines + footerLines

	// termHeight rows need termHeight-1 newlines (H lines separated by H-1 newlines).
	target := m.TermHeight - 1
	if totalLines < target {
		padding := target - totalLines
		content += strings.Repeat("\n", padding)
	}

	return content + footer
}

func (m *SearchTUIModel) addWeightFields(addField func(string, string)) {
	selection := m.selectedItem.weights()
	if v := m.selectedVariant; v != nil {
		if selection != nil || m.selectedItem.Provider == constants.RepoOllama {
			addField("Variant", v.Filename)
		} else {
			addField("Variant", fmt.Sprintf("%s (%s)", v.QuantMethod, v.SizeDisplay))
		}
		if v.Architecture != "" {
			addField("Architecture", v.Architecture)
		}
		if v.IsMLX {
			addField("Ollama runtime", "MLX")
		}
	}
	if selection != nil {
		addField("Provider", selection.Engine)
		addField("Registry", m.selectedItem.Provider)
		if m.selectedItem.ManualSelection != nil {
			addField("Advanced import", "Runtime compatibility is unverified.")
		}
		addField("Runtime", strings.TrimSpace(selection.Runtime+" "+selection.Version))
		if selection.RequiredFeature != "" {
			addField("Feature enabled for this download", selection.RequiredFeature)
		}
		addField("Format", selection.Format)
		addField("Revision", selection.Revision)
		if selection.Format != metadata.FormatGGUF {
			addField("Download", "Whole checkpoint")
			if m.selectedItem.ManualSelection != nil && selection.Architecture != "" {
				addField("Architecture", selection.Architecture)
			}
		}
		if selection.Engine == constants.AppVLLM {
			addField("Launch parameters", "Uses the configured vLLM settings.")
		}
	} else {
		addField("Provider", m.selectedItem.Provider)
	}
}

func (m *SearchTUIModel) addCatalogFields(cfg searchProviderConfig, addField func(string, string)) {
	if cfg.IsCloud {
		if !cfg.Enabled {
			addField("Inference", "Enable "+m.selectedItem.Provider+" in Providers to use this model.")
		}
		if m.selectedItem.ContextWindow != "" {
			addField("Context", m.selectedItem.ContextWindow)
		}
		if m.selectedItem.PriceDisplay != "" {
			addField("Price (in/out, per M)", m.selectedItem.PriceDisplay)
		}
		if m.selectedItem.CreatedAt != "" {
			addField("Added", FormatRelativeTimeFromISO(m.selectedItem.CreatedAt))
		}
	} else {
		if m.selectedItem.ManualSelection == nil {
			addField("Downloads", shared.FormatSearchDownloads(m.selectedItem.Downloads))
		}
		if m.selectedItem.ModifiedAt != "" {
			addField("Updated", m.selectedItem.ModifiedAt)
		}
		sizeToShow := m.selectedItem.SizeDisplay
		if m.selectedVariant != nil && m.selectedVariant.SizeDisplay != "" && m.selectedVariant.SizeDisplay != shared.EmptyValue {
			sizeToShow = m.selectedVariant.SizeDisplay
		}
		if sizeToShow != "" && sizeToShow != shared.EmptyValue {
			label := "Size"
			if selection := m.selectedItem.ManualSelection; selection != nil && selection.Format != metadata.FormatGGUF {
				label = "Repository size"
			}
			addField(label, sizeToShow)
		}
		if m.selectedItem.ContextWindow != "" {
			addField("Context", m.selectedItem.ContextWindow)
		}
	}

}

// viewDetail renders the model detail view with scrolling support
func (m *SearchTUIModel) viewDetail() string {
	if m.selectedItem == nil {
		return ""
	}

	cfg := m.getProviderConfig(m.selectedItem.Provider)
	isCloud := cfg.IsCloud

	// Build content lines
	var lines []string
	// Values wider than the remaining space wrap into the value column
	// rather than running off the right edge.
	addField := func(key, value string) {
		rendered := m.styles.DetailKey.Render(key + ":")
		col := 1 + lipgloss.Width(rendered) + 1
		wrapped := strings.Split(shared.WrapText(value, m.TermWidth-col), "\n")
		lines = append(lines, fmt.Sprintf(" %s %s", rendered, m.styles.DetailValue.Render(wrapped[0])))
		for _, w := range wrapped[1:] {
			lines = append(lines, strings.Repeat(" ", col)+m.styles.DetailValue.Render(w))
		}
	}

	addField("Model", m.selectedItem.Name)
	if m.selectedItem.APIName() != m.selectedItem.Name {
		addField("Model ID", m.selectedItem.APIName())
	}
	m.addWeightFields(addField)

	m.addCatalogFields(cfg, addField)

	// Build metadata lazily on first render
	if m.selectedItem.Metadata == nil && m.selectedItem.rawData != nil {
		m.selectedItem.Metadata = buildMetadata(m.selectedItem.rawData)
	}
	for _, kv := range m.selectedItem.Metadata {
		addField(kv.Key, kv.Value)
	}

	if m.selectedItem.Description != "" {
		lines = append(lines, fmt.Sprintf(" %s", m.styles.DetailKey.Render("Description:")))

		desc := m.renderedDesc
		if desc == "" {
			// Fallback if cache was not populated
			desc = m.prerenderDescription()
		}

		if desc != "" {
			for dl := range strings.SplitSeq(desc, "\n") {
				lines = append(lines, " "+dl)
			}
		}
	}

	if !isCloud && len(m.selectedItem.Tags) > 0 {
		tags := strings.Join(m.selectedItem.Tags[:min(5, len(m.selectedItem.Tags))], ", ")
		addField("Tags", tags)
	}

	if url := m.selectedItem.URL; url != "" {
		addField("URL", url)
	}

	if m.PullStatus == "" {
		lines = append(lines, "")
		prompt := "Press P to deploy this model"
		if isCloud {
			prompt = "Press P to register this model"
		} else if m.selectedItem.ManualSelection != nil {
			prompt = "Press P to choose download nodes"
		}
		lines = append(lines, " "+ui.Shimmer(prompt, m.shimmerFrame, "#d4a574"))
	}

	if m.PullStatus != "" {
		style := m.styles.Help
		if strings.HasPrefix(m.PullStatus, "✓") {
			style = m.styles.Success
		} else if strings.HasPrefix(m.PullStatus, "✗") {
			style = m.styles.Error
		}
		status := shared.WrapIndent(m.PullStatus, " ", m.TermWidth)
		lines = append(strings.Split(style.Render(status), "\n"), lines...)
	}

	// Build footer and render with scroll
	action := "deploy"
	if isCloud {
		action = "register"
	} else if m.selectedItem.ManualSelection != nil {
		action = "choose nodes"
	}
	footer := shared.RenderViewFooter(m.styles, m.TermWidth, tui.SearchKeys.DetailHintsString(action, m.embedded)) + "\n"
	result, scroll := shared.RenderDetailView(m.styles, lines, m.detailScroll, m.TermHeight, footer, "", 0)
	m.detailScroll = scroll
	return result
}

// viewVariantSelect renders variant selection view
func (m *SearchTUIModel) viewVariantSelect() string {
	var b strings.Builder

	isOllama := m.selectedItem != nil && m.selectedItem.Provider == constants.RepoOllama

	vis := m.variantPageSize()

	vtWidth := max(m.TermWidth, 1)

	var vtHeaders []string
	if isOllama {
		vtHeaders = []string{"NAME", "SIZE", "CONTEXT", "INPUT"}
	} else {
		vtHeaders = []string{"GGUF FILE", "ARCHITECTURE", "QUANT", "SIZE"}
	}

	vtStart, vtEnd := shared.TableSliceBounds(m.variantOffset, vis, len(m.variants))

	vt := shared.NewScrollTable(shared.ScrollTableConfig{
		Headers:   vtHeaders,
		Width:     vtWidth,
		Vis:       vis,
		Cursor:    m.variantCursor,
		Offset:    m.variantOffset,
		Styles:    m.styles,
		StatusCol: -1,
	})

	for _, variant := range m.variants[vtStart:vtEnd] {
		if isOllama {
			info := variant.Description
			if variant.IsMLX {
				info = strings.TrimSpace(info + " MLX")
			}
			vt.Row(variant.Filename, variant.SizeDisplay, variant.QuantMethod, info)
		} else {
			vt.Row(variant.Filename, variant.Architecture, variant.QuantMethod, variant.SizeDisplay)
		}
	}

	b.WriteString(vt.Render() + "\n")

	vsort := m.variantSort
	if vsort == "" {
		vsort = "recommended"
	}
	status := shared.TableStatus("Variants", len(m.variants), m.variantOffset, vis) + " | Sort: " + vsort
	hints := tui.JoinHints(
		tui.Hint(tui.SearchKeys.Up, "navigate"),
		tui.Hint(tui.SearchKeys.PageUp, "page"),
		tui.Hint(tui.SearchSubKeys.Enter, "details"),
		tui.Hint(tui.SearchKeys.Sort, "sort"),
		tui.Hint(tui.SearchSubKeys.Back, "back"),
	)

	footer := shared.RenderViewFooterWithStatus(m.styles, m.TermWidth, status, hints) + "\n"
	return m.padToBottom(b.String(), footer)
}

// viewDeploying renders pulling state
func (m *SearchTUIModel) viewDeploying() string {
	modelName := "model"
	if m.selectedItem != nil {
		modelName = m.selectedItem.Name
	}
	return m.styles.Title.Render(fmt.Sprintf("Submitting deployment for '%s'...", modelName)) + "\n\n" +
		shared.WrapText(m.PullStatus, max(m.TermWidth-2, 1)) + "\n"
}

// viewNodeSelect renders the multi-select node picker with resource info.
func (m *SearchTUIModel) nodeHeading() string {
	var b strings.Builder

	// Model info line
	modelName := "model"
	details := ""
	if m.selectedItem != nil {
		modelName = m.selectedItem.Name
		var parts []string
		if m.selectedVariant != nil && m.selectedVariant.Filename != "" {
			parts = append(parts, m.selectedVariant.Filename)
		}
		if m.selectedVariant != nil && m.selectedVariant.SizeDisplay != "" && m.selectedVariant.SizeDisplay != shared.EmptyValue {
			parts = append(parts, m.selectedVariant.SizeDisplay)
		} else if m.selectedItem.SizeDisplay != "" {
			parts = append(parts, m.selectedItem.SizeDisplay)
		}
		if len(m.selectedItem.Tags) > 0 {
			tags := strings.Join(m.selectedItem.Tags[:min(3, len(m.selectedItem.Tags))], ", ")
			parts = append(parts, tags)
		}
		if len(parts) > 0 {
			details = " (" + strings.Join(parts, " | ") + ")"
		}
	}
	b.WriteString(m.styles.Title.Render(shared.WrapText("Deploy model "+modelName+details, max(m.TermWidth-2, 1))) + "\n\n")
	if m.selectedItem != nil && m.selectedItem.ManualSelection != nil {
		selection := m.selectedItem.ManualSelection
		b.WriteString(shared.WrapIndent("Advanced import for "+selection.Engine+". Runtime compatibility is unverified.", " ", m.TermWidth) + "\n\n")
	} else if m.selectedItem != nil && m.selectedItem.Compatibility != nil {
		c := m.selectedItem.Compatibility
		b.WriteString(shared.WrapIndent("Requires "+c.Runtime+" "+c.Version+". The coordinator checks the installed version before download.", " ", m.TermWidth) + "\n\n")
	}
	if m.selectedItem != nil {
		if selection := m.selectedItem.weights(); selection != nil && selection.RequiredFeature != "" {
			b.WriteString(shared.WrapIndent("This download enables "+selection.RequiredFeature+" for this checkpoint.", " ", m.TermWidth) + "\n\n")
		}
	}
	return b.String()
}

func (m *SearchTUIModel) viewNodeSelect() string {
	var b strings.Builder
	b.WriteString(m.nodeHeading())

	if len(m.availableNodes) == 0 {
		b.WriteString(" " + m.styles.Error.Render("No nodes available for download") + "\n")
		b.WriteString("\n" + shared.RenderViewFooter(m.styles, m.TermWidth, "Esc back") + "\n")
		return b.String()
	}

	displayCursor := max(m.hostCursor, 0)
	if displayCursor >= len(m.availableNodes) {
		displayCursor = len(m.availableNodes) - 1
	}

	headers := []string{"NODE", "CAPACITY", "ROLE", "STORAGE", "RAM", "VRAM"}
	compact := m.TermWidth < 70
	if compact {
		headers = []string{"NODE", "CAPACITY"}
	}
	visible := m.nodePageSize()
	start, end := shared.TableSliceBounds(m.hostOffset, visible, len(m.availableNodes))
	t := shared.NewScrollTable(shared.ScrollTableConfig{
		Headers:   headers,
		ColWidths: nil,
		Width:     m.TermWidth,
		Vis:       visible,
		Cursor:    displayCursor,
		Offset:    m.hostOffset,
		Styles:    m.styles,
		StatusCol: -1,
	})

	for _, host := range m.availableNodes[start:end] {
		check := "[ ] "
		if m.selectedNodes[host.name] {
			check = "[x] "
		}

		disk := shared.EmptyValue
		if host.diskTotalGB > 0 {
			disk = fmt.Sprintf("%.0f / %.0f GB", host.diskAvailableGB, host.diskTotalGB)
		}

		ram := shared.EmptyValue
		if host.ramTotalGB > 0 {
			ram = fmt.Sprintf("%.0f / %.0f GB", host.ramAvailableGB, host.ramTotalGB)
		}

		role := host.role
		if role == "" {
			role = shared.EmptyValue
		}

		vram := shared.EmptyValue
		if host.vramTotalGB > 0 {
			vram = fmt.Sprintf("%.0f / %.0f GB [%d]", host.vramAvailableGB, host.vramTotalGB, host.gpuCount)
			if !host.vramAvailableKnown {
				vram = fmt.Sprintf("unknown / %.0f GB", host.vramTotalGB)
			}
		}

		if compact {
			t.Row(check+host.name, host.capacity)
		} else {
			t.Row(check+host.name, host.capacity, role, disk, ram, vram)
		}
	}

	b.WriteString(t.Render() + "\n")
	b.WriteString(shared.WrapIndent("Capacity is advisory. Admission is checked on deploy.", " ", m.TermWidth) + "\n")
	for _, assessment := range m.availableNodes[displayCursor].assessments {
		reason := assessment.Reason
		if reason == "" {
			reason = assessment.UnknownCause
		}
		b.WriteString(shared.WrapIndent(assessment.Provider+": "+reason, " ", m.TermWidth) + "\n")
	}

	selected := 0
	for _, v := range m.selectedNodes {
		if v {
			selected++
		}
	}
	status := fmt.Sprintf("Download targets (%d)  %d selected", len(m.availableNodes), selected)
	if m.PullStatus != "" {
		status = m.PullStatus
	}
	b.WriteString(shared.RenderViewFooterWithStatus(m.styles, m.TermWidth, status, tui.JoinHints(
		tui.Hint(tui.SearchSubKeys.Up, "navigate"),
		tui.Hint(tui.SearchSubKeys.Space, "toggle"),
		tui.Hint(tui.SearchSubKeys.Enter, "deploy"),
		tui.Hint(tui.SearchSubKeys.Back, "back"),
	)))

	return b.String()
}

func (m *SearchTUIModel) nodePageSize() int {
	return max(1, m.TermHeight-11-shared.RenderedHeight(m.nodeHeading()))
}
