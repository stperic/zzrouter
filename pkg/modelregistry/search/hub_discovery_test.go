package search

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stperic/zzrouter/pkg/config/backend"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/utils"
	"github.com/stretchr/testify/require"
)

func TestCatalogVerificationReusesConclusiveGGUFChecksAcrossSorts(t *testing.T) {
	valid, err := os.ReadFile("testdata/qwen3_bf16_header.bin")
	require.NoError(t, err)
	unsupported := bytes.Clone(valid)
	typeOffset := bytes.Index(unsupported, []byte("general.file_type")) + len("general.file_type") + 4
	binary.LittleEndian.PutUint32(unsupported[typeOffset:], 999)
	archOffset := bytes.Index(valid, []byte("qwen3"))
	require.GreaterOrEqual(t, archOffset, 0)
	profile, err := NewEngineProfile("llamacpp", llamacppRelease, "")
	require.NoError(t, err)
	for _, tc := range []struct {
		name  string
		fault int
		body  []byte
	}{
		{name: "unsupported"},
		{name: "access denied", fault: http.StatusForbidden},
		{name: "unexpected body", fault: http.StatusOK, body: []byte("GGUF metadata temporarily unavailable")},
		{name: "truncated architecture", fault: http.StatusOK, body: valid[:archOffset+2]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				row := ModelInfo{ID: "org/model", SHA: strings.Repeat("a", 40), Gated: false, Siblings: []hfSibling{
					{Rfilename: "model-Q4_K_M.gguf", Size: 1280}, {Rfilename: "model-Q5_K_M.gguf", Size: 1280},
				}}
				value, _ := json.Marshal(row)
				listing, _ := json.Marshal([]ModelInfo{row})
				gate := make(chan struct{})
				var searches, manifests, headers atomic.Int32
				var recovered atomic.Bool
				transport := catalogTransport(func(r *http.Request) (*http.Response, error) {
					data, status := unsupported, http.StatusOK
					switch {
					case r.URL.Path == "/api/models":
						searches.Add(1)
						data = listing
					case strings.HasPrefix(r.URL.Path, "/api/models/"):
						manifests.Add(1)
						<-gate
						data = value
					default:
						headers.Add(1)
						if tc.fault != 0 && strings.HasSuffix(r.URL.Path, "-Q5_K_M.gguf") {
							if recovered.Load() {
								data = valid
							} else {
								data, status = tc.body, tc.fault
							}
						}
					}
					return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data)), Request: r}, nil
				})
				client := NewClient(ClientOptions{Target: testTarget("https://huggingface.co", "fixture", "fixture"), Discovery: NewHubDiscovery(), HTTPClient: &http.Client{Transport: transport}})
				results := make(chan int, 2)
				for _, sort := range []string{"downloads", "likes"} {
					go func() {
						page, err := client.SearchEngineModels(t.Context(), SearchParams{Sort: sort}, profile)
						if err != nil {
							t.Errorf("catalog search: %v", err)
							results <- -1
							return
						}
						results <- len(page.Results)
					}()
				}
				synctest.Wait()
				requestsAtGate := manifests.Load()
				close(gate)
				require.Zero(t, <-results)
				require.Zero(t, <-results)
				require.EqualValues(t, 1, requestsAtGate, "both sorts share one pinned lookup")
				require.EqualValues(t, 2, headers.Load())
				recovered.Store(true)
				later, err := client.SearchEngineModels(t.Context(), SearchParams{Sort: "lastModified"}, profile)
				require.NoError(t, err)
				require.EqualValues(t, 3, searches.Load())
				t.Logf("Hub calls across three sorts: %d listings, %d pinned lookups, %d headers", searches.Load(), manifests.Load(), headers.Load())
				if tc.fault != 0 {
					require.Len(t, later.Results, 1, "inconclusive probes remain retryable")
					require.EqualValues(t, 2, manifests.Load())
					require.EqualValues(t, 4, headers.Load())
				} else {
					require.Empty(t, later.Results)
					require.EqualValues(t, 1, manifests.Load())
					require.EqualValues(t, 2, headers.Load())
				}
			})
		})
	}
}

func TestCatalogVerificationSurvivesLeadingCallerCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewHubDiscovery()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first := make(chan error, 1)
		go func() {
			_, err := d.catalogCheck(ctx, "revision", func(ctx context.Context) (catalogEvidence, error) {
				<-ctx.Done()
				return catalogEvidence{}, ctx.Err()
			})
			first <- err
		}()
		synctest.Wait()
		followerCtx, cancelFollower := context.WithCancel(t.Context())
		defer cancelFollower()
		follower := make(chan error, 1)
		go func() {
			_, err := d.catalogCheck(followerCtx, "revision", func(context.Context) (catalogEvidence, error) {
				t.Error("a follower started a duplicate check")
				return catalogEvidence{}, nil
			})
			follower <- err
		}()
		synctest.Wait()
		cancelFollower()
		require.ErrorIs(t, <-follower, context.Canceled)
		require.Empty(t, first, "canceling a follower leaves the owner running")

		next := make(chan catalogEvidence, 1)
		go func() {
			evidence, err := d.catalogCheck(t.Context(), "revision", func(context.Context) (catalogEvidence, error) {
				return catalogEvidence{proof: &metadata.DiscoveryCompatibility{RepositoryID: "org/model"}, complete: true}, nil
			})
			if err != nil {
				t.Errorf("replacement check: %v", err)
			}
			next <- evidence
		}()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-first, context.Canceled)
		result := <-next
		require.NotNil(t, result.proof)
		require.Equal(t, "org/model", result.proof.RepositoryID)
	})
}

func TestHubDiscoveryCooldownScope(t *testing.T) {
	var upstreamCalls atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		if strings.Contains(r.URL.Path, "/resolve/") {
			w.Header().Set("RateLimit", `"resolvers";r=0;t=90`)
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = fmt.Fprint(w, "[]")
	}))
	t.Cleanup(hub.Close)

	discovery := NewHubDiscovery()
	target := &backend.Resolved{Endpoint: hub.URL + "/mirror", Revision: "first-connection"}
	limited := NewClient(ClientOptions{Target: target, Discovery: discovery})
	resolve := func(client *Client) error {
		response, err := client.evidenceResponse(t.Context(), "/org/model/resolve/main/model.gguf", 32)
		if response != nil {
			_ = response.Body.Close()
		}
		return err
	}
	var rate *HubRateLimitError
	require.ErrorAs(t, resolve(limited), &rate)
	require.Equal(t, int32(1), upstreamCalls.Load())

	// A late short 429 and unrelated proof writes must leave the long
	// resolver cooldown in place.
	short := &HubRateLimitError{Reset: utils.Now().Add(time.Second)}
	discovery.cooldowns.extend("first-connection/resolvers", short, short.Reset)
	for i := range MaxSearchCacheEntries + 1 {
		discovery.proofs.Set(fmt.Sprint(i), true)
	}
	require.ErrorIs(t, resolve(limited), rate)
	require.Equal(t, int32(1), upstreamCalls.Load())

	_, err := limited.SearchModels(t.Context(), SearchParams{})
	require.NoError(t, err, "the model listing uses a different Hub quota")
	target = &backend.Resolved{Endpoint: hub.URL, Revision: "other-connection"}
	other := NewClient(ClientOptions{Target: target, Discovery: discovery})
	require.ErrorAs(t, resolve(other), &rate)
	require.Equal(t, int32(3), upstreamCalls.Load(), "the replacement connection has its own cooldown")
}
