package search

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui"
	pkgClient "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestDeploymentAcceptedWithWorkerRefusalKeepsCauseAndActiveJob(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, apipath.Deployments, r.URL.Path)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"data":{"id":"deploy-43","status":"downloading","nodes":[{"node":"worker-old","status":"failed","error":"runtime release mismatch"},{"node":"worker-new","status":"downloading","job_id":"job-78"}]}}`))
	}))
	t.Cleanup(server.Close)
	m := activeSearch(t, &discoveryFixture{})
	m.client = pkgClient.NewClient(config.ClientNodeConfig{Address: server.URL})
	m.selectedItem = &searchResult{Provider: "huggingface", Name: "org/model"}
	m.Update(m.deployModelToNodes([]string{"worker-old", "worker-new"})())
	require.False(t, m.NavigationBlocked())
	require.Equal(t, StateDetail, m.State)
	require.Equal(t, "deploy-43", m.LastDeployment.ID)
	require.Contains(t, m.PullStatus, "worker-old failed (runtime release mismatch)")
	require.Contains(t, m.PullStatus, "worker-new has job job-78")
	require.Contains(t, m.ViewContent(), "runtime release mismatch")
	require.NotContains(t, m.PullStatus, "started")
}

func TestDeploymentPendingWritePreservesResponseAndBlocksDuplicate(t *testing.T) {
	started, release := make(chan context.Context, 1), make(chan struct{})
	calls := 0
	fixture := &discoveryFixture{deploy: func(ctx context.Context, _ pkgClient.DeployRequest) (*pkgClient.Deployment, error) {
		calls++
		started <- ctx
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &pkgClient.Deployment{ID: "deployment-owned", Nodes: []pkgClient.DeploymentNode{{Node: "worker", JobID: "job-owned"}}}, nil
	}}
	m := activeSearch(t, fixture)
	m.State = StateDetail
	m.selectedItem = &searchResult{Provider: "huggingface", Name: "org/model"}
	command := m.deployModelToNodes([]string{"worker"})
	done := make(chan tea.Msg, 1)
	go func() { done <- command() }()
	ctx := <-started
	_, bounded := ctx.Deadline()
	require.True(t, bounded)
	for _, message := range []tea.Msg{
		tea.KeyPressMsg{Code: tea.KeyEscape}, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl},
		tea.KeyPressMsg{Code: 'm'}, tea.KeyPressMsg{Code: 'p'}, tea.MouseClickMsg{Button: tea.MouseRight}, tui.BreadcrumbClickMsg{Level: 0},
	} {
		_, next := m.Update(message)
		require.Nil(t, next)
		require.True(t, m.NavigationBlocked())
		require.NoError(t, ctx.Err())
		require.Equal(t, statePulling, m.State)
	}
	require.Nil(t, m.quitOrBack())
	require.Nil(t, m.fetchResults())
	require.Nil(t, m.deployModelToNodes([]string{"worker"}))
	close(release)
	_, _ = m.Update(<-done)
	require.False(t, m.NavigationBlocked())
	require.Equal(t, 1, calls)
	require.Equal(t, "deployment-owned", m.LastDeployment.ID)
	require.Equal(t, "job-owned", m.LastDeployment.Nodes[0].JobID)
	require.Contains(t, m.PullStatus, "See Activity")
	require.Equal(t, StateDetail, m.State)
}

func TestDeploymentUnknownOutcomeReleasesNavigationWithoutRetry(t *testing.T) {
	for _, test := range []struct {
		name, want string
		err        error
	}{
		{"deadline", "outcome unknown", context.DeadlineExceeded},
		{"transport", "outcome unknown", errors.New("response lost")},
		{"server", "outcome unknown", &pkgClient.APIError{StatusCode: http.StatusInternalServerError}},
		{"refused", "Deploy refused", &pkgClient.APIError{StatusCode: http.StatusConflict}},
		{"empty-reply", "outcome unknown", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			fixture := &discoveryFixture{deploy: func(ctx context.Context, _ pkgClient.DeployRequest) (*pkgClient.Deployment, error) {
				calls++
				_, bounded := ctx.Deadline()
				require.True(t, bounded)
				return nil, test.err
			}}
			m := activeSearch(t, fixture)
			m.selectedItem = &searchResult{Provider: "huggingface", Name: "org/model"}
			_, _ = m.Update(m.deployModelToNodes(nil)())
			require.False(t, m.NavigationBlocked())
			require.Contains(t, m.PullStatus, test.want)
			if test.want == "outcome unknown" {
				require.Contains(t, m.PullStatus, "Check Activity before retrying")
			}
			require.Equal(t, 1, calls)
			require.Nil(t, m.LastDeployment)
		})
	}
}
