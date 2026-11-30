package search

import (
	"context"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/stperic/zzrouter/pkg/model/gguf"
	"github.com/stperic/zzrouter/pkg/model/layout"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"golang.org/x/sync/errgroup"
)

const (
	// Quantizers can append general.file_type after the tokenizer vocabulary.
	// Qwen4Exp conversions publish that field after roughly 11 MB of metadata.
	ggufHeaderLimit  = 16 << 20
	ggufSearchProbes = 2
	ggufDetailProbes = 16
)

type verifiedGGUF struct {
	file         string
	architecture string
}

func (c *Client) compatibleGGUF(ctx context.Context, row *ModelInfo, profile EngineProfile, searchPage bool, selectedFile string) ([]verifiedGGUF, error) {
	var files []layout.File
	for _, file := range row.Siblings {
		name := file.Rfilename
		if file.Size < 24 || !metadata.ValidHuggingFaceGGUFPath(name) {
			continue
		}
		base := strings.ToLower(path.Base(name))
		if strings.HasPrefix(base, "mmproj") || strings.HasPrefix(base, "adapter") || strings.HasPrefix(base, "mtp-") ||
			slices.Contains(strings.Split(strings.ToLower(path.Dir(name)), "/"), "mtp") {
			continue
		}
		files = append(files, layout.File{Path: name})
	}
	variants := layout.GGUFVariants(files)
	if selectedFile != "" {
		i := slices.IndexFunc(variants, func(v layout.Variant) bool { return v.Files[0].Path == selectedFile })
		if i < 0 {
			return nil, nil
		}
		variants = variants[i : i+1]
	}
	limit := ggufDetailProbes
	if searchPage {
		limit = ggufSearchProbes
	}
	if len(variants) > limit {
		// Favor practical choices in large conversion collections. Names only
		// control probe order. The binary header supplies every match decision.
		slices.SortStableFunc(variants, func(a, b layout.Variant) int {
			return profile.probeRank(a.Name) - profile.probeRank(b.Name)
		})
	}
	if searchPage {
		// One verified entry makes this repository selectable. Details verify
		// the other files at the same commit before presenting those choices.
		for _, v := range variants[:min(len(variants), ggufSearchProbes)] {
			file := v.Files[0].Path
			arch, err := c.ggufFileArchitecture(ctx, row, profile, file, len(v.Files))
			if err != nil {
				return nil, err
			}
			if arch != "" {
				return []verifiedGGUF{{file, arch}}, nil
			}
		}
		return nil, nil
	}
	variants = variants[:min(len(variants), ggufDetailProbes)]
	group, work := errgroup.WithContext(ctx)
	group.SetLimit(engineConcurrency)
	matches := make([]verifiedGGUF, len(variants))
	for i, v := range variants {
		file := v.Files[0].Path
		group.Go(func() error {
			arch, err := c.ggufFileArchitecture(work, row, profile, file, len(v.Files))
			if arch != "" {
				matches[i] = verifiedGGUF{file, arch}
			}
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(matches, func(match verifiedGGUF) bool { return match.file == "" }), nil
}

func (p EngineProfile) probeRank(name string) int {
	if p.engine == "strata" && strataQuantLabel(strings.ToUpper(name[strings.LastIndexByte(name, '-')+1:])) {
		return -1
	}
	switch metadata.ExtractQuantization(name) {
	case "Q4_K_M":
		return 0
	case "Q5_K_M":
		return 1
	case "Q8_0":
		return 2
	}
	return 3
}

func (c *Client) ggufFileArchitecture(ctx context.Context, row *ModelInfo, profile EngineProfile, file string, parts int) (string, error) {
	resp, err := c.evidenceResponse(ctx, c.repoFileURL(row, "resolve", file), ggufHeaderLimit)
	if err != nil || resp == nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	input := &headerInput{reader: io.LimitReader(resp.Body, ggufHeaderLimit)}
	arch, typ, ok := gguf.ModelIdentity(input, parts)
	if input.err != nil && input.err != io.EOF {
		return "", fmt.Errorf("reading GGUF metadata: %w", input.err)
	}
	if !ok || !profile.acceptsGGUF(arch, typ) {
		arch = ""
	}
	return arch, ctx.Err()
}

type headerInput struct {
	reader io.Reader
	err    error
}

func (r *headerInput) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.err = err
	return n, err
}
