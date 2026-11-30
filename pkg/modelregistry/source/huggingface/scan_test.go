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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stperic/zzrouter/pkg/model/integrity"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
)

// A GGUF repo lists each weights variant once: a split set is one model
// at its first shard, and a feature's file is not a model.
func TestScanModels_ListsWeightsVariantsOnly(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "unsloth", "M-GGUF")
	for _, rel := range []string{".gitattributes", "M-Q4_K_M.gguf", "mmproj-F16.gguf",
		"Q8_0/M-Q8_0-00001-of-00002.gguf", "Q8_0/M-Q8_0-00002-of-00002.gguf"} {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("GGUF"), 0o600))
	}
	require.NoError(t, integrity.RecordFiles(repo, "unsloth/M-GGUF", "", integrity.FileChecksum{RelativePath: "mmproj-F16.gguf", Size: 4, Feature: "vision"}))

	models, err := (&Connector{modelsDir: root}).ScanModels()
	require.NoError(t, err)
	got := map[string]string{}
	for _, m := range models {
		rel, _ := filepath.Rel(repo, m.FullPath)
		got[m.Name] = filepath.ToSlash(rel)
	}
	assert.Equal(t, map[string]string{
		"M-Q4_K_M": "M-Q4_K_M.gguf",
		"M-Q8_0":   "Q8_0/M-Q8_0-00001-of-00002.gguf",
	}, got)
}

func TestScanModels_IncompleteWeightsRemainVisible(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		repo     string
		files    []string
		manifest bool
	}{
		{"google/gemma-4-E2B-it", []string{".gitattributes", "README.md", "chat_template.jinja", "config.json", "generation_config.json"}, true},
		{"lmstudio-community/Qwen3.8-27B-MLX-4bit", []string{"chat_template.jinja", "config.json", "generation_config.json", "README.md"}, false},
		{"org/sharded", []string{"config.json", "model-00001-of-00002.safetensors", "model.safetensors.index.json"}, true},
		{"org/complete", []string{"config.json", "model.safetensors"}, false},
		{"org/split-GGUF", []string{".gitattributes", "m-00001-of-00002.gguf"}, false},
	}
	for _, c := range cases {
		dir := filepath.Join(root, filepath.FromSlash(c.repo))
		require.NoError(t, os.MkdirAll(dir, 0o755))
		for _, name := range c.files {
			body := "{}"
			if name == "model.safetensors.index.json" {
				body = `{"weight_map":{"a":"model-00001-of-00002.safetensors","b":"model-00002-of-00002.safetensors"}}`
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
		}
		if c.manifest {
			manifest, err := integrity.CreateManifest(t.Context(), dir, c.repo, "")
			require.NoError(t, err)
			require.NoError(t, integrity.WriteManifest(dir, manifest))
		}
	}
	models, err := (&Connector{modelsDir: root}).ScanModels()
	require.NoError(t, err)
	require.Len(t, models, len(cases))
	byName := map[string]*metadata.ModelMetadata{}
	for _, m := range models {
		byName[m.Name] = m
	}
	for _, c := range cases {
		m := byName[c.repo]
		require.NotNil(t, m, c.repo)
		assert.Equal(t, c.repo != "org/complete", m.Incomplete, c.repo)
		assert.Equal(t, m.Incomplete, m.ToOllamaFormat("node")["incomplete"] == true)
	}
	assert.Equal(t, metadata.FormatMLX, byName[cases[1].repo].Format)
}

func TestScanModels_ManifestOnlyRepositoryIsIncomplete(t *testing.T) {
	for _, kind := range []string{"pending", "metadata", "malformed", "feature-only"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "org", "model")
			require.NoError(t, integrity.RecordPending(dir, "org/model", "", integrity.FileChecksum{RelativePath: "model.safetensors", Size: 8}))
			if kind == "metadata" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "generation_config.json"), []byte("{}"), 0600))
			}
			if kind == "feature-only" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "projector.gguf"), []byte("GGUF"), 0600))
				require.NoError(t, integrity.RecordFiles(dir, "org/model", "", integrity.FileChecksum{RelativePath: "projector.gguf", Size: 4, Feature: "vision"}))
			}
			if kind == "malformed" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, integrity.ManifestFileName), []byte("{"), 0600))
			}
			unrelated := filepath.Join(root, "org", "unrelated")
			require.NoError(t, os.MkdirAll(unrelated, 0700))
			require.NoError(t, os.WriteFile(filepath.Join(unrelated, "generation_config.json"), []byte("{}"), 0600))
			models, err := (&Connector{modelsDir: root}).ScanModels()
			require.NoError(t, err)
			require.Len(t, models, 1)
			require.Equal(t, "org/model", models[0].Name)
			require.Equal(t, dir, models[0].FullPath)
			require.True(t, models[0].Incomplete)
		})
	}
}

// A neutral repository name and ordinary Safetensors filenames can describe
// either MLX or Transformers. Reopening the catalog must preserve the selection.
func TestDownloadedDirectoryKeepsItsVerifiedFormatOnRescan(t *testing.T) {
	root := t.TempDir()
	const repo = "base16/Llama-3.2-1B-Instruct-4bit"
	const revision = "d8a3840e3c5a4468c4e71a6688d13c82eac62072"
	dir := filepath.Join(root, filepath.FromSlash(repo))
	files := map[string]string{
		"config.json":       `{"model_type":"llama","quantization":{"group_size":64,"bits":4}}`,
		"model.safetensors": "synthetic packed weights",
		"tokenizer.json":    "{}",
	}
	hfc := NewConnector(root, nil)
	hfc.SetHTTPTransport(resumeTransport(func(req *http.Request) (*http.Response, error) {
		name := strings.TrimPrefix(req.URL.Path, "/"+repo+"/resolve/"+revision+"/")
		data, ok := files[name]
		if !ok {
			return nil, fmt.Errorf("unexpected file request %q", req.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, ContentLength: int64(len(data)), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(data))}, nil
	}))
	request := metadata.DownloadRequest{Repo: repo, VerifiedFormat: metadata.FormatMLX, Revision: revision, VerifiedArchitecture: "llama"}
	for name, data := range files {
		request.Files = append(request.Files, metadata.DownloadFile{TreeFileEntry: metadata.TreeFileEntry{
			Name: name, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data))),
		}})
	}
	require.NoError(t, hfc.Download(t.Context(), request, nil, CatalogDestination(dir)))
	models, err := NewConnector(root, nil).ScanModels()
	require.NoError(t, err)
	require.Len(t, models, 1)
	assert.False(t, models[0].Incomplete)
	assert.Equal(t, repo, models[0].SourceID)
	assert.Equal(t, metadata.FormatMLX, models[0].Format)
	manifest, err := integrity.CreateManifest(t.Context(), dir, repo, "")
	require.NoError(t, err)
	require.NotNil(t, manifest.Discovery)
	assert.Equal(t, revision, manifest.Discovery.Revision)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.json"), []byte("{}"), 0o600))
	manifest, err = integrity.CreateManifest(t.Context(), dir, repo, "")
	require.NoError(t, err)
	assert.Nil(t, manifest.Discovery)
}
