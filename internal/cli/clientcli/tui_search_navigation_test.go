package clientcli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui/views/search"
	client "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/ui"
	"github.com/stretchr/testify/require"
)

// chooseHostDiscoveryProvider enters the single provider in the HTTP fixture
// through the same menu and confirmation keys as an interactive user.
func chooseHostDiscoveryProvider(t *testing.T, m *tuiModel) {
	t.Helper()
	activation := m.enterMenuItem(tuiViewSearch)().(tea.BatchMsg)
	providers := activation[0]().(tea.BatchMsg)
	_, cmd := m.Update(providers[0]())
	require.Nil(t, cmd, "catalog requests must wait for confirmation")
	_, catalog := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.NotNil(t, catalog)
	for _, cmd := range catalog().(tea.BatchMsg) {
		m.Update(cmd())
	}
}

func TestHostNavigationDoesNotRetainDirectDeployLoading(t *testing.T) {
	t.Setenv("ZZROUTER_TEST_HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("type") == "providers" {
			_, _ = io.WriteString(w, `{"data":{"results":[{"name":"ollama","enabled":true,"discovery_available":true}]}}`)
			return
		}
		http.Error(w, "synthetic failure", http.StatusInternalServerError)
	}))
	defer server.Close()
	c := client.NewClient(config.ClientNodeConfig{Address: server.URL})
	styles := ui.NewStyles(ui.CatppuccinMocha())
	model := &tuiModel{
		client: c, styles: styles, root: tui.NewEmptyRoot(),
		search: search.NewSearchTUIModel(c, styles, "", "", "", "", "", true),
	}
	defer model.search.Deactivate()
	chooseHostDiscoveryProvider(t, model)
	model.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	for _, ch := range "org/model" {
		model.Update(tea.KeyPressMsg{Code: ch})
	}
	_, validation := model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.NotNil(t, validation)
	model.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 2, Y: 2})
	require.Equal(t, paneMenu, model.pane, "actual breadcrumb handling left Search")
	model.Update(validation())
	chooseHostDiscoveryProvider(t, model)
	model.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	require.Contains(t, model.search.Breadcrumb(), "Direct Deploy")
	model.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.NotContains(t, model.search.Breadcrumb(), "Direct Deploy", "Escape remains available after host navigation and reentry")
}
