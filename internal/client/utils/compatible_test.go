package client

import (
	"context"
	"net/http"
	"testing"

	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualDiscoveryRequiresConfirmedInstallationOnChosenNode(t *testing.T) {
	for _, tc := range []struct {
		name, runtime, data string
		expected            bool
	}{
		{"status unavailable", "mlx", "", false},
		{"status omits installation", "mlx", `{"version":"cached"}`, false},
		{"status reports absent", "mlx", `{"installed":false}`, false},
		{"status confirms installation", "mlx", `{"installed":true,"version":"local-build"}`, true},
		{"environment unavailable", "mlx-vlm", "", false},
		{"environment omits installation", "mlx-vlm", `{"provider":"mlx","runtime":"mlx-vlm","node":"worker"}`, false},
		{"other provider", "mlx-vlm", `{"installed":true,"provider":"other","runtime":"mlx-vlm","node":"worker"}`, false},
		{"other runtime", "mlx-vlm", `{"installed":true,"provider":"mlx","runtime":"mlx","node":"worker"}`, false},
		{"other node", "mlx-vlm", `{"installed":true,"provider":"mlx","runtime":"mlx-vlm","node":"elsewhere"}`, false},
		{"named environment installed", "mlx-vlm", `{"installed":true,"provider":"mlx","runtime":"mlx-vlm","node":"worker"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "worker", r.URL.Query().Get("node"))
				if tc.data == "" {
					http.NotFound(w, r)
					return
				}
				_, _ = w.Write([]byte(`{"data":` + tc.data + `}`))
			}))
			node := NodeWithProviders{Name: "worker", Providers: []ProviderWithFormats{{Key: "mlx", Version: "cached"}}}
			selection := &metadata.DiscoveryCompatibility{Engine: "mlx", Runtime: tc.runtime}
			assert.Equal(t, tc.expected, client.discoveryRuntimeMatches(t.Context(), node, selection))
		})
	}
}

func TestNativeOllamaWeightsRequireHealthyRunningDaemon(t *testing.T) {
	capacity := &CompatibleNodes{}
	capacity.Metadata.Assessments = []NodeAssessment{{Node: "worker", Provider: "ollama", Status: "fit"}}
	node := NodeWithProviders{Name: "worker", HealthStatus: "healthy", Providers: []ProviderWithFormats{{Key: "ollama", State: "live", RunScope: "node"}}}
	assert.False(t, capacity.EligibleForWeights(node, "ollama"))
	node.Providers[0].Running = true
	assert.True(t, capacity.EligibleForWeights(node, "ollama"))
	node.HealthStatus = "unknown"
	assert.False(t, capacity.EligibleForWeights(node, "ollama"))
}

func TestCompatibleNodesUsesCanonicalModelQuery(t *testing.T) {
	calls := 0
	client, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		assert.Equal(t, "/zzrouter/v1/nodes/compatible", r.URL.Path)
		assert.Equal(t, "m+variant", r.URL.Query().Get("model"))
		assert.Equal(t, "huggingface", r.URL.Query().Get("registry"))
		assert.Equal(t, "vllm", r.URL.Query().Get("provider"))
		_, err := w.Write([]byte(`{"data":[],"total":0,"metadata":{"assessments":[{"node":"worker","status":"unknown","reason":"missing size"}]}}`))
		require.NoError(t, err)
	}))
	nodes, err := client.GetCompatibleNodes(context.Background(), "m+variant", "huggingface", "vllm")
	require.NoError(t, err)
	assert.Empty(t, nodes.Data)
	require.Len(t, nodes.Metadata.Assessments, 1)
	assert.Equal(t, "unknown", nodes.Metadata.Assessments[0].Status)
	assert.Equal(t, 1, calls)
}
