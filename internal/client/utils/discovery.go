package client

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/modelregistry/search"
)

// DiscoveryProviderKey resolves operator input to the coordinator's catalog key.
func DiscoveryProviderKey(input string) string {
	key := strings.ToLower(strings.TrimSpace(input))
	if constants.NormalizeApp(key) == constants.AppLlamaCpp {
		return "llamacpp"
	}
	return key
}

// SearchModels uses the public search contract for every client presentation.
func (c *Client) SearchModels(ctx context.Context, query metadata.SearchQuery) (*metadata.SearchPage, error) {
	if query.Provider == "" {
		query.Provider = "all"
	}
	if query.Limit <= 0 {
		query.Limit = 100
	}
	if query.Order == "" {
		query.Order = "desc"
	}
	if query.Logic == "" {
		query.Logic = "AND"
	}
	q := url.Values{"type": {"models"}, "q": {query.Query}, "provider": {query.Provider}, "limit": {strconv.Itoa(query.Limit)}, "offset": {strconv.Itoa(query.Offset)}, "order": {query.Order}, "tags": {query.Tags}, "logic": {query.Logic}, "author": {query.Author}, "full": {strconv.FormatBool(query.Full)}, "enrich": {strconv.FormatBool(query.Enrich)}}
	for name, value := range map[string]string{"sort": query.Sort, "cursor": query.Cursor, "name_pattern": query.NamePattern} {
		if value != "" {
			q.Set(name, value)
		}
	}
	var envelope struct {
		Data metadata.SearchPage `json:"data"`
	}
	if err := c.doContextJSON(ctx, "GET", apipath.Search+"?"+q.Encode(), nil, &envelope, "search"); err != nil {
		return nil, err
	}
	return &envelope.Data, nil
}

// GetSearchProviders fetches typed server discovery capabilities.
func (c *Client) GetSearchProviders(ctx context.Context) ([]metadata.SearchProvider, error) {
	var envelope struct {
		Data struct {
			Results []metadata.SearchProvider `json:"results"`
		} `json:"data"`
	}
	if err := c.doContextJSON(ctx, "GET", apipath.Search+"?type=providers", nil, &envelope, "get search providers"); err != nil {
		return nil, err
	}
	return envelope.Data.Results, nil
}

// GetModelCard preserves native provider details and typed discovery metadata.
func (c *Client) GetModelCard(ctx context.Context, provider, modelID string) (*metadata.DiscoveryResult, error) {
	return c.GetModelCardAtRevision(ctx, provider, modelID, "")
}

// GetModelCardAtRevision inspects the same Hugging Face revision selected in discovery.
func (c *Client) GetModelCardAtRevision(ctx context.Context, provider, modelID, revision string) (*metadata.DiscoveryResult, error) {
	var envelope struct {
		Data metadata.DiscoveryResult `json:"data"`
	}
	parts := strings.Split(modelID, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	path := apipath.ModelCard(provider, strings.Join(parts, "/"))
	if revision != "" {
		path += "?" + url.Values{"revision": {revision}}.Encode()
	}
	if err := c.doContextJSON(ctx, "GET", path, nil, &envelope, "get model card"); err != nil {
		return nil, err
	}
	return &envelope.Data, nil
}

// CheckDiscoverySelection checks that a scoped response still identifies the requested engine and weights.
func CheckDiscoverySelection(model metadata.Discovery, engine, modelID, revision string, previous *metadata.DiscoveryCompatibility) error {
	c := model.Compatibility
	if model.IsCloud || model.Provider != constants.RepoHuggingFace || !metadata.ValidHuggingFaceID(modelID) || !metadata.SameHuggingFaceID(model.APIID, modelID) || engine == "" ||
		c == nil || c.Engine != engine || c.Runtime == "" || c.Version == "" || c.Format == "" || !search.ValidDiscoveryRevision(c.Revision) ||
		revision != "" && c.Revision != revision || (c.Format == metadata.FormatGGUF) != (len(c.Files) != 0) ||
		previous != nil && !SameDiscoveryWeights(previous, c) {
		return fmt.Errorf("the coordinator could not verify %s for %s; refresh the search", modelID, engine)
	}
	return nil
}

// SameDiscoveryWeights checks the selected runtime and checkpoint identity across consecutive reads.
func SameDiscoveryWeights(a, b *metadata.DiscoveryCompatibility) bool {
	return a != nil && b != nil && a.Engine == b.Engine && a.Runtime == b.Runtime &&
		a.Version == b.Version && a.Revision == b.Revision && a.Format == b.Format && a.Architecture == b.Architecture && a.RequiredFeature == b.RequiredFeature
}
