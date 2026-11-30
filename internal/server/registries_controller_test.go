package server

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	pkgConfig "github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/modelregistry"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseQuant(t *testing.T) {
	cases := []struct {
		filename string
		wantTag  string
		wantBits int
	}{
		{"SmolLM2-135M-Instruct-Q4_K_M.gguf", "Q4_K_M", 4},
		{"Llama-3.2-3B-Instruct.Q5_K_M.gguf", "Q5_K_M", 5},
		{"model.Q8_0.gguf", "Q8_0", 8},
		{"model.F16.gguf", "F16", 16},
		{"model.BF16.gguf", "BF16", 16},
		{"model.IQ3_XS.gguf", "IQ3_XS", 3},
		{"model-q4_k_m.gguf", "Q4_K_M", 4}, // case-insensitive
		{"model.gguf", "", 0},              // no quant tag
		{"model.safetensors", "", 0},       // not gguf (caller filters; parseQuant is still safe)
	}
	for _, tc := range cases {
		t.Run(tc.filename, func(t *testing.T) {
			tag, bits := parseQuant(tc.filename)
			assert.Equal(t, tc.wantTag, tag)
			assert.Equal(t, tc.wantBits, bits)
		})
	}
}

func TestMarkRecommended_PrefersQ4_K_M(t *testing.T) {
	vs := []metadata.GGUFVariant{
		{File: "a.Q8_0.gguf", Quantization: "Q8_0", Bits: 8, SizeBytes: 200},
		{File: "b.Q4_K_M.gguf", Quantization: "Q4_K_M", Bits: 4, SizeBytes: 100},
		{File: "c.F16.gguf", Quantization: "F16", Bits: 16, SizeBytes: 400},
	}
	markRecommended(vs)
	assert.False(t, vs[0].Recommended)
	assert.True(t, vs[1].Recommended)
	assert.Contains(t, vs[1].RecommendationReason, "balanced")
	assert.False(t, vs[2].Recommended)
}

func TestMarkRecommended_FallsBackToSmallestGe4Bits(t *testing.T) {
	vs := []metadata.GGUFVariant{
		{File: "a.Q2_K.gguf", Quantization: "Q2_K", Bits: 2, SizeBytes: 50},
		{File: "b.Q5_K_M.gguf", Quantization: "Q5_K_M", Bits: 5, SizeBytes: 150},
		{File: "c.Q8_0.gguf", Quantization: "Q8_0", Bits: 8, SizeBytes: 300},
	}
	markRecommended(vs)
	assert.False(t, vs[0].Recommended)
	assert.True(t, vs[1].Recommended, "Q5_K_M is the smallest ≥4-bit variant")
	assert.False(t, vs[2].Recommended)
}

func TestMarkRecommended_AllSub4Bits(t *testing.T) {
	vs := []metadata.GGUFVariant{
		{File: "a.Q2_K.gguf", Quantization: "Q2_K", Bits: 2, SizeBytes: 50},
		{File: "b.Q3_K_M.gguf", Quantization: "Q3_K_M", Bits: 3, SizeBytes: 75},
	}
	markRecommended(vs)
	assert.False(t, vs[0].Recommended)
	assert.True(t, vs[1].Recommended, "largest is picked when no ≥4-bit variant exists")
}

func TestBuildVariantsResponse_FiltersNonGGUF(t *testing.T) {
	files := []metadata.TreeFileEntry{
		{Name: "README.md", Size: 1024},
		{Name: "config.json", Size: 512},
		{Name: "model.Q4_K_M.gguf", Size: 100_000_000},
		{Name: "model.Q8_0.gguf", Size: 200_000_000},
	}
	resp := buildVariantsResponse("org/repo", files, nil)
	assert.Equal(t, "org/repo", resp.ModelID)
	assert.Len(t, resp.Variants, 2)
	assert.Equal(t, 2, resp.NonGGUFFiles)
	assert.Equal(t, int64(300_001_536), resp.TotalSizeBytes)
	// Q4_K_M should be recommended
	for _, v := range resp.Variants {
		if v.Quantization == "Q4_K_M" {
			assert.True(t, v.Recommended)
		}
	}
}

// The listing groups files the way a download fetches them: a split set is
// one choice with its total size, and a declared feature file is offered
// as that feature, never as weights.
func TestBuildVariantsResponse_GroupsShardsAndFeatures(t *testing.T) {
	files := []metadata.TreeFileEntry{
		{Name: "m-q5_k_m-00001-of-00002.gguf", Size: 3},
		{Name: "m-q5_k_m-00002-of-00002.gguf", Size: 2},
		{Name: "m-q8_0-00001-of-00002.gguf", Size: 9},
		{Name: "m-q2_k.gguf", Size: 1},
		{Name: "mmproj-BF16.gguf", Size: 7},
		{Name: "mmproj-F16.gguf", Size: 6},
		{Name: "tools.json", Size: 4},
	}
	resp := buildVariantsResponse("org/m", files, map[string][]string{"vision": {"mmproj-F16.gguf", "mmproj-*.gguf"}, "tools": {"tools.json"}})

	require.Len(t, resp.Variants, 2, "the incomplete q8_0 set is not a choice")
	byFile := map[string]metadata.GGUFVariant{}
	for _, v := range resp.Variants {
		byFile[v.File] = v
	}
	split := byFile["m-q5_k_m-00001-of-00002.gguf"]
	assert.Equal(t, 2, split.Shards)
	assert.Equal(t, int64(5), split.SizeBytes)
	assert.Equal(t, "Q5_K_M", split.Quantization)
	assert.Equal(t, 1, byFile["m-q2_k.gguf"].Shards)
	assert.Equal(t, []metadata.FeatureFile{
		{Feature: "tools", File: "tools.json", SizeBytes: 4, SizeHuman: "4 B"},
		{Feature: "vision", File: "mmproj-F16.gguf", SizeBytes: 6, SizeHuman: "6 B"},
	}, resp.Features)
}

func TestHumanizeBytes(t *testing.T) {
	cases := map[int64]string{
		512:                    "512 B",
		2048:                   "2.0 KiB",
		5 * 1024 * 1024:        "5.0 MiB",
		3 * 1024 * 1024 * 1024: "3.0 GiB",
	}
	for n, want := range cases {
		assert.Equal(t, want, humanizeBytes(n))
	}
}

func TestListHuggingFaceVariants_BadRequestBranches(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctrl := NewRegistriesController(func() *modelregistry.Registry { return nil }, func() *pkgConfig.AppsConfig { return nil })

	t.Run("missing id", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/registries/huggingface/variants", nil)
		ctrl.ListHuggingFaceVariants(c)
		assert.Equal(t, 400, w.Code)
		assert.Contains(t, w.Body.String(), "'id' is required")
	})

	t.Run("malformed id (no slash)", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/registries/huggingface/variants?id=bogus", nil)
		ctrl.ListHuggingFaceVariants(c)
		assert.Equal(t, 400, w.Code)
		assert.Contains(t, w.Body.String(), "org/repo")
	})
}
