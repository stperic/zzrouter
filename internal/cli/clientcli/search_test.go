package clientcli

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/require"
)

func TestSearchListPrintsDeployableIdentity(t *testing.T) {
	revision := strings.Repeat("5", 40)
	for _, tc := range []struct {
		provider, apiID, display, want string
	}{
		{"openai", "gpt-4o", "OpenAI: Friendly GPT", "gpt-4o"},
		{"huggingface", "org/canonical-model", "Friendly repository", "org/canonical-model"},
		{"ollama", "", "registry-name-fallback", "registry-name-fallback"},
		{"llamacpp", "org/scoped-model", "Friendly GGUF repo", "org/scoped-model"},
		{"mlx", "org/vision-weights", "Vision model", "org/vision-weights"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			t.Setenv("ZZROUTER_TEST_HOME", t.TempDir())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == apipath.Health {
					w.WriteHeader(http.StatusOK)
					return
				}
				require.Equal(t, apipath.Search, r.URL.Path)
				require.Equal(t, tc.provider, r.URL.Query().Get("provider"))
				model := metadata.Discovery{Provider: tc.provider, APIID: tc.apiID, DisplayName: tc.display}
				if tc.provider == "llamacpp" {
					model.Provider = "huggingface"
					model.Compatibility = &metadata.DiscoveryCompatibility{Engine: tc.provider, Runtime: tc.provider, Version: "b1", Format: "gguf", Revision: revision, Files: []string{"model.gguf"}}
				} else if tc.provider == "mlx" {
					model.Provider = "huggingface"
					model.Compatibility = &metadata.DiscoveryCompatibility{Engine: tc.provider, Runtime: "mlx-vlm", RequiredFeature: "vision", Version: "0.7.6", Format: "mlx", Revision: revision}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": metadata.SearchPage{Provider: tc.provider, Results: []metadata.DiscoveryResult{{Discovery: model}}}})
			}))
			t.Cleanup(server.Close)
			host, portText, err := net.SplitHostPort(server.Listener.Addr().String())
			require.NoError(t, err)
			port, err := strconv.Atoi(portText)
			require.NoError(t, err)
			cm := config.NewConfigManager("zzrouter")
			require.NoError(t, cm.SaveClientConfig(&config.ClientConfig{Node: config.NodeConnection{Address: host, Port: port}}))
			output, err := os.CreateTemp(t.TempDir(), "search-output")
			require.NoError(t, err)
			t.Cleanup(func() { _ = output.Close() })
			stdout := os.Stdout
			t.Cleanup(func() { os.Stdout = stdout })
			os.Stdout = output
			err = runSearch(t.Context(), "", strings.ToUpper(tc.provider), "", "AND", 5, "", "")
			os.Stdout = stdout
			require.NoError(t, err)
			data, err := os.ReadFile(output.Name())
			require.NoError(t, err)
			require.Contains(t, string(data), tc.want, "the printed identifier must be usable in a deploy request")
			if tc.provider == "llamacpp" {
				require.Contains(t, string(data), "--provider llamacpp --discovery-revision "+revision)
				require.Contains(t, string(data), "--file model.gguf")
			}
			if tc.provider == "mlx" {
				require.Contains(t, string(data), "Downloading this checkpoint enables vision.")
			}
			if tc.apiID != "" {
				require.NotContains(t, string(data), tc.display)
			}
		})
	}
}

func TestSearchListRequiresProviderBeforeConnecting(t *testing.T) {
	t.Setenv("ZZROUTER_TEST_HOME", t.TempDir())
	cmd := NewSearchCmd()
	cmd.SetArgs([]string{"--list", "Qwen"})
	require.ErrorContains(t, cmd.ExecuteContext(t.Context()), "--list requires --provider")
}
