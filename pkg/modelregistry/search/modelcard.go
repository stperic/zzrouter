package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/stperic/common/httpclient"

	"github.com/stperic/zzrouter/pkg/config/backend"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"

	"gopkg.in/yaml.v3"
)

// huggingFaceAPIBase is the HF model-card endpoint prefix. Only
// getHuggingFaceModelCard uses it; kept local to this file rather than
// globally exported.
const huggingFaceAPIBase = "https://huggingface.co/api/models/"

// ModelCard represents a model's card/information.
type ModelCard struct {
	Provider        Provider       `json:"provider"`
	ModelID         string         `json:"model_id"`
	Name            string         `json:"name"`
	Description     string         `json:"description,omitempty"`
	README          string         `json:"readme,omitempty"`
	Tags            []string       `json:"tags,omitempty"`
	License         string         `json:"license,omitempty"`
	Author          string         `json:"author,omitempty"`
	Size            int64          `json:"size,omitempty"` // Size in bytes
	PipelineTag     string         `json:"pipeline_tag,omitempty"`
	Downloads       int            `json:"downloads,omitempty"`
	Likes           int            `json:"likes,omitempty"`
	CreatedAt       string         `json:"created_at,omitempty"`
	UpdatedAt       string         `json:"updated_at,omitempty"`
	URL             string         `json:"url,omitempty"`      // Model page URL
	Siblings        []hfSibling    `json:"siblings,omitempty"` // Files in the repository
	LibraryName     string         `json:"library_name,omitempty"`
	CardData        map[string]any `json:"card_data,omitempty"`
	GGUF            any            `json:"gguf,omitempty"`
	Safetensors     any            `json:"safetensors,omitempty"`
	InputTypes      []string       `json:"input_types,omitempty"`
	ParameterSizes  []string       `json:"parameter_sizes,omitempty"`
	VariantCount    int            `json:"variant_count,omitempty"`
	HasCloud        bool           `json:"has_cloud,omitempty"`
	readmeThrottled bool
}

// GetCloudModelRaw returns the raw provider response for a cloud model as a
// map, preserving provider-specific fields (Anthropic capabilities,
// created_at, etc.) that the ModelCard struct drops.
func GetCloudModelRaw(ctx context.Context, provider Provider, modelID string, target *backend.Resolved, fullDescription bool) (map[string]any, error) {
	matches, err := selectCloudModels(ctx, target, 1, func(model map[string]any) bool { return cloudAPIID(provider, model) == modelID })
	if err != nil {
		return nil, fmt.Errorf("cloud model lookup failed: %w", err)
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("%w: %s in %s", ErrModelNotFound, modelID, provider)
	}
	model := matches[0]
	rows := []any{model}
	NormalizeCloudResults(provider, rows)
	EnrichCloudResultsWithURL(rows, provider)
	if preview, ok := model["description"].(string); ok && fullDescription && provider == "openrouter" {
		model["description"] = expandOpenRouterDescription(ctx, target.Endpoint, modelID, preview)
	}
	return model, nil
}

// getCloudModelCard builds a ModelCard from the raw cloud-provider response.
// Callers wanting full provider detail should use GetCloudModelRaw.
func getCloudModelCard(ctx context.Context, provider Provider, modelID string, target *backend.Resolved) (*ModelCard, error) {
	raw, err := GetCloudModelRaw(ctx, provider, modelID, target, false)
	if err != nil {
		return nil, err
	}

	card := &ModelCard{
		Provider: provider,
		ModelID:  modelID,
		Name:     modelID,
	}
	if v, _ := raw["owned_by"].(string); v != "" {
		card.Author = v
	}
	if v, _ := raw["display_name"].(string); v != "" {
		card.Name = v
	}
	if v, _ := raw["description"].(string); v != "" {
		card.Description = v
	}
	if v, ok := raw["created"].(float64); ok && v > 0 {
		card.CreatedAt = time.Unix(int64(v), 0).Format(time.RFC3339)
	}
	if v, _ := raw["created_at"].(string); v != "" {
		card.CreatedAt = v
	}
	if v, _ := raw["url"].(string); v != "" {
		card.URL = v
	}

	return card, nil
}

// getHuggingFaceModelCard retrieves a model card from Hugging Face Hub.
func (c *Client) getHuggingFaceModelCard(ctx context.Context, modelID, revision string) (*ModelCard, error) {
	if !metadata.ValidHuggingFaceID(modelID) {
		return nil, fmt.Errorf("invalid Hugging Face repository identifier")
	}
	pinned := revision != ""
	address := huggingFaceAPIBase + modelID + "?full=true"
	if revision != "" {
		address = huggingFaceAPIBase + modelID + "/revision/" + revision + "?blobs=true"
	} else {
		revision = "main"
	}
	req, err := c.newRequest(ctx, address)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	resp, err := c.discoveryRequestWithRetry(ctx, c.httpClient, req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch model info: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %s", ErrModelNotFound, modelID)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("hugging Face API returned status %d for model %s", resp.StatusCode, modelID)
	}

	var hfModel ModelInfo
	var body io.Reader = resp.Body
	if pinned {
		body = io.LimitReader(body, 8<<20)
	}
	if err := json.NewDecoder(body).Decode(&hfModel); err != nil {
		return nil, fmt.Errorf("failed to parse model info: %w", err)
	}

	if !metadata.SameHuggingFaceID(hfModel.ID, modelID) || pinned && hfModel.SHA != revision {
		return nil, fmt.Errorf("registry returned a different model or revision for %s", modelID)
	}
	modelID = hfModel.ID
	readmeContent, readmeThrottled := c.huggingFaceREADME(ctx, modelID, revision)
	description, capabilities := extractHFDescriptionAndCapabilities(readmeContent)

	// Metadata from CardData first; YAML frontmatter is the fallback.
	var license string
	var yamlTags []string
	if hfModel.CardData != nil {
		if lic, ok := hfModel.CardData["license"].(string); ok {
			license = lic
		}
		if tags, ok := hfModel.CardData["tags"].([]any); ok {
			for _, tag := range tags {
				if tagStr, ok := tag.(string); ok {
					yamlTags = append(yamlTags, tagStr)
				}
			}
		}
	}
	if license == "" || len(yamlTags) == 0 {
		yamlData := parseYAMLFrontmatter(readmeContent)
		if yamlData != nil {
			if lic, ok := yamlData["license"].(string); ok && license == "" {
				license = lic
			}
			if tags, ok := yamlData["tags"].([]any); ok && len(yamlTags) == 0 {
				for _, tag := range tags {
					if tagStr, ok := tag.(string); ok {
						yamlTags = append(yamlTags, tagStr)
					}
				}
			}
		}
	}

	author := ""
	if parts := strings.Split(modelID, "/"); len(parts) == 2 {
		author = parts[0]
	}

	allTags := hfModel.Tags
	allTags = append(allTags, yamlTags...)
	allTags = append(allTags, capabilities...)

	var totalSize int64
	if hfModel.Siblings != nil {
		for _, sibling := range hfModel.Siblings {
			totalSize += int64(sibling.Size)
		}
	}

	modelCard := &ModelCard{
		Provider:        ProviderHuggingFace,
		ModelID:         modelID,
		Name:            hfModel.ID,
		Description:     description,
		README:          readmeContent,
		Tags:            allTags,
		License:         license,
		Author:          author,
		Size:            totalSize,
		PipelineTag:     hfModel.PipelineTag,
		Downloads:       hfModel.Downloads,
		Likes:           hfModel.Likes,
		CreatedAt:       hfModel.CreatedAt,
		UpdatedAt:       hfModel.LastModified,
		Siblings:        hfModel.Siblings,
		LibraryName:     hfModel.LibraryName,
		CardData:        hfModel.CardData,
		GGUF:            hfModel.GGUF,
		Safetensors:     hfModel.Safetensors,
		readmeThrottled: readmeThrottled,
	}

	validateModelCard(modelCard)
	return modelCard, nil
}

// huggingFaceREADME loads the optional README at the same revision as its card.
func (c *Client) huggingFaceREADME(ctx context.Context, modelID, revision string) (string, bool) {
	req, err := c.newRequest(ctx, fmt.Sprintf("https://huggingface.co/%s/resolve/%s/README.md", modelID, revision))
	if err != nil {
		return "", false
	}
	resp, err := c.discoveryRequestWithRetry(ctx, c.fileClient, req)
	if err != nil {
		var limited *HubRateLimitError
		return "", errors.As(err, &limited)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	content, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", false
	}
	return string(content), false
}

// getOllamaModelCard retrieves a family or an exact published version from the library.
func getOllamaModelCard(ctx context.Context, modelName string) (*ModelCard, error) {
	models, err := GetOllamaModels(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch Ollama models: %w", err)
	}
	client := httpclient.SameOrigin(&http.Client{Timeout: httpTimeout})
	return ollamaLibraryCard(ctx, client, models, modelName)
}

func ollamaLibraryCard(ctx context.Context, client *http.Client, models []OllamaModelInfo, modelName string) (*ModelCard, error) {
	family, tag, tagged := strings.Cut(modelName, ":")
	i := slices.IndexFunc(models, func(model OllamaModelInfo) bool { return strings.EqualFold(model.Name, family) })
	if i < 0 || (tagged && tag == "") {
		return nil, fmt.Errorf("%w: %s in Ollama registry", ErrModelNotFound, modelName)
	}
	foundModel := models[i]
	if tagged {
		tags, err := getOllamaModelTags(ctx, client, foundModel.Name)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(tags, func(t OllamaTagInfo) bool { return t.Name == tag }) {
			return nil, fmt.Errorf("%w: %s in Ollama registry", ErrModelNotFound, modelName)
		}
	}

	description, capabilities, inputTypes, modelURL := scrapeOllamaModelPage(ctx, client, foundModel.Name)
	if description == "" {
		description = foundModel.Description
	}
	if modelURL == "" {
		modelURL = foundModel.URL
	}
	updatedAt := foundModel.ModifiedAt
	if !foundModel.UpdatedAt.IsZero() {
		updatedAt = foundModel.UpdatedAt.Format(time.RFC3339)
	}
	if len(capabilities) == 0 {
		capabilities = foundModel.Capabilities
	}

	return &ModelCard{
		Provider:       ProviderOllama,
		ModelID:        modelName,
		Name:           foundModel.Name,
		Description:    description,
		Size:           foundModel.Size,
		Downloads:      foundModel.Pulls,
		Tags:           capabilities,
		URL:            modelURL,
		UpdatedAt:      updatedAt,
		InputTypes:     inputTypes,
		ParameterSizes: foundModel.ParameterSizes,
		VariantCount:   foundModel.Tags,
		HasCloud:       foundModel.HasCloud,
	}, nil
}

// scrapeOllamaModelPage fetches the Ollama library page and pulls out the
// description, capability badges, inferred input types, and canonical URL.
// Best-effort — returns empty values if anything goes wrong.
func scrapeOllamaModelPage(ctx context.Context, client *http.Client, modelName string) (description string, capabilities []string, inputTypes []string, modelURL string) {
	url := fmt.Sprintf("https://ollama.com/library/%s", modelName)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", nil, nil, ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, nil, ""
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", nil, nil, ""
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", nil, nil, ""
	}

	htmlContent := string(body)

	if matches := regexp.MustCompile(`<meta name="description" content="([^"]*)"`).FindStringSubmatch(htmlContent); len(matches) > 1 {
		description = matches[1]
	}

	if matches := regexp.MustCompile(`<meta property="og:url" content="([^"]*)"`).FindStringSubmatch(htmlContent); len(matches) > 1 {
		modelURL = matches[1]
		if !strings.Contains(modelURL, "/library/") {
			modelURL = fmt.Sprintf("https://ollama.com/library/%s", modelName)
		}
	} else {
		modelURL = fmt.Sprintf("https://ollama.com/library/%s", modelName)
	}

	capabilities = extractOllamaBadges(htmlContent, ollamaCapabilityRegex)

	content := strings.ToLower(description)
	inputTypes = append(inputTypes, "text")
	if strings.Contains(content, "multimodal") ||
		strings.Contains(content, "vision") ||
		strings.Contains(content, "image") ||
		strings.Contains(content, "visual") ||
		strings.Contains(content, "llava") ||
		modelName == "llava" {
		inputTypes = append(inputTypes, "image")
	}

	return description, capabilities, inputTypes, modelURL
}

// extractHFDescriptionAndCapabilities scrapes description and capability
// keywords from a HuggingFace README body.
//
//nolint:gocyclo,cyclop // keyword-matching pass with one branch per capability category
func extractHFDescriptionAndCapabilities(readmeContent string) (description string, capabilities []string) {
	if readmeContent == "" {
		return "", nil
	}

	content := strings.ToLower(readmeContent)
	if strings.Contains(content, "tool") || strings.Contains(content, "function call") {
		capabilities = append(capabilities, "tools")
	}
	if strings.Contains(content, "think") || strings.Contains(content, "reason") || strings.Contains(content, "chain of thought") {
		capabilities = append(capabilities, "thinking")
	}

	lines := strings.Split(readmeContent, "\n")
	var descriptionLines []string
	inFrontmatter := false
	for _, line := range lines {
		line = strings.TrimSpace(line)

		if line == "---" {
			inFrontmatter = !inFrontmatter
			continue
		}
		if inFrontmatter {
			continue
		}

		if strings.HasPrefix(line, "<!--") && strings.HasSuffix(line, "-->") {
			continue
		}
		if strings.HasPrefix(line, "<!--") {
			continue
		}
		if strings.HasSuffix(line, "-->") {
			continue
		}

		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "<") && strings.HasSuffix(line, ">") {
			continue
		}
		if strings.Contains(line, "<img") || strings.Contains(line, "<div") || strings.Contains(line, "<hr") {
			continue
		}

		if strings.HasPrefix(line, "#") {
			if strings.HasPrefix(line, "##") || strings.HasPrefix(line, "###") {
				continue
			}
			line = strings.TrimSpace(strings.TrimPrefix(line, "#"))
		}

		if strings.Contains(line, "shields.io") || strings.Contains(line, "badge") {
			continue
		}

		if strings.HasPrefix(line, "##") ||
			strings.HasPrefix(line, "```") ||
			strings.Contains(strings.ToLower(line), "usage") ||
			strings.Contains(strings.ToLower(line), "example") ||
			strings.Contains(strings.ToLower(line), "installation") ||
			strings.Contains(strings.ToLower(line), "quick start") ||
			strings.Contains(strings.ToLower(line), "getting started") {
			break
		}

		if len(line) < 10 && (strings.Contains(line, "http") || !strings.Contains(line, " ")) {
			continue
		}

		if len(descriptionLines) < 20 {
			descriptionLines = append(descriptionLines, line)
		}
	}

	description = strings.Join(descriptionLines, " ")
	description = strings.TrimSpace(description)
	description = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`).ReplaceAllString(description, "$1")
	description = regexp.MustCompile(`\s+`).ReplaceAllString(description, " ")

	if len(description) > 10000 {
		description = description[:10000] + "..."
	}

	return description, capabilities
}

// validateModelCard sanitizes a ModelCard in place: trims/dedupes tags and
// enforces size limits on description + README so a pathological upstream
// response can't balloon memory.
func validateModelCard(card *ModelCard) {
	if card == nil {
		return
	}

	// Tag cleanup: trim, drop overly long tags, dedupe preserving order.
	var cleanTags []string
	for _, tag := range card.Tags {
		tag = strings.TrimSpace(tag)
		if tag != "" && len(tag) <= 100 {
			cleanTags = append(cleanTags, tag)
		}
	}
	seen := make(map[string]bool)
	var uniqueTags []string
	for _, tag := range cleanTags {
		if !seen[tag] {
			seen[tag] = true
			uniqueTags = append(uniqueTags, tag)
		}
	}
	card.Tags = uniqueTags

	// Description + README size caps.
	if len(card.Description) > 10000 {
		card.Description = card.Description[:10000] + "..."
	}
	if len(card.README) > 1000000 {
		card.README = card.README[:1000000] + "\n\n[README truncated due to size]"
	}
}

// parseYAMLFrontmatter extracts and parses YAML frontmatter from a markdown
// body. Handles the standard "---" delimiter form; falls back to a best-
// effort scan when the closing delimiter is missing.
func parseYAMLFrontmatter(content string) map[string]any {
	if content == "" {
		return nil
	}

	lines := strings.Split(content, "\n")
	var yamlLines []string
	inFrontmatter := false
	frontmatterStart := -1

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" {
			if !inFrontmatter {
				inFrontmatter = true
				frontmatterStart = i
				continue
			}
			yamlLines = lines[frontmatterStart+1 : i]
			break
		}
	}

	// Fallback: frontmatter without a closing "---"
	if len(yamlLines) == 0 && inFrontmatter && frontmatterStart >= 0 {
		for i := frontmatterStart + 1; i < len(lines); i++ {
			line := strings.TrimSpace(lines[i])
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if !strings.Contains(line, ":") && !strings.HasPrefix(line, "-") {
				yamlLines = lines[frontmatterStart+1 : i]
				break
			}
		}
		if len(yamlLines) == 0 {
			yamlLines = lines[frontmatterStart+1:]
		}
	}

	if len(yamlLines) == 0 {
		return nil
	}

	yamlContent := strings.Join(yamlLines, "\n")
	var data map[string]any
	if err := yaml.Unmarshal([]byte(yamlContent), &data); err != nil {
		yamlContent = strings.TrimSpace(yamlContent)
		if yamlContent == "" {
			return nil
		}
		if err2 := yaml.Unmarshal([]byte(yamlContent), &data); err2 != nil {
			return nil
		}
	}

	return data
}
