// package server provides HTTP handlers for the zzrouter host server.
// Public Routes - Client-facing API endpoints

package server

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/stperic/zzrouter/pkg/model/resolver"
	"github.com/stperic/zzrouter/pkg/modelregistry"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/prov_apps/logging"
	"github.com/stperic/zzrouter/pkg/prov_apps/upstream"
	"github.com/stperic/zzrouter/pkg/routing"
	"github.com/stperic/zzrouter/pkg/update"
	"github.com/stperic/zzrouter/pkg/utils"
)

// RegisterPublicAPIRoutes registers all public API endpoints
// These endpoints handle orchestration and routing
func RegisterPublicAPIRoutes(router *gin.RouterGroup, s *Server, routingRouter routing.Router) {
	utils.LogDebugf("[PublicAPI] Registering /zzrouter/* routes")

	// API discovery: GET /zzrouter/v1 — returns endpoint groups and
	// enabled features so AI agents can bootstrap without guessing paths.
	registerAPIDiscoveryRoute(router, s)
	s.registerOperationRoutes(router)
	router.GET("/access/audit", s.browserCoordinatorOnly, browserResponseHeaders, s.handleAccessAudit)
	router.GET("/system/recovery", browserResponseHeaders, s.handleRecoveryInventory)
	router.GET("/system/state", s.browserCoordinatorOnly, browserResponseHeaders, s.handleStoreState)
	s.registerStateBackups(router)
	s.localRoute(http.MethodPost, "/system/state/reset/preview", false, false, s.handleResetPreview)
	s.localRoute(http.MethodPost, "/system/state/reset", true, false, s.handleReset)

	// Initialize services (inject routing layer). The compat surfaces need
	// a subset of these and are registered on their own engine on a worker,
	// so that subset is built by a function both roles call.
	s.bindCompatServices(routingRouter)
	s.services.Search = NewModelSearchService(s.appsConfig, s.model.Pricing, s.backend)
	s.services.Runs = NewRunsService(routingRouter).WithModelRouter(s, s.appsConfig).WithModelValidator(s.validateModel)
	if s.jobsProxy == nil && s.cluster.listener != nil && s.cluster.coordinator != nil {
		s.jobsProxy = &JobsProxy{StreamClient: s.cachedJobsStreamClient(), ResolveEndpoint: s.resolveJobsEndpoint, ListPeers: s.listJobsPeers, ClusterPort: s.config.Cluster.BindPort}
	}
	if s.services.Deployments != nil {
		s.services.Deployments.Stop(context.Background())
	}
	s.services.Deployments = NewDeploymentsService(routingRouter, s.node, s.appsConfig).
		WithNodeURLResolver(s.resolveNodePublicURL)
	s.services.Deployments.peerClient = s.coordWorkerMTLSClient
	s.services.Deployments.peerURL = s.resolveNodeToClusterURL
	s.services.Deployments.jobs = s.jobAccess()
	s.services.Deployments.shutdown = func() context.Context { return s.shutdownCtx }
	connector, discovery := s.model.Registry.GetHuggingFaceConnector(), s.services.Search.hubDiscovery
	listFiles := func(ctx context.Context, repo, revision string) (metadata.RepoFiles, error) {
		return connector.ReadDiscoveryRepoFiles(ctx, repo, revision, discovery)
	}
	s.services.Deployments.repoFiles = func(ctx context.Context, repo string) (metadata.RepoFiles, error) {
		return listFiles(ctx, repo, "main")
	}
	s.services.Deployments.revisionFiles = listFiles
	s.services.Deployments.checkDiscovery = s.services.Search.checkEngineModel
	s.services.Deployments.refresher = s.runsRefresher()
	// Wire public-side auto_deploy on /zzrouter/v1/runs so non-coord
	// targets get the deploy step. Workers route here first; the chain
	// runs at coord and forwards the launch back to the target.
	if s.jobs != nil {
		s.services.Runs.WithAutoDeploy(
			s.services.Deployments,
			func(name string) bool {
				return s.model.Cache.HasModelExact(context.Background(), name)
			},
			s.appsConfig,
			s.jobs,
		)
	}
	s.services.Runs.WithModelResolver(func(ctx context.Context, name string) (*resolver.Resolved, error) {
		return s.ResolveModel(ctx, resolver.Reference{Model: name})
	})
	s.services.Apps = NewAppsService(s, routingRouter, s.appsConfig)
	s.services.Nodes = NewNodesService(s, routingRouter, func(address string) string {
		return s.config.Cluster.Endpoints.NameFor(address)
	})
	s.services.System = NewSystemService(routingRouter)
	// Initialize controllers
	nodeValidator := &MeshAwareNodeValidator{NodeIdentity: s.node, EndpointsFn: s.GetClusterEndpoints}
	s.controllers.Models = NewModelsController(s.services.Model, s.services.Search, nodeValidator)
	appsConfigFn := s.appsConfig
	s.services.RunsUtility = NewRunsUtilityService(s.providers.appMgr, appsConfigFn)
	s.controllers.Runs = NewRunsController(
		s.services.Runs, s.services.RunsUtility,
		nodeValidator,  // NodeValidator
		s.logsHandlers, // RunLogHandler
		s.providerBrowserURL,
	)
	s.ensureDiscoveryController()
	s.controllers.Deployments = NewDeploymentsController(s.services.Deployments)
	s.controllers.Nodes = NewNodesController(s.services.Nodes)
	var logMgr *logging.Manager
	if s.providers.appMgr != nil {
		logMgr = s.providers.appMgr.LogManager()
	}
	s.controllers.System = NewSystemController(s.services.System, s.config, logMgr)
	s.controllers.Params = NewParamsController(s.newParamsExecutor().WithRunsRefresher(s.runsRefresher()))
	s.controllers.Assets = NewProviderAssetsController(s.configStore).
		WithSyncWait(s.awaitProviderSync).
		WithRunsRefresher(s.runsRefresher())

	// ========================================================================
	// BROADCAST & ACTION ROUTES (Delegated to Controllers)
	// ========================================================================

	// Models: List, show, delete, stats, rescans, card, defaults
	s.controllers.Models.RegisterPublicRoutes(router, s.idempotent)

	// Runs: List, launch, stop, load, preview, restart, metrics, config, ports, batch
	s.controllers.Runs.RegisterPublicRoutes(router, s.idempotent)
	s.idempotent(router, http.MethodPost, "/calibrations", nil, s.createCalibration)

	// Params: Schema, get/set/delete parameters, ignore
	s.controllers.Params.RegisterPublicRoutes(router)

	// Provider assets: files asset-typed parameters name.
	s.controllers.Assets.RegisterPublicRoutes(router)

	// Nodes: List, list compatible
	s.controllers.Nodes.RegisterPublicRoutes(router)

	// System: Cluster-wide and local system info, show, logs
	s.controllers.System.RegisterPublicRoutes(router)

	// Deployments: List, deploy, stop
	s.controllers.Deployments.RegisterPublicRoutes(router, s.idempotent)

	// Registries: agent-friendly pre-pull discovery (e.g., GGUF variants in a HF repo).
	registries := NewRegistriesController(func() *modelregistry.Registry { return s.model.Registry }, s.appsConfig)
	registries.checkDiscovery = s.services.Search.checkEngineModel
	registries.hubDiscovery = s.services.Search.hubDiscovery
	registries.RegisterPublicRoutes(router)

	// Discovery: Discover resources across cluster
	s.controllers.Discovery.RegisterPublicRoutes(router)
	// Cluster-aggregated GPU view; reaches peers via cluster mTLS
	// (s.cluster.router), not the worker admin port.
	router.GET("/cluster/hardware/gpus", s.handleClusterHardwareGPUs)

	// Model Groups: List and get model groups (with cooldown status)
	if s.model.Groups != nil {
		s.controllers.ModelGroups = NewModelGroupsController(ModelGroupsDependencies{Groups: s.model.Groups, Cooldowns: s.providers.cooldowns.Deployments(), LoadTracker: s.providers.loadTracker, LatencyTracker: s.providers.latencyTracker, HealthChecker: s.providers.healthChecker, LogStore: s.inference.logStore, RouteEvents: s.providers.routeEvents, Pricing: s.model.Pricing, RoutePrefix: s.config.Coordinator.Routing.GetRoutePrefix(), Access: s.access, ProviderCooldowns: s.providers.cooldowns.Providers(), Quote: s.targetQuote})
		s.controllers.ModelGroups.RegisterPublicRoutes(router, s.idempotent)
	}

	// Provider Status: Provider-level health/cooldown and rate limit status
	s.controllers.ProviderStatus = NewProviderStatusController(s.appsConfig, s.providers.cooldowns.Providers(), s.providers.rateTracker)
	s.controllers.ProviderStatus.RegisterPublicRoutes(router)

	// Teams and Keys controllers are constructed here (the general public
	// API depends on them being wired up for the rest of startup), but their
	// HTTP routes are registered under a separate group — see
	// RegisterAccessControlAPIRoutes below. Only a node that booted as a
	// coordinator registers these routes, and it always holds the store.
	s.services.Teams = NewTeamsService(s.accessStore, s.access)
	s.controllers.Teams = NewTeamsController(s.services.Teams)
	s.services.Keys = NewKeysService(s.accessStore, s.access)
	s.controllers.Keys = NewKeysController(s.services.Keys)

	// Config reload: POST /config/reload re-reads providers/ from disk,
	// runs every listener, returns the per-listener ReloadReport.
	// Route is registered even when s.configStore is nil so
	// disabled-feature probes get 503 rather than a silent 404.
	registerConfigReloadRoute(router, s.configStore, s.publishCatalog)

	// Update: Auto-update management
	// Lazy getter: setupRoutes runs before the scheduler is constructed
	// in server_lifecycle.Start, so capturing the pointer here would
	// always yield nil — the controller would 503 even when
	// update.enabled: true.
	updateController := NewUpdateController(func() *update.Scheduler { return s.updateScheduler })
	updateController.server = s
	updateController.RegisterRoutes(router, s.idempotent)

	// Pricing: token-cost pricing data lookup.
	// Routes are registered even when the store is nil so disabled-feature
	// probes get a 503 Problem Details instead of a silent 404.
	pricingController := NewPricingController(s.model.Pricing)
	pricingController.RegisterRoutes(router)

	// Providers: Unified runtime status + lifecycle (install, upgrade, uninstall)
	{
		var provSvc *ProvidersService
		if s.providers.appMgr != nil {
			provSvc = NewProvidersService(s.cluster.router)
		}
		appsConfigFn := s.appsConfig

		// Upstream release checks are coordinator-side: one outbound call per
		// provider for the whole cluster rather than one per worker. Gate on
		// the node's role rather than on configStore, which is also nil in
		// harnesses that are nonetheless coordinators.
		var versionsSvc *ProviderVersionsService
		if s.IsCoordinator() {
			ttl := upstreamCheckInterval(s.appsConfig())
			versionsSvc = NewProviderVersionsService(appsConfigFn, upstream.NewCache(ttl, 0))
		}

		providersController := NewProvidersController(s.services.Apps, provSvc, appsConfigFn, s.configStore, s, s.providers.appMgr, versionsSvc, &http.Client{})
		providersController.publishCatalog = s.publishCatalog
		providersController.backend = s.backend
		providersController.RegisterPublicRoutes(router, s.idempotent)
		(&ProviderConnectionController{service: s.providers.connections}).RegisterPublicRoutes(router)
		models := &ProviderModelsController{service: NewProvidersService(s.cluster.router), nodes: nodeValidator}
		models.RegisterPublicRoutes(router, s.idempotent)
	}

	// Inference Logs: Query and stream inference request logs
	if s.inference.logStore != nil {
		s.services.InferenceLog = NewInferenceLogService(s.inference.logStore)
		s.controllers.InferenceLog = NewInferenceLogController(
			s.services.InferenceLog,
			func() string { return s.jobs.HandOut(s.inference.logJobID) },
		)
		s.controllers.InferenceLog.RegisterPublicRoutes(router)
	}

	// Jobs: unified progress + streaming for downloads, installs,
	// updates, sync, inference-log. Public routes (coord-only; this
	// group is coord-gated at mount time in routes.go). Cross-node
	// ?node=<remote> queries proxy onto the owning worker's internal
	// endpoint over mTLS; the proxy is wired only when cluster deps
	// (listener + coordinator) are live.
	if s.jobs != nil {

		jobsController := NewJobsControllerWithProxy(s.jobs, s.node.Name(), s.node.IsLocalNode, s.jobsProxy)
		jobsController.cancelOwner = s.cancelUpdateRollout
		jobsController.RegisterPublicRoutes(router)
	}

	// ========================================================================
	// MISC ROUTES (Pending further decomposition)
	// ========================================================================

	// ========================================================================
	// CLUSTER ROUTES - Cluster topology management
	// ========================================================================
	// These routes manage the cluster itself (adding/removing nodes).
	// They use direct cluster client calls, not the routing layer.

	// Cluster membership is driven by the pairing flow (worker pair →
	// coord accept). The old admin-POST add path was
	// retired — mesh admission now happens inside the pair-accept
	// handler via admitClusterMember, which is the one writer. List
	// lives on /zzrouter/v1/nodes (NodesService) with richer probe
	// data. DELETE is kept for removing stale/retired peers.
	ch := s.clusterHandlers
	router.DELETE("/cluster/endpoints/:address", ch.handleRemoveClusterEndpoint) // CLUSTER: remove endpoint row
	router.POST("/cluster/connect", ch.handleConnectToClusterNode)               // CLUSTER: test connection
	router.POST("/cluster/validate", ch.handleValidateClusterConnections)        // CLUSTER: validate all
	// NOTE: /cluster/leave is served by the worker-side mTLS cluster
	// listener in pkg/cluster/node (registerWorkerRoutes), not here —
	// it is only reachable from a coordinator client cert.

	// Route catalog for tooling. Public-admin surface (the internal-API
	// mount on the public engine is gated by internalRequestOnlyMiddleware
	// and reserved for in-process dispatch). Coordinator-only — workers
	// have no keys/teams/groups state, and the route catalog on a worker
	// would misrepresent compat-gate auth tags.
	if !s.node.IsWorker() {
		router.GET("/server/routes", s.handleListRoutes)
	}
}

// RegisterAccessControlAPIRoutes mounts the teams + keys + spend surface on
// a caller-supplied router group. The group is expected to sit under
// accessControlAuthMiddleware; this function does not apply any auth of its
// own.
//
// Ordering contract: RegisterPublicAPIRoutes MUST run first so services.Teams
// and services.Keys are wired before this function tries to register their
// routes. If that ordering is violated, nil controllers here mean the routes
// silently disappear from the API surface — instead of failing quietly we
// panic so the mistake surfaces at startup rather than as mysterious 404s
// much later.
func RegisterAccessControlAPIRoutes(router *gin.RouterGroup, s *Server) {
	if s.controllers.Teams == nil {
		panic("RegisterAccessControlAPIRoutes: TeamsController not constructed: " +
			"RegisterPublicAPIRoutes must run before this function")
	}
	if s.controllers.Keys == nil {
		panic("RegisterAccessControlAPIRoutes: KeysController not constructed: " +
			"RegisterPublicAPIRoutes must run before this function")
	}
	s.controllers.Teams.RegisterPublicRoutes(router)
	s.controllers.Keys.RegisterPublicRoutes(router)
	router.GET("/spend/events", s.handleSpendEventsStream)
}
