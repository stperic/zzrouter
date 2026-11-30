package modelregistry

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"

	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/httperr"
	"github.com/stperic/zzrouter/pkg/model/integrity"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/require"
)

func TestLocalAliasOnlyInspectsCandidateRepositories(t *testing.T) {
	root := t.TempDir()
	write := func(name string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0700))
		require.NoError(t, os.WriteFile(p, []byte("{}"), 0600))
	}
	for _, name := range []string{"vendor/text/config.json", "vendor/text/model.safetensors", "other/text/config.json", "other/text/model.safetensors", "org/files/Q4/model.gguf"} {
		write(name)
	}
	require.Empty(t, aliasScopes(root, "not-installed"))
	require.Equal(t, []string{filepath.Join(root, "org", "files")}, aliasScopes(root, "model"))
	require.Equal(t, filepath.Join(root, "org", "files", "Q4", "model.gguf"), LocalAliasPath(root, "model"))
	write("maker/model/config.json")
	write("maker/model/model.safetensors")
	require.Equal(t, filepath.Join(root, "org", "files", "Q4", "model.gguf"), LocalAliasPath(root, "model"))
	write("org/files/Q8/model.gguf")
	require.Empty(t, LocalAliasPath(root, "model"), "an ambiguous GGUF stem must not select maker/model")
}

func TestFileAliasSurvivesConcurrentRegistryInvalidations(t *testing.T) {
	root := t.TempDir()
	SetModelsRootDirOverride(root)
	t.Cleanup(ClearModelsRootDirOverride)
	dir := filepath.Join(root, "org", "files")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "weights.gguf"), []byte("GGUF"), 0600))
	r, err := NewRegistry(func() *config.AppsConfig { return &config.AppsConfig{} })
	require.NoError(t, err)
	t.Cleanup(r.Stop)
	const ref = "org/files#weights.gguf"
	require.Equal(t, "weights", r.FileAlias(ref))
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for range 40 {
				r.InvalidateScanCache()
				if alias := r.FileAlias(ref); alias != "weights" {
					t.Errorf("file alias during rescan = %q", alias)
					return
				}
			}
		})
	}
	readers.Wait()
}

func TestRegistry_ManifestRepositoryHasOneCatalogOwner(t *testing.T) {
	for _, tc := range []struct {
		name         string
		files, names []string
	}{
		{"tensor", []string{"model.safetensors"}, []string{"model"}},
		{"tensor-shards", []string{"model-00001-of-00002.safetensors", "model-00002-of-00002.safetensors"}, []string{"model-00001-of-00002", "model-00002-of-00002"}},
		{"gguf", []string{"weights-Q4.gguf"}, []string{"org/model#weights-Q4.gguf"}},
		{"nested-gguf", []string{"Q8/weights-00001-of-00002.gguf", "Q8/weights-00002-of-00002.gguf"}, []string{"org/model#Q8/weights-00001-of-00002.gguf"}},
		{"marked-tensor", []string{"config.json", "model.safetensors"}, []string{"org/model"}},
		{"marked-gguf", []string{".gitattributes", "Q8/weights-00001-of-00002.gguf", "Q8/weights-00002-of-00002.gguf"}, []string{"org/model#Q8/weights-00001-of-00002.gguf"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			SetModelsRootDirOverride(root)
			t.Cleanup(ClearModelsRootDirOverride)
			r, err := NewRegistry(func() *config.AppsConfig { return &config.AppsConfig{} })
			require.NoError(t, err)
			t.Cleanup(r.Stop)
			dir := filepath.Join(root, "org/model")
			require.NoError(t, integrity.RecordPending(dir, "org/model", "", integrity.FileChecksum{RelativePath: tc.files[len(tc.files)-1], Size: 4}))
			models, err := r.ListAllModels()
			require.NoError(t, err)
			require.Len(t, models, 1)
			require.Equal(t, "org/model", models[0].Name)
			require.True(t, models[0].Incomplete)
			for _, name := range tc.files {
				path := filepath.Join(dir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
				require.NoError(t, os.WriteFile(path, []byte("GGUF"), 0600))
				require.NoError(t, integrity.RecordFiles(dir, "org/model", "", integrity.FileChecksum{RelativePath: name, Size: 4}))
			}
			// A completed feature is never a GGUF weights identity.
			require.NoError(t, os.WriteFile(filepath.Join(dir, "projector.gguf"), []byte("GGUF"), 0600))
			require.NoError(t, integrity.RecordFiles(dir, "org/model", "", integrity.FileChecksum{RelativePath: "projector.gguf", Size: 4, Feature: "vision"}))
			r.InvalidateScanCache()
			models, err = r.ListAllModels()
			require.NoError(t, err)
			var names []string
			for _, model := range models {
				names = append(names, model.Name)
			}
			sort.Strings(names)
			require.Equal(t, tc.names, names, "repair must hand off without a repository or shard duplicate")
		})
	}
}

func TestRegistry_CompletedManifestPreservesListedNames(t *testing.T) {
	root := t.TempDir()
	SetModelsRootDirOverride(root)
	t.Cleanup(ClearModelsRootDirOverride)
	r, err := NewRegistry(func() *config.AppsConfig { return &config.AppsConfig{} })
	require.NoError(t, err)
	t.Cleanup(r.Stop)
	for repo, files := range map[string][]string{
		"tensor": {"model.safetensors"}, "pytorch": {"pytorch_model.bin"},
		"gguf": {"weights.gguf"}, "nested": {"Q8/weights-00001-of-00002.gguf", "Q8/weights-00002-of-00002.gguf"},
		"marked": {"config.json", "model.safetensors"}, "marked-gguf": {".gitattributes", "weights.gguf"},
	} {
		dir := filepath.Join(root, "org", repo)
		for _, file := range files {
			path := filepath.Join(dir, file)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
			require.NoError(t, os.WriteFile(path, []byte("GGUF"), 0600))
		}
	}
	before, err := r.ListAllModelsCopy()
	require.NoError(t, err)
	for _, model := range before {
		dir := filepath.Join(root, filepath.FromSlash(model.SourceID))
		require.NoError(t, integrity.RecordFiles(dir, model.SourceID, ""))
	}
	r.InvalidateScanCache()
	after, err := r.ListAllModels()
	require.NoError(t, err)
	require.Len(t, after, len(before))
	for i, model := range before {
		require.Equal(t, model.Name, after[i].Name)
		require.Equal(t, model.FullPath, after[i].FullPath)
		require.Equal(t, model.SourceID, after[i].SourceID)
	}
}

func TestDeleteSelectedFreezesRepositoryMaterializationDirectory(t *testing.T) {
	root := t.TempDir()
	SetModelsRootDirOverride(root)
	t.Cleanup(ClearModelsRootDirOverride)
	r, err := NewRegistry(func() *config.AppsConfig { return &config.AppsConfig{} })
	require.NoError(t, err)
	t.Cleanup(r.Stop)
	dir := filepath.Join(root, "org/model")
	first := filepath.Join(dir, "Q8/weights-00001-of-00002.gguf")
	second := filepath.Join(dir, "Q8/weights-00002-of-00002.gguf")
	require.NoError(t, os.MkdirAll(filepath.Dir(first), 0700))
	for _, path := range []string{first, second, filepath.Join(dir, "keep.txt")} {
		require.NoError(t, os.WriteFile(path, []byte("GGUF"), 0600))
	}
	target, err := r.SelectDeletion(&metadata.ModelMetadata{Name: "weights", FullPath: first, SourceRepo: metadata.SourceHuggingFace, SourceID: "org/model", Format: metadata.FormatGGUF})
	require.NoError(t, err)
	require.Len(t, target.Paths, 2)
	release, err := integrity.AcquireMaterialization(t.Context(), dir)
	require.NoError(t, err)
	var once sync.Once
	unlock := func() { once.Do(release) }
	defer unlock()
	changed, err := r.DeleteSelected(t.Context(), target)
	require.False(t, changed)
	var refusal httperr.Error
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, 409, refusal.Status)
	require.Equal(t, string(httperr.CodeDownloadInProgress), refusal.Code)
	for _, path := range []string{first, second} {
		require.FileExists(t, path)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	changed, err = r.DeleteSelected(ctx, target)
	require.False(t, changed)
	require.ErrorIs(t, err, context.Canceled)
	unlock()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Q8/later.gguf"), []byte("GGUF"), 0600))
	changed, err = r.DeleteSelected(t.Context(), target)
	require.NoError(t, err)
	require.True(t, changed)
	require.NoFileExists(t, first)
	require.NoFileExists(t, second)
	require.FileExists(t, filepath.Join(dir, "Q8/later.gguf"))
	require.FileExists(t, filepath.Join(dir, "keep.txt"))
}

func TestDeleteRawPathRefusesWhileRepositoryMaterializes(t *testing.T) {
	root := t.TempDir()
	SetModelsRootDirOverride(root)
	t.Cleanup(ClearModelsRootDirOverride)
	r, err := NewRegistry(func() *config.AppsConfig { return &config.AppsConfig{} })
	require.NoError(t, err)
	t.Cleanup(r.Stop)
	dir := string(r.CatalogDestination("org/model"))
	path := filepath.Join(dir, "Q8/x.gguf")
	neighbor := filepath.Join(dir, "keep.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	for _, file := range []string{path, neighbor} {
		require.NoError(t, os.WriteFile(file, []byte("keep"), 0600))
	}
	// Raw-path selection has neither catalog SourceID nor format evidence.
	target, err := r.SelectDeletion(&metadata.ModelMetadata{FullPath: path})
	require.NoError(t, err)
	release, err := integrity.AcquireMaterialization(t.Context(), dir)
	require.NoError(t, err)
	var once sync.Once
	unlock := func() { once.Do(release) }
	defer unlock()
	changed, err := r.DeleteSelected(t.Context(), target)
	require.False(t, changed)
	var refusal httperr.Error
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, 409, refusal.Status)
	require.Equal(t, string(httperr.CodeDownloadInProgress), refusal.Code)
	for _, file := range []string{path, neighbor} {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		require.Equal(t, "keep", string(data))
	}
	unlock()
	changed, err = r.DeleteSelected(t.Context(), target)
	require.NoError(t, err)
	require.True(t, changed)
	require.NoFileExists(t, path)
	require.FileExists(t, neighbor)
}

func TestSelectDeletionRejectsSourceIDOutsideModelsRoot(t *testing.T) {
	root := t.TempDir()
	r := &Registry{modelsRoot: root}
	path := filepath.Join(root, "org/model/weights.gguf")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte("keep"), 0600))
	for _, id := range []string{"../escape", "org/../../escape", filepath.Join(t.TempDir(), "absolute"), "."} {
		t.Run(id, func(t *testing.T) {
			_, err := r.SelectDeletion(&metadata.ModelMetadata{FullPath: path, SourceRepo: metadata.SourceHuggingFace, SourceID: id})
			require.Error(t, err)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, "keep", string(data))
		})
	}
}
