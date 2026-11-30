package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"golang.org/x/sync/errgroup"
)

const (
	directoryPageSize         = 16
	ggufPageSize              = 8
	engineConcurrency         = 4
	weightIndexLimit          = 4 << 20
	maxSecondaryWeightIndexes = 8
)

type checkpointIndex struct {
	Weights map[string]string `json:"weight_map"`
}

// SearchEngineModels returns only repositories with a verified installable model.
// Filtering consumes a bounded Hub page. Even an empty page can carry its next cursor.
func (c *Client) SearchEngineModels(ctx context.Context, params SearchParams, profile EngineProfile) (*SearchResponse[ModelInfo], error) {
	params.Provider = ProviderHuggingFace
	if err := params.Validate(); err != nil {
		return nil, err
	}
	params.engineFilter = profile.Format()
	if params.engineFilter == "" || profile.manual {
		return nil, fmt.Errorf("engine has no discovery profile")
	}
	maxPage := directoryPageSize
	if params.engineFilter == metadata.FormatGGUF {
		maxPage = ggufPageSize
	}
	if params.Pagination.Limit == 0 || params.Pagination.Limit > maxPage {
		params.Pagination.Limit = maxPage
	}
	params.Full = true
	page, err := c.SearchModels(ctx, params)
	if err != nil {
		return nil, err
	}
	page.Results = page.Results[:min(maxPage, len(page.Results))]
	group, work := errgroup.WithContext(ctx)
	group.SetLimit(engineConcurrency)
	for i := range page.Results {
		row := &page.Results[i]
		group.Go(func() error {
			if !metadata.ValidHuggingFaceID(row.ID) || !ValidDiscoveryRevision(row.SHA) ||
				(profile.Format() != metadata.FormatGGUF && row.Safetensors == nil) {
				return nil
			}
			// The list API omits sizes even with blobs=true. Verify that every
			// required file exists at this revision before admitting the row.
			listing, err := c.engineRepo(work, row.ID, row.SHA)
			if err != nil || listing == nil {
				return err
			}
			row.ID = listing.ID
			row.Compatibility, err = c.checkEvidence(work, listing, profile, true, "")
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	page.Results = slices.DeleteFunc(page.Results, func(row ModelInfo) bool { return row.Compatibility == nil })
	page.Total = len(page.Results)
	return page, nil
}

// CheckEngineModel reads fresh evidence at a specific commit, or at the current
// repository head when revision is empty. An unsupported or inaccessible model
// has nil evidence; transient registry and network failures return errors.
func (c *Client) CheckEngineModel(ctx context.Context, modelID, revision string, profile EngineProfile) (*metadata.DiscoveryCompatibility, error) {
	if profile.manual {
		return nil, fmt.Errorf("verified discovery requires a release profile")
	}
	return c.checkEngineModel(ctx, modelID, revision, profile, "")
}

// CheckManualEngineModel inspects a direct selection at one Hub revision. Its
// result describes the files to install and makes no engine release claim.
func (c *Client) CheckManualEngineModel(ctx context.Context, modelID, revision string, profile EngineProfile) (*metadata.DiscoveryCompatibility, error) {
	if !profile.manual {
		return nil, fmt.Errorf("a direct import requires a manual engine profile")
	}
	return c.checkEngineModel(ctx, modelID, revision, profile, "")
}

// CheckManualEngineFile inspects one exact GGUF or first shard, including a
// variant outside the bounded repository preview.
func (c *Client) CheckManualEngineFile(ctx context.Context, modelID, revision string, profile EngineProfile, file string) (*metadata.DiscoveryCompatibility, error) {
	if !profile.manual || profile.Format() != metadata.FormatGGUF {
		return nil, fmt.Errorf("a file can only be selected for a direct GGUF import")
	}
	if !metadata.ValidHuggingFaceGGUFPath(file) {
		return nil, fmt.Errorf("invalid GGUF repository file path")
	}
	return c.checkEngineModel(ctx, modelID, revision, profile, file)
}

func (c *Client) checkEngineModel(ctx context.Context, modelID, revision string, profile EngineProfile, file string) (*metadata.DiscoveryCompatibility, error) {
	if !metadata.ValidHuggingFaceID(modelID) || revision != "" && !ValidDiscoveryRevision(revision) {
		return nil, fmt.Errorf("invalid Hugging Face repository or discovery revision")
	}
	if profile.Format() == "" {
		return nil, fmt.Errorf("engine has no discovery profile")
	}
	row, err := c.engineRepo(ctx, modelID, revision)
	if err != nil || row == nil {
		return nil, err
	}
	return c.checkEvidence(ctx, row, profile, false, file)
}

func (c *Client) engineRepo(ctx context.Context, modelID, revision string) (*ModelInfo, error) {
	address := strings.TrimRight(c.baseURL, "/") + "/" + modelID
	if revision != "" {
		address += "/revision/" + revision
	}
	values := url.Values{"blobs": {"true"}, "expand": {"sha", "siblings", "library_name", "pipeline_tag", "tags", "safetensors", "gguf"}}
	resp, err := c.evidenceResponse(ctx, address+"?"+values.Encode(), 0)
	if err != nil || resp == nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var row ModelInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&row); err != nil {
		return nil, fmt.Errorf("invalid Hugging Face repository metadata: %w", err)
	}
	if !metadata.SameHuggingFaceID(row.ID, modelID) || revision != "" && revision != row.SHA {
		return nil, nil
	}
	return &row, nil
}

func (c *Client) checkEvidence(ctx context.Context, row *ModelInfo, profile EngineProfile, searchPage bool, file string) (*metadata.DiscoveryCompatibility, error) {
	if !metadata.ValidHuggingFaceID(row.ID) || !ValidDiscoveryRevision(row.SHA) || ambiguousRepoPaths(row.Siblings) {
		return nil, nil
	}
	proof := &metadata.DiscoveryCompatibility{
		RepositoryID: row.ID,
		Engine:       profile.engine, Runtime: profile.engine, Version: profile.version, Revision: row.SHA, Format: profile.Format(),
	}
	if proof.Format == metadata.FormatGGUF {
		files, err := c.compatibleGGUF(ctx, row, profile, searchPage, file)
		if err != nil || len(files) == 0 {
			return nil, err
		}
		proof.FileArchitectures = make(map[string]string, len(files))
		for _, item := range files {
			proof.Files = append(proof.Files, item.file)
			proof.FileArchitectures[item.file] = item.architecture
		}
		return proof, nil
	}
	if !directoryWeights(row) {
		return nil, nil
	}
	var cfg checkpointConfig
	seen, err := c.readEvidenceJSON(ctx, row, "config.json", 1<<20, profile.manual, &cfg)
	if err != nil || !seen || !compatibleCheckpoint(row, cfg, profile, proof) {
		return nil, err
	}
	if repoFileSize(row, "model.safetensors.index.json") >= 0 {
		if !hasRepoFile(row, "model.safetensors.index.json") {
			return nil, nil
		}
		var index checkpointIndex
		ok, err := c.readEvidenceJSON(ctx, row, "model.safetensors.index.json", weightIndexLimit, profile.manual, &index)
		if err != nil || !ok || !indexedWeightsPresent(row, index.Weights, proof.Runtime) {
			return nil, err
		}
	} else if !unambiguousDirectory(row, map[string]bool{"model.safetensors": true}) {
		return nil, nil
	}
	if ok, err := c.extraIndexesComplete(ctx, row); err != nil || !ok {
		return nil, err
	}
	proof.Architecture = cfg.ModelType
	return proof, nil
}

// A whole-directory download includes secondary weight indexes. The worker
// checks each index relative to its own directory even when the selected
// engine only loads the primary safetensors. Dual PyTorch releases are common.
func (c *Client) extraIndexesComplete(ctx context.Context, row *ModelInfo) (bool, error) {
	var checked int
	for _, file := range row.Siblings {
		name := file.Rfilename
		if name == "model.safetensors.index.json" || !strings.HasSuffix(name, ".safetensors.index.json") && !strings.HasSuffix(name, ".bin.index.json") {
			continue
		}
		if checked >= maxSecondaryWeightIndexes || file.Size <= 0 || file.Size > weightIndexLimit || !validCheckpointPath(name) {
			return false, nil
		}
		checked++
		var index checkpointIndex
		ok, err := c.readEvidenceJSON(ctx, row, name, weightIndexLimit, true, &index)
		if err != nil || !ok || !index.shardsPresent(row, name) {
			return false, err
		}
	}
	return true, nil
}

func (index checkpointIndex) shardsPresent(row *ModelInfo, name string) bool {
	files := make(map[string]bool)
	format := path.Ext(strings.TrimSuffix(name, ".index.json"))
	minSize := 1.0
	if format == ".safetensors" {
		minSize = 9 // Eight bytes of header length precede the tensor definitions.
	}
	for _, shard := range index.Weights {
		if files[shard] {
			continue
		}
		if !validCheckpointPath(shard) || path.Ext(shard) != format || repoFileSize(row, path.Join(path.Dir(name), shard)) < minSize {
			return false
		}
		files[shard] = true
	}
	return len(files) > 0 && completeTensorSets(files)
}

func validCheckpointPath(name string) bool {
	return fs.ValidPath(name) && !strings.ContainsAny(name, "\\:\x00")
}

// evidenceResponse retains the configured origin and credentials for Hub API
// calls. Weight headers use the unsigned redirect policy shared with downloads.
func (c *Client) evidenceResponse(ctx context.Context, address string, rangeBytes int64) (*http.Response, error) {
	req, err := c.newRequest(ctx, address)
	if err != nil {
		return nil, err
	}
	client := c.httpClient
	if rangeBytes > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", rangeBytes-1))
		client = c.fileClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("reading Hugging Face model evidence: %w", err)
	}
	if resp.StatusCode == http.StatusOK || rangeBytes > 0 && resp.StatusCode == http.StatusPartialContent {
		return resp, nil
	}
	_ = resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return nil, nil
	}
	return nil, fmt.Errorf("model evidence from Hugging Face returned HTTP %d", resp.StatusCode)
}

func (c *Client) repoFileURL(row *ModelInfo, endpoint, name string) string {
	// BaseURL is the Hub models API. Taking its parent origin keeps API and
	// file paths on the same configured mirror in both client construction modes.
	origin := strings.TrimSuffix(strings.TrimRight(c.baseURL, "/"), "/api/models")
	parts := strings.Split(name, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return origin + "/" + row.ID + "/" + endpoint + "/" + row.SHA + "/" + strings.Join(parts, "/")
}

func (c *Client) readEvidenceJSON(ctx context.Context, row *ModelInfo, name string, limit int64, resolveLFS bool, dest any) (bool, error) {
	read := func(endpoint string, rangeBytes int64) ([]byte, error) {
		resp, err := c.evidenceResponse(ctx, c.repoFileURL(row, endpoint, name), rangeBytes)
		if err != nil || resp == nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		return io.ReadAll(io.LimitReader(resp.Body, limit+1))
	}
	data, err := read("raw", 0)
	if resolveLFS && err == nil && bytes.HasPrefix(data, []byte("version https://git-lfs.github.com/spec/v1\n")) {
		// Some publishers store even their JSON indexes in LFS. Resolve the
		// same pinned Hub path via the bounded, credential-safe file client.
		data, err = read("resolve", limit+1)
	}
	if err != nil {
		return false, err
	}
	return int64(len(data)) <= limit && json.Unmarshal(data, dest) == nil, nil
}

// Case-insensitive worker volumes must be able to represent every selected
// path. A second spelling of a file could install different bytes at that path.
func ambiguousRepoPaths(siblings []hfSibling) bool {
	seen := make(map[string]bool, len(siblings))
	for _, f := range siblings {
		name := strings.ToLower(f.Rfilename)
		if seen[name] {
			return true
		}
		seen[name] = true
	}
	return false
}

func hasRepoFile(row *ModelInfo, name string) bool {
	return repoFileSize(row, name) > 0
}

func repoFileSize(row *ModelInfo, name string) float64 {
	for _, f := range row.Siblings {
		if f.Rfilename == name {
			return f.Size
		}
	}
	return -1
}

func indexedWeightsPresent(row *ModelInfo, weights map[string]string, runtime string) bool {
	if len(weights) == 0 {
		return false
	}
	files := make(map[string]bool, len(row.Siblings))
	for _, file := range row.Siblings {
		files[file.Rfilename] = file.Size > 8
	}
	referenced := make(map[string]bool)
	for _, name := range weights {
		if !files[name] || path.Base(name) != name || !strings.HasSuffix(name, ".safetensors") {
			return false
		}
		// MLX-LM loads the model*.safetensors glob, including when an index is present.
		if runtime == "mlx" && !strings.HasPrefix(name, "model") {
			return false
		}
		referenced[name] = true
	}
	return completeTensorSets(referenced) && unambiguousDirectory(row, referenced)
}
