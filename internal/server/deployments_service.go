package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	pkgConfig "github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/modelregistry"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/modelregistry/search"
	"github.com/stperic/zzrouter/pkg/routing"
)

// ============================================================================
// Deployments Service - Business Logic Layer
// ============================================================================
//
// A Deployment represents "place this model on these nodes" — the unit of work
// that replaces the former one-off and multi-node /pulls split. A deploy may
// download (for local repos) or register (for cloud providers); both shapes
// produce the same job-shaped response. Per-node execution fans out to the
// internal /zzrouter/v1/internal/deployments primitive.

// DeploymentsService orchestrates a deployment across one or many target nodes.
type DeploymentsService struct {
	router         routing.Router
	tracker        *DeploymentTracker
	nodeInfo       NodeNamer
	appsConfig     func() *pkgConfig.AppsConfig
	repoFiles      func(context.Context, string) (metadata.RepoFiles, error)
	revisionFiles  func(context.Context, string, string) (metadata.RepoFiles, error)
	checkDiscovery discoveryCheck
	refresher      *runsRefresher
	jobs           *jobAccess
	shutdown       func() context.Context
	observerMu     sync.Mutex
	observerCtx    context.Context
	observerCancel context.CancelFunc
	observerWG     *sync.WaitGroup

	// resolveNodeURL returns a target node's public URL, used as the
	// SourceURL when dispatching /sync/deploy. Optional — when nil,
	// peer sync is skipped and Deploy falls back to parallel pulls
	// from the registry on every target.
	resolveNodeURL func(node string) string
	peerClient     func() *http.Client
	peerURL        func(string) string
}

// NewDeploymentsService creates a DeploymentsService.
func NewDeploymentsService(router routing.Router, nodeInfo NodeNamer, appsConfig func() *pkgConfig.AppsConfig) *DeploymentsService {
	s := &DeploymentsService{
		router:     router,
		tracker:    NewDeploymentTracker(),
		nodeInfo:   nodeInfo,
		appsConfig: appsConfig,
	}
	s.Start()
	return s
}

// WithNodeURLResolver wires a node-name → public-URL resolver. When
// present, multi-node deploys prefer peer sync over parallel registry
// pulls: the first node that already has the model becomes the source
// and /sync/deploy dispatches to the remaining targets. Safe to skip
// for single-node callers and in tests.
func (s *DeploymentsService) WithNodeURLResolver(fn func(node string) string) *DeploymentsService {
	s.resolveNodeURL = fn
	return s
}

// isCloudRegistry returns true if the given repo corresponds to a cloud provider.
func (s *DeploymentsService) isCloudRegistry(repoName string) bool {
	cfg := s.appsConfig()
	if cfg == nil || repoName == "" {
		return false
	}
	appCfg, exists := cfg.LookupApp(repoName)
	return exists && appCfg.IsCloudProvider()
}

// GetTracker returns the underlying DeploymentTracker for callers that need it
// directly (e.g., sync callbacks updating per-node byte progress).
func (s *DeploymentsService) GetTracker() *DeploymentTracker {
	return s.tracker
}

// DeployRequest is the public request shape — a single endpoint handles zero,
// one, or many target nodes.
type DeployRequest struct {
	DiscoveryRevision string    `json:"discovery_revision,omitempty"`
	Provider          string    `json:"provider,omitempty"`
	Features          *[]string `json:"features,omitempty"`
	Restart           string    `json:"restart,omitempty"`
	defaultFeatures   bool
	Model             string   `json:"model" binding:"required"`
	Nodes             []string `json:"nodes,omitempty"`
	Registry          string   `json:"registry,omitempty"`
	File              string   `json:"file,omitempty"`
	Format            string   `json:"format,omitempty"`
	Force             bool     `json:"force,omitempty"`
	Manual            bool     `json:"manual,omitempty"`
}

// Validate checks the request and normalizes a direct Hub link to its repository
// and file. Resolution of Nodes happens in Deploy.
func (req *DeployRequest) Validate() error {
	model, file := req.Model, req.File
	if req.Manual {
		modelID, linkedFile, err := metadata.ParseHuggingFaceReference(model)
		if err != nil {
			return err
		}
		model = modelID
		if linkedFile != "" {
			if file != "" && file != linkedFile {
				return fmt.Errorf("file must match the GGUF entrypoint in the supplied link")
			}
			file = linkedFile
		}
		if file != "" && (req.Format != metadata.FormatGGUF || !metadata.ValidHuggingFaceGGUFPath(file)) {
			return fmt.Errorf("select an exact GGUF file or omit file for a whole checkpoint")
		}
		if req.DiscoveryRevision == "" {
			return fmt.Errorf("manual import requires the discovery_revision from the repository preview")
		}
		if len(req.Nodes) == 0 || slices.ContainsFunc(req.Nodes, func(node string) bool { return strings.TrimSpace(node) == "" }) {
			return fmt.Errorf("manual import requires explicit target nodes")
		}
	}
	if req.DiscoveryRevision != "" && (req.Registry != constants.RepoHuggingFace || !metadata.ValidHuggingFaceID(model) ||
		req.Provider == "" || req.Format == "" || !search.ValidDiscoveryRevision(req.DiscoveryRevision)) {
		return fmt.Errorf("discovery_revision requires a full commit SHA, huggingface registry, org/repo model, inference provider and format")
	}
	if model == "" {
		return fmt.Errorf("model is required")
	}
	if req.Restart != "" && req.Restart != restartAffected {
		return fmt.Errorf("restart must be %q", restartAffected)
	}
	req.Model, req.File = model, file
	return nil
}

// internalDeploymentResult matches the wire shape returned by the internal
// /zzrouter/v1/internal/deployments endpoint (see deployments_executor.go).
type internalDeploymentResult struct {
	Target   metadata.DownloadTarget `json:"target,omitzero"`
	Key      string                  `json:"key"`
	Model    string                  `json:"model"`
	Registry string                  `json:"registry"`
	Node     string                  `json:"node"`
	Status   string                  `json:"status"`
	Message  string                  `json:"message"`
	// JobID, when non-empty, is the pkg/jobs handle tracking this
	// download. Clients hit /zzrouter/v1/jobs/:id/stream to watch
	// progress. Empty when jobs integration was skipped (e.g. a
	// cached-dedupe early return that doesn't spawn a new producer).
	JobID string `json:"job_id,omitempty"`
}

// internalDownloadRequest is the existing worker download primitive's wire shape.
type internalDownloadRequest struct {
	Provider string                    `json:"provider,omitempty"`
	Features []string                  `json:"features,omitempty"`
	Download *metadata.DownloadRequest `json:"download"`
	Model    string                    `json:"model" binding:"required"`
	Node     string                    `json:"node,omitempty"`
	Registry string                    `json:"registry,omitempty"`
	File     string                    `json:"file,omitempty"`
	Force    bool                      `json:"force,omitempty"`
}

func (req internalDownloadRequest) validateTarget() error {
	if req.Download == nil {
		return nil
	}
	return req.Download.ValidateTarget()
}

func downloadRegistry(registry, parsed, model string) string {
	if registry != "" {
		return constants.NormalizeRegistry(registry)
	}
	if parsed != "" {
		return parsed
	}
	if strings.Contains(model, "/") {
		return constants.RepoHuggingFace
	}
	return constants.RepoOllama
}

// parseDownloadIdentifier binds the explicit selection before planning or admission.
func parseDownloadIdentifier(model, registry, file, provider string, cfg *pkgConfig.AppsConfig) (*modelregistry.Identifier, error) {
	if cfg != nil && registry != "" && registry == provider {
		if svc, ok := cfg.LookupApp(provider); ok && svc.IsCloudProvider() {
			// A provider-selected cloud model ID can itself start with the provider name.
			return &modelregistry.Identifier{Repository: registry, ProviderKey: provider, ModelName: strings.TrimSpace(model), Raw: model}, nil
		}
	}
	id, err := modelregistry.Parse(model, modelregistry.ParseOpts{Config: cfg, Registry: registry})
	if err != nil {
		return nil, err
	}
	id.Repository = downloadRegistry(registry, id.Repository, id.GetFullModelName())
	if id.Repository == constants.RepoHuggingFace && registry != "" && metadata.ValidHuggingFaceID(model) {
		// "huggingface" and "hf" can be the publisher of a canonical Hub repository.
		id.ModelName = model
	}
	if file != "" {
		id.File = file
	}
	if id.Repository == constants.RepoOllama && id.File != "" {
		id.Tag = id.File
	}
	return id, nil
}

func dispatchDownload(ctx context.Context, router routing.Router, node string, req internalDownloadRequest) (*internalDeploymentResult, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	return routeAndParse[internalDeploymentResult](ctx, router, "POST", "/zzrouter/v1/internal/deployments", node, body)
}

// Deploy fans the request out to the resolved set of target nodes, creating a
// tracked Deployment and synthesizing per-node internal calls.
func (s *DeploymentsService) Deploy(ctx context.Context, req *DeployRequest) (*Deployment, error) {
	if err := req.Validate(); err != nil {
		return nil, newProblemError(http.StatusBadRequest, "Bad Request", err.Error())
	}

	ctx, cancel := ensureTimeout(ctx, constants.ClusterDefaultTimeout)
	defer cancel()

	id, err := parseDownloadIdentifier(req.Model, req.Registry, req.File, req.Provider, s.appsConfig())
	if err != nil {
		return nil, newProblemError(http.StatusBadRequest, "Bad Request", fmt.Sprintf("invalid model identifier: %v", err))
	}
	req.Model, req.Registry, req.File = id.GetFullModelName(), id.Repository, id.File
	if len(req.Nodes) == 0 && id.Node != "" {
		req.Nodes = []string{id.Node}
	}

	nodes, err := s.resolveNodes(req)
	if err != nil {
		return nil, err
	}
	plans, err := s.planDeploy(ctx, req, nodes)
	if err != nil {
		return nil, planError(err)
	}
	if req.Restart != "" && (s.refresher == nil || s.refresher.jobs == nil) {
		return nil, newProblemError(http.StatusServiceUnavailable, "Service Unavailable", "deployment restarts are unavailable")
	}

	d := s.tracker.CreateDeployment(req.Model, req.Format, req.Registry, req.File, nodes)

	// Partition targets by whether they already have the model. A node
	// that has it becomes the sync source for ones that don't, so the
	// cluster transfers 1× from the registry + N× peer sync instead of
	// N× registry pulls. When no node has it (or lookup is wired off),
	// the partition collapses to all-needs and we fall through to the
	// historical parallel registry-pull fan-out.
	var haves, needs []string
	if plans == nil && !req.Force {
		haves, needs = s.partitionByModelPresence(ctx, nodes, req.Model, req.Format, nil)
	} else {
		needs = nodes
	}

	source := ""
	if len(haves) > 0 && s.resolveNodeURL != nil {
		source = haves[0]
	}

	// haves are no-ops for the deployment proper — mark them completed
	// so the tracker reflects reality and the Active Deploys view
	// doesn't show pointless rows for already-synced nodes.
	for _, node := range haves {
		_ = s.tracker.UpdateNode(d.ID, node, "", func(n *DeploymentNode) { n.Status = constants.StatusCompleted })
	}

	for _, node := range needs {
		if err := s.dispatchDeployTarget(ctx, d.ID, node, source, req, plans[node], nodes); err != nil {
			return nil, err
		}
	}

	if req.Restart == restartAffected {
		//nolint:contextcheck // the chain outlives this request and runs on its job context
		jobID, err := s.restartAfterDeploy(s.tracker.GetDeployment(d.ID), plans)
		if err != nil {
			return nil, err
		}
		_ = s.tracker.SetRestartJobID(d.ID, jobID)
	}

	// Return the up-to-date deployment snapshot (includes per-node download IDs).
	return s.tracker.GetDeployment(d.ID), nil
}

func (s *DeploymentsService) dispatchDeployTarget(ctx context.Context, deploymentID, node, source string, req *DeployRequest, plan deployPlan, nodes []string) error {
	model, force := req.Model, req.Force
	if plan.Download != nil {
		model, force = plan.Download.Repo, plan.Download.Force
	}
	nodeSource := source
	if plan.Download != nil && !force && s.resolveNodeURL != nil && canReusePeerFiles(plan.Download) {
		candidates, _ := s.partitionByModelPresence(ctx, nodes, model, req.Format, plan.Download)
		for _, candidate := range candidates {
			if candidate == node {
				nodeSource = ""
				break
			}
			if nodeSource == "" {
				nodeSource = candidate
			}
		}
	}
	// Peer sync path: source has the model and we can derive its
	// public URL — dispatch /sync/deploy so the worker pulls from
	// within the cluster. Falls back to the registry-pull path if
	// either condition is missing.
	if nodeSource != "" && node != nodeSource && !force {
		if ok := s.dispatchSyncDeploy(ctx, deploymentID, node, nodeSource, req, plan); ok {
			return nil
		}
	}

	if req.DiscoveryRevision != "" {
		if publisher, _, _ := strings.Cut(model, "/"); constants.NormalizeRegistry(publisher) == constants.RepoHuggingFace {
			// All worker versions strip an optional leading registry qualifier.
			// Double it on this wire hop when the publisher has the registry's name.
			model = constants.RepoHuggingFace + "/" + model
		}
	}
	result, err := dispatchDownload(ctx, s.router, node, internalDownloadRequest{
		Model: model, Node: node, Registry: req.Registry, File: req.File,
		Force: force, Provider: plan.Provider, Features: plan.Features, Download: plan.Download,
	})
	if err != nil {
		slog.Error("[DeploymentsService] Failed to start deployment", "node", node, "error", err)
		return s.tracker.UpdateNode(deploymentID, node, "", func(n *DeploymentNode) { n.Status, n.Error = constants.StatusFailed, err.Error() })
	}

	status := constants.Status(result.Status)
	n := DeploymentNode{Node: node, Source: "internet", DownloadID: result.Key, JobID: result.JobID, Status: status}
	if result.Key == "" || (result.Node != "" && result.Node != node && (s.jobs == nil || !s.jobs.ownsNode(node, result.Node))) ||
		(status != constants.StatusCompleted && status != constants.StatusSkipped && status != constants.StatusFailed && status != constants.StatusDownloading && status != constants.StatusPending) {
		n.Status, n.Error = constants.StatusFailed, "worker acceptance invalid; outcome unconfirmed and may still be running"
	} else if status == constants.StatusFailed {
		n.Error = result.Message
	}
	s.acceptNode(ctx, deploymentID, n)
	return nil
}

// resolveNodes applies cloud collapsing rules and dedups the requested
// node list. Returns a 400 problem when no target can be inferred.
func (s *DeploymentsService) resolveNodes(req *DeployRequest) ([]string, error) {
	// Cloud providers and Ollama cloud variants always route to the coordinator.
	if s.nodeInfo != nil && (s.isCloudRegistry(req.Registry) || req.Registry == constants.RepoOllama && isOllamaCloudVariant(req.Model, req.File)) {
		return []string{s.nodeInfo.GetNodename()}, nil
	}

	if len(req.Nodes) == 0 {
		return nil, newProblemError(http.StatusBadRequest, "Bad Request",
			"nodes is required: client must select compatible node(s) before downloading")
	}

	seen := make(map[string]bool, len(req.Nodes))
	deduped := make([]string, 0, len(req.Nodes))
	for _, n := range req.Nodes {
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		deduped = append(deduped, n)
	}

	if len(deduped) == 0 {
		return nil, newProblemError(http.StatusBadRequest, "Bad Request",
			"nodes is required: client must select compatible node(s) before downloading")
	}

	return deduped, nil
}

// StopDownloadRequest represents a request to stop a single per-node download.
type StopDownloadRequest struct {
	DownloadID string
	Node       string
}

// StopDownloadResponse represents the response from stopping a download.
type StopDownloadResponse struct {
	Key     string `json:"key"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// StopDownload stops a single per-node download by ID. Used internally by the
// cancel flow; remote *RoutedError values are forwarded verbatim so status
// codes survive, and transport failures fall back to a local attempt.
func (s *DeploymentsService) StopDownload(ctx context.Context, req *StopDownloadRequest) (*StopDownloadResponse, error) {
	node := req.Node
	if node == "" {
		if parts := strings.SplitN(req.DownloadID, "/", 2); len(parts) >= 2 {
			node = parts[0]
		}
	}

	slog.Info("[DeploymentsService] StopDownload", "id", req.DownloadID, "node", node)

	ctx, cancel := ensureTimeout(ctx, constants.ClusterActionTimeout)
	defer cancel()

	stopPath := "/zzrouter/v1/internal/deployments/stop?key=" + url.QueryEscape(req.DownloadID)

	stopResp, err := routeAndParse[StopDownloadResponse](ctx, s.router, "DELETE", stopPath, node, nil)
	if err == nil {
		slog.Info("Download stopped successfully", "download_id", req.DownloadID)
		return stopResp, nil
	}

	// Remote returned a well-formed Problem Details — surface directly.
	var remoteRouted *RoutedError
	if errors.As(err, &remoteRouted) && remoteRouted.ProblemDetails != nil {
		return nil, err
	}

	slog.Warn("[DeploymentsService] Remote stop failed, trying local",
		"id", req.DownloadID, "node", node, "error", err)

	localResp, localErr := routeAndParse[StopDownloadResponse](ctx, s.router, "DELETE", stopPath, "", nil)
	if localErr == nil {
		return localResp, nil
	}

	return nil, errors.Join(err, localErr)
}

// StopAllDownloadsResponse is the response from stopping all downloads on a node.
type StopAllDownloadsResponse struct {
	Stopped int      `json:"stopped"`
	Message string   `json:"message"`
	Errors  []string `json:"errors,omitempty"`
}

// GetDeployment and ListDeployments read retained canonical snapshots.
func (s *DeploymentsService) GetDeployment(_ context.Context, id string) *Deployment {
	return s.tracker.GetDeployment(id)
}

// ListDeployments reads retained snapshots with canonical active filtering.
func (s *DeploymentsService) ListDeployments(_ context.Context, activeOnly bool) []*Deployment {
	return s.tracker.ListDeployments(activeOnly)
}

// CancelDeployment cancels a tracked deployment and stops every still-running
// per-node download associated with it. Per-node stop failures are logged but
// do not block the cancel — a missing deployment returns an error so the
// controller can 404.
func (s *DeploymentsService) CancelDeployment(ctx context.Context, id string) error {
	if err := s.tracker.CancelDeployment(id); err != nil {
		return err
	}
	d := s.tracker.GetDeployment(id)
	if d == nil {
		return nil
	}
	if d.RestartJobID != "" && s.refresher != nil && s.refresher.jobs != nil {
		_ = s.refresher.jobs.Cancel(d.RestartJobID)
	}

	for _, n := range d.Nodes {
		s.cancelJob(ctx, n)
	}
	return nil
}

// CancelDeploymentNode cancels a single node within a deployment. Returns a
// problem error the controller can forward with the correct status when the
// deployment or node is missing, or when the node is already terminal.
func (s *DeploymentsService) CancelDeploymentNode(ctx context.Context, id, node string) error {
	d := s.tracker.GetDeployment(id)
	if d == nil {
		return newProblemError(http.StatusNotFound, "Not Found",
			fmt.Sprintf("deployment not found: %s", id))
	}

	var target *DeploymentNode
	for i := range d.Nodes {
		if d.Nodes[i].Node == node {
			target = &d.Nodes[i]
			break
		}
	}
	if target == nil {
		return newProblemError(http.StatusNotFound, "Not Found",
			fmt.Sprintf("node not found in deployment: %s", node))
	}

	switch target.Status {
	case constants.StatusCompleted, constants.StatusFailed, constants.StatusSkipped, constants.StatusCancelled:
		return newProblemError(http.StatusBadRequest, "Bad Request",
			fmt.Sprintf("node %s is already in terminal state %q", node, target.Status))
	}

	if err := s.tracker.UpdateNode(id, node, "", func(n *DeploymentNode) { n.Status, n.Error = constants.StatusCancelled, "cancelled by user" }); err != nil {
		return err
	}
	for _, accepted := range s.tracker.GetDeployment(id).Nodes {
		if accepted.Node == node {
			s.cancelJob(ctx, accepted)
			break
		}
	}
	return nil
}

// CancelNodeAcrossDeployments cancels every non-terminal slice that targets
// `node` across all active deployments. Returns the count cancelled.
func (s *DeploymentsService) CancelNodeAcrossDeployments(ctx context.Context, node string) int {
	if node == "" {
		return 0
	}
	cancelled := 0
	for _, d := range s.tracker.ListDeployments(true) {
		for _, n := range d.Nodes {
			if n.Node != node {
				continue
			}
			switch n.Status {
			case constants.StatusCompleted, constants.StatusFailed, constants.StatusSkipped, constants.StatusCancelled:
				continue
			}
			if err := s.CancelDeploymentNode(ctx, d.ID, node); err != nil {
				slog.Warn("[DeploymentsService] host-scoped cancel: node cancel failed",
					"deployment_id", d.ID, "node", node, "error", err)
				continue
			}
			cancelled++
		}
	}
	return cancelled
}

// CancelAllDeployments cancels every active deployment. Returns the count.
func (s *DeploymentsService) CancelAllDeployments(ctx context.Context) int {
	active := s.tracker.ListDeployments(true)
	for _, d := range active {
		if err := s.CancelDeployment(ctx, d.ID); err != nil {
			slog.Warn("[DeploymentsService] Failed to cancel deployment", "deployment_id", d.ID, "error", err)
		}
	}
	return len(active)
}

// planError answers a planning failure by whose it is: the caller's
// request (400), a server-side failure here or on a node (its own 5xx), or a
// node or registry that did not answer usefully (502). A node's 4xx to an
// internal call is a fault between nodes, never the caller's, so it is a
// 502 too.
func planError(err error) error {
	if problem := hubDiscoveryProblem(err); problem != nil {
		return problem
	}
	var routed *RoutedError
	switch {
	case isInvalidInput(err) && errors.As(err, &routed):
		return routed // a refusal that already carries its problem keeps it
	case isInvalidInput(err):
		return newProblemError(http.StatusBadRequest, "Bad Request", err.Error())
	case errors.As(err, &routed) && routed.StatusCode >= http.StatusInternalServerError:
		return err
	default:
		return newProblemError(http.StatusBadGateway, "Bad Gateway", err.Error())
	}
}
