package client

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScopedDiscoveryRequiresTheSelectedIdentityAndWeights(t *testing.T) {
	selected := metadata.DiscoveryCompatibility{Engine: "vllm", Runtime: "vllm", Version: "1", Format: "safetensors", Architecture: "qwen2", Revision: strings.Repeat("a", 40)}
	canonical := metadata.Discovery{Provider: "huggingface", APIID: "Owner/Model", Compatibility: &selected}
	require.NoError(t, CheckDiscoverySelection(canonical, selected.Engine, "owner/model", selected.Revision, &selected))
	for _, tc := range []struct {
		name string
		edit func(*metadata.Discovery)
	}{
		{"missing proof", func(d *metadata.Discovery) { d.Compatibility = nil }},
		{"changed registry", func(d *metadata.Discovery) { d.Provider = "ollama" }},
		{"changed model", func(d *metadata.Discovery) { d.APIID = "owner/other" }},
		{"changed engine", func(d *metadata.Discovery) { d.Compatibility.Engine = "mlx" }},
		{"changed runtime", func(d *metadata.Discovery) { d.Compatibility.Runtime = "other" }},
		{"changed release", func(d *metadata.Discovery) { d.Compatibility.Version = "2" }},
		{"changed format", func(d *metadata.Discovery) { d.Compatibility.Format = "mlx" }},
		{"changed architecture", func(d *metadata.Discovery) { d.Compatibility.Architecture = "llama" }},
		{"changed revision", func(d *metadata.Discovery) { d.Compatibility.Revision = strings.Repeat("b", 40) }},
		{"mutable revision", func(d *metadata.Discovery) { d.Compatibility.Revision = "main" }},
		{"unexpected files", func(d *metadata.Discovery) { d.Compatibility.Files = []string{"other.gguf"} }},
		{"cloud", func(d *metadata.Discovery) { d.IsCloud = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := selected
			model := metadata.Discovery{Provider: "huggingface", APIID: "owner/model", Compatibility: &current}
			tc.edit(&model)
			require.Error(t, CheckDiscoverySelection(model, selected.Engine, "owner/model", selected.Revision, &selected))
		})
	}
}

func TestManualPreviewChecksItsOwnSelectionAndRevision(t *testing.T) {
	const model = "owner/unlisted"
	const reference = "https://huggingface.co/" + model + "/resolve/main/model.gguf"
	revision := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name string
		edit func(*metadata.HuggingFaceVariantsResponse)
	}{
		{"verified only", func(r *metadata.HuggingFaceVariantsResponse) {
			r.Compatibility, r.ManualSelection = r.ManualSelection, nil
		}},
		{"mixed intent", func(r *metadata.HuggingFaceVariantsResponse) { r.Compatibility = r.ManualSelection }},
		{"different repository", func(r *metadata.HuggingFaceVariantsResponse) { r.ModelID = "owner/changed" }},
		{"different engine", func(r *metadata.HuggingFaceVariantsResponse) { r.ManualSelection.Engine = "mlx" }},
		{"stale revision", func(r *metadata.HuggingFaceVariantsResponse) { r.ManualSelection.Revision = strings.Repeat("b", 40) }},
		{"unlisted file", func(r *metadata.HuggingFaceVariantsResponse) { r.ManualSelection.Files = []string{"changed.gguf"} }},
		{"filename case", func(r *metadata.HuggingFaceVariantsResponse) {
			r.ModelID, r.ManualSelection.Files, r.Variants[0].File = "Owner/Unlisted", []string{"Model.gguf"}, "Model.gguf"
		}},
		{"different variant", func(r *metadata.HuggingFaceVariantsResponse) { r.Variants[0].File = "other/model.gguf" }},
		{"extra variant", func(r *metadata.HuggingFaceVariantsResponse) {
			r.Variants = append(r.Variants, metadata.GGUFVariant{File: "other.gguf"})
		}},
		{"extra selectable file", func(r *metadata.HuggingFaceVariantsResponse) {
			r.ManualSelection.Files = append(r.ManualSelection.Files, "other.gguf")
		}},
		{"missing architecture", func(r *metadata.HuggingFaceVariantsResponse) { r.Variants[0].Architecture = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := metadata.HuggingFaceVariantsResponse{
				ModelID: model, ManualSelection: &metadata.DiscoveryCompatibility{Engine: "llamacpp", Runtime: "llamacpp", Format: "gguf", Revision: revision, Files: []string{"model.gguf"}},
				Variants: []metadata.GGUFVariant{{File: "model.gguf", Architecture: "llama"}},
			}
			tc.edit(&response)
			c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, revision, r.URL.Query().Get("revision"))
				assert.Equal(t, reference, r.URL.Query().Get("id"))
				_ = json.NewEncoder(w).Encode(map[string]any{"data": response})
			}))
			_, err := c.GetManualHuggingFaceVariants(t.Context(), reference, "llamacpp", revision)
			require.Error(t, err)
		})
	}
}

func TestDiscoveryTransportPreservesEnvelopeAndNativeFields(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "test-key", r.Header.Get("X-API-Key"))
		switch r.URL.Path {
		case apipath.RegistriesHuggingFaceVariants:
			assert.Equal(t, "org/model", r.URL.Query().Get("id"))
			assert.Equal(t, "llamacpp", r.URL.Query().Get("provider"))
			_, _ = w.Write([]byte(`{"data":{"model_id":"org/model","variants":[{"file":"model-00001-of-00002.gguf","shards":2,"size_bytes":24,"recommended":true}],"features":[{"feature":"vision","file":"mmproj.gguf","size_bytes":6}]}}`))
		case apipath.Search:
			assert.Equal(t, "A+B", r.URL.Query().Get("q"))
			assert.Equal(t, "OR", r.URL.Query().Get("logic"))
			_, _ = w.Write([]byte(`{"data":{"type":"models","provider":"cloud","results":[{"id":"opaque-id","capabilities":{"vision":true},"discovery":{"provider":"cloud","api_id":"actual-model","display_name":"Friendly model"}}],"total":1,"is_total_exact":false,"pagination":{"limit":2,"offset":0,"has_next":true}}}`))
		case apipath.RegistriesOllamaTags:
			_, _ = w.Write([]byte(`{"data":{"model_id":"qwen3","tags":[{"name":"cloud","is_cloud":true,"context":"128K"}]}}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	variants, err := c.GetHuggingFaceVariants(context.Background(), "org/model", "llamacpp")
	require.NoError(t, err)
	require.Len(t, variants.Variants, 1)
	assert.Equal(t, 2, variants.Variants[0].Shards)
	require.Len(t, variants.Features, 1)
	assert.Equal(t, "vision", variants.Features[0].Feature)
	page, err := c.SearchModels(context.Background(), metadata.SearchQuery{Query: "A+B", Provider: "cloud", Limit: 2, Logic: "OR"})
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	assert.Equal(t, "actual-model", page.Results[0].Discovery.APIID)
	assert.Equal(t, "opaque-id", page.Results[0].Native["id"])
	assert.Equal(t, map[string]any{"vision": true}, page.Results[0].Native["capabilities"])
	assert.False(t, page.IsTotalExact)
	assert.True(t, page.Pagination.HasNext)
	tags, err := c.GetOllamaTags(context.Background(), "qwen3")
	require.NoError(t, err)
	require.Len(t, tags.Tags, 1)
	assert.True(t, tags.Tags[0].IsCloud)
}

func TestDiscoveryCancellationReachesHTTP(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	c, _ := newTestClient(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(cancelled)
	}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := c.SearchModels(ctx, metadata.SearchQuery{}); done <- err }()
	<-started
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	<-cancelled
}

func TestDeploymentTransportPreservesFeatureChoiceAndJobIDs(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, apipath.Deployments, r.URL.Path)
		var req DeployRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		require.NotNil(t, req.Features)
		assert.Empty(t, *req.Features)
		assert.Equal(t, "llamacpp", req.Provider)
		assert.Equal(t, "affected", req.Restart)
		assert.Equal(t, []string{"a", "b"}, req.Nodes)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"data":{"id":"d","nodes":[{"node":"a","job_id":"j1"},{"node":"b","job_id":"j2"}]}}`))
	}))
	empty := []string{}
	deployment, err := c.Deploy(context.Background(), DeployRequest{Model: "org/model", Nodes: []string{"a", "b"}, Provider: "llamacpp", Features: &empty, Restart: "affected"})
	require.NoError(t, err)
	assert.Equal(t, "d", deployment.ID)
	assert.Equal(t, "j2", deployment.Nodes[1].JobID)
}

func TestCompletedDeploymentReportsSkippedTargets(t *testing.T) {
	d := Deployment{ID: "deploy-1", Status: "completed", Nodes: []DeploymentNode{
		{Node: "worker-one", Status: "completed"}, {Node: "worker-two", Status: "skipped", Error: "provider unavailable"},
	}}
	require.ErrorContains(t, d.TargetError(), "worker-two skipped (provider unavailable)")
	d.Nodes, d.NodesSkipped, d.Message = nil, 1, "All 1 nodes skipped"
	require.ErrorContains(t, d.TargetError(), d.Message)
}

func TestDiscoveryTransportReportsMissingServerContract(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"results":[{"id":"model"}]}}`))
	}))
	_, err := c.SearchModels(context.Background(), metadata.SearchQuery{})
	require.ErrorContains(t, err, "missing discovery metadata")
}

func TestDiscoveryTransportPreservesProviderDefaultsAndCursor(t *testing.T) {
	for _, provider := range []string{"huggingface", "ollama", "openai"} {
		t.Run(provider, func(t *testing.T) {
			c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query := r.URL.Query()
				assert.Equal(t, provider, query.Get("provider"))
				assert.NotContains(t, query, "sort")
				assert.NotContains(t, query, "cursor")
				_, _ = w.Write([]byte(`{"data":{"results":[]}}`))
			}))
			_, err := c.SearchModels(t.Context(), metadata.SearchQuery{Provider: provider})
			require.NoError(t, err)
		})
	}
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		assert.Equal(t, "date", query.Get("sort"))
		assert.Equal(t, "cursor&+next", query.Get("cursor"))
		assert.Equal(t, "org", query.Get("author"))
		assert.Equal(t, "A+B", query.Get("q"))
		_, _ = w.Write([]byte(`{"data":{"results":[]}}`))
	}))
	_, err := c.SearchModels(t.Context(), metadata.SearchQuery{Provider: "huggingface", Query: "A+B", Sort: "date", Cursor: "cursor&+next", Author: "org"})
	require.NoError(t, err)
}
