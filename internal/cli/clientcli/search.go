package clientcli

import (
	"context"
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/stperic/zzrouter/internal/cli/clientcli/shared"
	"github.com/stperic/zzrouter/internal/cli/clientcli/tui/views/search"
	pkgClient "github.com/stperic/zzrouter/internal/client/utils"

	"github.com/spf13/cobra"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	registrysearch "github.com/stperic/zzrouter/pkg/modelregistry/search"
	"github.com/stperic/zzrouter/pkg/ui"
)

// NewSearchCmd creates the search command
func NewSearchCmd() *cobra.Command {
	var (
		cursor   string
		provider string
		limit    int
		listMode bool
		tags     string
		tagLogic string
		sortBy   string
	)

	cmd := &cobra.Command{
		Use:   "search [query]",
		Short: "Search for models",
		Long: `Choose an inference provider, then search the models it supports.
Use Ctrl+P to change providers in the interactive view. Choose a result to
inspect its weights, runtime, and eligible download nodes.

Use --list with --provider for a non-interactive search. A scoped result
includes the format and discovery revision to pass to zzrouter deploy.
Hugging Face tags can narrow an engine's results further.`,
		Example: `  zzrouter search Qwen
  zzrouter search Qwen --provider vllm --list
  zzrouter search Qwen --provider llamacpp
  zzrouter search Mistral --provider mlx --sort likes
  zzrouter search llama --provider ollama --list`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("sort") {
				sortBy = ""
			}
			query := "" // Default to empty (shows popular models)
			if len(args) > 0 {
				query = args[0]
			}
			if listMode {
				return runSearch(cmd.Context(), query, provider, tags, tagLogic, limit, sortBy, cursor)
			}
			if cursor != "" {
				return fmt.Errorf("--cursor requires --list")
			}
			if !cmd.Flags().Changed("logic") {
				tagLogic = ""
			}
			return runInteractiveSearch(cmd.Context(), query, provider, tags, tagLogic, sortBy)
		},
	}

	cmd.Flags().StringVar(&provider, "provider", "", "Inference provider to search (for example, vllm, llamacpp, mlx, or ollama)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Continue a provider search from its next cursor (list mode)")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum number of results (list mode only)")
	cmd.Flags().BoolVarP(&listMode, "list", "l", false, "List mode (table format, non-interactive)")
	cmd.Flags().StringVarP(&tags, "tags", "t", "", "Comma-separated list of tags to filter by")
	cmd.Flags().StringVar(&tagLogic, "logic", "AND", "Tag matching logic: AND or OR")
	cmd.Flags().StringVarP(&sortBy, "sort", "s", "trendingScore", "Sort by: trendingScore, downloads, likes, lastModified, createdAt")
	return cmd
}

// runSearch executes the search and displays results in a table
func runSearch(ctx context.Context, query, providerFilter, tagsStr, tagLogic string, limit int, sortBy, cursor string) error {
	providerFilter = pkgClient.DiscoveryProviderKey(providerFilter)
	if providerFilter == "" {
		return fmt.Errorf("--list requires --provider (for example, vllm, llamacpp, mlx, or ollama)")
	}
	// Use centralized sign-in logic
	client, err := EnsureConnectedCtx(ctx)
	if err != nil {
		return err
	}

	searchTerm := query
	if searchTerm == "" {
		searchTerm = "popular models"
	}
	fmt.Printf("Searching for '%s'", searchTerm)
	if tagsStr != "" {
		fmt.Printf(" with tags: %s (%s)", tagsStr, tagLogic)
	}
	if sortBy != "" && sortBy != "trendingScore" {
		fmt.Printf(" (sorted by %s)", sortBy)
	}
	fmt.Println("...")

	// Call API endpoint with tags support
	response, err := client.SearchModels(ctx, metadata.SearchQuery{Query: query, Provider: providerFilter, Cursor: cursor, Limit: limit, Sort: sortBy, Order: "desc", Tags: tagsStr, Logic: tagLogic, Full: true, Enrich: true})
	if err != nil {
		return fmt.Errorf("search failed: %w", err)
	}

	results := response.Results
	if response.Warning != nil {
		fmt.Fprintln(os.Stderr, response.Warning.Detail)
	}
	if next := response.Pagination.Cursor; response.Pagination.HasNext && next != nil && next.Next != "" {
		defer fmt.Printf("\nContinue with --cursor %s\n", next.Next)
	}

	if len(results) == 0 {
		fmt.Println("\nNo results on this page")
		return nil
	}

	if registrysearch.SupportsEngine(providerFilter) || results[0].Discovery.Compatibility != nil {
		return printEngineSearchResults(response, providerFilter)
	}

	// Get provider from response
	responseProvider := response.Provider

	// Display results
	fmt.Println()
	switch responseProvider {
	case constants.RepoHuggingFace:
		fmt.Printf("%s HuggingFace\n", ui.GetProviderEmoji("huggingface"))
	case constants.RepoOllama:
		fmt.Printf("%s Ollama\n", ui.GetProviderEmoji("ollama"))
	}
	fmt.Println()

	isHuggingFace := responseProvider == constants.RepoHuggingFace || responseProvider == ""
	isOllama := responseProvider == constants.RepoOllama

	// Table header
	if isHuggingFace {
		fmt.Printf("%-50s  %-8s  %-10s  %-8s  %s\n", "MODEL NAME", "TREND", "DOWNLOADS", "LIKES", "UPDATED")
		fmt.Printf("%-50s  %-8s  %-10s  %-8s  %s\n",
			strings.Repeat("─", 50), strings.Repeat("─", 8), strings.Repeat("─", 10), strings.Repeat("─", 8), strings.Repeat("─", 14))
	} else if isOllama {
		fmt.Printf("%-50s  %-10s  %s\n", "MODEL NAME", "DOWNLOADS", "UPDATED")
		fmt.Printf("%-50s  %-10s  %s\n",
			strings.Repeat("─", 50), strings.Repeat("─", 10), strings.Repeat("─", 14))
	} else {
		fmt.Printf("%-50s  %s\n", "MODEL NAME", "DOWNLOADS")
		fmt.Printf("%-50s  %s\n", strings.Repeat("─", 50), strings.Repeat("─", 10))
	}

	// Display results
	for _, entry := range results {
		result := entry.Discovery
		modelID := result.APIID
		if modelID == "" {
			modelID = result.DisplayName
		}
		if len(modelID) > 50 {
			modelID = modelID[:47] + "..."
		}
		downloads, likes, trendingScore := result.Downloads, result.Likes, result.TrendingScore
		modifiedAt := result.ModifiedAt

		updatedDisplay := shared.EmptyValue
		if modifiedAt != "" {
			updatedDisplay = search.FormatRelativeTimeFromISO(modifiedAt)
		}

		if isHuggingFace {
			trendDisplay := shared.EmptyValue
			if trendingScore > 0 {
				trendDisplay = fmt.Sprintf("%.0f", trendingScore)
			}
			fmt.Printf("%-50s  %-8s  %-10s  %-8s  %s\n",
				modelID, trendDisplay, shared.FormatSearchDownloads(downloads), shared.FormatSearchDownloads(likes), updatedDisplay)
		} else if isOllama {
			fmt.Printf("%-50s  %-10s  %s\n",
				modelID, shared.FormatSearchDownloads(downloads), updatedDisplay)
		} else {
			fmt.Printf("%-50s  %s\n",
				modelID, shared.FormatSearchDownloads(downloads))
		}
	}

	fmt.Printf("\nShowing %d result(s)\n", len(results))

	return nil
}

func printEngineSearchResults(page *metadata.SearchPage, provider string) error {
	if page.Provider != provider {
		return fmt.Errorf("the coordinator returned results for a different inference provider")
	}
	for _, entry := range page.Results {
		model := entry.Discovery
		if err := pkgClient.CheckDiscoverySelection(model, provider, model.APIID, "", nil); err != nil {
			return err
		}
		c := model.Compatibility
		fmt.Printf("\n%s  %s %s  %s\n  --provider %s --discovery-revision %s\n", model.APIID, c.Runtime, c.Version, c.Format, c.Engine, c.Revision)
		if c.RequiredFeature != "" {
			fmt.Printf("  Downloading this checkpoint enables %s.\n", c.RequiredFeature)
		}
		for _, file := range c.Files {
			fmt.Printf("  --file %s\n", file)
		}
	}
	return nil
}

// runInteractiveSearch starts the interactive search TUI
func runInteractiveSearch(ctx context.Context, query, provider, tagsStr, tagLogic, sortBy string) error {
	client, err := EnsureConnectedCtx(ctx)
	if err != nil {
		return err
	}

	theme := shared.ResolveUITheme()
	styles := ui.NewStyles(theme)

	m := search.NewSearchTUIModel(client, styles, query, provider, tagsStr, tagLogic, sortBy, false)

	p := tea.NewProgram(m, tea.WithContext(ctx))
	defer m.Deactivate()

	defer func() {
		fmt.Print("\033[?25h")
		fmt.Print("\033[0m")
		fmt.Print("\033[?1049l")
		fmt.Print("\r\n")
		_ = os.Stdout.Sync()
	}()

	if _, err := p.Run(); err != nil {
		return err
	}
	return nil
}
