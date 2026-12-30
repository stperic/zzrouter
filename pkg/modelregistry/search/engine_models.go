package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"golang.org/x/sync/errgroup"
)

const (
	defaultDirectoryPageSize  = 16
	defaultGGUFPageSize       = 8
	engineConcurrency         = 12
	directoryCandidateBudget  = 768
	ggufCandidateBudget       = 384
	maxHubCandidateBatch      = 96 // Bound the size of one expanded Hub listing.
	maxDirectoryHubRequests   = 16
	maxGGUFHubRequests        = 8
	enginePageFillTimeout     = 12 * time.Second
	weightIndexLimit          = 4 << 20
	maxSecondaryWeightIndexes = 8
)

type checkpointIndex struct {
	Weights map[string]string `json:"weight_map"`
}

// SearchEngineModels returns only repositories with a verified installable model.
// It scans bounded Hub batches. Even an empty page can carry its next cursor.
// A failed top-up can return a verified prefix and its continuation with the error.
func (c *Client) SearchEngineModels(ctx context.Context, params SearchParams, profile EngineProfile) (*SearchResponse[ModelInfo], error) {
	params.Provider = ProviderHuggingFace
	if err := params.Validate(); err != nil {
		return nil, err
	}
	params.engineFilter = profile.Format()
	if params.engineFilter == "" || profile.manual {
		return nil, fmt.Errorf("engine has no discovery profile")
	}
	profile.NormalizeCatalogSearch(&params)
	if params.Search == "" && params.NamePattern != "" {
		params.Search = metadata.ModelNameSearchAnchor(params.NamePattern)
	}
	profile.scopeBrowse(&params)
	limit := params.Pagination.Limit
	firstBatch, maxBatch := defaultDirectoryPageSize, maxHubCandidateBatch
	candidateBudget, maxRequests := min(max(96, 10*limit), directoryCandidateBudget), maxDirectoryHubRequests
	if params.engineFilter == metadata.FormatGGUF {
		// Fit each GGUF batch in the verification pool. Commit its cursor
		// before starting another batch so a timeout preserves progress.
		firstBatch, maxBatch = defaultGGUFPageSize, engineConcurrency
		candidateBudget, maxRequests = min(max(24, 4*limit), ggufCandidateBudget), maxGGUFHubRequests
	}
	if limit > firstBatch {
		maxRequests *= 2
	}
	tags := params.Filter
	if strings.EqualFold(params.TagLogic, "OR") && len(tags) > 1 {
		// The Hub intersects tag filters. Match the union within the format catalog.
		params.Filter = nil
	}
	fillCtx, cancel := context.WithTimeout(ctx, enginePageFillTimeout)
	defer cancel()
	// Establish a recoverable prefix before scanning larger batches. If a
	// later batch fails, its starting cursor still follows verified results.
	params.Pagination.Limit = min(limit, firstBatch)
	visited := make(map[string]bool)
	result, err := c.verifyEngineBatch(fillCtx, params, profile, tags, visited)
	if err != nil {
		return nil, err
	}
	// Small final batches preserve the Hub cursor without skipping any rows.
	// Budget separately for candidate checks and for the requests needed to get them.
	result.Limit = limit
	seen := make(map[string]struct{})
	result.Results = appendNewEngineModels(result.Results[:0], result.Results, seen)
	candidateBudget -= params.Pagination.Limit
	for request := 1; request < maxRequests && candidateBudget > 0 && result.HasMore && len(result.Results) < limit; request++ {
		batchSize := min(limit-len(result.Results), candidateBudget, maxBatch)
		params.Pagination = PaginationParams{Limit: batchSize, Cursor: result.Cursor.Next}
		candidateBudget -= batchSize
		page, err := c.verifyEngineBatch(fillCtx, params, profile, tags, visited)
		if err != nil {
			timedOut := errors.Is(err, context.DeadlineExceeded) && fillCtx.Err() == context.DeadlineExceeded
			if (timedOut || len(result.Results) > 0) && ctx.Err() == nil {
				result.Total = len(result.Results)
				return result, err
			}
			return nil, err
		}
		result.Results = appendNewEngineModels(result.Results, page.Results, seen)
		result.Incomplete = result.Incomplete || page.Incomplete
		result.HasMore = page.HasMore
		result.Cursor.Next = ""
		if page.Cursor != nil {
			result.Cursor.Next = page.Cursor.Next
		}
	}
	result.Total = len(result.Results)
	return result, nil
}

func appendNewEngineModels(out, candidates []ModelInfo, seen map[string]struct{}) []ModelInfo {
	for _, model := range candidates {
		key := strings.ToLower(model.ID)
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, model)
	}
	return out
}

func (c *Client) verifyEngineBatch(ctx context.Context, params SearchParams, profile EngineProfile, tags []string, visited map[string]bool) (*SearchResponse[ModelInfo], error) {
	page, err := c.SearchModels(ctx, params)
	if err != nil {
		return nil, err
	}
	if len(page.Results) > params.Pagination.Limit {
		return nil, errors.New("more candidates returned than requested from Hugging Face")
	}
	visited[params.Pagination.Cursor] = true
	if page.HasMore && visited[page.Cursor.Next] {
		return nil, errors.New("repeated discovery cursor from Hugging Face")
	}
	if len(tags) > 0 {
		page.Results = FilterModelsByTags(page.Results, tags, params.TagLogic)
	}
	group, work := errgroup.WithContext(ctx)
	group.SetLimit(engineConcurrency)
	var incomplete atomic.Bool
	for i := range page.Results {
		row := &page.Results[i]
		if params.NamePattern != "" && !metadata.MatchesModelName(row.ID, params.NamePattern) {
			continue
		}
		group.Go(func() error {
			if !metadata.ValidHuggingFaceID(row.ID) || !ValidDiscoveryRevision(row.SHA) ||
				(profile.Format() != metadata.FormatGGUF && row.Safetensors == nil) {
				return nil
			}
			if profile.Format() != metadata.FormatGGUF && !rankedDirectoryCanMatch(row, profile.Format()) {
				return nil
			}
			complete, err := c.verifyCatalogModel(work, row, profile)
			if !complete {
				incomplete.Store(true)
			}
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	page.Results = slices.DeleteFunc(page.Results, func(row ModelInfo) bool { return row.Compatibility == nil })
	page.Incomplete = incomplete.Load()
	return page, nil
}

func rankedDirectoryCanMatch(row *ModelInfo, format string) bool {
	if format == metadata.FormatSafetensors && unsupportedVLLMListing(row.Safetensors) {
		return false
	}
	if len(row.Siblings) == 0 {
		return true
	}
	files := make(map[string]bool, len(row.Siblings))
	for _, sibling := range row.Siblings {
		files[sibling.Rfilename] = true
	}
	return !files["adapter_config.json"] && directoryWeightLayout(func(name string) bool { return files[name] })
}

// A complete Hub tensor summary can exclude packed or unsupported vLLM weights
// before we fetch repository evidence. Successful candidates still need the
// pinned file list, actual config and shard checks.
func unsupportedVLLMListing(summary any) bool {
	if !completeTensorSummary(summary) {
		return false
	}
	packed, valid := tensorDtypes(summary, false, false)
	return packed || !valid
}

func completeTensorSummary(summary any) bool {
	fields, _ := summary.(map[string]any)
	parameters, _ := fields["parameters"].(map[string]any)
	total, _ := fields["total"].(float64)
	var counts float64
	for _, count := range parameters {
		value, _ := count.(float64)
		if value < 1 {
			return false
		}
		counts += value
	}
	return total > 0 && total == counts
}

func (c *Client) verifyCatalogModel(ctx context.Context, row *ModelInfo, profile EngineProfile) (bool, error) {
	// Reuse evidence for a public, ungated, immutable revision under the same
	// connection and engine profile. Card and download checks remain fresh.
	key := ""
	gated, known := row.Gated.(bool)
	if c.discovery != nil && c.target != nil && c.target.Revision != "" && !row.Private && known && !gated {
		key = fmt.Sprintf("%q/%s/%s/%s", c.target.Revision, profile.CacheKey(), strings.ToLower(row.ID), row.SHA)
	}
	modelID, revision := row.ID, row.SHA
	evidence, err := c.discovery.catalogCheck(ctx, key, func(ctx context.Context) (catalogEvidence, error) {
		// The ranked list omits file sizes even with blobs=true.
		listing, err := c.engineRepo(ctx, modelID, revision)
		if err != nil || listing == nil {
			return catalogEvidence{}, err
		}
		return c.checkEvidence(ctx, listing, profile, true, "")
	})
	if evidence.proof != nil {
		row.ID, row.Compatibility = evidence.proof.RepositoryID, evidence.proof
	}
	return evidence.complete, err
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
	evidence, err := c.checkEvidence(ctx, row, profile, false, file)
	return evidence.proof, err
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

func (c *Client) checkEvidence(ctx context.Context, row *ModelInfo, profile EngineProfile, searchPage bool, file string) (catalogEvidence, error) {
	if !metadata.ValidHuggingFaceID(row.ID) || !ValidDiscoveryRevision(row.SHA) || ambiguousRepoPaths(row.Siblings) {
		return catalogEvidence{}, nil
	}
	proof := &metadata.DiscoveryCompatibility{
		RepositoryID: row.ID,
		Engine:       profile.engine, Runtime: profile.engine, Version: profile.version, Revision: row.SHA, Format: profile.Format(),
	}
	if proof.Format == metadata.FormatGGUF {
		files, complete, err := c.compatibleGGUF(ctx, row, profile, searchPage, file)
		if err != nil || len(files) == 0 {
			return catalogEvidence{complete: complete}, err
		}
		proof.FileArchitectures = make(map[string]string, len(files))
		for _, item := range files {
			proof.Files = append(proof.Files, item.file)
			proof.FileArchitectures[item.file] = item.architecture
		}
		return catalogEvidence{proof: proof, complete: true}, nil
	}
	if !directoryWeights(row) {
		return catalogEvidence{}, nil
	}
	var cfg checkpointConfig
	seen, err := c.readEvidenceJSON(ctx, row, "config.json", 1<<20, profile.manual, &cfg)
	if err != nil || !seen {
		return catalogEvidence{}, err
	}
	if !compatibleCheckpoint(row, cfg, profile, proof) {
		return catalogEvidence{complete: completeTensorSummary(row.Safetensors)}, nil
	}
	if repoFileSize(row, "model.safetensors.index.json") >= 0 {
		if !hasRepoFile(row, "model.safetensors.index.json") {
			return catalogEvidence{}, nil
		}
		var index checkpointIndex
		ok, err := c.readEvidenceJSON(ctx, row, "model.safetensors.index.json", weightIndexLimit, profile.manual, &index)
		if err != nil || !ok || !indexedWeightsPresent(row, index.Weights, proof.Runtime) {
			return catalogEvidence{}, err
		}
	} else if !unambiguousDirectory(row, map[string]bool{"model.safetensors": true}) {
		return catalogEvidence{complete: true}, nil
	}
	if ok, err := c.extraIndexesComplete(ctx, row); err != nil || !ok {
		return catalogEvidence{}, err
	}
	proof.Architecture = cfg.ModelType
	return catalogEvidence{proof: proof, complete: true}, nil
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
	resp, err := c.discovery.Do(c.target, client, req)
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
