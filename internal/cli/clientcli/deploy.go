package clientcli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	shared "github.com/stperic/zzrouter/internal/cli/clientcli/shared"

	"github.com/spf13/cobra"
	pkgClient "github.com/stperic/zzrouter/internal/client/utils"
	pkgConfig "github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/ui"
	"github.com/stperic/zzrouter/pkg/utils"
)

// validateNotSubcommand checks if the model name looks like a subcommand or reserved word.
func validateNotSubcommand(modelName string) error {
	reserved := map[string]string{
		"status":  "Use 'zzrouter deploy status' to show download progress",
		"ps":      "Use 'zzrouter ps' to show running models, or 'zzrouter deploy status' for downloads",
		"list":    "Use 'zzrouter ls' to list available models",
		"ls":      "Use 'zzrouter ls' to list available models",
		"clean":   "Use 'zzrouter deploy clean' to clean completed downloads",
		"stop":    "Use 'zzrouter deploy stop' to stop ongoing downloads",
		"help":    "Use 'zzrouter deploy --help' for help",
		"version": "Use 'zzrouter version' to show version",
	}

	modelLower := strings.ToLower(strings.TrimSpace(modelName))

	if suggestion, isReserved := reserved[modelLower]; isReserved {
		return fmt.Errorf("'%s' is not a valid model name.\n\n%s %s", modelName, ui.GetInfoEmoji(), suggestion)
	}

	return nil
}

// NewDeployCmd creates the deploy command group for downloading models.
func NewDeployCmd() *cobra.Command {
	var registry string
	var provider string
	var model string
	var node string
	var file string
	var revision string
	var toNodes []string
	var toAll bool
	var force bool
	var watch bool

	cmd := &cobra.Command{
		Use:     "deploy [model]",
		Aliases: []string{"pull"},
		Short:   "Deploy and download model(s)",
		Long: `Download language models from Ollama or HuggingFace repositories.

FLEXIBLE MODEL NOTATION:
  1. Simple model name:          llama2:latest
  2. Repo/model:                 hf/meta-llama/Llama-3:8b
  3. Model@node:                 llama2@gpu-server
  4. Node::repo/model:           localhost::ollama/gemma:7b
  5. Full notation:              gpu-server::hf/microsoft/phi-2

REPOSITORIES:
  ollama       # Ollama model registry (default for simple names)
  hf           # HuggingFace model hub (alias: huggingface)
  gguf         # GGUF format models
  local        # Local models

AUTO-DETECTION:
  Models with '/' are auto-detected as HuggingFace (e.g., org/model-name)
  Models without '/' default to Ollama (e.g., llama2:latest)

VARIANT SELECTION:
  --file <filename>             # Download specific variant file

OVERRIDE FLAGS:
  --node <name>                 # Single-node deploy
  --provider <name>             # Select the inference provider
  --registry <name>             # Override the model source registry
  --file <filename>             # Specific GGUF variant file

MULTI-NODE DEPLOY:
  --to <node1,node2,...>        # Deploy to specific nodes
  --to-all                      # Deploy to all compatible nodes

USAGE:
  zzrouter deploy llama2:latest
  zzrouter deploy hf/meta-llama/Llama-3:8b
  zzrouter deploy --node gpu-server llama2:latest
  zzrouter deploy bartowski/Llama-3.2-3B-Instruct-GGUF --file llama-3.2-3b-instruct.Q4_K_M.gguf
  zzrouter deploy llama2 --to-all
  zzrouter deploy llama2 --to gpu-1,gpu-2,gpu-3`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			modelIdentifier := model
			if len(args) > 0 {
				modelIdentifier = args[0]
			}

			if modelIdentifier == "" {
				return cmd.Help()
			}

			if err := validateNotSubcommand(modelIdentifier); err != nil {
				return err
			}

			// Pass model string through unchanged. The server parser
			// handles #file, @node, and registry detection.
			request := pkgClient.DeployRequest{Model: modelIdentifier, Provider: provider, Registry: registry, File: file, DiscoveryRevision: revision, Force: force}
			return runDeploy(cmd.Context(), request, node, toNodes, toAll, watch)
		},
	}

	cmd.Flags().StringVarP(&provider, "provider", "a", "", "Inference provider to serve the model (for example, llamacpp or mlx)")
	cmd.Flags().StringVar(&registry, "registry", "", "Model source registry (auto-detected: ollama for simple names, huggingface for org/model)")
	cmd.Flags().StringVar(&model, "model", "", "Model name to download")
	cmd.Flags().StringVarP(&node, "node", "n", "", "Target node in cluster")
	cmd.Flags().StringVar(&file, "file", "", "Specific file/variant to download")
	cmd.Flags().StringVar(&revision, "discovery-revision", "", "Hugging Face revision verified by a provider search; use with --provider")
	cmd.Flags().StringSliceVar(&toNodes, "to", nil, "Target nodes for multi-node deploy (comma-separated)")
	cmd.Flags().BoolVar(&toAll, "to-all", false, "Deploy to all compatible nodes in cluster")
	cmd.Flags().BoolVar(&force, "force", false, "Download even if no compatible provider exists on the target node")
	cmd.Flags().BoolVarP(&watch, "watch", "w", false, "Stream live progress until the deploy completes (single-node only)")

	cmd.AddCommand(
		newDeployStatusCmd(),
		newDeployStopCmd(),
		newDeployVariantsCmd(),
	)

	return cmd
}

func newDeployStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status [job_id]",
		Short: "Show status of ongoing downloads and deploy jobs",
		Long: `Display the progress and status of deploy jobs.

Without arguments, lists every job. With a job ID, shows per-node detail.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return runDeploymentDetail(args[0])
			}
			return runDeployStatus(nil)
		},
	}
}

func newDeployVariantsCmd() *cobra.Command {
	var provider, revision string
	cmd := &cobra.Command{
		Use:   "variants <org/repo>",
		Short: "Show available Hugging Face weights and provider-verified variants",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDeployVariants(cmd.Context(), args[0], provider, revision)
		},
	}
	cmd.Flags().StringVar(&provider, "provider", "", "Show weights verified for this inference provider")
	cmd.Flags().StringVar(&revision, "discovery-revision", "", "Hugging Face revision from provider search")
	return cmd
}

func runDeployVariants(ctx context.Context, modelID, provider, revision string) error {
	provider = pkgClient.DiscoveryProviderKey(provider)
	renderer := ui.NewRenderer(ui.RendererOptions{Adaptive: true, MinWidth: 80})
	defer func() { _ = renderer.Close() }()

	client, err := EnsureConnectedCtx(ctx)
	if err != nil {
		return err
	}

	var resp *metadata.HuggingFaceVariantsResponse
	if provider != "" {
		resp, err = client.GetDiscoveryVariants(ctx, modelID, provider, revision)
	} else if revision != "" {
		return fmt.Errorf("--discovery-revision requires --provider")
	} else {
		resp, err = client.GetHuggingFaceVariants(ctx, modelID, "")
	}
	if err != nil {
		return fmt.Errorf("%s", shared.ExtractUserFriendlyError(err))
	}

	var scope string
	if provider != "" {
		proof := resp.Compatibility
		scope = " --provider " + proof.Engine + " --discovery-revision " + proof.Revision
		if proof.Format != metadata.FormatGGUF {
			fmt.Printf("Complete %s checkpoint.\n  zzrouter deploy %s%s\n", proof.Format, resp.ModelID, scope)
			return nil
		}
	}
	if len(resp.Variants) == 0 {
		_ = renderer.ShowMessage(fmt.Sprintf("No GGUF variants found in %s (non-GGUF files: %d)", resp.ModelID, resp.NonGGUFFiles), ui.LevelWarning)
		return nil
	}
	fmt.Printf("\nRepo: %s\n", resp.ModelID)
	fmt.Printf("GGUF variants: %d | Non-GGUF files: %d\n\n", len(resp.Variants), resp.NonGGUFFiles)

	tableData := ui.TableData{
		Columns: []ui.TableColumn{
			{Header: "FILE", MaxWidth: 50},
			{Header: "QUANT", MaxWidth: 10},
			{Header: "BITS", MaxWidth: 6},
			{Header: "SIZE", MaxWidth: 10},
			{Header: "PICK", MaxWidth: 0},
		},
		MinColumns: 4,
		Rows:       [][]string{},
	}

	var recommendedFile, recommendedReason string
	for _, v := range resp.Variants {
		pick := ""
		if v.Recommended {
			pick = "← " + v.RecommendationReason
			recommendedFile = v.File
			recommendedReason = v.RecommendationReason
		}
		bitsStr := "-"
		if v.Bits > 0 {
			bitsStr = fmt.Sprintf("%d", v.Bits)
		}
		quant := v.Quantization
		if quant == "" {
			quant = "-"
		}
		tableData.Rows = append(tableData.Rows, []string{
			ui.TruncateString(v.File, 50),
			quant,
			bitsStr,
			v.SizeHuman,
			pick,
		})
	}

	if err := renderer.RenderTable(tableData); err != nil {
		return fmt.Errorf("failed to render table: %w", err)
	}

	fmt.Println()
	if recommendedFile != "" {
		_ = renderer.ShowMessage(fmt.Sprintf("Recommended: %s (%s)", recommendedFile, recommendedReason), ui.LevelInfo)
		fmt.Printf("\nDeploy it with:\n  zzrouter deploy %s%s --file %s\n\n", resp.ModelID, scope, recommendedFile)
	} else {
		fmt.Printf("Deploy one with:\n  zzrouter deploy %s%s --file <FILE>\n\n", resp.ModelID, scope)
	}
	return nil
}

func newDeployStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Stop all active deploy jobs",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDeployStop(nil)
		},
	}
}

// runDeploy is the single unified path for all deploy invocations. It
// resolves Nodes client-side (via --node/--to/--to-all or interactive
// selectDownloadNode) so the server never needs to infer targets.
func runDeploy(ctx context.Context, request pkgClient.DeployRequest, singleNode string, toNodes []string, toAll, watch bool) error {
	if request.DiscoveryRevision != "" {
		request.Provider = pkgClient.DiscoveryProviderKey(request.Provider)
	}
	if request.DiscoveryRevision != "" && (request.Provider == "" || request.Registry != "" && constants.NormalizeRegistry(request.Registry) != constants.RepoHuggingFace) {
		return fmt.Errorf("--discovery-revision requires a Hugging Face model and --provider")
	}
	client, err := EnsureConnectedCtx(ctx)
	if err != nil {
		return err
	}

	modelIdentifier, provider := request.Model, request.Provider
	proof, architecture, err := checkDiscoveryWeights(ctx, client, &request, toAll || singleNode == "" && len(toNodes) == 0)
	if err != nil {
		return err
	}
	if proof != nil && proof.RequiredFeature != "" {
		fmt.Printf("Downloading this checkpoint enables %s.\n", proof.RequiredFeature)
	}
	var nodes []string
	switch {
	case toAll:
		compatibleNodes, err := client.GetCompatibleNodesForWeights(ctx, modelIdentifier, request.Registry, provider, request.Format, architecture, proof)
		if err != nil {
			return fmt.Errorf("failed to fetch compatible nodes: %w", err)
		}
		if proof != nil {
			inventory, err := client.GetNodeInventory(ctx)
			if err != nil {
				return err
			}
			names := make(map[string]bool, len(compatibleNodes.Data))
			for _, n := range compatibleNodes.Data {
				names[n.Name] = true
			}
			inventory = slices.DeleteFunc(inventory, func(n pkgClient.NodeWithProviders) bool { return !names[n.Name] })
			compatibleNodes.Data = client.DiscoveryNodes(ctx, inventory, compatibleNodes, proof)
		}
		if len(compatibleNodes.Data) == 0 {
			return fmt.Errorf("no confirmed capacity fit for model '%s'; unknown capacity is not a refusal to download, select a node explicitly", modelIdentifier)
		}
		for _, host := range compatibleNodes.Data {
			nodes = append(nodes, host.Name)
		}
		fmt.Printf("Found %d compatible nodes: %s\n\n", len(nodes), strings.Join(nodes, ", "))
		// --to-all is destructive: every compatible node triggers a
		// download. Confirm unless --force was passed; deny by default
		// on non-TTY so CI runs don't fire off mass deploys silently.
		if !request.Force {
			prompt := fmt.Sprintf("Deploy '%s' to all %d nodes? [y/N]: ", modelIdentifier, len(nodes))
			if !confirmYN(prompt) {
				fmt.Println("Aborted.")
				return nil
			}
		}
	case len(toNodes) > 0:
		nodes = toNodes
	case singleNode != "":
		nodes = []string{singleNode}
	default:
		selected, err := selectDownloadNode(ctx, client, request, proof, architecture)
		if err != nil {
			return err
		}
		nodes = []string{selected}
	}

	request.Nodes = nodes
	resp, err := client.Deploy(ctx, request)
	if err != nil {
		return fmt.Errorf("%s", shared.ExtractUserFriendlyError(err))
	}
	return reportDeployment(ctx, client, resp, watch)
}

func reportDeployment(ctx context.Context, client *pkgClient.Client, resp *pkgClient.Deployment, watch bool) error {
	fmt.Printf("Deployment %s\n", resp.ID)
	fmt.Printf("  Model: %s\n", resp.Model)
	fmt.Printf("  Status: %s\n", resp.Status)
	for _, n := range resp.Nodes {
		fmt.Printf("  %s: %s", n.Node, n.Status)
		if n.JobID != "" {
			fmt.Printf(" (job %s)", n.JobID)
		}
		if n.Error != "" {
			fmt.Printf("  %s", n.Error)
		}
		fmt.Println()
	}
	fmt.Printf("Track this deployment with zzrouter deploy status %s\n", resp.ID)
	failure := resp.TargetError()
	jobs := resp.ActiveJobs()
	if !watch || len(jobs) == 0 {
		return failure
	}
	target := jobs[0]
	if len(jobs) > 1 {
		fmt.Printf("Watching %s (job %s). Deployment status includes every target.\n", target.Node, target.JobID)
	}
	label := fmt.Sprintf("Deploying %s to %s", resp.Model, target.Node)
	return errors.Join(failure, RenderJobProgress(ctx, client, target.JobID, target.Node, label))
}

// checkDiscoveryWeights pins the requested format and resolves the selected weights' architecture for node placement.
func checkDiscoveryWeights(ctx context.Context, client *pkgClient.Client, request *pkgClient.DeployRequest, assessNodes bool) (*metadata.DiscoveryCompatibility, string, error) {
	if request.DiscoveryRevision == "" {
		return nil, "", nil
	}
	provider, model, revision := request.Provider, request.Model, request.DiscoveryRevision
	card, err := client.GetModelCardAtRevision(ctx, provider, model, revision)
	if err != nil {
		return nil, "", err
	}
	if err = pkgClient.CheckDiscoverySelection(card.Discovery, provider, model, revision, nil); err != nil {
		return nil, "", err
	}
	proof := card.Discovery.Compatibility
	request.Registry, request.Format = card.Discovery.Provider, proof.Format
	if proof.Format != metadata.FormatGGUF {
		if request.File != "" {
			return nil, "", fmt.Errorf("%s requires the whole %s checkpoint; omit --file", provider, proof.Format)
		}
		return proof, proof.Architecture, nil
	}
	if !slices.Contains(proof.Files, request.File) {
		return nil, "", fmt.Errorf("choose a verified GGUF file with --file; inspect the files with zzrouter deploy variants %s --provider %s --discovery-revision %s", model, provider, revision)
	}
	if !assessNodes {
		return proof, "", nil
	}
	variants, err := client.GetDiscoveryVariants(ctx, model, provider, revision)
	if err != nil {
		return nil, "", err
	}
	if pkgClient.SameDiscoveryWeights(proof, variants.Compatibility) {
		for _, v := range variants.Variants {
			if v.File == request.File && v.Architecture != "" {
				return proof, v.Architecture, nil
			}
		}
	}
	return nil, "", fmt.Errorf("the coordinator could not verify the architecture of %s for %s", request.File, provider)
}

// selectDownloadNode lists inventory for an explicit download choice.
func selectDownloadNode(ctx context.Context, client *pkgClient.Client, request pkgClient.DeployRequest, proof *metadata.DiscoveryCompatibility, architecture string) (string, error) {
	modelName, registry, provider := request.Model, request.Registry, request.Provider
	renderer := ui.NewRenderer(ui.RendererOptions{
		Adaptive: true,
		MinWidth: 80,
	})
	defer func() { _ = renderer.Close() }()

	nodes, err := client.GetNodeInventory(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to fetch nodes: %w", err)
	}

	if len(nodes) == 0 {
		return "", fmt.Errorf("no download nodes available for model '%s'", modelName)
	}

	fmt.Printf("\nModel: %s\n", modelName)
	repositoryDisplay := registry
	if repositoryDisplay == "" {
		repositoryDisplay = "(auto-detect)"
	}
	format := request.Format
	if format == "" {
		format = detectFormat(modelName)
	}
	fmt.Printf("Format: %s | Repository: %s\n\n", format, repositoryDisplay)
	fmt.Printf("Select download destination:\n\n")
	assessments, assessmentErr := client.GetCompatibleNodesForWeights(ctx, modelName, registry, provider, request.Format, architecture, proof)
	if proof != nil {
		if assessmentErr != nil {
			return "", assessmentErr
		}
		nodes = client.DiscoveryNodes(ctx, nodes, assessments, proof)
		fmt.Printf("Requires %s %s. The coordinator checks the installed version before download.\n", proof.Runtime, proof.Version)
		if len(nodes) == 0 {
			return "", fmt.Errorf("no healthy node is eligible for %s with %s", modelName, provider)
		}
	}
	if assessmentErr != nil {
		fmt.Println("Capacity is unknown. The server checks download admission.")
	}
	if assessments != nil {
		for _, assessment := range assessments.Metadata.Assessments {
			fmt.Printf("%s / %s: %s. %s\n", assessment.Node, assessment.Provider, assessment.Status, assessment.Reason)
		}
	}

	tableData := ui.TableData{
		Columns: []ui.TableColumn{
			{Header: "#", MaxWidth: 4},
			{Header: "NODE", MaxWidth: 20},
			{Header: "PROVIDERS", MaxWidth: 30},
			{Header: "DISK FREE", MaxWidth: 0},
		},
		MinColumns: 4,
		Rows:       [][]string{},
	}

	for i, host := range nodes {
		providerTypes := make([]string, len(host.Providers))
		for j, p := range host.Providers {
			providerTypes[j] = p.Type
		}
		providersDisplay := strings.Join(providerTypes, ", ")
		if providersDisplay == "" {
			providersDisplay = "(no providers)"
		}

		diskDisplay := "-"
		if host.DiskInfo != nil {
			diskDisplay = fmt.Sprintf("%.1f GB", host.DiskInfo.AvailableGB)
		}

		tableData.Rows = append(tableData.Rows, []string{
			fmt.Sprintf("%d", i+1),
			host.Name,
			providersDisplay,
			diskDisplay,
		})
	}

	if err := renderer.RenderTable(tableData); err != nil {
		return "", fmt.Errorf("failed to render table: %w", err)
	}

	input := readLine(fmt.Sprintf("\nSelect node (1-%d) or press Enter to cancel: ", len(nodes)))
	if input == "" {
		return "", fmt.Errorf("download cancelled")
	}

	var selection int
	_, err = fmt.Sscanf(input, "%d", &selection)
	if err != nil || selection < 1 || selection > len(nodes) {
		return "", fmt.Errorf("invalid selection: %s (must be 1-%d)", input, len(nodes))
	}

	selectedNode := nodes[selection-1].Name
	fmt.Printf("Selected: %s\n\n", selectedNode)
	return selectedNode, nil
}

// detectFormat detects the format from model name (display helper).
func detectFormat(modelName string) string {
	if f := modelregistry.DetectFormatFromName(modelName); f != "" {
		return f
	}
	return "auto-detect"
}

func runDeployStatus(_ *pkgConfig.ClientConfig) error {
	renderer := ui.NewRenderer(ui.RendererOptions{
		Adaptive: true,
		MinWidth: 80,
	})
	defer func() { _ = renderer.Close() }()

	client, err := EnsureConnected()
	if err != nil {
		return err
	}

	jobs, err := client.ListDeployments()
	if err != nil {
		_ = renderer.ShowMessage(fmt.Sprintf("Node is not reachable: %v", err), ui.LevelWarning)
		return nil
	}

	if len(jobs) == 0 {
		_ = renderer.ShowMessage("No deploy jobs found.", ui.LevelInfo)
		fmt.Println()
		return nil
	}

	tableData := ui.TableData{
		Columns: []ui.TableColumn{
			{Header: "JOB ID", MaxWidth: 15},
			{Header: "MODEL", MaxWidth: 35},
			{Header: "STATUS", MaxWidth: 15},
			{Header: "NODES", MaxWidth: 25},
			{Header: "PROGRESS", MaxWidth: 0},
		},
		MinColumns: 4,
		Rows:       [][]string{},
	}

	for _, job := range jobs {
		statusDisplay := fmt.Sprintf("%s %s", deploymentStatusEmoji(job.Status), job.Status)

		nodesStr := fmt.Sprintf("%d/%d complete", job.NodesComplete, job.NodesTotal)
		if job.NodesFailed > 0 {
			nodesStr += fmt.Sprintf(" (%d failed)", job.NodesFailed)
		}

		progressStr := "-"
		var bytesDownloaded, bytesTotal int64
		for _, n := range job.Nodes {
			bytesDownloaded += n.BytesDownloaded
			bytesTotal += n.BytesTotal
		}
		if bytesTotal > 0 {
			progressStr = fmt.Sprintf("%.1f%% (%s / %s)",
				float64(bytesDownloaded)/float64(bytesTotal)*100,
				shared.FormatSize(bytesDownloaded),
				shared.FormatSize(bytesTotal))
		}

		tableData.Rows = append(tableData.Rows, []string{
			job.ID,
			ui.TruncateString(utils.FormatModelName(job.Model), 35),
			statusDisplay,
			nodesStr,
			progressStr,
		})
	}

	if err := renderer.RenderTable(tableData); err != nil {
		return fmt.Errorf("failed to render table: %w", err)
	}

	fmt.Println()
	_ = renderer.ShowMessage("Use 'zzrouter deploy status <job_id>' to see per-node details", ui.LevelInfo)
	fmt.Println()

	return nil
}

func runDeployStop(_ *pkgConfig.ClientConfig) error {
	fmt.Println("Cancelling active deploy jobs...")

	client, err := EnsureConnected()
	if err != nil {
		return err
	}

	if err := client.StopAllDeployments(""); err != nil {
		fmt.Printf("Node is not reachable: %v\n", err)
		return nil
	}

	fmt.Println("Cancelled active deploy jobs")
	return nil
}

// shared.DownloadOption represents a host/provider combination for downloading.

// runDeploymentDetail shows detailed status for a specific job.
func runDeploymentDetail(jobID string) error {
	renderer := ui.NewRenderer(ui.RendererOptions{
		Adaptive: true,
		MinWidth: 80,
	})
	defer func() { _ = renderer.Close() }()

	client, err := EnsureConnected()
	if err != nil {
		return err
	}

	job, err := client.GetDeployment(jobID)
	if err != nil {
		return fmt.Errorf("failed to get job details: %w", err)
	}

	if job == nil {
		return fmt.Errorf("job not found: %s", jobID)
	}

	fmt.Printf("\nDeploy Job: %s\n", job.ID)
	fmt.Printf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n")
	fmt.Printf("  Model: %s\n", job.Model)
	fmt.Printf("  Format: %s\n", job.Format)
	fmt.Printf("  Status: %s - %s\n", job.Status, job.Message)
	fmt.Printf("  Created: %s\n", job.CreatedAt)
	fmt.Println()

	if len(job.Nodes) == 0 {
		_ = renderer.ShowMessage("No node progress data available.", ui.LevelWarning)
		return nil
	}

	fmt.Printf("Node Progress:\n")
	fmt.Printf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n")

	tableData := ui.TableData{
		Columns: []ui.TableColumn{
			{Header: "#", MaxWidth: 4},
			{Header: "NODE", MaxWidth: 20},
			{Header: "STATUS", MaxWidth: 15},
			{Header: "SOURCE", MaxWidth: 15},
			{Header: "PROGRESS", MaxWidth: 10},
			{Header: "SPEED", MaxWidth: 0},
			{Header: "ETA", MaxWidth: 0},
		},
		MinColumns: 4,
		Rows:       [][]string{},
	}

	for i, node := range job.Nodes {
		statusDisplay := fmt.Sprintf("%s %s", deploymentNodeStatusEmoji(node.Status), node.Status)

		sourceDisplay := node.Source
		if sourceDisplay == "internet" {
			sourceDisplay = "🌐 internet"
		} else if sourceDisplay != "" {
			sourceDisplay = "🔗 " + sourceDisplay
		}

		progressStr := fmt.Sprintf("%.1f%%", node.Progress)
		if node.Progress == 0 && node.Status == constants.StatusPending {
			progressStr = "-"
		}

		speedStr := "-"
		if node.Speed > 0 {
			speedStr = shared.FormatSpeed(node.Speed)
		}

		etaStr := "-"
		if node.Status == constants.StatusDownloading && node.BytesTotal > 0 && node.Speed > 0 {
			remaining := node.BytesTotal - node.BytesDownloaded
			if remaining > 0 {
				etaStr = shared.FormatDuration(time.Duration(remaining/node.Speed)*time.Second, true)
			}
		}

		tableData.Rows = append(tableData.Rows, []string{
			fmt.Sprintf("%d", i+1),
			node.Node,
			statusDisplay,
			sourceDisplay,
			progressStr,
			speedStr,
			etaStr,
		})
	}

	if err := renderer.RenderTable(tableData); err != nil {
		return fmt.Errorf("failed to render table: %w", err)
	}

	fmt.Printf("\nSummary: %d complete, %d in progress, %d failed (%d total)\n",
		job.NodesComplete, job.NodesInProgress, job.NodesFailed, job.NodesTotal)
	fmt.Println()

	return nil
}

// "syncing" and "verifying" are transitional labels emitted by the download
// manager that have no first-class constant in pkg/deployment — they're
// intermediate states inside the downloading phase.
const (
	statusSyncing   = "syncing"
	statusVerifying = "verifying"
)

func deploymentStatusEmoji(status constants.Status) string {
	switch status {
	case constants.StatusPending:
		return "⏳"
	case constants.StatusDownloading:
		return "⬇️"
	case constants.Status(statusSyncing):
		return "🔄"
	case constants.StatusCompleted:
		return ui.GetCheckEmoji()
	case constants.StatusFailed:
		return "❌"
	case constants.StatusCancelled:
		return "🚫"
	}
	return ""
}

func deploymentNodeStatusEmoji(status constants.Status) string {
	switch status {
	case constants.StatusPending:
		return "⏳"
	case constants.StatusDownloading:
		return "⬇️"
	case constants.Status(statusSyncing):
		return "🔄"
	case constants.Status(statusVerifying):
		return "🔍"
	case constants.StatusCompleted:
		return ui.GetCheckEmoji()
	case constants.StatusFailed:
		return "❌"
	case constants.StatusSkipped:
		return "⏭️"
	}
	return ""
}
