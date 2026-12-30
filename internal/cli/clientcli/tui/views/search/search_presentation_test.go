package search

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui"
	client "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/ui"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckpointConfigurationLinksUseTheVerifiedCardFiles(t *testing.T) {
	card := metadata.DiscoveryResult{Discovery: metadata.Discovery{URL: "https://hub.test/org/model?preview=1", Compatibility: &metadata.DiscoveryCompatibility{Engine: "vllm", Revision: strings.Repeat("a", 40)}}}
	links := checkpointConfigLinks(card)
	assert.Len(t, links, 1)
	assert.Equal(t, "config.json", ansi.Strip(links[0].Value))
	assert.Contains(t, links[0].Value, "https://hub.test/org/model/blob/"+strings.Repeat("a", 40)+"/config.json")
	card.Native = map[string]any{"siblings": []any{map[string]any{"rfilename": "nested/generation_config.json"}}}
	assert.Len(t, checkpointConfigLinks(card), 1)
	card.Discovery.URL = "file:///tmp/model"
	assert.Empty(t, checkpointConfigLinks(card))
}

func TestCloudDiscoveryDetailPreservesTokenUnitsAndBothPrices(t *testing.T) {
	for _, tc := range []struct {
		name, prompt, completion, price string
	}{
		{"completion only", "0", "0.000002", "$0.000/$2.00"},
		{"subcent", "0.000000002", "0.000000003", "$0.002/$0.003"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := presentationResult(metadata.DiscoveryResult{Discovery: metadata.Discovery{
				Provider: "openai", APIID: "model", DisplayName: "Friendly model", ContextLength: 131072,
				PricePrompt: tc.prompt, PriceComplete: tc.completion,
			}})
			m := activeSearch(t, &discoveryFixture{})
			m.styles = ui.NewStyles(ui.CatppuccinMocha())
			m.providerConfigs = map[string]searchProviderConfig{"openai": {IsCloud: true}}
			m.selectedItem = &result
			rendered := ansi.Strip(m.viewDetail())
			assert.Contains(t, rendered, "131K")
			assert.Contains(t, rendered, tc.price, "both per-token prices must be scaled once to per-million units")
			assert.Contains(t, rendered, "Price (in/out, per M)")
			assert.NotContains(t, rendered, "Price (out)", "completion price belongs to the shared input/output presentation")
		})
	}
}

func TestNarrowDetailShowsCompleteDeploymentReceipt(t *testing.T) {
	const id = "ac759c0d-90d2-40bd-8bc7-03ca339971ee"
	m := activeSearch(t, &discoveryFixture{})
	m.TermWidth, m.TermHeight = 44, 21
	m.selectedItem = &searchResult{Provider: "huggingface", Name: "org/model"}
	m.PullStatus = deploymentStatus(&client.Deployment{ID: id, Status: constants.StatusCompleted})
	rendered := ansi.Strip(m.viewDetail())
	assert.Contains(t, rendered, "Deployment completed")
	assert.Contains(t, rendered, id)
}

func TestDiscoveryHintsMatchEachHost(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		t.Run(fmt.Sprintf("embedded-%t", embedded), func(t *testing.T) {
			m := activeSearch(t, &discoveryFixture{})
			m.embedded, m.State = embedded, StateDetail
			m.Provider, m.inlineFilter = "vllm", "Qwen"
			m.providerKeys = []string{"llamacpp", "vllm"}
			m.providerConfigs = map[string]searchProviderConfig{
				"llamacpp": {DisplayName: "llamacpp", Enabled: true, Registry: "huggingface"},
				"vllm":     {DisplayName: "vllm", Enabled: true, Registry: "huggingface"},
			}
			m.selectedItem = &searchResult{Provider: "huggingface", Name: "Qwen/Qwen3"}
			if embedded {
				require.Contains(t, m.ViewContent(), "M models")
				require.IsType(t, tui.SwitchToModelsMsg{}, searchKey(m, 'm')())
			} else {
				require.NotContains(t, m.ViewContent(), "M models")
				require.Nil(t, searchKey(m, 'm'))
			}
			searchKey(m, tea.KeyEscape)
			require.Contains(t, m.ViewContent(), "Esc back")
			require.Nil(t, searchKey(m, tea.KeyEscape))
			require.Equal(t, "vllm", m.pickerKeys[m.pickerCursor])
			require.Equal(t, []string{"Discover", "Choose provider"}, m.Breadcrumb())
			require.Equal(t, "Qwen", m.inlineFilter)
			back := searchKey(m, tea.KeyEscape)
			require.NotNil(t, back)
			if embedded {
				require.IsType(t, tui.TuiBackMsg{}, back())
			} else {
				require.IsType(t, tea.QuitMsg{}, back())
			}
		})
	}
}

func TestProviderChooserUsesThemedViewAndFitsNarrowTerminal(t *testing.T) {
	m := activeSearch(t, &discoveryFixture{})
	m.styles = ui.NewStyles(ui.CatppuccinMocha())
	m.pickerAction, m.pickerTitle, m.State = "provider", "Choose an inference provider", statePickerOverlay
	m.pickerItems = []string{"anthropic · Hosted catalog", "llamacpp · GGUF files", "strata · GGUF files", "vllm · Safetensors checkpoint"}
	m.pickerCursor = len(m.pickerItems) - 1
	m.TermWidth, m.TermHeight = 32, 7
	view := m.ViewContent()
	require.Equal(t, m.styles.Theme.Base, m.View().BackgroundColor)
	require.LessOrEqual(t, lipgloss.Width(view), m.TermWidth)
	require.LessOrEqual(t, lipgloss.Height(view), m.TermHeight)
	require.Contains(t, ansi.Strip(view), "▸ vllm")
	require.Contains(t, ansi.Strip(view), "Esc back")
	require.NotContains(t, ansi.Strip(view), "╭")
}

func TestScrolledDetailShowsRegistrationRefusal(t *testing.T) {
	m := activeSearch(t, &discoveryFixture{deploy: func(context.Context, client.DeployRequest) (*client.Deployment, error) {
		return nil, &client.APIError{StatusCode: 429}
	}})
	m.State, m.TermHeight = StateDetail, 13
	m.selectedItem = &searchResult{Provider: "bedrock", Name: "profile-id"}
	m.providerConfigs = map[string]searchProviderConfig{"bedrock": {IsCloud: true, Enabled: true}}
	for i := range 30 {
		m.selectedItem.Metadata = append(m.selectedItem.Metadata, KeyValue{Key: "Field", Value: fmt.Sprint(i)})
	}
	searchKey(m, tea.KeyEnd)
	bottom := m.ViewContent()
	searchKey(m, tea.KeyUp)
	require.NotEqual(t, bottom, m.ViewContent())
	m.Update(searchKey(m, 'p')())
	require.Contains(t, ansi.Strip(m.ViewContent()), "refused")
}
