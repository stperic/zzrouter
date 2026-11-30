package search

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync/atomic"
	"testing"

	"github.com/stperic/common/secrets"
	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/config/backend"
	"github.com/stperic/zzrouter/pkg/config/templates"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type catalogFixtureConnection struct{}

func (catalogFixtureConnection) Snapshot(string) (secrets.Record, error) {
	return secrets.Record{Mode: secrets.Managed}, nil
}

// Each fixture retains fields from its cited public record. Counts describe the reduced sample.
func TestShippedCloudModelCatalogs(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, templates.InstallDefaults(dir))
	cfg, err := config.LoadAppsConfig(dir)
	require.NoError(t, err)
	resolver := backend.NewResolver(func() *config.AppsConfig { return cfg }, catalogFixtureConnection{})
	data, err := os.ReadFile("testdata/cloud_catalogs.json")
	require.NoError(t, err)
	var fixtures map[string]struct {
		Source string
		Body   json.RawMessage
	}
	require.NoError(t, json.Unmarshal(data, &fixtures))
	cases := []struct{ provider, path, id, query string }{
		{"anthropic", "/v1/models", "claude-opus-5-5", "Claude Opus 5.5"},
		{"azure", "", "", ""},
		{"bedrock", "", "", ""},
		{"cloudflare", "/client/v4/accounts/fixture/ai/models/search", "@cf/meta/llama-3.1-8b-instruct-fp8", "llama-3.1"},
		{"gemini", "/v1beta/openai/models", "gemini-1.5-flash", "gemini-1.5"},
		{"groq", "/openai/v1/models", "gemma2-9b-it", "gemma2"},
		{"ollama-cloud", "/v1/models", "gpt-oss:120b", "gpt-oss"},
		{"openai", "/v1/models", "gpt-4o", "gpt-4o"},
		{"openrouter", "/api/v1/models", "google/gemma-4-31b-it:free", "Gemma 4 31B"},
	}
	require.Len(t, cfg.CloudProviders(), len(cases))
	require.Len(t, fixtures, len(cases))
	for _, tc := range cases {
		t.Run(tc.provider, func(t *testing.T) {
			fixture := fixtures[tc.provider]
			require.NotEmpty(t, fixture.Source)
			svc, ok := cfg.LookupApp(tc.provider)
			require.True(t, ok)
			values := map[string]string{"api_key": "catalog-test"}
			for _, field := range svc.Connection.Fields {
				switch field.Type {
				case "endpoint":
					values[field.ID] = "https://fixture.example/openai"
				case "identifier":
					values[field.ID] = "fixture"
				}
			}
			target, err := resolver.Candidate(tc.provider, values)
			require.NoError(t, err)
			require.True(t, target.Configured)
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, tc.path, r.URL.Path)
				if tc.provider == "anthropic" {
					assert.Equal(t, "catalog-test", r.Header.Get("x-api-key"))
					assert.Equal(t, "2023-06-01", r.Header.Get("anthropic-version"))
				} else {
					assert.Equal(t, "Bearer catalog-test", r.Header.Get("Authorization"))
				}
				_, _ = w.Write(fixture.Body)
			}))
			t.Cleanup(upstream.Close)
			base, err := url.Parse(target.Endpoint)
			require.NoError(t, err)
			target.Endpoint = upstream.URL + base.Path
			rows, err := SearchCloudTarget(t.Context(), target, tc.query, 0)
			if tc.path == "" {
				require.ErrorIs(t, err, ErrModelDiscoveryUnavailable)
				_, err = GetCloudModelRaw(t.Context(), Provider(tc.provider), "operator-model", target, false)
				require.ErrorIs(t, err, ErrModelDiscoveryUnavailable)
				require.Zero(t, calls.Load())
				return
			}
			require.NoError(t, err)
			require.Len(t, rows, 1)
			NormalizeCloudResults(Provider(tc.provider), rows)
			require.Equal(t, tc.id, rows[0].(map[string]any)["api_id"])
			card, err := GetCloudModelRaw(t.Context(), Provider(tc.provider), tc.id, target, false)
			require.NoError(t, err)
			require.Equal(t, tc.id, card["api_id"])
			require.Equal(t, rows[0].(map[string]any)["id"], card["id"])
			rows, err = SearchCloudTarget(t.Context(), target, "absent-model-id", 0)
			require.NoError(t, err)
			require.Empty(t, rows)
			_, err = GetCloudModelRaw(t.Context(), Provider(tc.provider), "absent-model-id", target, false)
			require.ErrorIs(t, err, ErrModelNotFound)
		})
	}
}

func TestCloudNativePagesAndExactCardLookup(t *testing.T) {
	for _, protocol := range []string{"anthropic", "cloudflare", "openrouter"} {
		t.Run(protocol, func(t *testing.T) {
			const wanted = "vendor/wanted:free"
			key := "data"
			if protocol == "cloudflare" {
				key = "result"
			}
			var failNext atomic.Bool
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				assert.Equal(t, "keep", q.Get("account"))
				assert.Equal(t, "Bearer fixture", r.Header.Get("Authorization"))
				body := map[string]any{}
				next := false
				switch protocol {
				case "anthropic":
					next = q.Get("after_id") == "page:one"
					body["has_more"] = !next
					body["last_id"] = "page:one"
				case "cloudflare":
					next = q.Get("page") == "2"
					page := 1
					if next {
						page = 2
					}
					body["result_info"] = map[string]int{"page": page, "per_page": 110, "total_count": 111}
				case "openrouter":
					next = q.Get("offset") == "110"
					if !next {
						body["links"] = map[string]string{"next": "/v1/models?account=keep&offset=110"}
					}
				}
				if next && failNext.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				var rows []map[string]string
				if next {
					rows = []map[string]string{{"id": wanted, "name": "Second page only"}}
				} else {
					for i := range 110 {
						rows = append(rows, map[string]string{"id": fmt.Sprintf("%s-%d", wanted, i)})
					}
				}
				body[key] = rows
				_ = json.NewEncoder(w).Encode(body)
			}))
			t.Cleanup(upstream.Close)
			target := testTarget(upstream.URL, "revision", "fixture")
			target.ModelsPath = new("/v1/models?account=keep")
			target.ModelsResponseKey = key
			page, err := SearchCloudTarget(t.Context(), target, "Second page only", 0)
			require.NoError(t, err)
			require.Len(t, page, 1)
			card, err := GetCloudModelRaw(t.Context(), Provider(protocol), wanted, target, false)
			require.NoError(t, err)
			require.Equal(t, wanted, card["api_id"])
			failNext.Store(true)
			_, err = SearchCloudTarget(t.Context(), target, "", 0)
			require.ErrorContains(t, err, "503")
			_, err = GetCloudModelRaw(t.Context(), Provider(protocol), wanted, target, false)
			require.Error(t, err)
			require.NotErrorIs(t, err, ErrModelNotFound)
		})
	}
}

func TestCloudCatalogRejectsBrokenContinuations(t *testing.T) {
	for _, body := range []string{
		`{"data":null}`,
		`{"data":[],"success":false}`,
		`{"data":[],"has_more":true}`,
		`{"data":[],"has_more":true,"last_id":"repeat"}`,
		`{"data":[],"links":{"next":"https://outside.example/v1/models?cursor=one"}}`,
		`{"data":[],"links":{"next":"/different/path?cursor=one"}}`,
	} {
		t.Run(body, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, "/v1/models", r.URL.Path)
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(server.Close)
			_, err := SearchCloudTarget(t.Context(), testTarget(server.URL, "r1", "fixture"), "", 0)
			require.Error(t, err)
			require.LessOrEqual(t, calls.Load(), int32(2))
		})
	}
}

func TestCloudflareCatalogConsumesPagesWithoutTotals(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rows := []map[string]string{}
		switch r.URL.Query().Get("page") {
		case "":
			rows = append(rows, map[string]string{"id": "first"})
		case "2":
			rows = append(rows, map[string]string{"id": "second"})
		case "3":
		default:
			t.Errorf("unexpected catalog page %q", r.URL.Query().Get("page"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": rows, "errors": []any{}, "messages": []any{}})
	}))
	t.Cleanup(server.Close)
	target := &backend.Resolved{Endpoint: server.URL, ModelsResponseKey: "result"}
	rows, err := SearchCloudTarget(t.Context(), target, "", 0)
	require.NoError(t, err)
	require.Len(t, rows, 2)
}
