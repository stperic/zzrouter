// Server wiring — executor and service constructors that bridge Server fields
// into narrow-dependency constructors.  Also contains fallback health-target
// resolution which wires multiple Server subsystems together.

package server

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/stperic/zzrouter/pkg/fallback"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/modelregistry/source/huggingface"
	"github.com/stperic/zzrouter/pkg/observability/llm"
	"github.com/stperic/zzrouter/pkg/prov_apps"
	"github.com/stperic/zzrouter/pkg/utils"
)

// newParamsExecutor wires a ParamsExecutor with narrow deps from Server.
func (s *Server) newParamsExecutor() *ParamsExecutor {
	var services providerServices
	if s.providers.appMgr != nil {
		services = s.providers.appMgr
	}
	executor := NewParamsExecutor(
		s.appsConfig,
		s.configStore,
		s.node.Nodename,
		s.knownClusterNodes,
		s.cluster.router,
		services,
		s.node.IsWorker,
		func() string {
			if s.cluster.listener == nil {
				return ""
			}
			return s.cluster.listener.CoordinatorURL()
		},
	).WithSyncWait(s.awaitProviderSync).WithCatalog(s.catalogWeights)
	executor.fileAlias = s.modelFileAlias
	executor.publishCatalog = s.publishCatalog
	executor.installAuthority = s.checkNodeInstallAuthority
	executor.nodeOS = func(node string) string {
		if node == "" || node == s.node.Nodename() {
			return runtime.GOOS
		}
		for _, endpoint := range s.GetClusterEndpoints() {
			if endpoint != nil && endpoint.NodeName == node {
				return goosFromNodeOS(endpoint.Snapshot.OS)
			}
		}
		return ""
	}
	return executor
}

// modelFileAlias reads the selected node's catalog so parameter inspection uses
// the same legacy settings as a launch on that node.
func (s *Server) modelFileAlias(node, model string) string {
	if s.model == nil {
		return ""
	}
	if node == "" || node == s.node.Nodename() {
		if s.model.Registry != nil {
			return s.model.Registry.FileAlias(model)
		}
		return ""
	}
	if _, _, ok := metadata.ParseGGUFFileReference(model); ok && s.model.Cache != nil {
		for _, entry := range s.model.Cache.GetAllModels() {
			if entry.Node == node && entry.Name == model {
				return entry.FileAlias
			}
		}
	}
	return ""
}

// catalogWeights reports the node holding real weights (not a variant) a
// model name, or an alias of it, names.
func (s *Server) catalogWeights(ctx context.Context, name string) (string, bool, error) {
	if s.model == nil || s.model.Cache == nil {
		return "", false, fmt.Errorf("model catalog unavailable")
	}
	return s.model.Cache.WeightsNamed(ctx, name)
}

// runsRefresher reports and restarts the runs a provider write affects,
// across the cluster.
func (s *Server) runsRefresher() *runsRefresher {
	return &runsRefresher{runs: s.services.Runs, jobs: s.jobs, local: s.node.Nodename,
		waitJob: func(ctx context.Context, id, node string) error {
			return s.jobAccess().Wait(ctx, id, node)
		},
	}
}

// knownClusterNodes returns the set of currently-known cluster node names
// for unknown_node validation on PATCH /providers/:n/parameters. The local
// node is always included; workers known via the EndpointRegistry are
// added on coordinators.
func (s *Server) knownClusterNodes() map[string]bool {
	out := map[string]bool{}
	if local := s.node.Nodename(); local != "" {
		out[local] = true
	}
	for _, ep := range s.GetClusterEndpoints() {
		if ep == nil {
			continue
		}
		// Canonical NodeName only — aliases are not persisted to the
		// provider tree, so accepting them here would let PATCH write
		// non-canonical keys that Resolve() never matches at launch.
		if ep.NodeName != "" {
			out[ep.NodeName] = true
		}
	}
	return out
}

// refreshResourceMetrics requests a coalesced resource re-probe.
func (s *Server) refreshResourceMetrics() func() {
	if s.cluster.resources == nil {
		return nil
	}
	return s.cluster.resources.RequestRefresh
}

// newRunsExecutor wires a RunsExecutor with narrow deps from Server.
func (s *Server) newRunsExecutor() *RunsExecutor {
	e := NewRunsExecutor(
		s.providers.appMgr,
		s.node.Nodename,
		s.appsConfig,
		s.logsHandlers.streamInstanceLogs,
		s.logsHandlers.getInstanceLogLines,
		s.refreshResourceMetrics(),
	)
	e.publishCatalog = s.publishCatalog
	return e
}

// newInternalExecutor wires an InternalExecutor with narrow deps from Server.
func (s *Server) newInternalExecutor() *InternalExecutor {
	getResourceMetrics := func() any {
		if s.cluster.resources == nil {
			return nil
		}
		return s.cluster.resources.GetMetrics()
	}
	executor := NewInternalExecutor(
		s.model.Registry,
		s.node.Nodename,
		s.appsConfig,
		s.httpClient,
		func() *huggingface.Connector {
			if s.model.Registry == nil {
				return nil
			}
			return s.model.Registry.GetHuggingFaceConnector()
		},
		func(app string) bool { return isCloudProvider(s.appsConfig(), app) },
		s.configStore,
		func(ctx context.Context) error { _, err := s.RescanLocal(ctx); return err },
		getResourceMetrics,
		s.backend,
	)
	executor.modelCache = s.model.Cache
	executor.deletionManager = s.providers.appMgr

	return executor
}

// newOllamaService wires an OllamaService with narrow deps from Server.
func (s *Server) newOllamaService() OllamaService {
	return NewOllamaService(
		s.ollamaDaemon,
		s.model.Resolver.Resolve,
		s.proxyToRemoteNode,
		s.node.IsLocalNode,
		s.httpStreamingClient,
		s.getClusterNodeMTLSURL,
		s.getMTLSClient,
		s.proxyToOllamaProvider,
		s.httpClient,
		s.cluster.router != nil,
		s.dispatchOllamaInference,
		s.publishCatalog,
	)
}

func (s *Server) publishCatalog() error {
	_, err := s.RescanLocal(context.Background())
	return err
}

func publishOr503(c *gin.Context, publish func() error) bool {
	if publish != nil {
		if err := publish(); err != nil {
			ServiceUnavailable(c, err.Error())
			return false
		}
	}
	return true
}

// newDeploymentsExecutor binds both trusted mounts to one node-owned admission index at startup.
func (s *Server) newDeploymentsExecutor() *DeploymentsExecutor {
	if s.deploymentsExecutor != nil {
		return s.deploymentsExecutor
	}
	e := NewDeploymentsExecutor(
		s.node.Nodename,
		func(app string) bool { return isCloudProvider(s.appsConfig(), app) },
		s.isLocalNodeCompatible,
		s.buildIncompatibleDeployError,
		s.model.Downloads,
		s.model.Registry,
		s.ollamaDaemon,
		s.appsConfig,
		s.configStore,
		s.publishCatalog,
		s.jobs,
		s.backend,
	)
	e.eligibleProviders = s.eligibleDeployProviders
	e.ensureFeatures = s.providers.appMgr.EnsureModelFeatures
	s.deploymentsExecutor = e
	return e
}

// buildHealthTargets creates health check targets from model group configurations.
func (s *Server) buildHealthTargets() []fallback.HealthTarget {
	var targets []fallback.HealthTarget

	for _, group := range s.model.Groups.List() {
		if group.HealthCheck == nil {
			continue
		}

		for _, rep := range group.Replicas {
			if rep.OnDemand {
				continue
			}

			baseURL, header := s.deploymentHealthTarget(rep.App, rep.Node)
			if baseURL == "" {
				continue
			}

			path := group.HealthCheck.Path
			if path == "" {
				path = "/health"
			}
			interval := group.HealthCheck.Interval.Duration
			if interval == 0 {
				interval = 30 * time.Second
			}
			timeout := group.HealthCheck.Timeout.Duration
			if timeout == 0 {
				timeout = 5 * time.Second
			}

			targets = append(targets, fallback.HealthTarget{
				DeploymentName: rep.Name,
				URL:            baseURL,
				Path:           path,
				Interval:       interval,
				Timeout:        timeout,
				Header:         header,
			})
		}
	}

	return targets
}

// deploymentHealthTarget returns where a deployment's health is probed
// and the credential the probe carries. A replica on another node is
// probed at that node's own health route, which takes none.
func (s *Server) deploymentHealthTarget(app, node string) (string, http.Header) {
	resolved, ok := s.backend.Resolve(app)
	if ok && resolved.Cloud {
		return resolved.Endpoint, resolved.Upstream.Header()
	}
	if node != "" && !s.node.IsLocalNode(node) {
		base, err := s.getClusterNodeURL(node)
		if err != nil {
			return "", nil
		}
		return base, nil
	}
	if ok {
		return resolved.Endpoint, resolved.Upstream.Header()
	}
	return "", nil
}

// notifyCoordinatorAsync tells the coordinator this worker's catalog changed
// without blocking the caller, which may hold its own locks; Stop drains it.
func (s *Server) notifyCoordinatorAsync() {
	if s.cluster.signaler == nil || s.draining.Load() {
		return
	}
	s.cluster.signaler.NotifyCacheRefreshAsync(s.shutdownCtx)
}

// observeModelStart records one attempt and refreshes resources after a cold start.
func (s *Server) observeModelStart(ctx context.Context, req prov_apps.EnsureRequest) (context.Context, func(prov_apps.EnsureResult, error)) {
	ctx, span := llm.StartModelLoadSpan(ctx, req.Model, req.Provider)
	started := utils.Now()
	return ctx, func(result prov_apps.EnsureResult, err error) {
		defer span.End()
		elapsed := time.Since(started)
		status := "success"
		if err != nil {
			status = "failed"
			llm.SetSpanError(span, err)
		} else {
			id, port := "", 0
			if result.Run != nil {
				id, port = result.Run.ID, result.Run.Port
			}
			llm.AddModelLoadResult(span, float64(elapsed.Milliseconds()), id, port)
			llm.SetSpanOK(span)
			if refresh := s.refreshResourceMetrics(); refresh != nil {
				refresh()
			}
		}
		if metrics := llm.GetMetrics(); metrics != nil {
			metrics.RecordModelLoad(ctx, req.Model, req.Provider, status, elapsed.Seconds())
			if err == nil && result.Run != nil {
				metrics.RecordInstanceStart(ctx, req.Model, req.Provider)
			}
		}
	}
}
