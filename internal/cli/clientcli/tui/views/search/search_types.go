package search

import (
	"context"
	"slices"
	"strings"

	pkgClient "github.com/stperic/zzrouter/internal/client/utils"
	pkgConfig "github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"

	"github.com/stperic/zzrouter/internal/cli/clientcli/shared"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui/views"

	"charm.land/bubbles/v2/cursor"
	tea "charm.land/bubbletea/v2"

	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/ui"
)

// UI State
type viewState int

const (
	StateLoading viewState = iota
	StateList
	stateVariantSelect
	StateDetail
	statePulling
	stateNodeSelect
	statePickerOverlay
	stateDirectPull
	stateTagAdd
)

// searchProviderConfig defines display and sort options for a search provider.
type searchProviderConfig struct {
	ManualHuggingFace  bool
	Registry           string
	BrowseQuery        string
	WeightFormat       string
	Icon               string
	DisplayName        string
	SortOptions        []string        // ordered cycle; first entry is the default
	ClientSorts        map[string]bool // sorts handled client-side (no re-fetch)
	ClientFilter       bool            // true = name filtering uses cached results (no re-fetch)
	HasTags            bool            // true = supports tag-based filtering
	IsCloud            bool            // true = cloud API provider (no local download needed)
	Enabled            bool
	DiscoveryAvailable *bool
	DiscoverySupported *bool
	ConnectionReady    *bool
}

func (cfg searchProviderConfig) canBrowse() bool {
	if cfg.DiscoveryAvailable != nil {
		return *cfg.DiscoveryAvailable
	}
	return cfg.Enabled
}

func (cfg searchProviderConfig) manualCloudID() bool {
	return cfg.IsCloud && cfg.ConnectionReady != nil && *cfg.ConnectionReady
}

func (cfg searchProviderConfig) status() string {
	switch {
	case cfg.canBrowse():
		if cfg.IsCloud {
			return "Hosted catalog"
		}
		switch cfg.WeightFormat {
		case metadata.FormatGGUF:
			return "GGUF files"
		case metadata.FormatSafetensors:
			return "Safetensors checkpoint"
		case metadata.FormatMLX:
			return "MLX checkpoint"
		}
		return "Local models"
	case cfg.manualCloudID():
		return "Enter a model ID"
	case cfg.ManualHuggingFace:
		return "Advanced import available"
	case cfg.IsCloud && cfg.ConnectionReady != nil && !*cfg.ConnectionReady:
		return "Connect provider"
	case cfg.DiscoverySupported != nil && !*cfg.DiscoverySupported:
		return "Catalog unavailable"
	case cfg.IsCloud:
		return "Check connection"
	default:
		return "Discovery unavailable"
	}
}

// getProviderConfig returns the config for the given provider key.
// It checks the model's server-driven configs first, then the defaults.
// Empty string defaults to the first available provider.
func (m *SearchTUIModel) getProviderConfig(provider string) searchProviderConfig {
	if provider == "" {
		if len(m.providerKeys) > 0 {
			provider = m.providerKeys[0]
		} else {
			provider = constants.RepoHuggingFace
		}
	}
	var cfg searchProviderConfig
	var found bool
	if m.providerConfigs != nil {
		cfg, found = m.providerConfigs[provider]
	}
	if !found {
		cfg = searchProviderConfig{DisplayName: provider, SortOptions: []string{"newest", "name"}, ClientSorts: map[string]bool{"name": true, "newest": true}}
	}
	// Always resolve icon from the single source of truth
	cfg.Icon = ui.GetProviderEmoji(provider)
	return cfg
}

// parseSearchProviders converts the server's apps response into the client
// types used by the TUI. Returns an ordered list of provider keys and a
// config map.
func parseSearchProviders(data []metadata.SearchProvider) ([]string, map[string]searchProviderConfig) {
	keys := make([]string, 0, len(data))
	configs := make(map[string]searchProviderConfig, len(data))
	for _, entry := range data {
		if entry.Name == "" {
			continue
		}
		cfg := searchProviderConfig{Registry: entry.Registry, BrowseQuery: entry.BrowseQuery, WeightFormat: entry.WeightFormat, DisplayName: entry.DisplayName, SortOptions: entry.SortOptions, ClientSorts: make(map[string]bool), ClientFilter: entry.ClientFilter, HasTags: entry.HasTags, IsCloud: entry.IsCloud, Enabled: entry.Enabled,
			DiscoveryAvailable: entry.DiscoveryAvailable, DiscoverySupported: entry.DiscoverySupported, ConnectionReady: entry.ConnectionReady,
			ManualHuggingFace: entry.ManualHuggingFace && !entry.IsCloud && entry.Registry == constants.RepoHuggingFace}
		if cfg.DisplayName == "" {
			cfg.DisplayName = entry.Name
		}
		for _, key := range entry.ClientSorts {
			cfg.ClientSorts[key] = true
		}
		keys = append(keys, entry.Name)
		configs[entry.Name] = cfg
	}
	slices.SortFunc(keys, func(a, b string) int {
		if configs[a].canBrowse() != configs[b].canBrowse() {
			if configs[a].canBrowse() {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	return keys, configs
}

// defaultSort returns the first sort option for this provider.
func (cfg searchProviderConfig) defaultSort() string {
	if len(cfg.SortOptions) > 0 {
		return cfg.SortOptions[0]
	}
	return "name"
}

// KeyValue is an ordered metadata pair for display in the detail view.
type KeyValue struct {
	Key   string // Display-ready label (e.g., "Max Output", "Mode")
	Value string // Pre-formatted for display
}

// searchResult represents a unified search result
type searchResult struct {
	Compatibility   *metadata.DiscoveryCompatibility
	ManualSelection *metadata.DiscoveryCompatibility
	// Typed fields for list view columns + sorting
	Provider      string
	Name          string // Display name (clean, for UI)
	RawID         string // Raw provider ID (for API operations like deploy, card)
	Description   string
	Downloads     int
	Likes         int      // Number of likes (HuggingFace)
	CreatedAt     string   // Creation date
	ModifiedAt    string   // Last modified date (Ollama)
	Tags          []string // Model tags (gguf, mlx, text-generation, etc.)
	SizeBytes     int64    // Size in bytes
	SizeDisplay   string   // Formatted size (e.g., "2.5 GB")
	URL           string
	VariantCount  int     // Number of variants/quantizations available
	ContextWindow string  // Context window size (e.g., "8K", "128K")
	ContextLength int     // Raw context length in tokens (for sorting)
	TrendingScore float64 // HuggingFace trending score
	PricePrompt   float64 // Price per token (prompt/input) — cloud providers
	PriceComplete float64 // Price per token (completion/output) — cloud providers
	PriceDisplay  string  // Formatted price (e.g., "$0.50/M")
	HasCloud      bool    // True if model has cloud-served variants (Ollama)

	// Flexible metadata for detail view — built lazily from rawData
	Metadata []KeyValue
	rawData  map[string]any // Raw server response, used to build Metadata on demand
}

// APIName returns the model identifier for API operations (deploy, card, chat).
// Uses RawID (set from server's api_id) when available, falls back to Name.
func (r *searchResult) APIName() string {
	if r.RawID != "" {
		return r.RawID
	}
	return r.Name
}

func (r *searchResult) cardProvider() string {
	if selection := r.weights(); selection != nil {
		return selection.Engine
	}
	return r.Provider
}

func (r *searchResult) weights() *metadata.DiscoveryCompatibility {
	if r.ManualSelection != nil {
		return r.ManualSelection
	}
	return r.Compatibility
}

// TagPreset represents a reusable tag filter preset loaded from client config
type TagPreset struct {
	Tags  []string // Tags to apply (e.g., ["gguf"], ["mlx"], etc.)
	Logic string   // AND or OR
}

// ModelVariant represents a quantization variant
type ModelVariant struct {
	Architecture string
	Recommended  bool
	Shards       int
	IsMLX        bool
	CatalogOrder int
	Filename     string
	Size         int64
	SizeDisplay  string
	QuantMethod  string
	Description  string
}

// SearchTUIModel is the Bubble Tea model for interactive search
type SearchTUIModel struct {
	pages               []catalogWindow
	nextPage            discoveryPage
	searchWarning       string
	loadedViewportRows  int
	catalogSort         string
	pendingSort         string
	pageTarget          *catalogViewPosition
	connectionEditor    *views.ProvidersViewModel
	newConnectionEditor func(string) *views.ProvidersViewModel
	registryPrefs       map[string]pkgConfig.SearchRegistryPrefs
	preferenceCommands  []tea.Cmd
	preferenceWriter    searchPreferenceWriter
	client              discoveryClient
	active              bool
	ctx                 context.Context
	cancel              context.CancelFunc
	providerCancel      context.CancelFunc
	searchCancel        context.CancelFunc
	selectionCancel     context.CancelFunc
	activation          uint64
	providerGeneration  uint64
	searchGeneration    uint64
	selectionGeneration uint64
	selectionID         string
	availableFeatures   []metadata.FeatureFile
	deployPending       bool
	deployStamp         requestStamp
	// LastDeployment retains server operation identity independently of view state.
	LastDeployment *pkgClient.Deployment

	// Theme styles (immutable after init)
	styles ui.Styles

	// Embedded mode: when true, ctrl+c and esc-at-root return tui.TuiBackMsg instead of tea.Quit
	embedded bool

	query                 string
	Provider              string
	preferredProvider     string
	initialFiltersPending bool
	sortBy                string
	tagFilter             []string // Active tags (from CLI or current preset)
	tagLogic              string   // AND or OR for active tags

	// Tag presets loaded from client config (preferences.search.model_tags)
	tagPresets       []TagPreset
	tagPresetIndex   int            // -1 = no preset (custom or no filter), 0..N-1 = preset index
	tagDefaultLogic  string         // Default logic when no preset is active
	tagAddInput      string         // Text input for adding a new tag preset
	allResults       []searchResult // Full unfiltered results from last fetch
	results          []searchResult // Filtered/sorted view of allResults
	cursor           int
	listOffset       int
	State            viewState
	prevState        viewState // tracks where we came from (for Esc navigation)
	err              error
	selectedItem     *searchResult
	PullStatus       string
	detailScroll     int
	variants         []ModelVariant
	variantCursor    int
	variantOffset    int
	variantSort      string // "recommended" (default), "name", "size"
	selectedVariant  *ModelVariant
	selectedProvider string

	// Filter edit state
	inlineFilter  string // Always-visible inline filter at bottom of list
	filterPending bool   // The current text still needs a catalog response.
	debounceSeqNo int    // Incremented on each keystroke, debounce only fires if current

	// Node selection state
	availableNodes []hostWithProviders
	hostCursor     int
	hostOffset     int
	selectedNodes  map[string]bool // multi-select: toggled nodes for deploy

	// Animation
	shimmerFrame int

	// Terminal dimensions
	TermWidth  int
	TermHeight int

	// Node count for title bar (updated by parent TUI)
	NodeCount int

	// Blinking cursor for the filter input
	filterCursor cursor.Model

	// Cached glamour-rendered description (computed once when details load)
	renderedDesc string

	// Direct entry is shared by verified lookup, cloud registration and advanced import.
	manualEntry         bool
	resumeCatalogOnBack bool
	directPullInput     string
	directPullError     string // Validation error shown inside the overlay
	directPullLoading   bool   // True while validating model name

	// Modal error popup (ui.Popup). When non-nil, overlays the active view
	// and swallows keystrokes until dismissed.
	errorPopup *ui.Popup

	// Server-driven provider metadata (populated by providerConfigsLoadedMsg)
	providerKeys    []string                        // ordered list of provider keys for cycling
	providerConfigs map[string]searchProviderConfig // provider key → config

	// Picker overlay state
	pickerTitle  string   // Title of the popup (e.g., "Sort by", "Provider", "Tags")
	pickerItems  []string // Display labels
	pickerKeys   []string // Internal keys/values (same length as items)
	pickerCursor int      // Current selection
	pickerAction string   // What the picker is for: "sort", "provider", "tags"
}

// debounceSearchMsg is sent after the debounce delay to trigger a new search
type debounceSearchMsg struct {
	activation uint64
	sequence   int
	query      string // The query at the time the debounce was scheduled
}

// Messages
type discoveryPage struct {
	cursor string
	offset int
}

type catalogWindow struct {
	start discoveryPage
	rows  int
}

type catalogViewPosition struct {
	pages   []catalogWindow
	cursor  int
	offset  int
	modelID string
}

type searchCompleteMsg struct {
	nextPage       discoveryPage
	partialCatalog bool
	viewportRows   int
	filter         string
	warning        string
	stamp          requestStamp
	results        []searchResult
	err            error
}

type deployCompleteMsg struct {
	stamp      requestStamp
	deployment *pkgClient.Deployment
	err        error
}

type modelDetailsMsg struct {
	stamp       requestStamp
	description string
	metadata    []KeyValue
	err         error
}

type variantsLoadedMsg struct {
	stamp      requestStamp
	manualItem *searchResult
	features   []metadata.FeatureFile
	variants   []ModelVariant
	hosted     bool
	err        error
}

type hostWithProviders struct {
	assessments        []pkgClient.NodeAssessment
	capacity           string
	name               string
	diskAvailableGB    float64
	diskTotalGB        float64
	ramAvailableGB     float64
	ramTotalGB         float64
	vramAvailableGB    float64
	vramAvailableKnown bool
	vramTotalGB        float64
	gpuCount           int
	role               string // coordinator/worker
}

type hostsLoadedMsg struct {
	stamp requestStamp
	hosts []hostWithProviders
	err   error
}

// providerConfigsLoadedMsg carries provider metadata fetched from the server.
type providerConfigsLoadedMsg struct {
	stamp   requestStamp
	keys    []string
	configs map[string]searchProviderConfig
	err     error
}

// deployValidateMsg carries the result of a pre-deploy model validation.
type deployValidateMsg struct {
	selection *searchResult
	stamp     requestStamp
	modelName string
	cloud     bool
	provider  string
	err       error
}

// listPageSize returns how many data rows fit in the search list view.
func (m *SearchTUIModel) listPageSize() int {
	footer := m.renderFooter("")
	vis := shared.VisibleRows(m.TermHeight, footer)
	if m.getProviderConfig(m.Provider).Registry == constants.RepoHuggingFace {
		return min(vis, catalogResultLimit)
	}
	return min(vis, 50)
}

func (m *SearchTUIModel) resultNav() shared.ListNav {
	return shared.ListNav{Cursor: &m.cursor, Offset: &m.listOffset, Total: len(m.results), Vis: m.listPageSize()}
}

func (m *SearchTUIModel) variantNav() shared.ListNav {
	return shared.ListNav{Cursor: &m.variantCursor, Offset: &m.variantOffset, Total: len(m.variants), Vis: m.variantPageSize()}
}

func (m *SearchTUIModel) nodeNav() shared.ListNav {
	return shared.ListNav{Cursor: &m.hostCursor, Offset: &m.hostOffset, Total: len(m.availableNodes), Vis: m.nodePageSize()}
}

// variantPageSize returns how many variant rows fit in the variant select view.
func (m *SearchTUIModel) variantPageSize() int {
	footer := shared.RenderViewFooterWithStatus(m.styles, m.TermWidth, " ", " ") + "\n"
	return shared.VisibleRows(m.TermHeight, footer)
}

// Init initializes the model
func (m *SearchTUIModel) Init() tea.Cmd {
	return m.Activate()
}

// quitOrBack returns a tea.Cmd that either quits (standalone) or goes back to the
// parent menu (embedded mode).
func (m *SearchTUIModel) quitOrBack() tea.Cmd {
	if m.NavigationBlocked() {
		return nil
	}
	m.Deactivate()
	if m.embedded {
		return func() tea.Msg { return tui.TuiBackMsg{} }
	}
	return tea.Quit
}
