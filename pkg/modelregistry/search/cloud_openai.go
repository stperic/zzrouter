package search

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/stperic/common/httpclient"

	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/config/backend"
	"github.com/stperic/zzrouter/pkg/utils"
)

// RegisterCloudProvidersFromConfig auto-registers cloud search providers from provider config.
// Any cloud provider with an OpenAI-compatible protocol gets a generic /v1/models search.
// A search resolves its provider from appsConfig when it runs, so an edit
// to the endpoint or the credential applies without registering again.
func RegisterCloudProvidersFromConfig(appsConfig func() *config.AppsConfig, resolvers ...*backend.Resolver) {
	cfg := appsConfig()
	if cfg == nil {
		return
	}
	// Kind-scoped iteration replaces the old `range cfg.Apps; if
	// svc.IsCloudProvider()` predicate. The typed map carries only
	// cloud providers — no filtering, no pointer-checks on Runtime.
	for key, cp := range cfg.CloudProviders() {
		// Skip providers already registered (e.g., custom implementations via init()).
		if IsCloudSearchProvider(Provider(key)) {
			continue
		}
		name := cp.Name
		if name == "" {
			name = key
		}
		RegisterCloudProvider(Provider(key), CloudProviderMeta{
			DisplayName:  name,
			Description:  fmt.Sprintf("%s - %s", name, cp.Description),
			BaseURL:      config.NormalizeEndpoint(cp.Runtime.Endpoint),
			ModelURLFmt:  cp.Runtime.ModelURL,
			SortOptions:  []string{"newest", "name"},
			ClientSorts:  []string{"name", "newest"},
			ClientFilter: true,
			HasTags:      false,
		}, newCloudModelSearchFunc(key, appsConfig, resolvers...))
	}
}

// newCloudModelSearchFunc returns a CloudSearchFunc that fetches models from a
// cloud provider's model listing endpoint. Results are decoded as generic maps
// to preserve all provider-specific fields (e.g., Anthropic's created_at,
// display_name, capabilities).
func newCloudModelSearchFunc(key string, appsConfig func() *config.AppsConfig, resolvers ...*backend.Resolver) CloudSearchFunc {
	resolver := backend.NewResolver(appsConfig)
	if len(resolvers) > 0 && resolvers[0] != nil {
		resolver = resolvers[0]
	}
	return func(ctx context.Context, query string, limit int) ([]any, error) {
		target, ok := resolver.Target(key)
		if !ok {
			return nil, fmt.Errorf("provider %q has no endpoint configured", key)
		}
		return SearchCloudTarget(ctx, target, query, limit)
	}
}

// SearchCloudTarget searches the native catalog using the resolved connection.
func SearchCloudTarget(ctx context.Context, provider *backend.Resolved, query string, limit int) ([]any, error) {
	query = strings.ToLower(query)
	models, err := selectCloudModels(ctx, provider, limit, func(m map[string]any) bool {
		for _, key := range []string{"id", "name", "display_name"} {
			value, _ := m[key].(string)
			if strings.Contains(strings.ToLower(value), query) {
				return true
			}
		}
		return false
	})
	if err != nil {
		return nil, err
	}
	results := make([]any, len(models))
	for i, m := range models {
		results[i] = m
	}
	return results, nil
}

func selectCloudModels(ctx context.Context, provider *backend.Resolved, limit int, match func(map[string]any) bool) ([]map[string]any, error) {
	if provider == nil {
		return nil, fmt.Errorf("provider connection is unavailable")
	}
	path := provider.ModelListPath()
	if path == "" {
		return nil, ErrModelDiscoveryUnavailable
	}
	responseKey := provider.ModelsResponseKey
	if responseKey == "" {
		responseKey = "data"
	}
	req, err := provider.NewRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	client := httpclient.SameOrigin(&http.Client{Timeout: 30 * time.Second})
	// A malformed catalog must fail explicitly rather than return a partial, apparently exact list.
	const maxPages = 128
	remaining := int64(32 << 20)
	seen := map[string]bool{}
	var results []map[string]any
	for len(seen) < maxPages {
		if seen[req.URL.RawQuery] {
			return nil, fmt.Errorf("cloud catalog repeated a page")
		}
		seen[req.URL.RawQuery] = true
		if remaining <= 0 {
			return nil, utils.ErrResponseTooLarge
		}
		body, err := readCloudPage(client, req, remaining)
		if err != nil {
			return nil, err
		}
		remaining -= int64(len(body))
		page, err := decodeCloudPage(body, responseKey)
		if err != nil {
			return nil, err
		}
		for _, m := range page.models {
			if id, _ := m["id"].(string); id != "" && match(m) {
				results = append(results, m)
				if limit > 0 && len(results) == limit {
					return results, nil
				}
			}
		}
		next, err := page.nextQuery(req.URL)
		if err != nil {
			return nil, err
		}
		if next == "" {
			return results, nil
		}
		req = req.Clone(ctx)
		req.URL.RawQuery = next
	}
	return nil, fmt.Errorf("cloud catalog exceeded %d pages", maxPages)
}

func readCloudPage(client *http.Client, req *http.Request, budget int64) ([]byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch models: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API returned status %d", resp.StatusCode)
	}
	return utils.ReadCapped(resp.Body, budget)
}

type cloudCatalogPage struct {
	Data       json.RawMessage       `json:"data"`
	Result     json.RawMessage       `json:"result"`
	Success    *bool                 `json:"success"`
	HasMore    bool                  `json:"has_more"`
	LastID     string                `json:"last_id"`
	ResultInfo *cloudPageInfo        `json:"result_info"`
	Links      struct{ Next string } `json:"links"`
	models     []map[string]any
}

func decodeCloudPage(body []byte, responseKey string) (cloudCatalogPage, error) {
	var page cloudCatalogPage
	if err := json.Unmarshal(body, &page); err != nil {
		return page, fmt.Errorf("failed to decode catalog: %w", err)
	}
	if page.Success != nil && !*page.Success {
		return page, fmt.Errorf("cloud catalog reported an unsuccessful request")
	}
	var data json.RawMessage
	switch responseKey {
	case "data":
		data = page.Data
	case "result":
		data = page.Result
	default:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			return page, err
		}
		data = fields[responseKey]
	}
	if data == nil {
		return page, fmt.Errorf("response missing %q key", responseKey)
	}
	if err := json.Unmarshal(data, &page.models); err != nil {
		return page, fmt.Errorf("failed to parse models: %w", err)
	}
	if page.models == nil {
		return page, fmt.Errorf("cloud catalog field %q must be an array", responseKey)
	}
	return page, nil
}

// Native continuations can change only the query on the configured catalog.
func (p *cloudCatalogPage) nextQuery(current *url.URL) (string, error) {
	query := current.Query()
	switch {
	case p.HasMore:
		if p.LastID == "" {
			return "", fmt.Errorf("cloud catalog has more models but no last_id")
		}
		query.Set("after_id", p.LastID)
	case p.Links.Next != "":
		next, err := current.Parse(p.Links.Next)
		if err != nil || next.User != nil || next.Scheme != current.Scheme || !strings.EqualFold(next.Host, current.Host) ||
			next.EscapedPath() != current.EscapedPath() || next.Fragment != "" || next.RawQuery == "" {
			return "", fmt.Errorf("cloud catalog continuation leaves the configured model list")
		}
		return next.RawQuery, nil
	case len(p.models) > 0 && (p.ResultInfo != nil || p.Success != nil && p.Result != nil):
		// Cloudflare's V4 pager can omit result_info and then continues to the first empty page.
		currentPage, _ := strconv.Atoi(query.Get("page"))
		page := p.ResultInfo.next(max(1, currentPage))
		if page == 0 {
			return "", nil
		}
		query.Set("page", strconv.Itoa(page))
	default:
		return "", nil
	}
	return query.Encode(), nil
}

type cloudPageInfo struct {
	Page       int  `json:"page"`
	PerPage    int  `json:"per_page"`
	TotalPages *int `json:"total_pages"`
	TotalCount *int `json:"total_count"`
}

func (info *cloudPageInfo) next(page int) int {
	if info != nil {
		if info.Page > 0 {
			page = info.Page
		}
		if info.TotalPages != nil && page >= *info.TotalPages {
			return 0
		}
		if info.TotalCount != nil && info.PerPage > 0 && (*info.TotalCount <= 0 || page > (*info.TotalCount-1)/info.PerPage) {
			return 0
		}
	}
	return page + 1
}
