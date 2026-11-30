package search

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	tea "charm.land/bubbletea/v2"
	client "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/require"
)

func TestDirectIntentAfterReentryDeploysOnlyCurrentModel(t *testing.T) {
	for _, oldHasHosted := range []bool{false, true} {
		for _, target := range []struct {
			tag, format string
			hosted      bool
		}{{"3b", "mlx", false}, {"7b", "", false}, {"120b-cloud", "", true}} {
			t.Run(fmt.Sprintf("old-has-hosted=%t/new=%s", oldHasHosted, target.tag), func(t *testing.T) {
				id := "model-B:" + target.tag
				payloads := make(chan map[string]any, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var data any
					switch r.URL.Path {
					case apipath.RegistriesOllamaTags:
						tags := []metadata.OllamaTag{{Name: "A-selected"}, {Name: "A-other"}}
						if oldHasHosted {
							tags = append(tags, metadata.OllamaTag{Name: "cloud", IsCloud: true})
						}
						if r.URL.Query().Get("id") == "model-B" {
							tags = []metadata.OllamaTag{{Name: "latest"}, {Name: "3b", IsMLX: true}, {Name: "7b"}, {Name: "120b-cloud", IsCloud: true}}
						}
						data = metadata.OllamaTags{Tags: tags}
					case apipath.ModelCard("ollama", "model-A"):
						data = metadata.DiscoveryResult{Discovery: metadata.Discovery{Provider: "ollama", APIID: "model-A", Description: "A details"}}
					case apipath.ModelCard("ollama", id):
						data = metadata.DiscoveryResult{Discovery: metadata.Discovery{Provider: "ollama", APIID: id, IsCloud: target.hosted}}
					case apipath.Nodes:
						data = []client.NodeWithProviders{
							{Name: "worker", HealthStatus: "healthy", Providers: []client.ProviderWithFormats{{Key: "ollama", Running: true}}},
							{Name: "x86", HealthStatus: "healthy", Providers: []client.ProviderWithFormats{{Key: "ollama", Running: true}}},
							{Name: "stopped", HealthStatus: "healthy", Providers: []client.ProviderWithFormats{{Key: "ollama"}}},
						}
					case apipath.NodesCompatible:
						require.Equal(t, id, r.URL.Query().Get("model"))
						require.Equal(t, "ollama", r.URL.Query().Get("provider"))
						format := r.URL.Query().Get("format")
						require.Equal(t, target.format, format)
						capacity := client.CompatibleNodes{}
						for _, name := range []string{"worker", "stopped"} {
							capacity.Metadata.Assessments = append(capacity.Metadata.Assessments, client.NodeAssessment{Node: name, Provider: "ollama", Status: "fit"})
						}
						x86 := client.NodeAssessment{Node: "x86", Provider: "ollama", Status: "fit"}
						if format == "mlx" {
							x86.Status, x86.UnknownCause = "unknown", "provider_not_eligible"
						}
						capacity.Metadata.Assessments = append(capacity.Metadata.Assessments, x86)
						require.NoError(t, json.NewEncoder(w).Encode(capacity))
						return
					case apipath.Deployments:
						require.Equal(t, http.MethodPost, r.Method)
						var payload map[string]any
						require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
						payloads <- payload
						data = client.Deployment{ID: "B-deployment"}
					default:
						t.Errorf("unexpected request: %s", r.URL)
						http.NotFound(w, r)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
				}))
				t.Cleanup(server.Close)
				m := activeSearch(t, &discoveryFixture{})
				m.client = client.NewClient(config.ClientNodeConfig{Address: server.URL})
				m.Provider = "ollama"
				m.results = []searchResult{{Provider: "ollama", Name: "model-A"}}
				_, variants := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				require.NotNil(t, variants)
				m.Update(variants())
				require.Equal(t, stateVariantSelect, m.State)
				_, detail := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				require.NotNil(t, detail)
				oldDetail := detail()
				m.Update(oldDetail)
				require.Equal(t, "A-selected", m.selectedVariant.Filename)
				m.Deactivate()
				m.State = StateList
				_ = m.Activate()
				m.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
				require.Equal(t, stateDirectPull, m.State)
				m.directPullInput = id
				_, validate := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				require.NotNil(t, validate)
				m.Update(oldDetail)
				require.Equal(t, stateDirectPull, m.State, "queued A work cannot take over the new intent")
				_, next := m.Update(validate())
				if target.hosted {
					require.Nil(t, next)
					require.Equal(t, stateDirectPull, m.State)
					require.Contains(t, m.directPullError, "Ollama Cloud")
					require.Empty(t, payloads)
					return
				}
				require.NotNil(t, next)
				_, detail = m.Update(next())
				require.Equal(t, StateDetail, m.State)
				m.Update(detail())
				require.Equal(t, target.tag, m.selectedVariant.Filename)
				if target.format == "mlx" {
					require.Contains(t, m.ViewContent(), "MLX")
				}
				_, nodes := m.Update(searchKey(m, 'p')())
				m.Update(nodes())
				require.Equal(t, stateNodeSelect, m.State)
				if target.format == "mlx" {
					require.Len(t, m.availableNodes, 1)
				} else {
					require.Len(t, m.availableNodes, 2)
					require.Equal(t, "x86", m.availableNodes[1].name)
				}
				require.Equal(t, "worker", m.availableNodes[0].name)
				m.Update(tea.KeyPressMsg{Code: ' '})
				_, next = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				require.NotNil(t, next)
				require.True(t, m.NavigationBlocked())
				m.Update(next())
				payload := <-payloads
				require.Equal(t, id, payload["model"])
				require.Equal(t, "ollama", payload["registry"])
				require.Equal(t, "ollama", payload["provider"])
				if target.format == "" {
					require.NotContains(t, payload, "format")
				} else {
					require.Equal(t, target.format, payload["format"])
				}
				require.NotContains(t, payload, "file")
				require.Equal(t, []any{"worker"}, payload["nodes"])
				require.False(t, m.NavigationBlocked())
				require.Equal(t, "B-deployment", m.LastDeployment.ID)
				require.Empty(t, m.variants, "a new intent cannot retain A's variant picker")
			})
		}
	}
}
