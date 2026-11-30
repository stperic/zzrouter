package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/jobs"
	"github.com/stperic/zzrouter/pkg/modelregistry"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/routing"
	"github.com/stretchr/testify/require"
)

// Exercise the public preview and placement handlers and the actual receiving
// worker. Only the Hub contents and the worker's hardware inventory are fixtures.
type manualImportRouter struct {
	discoveryDeployRouter
	worker *downloadWorkerRouter
}

func (r *manualImportRouter) Route(ctx context.Context, req *routing.Request) (*routing.Response, error) {
	if req.Path == "/zzrouter/v1/internal/deployments" {
		return r.worker.Route(ctx, req)
	}
	return r.discoveryDeployRouter.Route(ctx, req)
}

func TestManualGGUFLinkBindsTheSelectedFileAtPlacement(t *testing.T) {
	const file = "quant/model-Q6_K-00001-of-00002.gguf"
	req := DeployRequest{Manual: true, Registry: "huggingface", Provider: "llamacpp", Format: "gguf", DiscoveryRevision: discoveryTestSHA,
		Model: "https://huggingface.co/org/model/resolve/main/" + file + "?download=true", Nodes: []string{"worker"}, File: "different.gguf"}
	require.ErrorContains(t, req.Validate(), "match the GGUF entrypoint")
	req.File, req.Model = "", "https://huggingface.co/org/model/blob/main/"+file
	require.NoError(t, req.Validate())
	require.Equal(t, "org/model", req.Model)
	require.Equal(t, file, req.File)
	s := DeploymentsService{checkDiscovery: func(_ context.Context, engine, repo, sha string, selection weightInspection) (*metadata.DiscoveryCompatibility, error) {
		require.Equal(t, "org/model", repo)
		require.Equal(t, weightInspection{manual: true, file: file}, selection)
		return &metadata.DiscoveryCompatibility{RepositoryID: "Org/Model", Engine: engine, Runtime: engine, Format: "gguf", Revision: sha,
			Files: []string{file}, FileArchitectures: map[string]string{file: "llama"}}, nil
	}}
	proof, err := s.checkDiscoverySelection(t.Context(), &req)
	require.NoError(t, err)
	require.Equal(t, "llama", selectedWeightsArchitecture(proof, req.File))
	require.Equal(t, "Org/Model", req.Model)
}

func TestManualHuggingFaceImportToWorker(t *testing.T) {
	const repo = "Publisher/Uncatalogued-Model"
	const alias = "publisher/uncatalogued-model"
	const link = "https://huggingface.co/" + alias
	header := []byte(`{"weights":{"dtype":"F32","shape":[4],"data_offsets":[0,16]}}   `)
	tensor := append(binary.LittleEndian.AppendUint64(nil, uint64(len(header))), header...)
	files := map[string][]byte{
		"config.json":       []byte(`{"model_type":"custom_family","architectures":["UnlistedForCausalLM"],"torch_dtype":"float32"}`),
		"tokenizer.json":    []byte(`{"version":"1.0"}`),
		"model.safetensors": append(tensor, make([]byte, 16)...),
	}
	var siblings []map[string]any
	for _, name := range slices.Sorted(maps.Keys(files)) {
		data := files[name]
		siblings = append(siblings, map[string]any{"rfilename": name, "size": len(data), "lfs": map[string]string{"sha256": fmt.Sprintf("%x", sha256.Sum256(data))}})
	}
	var head atomic.Value
	head.Store(discoveryTestSHA)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sha := head.Load().(string)
		switch r.URL.Path {
		case "/api/models/" + alias, "/api/models/" + repo, "/api/models/" + repo + "/revision/" + sha, "/api/models/unrelated/model":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": repo, "sha": sha, "library_name": "transformers", "pipeline_tag": "text-generation",
				"safetensors": map[string]any{"parameters": map[string]int{"F32": 4}, "total": 4}, "siblings": siblings})
		case "/" + repo + "/raw/" + sha + "/config.json":
			_, _ = w.Write(files["config.json"])
		default:
			name, found := strings.CutPrefix(r.URL.Path, "/"+repo+"/resolve/"+discoveryTestSHA+"/")
			if b, ok := files[name]; found && ok {
				_, _ = w.Write(b)
				return
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(hub.Close)
	t.Setenv("ZZROUTER_TEST_HOME", t.TempDir())
	worker := downloadTargetExecutor(t)
	cfg := featureTestConfig(t)
	require.NoError(t, cfg.UpdateApp("huggingface", func(svc *config.ServiceConfig) error {
		svc.Runtime.Endpoint, svc.Connection, svc.Runtime.API = hub.URL, nil, nil
		return nil
	}))
	get := func() *config.AppsConfig { return cfg }
	reg, err := modelregistry.NewRegistry(get)
	require.NoError(t, err)
	t.Cleanup(reg.Stop)
	worker.registry, worker.appsConfig = reg, get
	worker.eligibleProviders = func(id, registry, format, arch, provider string, force, _ bool) deployEligibility {
		if id == repo && registry == "huggingface" && format == "safetensors" && arch == "custom_family" && provider == "vllm" && !force {
			return deployEligibility{Providers: []string{"vllm"}}
		}
		return deployEligibility{}
	}
	router := &manualImportRouter{worker: &downloadWorkerRouter{executor: worker}, discoveryDeployRouter: discoveryDeployRouter{
		deploymentPlanRouter: deploymentPlanRouter{providers: map[string][]string{"worker": {"vllm"}}}, verifiesPinnedFiles: map[string]bool{"worker": true},
		versions: map[string]string{"worker": "custom-release"},
	}}
	search := NewModelSearchService(get, nil)
	variants := NewRegistriesController(func() *modelregistry.Registry { return reg }, get)
	variants.checkDiscovery = search.checkEngineModel
	placements := NewDeploymentsService(router, nil, get)
	t.Cleanup(func() { placements.Stop(context.Background()) })
	placements.checkDiscovery, placements.revisionFiles = search.checkEngineModel, reg.GetHuggingFaceConnector().GetRepoFilesRevision
	api := gin.New()
	variants.RegisterPublicRoutes(api.Group(apipath.Base))
	api.POST(apipath.Deployments, NewDeploymentsController(placements).Deploy)
	inspect := func(query url.Values, status int) metadata.HuggingFaceVariantsResponse {
		t.Helper()
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, apipath.RegistriesHuggingFaceVariants+"?"+query.Encode(), nil))
		require.Equal(t, status, rec.Code, rec.Body.String())
		var out struct {
			Data metadata.HuggingFaceVariantsResponse
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.Data
	}
	q := url.Values{"engine": {"vllm"}, "id": {repo}}
	inspect(q, http.StatusNotFound)
	q.Set("id", link)
	inspect(q, http.StatusBadRequest)
	q.Set("manual", "true")
	preview := inspect(q, http.StatusOK)
	require.Equal(t, repo, preview.ModelID)
	inspect(url.Values{"id": {"unrelated/model"}, "manual": {"true"}, "engine": {"vllm"}}, http.StatusNotFound)
	require.Equal(t, repo, inspect(url.Values{"id": {alias}}, http.StatusOK).ModelID)
	require.Nil(t, preview.Compatibility)
	require.Equal(t, &metadata.DiscoveryCompatibility{Engine: "vllm", Runtime: "vllm", Format: "safetensors", Architecture: "custom_family", Revision: discoveryTestSHA}, preview.ManualSelection)
	for _, q := range []url.Values{
		{"id": {link}, "manual": {"true"}}, {"id": {link}, "manual": {"true"}, "engine": {"openai"}},
		{"id": {link + "/blob/main/file.gguf"}, "manual": {"true"}, "engine": {"vllm"}},
		{"id": {link}, "manual": {"true", "false"}, "engine": {"vllm"}}, {"id": {repo}, "manual": {"sometimes"}, "engine": {"vllm"}},
	} {
		inspect(q, http.StatusBadRequest)
	}
	place := func(req DeployRequest, status int) Deployment {
		t.Helper()
		body, err := json.Marshal(req)
		require.NoError(t, err)
		r := httptest.NewRequest(http.MethodPost, apipath.Deployments, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, r)
		require.Equal(t, status, rec.Code, rec.Body.String())
		var out struct{ Data Deployment }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.Data
	}
	req := DeployRequest{Model: link, Registry: "huggingface", Provider: "vllm", Format: preview.ManualSelection.Format,
		DiscoveryRevision: preview.ManualSelection.Revision, Manual: true, Nodes: []string{"worker"}}
	head.Store(strings.Repeat("e", 40))
	place(req, http.StatusConflict)
	head.Store(discoveryTestSHA)
	foreign := req
	foreign.Model = "unrelated/model"
	place(foreign, http.StatusConflict)
	for _, edit := range []func(*DeployRequest){
		func(r *DeployRequest) { r.Nodes = nil }, func(r *DeployRequest) { r.Nodes = []string{"other"} },
		func(r *DeployRequest) { r.Format = "gguf" }, func(r *DeployRequest) { r.DiscoveryRevision = "" },
		func(r *DeployRequest) { r.DiscoveryRevision = strings.ToUpper(r.DiscoveryRevision) },
		func(r *DeployRequest) { r.Registry = "openai" }, func(r *DeployRequest) { r.File = "config.json" },
		func(r *DeployRequest) { r.Manual, r.Force = false, true },
	} {
		invalid := req
		edit(&invalid)
		place(invalid, http.StatusBadRequest)
	}
	require.Empty(t, placements.tracker.ListDeployments(false))
	require.Empty(t, worker.jobs.List(jobs.KindDownload))
	accepted := place(req, http.StatusAccepted)
	require.Equal(t, repo, accepted.Model)
	require.Len(t, accepted.Nodes, 1)
	require.Equal(t, "worker", accepted.Nodes[0].Node)
	require.NotEmpty(t, accepted.Nodes[0].JobID, accepted.Nodes[0].Error)
	complete := waitJob(t, worker.jobs, accepted.Nodes[0].JobID)
	require.Equal(t, jobs.PhaseDone, complete.Phase, complete.Err)
	for name, expected := range files {
		path, err := reg.CatalogDestination(repo).Path(name)
		require.NoError(t, err)
		actual, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, expected, actual, name)
	}
	dir, err := reg.CatalogDestination(repo).Directory()
	require.NoError(t, err)
	entries, err := os.ReadDir(filepath.Dir(dir))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "Uncatalogued-Model", entries[0].Name())
	parentNames, err := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(dir)), "*"))
	require.NoError(t, err)
	require.Contains(t, parentNames, filepath.Dir(dir))
}
