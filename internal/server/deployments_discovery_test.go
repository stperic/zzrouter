package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/jobs"
	"github.com/stperic/zzrouter/pkg/modelregistry"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/prov_apps"
	"github.com/stperic/zzrouter/pkg/prov_apps/install/fsroot"
	"github.com/stperic/zzrouter/pkg/routing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type discoveryDeployRouter struct {
	deploymentPlanRouter
	versions            map[string]string
	verifiesPinnedFiles map[string]bool
	notInstalled        map[string]bool
}

func (r *discoveryDeployRouter) Route(ctx context.Context, req *routing.Request) (*routing.Response, error) {
	u, _ := url.Parse(req.Path)
	var data any
	switch {
	case strings.HasSuffix(u.Path, "/nodes/compatible") && r.verifiesPinnedFiles[req.Node]:
		data = map[string]any{"data": []deployEligibility{{Providers: r.providers[req.Node], VerifiesPinnedFiles: true}}}
	case strings.HasSuffix(u.Path, "/status"):
		data = prov_apps.ProviderStatus{Installed: !r.notInstalled[req.Node], Version: r.versions[req.Node]}
	case strings.HasSuffix(u.Path, "/environment"):
		data = providerEnvironment{Contract: environmentContract, Provider: "mlx", Runtime: u.Query().Get("runtime"), Node: req.Node, Installed: !r.notInstalled[req.Node],
			InstalledManifest: &fsroot.InstallManifest{Version: r.versions[req.Node]}}
	default:
		return r.deploymentPlanRouter.Route(ctx, req)
	}
	r.calls = append(r.calls, *req)
	body, err := json.Marshal(data)
	return &routing.Response{StatusCode: http.StatusOK, Body: body}, err
}

func TestDiscoveryDeploymentBindsProviderFileAndRevisionAcrossNodes(t *testing.T) {
	cfg := featureTestConfig(t)
	router := &discoveryDeployRouter{
		deploymentPlanRouter: deploymentPlanRouter{providers: map[string][]string{"worker-a": {"llamacpp"}, "worker-b": {"llamacpp"}}},
		versions:             map[string]string{"worker-a": "b10549", "worker-b": "unknown"},
		verifiesPinnedFiles:  map[string]bool{"worker-a": true},
	}
	s := NewDeploymentsService(router, nil, func() *config.AppsConfig { return cfg })
	t.Cleanup(func() { s.Stop(context.Background()) })
	const file = "model-Q4_K_M.gguf"
	s.checkDiscovery = func(_ context.Context, provider, repo, revision string, selection weightInspection) (*metadata.DiscoveryCompatibility, error) {
		assert.False(t, selection.manual)
		assert.Equal(t, "llamacpp", provider)
		assert.Equal(t, "org/repo", repo)
		if revision != discoveryTestSHA {
			return nil, newProblemError(http.StatusConflict, "Model selection changed", "refresh the search")
		}
		return &metadata.DiscoveryCompatibility{RepositoryID: repo, Engine: provider, Runtime: provider, Version: "b10549", Format: "gguf", Revision: revision,
			Files: []string{file}, FileArchitectures: map[string]string{file: "qwen2"}}, nil
	}
	s.revisionFiles = func(_ context.Context, repo, sha string) (metadata.RepoFiles, error) {
		assert.Equal(t, "org/repo", repo)
		assert.Equal(t, discoveryTestSHA, sha)
		return metadata.RepoFiles{Architecture: "llama", Files: []metadata.TreeFileEntry{{Name: file, Size: 123}, {Name: "other-Q4_K_M.gguf", Size: 321}}}, nil
	}
	req := DeployRequest{Model: "org/repo", Registry: "huggingface", Provider: "llamacpp", Format: "gguf", File: file, DiscoveryRevision: discoveryTestSHA, Nodes: []string{"worker-a", "worker-b"}}
	for _, test := range []struct {
		name string
		edit func(*DeployRequest)
		code int
	}{
		{"older worker", func(*DeployRequest) {}, http.StatusConflict},
		{"stale selection", func(r *DeployRequest) { r.DiscoveryRevision = strings.Repeat("f", 40) }, http.StatusConflict},
		{"quantization shorthand", func(r *DeployRequest) { r.File = "Q4_K_M" }, http.StatusBadRequest},
		{"unchecked exact file", func(r *DeployRequest) { r.File, r.Force = "other-Q4_K_M.gguf", true }, http.StatusBadRequest},
		{"missing file", func(r *DeployRequest) { r.File = "" }, http.StatusBadRequest},
		{"wrong format", func(r *DeployRequest) { r.Format = "safetensors" }, http.StatusBadRequest},
		{"registry omitted", func(r *DeployRequest) { r.Registry = "" }, http.StatusBadRequest},
		{"engine omitted", func(r *DeployRequest) { r.Provider = "" }, http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := req
			test.edit(&r)
			_, err := s.Deploy(t.Context(), &r)
			var problem *RoutedError
			require.ErrorAs(t, err, &problem)
			assert.Equal(t, test.code, problem.StatusCode)
			assert.Empty(t, s.tracker.ListDeployments(false))
			for _, call := range router.calls {
				assert.NotEqual(t, "POST", call.Method)
			}
		})
	}
	router.versions["worker-b"] = "b10549"
	result, err := s.Deploy(t.Context(), &req)
	require.NoError(t, err)
	require.Len(t, result.Nodes, 2)
	var downloaded []string
	for _, call := range router.calls {
		u, err := url.Parse(call.Path)
		require.NoError(t, err)
		if strings.HasSuffix(u.Path, "/nodes/compatible") {
			assert.Equal(t, "true", u.Query().Get("pinned_files"))
			assert.Equal(t, "qwen2", u.Query().Get("architecture"), "placement uses the selected file header, even when the repository advertises llama")
			assert.Equal(t, "false", u.Query().Get("force"), "even a legacy worker enforces format and architecture before admission")
		}
		if call.Method == "POST" {
			var body internalDownloadRequest
			require.NoError(t, json.Unmarshal(call.Body, &body))
			require.NotNil(t, body.Download)
			assert.Equal(t, "llamacpp", body.Provider)
			assert.Equal(t, call.Node == "worker-b", body.Force, "only legacy workers must force-refresh unhashed files")
			assert.Equal(t, body.Force, body.Download.Force)
			assert.Equal(t, discoveryTestSHA, body.Download.EffectiveRevision())
			assert.Equal(t, "qwen2", body.Download.VerifiedArchitecture)
			assert.Equal(t, "gguf", body.Download.VerifiedFormat)
			require.Len(t, body.Download.Files, 1)
			assert.Equal(t, file, body.Download.Files[0].Name)
			downloaded = append(downloaded, call.Node)
		}
	}
	assert.ElementsMatch(t, []string{"worker-a", "worker-b"}, downloaded)
}

func TestDiscoveryDeploymentChecksMLXVisionRuntime(t *testing.T) {
	cfg := featureTestConfig(t)
	svc, ok := cfg.LookupApp("mlx")
	require.True(t, ok)
	router := &discoveryDeployRouter{versions: map[string]string{"vision-worker": "0.7.6"}}
	s := &DeploymentsService{router: router}
	proof := &metadata.DiscoveryCompatibility{Engine: "mlx", Runtime: "mlx-vlm", Version: "0.7.6", Format: "mlx"}
	require.ErrorContains(t, s.checkDiscoveryRuntime(t.Context(), proof, svc, nil, "vision-worker"), "requires mlx-vlm")
	require.Empty(t, router.calls)
	require.NoError(t, s.checkDiscoveryRuntime(t.Context(), proof, svc, []string{"vision"}, "vision-worker"))
	require.Len(t, router.calls, 1)
	assert.Contains(t, router.calls[0].Path, "runtime=mlx-vlm")
	assert.Equal(t, "vision-worker", router.calls[0].Node)
	router.versions["vision-worker"] = "0.31.3"
	require.ErrorContains(t, s.checkDiscoveryRuntime(t.Context(), proof, svc, []string{"vision"}, "vision-worker"), "0.7.6")
	proof.Version = "" // A manual selection still needs the installed environment.
	require.NoError(t, s.checkDiscoveryRuntime(t.Context(), proof, svc, []string{"vision"}, "vision-worker"))
	router.notInstalled = map[string]bool{"vision-worker": true}
	require.ErrorContains(t, s.checkDiscoveryRuntime(t.Context(), proof, svc, []string{"vision"}, "vision-worker"), "Install mlx-vlm")
	proof.Runtime = "mlx"
	require.ErrorContains(t, s.checkDiscoveryRuntime(t.Context(), proof, svc, nil, "vision-worker"), "Install mlx")
	router.notInstalled = nil
	require.NoError(t, s.checkDiscoveryRuntime(t.Context(), proof, svc, []string{"embeddings", "reranking"}, "vision-worker"),
		"a text checkpoint keeps its primary runtime when additional endpoints are selected")
	assert.Contains(t, router.calls[len(router.calls)-1].Path, "/status")
}

func TestMLXCheckpointRequiresVisionEvenWhenOptIn(t *testing.T) {
	cfg := featureTestConfig(t)
	require.NoError(t, cfg.UpdateApp("mlx", func(svc *config.ServiceConfig) error {
		vision := svc.Features["vision"]
		vision.Default = false
		svc.Features["vision"] = vision
		svc.Features["tools"] = config.Feature{Default: true, Files: []string{"tools.json"}, Flag: "--tools"}
		return nil
	}))
	for _, tc := range []struct {
		name                     string
		manual                   bool
		features, want, optional []string
	}{
		{"verified defaults", false, nil, []string{"tools", "vision"}, []string{"tools"}},
		{"manual defaults", true, nil, []string{"tools", "vision"}, []string{"tools"}},
		{"selected file feature", true, []string{"tools", "vision"}, []string{"tools", "vision"}, nil},
		{"vision alone", false, []string{"vision"}, []string{"vision"}, nil},
		{"opt out", true, []string{}, nil, nil},
		{"different endpoint with same runtime", false, []string{"embeddings"}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := &discoveryDeployRouter{deploymentPlanRouter: deploymentPlanRouter{providers: map[string][]string{"worker": {"mlx"}}},
				verifiesPinnedFiles: map[string]bool{"worker": true}, versions: map[string]string{"worker": "0.7.6"}}
			s := NewDeploymentsService(router, nil, func() *config.AppsConfig { return cfg })
			t.Cleanup(func() { s.Stop(context.Background()) })
			s.checkDiscovery = func(_ context.Context, engine, repo, revision string, selected weightInspection) (*metadata.DiscoveryCompatibility, error) {
				require.Equal(t, tc.manual, selected.manual)
				proof := &metadata.DiscoveryCompatibility{RepositoryID: repo, Engine: engine, Runtime: "mlx-vlm", RequiredFeature: "vision", Revision: revision, Format: "mlx", Architecture: "qwen2_vl"}
				if !selected.manual {
					proof.Version = "0.7.6"
				}
				return proof, nil
			}
			s.revisionFiles = func(context.Context, string, string) (metadata.RepoFiles, error) {
				return metadata.RepoFiles{Files: []metadata.TreeFileEntry{
					{Name: "config.json", Size: 64}, {Name: "tokenizer.json", Size: 64}, {Name: "processor_config.json", Size: 64},
					{Name: "model.safetensors", Size: 128}, {Name: "tools.json", Size: 4},
				}}, nil
			}
			in := DeployRequest{Model: "org/checkpoint", Registry: "huggingface", Provider: "mlx", DiscoveryRevision: discoveryTestSHA, Format: "mlx", Nodes: []string{"worker"}, Manual: tc.manual}
			if tc.features != nil {
				in.Features = &tc.features
			}
			b, err := json.Marshal(in)
			require.NoError(t, err)
			r := httptest.NewRequest(http.MethodPost, apipath.Deployments, bytes.NewReader(b))
			r.Header.Set("Content-Type", "application/json")
			api := gin.New()
			api.POST(apipath.Deployments, NewDeploymentsController(s).Deploy)
			rec := httptest.NewRecorder()
			api.ServeHTTP(rec, r)
			var dispatches []internalDownloadRequest
			for _, call := range router.calls {
				if call.Method == http.MethodPost {
					var dispatched internalDownloadRequest
					require.NoError(t, json.Unmarshal(call.Body, &dispatched))
					dispatches = append(dispatches, dispatched)
				}
			}
			if tc.want == nil {
				require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
				require.Contains(t, rec.Body.String(), "requires feature")
				require.Empty(t, dispatches)
				return
			}
			require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
			require.Len(t, dispatches, 1)
			got := dispatches[0]
			require.Equal(t, tc.want, got.Features)
			require.NotNil(t, got.Download)
			require.ElementsMatch(t, tc.optional, got.Download.Optional)
		})
	}
	svc, _ := cfg.LookupApp("mlx")
	require.False(t, svc.Features["vision"].Default)
}

func TestPinnedDownloadsOnlyReusePeersWithChecksums(t *testing.T) {
	req := &metadata.DownloadRequest{Revision: discoveryTestSHA, Files: []metadata.DownloadFile{{TreeFileEntry: metadata.TreeFileEntry{Name: "config.json"}}}}
	assert.False(t, canReusePeerFiles(req))
	req.Files[0].SHA256 = strings.Repeat("c", 64)
	assert.True(t, canReusePeerFiles(req))
	req.Revision, req.Files[0].SHA256 = "", ""
	assert.True(t, canReusePeerFiles(req))
}

func TestDiscoveryWholeCheckpointRefusesLegacyTargetBeforeAnyDispatch(t *testing.T) {
	cfg := featureTestConfig(t)
	router := &discoveryDeployRouter{
		deploymentPlanRouter: deploymentPlanRouter{providers: map[string][]string{"a": {"vllm"}, "b": {"vllm"}}},
		versions:             map[string]string{"a": "0.29.0", "b": "0.29.0"}, verifiesPinnedFiles: map[string]bool{"a": true},
	}
	s := NewDeploymentsService(router, nil, func() *config.AppsConfig { return cfg })
	t.Cleanup(func() { s.Stop(context.Background()) })
	s.checkDiscovery = func(context.Context, string, string, string, weightInspection) (*metadata.DiscoveryCompatibility, error) {
		return &metadata.DiscoveryCompatibility{RepositoryID: "org/neutral", Engine: "vllm", Runtime: "vllm", Version: "0.29.0", Format: "safetensors", Revision: discoveryTestSHA, Architecture: "qwen2"}, nil
	}
	s.revisionFiles = func(context.Context, string, string) (metadata.RepoFiles, error) {
		return metadata.RepoFiles{Files: []metadata.TreeFileEntry{{Name: "model.safetensors", Size: 10, SHA256: strings.Repeat("c", 64)}}}, nil
	}
	req := &DeployRequest{Model: "org/neutral", Registry: "huggingface", Provider: "vllm", Format: "safetensors", DiscoveryRevision: discoveryTestSHA, Nodes: []string{"a", "b"}, Force: true}
	_, err := s.Deploy(t.Context(), req)
	var problem *RoutedError
	require.ErrorAs(t, err, &problem)
	require.Equal(t, http.StatusConflict, problem.StatusCode)
	assert.Contains(t, err.Error(), "Upgrade zzRouter")
	assert.Empty(t, s.tracker.ListDeployments(false))
	for _, call := range router.calls {
		assert.NotEqual(t, "POST", call.Method)
		u, err := url.Parse(call.Path)
		require.NoError(t, err)
		if strings.HasSuffix(u.Path, "/nodes/compatible") {
			assert.Equal(t, "qwen2", u.Query().Get("architecture"))
		}
	}
	plans, err := s.planDeploy(t.Context(), req, []string{"a"})
	require.NoError(t, err)
	d := plans["a"].Download
	require.NotNil(t, d)
	assert.Equal(t, "qwen2", d.VerifiedArchitecture, "the worker rechecks this same family at admission")
	require.NoError(t, d.ValidateTarget())
	assert.False(t, canReusePeerFiles(d), "even a wholly checksummed peer cannot prove a clean target directory")
	d.VerifiedArchitecture = ""
	assert.Error(t, d.ValidateTarget(), "missing family evidence cannot downgrade worker admission to an unknown architecture")
}

func TestDiscoveryRegistryPublisherRoundTripsThroughOldAndNewWorkers(t *testing.T) {
	const file = "model.gguf"
	cfg := featureTestConfig(t)
	for _, tc := range []struct {
		model, wire string
		forceOld    bool
	}{
		{"hf/neutral", "huggingface/hf/neutral", false}, {"huggingface/mlx-example", "huggingface/huggingface/mlx-example", true},
	} {
		t.Run(tc.model, func(t *testing.T) {
			router := &discoveryDeployRouter{deploymentPlanRouter: deploymentPlanRouter{providers: map[string][]string{"current": {"llamacpp"}, "old": {"llamacpp"}}},
				versions: map[string]string{"current": "b10549", "old": "b10549"}, verifiesPinnedFiles: map[string]bool{"current": true}}
			s := NewDeploymentsService(router, nil, func() *config.AppsConfig { return cfg })
			t.Cleanup(func() { s.Stop(context.Background()) })
			s.checkDiscovery = func(context.Context, string, string, string, weightInspection) (*metadata.DiscoveryCompatibility, error) {
				return &metadata.DiscoveryCompatibility{RepositoryID: tc.model, Engine: "llamacpp", Runtime: "llamacpp", Version: "b10549", Format: "gguf", Revision: discoveryTestSHA, Files: []string{file}, FileArchitectures: map[string]string{file: "llama"}}, nil
			}
			s.revisionFiles = func(context.Context, string, string) (metadata.RepoFiles, error) {
				return metadata.RepoFiles{Files: []metadata.TreeFileEntry{{Name: file, Size: 10, SHA256: strings.Repeat("c", 64)}}}, nil
			}
			req := &DeployRequest{Model: tc.model, Registry: "huggingface", Provider: "llamacpp", Format: "gguf", File: file, DiscoveryRevision: discoveryTestSHA, Nodes: []string{"current", "old"}}
			_, err := s.Deploy(t.Context(), req)
			require.NoError(t, err)
			var workers []string
			for _, call := range router.calls {
				if call.Method != "POST" {
					continue
				}
				var b internalDownloadRequest
				require.NoError(t, json.Unmarshal(call.Body, &b))
				assert.Equal(t, tc.wire, b.Model)
				assert.Equal(t, tc.model, b.Download.Repo)
				newID, err := parseDownloadIdentifier(b.Model, b.Registry, b.File, b.Provider, cfg)
				require.NoError(t, err)
				oldID, err := modelregistry.Parse(b.Model, modelregistry.ParseOpts{Registry: b.Registry, Config: cfg})
				require.NoError(t, err)
				assert.Equal(t, tc.model, oldID.GetFullModelName())
				assert.Equal(t, tc.model, newID.GetFullModelName())
				assert.Equal(t, call.Node == "old" && tc.forceOld, b.Download.Force)
				workers = append(workers, call.Node)
			}
			assert.ElementsMatch(t, req.Nodes, workers)
		})
	}
}

func TestVerifiedWorkerUsesFileFormatAndSeparatesLiveRevisions(t *testing.T) {
	const repo, file = "mlx-publisher/neutral", "model.gguf"
	otherSHA := strings.Repeat("a", 40)
	e := downloadTargetExecutor(t)
	eligible := true
	e.eligibleProviders = func(model, registry, format, arch, provider string, force, _ bool) deployEligibility {
		assert.Equal(t, repo, model)
		assert.Equal(t, "huggingface", registry)
		assert.Equal(t, "gguf", format)
		assert.Equal(t, "qwen2", arch)
		assert.Equal(t, "llamacpp", provider)
		assert.False(t, force)
		if eligible {
			return deployEligibility{Providers: []string{provider}}
		}
		return deployEligibility{}
	}
	e.isLocalNodeCompatible = func(string, string, string) bool {
		t.Error("verified worker must not infer format from the repository name")
		return false
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	e.registry.GetHuggingFaceConnector().SetHTTPTransport(downloadTargetTransport(func(r *http.Request) (*http.Response, error) {
		revision := strings.Split(r.URL.Path, "/")[4]
		switch revision {
		case discoveryTestSHA:
			started <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		case otherSHA:
		default:
			return nil, fmt.Errorf("unexpected resolution of %q", r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, ContentLength: int64(len(revision)), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(revision)), Request: r}, nil
	}))
	router := &downloadWorkerRouter{executor: e}
	request := func(revision string) internalDownloadRequest {
		return internalDownloadRequest{Model: repo, Registry: "huggingface", Provider: "llamacpp", File: file,
			Download: &metadata.DownloadRequest{Repo: repo, Weights: file, Revision: revision, VerifiedFormat: "gguf", VerifiedArchitecture: "qwen2",
				Files: []metadata.DownloadFile{{TreeFileEntry: metadata.TreeFileEntry{Name: file, Size: int64(len(revision)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(revision)))}}}}}
	}
	eligible = false
	forced := request(discoveryTestSHA)
	forced.Force, forced.Download.Force = true, true
	_, err := dispatchDownload(t.Context(), router, "worker", forced)
	var refusal *RoutedError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, http.StatusConflict, refusal.StatusCode)
	require.Empty(t, e.jobs.List(jobs.KindDownload))
	eligible = true
	a, err := dispatchDownload(t.Context(), router, "worker", request(discoveryTestSHA))
	require.NoError(t, err)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first transfer did not start")
	}
	retry, err := dispatchDownload(t.Context(), router, "worker", request(discoveryTestSHA))
	require.NoError(t, err)
	assert.Equal(t, a.JobID, retry.JobID)
	b, err := dispatchDownload(t.Context(), router, "worker", request(otherSHA))
	require.NoError(t, err)
	assert.NotEqual(t, a.JobID, b.JobID)
	unblock()
	for _, id := range []string{a.JobID, b.JobID} {
		ev := waitJob(t, e.jobs, id)
		require.Equal(t, jobs.PhaseDone, ev.Phase, ev.Err)
	}
	path, err := e.registry.CatalogDestination(repo).Path(file)
	require.NoError(t, err)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, otherSHA, string(got), "second revision wrote its own bytes")
}
