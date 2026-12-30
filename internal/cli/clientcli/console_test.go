package clientcli

import (
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"
	pkgClient "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/access/localproof"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestConsoleCommandPrintsURLAndOpensOnlyInteractiveMode(t *testing.T) {
	for _, test := range []struct {
		name    string
		args    []string
		desktop bool
		openErr error
		opens   int
	}{
		{name: "desktop", desktop: true, opens: 1},
		{name: "print", args: []string{"--print"}, desktop: true},
		{name: "alias", args: []string{"--no-open"}, desktop: true},
		{name: "json", args: []string{"-o", "json"}, desktop: true},
		{name: "yaml", args: []string{"-o", "yaml"}, desktop: true},
		{name: "headless"},
		{name: "failed opener", desktop: true, opens: 1, openErr: errors.New("no browser")},
	} {
		t.Run(test.name, func(t *testing.T) {
			const consoleURL = "https://router.example/console/#overview"
			var stdout, stderr bytes.Buffer
			opened := 0
			handoffs := 0
			root := &cobra.Command{SilenceUsage: true, SilenceErrors: true}
			root.PersistentFlags().StringP("output", "o", "", "format")
			root.AddCommand(newConsoleCmd(func(context.Context) (string, error) { return consoleURL, nil }, func(context.Context) (*pkgClient.ConsoleGrant, error) {
				handoffs++
				return &pkgClient.ConsoleGrant{URL: consoleURL, Token: "temporary-test-code"}, nil
			}, func(got string) error { opened++; require.Equal(t, consoleURL, got); return test.openErr }, func() bool { return test.desktop }))
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs(append([]string{"console"}, test.args...))
			err := root.Execute()
			if test.openErr == nil {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "printed URL")
			}
			require.Equal(t, test.opens, opened)
			if len(test.args) > 0 {
				require.Zero(t, handoffs, "URL-only discovery must not issue a grant")
				require.NotContains(t, stdout.String(), "temporary-test-code")
			} else {
				require.Equal(t, 1, handoffs)
				require.Contains(t, stdout.String(), "temporary-test-code")
			}
			require.Contains(t, stdout.String(), consoleURL)
			if test.name == "json" {
				require.JSONEq(t, `{"url":"`+consoleURL+`"}`, stdout.String())
			}
			if test.name == "yaml" {
				require.Contains(t, stdout.String(), "url:")
			}
		})
	}
}

func TestConsoleCommandIsRegistered(t *testing.T) {
	cmd, _, err := newRootCmd().Find([]string{"console"})
	require.NoError(t, err)
	require.Equal(t, "console", cmd.Name())
}

func TestConsoleLocalUsesRunningInstallationWithoutChangingSavedClient(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ZZROUTER_TEST_HOME", dir)
	t.Setenv("SSH_TTY", "test") // A headless shell must never start a browser.
	t.Setenv("ZZROUTER_ADMIN_API_KEY", "")
	t.Setenv("ZZROUTER_TEST_BROWSER_ENV", "")
	key, err := config.GenerateAPIKey()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"),
		[]byte("ZZROUTER_ADMIN_API_KEY="+key+"\nZZROUTER_TEST_BROWSER_ENV=private\n"), 0o600))
	cm := config.NewConfigManager("zzrouter")
	require.NoError(t, cm.SaveClientConfig(&config.ClientConfig{Node: config.NodeConnection{Address: "other.invalid", Port: 9090}}))
	saved, err := os.ReadFile(cm.GetClientConfigPath())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cm.GetNodeConfigPath(), []byte("auth:\n  admin_key: ZZROUTER_ADMIN_API_KEY\n"), 0o600))
	const consoleURL = "http://localhost:9190/console/"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/zzrouter/v1/access/console-grants" || r.Method != http.MethodPost ||
			r.Header.Get("X-API-Key") != key || r.Header.Get(localproof.Header) != "" {
			t.Error("unexpected console request or authority")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"url":"http://localhost:9190/console/","purpose":"setup","token":"synthetic","expires_at":"2030-01-01T12:00:00Z"}}`))
	}))
	t.Cleanup(server.Close)
	_, err = localproof.New(t.Context(), dir, localproof.File{Endpoint: server.URL, ConsoleURL: consoleURL})
	require.NoError(t, err)
	cmd := NewConsoleCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--local", "--print"})
	require.NoError(t, cmd.Execute())
	require.Equal(t, consoleURL+"#overview\n", out.String())
	require.Zero(t, requests.Load())
	out.Reset()
	cmd = NewConsoleCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--local"})
	require.NoError(t, cmd.Execute())
	require.Equal(t, int32(1), requests.Load())
	require.Contains(t, out.String(), "\nsynthetic\n")
	require.NotContains(t, out.String(), key)
	require.Empty(t, os.Getenv("ZZROUTER_ADMIN_API_KEY"))
	require.Empty(t, os.Getenv("ZZROUTER_TEST_BROWSER_ENV"))
	after, err := os.ReadFile(cm.GetClientConfigPath())
	require.NoError(t, err)
	require.Equal(t, saved, after)
}

func TestConsoleCommandUsesConfiguredTLSClientWithoutHealthPreflight(t *testing.T) {
	t.Setenv("ZZROUTER_TEST_HOME", t.TempDir())
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/.well-known/oauth-authorization-server", r.URL.Path)
		_, _ = w.Write([]byte(`{"issuer":"https://public-router.example"}`))
	}))
	t.Cleanup(server.Close)
	host, portText, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	caPath := filepath.Join(t.TempDir(), "synthetic-ca.pem")
	require.NoError(t, os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600))
	cm := config.NewConfigManager("zzrouter")
	require.NoError(t, cm.SaveClientConfig(&config.ClientConfig{Node: config.NodeConnection{Address: host, Port: port, Secure: true, TLSCACert: caPath}}))
	cmd := NewConsoleCmd()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs([]string{"--print"})
	require.NoError(t, cmd.Execute())
	require.Equal(t, "https://public-router.example/console/#overview\n", output.String())
}
