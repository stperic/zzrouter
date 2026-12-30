package clientcli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/stperic/common/mcp/oauth"
	"github.com/stperic/zzrouter/internal/cli/clientcli/shared"
	pkgClient "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/config"
)

// NewConsoleCmd opens the configured coordinator's web console.
func NewConsoleCmd() *cobra.Command {
	var local bool
	var installation *localSession
	cmd := newConsoleCmd(func(ctx context.Context) (string, error) {
		if local {
			session, err := openLocal(ctx, "")
			if err != nil {
				return "", err
			}
			issuer, ok := strings.CutSuffix(session.file.ConsoleURL, "/console/")
			if !ok || oauth.ValidateIssuer(issuer) != nil {
				return "", fmt.Errorf("the local coordinator has no valid console address")
			}
			installation = session
			return session.file.ConsoleURL + "#overview", nil
		}
		host, err := connectedNodeConfig()
		if err != nil {
			return "", err
		}
		return pkgClient.NewClient(*host).ConsoleURL(ctx, pkgClient.ConsoleTarget{})
	}, func(ctx context.Context) (*pkgClient.ConsoleGrant, error) {
		if local {
			return installation.consoleGrant(ctx)
		}
		host, err := connectedNodeConfig()
		if err != nil {
			return nil, err
		}
		return pkgClient.NewClient(*host).BeginConsoleHandoff(ctx, pkgClient.ConsoleTarget{})
	}, shared.OpenFile, shared.BrowserAvailable)
	cmd.Flags().BoolVar(&local, "local", false, "Use the running local installation instead of the saved client connection")
	return cmd
}

// Use the daemon's endpoint and direct transport. The recovery proof is never
// sent for console access, which still requires the configured admin key.
func (s *localSession) consoleGrant(ctx context.Context) (*pkgClient.ConsoleGrant, error) {
	defer s.client.CloseIdleConnections()
	key, err := config.ReadInstallationAdminKey(s.dir)
	if err != nil || key == "" {
		return nil, fmt.Errorf("local administrator access is unavailable in %s, run as the installation account", s.dir)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	grant, err := pkgClient.BeginLocalConsoleHandoff(ctx, s.client, s.file.Endpoint, key)
	if err != nil {
		return nil, err
	}
	if grant.URL != s.file.ConsoleURL+"#overview" {
		return nil, fmt.Errorf("the running coordinator returned a different console address")
	}
	return grant, nil
}

func newConsoleCmd(discover func(context.Context) (string, error), handoff func(context.Context) (*pkgClient.ConsoleGrant, error), open func(string) error, browserAvailable func() bool) *cobra.Command {
	var noOpen bool
	cmd := &cobra.Command{
		Use: "console", Short: "Open the coordinator's web console",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			consoleURL, err := discover(cmd.Context())
			if err != nil {
				return err
			}
			result := struct {
				URL string `json:"url"`
			}{URL: consoleURL}
			if GetOutputFormat(cmd) != OutputTable {
				return OutputData(cmd, result, nil)
			}
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), consoleURL); err != nil {
				return err
			}
			if noOpen {
				return nil
			}
			grant, err := handoff(cmd.Context())
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Temporary console code (expires %s):\n%s\nPaste it into 'Use a temporary code' in the console.\n", grant.ExpiresAt.Local().Format("15:04"), grant.Token); err != nil {
				return err
			}
			if !browserAvailable() {
				cmd.PrintErrln("Open this URL in a browser on your computer. Automatic opening is unavailable in this terminal.")
				return nil
			}
			if err := open(consoleURL); err != nil {
				return fmt.Errorf("could not open the browser; open the printed URL manually: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&noOpen, "print", false, "Print the console URL without opening a browser")
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "Alias for --print")
	return cmd
}
