package huggingface

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stperic/zzrouter/pkg/httperr"
	"github.com/stperic/zzrouter/pkg/model/integrity"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDownload_CompletesMetadataOnlyDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "google", "gemma-4-E2B-it")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	held := []string{".gitattributes", "README.md", "chat_template.jinja", "config.json", "generation_config.json"}
	for _, name := range held {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600))
	}
	manifest, err := integrity.CreateManifest(t.Context(), dir, "google/gemma-4-E2B-it", "")
	require.NoError(t, err)
	require.NoError(t, integrity.WriteManifest(dir, manifest))
	hfc := &Connector{modelsDir: root, downloadBase: "https://hub.test/"}
	models, err := hfc.ScanModels()
	require.NoError(t, err)
	require.Len(t, models, 1)
	require.True(t, models[0].Incomplete)
	var fetched []string
	hfc.SetHTTPTransport(resumeTransport(func(req *http.Request) (*http.Response, error) {
		fetched = append(fetched, filepath.Base(req.URL.Path))
		return &http.Response{StatusCode: http.StatusOK, ContentLength: 2, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}"))}, nil
	}))
	missing := []string{"model.safetensors", "tokenizer.json", "tokenizer_config.json", "processor_config.json"}
	req := metadata.DownloadRequest{Repo: "google/gemma-4-E2B-it"}
	for _, name := range append(held, missing...) {
		req.Files = append(req.Files, metadata.DownloadFile{TreeFileEntry: metadata.TreeFileEntry{Name: name, Size: 2}})
	}
	require.NoError(t, hfc.Download(t.Context(), req, nil, CatalogDestination(filepath.Join(hfc.modelsDir, filepath.FromSlash(req.Repo)))))
	assert.Equal(t, missing, fetched)
	models, err = hfc.ScanModels()
	require.NoError(t, err)
	require.Len(t, models, 1)
	assert.False(t, models[0].Incomplete)
	manifest, err = integrity.ReadManifest(dir)
	require.NoError(t, err)
	require.Len(t, manifest.Files, len(req.Files))
}

func TestFetchResumesWithRegistryAuth(t *testing.T) {

	const content = "abcdefghijklmnopqrstuvwxyz"
	calls := 0
	transport := resumeTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		assert.Equal(t, "Bearer secret", req.Header.Get("Authorization"))
		assert.Equal(t, "/org/model/resolve/main/model.gguf", req.URL.Path)
		resp := &http.Response{StatusCode: http.StatusOK, ContentLength: int64(len(content)), Header: make(http.Header)}
		if calls == 1 {
			assert.Empty(t, req.Header.Get("Range"))
			resp.Body = io.NopCloser(interruptedBody{strings.NewReader(content[:3])})
		} else {
			assert.Equal(t, "bytes=3-", req.Header.Get("Range"))
			resp.StatusCode = http.StatusPartialContent
			resp.ContentLength -= 3
			resp.Header.Set("Content-Range", fmt.Sprintf("bytes 3-%d/%d", len(content)-1, len(content)))
			resp.Body = io.NopCloser(strings.NewReader(content[3:]))
		}
		return resp, nil
	})
	dir := t.TempDir()
	dest := filepath.Join(dir, "model.gguf")
	digest := sha256.Sum256([]byte(content))
	sum := fmt.Sprintf("%x", digest)

	hfc := &Connector{downloadBase: "https://hub.test/", token: "secret"}
	hfc.SetHTTPTransport(transport)
	got, err := hfc.fetch(t.Context(), "org/model", "main", metadata.TreeFileEntry{Name: "model.gguf", Size: int64(len(content)), SHA256: sum}, dest, false, nil)
	assert.Equal(t, sum, got)

	require.NoError(t, err)
	assert.Equal(t, 2, calls)
	data, err := os.ReadFile(dest)
	require.NoError(t, err)
	assert.Equal(t, content, string(data))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
}

type resumeTransport func(*http.Request) (*http.Response, error)

func (f resumeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type interruptedBody struct{ io.Reader }

func (b interruptedBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func TestPinnedDownloadRefreshesSameSizeConfigButReusesMatchingWeights(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "org", "model")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.json"), []byte("old"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "model.safetensors"), []byte("weights"), 0o600))
	manifest, err := integrity.CreateManifest(t.Context(), dir, "org/model", "")
	require.NoError(t, err)
	require.NoError(t, integrity.WriteManifest(dir, manifest))

	const revision = "1111111111222222222233333333334444444444"
	hfc := &Connector{modelsDir: root, downloadBase: "https://hub.test/"}
	var paths []string
	hfc.SetHTTPTransport(resumeTransport(func(req *http.Request) (*http.Response, error) {
		paths = append(paths, req.URL.Path)
		return &http.Response{StatusCode: http.StatusOK, ContentLength: 3, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("new"))}, nil
	}))
	req := metadata.DownloadRequest{Repo: "org/model", Revision: revision, Files: []metadata.DownloadFile{
		{TreeFileEntry: metadata.TreeFileEntry{Name: "config.json", Size: 3}},
		{TreeFileEntry: metadata.TreeFileEntry{Name: "model.safetensors", Size: 7, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("weights")))}},
	}}
	require.NoError(t, hfc.Download(t.Context(), req, nil, CatalogDestination(dir)))
	assert.Equal(t, []string{"/org/model/resolve/" + revision + "/config.json"}, paths)
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	require.NoError(t, err)
	assert.Equal(t, "new", string(data))
}

func TestVerifiedDirectoryRefusesStaleIndexAndShardsBeforeWriting(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "org", "model")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	oldIndex := []byte(`{"weight_map":{"layer":"model-00001-of-00001.safetensors"}}`)
	indexPath := filepath.Join(dir, "model.safetensors.index.json")
	require.NoError(t, os.WriteFile(indexPath, oldIndex, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "model-00001-of-00001.safetensors"), []byte("old weights"), 0o600))
	hfc := &Connector{downloadBase: "https://hub.test/"}
	var fetched []string
	hfc.SetHTTPTransport(resumeTransport(func(r *http.Request) (*http.Response, error) {
		fetched = append(fetched, r.URL.Path)
		return targetResponse(r, "new weights"), nil
	}))
	const revision = "0123456789abcdef0123456789abcdef01234567"
	const weight = "model.safetensors"
	req := metadata.DownloadRequest{Repo: "org/model", Revision: revision, VerifiedFormat: metadata.FormatSafetensors, VerifiedArchitecture: "llama",
		Files: []metadata.DownloadFile{{TreeFileEntry: metadata.TreeFileEntry{Name: weight, Size: 11}}}}
	err := hfc.Download(t.Context(), req, nil, CatalogDestination(dir))
	var problem httperr.Error
	require.ErrorAs(t, err, &problem)
	assert.Equal(t, http.StatusConflict, problem.Status)
	assert.Contains(t, err.Error(), "Move the existing model directory aside")
	assert.Empty(t, fetched)
	assert.NoFileExists(t, filepath.Join(dir, weight))
	assert.NoFileExists(t, filepath.Join(dir, integrity.ManifestFileName))
	got, err := os.ReadFile(indexPath)
	require.NoError(t, err)
	assert.Equal(t, oldIndex, got)

	// Starting in an empty slot leaves the original copy recoverable.
	require.NoError(t, os.Rename(dir, filepath.Join(root, "previous-model")))
	require.NoError(t, hfc.Download(t.Context(), req, nil, CatalogDestination(dir)))
	assert.Equal(t, []string{"/org/model/resolve/" + revision + "/" + weight}, fetched)
	assert.FileExists(t, filepath.Join(dir, weight))
	assert.NoFileExists(t, indexPath)
}

func TestVerifiedDirectoryPlansCompleteCheckpointEvenWithCustomFileFeatures(t *testing.T) {
	files := []metadata.TreeFileEntry{{Name: "model.safetensors"}, {Name: "tokenizer.json"}, {Name: "vocab.json"}}
	req := metadata.DownloadRequest{VerifiedFormat: "mlx", Features: map[string][]string{"tokenizer": {"*token*.json", "vocab.json"}}}
	got, err := Plan(files, req)
	require.NoError(t, err)
	require.Len(t, got, 3)
	req.Want = []string{"tokenizer"}
	enabled, err := Plan(files, req)
	require.NoError(t, err)
	require.Equal(t, got, enabled)
	req.Want = []string{"missing"}
	_, err = Plan(files, req)
	require.Error(t, err)
}

func TestVerifiedDirectoryRetriesInterruptedForceRefresh(t *testing.T) {
	dir := t.TempDir()
	const rev = "0123456789abcdef0123456789abcdef01234567"
	const weights = "model.safetensors"
	req := metadata.DownloadRequest{Repo: "org/model", Revision: rev, VerifiedFormat: metadata.FormatSafetensors, VerifiedArchitecture: "llama",
		Files: []metadata.DownloadFile{{TreeFileEntry: metadata.TreeFileEntry{Name: weights, Size: 7, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("weights")))}},
			{TreeFileEntry: metadata.TreeFileEntry{Name: "config.json", Size: 2}}}}
	hfc := &Connector{downloadBase: "https://hub.test/"}
	var fetched []string
	interrupted := false
	hfc.SetHTTPTransport(resumeTransport(func(r *http.Request) (*http.Response, error) {
		name := filepath.Base(r.URL.Path)
		fetched = append(fetched, name)
		if interrupted {
			resp := targetResponse(r, "missing")
			resp.StatusCode = http.StatusNotFound
			return resp, nil
		}
		if name == weights {
			return targetResponse(r, "weights"), nil
		}
		return targetResponse(r, "{}"), nil
	}))
	require.NoError(t, hfc.Download(t.Context(), req, nil, CatalogDestination(dir)))
	req.Force, interrupted = true, true
	require.Error(t, hfc.Download(t.Context(), req, nil, CatalogDestination(dir)))
	m, err := integrity.ReadManifest(dir)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{weights, "config.json"}, m.Pending)
	require.Nil(t, m.Discovery)

	req.Force, interrupted = false, false
	fetched = nil
	require.NoError(t, hfc.Download(t.Context(), req, nil, CatalogDestination(dir)))
	assert.Equal(t, []string{"config.json"}, fetched, "the previously held LFS weight was checked locally")
	m, err = integrity.ReadManifest(dir)
	require.NoError(t, err)
	require.Empty(t, m.Pending)
	require.NotNil(t, m.Discovery)
	assert.Equal(t, rev, m.Discovery.Revision)
}

func TestPlanVerifiedGGUFSelectsExactCaseAndFirstShard(t *testing.T) {
	listing := []metadata.TreeFileEntry{{Name: "Model.gguf", Size: 1}, {Name: "model.gguf", Size: 2},
		{Name: "split-00001-of-00002.gguf", Size: 3}, {Name: "split-00002-of-00002.gguf", Size: 4}}
	req := metadata.DownloadRequest{Repo: "org/x", VerifiedFormat: metadata.FormatGGUF, VerifiedArchitecture: "llama", Revision: "0123456789abcdef0123456789abcdef01234567", Weights: "model.gguf"}
	got, err := Plan(listing, req)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, listing[1], got[0].TreeFileEntry)
	req.Weights = "MODEL.GGUF"
	_, err = Plan(listing, req)
	require.Error(t, err)
	req.Weights = "split-00002-of-00002.gguf"
	_, err = Plan(listing, req)
	require.Error(t, err)
	req.VerifiedFormat = ""
	got, err = Plan(listing, req)
	require.NoError(t, err)
	require.Len(t, got, 2)
}
