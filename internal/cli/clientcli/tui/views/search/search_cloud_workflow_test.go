package search

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui"
	client "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/config/templates"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/ui"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestCloudProviderOperatorWorkflows(t *testing.T) {
	modelIDs := map[string]string{
		"anthropic": "claude-opus", "azure": "my-deployment", "bedrock": "us.anthropic.claude-profile",
		"cloudflare": "@cf/meta/llama", "gemini": "gemini-flash", "groq": "llama-versatile",
		"ollama-cloud": "gpt-oss:120b-cloud", "openai": "gpt-test", "openrouter": "openrouter/auto",
	}
	shipped, err := templates.AppsFS.ReadDir("files/providers/cloud")
	require.NoError(t, err)
	require.Len(t, modelIDs, len(shipped))
	for _, entry := range shipped {
		name := entry.Name()
		id := modelIDs[name]
		require.NotEmpty(t, id, name)
		raw, err := templates.AppsFS.ReadFile("files/providers/cloud/" + name + "/config.yaml")
		require.NoError(t, err)
		var service config.ServiceConfig
		require.NoError(t, yaml.Unmarshal(raw, &service))
		require.NotNil(t, service.Runtime)
		supported := service.Runtime.ModelsPath == nil || *service.Runtime.ModelsPath != ""
		for _, mode := range []string{"not connected", "connected", "manual"} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				t.Setenv("ZZROUTER_TEST_HOME", t.TempDir())
				ready := mode != "not connected"
				browse := ready && supported
				provider := metadata.SearchProvider{Name: name, DisplayName: name, IsCloud: true, Enabled: false, DiscoverySupported: &supported, DiscoveryAvailable: &browse, ConnectionReady: &ready, ClientFilter: true}
				writes := make(chan client.DeployRequest, 1)
				cards := make(chan string, 3)
				editorReads := make(chan string, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var data any
					switch r.URL.Path {
					case apipath.Search:
						if r.URL.Query().Get("type") == "providers" {
							data = map[string]any{"results": []metadata.SearchProvider{provider}}
						} else {
							require.True(t, browse)
							require.Equal(t, name, r.URL.Query().Get("provider"))
							data = metadata.SearchPage{Results: []metadata.DiscoveryResult{{Discovery: metadata.Discovery{Provider: name, APIID: id, DisplayName: "Friendly name", IsCloud: true}}}}
						}
					case apipath.Provider(name) + "/connection":
						editorReads <- name
						data = map[string]any{"provider": name, "revision": "1", "fields": []any{}}
					case apipath.ModelCard(name, id):
						cards <- id
						data = metadata.DiscoveryResult{Discovery: metadata.Discovery{Provider: name, APIID: id, DisplayName: "Friendly name", IsCloud: true}}
					case apipath.Deployments:
						require.Equal(t, http.MethodPost, r.Method)
						var registration client.DeployRequest
						require.NoError(t, json.NewDecoder(r.Body).Decode(&registration))
						writes <- registration
						data = client.Deployment{ID: "op-1", Status: constants.StatusCompleted}
					default:
						t.Errorf("unexpected %s %s", r.Method, r.URL)
						http.NotFound(w, r)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
				}))
				t.Cleanup(server.Close)
				m := NewSearchTUIModel(client.NewClient(config.ClientNodeConfig{Address: server.URL}), ui.NewStyles(ui.CatppuccinMocha()), "", name, "", "", "", false)
				m.TermWidth, m.TermHeight = 100, 32
				_ = m.Activate()
				t.Cleanup(m.Deactivate)
				_, load := m.Update(m.fetchProviderConfigs()())
				require.Equal(t, name, m.Provider)
				if load != nil {
					m.Update(load())
				}
				require.Equal(t, StateList, m.State)
				_, _ = m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
				require.Equal(t, []string{name}, m.pickerKeys)
				require.Contains(t, m.ViewContent(), m.providerConfigs[name].status())
				searchKey(m, tea.KeyEscape)
				if !ready {
					require.Contains(t, m.ViewContent(), "connection")
					editor := searchKey(m, tea.KeyEnter)
					require.NotNil(t, editor)
					m.Update(editor())
					require.Len(t, editorReads, 1)
					require.Contains(t, m.ViewContent(), "Connection: "+name)
					_, back := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
					require.IsType(t, tui.NavBackMsg{}, back())
					_, refresh := m.Update(back())
					require.NotNil(t, refresh)
					m.Update(refresh())
					require.Nil(t, m.connectionEditor)
					require.Empty(t, cards)
					require.Empty(t, writes)
					return
				}
				var submit tea.Cmd
				if mode == "manual" || !supported {
					if supported {
						m.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
					} else {
						searchKey(m, tea.KeyEnter)
					}
					require.Equal(t, stateDirectPull, m.State)
					require.Contains(t, m.ViewContent(), "Register with "+name)
					m.Update(tea.PasteMsg{Content: id})
					submit = searchKey(m, tea.KeyEnter)
					require.Empty(t, cards)
				} else {
					_, detail := m.Update(selectSearchVariants(t, m))
					m.Update(detail())
					require.Contains(t, m.ViewContent(), id)
					require.Contains(t, m.ViewContent(), "register")
					submit = searchKey(m, 'p')
					require.Len(t, cards, 1)
				}
				require.NotNil(t, submit)
				require.True(t, m.NavigationBlocked())
				m.Update(submit())
				require.Contains(t, m.PullStatus, "Registered "+id+" with "+name)
				require.Contains(t, m.ViewContent(), "Enable "+name+" in Providers to use this model.")
				require.Len(t, writes, 1)
				require.Equal(t, client.DeployRequest{Registry: name, Provider: name, Model: id}, <-writes)
			})
		}
	}
}

func TestMissingCloudReadinessOmitsManualRegistration(t *testing.T) {
	unsupported := false
	_, configs := parseSearchProviders([]metadata.SearchProvider{{Name: "provider", IsCloud: true, Configured: true, DiscoveryAvailable: &unsupported, DiscoverySupported: &unsupported}})
	require.False(t, configs["provider"].manualCloudID())
}

func TestManualCloudRegistrationRetriesTheExactID(t *testing.T) {
	const id = "us.anthropic.Exact-Profile:0"
	var requests []client.DeployRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != apipath.Deployments {
			t.Errorf("unexpected catalog request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		var request client.DeployRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		requests = append(requests, request)
		if len(requests) == 1 {
			http.Error(w, "try again", http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": client.Deployment{ID: "registration", Status: constants.StatusCompleted}})
	}))
	t.Cleanup(server.Close)
	m := activeSearch(t, &discoveryFixture{})
	m.client = client.NewClient(config.ClientNodeConfig{Address: server.URL})
	m.Provider = "bedrock"
	ready, browse := true, false
	m.providerConfigs = map[string]searchProviderConfig{"bedrock": {IsCloud: true, ConnectionReady: &ready, DiscoveryAvailable: &browse}}
	searchKey(m, tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: id})
	m.Update(searchKey(m, tea.KeyEnter)())
	require.Contains(t, m.PullStatus, "refused")
	retry := searchKey(m, 'p')
	require.True(t, m.NavigationBlocked())
	require.Nil(t, searchKey(m, 'p'))
	m.Update(retry())
	require.Contains(t, m.PullStatus, "Registered "+id)
	expected := client.DeployRequest{Model: id, Registry: "bedrock", Provider: "bedrock"}
	require.Equal(t, []client.DeployRequest{expected, expected}, requests)
}
