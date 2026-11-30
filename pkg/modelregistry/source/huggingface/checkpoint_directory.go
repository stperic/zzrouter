package huggingface

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/stperic/zzrouter/pkg/httperr"
	"github.com/stperic/zzrouter/pkg/model/integrity"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
)

// CheckCheckpointDirectory protects whole-checkpoint loaders which discover
// indexes, tokenizers and shards by convention. Both worker admission and the
// materializer under its repository lock use this check before replacing bytes.
func CheckCheckpointDirectory(ctx context.Context, dir string, req metadata.DownloadRequest) error {
	if !req.VerifiedDirectory() {
		return nil
	}
	planned := make(map[string]bool, len(req.Files))
	for _, f := range req.Files {
		if err := validateRepoFileName(f.Name); err != nil {
			return err
		}
		planned[f.Name] = true
	}
	conflict := func(name string) error {
		return httperr.Error{Status: http.StatusConflict, Code: string(httperr.CodeFileExists),
			Message: fmt.Sprintf("Existing checkpoint file %q conflicts with revision %s of %s. Move the existing model directory aside and retry.", name, req.Revision, req.Repo)}
	}
	err := filepath.WalkDir(dir, func(p string, entry fs.DirEntry, err error) error {
		if p == dir && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() && !planned[rel] {
			return nil
		}
		if entry.Type().IsRegular() && (planned[rel] || integrity.IsBookkeeping(entry.Name()) || strings.EqualFold(filepath.Ext(rel), ".md") || entry.Name() == ".DS_Store") {
			return nil
		}
		return conflict(rel)
	})
	if err != nil {
		return err
	}
	manifest, err := integrity.ReadManifest(dir)
	if err != nil || manifest == nil {
		return err
	}
	for _, p := range manifest.Pending {
		if !planned[p] {
			return conflict(p)
		}
	}
	return nil
}
