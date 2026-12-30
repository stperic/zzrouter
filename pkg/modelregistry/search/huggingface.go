// Package search provides unified search capabilities across multiple model apps.
//
// # Basic Usage
//
// For simple use cases, the package provides convenient functions that automatically
// discover API tokens and handle authentication:
//
//	import "search"
//
//	// Search across all apps
//	results, err := search.SearchAllApps("llama", 10)
//
//	// Search only Hugging Face models
//	hfResults, err := search.SearchHuggingFace("bert", []string{"text-classification"}, 5)
//
// # Advanced Usage with Client
//
// For more control, use the Client pattern which allows explicit token management,
// custom HTTP clients, and context support:
//
//	client := search.NewDefaultClient() // Auto-discovers token
//	// or
//	client := search.NewClientWithToken("your-token-here")
//	// or
//	client := search.NewClient(search.ClientOptions{
//		APIToken: "your-token",
//		Timeout:  10 * time.Second,
//	})
//
//	ctx := context.Background()
//	results, err := client.SearchModels(ctx, search.SearchParams{
//		Search: "gpt",
//		Pagination: search.PaginationParams{Limit: 20},
//	})
//
// # Authentication
//
// The package automatically discovers Hugging Face API tokens from:
// 1. HUGGING_FACE_TOKEN environment variable
// 2. ~/.cache/huggingface/token file (standard HF CLI location)
//
// If no token is found, requests work for public models but may have lower rate limits.
//
// # Backward Compatibility
//
// All existing function signatures are preserved for backward compatibility,
// but it's recommended to migrate to the Client pattern for new code.
package search

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/stperic/common/httpclient"

	"github.com/stperic/zzrouter/pkg/config/backend"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
)

// linkHeaderRegex is pre-compiled for parsing Link headers
var linkHeaderRegex = regexp.MustCompile(`<([^>]+)>;\s*rel="([^"]+)"`)

const defaultTimeout = 30 * time.Second

// Client manages communication with the Hugging Face Hub API.
type Client struct {
	discovery  *HubDiscovery
	httpClient *http.Client
	fileClient *http.Client
	apiToken   string
	baseURL    string
	target     *backend.Resolved
}

// ClientOptions configures the Client
type ClientOptions struct {
	Discovery  *HubDiscovery
	Target     *backend.Resolved
	HTTPClient *http.Client
	APIToken   string
	BaseURL    string
	Timeout    time.Duration
}

// NewClient creates a new Hugging Face API client with custom options.
func NewClient(options ClientOptions) *Client {
	httpClient := options.HTTPClient
	if httpClient == nil {
		timeout := options.Timeout
		if timeout == 0 {
			timeout = defaultTimeout
		}
		httpClient = &http.Client{Timeout: timeout}
	}

	baseURL := options.BaseURL
	if baseURL == "" {
		baseURL = "https://huggingface.co/api/models"
	}
	return &Client{
		discovery:  options.Discovery,
		httpClient: httpclient.SameOrigin(httpClient),
		fileClient: HuggingFaceFileClient(httpClient),
		apiToken:   options.APIToken,
		baseURL:    baseURL,
		target:     options.Target,
	}
}

// NewDefaultClient creates a new Hugging Face API client.
// It automatically discovers the API token from environment variables or HF CLI cache.
func NewDefaultClient() *Client {
	return NewClient(ClientOptions{APIToken: FindToken()})
}

// ModelInfo represents information about a model from the Hub API
type ModelInfo struct {
	ID            string                           `json:"id"`
	SHA           string                           `json:"sha,omitempty"`
	Compatibility *metadata.DiscoveryCompatibility `json:"compatibility,omitempty"`
	Downloads     int                              `json:"downloads"`
	Likes         int                              `json:"likes"`
	TrendingScore float64                          `json:"trendingScore,omitempty"`
	Tags          []string                         `json:"tags"`
	PipelineTag   string                           `json:"pipeline_tag"`
	LibraryName   string                           `json:"library_name"`
	CreatedAt     string                           `json:"createdAt"`
	LastModified  string                           `json:"lastModified,omitempty"`
	Private       bool                             `json:"private"`
	Gated         any                              `json:"gated,omitempty"`
	Safetensors   any                              `json:"safetensors,omitempty"`
	GGUF          any                              `json:"gguf,omitempty"`
	CardData      map[string]any                   `json:"cardData,omitempty"` // Parsed YAML metadata from model card
	Siblings      []hfSibling                      `json:"siblings,omitempty"` // Files in the repository
}

// hfSibling represents a file in the model repository
type hfSibling struct {
	Rfilename string  `json:"rfilename"`
	Size      float64 `json:"size"`
}

// parseLinkHeader parses Hugging Face Link headers into CursorInfo
func parseLinkHeader(linkHeader string) *CursorInfo {
	if linkHeader == "" {
		return nil
	}

	cursor := &CursorInfo{}

	// Use the pre-compiled regex for better performance
	matches := linkHeaderRegex.FindAllStringSubmatch(linkHeader, -1)

	for _, match := range matches {
		if len(match) < 3 {
			continue
		}

		urlStr := match[1]
		rel := match[2]

		// Parse the URL to extract cursor parameter
		if u, err := url.Parse(urlStr); err == nil {
			if cursorParam := u.Query().Get("cursor"); cursorParam != "" {
				switch rel {
				case "next":
					cursor.Next = cursorParam
				case "prev":
					cursor.Previous = cursorParam
				case "first":
					cursor.First = cursorParam
				case "last":
					cursor.Last = cursorParam
				}
			}
		}
	}

	return cursor
}

// SearchModels searches for models on the Hugging Face Hub with flexible parameters and pagination
func (c *Client) SearchModels(ctx context.Context, params SearchParams) (*SearchResponse[ModelInfo], error) {
	if params.Provider == "" {
		params.Provider = ProviderHuggingFace
	}
	if err := params.Validate(); err != nil {
		return nil, err
	}
	switch params.Sort {
	case "date":
		params.Sort = "createdAt"
	case "popular":
		params.Sort = "trendingScore"
	}
	// Hub pages use cursors; consume offset pages under the caller's deadline.
	skip := params.Pagination.Offset
	params.Pagination.Offset = 0
	for skip > 0 {
		page := params
		page.Pagination.Limit = min(skip, MaxResultsLimit)
		result, err := c.searchModelsPage(ctx, page)
		if err != nil {
			return nil, err
		}
		if len(result.Results) == 0 || !result.HasMore {
			return &SearchResponse[ModelInfo]{Results: []ModelInfo{}, Limit: params.Pagination.Limit}, nil
		}
		skip -= len(result.Results)
		params.Pagination.Cursor = result.Cursor.Next
	}
	return c.searchModelsPage(ctx, params)
}

func (c *Client) searchModelsPage(ctx context.Context, params SearchParams) (*SearchResponse[ModelInfo], error) {
	// Create the request manually to add authentication headers
	req, err := c.newRequest(ctx, c.baseURL)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Build query parameters
	values := url.Values{}

	if params.Search != "" {
		values.Set("search", params.Search)
	}
	if params.Author != "" {
		values.Set("author", params.Author)
	}
	// Add filter tags if provided (HuggingFace uses comma-separated tags)
	if len(params.Filter) > 0 {
		values.Set("filter", strings.Join(params.Filter, ","))
	}
	if params.Sort != "" {
		values.Set("sort", params.Sort)
	}
	if params.Direction != 0 {
		values.Set("direction", fmt.Sprintf("%d", params.Direction))
	}
	if params.Pagination.Limit > 0 {
		values.Set("limit", fmt.Sprintf("%d", params.Pagination.Limit))
	}
	if params.Full {
		// Use expand for targeted fields instead of full=true (more efficient)
		for _, field := range []string{"safetensors", "gguf", "siblings", "downloads", "likes", "tags", "createdAt", "lastModified", "trendingScore"} {
			values.Add("expand", field)
		}
	}

	if params.engineFilter != "" {
		values.Add("filter", params.engineFilter)
		for _, field := range []string{"sha", "library_name", "pipeline_tag", "private", "gated"} {
			values.Add("expand", field)
		}
	}

	if params.Pagination.Cursor != "" {
		values.Set("cursor", params.Pagination.Cursor)
	}

	// Set query parameters on the request
	req.URL.RawQuery = values.Encode()

	// Use the client's HTTP client to send the request
	resp, err := c.discovery.Do(c.target, c.httpClient, req)
	if err != nil {
		return nil, fmt.Errorf("failed to search models: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("model listing from Hugging Face returned HTTP %d", resp.StatusCode)
	}

	var models []ModelInfo
	body := io.Reader(resp.Body)
	if params.engineFilter != "" {
		body = io.LimitReader(body, 8<<20)
	}
	if err := json.NewDecoder(body).Decode(&models); err != nil {
		return nil, fmt.Errorf("failed to parse search response: %w", err)
	}
	// Compatibility is assigned only by this coordinator after checking the files.
	for i := range models {
		models[i].Compatibility = nil
	}

	// Parse Link header for pagination
	linkHeader := resp.Header.Get("Link")
	cursor := parseLinkHeader(linkHeader)

	// Calculate pagination info
	hasMore := cursor != nil && cursor.Next != ""

	response := &SearchResponse[ModelInfo]{
		Results:      models,
		Limit:        params.Pagination.Limit,
		HasMore:      hasMore,
		Cursor:       cursor,
		IsTotalExact: false, // Hugging Face API doesn't provide exact totals
		// Total would need to be provided by API or estimated
	}

	return response, nil
}

// EnrichSiblingsWithSizes fetches file sizes from HuggingFace tree API and adds them to siblings.
// Callers must pass a cancellable context — the previous bare http.Get used the default client
// with no timeout, so a slow HF response would stall the request handler indefinitely.
func (c *Client) EnrichSiblingsWithSizes(ctx context.Context, modelID string, siblings []hfSibling) ([]hfSibling, error) {
	// Fetch file tree from HuggingFace
	url := fmt.Sprintf("https://huggingface.co/api/models/%s/tree/main", modelID)

	req, err := c.newRequest(ctx, url)
	if err != nil {
		return siblings, err
	}
	resp, err := c.discovery.Do(c.target, c.httpClient, req)
	if err != nil {
		return siblings, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return siblings, fmt.Errorf("tree API returned status %d", resp.StatusCode)
	}

	var treeFiles []struct {
		Type string `json:"type"`
		Path string `json:"path"`
		Size int64  `json:"size"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&treeFiles); err != nil {
		return siblings, err
	}

	// Create a map of filename -> size
	sizeMap := make(map[string]int64)
	for _, file := range treeFiles {
		if file.Type == "file" {
			sizeMap[file.Path] = file.Size
		}
	}

	// Enrich siblings with sizes
	enriched := make([]hfSibling, len(siblings))
	for i, sib := range siblings {
		enriched[i] = sib
		// Add size if found
		if size, exists := sizeMap[sib.Rfilename]; exists {
			enriched[i].Size = float64(size)
		}
	}

	return enriched, nil
}

// newRequest applies only the immutable connection captured by this client.
func (c *Client) newRequest(ctx context.Context, address string) (*http.Request, error) {
	if c.target != nil {
		u, err := url.Parse(address)
		if err != nil {
			return nil, err
		}
		return c.target.NewRequest(ctx, http.MethodGet, u.RequestURI(), nil)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err == nil && c.apiToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiToken)
	}
	return req, err
}
