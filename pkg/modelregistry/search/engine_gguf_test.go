package search

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stperic/zzrouter/pkg/model/gguf"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStrataUnslothMetadataOnlyFirstShards(t *testing.T) {
	// Public card and verbatim GGUF identity/split records from the revision in the fixture.
	// The cropped first shards retain their zero tensor count and omit the tokenizer array.
	data, err := os.ReadFile("testdata/strata_unsloth.json")
	require.NoError(t, err)
	var row ModelInfo
	require.NoError(t, json.Unmarshal(data, &row))
	const iq4 = "UD-IQ4_XS/Qwen3.8-Flash-Next-UD-IQ4_XS-00001-of-00003.gguf"
	const q4 = "UD-Q4_K_XL/Qwen3.8-Flash-Next-UD-Q4_K_XL-00001-of-00004.gguf"
	accepts := func(architecture string) bool { return architecture == "qwen4exp" }
	headers := make(map[string][]byte)
	for _, tc := range []struct {
		path, fixture string
		parts         int
		fileType      uint32
	}{{iq4, "strata_iq4xs_identity.bin", 3, 30}, {q4, "strata_q4kxl_identity.bin", 4, 15}} {
		header, err := os.ReadFile("testdata/" + tc.fixture)
		require.NoError(t, err)
		arch, typ, ok := gguf.ModelIdentity(bytes.NewReader(header), tc.parts, accepts)
		require.True(t, ok)
		require.Equal(t, "qwen4exp", arch)
		require.Equal(t, tc.fileType, typ)
		for _, parts := range []int{1, tc.parts + 1} {
			_, _, ok := gguf.ModelIdentity(bytes.NewReader(header), parts, accepts)
			require.False(t, ok)
		}
		for _, field := range []struct {
			key   string
			value byte
		}{{"split.no", 1}, {"split.tensors.count", 0}} {
			bad := bytes.Clone(header)
			offset := bytes.Index(bad, []byte(field.key)) + len(field.key) + 4
			if field.value == 0 {
				binary.LittleEndian.PutUint32(bad[offset:], 0)
			} else {
				bad[offset] = field.value
			}
			_, _, ok := gguf.ModelIdentity(bytes.NewReader(bad), tc.parts, accepts)
			require.False(t, ok, field.key)
		}
		headers[tc.path] = header
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models":
			_ = json.NewEncoder(w).Encode([]ModelInfo{row})
		case "/api/models/" + row.ID, "/api/models/" + row.ID + "/revision/" + row.SHA:
			_ = json.NewEncoder(w).Encode(row)
		default:
			file := strings.TrimPrefix(r.URL.Path, "/"+row.ID+"/resolve/"+row.SHA+"/")
			if headers[file] != nil {
				_, _ = w.Write(headers[file])
				return
			}
			assert.False(t, strings.HasPrefix(strings.ToLower(file), "mtp"), file)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	client := NewClient(ClientOptions{BaseURL: upstream.URL + "/api/models"})
	profile, err := NewEngineProfile("strata", strataRelease, "", "qwen4exp")
	require.NoError(t, err)
	page, err := client.SearchEngineModels(t.Context(), SearchParams{Search: row.ID}, profile)
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	require.Equal(t, row.ID, page.Results[0].ID)
	proof, err := client.CheckEngineModel(t.Context(), row.ID, row.SHA, profile)
	require.NoError(t, err)
	require.NotNil(t, proof)
	require.ElementsMatch(t, []string{iq4, q4}, proof.Files)
}

func TestStrataPublishedSplitDiscovery(t *testing.T) {
	const repo = "ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF"
	const sha = "ed59f92082b1e93c0e96d60a8b11aab089b52f09"
	const first = "IQ3_S/Qwen3.8-Flash-Next-GSQ-RCO-IQ3_S-00001-of-00002.gguf"
	const second = "IQ3_S/Qwen3.8-Flash-Next-GSQ-RCO-IQ3_S-00002-of-00002.gguf"
	// The first shard's verbatim identity and split records, with the key count set to six.
	// Their original spans are [24,109), [10946432,10946465) and [10946509,10946591).
	header, err := os.ReadFile("testdata/strata_iq3s_identity.bin")
	require.NoError(t, err)
	qwen3, err := os.ReadFile("testdata/qwen3_bf16_header.bin")
	require.NoError(t, err)
	good := ModelInfo{ID: repo, SHA: sha, Siblings: []hfSibling{
		{Rfilename: first, Size: 54817524224}, {Rfilename: second, Size: 28800138432},
	}}
	wrong := ModelInfo{ID: "ggml-org/Qwen3-0.6B-GGUF", SHA: "afe8ad3577aa22500b3cd1c880f153b3b0e1cae8",
		Siblings: []hfSibling{{Rfilename: "Qwen3-0.6B-BF16.gguf", Size: 1280}}}
	var incomplete, renamed atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models":
			assert.Equal(t, "gguf", r.URL.Query().Get("filter"))
			_ = json.NewEncoder(w).Encode([]ModelInfo{wrong, good})
		case "/api/models/" + repo, "/api/models/" + repo + "/revision/" + sha:
			row := good
			if incomplete.Load() {
				row.Siblings = row.Siblings[:1]
			}
			if renamed.Load() {
				row.Siblings = []hfSibling{{Rfilename: "renamed.gguf", Size: good.Siblings[0].Size}}
			}
			_ = json.NewEncoder(w).Encode(row)
		case "/api/models/" + wrong.ID + "/revision/" + wrong.SHA:
			_ = json.NewEncoder(w).Encode(wrong)
		case "/" + repo + "/resolve/" + sha + "/" + first, "/" + repo + "/resolve/" + sha + "/renamed.gguf":
			assert.NotEmpty(t, r.Header.Get("Range"))
			_, _ = w.Write(header)
		case "/" + wrong.ID + "/resolve/" + wrong.SHA + "/" + wrong.Siblings[0].Rfilename:
			_, _ = w.Write(qwen3)
		default:
			t.Errorf("unexpected metadata path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	client := NewClient(ClientOptions{BaseURL: upstream.URL + "/api/models"})
	profile, err := NewEngineProfile("strata", strataRelease, "", "qwen4exp")
	require.NoError(t, err)
	page, err := client.SearchEngineModels(t.Context(), SearchParams{Search: "Qwen"}, profile)
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	require.Equal(t, repo, page.Results[0].ID)
	proof, err := client.CheckEngineModel(t.Context(), repo, sha, profile)
	require.NoError(t, err)
	require.NotNil(t, proof)
	require.Equal(t, page.Results[0].Compatibility, proof)
	require.Equal(t, sha, proof.Revision)
	require.Equal(t, "strata", proof.Engine)
	require.Equal(t, []string{first}, proof.Files)
	require.Equal(t, "qwen4exp", proof.FileArchitectures[first])
	incomplete.Store(true)
	proof, err = client.CheckEngineModel(t.Context(), repo, sha, profile)
	require.NoError(t, err)
	require.Nil(t, proof)
	renamed.Store(true)
	page, err = client.SearchEngineModels(t.Context(), SearchParams{Search: repo}, profile)
	require.NoError(t, err)
	assert.Empty(t, page.Results, "a tensor-bearing first shard renamed as a standalone GGUF still needs its siblings")
	proof, err = client.CheckEngineModel(t.Context(), repo, sha, profile)
	require.NoError(t, err)
	assert.Nil(t, proof)
}

func TestGGUFSearchRetainsCompletedRankedBatchesOnTimeout(t *testing.T) {
	file, err := os.ReadFile("testdata/qwen3_bf16_header.bin")
	require.NoError(t, err)
	profile, err := NewEngineProfile("llamacpp", llamacppRelease, "")
	require.NoError(t, err)
	sha := strings.Repeat("a", 40)
	row := func(name string) ModelInfo {
		return ModelInfo{ID: "org/" + name, SHA: sha, Siblings: []hfSibling{{Rfilename: "model.gguf", Size: 1280}}}
	}
	synctest.Test(t, func(t *testing.T) {
		transport := catalogTransport(func(r *http.Request) (*http.Response, error) {
			res := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Request: r}
			var data []byte
			switch {
			case r.URL.Path == "/api/models":
				switch r.URL.Query().Get("cursor") {
				case "":
					data, _ = json.Marshal([]ModelInfo{row("first")})
					res.Header.Set("Link", `<https://huggingface.co/api/models?cursor=second>; rel="next"`)
				case "second":
					assert.Equal(t, fmt.Sprint(engineConcurrency), r.URL.Query().Get("limit"))
					data, _ = json.Marshal([]ModelInfo{row("second"), row("third")})
					res.Header.Set("Link", `<https://huggingface.co/api/models?cursor=tail>; rel="next"`)
				case "tail":
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
			case strings.HasPrefix(r.URL.Path, "/api/models/org/"):
				name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/models/org/"), "/")
				data, _ = json.Marshal(row(name))
			default:
				data = file
			}
			res.Body = io.NopCloser(bytes.NewReader(data))
			return res, nil
		})
		client := NewClient(ClientOptions{HTTPClient: &http.Client{Transport: transport}})
		page, err := client.SearchEngineModels(t.Context(), SearchParams{Pagination: PaginationParams{Limit: 58}}, profile)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NotNil(t, page)
		require.True(t, page.HasMore)
		require.Equal(t, "tail", page.Cursor.Next)
		require.Len(t, page.Results, 3)
		for i, name := range []string{"first", "second", "third"} {
			require.Equal(t, row(name).ID, page.Results[i].ID)
			require.NotNil(t, page.Results[i].Compatibility)
		}
	})
}

func TestGGUFSearchChecksHeadersShardsAndProbeLimits(t *testing.T) {
	// Three identity records from ggml-org/Qwen3-0.6B-GGUF at afe8ad3577aa22500b3cd1c880f153b3b0e1cae8.
	// The standalone Qwen3-0.6B-BF16.gguf has no split keys; the reduced header omits its tokenizer.
	valid, err := os.ReadFile("testdata/qwen3_bf16_header.bin")
	require.NoError(t, err)
	unsupported := bytes.Clone(valid)
	pos := bytes.Index(unsupported, []byte("general.file_type")) + len("general.file_type") + 4
	binary.LittleEndian.PutUint32(unsupported[pos:], 999)
	adapter := bytes.Replace(valid, []byte("model"), []byte("other"), 1)
	p, err := NewEngineProfile("llamacpp", llamacppRelease, "")
	require.NoError(t, err)
	sha := strings.Repeat("a", 40)
	first := "zzz-Q4_K_M.gguf"
	row := ModelInfo{ID: "org/mixed", SHA: sha, Tags: []string{"gguf"}, GGUF: map[string]any{"architecture": "llama"}}
	for i := range 22 {
		row.Siblings = append(row.Siblings, hfSibling{Rfilename: fmt.Sprintf("a-bad-%d.gguf", i), Size: 1 << 20})
	}
	for _, file := range []string{first, "zzz-Q5_K_M.gguf", "zzz-Q8_0.gguf",
		"empty-00001-of-00002.gguf", "empty-00002-of-00002.gguf", "unfinished-00001-of-00005.gguf",
		"mmproj-F16.gguf", "./escape.gguf", "../bad.gguf", "z-00000-of-00000.gguf"} {
		size := float64(1 << 20)
		if file == "empty-00002-of-00002.gguf" {
			size = 0
		}
		row.Siblings = append(row.Siblings, hfSibling{Rfilename: file, Size: size})
	}
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/models":
			assert.Equal(t, "gguf", r.URL.Query().Get("filter"))
			if r.URL.Query().Get("cursor") == "" {
				assert.Equal(t, fmt.Sprint(defaultGGUFPageSize), r.URL.Query().Get("limit"))
				w.Header().Set("Link", `<https://huggingface.co/api/models?cursor=verified>; rel="next"`)
				_ = json.NewEncoder(w).Encode([]ModelInfo{{ID: "org/no-immutable-revision"}})
				return
			}
			assert.Equal(t, "verified", r.URL.Query().Get("cursor"))
			assert.Equal(t, fmt.Sprint(engineConcurrency), r.URL.Query().Get("limit"))
			_ = json.NewEncoder(w).Encode([]ModelInfo{row})
		case r.URL.Path == "/api/models/"+row.ID+"/revision/"+sha:
			_ = json.NewEncoder(w).Encode(row)
		case strings.HasPrefix(r.URL.Path, "/"+row.ID+"/resolve/"+sha+"/"):
			reads.Add(1)
			assert.Equal(t, fmt.Sprintf("bytes=0-%d", ggufHeaderLimit-1), r.Header.Get("Range"))
			name := strings.TrimPrefix(r.URL.Path, "/"+row.ID+"/resolve/"+sha+"/")
			switch {
			case name == first:
				_, _ = w.Write(valid)
			case name == "zzz-Q5_K_M.gguf":
				_, _ = w.Write(adapter)
			case name == "zzz-Q8_0.gguf" || strings.HasPrefix(name, "a-bad-"):
				_, _ = w.Write(unsupported)
			default:
				t.Errorf("unexpected GGUF header probe for %s", name)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	client := NewClient(ClientOptions{BaseURL: srv.URL + "/api/models"})
	page, err := client.SearchEngineModels(t.Context(), SearchParams{Pagination: PaginationParams{Limit: metadata.MaxVerifiedSearchPageSize}}, p)
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	assert.Equal(t, []string{first}, page.Results[0].Compatibility.Files)
	assert.EqualValues(t, 1, reads.Load(), "check the preferred quant first")
	proof, err := client.CheckEngineModel(t.Context(), row.ID, sha, p)
	require.NoError(t, err)
	require.NotNil(t, proof)
	assert.Equal(t, []string{first}, proof.Files, "only binary evidence confirms a model")
	assert.Equal(t, "qwen3", proof.FileArchitectures[first], "placement uses the file header even when the repository reports llama")
	assert.EqualValues(t, ggufDetailProbes+1, reads.Load())
	strata, err := NewEngineProfile("strata", strataRelease, "", "qwen4exp")
	require.NoError(t, err)
	assert.False(t, strata.acceptsGGUF("qwen3", 26))
	assert.True(t, strata.acceptsGGUF("qwen4exp", 26))
	limited, err := NewEngineProfile("llamacpp", llamacppRelease, "", "qwen2")
	require.NoError(t, err)
	assert.False(t, limited.acceptsGGUF("qwen3", 15))
	assert.True(t, limited.acceptsGGUF("qwen2", 15))
}

func TestGGUFFileTypeAfterLargeTokenizer(t *testing.T) {
	header, err := os.ReadFile("testdata/qwen3_bf16_header.bin")
	require.NoError(t, err)
	// Larger vocabularies put general.file_type beyond the first 8 MiB.
	// Insert a legal array into the fixture's metadata table, ahead of that field.
	const key = "test.tokenizer"
	prefix := bytes.Clone(header[:24])
	binary.LittleEndian.PutUint64(prefix[16:24], binary.LittleEndian.Uint64(prefix[16:24])+1)
	prefix = binary.LittleEndian.AppendUint64(prefix, uint64(len(key)))
	prefix = append(prefix, key...)
	prefix = binary.LittleEndian.AppendUint32(prefix, 9)  // array
	prefix = binary.LittleEndian.AppendUint32(prefix, 10) // uint64 elements
	prefix = binary.LittleEndian.AppendUint64(prefix, 1<<20)
	padding := make([]byte, 8<<20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(prefix)
		_, _ = w.Write(padding)
		_, _ = w.Write(header[24:])
	}))
	defer server.Close()
	client := NewClient(ClientOptions{BaseURL: server.URL + "/api/models"})
	p, err := NewEngineProfile("llamacpp", llamacppRelease, "")
	require.NoError(t, err)
	arch, _, err := client.ggufFileArchitecture(t.Context(), &ModelInfo{ID: "org/model", SHA: strings.Repeat("a", 40)}, p, "weights.gguf", 1)
	require.NoError(t, err)
	assert.Equal(t, "qwen3", arch)
}

func TestMultimodalCheckpointRequiresProcessor(t *testing.T) {
	f := checkpoints(t)[2]
	p, err := NewEngineProfile("vllm", vllmRelease, "")
	require.NoError(t, err)
	f.Row.ID = "org/vision"
	f.Row.Tags = []string{"safetensors"}
	f.Row.PipelineTag = "image-text-to-text"
	f.Row.LibraryName = "transformers"
	f.Row.Safetensors = map[string]any{"parameters": map[string]any{"BF16": float64(10)}, "total": float64(10)}
	f.Config = json.RawMessage(`{"architectures":["Qwen2_5_VLForConditionalGeneration"],"model_type":"qwen2_5_vl","vision_config":{"hidden_size":1280}}`)
	check := func(f checkpointFixture, want bool) {
		t.Helper()
		c, _ := serveCheckpoint(t, f, p.Format())
		proof, err := c.CheckEngineModel(t.Context(), f.Row.ID, "", p)
		require.NoError(t, err)
		assert.Equal(t, want, proof != nil)
	}
	check(f, true)
	missing := f
	missing.Row.Siblings = slices.DeleteFunc(slices.Clone(f.Row.Siblings), func(s hfSibling) bool {
		return s.Rfilename == "preprocessor_config.json" || s.Rfilename == "processor_config.json"
	})
	check(missing, false)
	f.Config = json.RawMessage(`{"architectures":["Qwen2_5_VLForConditionalGeneration"],"model_type":"qwen2_5_vl","vision_config":{}}`)
	check(f, false)
	f.Config = json.RawMessage(`{"architectures":["Qwen2_5_VLForConditionalGeneration"],"model_type":"qwen2_5_vl"}`)
	check(f, false)
}
