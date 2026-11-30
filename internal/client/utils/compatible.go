package client

import (
	"context"
	"net/url"
	"slices"
	"time"

	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"golang.org/x/sync/errgroup"
)

// ProviderWithFormats represents a provider with its supported formats
type ProviderWithFormats struct {
	Key      string   `json:"key"`
	Type     string   `json:"type"`
	Name     string   `json:"name"`
	Formats  []string `json:"formats"`
	Running  bool     `json:"running"`
	State    string   `json:"state,omitempty"`
	RunScope string   `json:"run_scope,omitempty"`
	Version  string   `json:"version,omitempty"`
}

// NodeDiskInfo represents disk space information
type NodeDiskInfo struct {
	TotalGB     float64 `json:"total_gb"`
	AvailableGB float64 `json:"available_gb"`
	UsedPercent float64 `json:"used_percent"`
}

// NodeMemoryInfo represents memory information
type NodeMemoryInfo struct {
	TotalGB     float64           `json:"total_gb"`
	AvailableGB float64           `json:"available_gb"`
	UsedPercent *float64          `json:"used_percent,omitempty"`
	Sample      *NodeMemorySample `json:"sample,omitempty"`
}

// NodeMemorySample preserves absent usage separately from measured zero.
type NodeMemorySample struct {
	TotalBytes int64     `json:"total_bytes"`
	UsedBytes  *int64    `json:"used_bytes,omitempty"`
	AgeSeconds float64   `json:"age_seconds"`
	ObservedAt time.Time `json:"observed_at"`
	Stale      bool      `json:"stale"`
}

// NodeWithProviders represents a host with its available providers and resource info
type NodeWithProviders struct {
	Name         string                `json:"name"`
	GPU          *NodeGPUInfo          `json:"gpu,omitempty"`
	HealthStatus string                `json:"health_status,omitempty"`
	IPAddress    string                `json:"ip_address,omitempty"`
	ClusterRole  string                `json:"cluster_role,omitempty"`
	Providers    []ProviderWithFormats `json:"providers"`
	DiskInfo     *NodeDiskInfo         `json:"disk,omitempty"`
	MemoryInfo   *NodeMemoryInfo       `json:"memory,omitempty"`
}

// NodeGPUInfo preserves the inventory's separate device capacities.
type NodeGPUInfo struct {
	Count         int           `json:"count"`
	UnifiedMemory bool          `json:"unified_memory"`
	GPUs          []NodeGPUCard `json:"gpus"`
}

// NodeGPUCard keeps an absent free-memory observation distinct from zero.
type NodeGPUCard struct {
	TotalGB     float64  `json:"memory_total_gb"`
	AvailableGB *float64 `json:"memory_available_gb,omitempty"`
}

// NodeAssessment retains both positive fits and the reason evidence is unknown.
type NodeAssessment struct {
	Node                    string `json:"node"`
	Provider                string `json:"provider,omitempty"`
	UnknownCause            string `json:"unknown_cause,omitempty"`
	WeightsMiB              int64  `json:"weights_mib,omitempty"`
	ContextMode             string `json:"context_mode"`
	ContextTokens           int64  `json:"context_tokens,omitempty"`
	AffordableContextTokens int64  `json:"affordable_context_tokens,omitempty"`
	Placement               string `json:"placement,omitempty"`
	Status                  string `json:"status"`
	Reason                  string `json:"reason"`
	BudgetKind              string `json:"budget_kind,omitempty"`
	RequiredMiB             int64  `json:"required_mib,omitempty"`
	CapacityMiB             int64  `json:"capacity_mib,omitempty"`
}

// CompatibleNodes separates fit-only automatic targets from advisory evidence.
type CompatibleNodes struct {
	Data     []NodeWithProviders `json:"data"`
	Total    int                 `json:"total"`
	HasMore  bool                `json:"has_more"`
	Metadata struct {
		Assessments []NodeAssessment `json:"assessments"`
	} `json:"metadata"`
}

// GetCompatibleNodes preserves fit-only data and all capacity assessments.
func (c *Client) GetCompatibleNodes(ctx context.Context, model, repo, provider string) (*CompatibleNodes, error) {
	return c.GetCompatibleNodesForWeights(ctx, model, repo, provider, "", "", nil)
}

// GetCompatibleNodesForWeights includes the format and architecture verified for the selected weights.
func (c *Client) GetCompatibleNodesForWeights(ctx context.Context, model, repo, provider, format, architecture string, proof *metadata.DiscoveryCompatibility) (*CompatibleNodes, error) {
	q := url.Values{"model": {model}, "registry": {repo}, "provider": {provider}}
	if format != "" {
		q.Set("format", format)
	}
	if architecture != "" {
		q.Set("architecture", architecture)
	}
	if proof != nil && (proof.Format == metadata.FormatSafetensors || proof.Format == metadata.FormatMLX) {
		q.Set("pinned_files", "true")
	}
	var out CompatibleNodes
	if err := c.doContextJSON(ctx, "GET", apipath.NodesCompatible+"?"+q.Encode(), nil, &out, "get compatible nodes"); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetNodeInventory lists explicit download targets without an admission filter.
func (c *Client) GetNodeInventory(ctx context.Context) ([]NodeWithProviders, error) {
	var out struct {
		Data []NodeWithProviders `json:"data"`
	}
	if err := c.doContextJSON(ctx, "GET", apipath.Nodes, nil, &out, "get node inventory"); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// EligibleForWeights reports whether an explicit download can target this node for a verified provider.
func (capacity *CompatibleNodes) EligibleForWeights(node NodeWithProviders, engine string) bool {
	if node.HealthStatus != "healthy" || capacity == nil || !slices.ContainsFunc(node.Providers, func(p ProviderWithFormats) bool {
		if p.Key != engine {
			return false
		}
		if engine == constants.AppOllama {
			return p.Running
		}
		return p.State == "live" && p.RunScope != "node"
	}) {
		return false
	}
	return slices.ContainsFunc(capacity.Metadata.Assessments, func(a NodeAssessment) bool {
		if a.Node != node.Name || a.Provider != engine {
			return false
		}
		switch a.UnknownCause {
		case "node_unreachable", "node_outdated", "provider_not_eligible", "assessment_failed":
			return false
		}
		return a.Status == "fit" || a.Status == "unknown"
	})
}

// DiscoveryNodes filters candidates by capacity, provider state, and a release when the catalog requires one.
// Manual imports require a positive installation probe. For verified selections an unavailable version read stays advisory.
func (c *Client) DiscoveryNodes(ctx context.Context, inventory []NodeWithProviders, capacity *CompatibleNodes, proof *metadata.DiscoveryCompatibility) []NodeWithProviders {
	candidates := make([]NodeWithProviders, 0, len(inventory))
	for _, node := range inventory {
		if capacity.EligibleForWeights(node, proof.Engine) {
			candidates = append(candidates, node)
		}
	}
	allowed := make([]bool, len(candidates))
	var group errgroup.Group
	group.SetLimit(4)
	for i, node := range candidates {
		group.Go(func() error {
			allowed[i] = c.discoveryRuntimeMatches(ctx, node, proof)
			return nil
		})
	}
	_ = group.Wait()
	matches := candidates[:0]
	for i, node := range candidates {
		if allowed[i] {
			matches = append(matches, node)
		}
	}
	return matches
}

func (c *Client) discoveryRuntimeMatches(ctx context.Context, node NodeWithProviders, proof *metadata.DiscoveryCompatibility) bool {
	catalogRelease := proof.Version != ""
	path := apipath.Provider(proof.Engine)
	query := url.Values{"node": {node.Name}}
	if proof.Runtime == proof.Engine {
		for _, p := range node.Providers {
			if catalogRelease && p.Key == proof.Engine && p.Version != "" && p.Version != "unknown" {
				return p.Version == proof.Version
			}
		}
		path += "/status"
	} else {
		path += "/environment"
		query.Set("runtime", proof.Runtime)
	}
	var response struct {
		Data struct {
			Provider  string `json:"provider"`
			Runtime   string `json:"runtime"`
			Node      string `json:"node"`
			Version   string `json:"version"`
			Installed *bool  `json:"installed"`
			Manifest  *struct {
				Version string `json:"version"`
			} `json:"installed_manifest"`
		} `json:"data"`
	}
	probe, cancel := context.WithTimeout(ctx, constants.HTTPShortTimeout)
	defer cancel()
	if err := c.doContextJSON(probe, "GET", path+"?"+query.Encode(), nil, &response, "check installed runtime"); err != nil {
		return catalogRelease && ctx.Err() == nil
	}
	status := response.Data
	if !catalogRelease {
		return status.Installed != nil && *status.Installed && (proof.Runtime == proof.Engine ||
			status.Provider == proof.Engine && status.Runtime == proof.Runtime && status.Node == node.Name)
	}
	version := status.Version
	if proof.Runtime != proof.Engine {
		if status.Provider != proof.Engine || status.Runtime != proof.Runtime {
			return true
		}
		version = ""
		if status.Manifest != nil {
			version = status.Manifest.Version
		}
	}
	return (status.Installed == nil || *status.Installed) && (version == "" || version == "unknown" || version == proof.Version)
}
