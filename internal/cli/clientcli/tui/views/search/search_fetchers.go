package search

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/stperic/zzrouter/internal/cli/clientcli/shared"
	pkgClient "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/ui"
)

const catalogResultLimit = 250

func (m *SearchTUIModel) fetchProviderConfigs() tea.Cmd {
	if !m.active {
		return nil
	}
	if m.providerCancel != nil {
		m.providerCancel()
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.providerCancel = cancel
	m.providerGeneration++
	client := m.client
	stamp := requestStamp{activation: m.activation, generation: m.providerGeneration}
	return func() tea.Msg {
		providers, err := client.GetSearchProviders(ctx)
		keys, configs := parseSearchProviders(providers)
		return providerConfigsLoadedMsg{stamp: stamp, keys: keys, configs: configs, err: err}
	}
}

// searchQuery keeps local view filters out of the upstream registry request.
func (m *SearchTUIModel) searchQuery() metadata.SearchQuery {
	provider := m.Provider
	cfg := m.getProviderConfig(m.Provider)
	sortBy := m.sortBy
	if sortBy == "" && (cfg.IsCloud || provider == constants.RepoOllama) && len(m.providerConfigs[provider].SortOptions) > 0 {
		sortBy = cfg.defaultSort()
	}
	query := metadata.SearchQuery{Query: m.query, Provider: provider, Sort: mapSortToAPI(provider, sortBy, cfg), Order: "desc", Limit: catalogResultLimit, Full: true, Enrich: true}
	if query.Sort == "name" && (cfg.IsCloud || provider == constants.RepoOllama) {
		query.Order = "asc"
	}
	if len(m.tagFilter) > 0 && provider != constants.RepoOllama {
		query.Tags = strings.Join(m.tagFilter, ",")
		query.Logic = m.tagLogic
	}
	if cfg.ClientFilter && !cfg.IsCloud && provider != constants.RepoOllama {
		query.Query = ""
	}
	if cfg.ClientFilter && strings.Contains(m.inlineFilter, "*") {
		// A cloud catalog matches literal substrings. Narrow on one component
		// and apply the complete wildcard to the returned display name and ID.
		parts := strings.Split(strings.TrimSpace(m.inlineFilter), "*")
		query.Query = ""
		for _, part := range parts {
			if len(part) > len(query.Query) {
				query.Query = part
			}
		}
	}
	return query
}

func (m *SearchTUIModel) fetchResults() tea.Cmd {
	m.pendingSort = ""
	m.pageTarget = nil
	m.pages = []catalogWindow{{}}
	m.catalogSort = m.searchQuery().Sort
	return m.fetchPage(discoveryPage{})
}

// A new filter owns its first page immediately. Keep typing available while
// the registry searches, and keep rows from the previous query out of reach.
func (m *SearchTUIModel) applyInlineFilter(debounce bool) tea.Cmd {
	m.query = metadata.ModelNameSearchTerm(m.inlineFilter)
	m.cursor, m.listOffset = 0, 0
	m.pages, m.nextPage, m.err, m.searchWarning = nil, discoveryPage{}, nil, ""
	cfg := m.getProviderConfig(m.Provider)
	if cfg.ClientFilter && len(m.allResults) > 0 {
		m.invalidateSearch()
		m.invalidateSelection()
		m.filterPending = false
		m.results = filterResultsByName(m.allResults, m.inlineFilter)
		sortBy := m.sortBy
		if sortBy == "" {
			sortBy = cfg.defaultSort()
		}
		if cfg.sortsLocally(m.Provider, sortBy) {
			m.results = applyClientSort(m.results, sortBy)
		}
		return nil
	}
	m.results, m.filterPending = nil, true
	if debounce {
		return m.scheduleDebounceSearch()
	}
	return m.fetchResults()
}

func (m *SearchTUIModel) fetchPage(position discoveryPage) tea.Cmd {
	if !m.active || m.NavigationBlocked() || m.Provider == "" {
		return nil
	}
	m.invalidateSearch()
	m.invalidateSelection()
	stamp := requestStamp{activation: m.activation, generation: m.searchGeneration}
	query := m.searchQuery()
	query.Cursor, query.Offset = position.cursor, position.offset
	if m.pendingSort == "" && m.pageTarget == nil {
		m.nextPage = discoveryPage{}
	}
	client, filter := m.client, m.inlineFilter
	cfg := m.getProviderConfig(m.Provider)
	engineSearch := cfg.Registry == constants.RepoHuggingFace
	var viewportRows int
	if engineSearch {
		viewportRows = m.resolveCatalogWindow(position, m.listPageSize()).rows
		if m.pendingSort != "" {
			query.Sort = mapSortToAPI(m.Provider, m.pendingSort, cfg)
		} else {
			query.Sort = m.catalogSort
		}
		query.Limit = min(viewportRows, metadata.MaxVerifiedSearchPageSize)
		if filter != "" && !isBroadSearch(filter) {
			query.Query, query.NamePattern = "", filter
		}
	}
	if engineSearch || isBroadSearch(filter) {
		filter = ""
	}
	tags, logic := slices.Clone(m.tagFilter), m.tagLogic
	ctx, cancel := context.WithCancel(m.ctx)
	m.searchCancel = cancel
	return func() tea.Msg {
		defer cancel()
		reply := searchCompleteMsg{stamp: stamp, filter: filter, viewportRows: viewportRows}
		page, err := client.SearchModels(ctx, query)
		if err != nil {
			reply.err = err
			return reply
		}
		for _, result := range page.Results {
			d := result.Discovery
			if engineSearch {
				if pkgClient.CheckDiscoverySelection(d, query.Provider, d.APIID, "", nil) != nil {
					continue
				}
			} else if d.Provider != query.Provider || cfg.IsCloud && !d.IsCloud {
				continue
			}
			if d.Provider == constants.RepoOllama && !matchesOllamaViewTags(d.HasCloud, tags, logic) {
				continue
			}
			reply.results = append(reply.results, presentationResult(result))
		}
		if page.Warning != nil {
			reply.warning = page.Warning.Detail
		}
		reply.partialCatalog = query.Query != "" || query.NamePattern != "" || position != (discoveryPage{}) || page.Pagination.HasNext
		reply.nextPage = continuation(page.Pagination, query)
		return reply
	}
}

func (m *SearchTUIModel) resolveCatalogWindow(position discoveryPage, viewportRows int) catalogWindow {
	pages := m.pages
	if m.pageTarget != nil {
		pages = m.pageTarget.pages
	}
	if n := len(pages); m.pendingSort == "" && n > 0 && pages[n-1].start == position {
		window := &pages[n-1]
		if window.rows == 0 {
			window.rows = viewportRows
		}
		return *window
	}
	return catalogWindow{start: position, rows: viewportRows}
}

func continuation(page metadata.SearchPagination, query metadata.SearchQuery) discoveryPage {
	if !page.HasNext {
		return discoveryPage{}
	}
	if page.Cursor != nil && page.Cursor.Next != query.Cursor {
		return discoveryPage{cursor: page.Cursor.Next}
	}
	if page.Cursor == nil && page.Limit > 0 && page.Offset+page.Limit > query.Offset {
		return discoveryPage{offset: page.Offset + page.Limit}
	}
	return discoveryPage{}
}

// matchesOllamaViewTags applies the cloud badge picker to the displayed catalog.
func matchesOllamaViewTags(hasCloud bool, tags []string, logic string) bool {
	if len(tags) == 0 {
		return true
	}
	matches := 0
	for _, tag := range tags {
		if strings.EqualFold(tag, "cloud") && hasCloud || strings.EqualFold(tag, "local") && !hasCloud {
			matches++
		}
	}
	if strings.EqualFold(logic, "OR") {
		return matches > 0
	}
	return matches == len(tags)
}

func presentationResult(result metadata.DiscoveryResult) searchResult {
	d := result.Discovery
	row := searchResult{Provider: d.Provider, Name: d.DisplayName, RawID: d.APIID, Description: d.Description, Downloads: d.Downloads, Likes: d.Likes, CreatedAt: d.CreatedAt, ModifiedAt: d.ModifiedAt, Tags: slices.Clone(d.Tags), SizeBytes: d.SizeBytes, URL: d.URL, VariantCount: d.VariantCount, ContextLength: d.ContextLength, TrendingScore: d.TrendingScore, HasCloud: d.HasCloud, rawData: result.Native}
	row.Metadata = buildMetadata(result.Native)
	row.Compatibility = d.Compatibility
	if d.ParameterCount > 0 {
		row.Metadata = mergeMetadata(row.Metadata, []KeyValue{{Key: "Parameters", Value: strconv.FormatInt(d.ParameterCount, 10)}})
	}
	if d.SizeBytes > 0 {
		row.SizeDisplay = shared.FormatSize(d.SizeBytes)
	}
	if d.ContextLength > 0 {
		row.ContextWindow = shared.FormatContextWindow(d.ContextLength)
	}
	row.PricePrompt, _ = strconv.ParseFloat(d.PricePrompt, 64)
	row.PriceComplete, _ = strconv.ParseFloat(d.PriceComplete, 64)
	if row.PricePrompt > 0 || row.PriceComplete > 0 {
		row.PriceDisplay = shared.FormatCloudPrice(row.PricePrompt, row.PriceComplete)
	}
	return row
}

func (m *SearchTUIModel) loadVariants() tea.Cmd {
	if !m.active || m.selectedItem == nil {
		return nil
	}
	ctx, stamp := m.beginSelection(m.selectionIdentity())
	client, model, registry, provider := m.client, m.selectedItem.APIName(), m.selectedItem.Provider, m.selectedProvider
	compatibility := m.selectedItem.Compatibility
	return func() tea.Msg {
		reply := variantsLoadedMsg{stamp: stamp}
		switch registry {
		case constants.RepoOllama:
			family, requestedTag, _ := strings.Cut(model, ":")
			tags, err := client.GetOllamaTags(ctx, family)
			if err != nil {
				reply.err = err
				return reply
			}
			for i, tag := range tags.Tags {
				if requestedTag != "" && tag.Name != requestedTag {
					continue
				}
				if tag.IsCloud {
					reply.hosted = true
					continue
				}
				reply.variants = append(reply.variants, ModelVariant{Filename: tag.Name, SizeDisplay: tag.Size, QuantMethod: tag.Context, Description: tag.Input, IsMLX: tag.IsMLX, CatalogOrder: i})
			}
			if len(reply.variants) == 0 {
				reply.err = fmt.Errorf("the library returned no local version tags for %s", model)
				if reply.hosted {
					reply.err = fmt.Errorf("%s has hosted versions. Choose Ollama Cloud in Discover", model)
				}
			}
		case constants.RepoHuggingFace:
			var variants *metadata.HuggingFaceVariantsResponse
			var err error
			if compatibility != nil {
				if compatibility.Format != metadata.FormatGGUF {
					return reply
				}
				variants, err = client.GetDiscoveryVariants(ctx, model, compatibility.Engine, compatibility.Revision)
			} else {
				variants, err = client.GetHuggingFaceVariants(ctx, model, provider)
			}
			if err != nil {
				reply.err = err
				return reply
			}
			if compatibility != nil && !pkgClient.SameDiscoveryWeights(variants.Compatibility, compatibility) {
				reply.err = fmt.Errorf("the coordinator could not confirm these weights for %s", compatibility.Engine)
				return reply
			}
			reply.features, reply.variants = variants.Features, presentGGUFVariants(variants)
			if compatibility != nil && len(reply.variants) == 0 {
				reply.err = fmt.Errorf("no compatible GGUF files were confirmed for %s", compatibility.Engine)
			}
		}
		return reply
	}
}

func presentGGUFVariants(response *metadata.HuggingFaceVariantsResponse) []ModelVariant {
	var variants []ModelVariant
	for i, v := range response.Variants {
		architecture := response.Architecture
		if response.Compatibility != nil || response.ManualSelection != nil {
			architecture = v.Architecture
		}
		description := v.RecommendationReason
		if v.Shards > 1 {
			description = fmt.Sprintf("%d shards. %s", v.Shards, description)
		}
		variants = append(variants, ModelVariant{Architecture: architecture, Filename: v.File, Size: v.SizeBytes, SizeDisplay: v.SizeHuman, QuantMethod: v.Quantization, Description: description, Recommended: v.Recommended, Shards: v.Shards, CatalogOrder: i})
	}
	sortVariants(variants)
	return variants
}

func (m *SearchTUIModel) previewManualImport(reference string) tea.Cmd {
	ctx, stamp := m.beginSelection(m.Provider + "\x00" + reference)
	m.directPullLoading = true
	client, engine, format := m.client, m.Provider, m.getProviderConfig(m.Provider).WeightFormat
	return func() tea.Msg {
		response, err := client.GetManualHuggingFaceVariants(ctx, reference, engine, "")
		if err != nil {
			return variantsLoadedMsg{stamp: stamp, err: err}
		}
		if format != "" && response.ManualSelection.Format != format {
			return variantsLoadedMsg{stamp: stamp, err: fmt.Errorf("the selected weights do not use the %s format expected by %s", format, engine)}
		}
		item := &searchResult{Provider: constants.RepoHuggingFace, RawID: response.ModelID, Name: response.ModelID, ManualSelection: response.ManualSelection}
		if response.ManualSelection.Format != metadata.FormatGGUF && response.TotalSizeBytes > 0 {
			item.SizeBytes, item.SizeDisplay = response.TotalSizeBytes, shared.FormatSize(response.TotalSizeBytes)
		}
		return variantsLoadedMsg{stamp: stamp, manualItem: item, features: response.Features, variants: presentGGUFVariants(response)}
	}
}

func (m *SearchTUIModel) fetchModelDetails() tea.Cmd {
	if !m.active || m.selectedItem == nil {
		return nil
	}
	if m.selectedItem.ManualSelection != nil {
		// The preview already contains the reviewed weights. Engine cards require catalog verification.
		return ui.ShimmerTickCmd()
	}
	ctx, stamp := m.beginSelection(m.selectionIdentity())
	client, provider, model := m.client, m.selectedItem.cardProvider(), m.selectedItem.APIName()
	selection := m.selectedItem.Compatibility
	var revision string
	if selection != nil {
		revision = selection.Revision
	}
	return func() tea.Msg {
		card, err := client.GetModelCardAtRevision(ctx, provider, model, revision)
		if err == nil && selection != nil {
			err = pkgClient.CheckDiscoverySelection(card.Discovery, provider, model, revision, selection)
		}
		if err != nil {
			return modelDetailsMsg{stamp: stamp, err: err}
		}
		description := card.Discovery.README
		if description == "" {
			description = card.Discovery.Description
		}
		details := presentationResult(*card).Metadata
		details = append(details, checkpointConfigLinks(*card)...)
		return modelDetailsMsg{stamp: stamp, description: description, metadata: details}
	}
}

func (m *SearchTUIModel) loadAvailableNodes() tea.Cmd {
	if !m.active || m.selectedItem == nil {
		return nil
	}
	ctx, stamp := m.beginSelection(m.selectionIdentity())
	client, model, registry, provider := m.client, m.selectedItem.APIName(), m.selectedItem.Provider, m.selectedProvider
	if registry == constants.RepoOllama {
		model, provider = m.ollamaModelID(), constants.AppOllama
	}
	selection := m.selectedItem.weights()
	format := m.weightsFormat()
	var architecture string
	if selection != nil {
		provider = selection.Engine
		architecture = selection.Architecture
		if m.selectedVariant != nil {
			architecture = m.selectedVariant.Architecture
		}
	}
	return func() tea.Msg {
		inventory, err := client.GetNodeInventory(ctx)
		if err != nil {
			return hostsLoadedMsg{stamp: stamp, err: err}
		}
		capacity, assessmentErr := client.GetCompatibleNodesForWeights(ctx, model, registry, provider, format, architecture, selection)
		if (selection != nil || registry == constants.RepoOllama) && assessmentErr != nil {
			return hostsLoadedMsg{stamp: stamp, err: assessmentErr}
		}
		if selection != nil {
			inventory = client.DiscoveryNodes(ctx, inventory, capacity, selection)
		}
		if err := ctx.Err(); err != nil {
			return hostsLoadedMsg{stamp: stamp, err: err}
		}
		hosts := make([]hostWithProviders, 0, len(inventory))
		for _, node := range inventory {
			if registry == constants.RepoOllama && !capacity.EligibleForWeights(node, provider) {
				continue
			}
			host := downloadHost(node)
			if capacity != nil {
				for _, assessment := range capacity.Metadata.Assessments {
					if (assessment.Node == node.Name || assessment.Node == "") && (provider == "" || assessment.Provider == provider) {
						host.assessments = append(host.assessments, assessment)
					}
				}
			}
			if assessmentErr != nil {
				host.assessments = append(host.assessments, pkgClient.NodeAssessment{Node: node.Name, Status: "unknown", UnknownCause: "assessment_failed", Reason: "Capacity assessment unavailable"})
			}
			for _, assessment := range host.assessments {
				if assessment.Status == "fit" {
					host.capacity = "fit"
					break
				}
				if assessment.Status == "no_fit" {
					host.capacity = "no fit"
				}
			}
			hosts = append(hosts, host)
		}
		sort.SliceStable(hosts, func(i, j int) bool { return hosts[i].name < hosts[j].name })
		return hostsLoadedMsg{stamp: stamp, hosts: hosts}
	}
}

func downloadHost(node pkgClient.NodeWithProviders) hostWithProviders {
	host := hostWithProviders{name: node.Name, role: node.ClusterRole, capacity: "unknown"}
	if node.DiskInfo != nil {
		host.diskAvailableGB = node.DiskInfo.AvailableGB
		host.diskTotalGB = node.DiskInfo.TotalGB
	}
	if node.MemoryInfo != nil {
		host.ramAvailableGB = node.MemoryInfo.AvailableGB
		host.ramTotalGB = node.MemoryInfo.TotalGB
	}
	if node.GPU != nil {
		host.gpuCount = node.GPU.Count
		host.vramAvailableKnown = len(node.GPU.GPUs) > 0
		for _, gpu := range node.GPU.GPUs {
			host.vramTotalGB += gpu.TotalGB
			if gpu.AvailableGB != nil {
				host.vramAvailableGB += *gpu.AvailableGB
			} else {
				host.vramAvailableKnown = false
			}
		}
	}
	return host
}

func (m *SearchTUIModel) validateModelForDeploy(provider, modelName string) tea.Cmd {
	if !m.active {
		return nil
	}
	ctx, stamp := m.beginSelection(provider + "\x00" + modelName)
	m.directPullLoading = m.State == stateDirectPull
	client := m.client
	scoped := m.getProviderConfig(provider).Registry == constants.RepoHuggingFace
	var selected *metadata.DiscoveryCompatibility
	var revision string
	if m.State != stateDirectPull && m.selectedItem != nil && m.selectedItem.Compatibility != nil {
		selected = m.selectedItem.Compatibility
		revision = selected.Revision
		scoped = true
	}
	return func() tea.Msg {
		if scoped && !metadata.ValidHuggingFaceID(modelName) {
			return deployValidateMsg{stamp: stamp, err: fmt.Errorf("enter a Hugging Face repository in org/model form")}
		}
		card, err := client.GetModelCardAtRevision(ctx, provider, modelName, revision)
		if err == nil && scoped {
			err = pkgClient.CheckDiscoverySelection(card.Discovery, provider, modelName, revision, selected)
		}
		reply := deployValidateMsg{stamp: stamp, modelName: modelName, provider: provider, err: err}
		if card != nil {
			reply.cloud = card.Discovery.IsCloud
			if scoped && err == nil {
				result := presentationResult(*card)
				reply.selection = &result
			}
		}
		return reply
	}
}

func (m *SearchTUIModel) deployModelToNodes(nodes []string) tea.Cmd {
	if !m.active || m.selectedItem == nil || m.deployPending {
		return nil
	}
	ctx, stamp := m.beginSelection(m.selectionIdentity())
	ctx, cancel := context.WithTimeout(ctx, constants.HTTPLongTimeout)
	m.deployPending, m.deployStamp = true, stamp
	m.State = statePulling
	m.PullStatus = "Submitting deployment. Navigation waits for the response."
	request := pkgClient.DeployRequest{Model: m.ollamaModelID(), Registry: m.selectedItem.Provider, Provider: m.selectedProvider, Format: m.weightsFormat(), Nodes: slices.Clone(nodes)}
	if request.Registry == constants.RepoOllama {
		request.Provider = constants.AppOllama
	}
	if selection := m.selectedItem.weights(); selection != nil {
		request.Provider, request.DiscoveryRevision = selection.Engine, selection.Revision
		request.Manual = m.selectedItem.ManualSelection != nil
	}
	if m.selectedVariant != nil && request.Registry != constants.RepoOllama {
		request.File = m.selectedVariant.Filename
	}
	if len(request.Nodes) == 1 && request.Nodes[0] == "" {
		request.Nodes = nil
	}
	client := m.client
	return func() tea.Msg {
		defer cancel()
		deployment, err := client.Deploy(ctx, request)
		return deployCompleteMsg{stamp: stamp, deployment: deployment, err: err}
	}
}
