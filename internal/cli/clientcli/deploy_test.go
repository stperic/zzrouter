package clientcli

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	pkgClient "github.com/stperic/zzrouter/internal/client/utils"
	"github.com/stperic/zzrouter/pkg/apipath"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewDeployCmd(t *testing.T) {
	cmd := NewDeployCmd()

	require.NotNil(t, cmd, "NewDeployCmd() should not return nil")
	assert.Equal(t, "deploy [model]", cmd.Use)
	assert.NotEmpty(t, cmd.Short, "cmd.Short should not be empty")
	assert.NotEmpty(t, cmd.Long, "cmd.Long should not be empty")
	require.NotNil(t, cmd.RunE, "cmd.RunE should not be nil")

	// Verify expected flags exist
	flags := cmd.Flags()

	appFlag := flags.Lookup("provider")
	require.NotNil(t, appFlag, "expected 'app' flag to exist")
	assert.Equal(t, "a", appFlag.Shorthand)
	require.NotNil(t, flags.Lookup("registry"))

	modelFlag := flags.Lookup("model")
	require.NotNil(t, modelFlag, "expected 'model' flag to exist")

	nodeFlag := flags.Lookup("node")
	require.NotNil(t, nodeFlag, "expected 'node' flag to exist")
	assert.Equal(t, "n", nodeFlag.Shorthand)

	fileFlag := flags.Lookup("file")
	require.NotNil(t, fileFlag, "expected 'file' flag to exist")

	// Multi-node flags
	toFlag := flags.Lookup("to")
	require.NotNil(t, toFlag, "expected 'to' flag to exist")

	toAllFlag := flags.Lookup("to-all")
	require.NotNil(t, toAllFlag, "expected 'to-all' flag to exist")

	// Verify subcommands exist
	subcommands := cmd.Commands()
	subcommandNames := make([]string, len(subcommands))
	for i, sub := range subcommands {
		subcommandNames[i] = sub.Name()
	}

	assert.Contains(t, subcommandNames, "status", "should have 'status' subcommand")
	assert.Contains(t, subcommandNames, "stop", "should have 'stop' subcommand")
}

func TestDeployReturnsWorkerRefusalsAndTracksAcceptedJobs(t *testing.T) {
	for _, tc := range []struct {
		name         string
		mixed, watch bool
	}{
		{"failed", false, false}, {"failed-with-watch", false, true}, {"partial", true, false}, {"partial-with-watch", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ZZROUTER_TEST_HOME", t.TempDir())
			var streams atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case apipath.Health:
				case apipath.Deployments:
					result := pkgClient.Deployment{ID: "deploy-43", Status: "failed", Nodes: []pkgClient.DeploymentNode{{Node: "worker-old", Status: "failed", Error: "runtime release mismatch"}}}
					if tc.mixed {
						result.Status = "downloading"
						result.Nodes = append(result.Nodes, pkgClient.DeploymentNode{Node: "worker-new", Status: "downloading", JobID: "job-78"})
					}
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(map[string]any{"data": result})
				case apipath.JobStream("job-78"):
					require.Equal(t, "worker-new", r.URL.Query().Get("node"))
					streams.Add(1)
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte("event: done\ndata: {\"job_id\":\"job-78\",\"phase\":\"done\"}\n\n"))
				default:
					t.Errorf("unexpected path %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)
			host, portText, err := net.SplitHostPort(srv.Listener.Addr().String())
			require.NoError(t, err)
			port, err := strconv.Atoi(portText)
			require.NoError(t, err)
			require.NoError(t, config.NewConfigManager("zzrouter").SaveClientConfig(&config.ClientConfig{Node: config.NodeConnection{Address: host, Port: port}}))
			out, err := os.CreateTemp(t.TempDir(), "deploy-output")
			require.NoError(t, err)
			t.Cleanup(func() { _ = out.Close() })
			stdout := os.Stdout
			t.Cleanup(func() { os.Stdout = stdout })
			os.Stdout = out
			cmd := NewDeployCmd()
			args := []string{"org/model", "--to", "worker-old,worker-new"}
			if tc.watch {
				args = append(args, "--watch")
			}
			cmd.SetArgs(args)
			err = cmd.ExecuteContext(t.Context())
			os.Stdout = stdout
			require.ErrorContains(t, err, "deployment deploy-43: worker-old failed (runtime release mismatch)")
			require.Equal(t, tc.watch && tc.mixed, streams.Load() == 1)
			raw, err := os.ReadFile(out.Name())
			require.NoError(t, err)
			require.Contains(t, string(raw), "zzrouter deploy status deploy-43")
			require.Contains(t, string(raw), "worker-old: failed  runtime release mismatch")
			if tc.mixed {
				require.Contains(t, string(raw), "worker-new: downloading (job job-78)")
			}
		})
	}
}

func TestDirectoryDeploymentUsesTheVerifiedModelFamilyForPlacement(t *testing.T) {
	request := pkgClient.DeployRequest{Model: "org/model", Provider: "vllm", DiscoveryRevision: strings.Repeat("a", 40)}
	proof := metadata.DiscoveryCompatibility{Engine: "vllm", Runtime: "vllm", Version: "0.29.0", Format: "safetensors", Architecture: "qwen2", Revision: request.DiscoveryRevision}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, apipath.ModelCard("vllm", "org/model"), r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": metadata.DiscoveryResult{Discovery: metadata.Discovery{
			Provider: "huggingface", APIID: request.Model, Compatibility: &proof,
		}}})
	}))
	t.Cleanup(server.Close)
	client := pkgClient.NewClient(config.ClientNodeConfig{Address: server.URL})
	_, family, err := checkDiscoveryWeights(t.Context(), client, &request, true)
	require.NoError(t, err)
	assert.Equal(t, "qwen2", family)
	assert.Equal(t, "safetensors", request.Format)
}

func TestDeployProviderAndRegistryRemainIndependent(t *testing.T) {
	revision := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, model, provider, registry string
		all                             bool
	}{
		{"explicit-both", "Qwen/Qwen2.5-0.5B-Instruct-GGUF", "llamacpp", "hf", false},
		{"automatic-source", "Qwen/Qwen2.5-0.5B-Instruct-GGUF", "llamacpp", "", false},
		{"registry-only", "openai/gpt-oss:20b", "", "ollama", false},
		{"notation-preserved", "hf/org/model#Q4_K_M@worker", "llamacpp", "", false},
		{"all-nodes-assessed", "org/model", "llamacpp", "huggingface", true},
		{"pinned-weights", "org/model", "llamacpp", "huggingface", false},
		{"pinned-placement", "org/model", "llamacpp", "huggingface", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ZZROUTER_TEST_HOME", t.TempDir())
			requests := make(chan pkgClient.DeployRequest, 1)
			var assessments atomic.Int32
			pinned := strings.HasPrefix(tc.name, "pinned-")
			proof := &metadata.DiscoveryCompatibility{Engine: tc.provider, Runtime: tc.provider, Version: "1", Format: "gguf", Revision: revision, Files: []string{"weights.gguf"}}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case apipath.Health:
				case apipath.ModelCard(tc.provider, tc.model):
					require.Equal(t, revision, r.URL.Query().Get("revision"))
					_ = json.NewEncoder(w).Encode(map[string]any{"data": metadata.DiscoveryResult{Discovery: metadata.Discovery{Provider: "huggingface", APIID: tc.model, Compatibility: proof}}})
				case apipath.RegistriesHuggingFaceVariants:
					require.Equal(t, tc.provider, r.URL.Query().Get("engine"))
					require.Equal(t, revision, r.URL.Query().Get("revision"))
					_ = json.NewEncoder(w).Encode(map[string]any{"data": metadata.HuggingFaceVariantsResponse{ModelID: tc.model, Architecture: "wrong-hint", Compatibility: proof, Variants: []metadata.GGUFVariant{{File: "weights.gguf", Architecture: "qwen3"}}}})
				case apipath.Nodes:
					_, _ = w.Write([]byte(`{"data":[{"name":"worker","health_status":"healthy","providers":[{"key":"llamacpp","state":"live","version":"1"}]}]}`))
				case apipath.NodesCompatible:
					assessments.Add(1)
					require.Equal(t, tc.registry, r.URL.Query().Get("registry"))
					require.Equal(t, tc.provider, r.URL.Query().Get("provider"))
					if pinned {
						require.Equal(t, "qwen3", r.URL.Query().Get("architecture"))
						require.Equal(t, "gguf", r.URL.Query().Get("format"))
					}
					_, _ = w.Write([]byte(`{"data":[{"name":"worker"}],"metadata":{"assessments":[{"node":"worker","provider":"llamacpp","status":"fit"}]}}`))
				case apipath.Deployments:
					require.Equal(t, http.MethodPost, r.Method)
					var sent pkgClient.DeployRequest
					require.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
					requests <- sent
					w.WriteHeader(http.StatusAccepted)
					_, _ = w.Write([]byte(`{"data":{"id":"deploy-test","model":"selected-model","nodes":[{"node":"worker","status":"completed"}]}}`))
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(upstream.Close)
			host, portText, err := net.SplitHostPort(upstream.Listener.Addr().String())
			require.NoError(t, err)
			port, err := strconv.Atoi(portText)
			require.NoError(t, err)
			require.NoError(t, config.NewConfigManager("zzrouter").SaveClientConfig(&config.ClientConfig{Node: config.NodeConnection{Address: host, Port: port}}))
			args := []string{tc.model, "--file", "weights.gguf"}
			if tc.provider != "" {
				flag := tc.provider
				if pinned {
					flag = "Llama.CPP"
				}
				args = append(args, "--provider", flag)
			}
			if tc.registry != "" {
				args = append(args, "--registry", tc.registry)
			}
			if tc.all {
				args = append(args, "--to-all", "--force")
			} else {
				args = append(args, "--node", "worker")
			}
			command := NewDeployCmd()
			if pinned {
				args = append(args, "--discovery-revision", revision)
				invalid := NewDeployCmd()
				invalid.SetArgs(append(append([]string(nil), args...), "--file", "unsupported.gguf"))
				require.ErrorContains(t, invalid.ExecuteContext(t.Context()), "choose a verified GGUF file")
				require.Empty(t, requests)
			}
			command.SetArgs(args)
			require.NoError(t, command.ExecuteContext(t.Context()))
			require.Len(t, requests, 1)
			sent := <-requests
			if pinned {
				require.Equal(t, revision, sent.DiscoveryRevision)
				require.Equal(t, "gguf", sent.Format)
			}
			require.Equal(t, tc.all, assessments.Load() == 1)
			require.Equal(t, tc.model, sent.Model)
			require.Equal(t, tc.provider, sent.Provider)
			require.Equal(t, tc.registry, sent.Registry)
			require.Equal(t, "weights.gguf", sent.File)
			require.Equal(t, []string{"worker"}, sent.Nodes)
		})
	}
}

func TestValidateNotSubcommand(t *testing.T) {
	tests := []struct {
		name        string
		modelName   string
		expectError bool
	}{
		{
			name:        "valid model name",
			modelName:   "llama2:7b",
			expectError: false,
		},
		{
			name:        "valid HuggingFace model",
			modelName:   "meta-llama/Llama-3-8B",
			expectError: false,
		},
		{
			name:        "reserved word: status",
			modelName:   "status",
			expectError: true,
		},
		{
			name:        "reserved word: ps",
			modelName:   "ps",
			expectError: true,
		},
		{
			name:        "reserved word: list",
			modelName:   "list",
			expectError: true,
		},
		{
			name:        "reserved word: ls",
			modelName:   "ls",
			expectError: true,
		},
		{
			name:        "reserved word: clean",
			modelName:   "clean",
			expectError: true,
		},
		{
			name:        "reserved word: stop",
			modelName:   "stop",
			expectError: true,
		},
		{
			name:        "reserved word: help",
			modelName:   "help",
			expectError: true,
		},
		{
			name:        "reserved word: version",
			modelName:   "version",
			expectError: true,
		},
		{
			name:        "case insensitive: STATUS",
			modelName:   "STATUS",
			expectError: true,
		},
		{
			name:        "case insensitive: Status",
			modelName:   "Status",
			expectError: true,
		},
		{
			name:        "whitespace is trimmed",
			modelName:   "  status  ",
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateNotSubcommand(tt.modelName)

			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), "is not a valid model name")
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestDetectFormat(t *testing.T) {
	tests := []struct {
		name     string
		model    string
		expected string
	}{
		{
			name:     "GGUF format in name",
			model:    "TheBloke/Llama-2-7B-Chat-GGUF",
			expected: "gguf",
		},
		{
			name:     "gguf lowercase",
			model:    "model-gguf-v2",
			expected: "gguf",
		},
		{
			name:     "MLX format",
			model:    "mlx-community/Llama-3-8B-mlx",
			expected: "mlx",
		},
		{
			name:     "safetensors format",
			model:    "model-safetensors",
			expected: "safetensors",
		},
		{
			name:     "auto-detect for unknown",
			model:    "llama2:7b",
			expected: "auto-detect",
		},
		{
			name:     "auto-detect for simple name",
			model:    "mistral",
			expected: "auto-detect",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := detectFormat(tt.model)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestNewPullStatusCmd(t *testing.T) {
	cmd := newDeployStatusCmd()

	require.NotNil(t, cmd, "newDeployStatusCmd() should not return nil")
	assert.Equal(t, "status [job_id]", cmd.Use)
	assert.NotEmpty(t, cmd.Short)
	require.NotNil(t, cmd.RunE)
}

func TestNewPullStopCmd(t *testing.T) {
	cmd := newDeployStopCmd()

	require.NotNil(t, cmd, "newDeployStopCmd() should not return nil")
	assert.Equal(t, "stop", cmd.Use)
	assert.NotEmpty(t, cmd.Short)
	require.NotNil(t, cmd.RunE)
}
