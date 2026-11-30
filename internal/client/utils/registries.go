package client

import (
	"context"
	"fmt"
	"net/url"
	"slices"

	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
)

// GetHuggingFaceVariants fetches grouped weights and declared companion features.
func (c *Client) GetHuggingFaceVariants(ctx context.Context, modelID, provider string) (*metadata.HuggingFaceVariantsResponse, error) {
	q := url.Values{"id": {modelID}}
	if provider != "" {
		q.Set("provider", provider)
	}
	return c.huggingFaceVariants(ctx, q)
}

// GetDiscoveryVariants fetches the GGUF files verified for the selected engine and model revision.
func (c *Client) GetDiscoveryVariants(ctx context.Context, modelID, engine, revision string) (*metadata.HuggingFaceVariantsResponse, error) {
	q := url.Values{"id": {modelID}, "engine": {engine}}
	if revision != "" {
		q.Set("revision", revision)
	}
	response, err := c.huggingFaceVariants(ctx, q)
	if err != nil {
		return nil, err
	}
	model := metadata.Discovery{Provider: constants.RepoHuggingFace, APIID: response.ModelID, Compatibility: response.Compatibility}
	if err := CheckDiscoverySelection(model, engine, modelID, revision, nil); err != nil {
		return nil, err
	}
	response.Variants = slices.DeleteFunc(response.Variants, func(v metadata.GGUFVariant) bool {
		return !slices.Contains(response.Compatibility.Files, v.File)
	})
	return response, nil
}

// GetManualHuggingFaceVariants previews a repository for an explicitly chosen engine without a release catalog match.
func (c *Client) GetManualHuggingFaceVariants(ctx context.Context, reference, engine, revision string) (*metadata.HuggingFaceVariantsResponse, error) {
	id, file, err := metadata.ParseHuggingFaceReference(reference)
	if err != nil {
		return nil, err
	}
	q := url.Values{"id": {reference}, "engine": {engine}, "manual": {"true"}}
	if revision != "" {
		q.Set("revision", revision)
	}
	response, err := c.huggingFaceVariants(ctx, q)
	if err != nil {
		return nil, err
	}
	selection := response.ManualSelection
	if !metadata.SameHuggingFaceID(response.ModelID, id) || response.Compatibility != nil || engine == "" || selection == nil || selection.Engine != engine ||
		selection.Runtime == "" || selection.Version != "" || !metadata.ValidHuggingFaceRevision(selection.Revision) || revision != "" && selection.Revision != revision {
		return nil, fmt.Errorf("the coordinator could not confirm the manual selection for %s on %s", id, engine)
	}
	if file != "" && (selection.Format != metadata.FormatGGUF || len(selection.Files) != 1 || selection.Files[0] != file ||
		len(response.Variants) != 1 || response.Variants[0].File != file) {
		return nil, fmt.Errorf("the coordinator did not confirm the linked GGUF file %s in %s", file, id)
	}
	switch selection.Format {
	case metadata.FormatGGUF:
		response.Variants = slices.DeleteFunc(response.Variants, func(v metadata.GGUFVariant) bool {
			return v.File == "" || v.Architecture == "" || !slices.Contains(selection.Files, v.File)
		})
		if len(response.Variants) == 0 {
			return nil, fmt.Errorf("no selectable GGUF files were returned for %s", id)
		}
	case metadata.FormatMLX, metadata.FormatSafetensors:
		if selection.Architecture == "" || len(selection.Files) != 0 || len(response.Variants) != 0 {
			return nil, fmt.Errorf("the coordinator returned an incomplete directory selection for %s", id)
		}
	default:
		return nil, fmt.Errorf("the coordinator returned an unknown checkpoint format for %s", id)
	}
	return response, nil
}

func (c *Client) huggingFaceVariants(ctx context.Context, q url.Values) (*metadata.HuggingFaceVariantsResponse, error) {
	var envelope struct {
		Data metadata.HuggingFaceVariantsResponse `json:"data"`
	}
	if err := c.doContextJSON(ctx, "GET", apipath.RegistriesHuggingFaceVariants+"?"+q.Encode(), nil, &envelope, "get variants"); err != nil {
		return nil, err
	}
	return &envelope.Data, nil
}

// GetOllamaTags fetches the server-owned Ollama catalog.
func (c *Client) GetOllamaTags(ctx context.Context, modelID string) (*metadata.OllamaTags, error) {
	var envelope struct {
		Data metadata.OllamaTags `json:"data"`
	}
	if err := c.doContextJSON(ctx, "GET", apipath.RegistriesOllamaTags+"?id="+url.QueryEscape(modelID), nil, &envelope, "get Ollama tags"); err != nil {
		return nil, err
	}
	return &envelope.Data, nil
}
