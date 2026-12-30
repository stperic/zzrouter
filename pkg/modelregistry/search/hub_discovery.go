package search

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/stperic/zzrouter/pkg/config/backend"
	"github.com/stperic/zzrouter/pkg/modelregistry/metadata"
	"github.com/stperic/zzrouter/pkg/utils"
	"golang.org/x/sync/singleflight"
)

var hubRateReset = regexp.MustCompile(`(?:^|;)\s*t=(\d+)(?:\s*;|\s*$)`)

// HubDiscovery caches evidence and keeps registry cooldowns out of proof eviction.
type HubDiscovery struct {
	proofs    *SearchCache
	cooldowns *SearchCache
	verifying chan struct{}
	inFlight  singleflight.Group
}

func NewHubDiscovery() *HubDiscovery {
	return &HubDiscovery{
		proofs: NewSearchCache(5 * time.Minute), cooldowns: NewSearchCache(0),
		verifying: make(chan struct{}, engineConcurrency),
	}
}

// A complete check has either an installable proof or conclusive evidence
// that the catalog policy cannot offer this revision. A missing response is unknown.
type catalogEvidence struct {
	proof    *metadata.DiscoveryCompatibility
	complete bool
}

var errCatalogCheckCanceled = errors.New("the caller performing the shared catalog check canceled it")

func (d *HubDiscovery) catalogCheck(ctx context.Context, key string, check func(context.Context) (catalogEvidence, error)) (catalogEvidence, error) {
	if key == "" {
		return d.runCatalogCheck(ctx, check)
	}
	for ctx.Err() == nil {
		if cached, ok := d.proofs.Get(key).(catalogEvidence); ok {
			return cached, nil
		}
		result := d.inFlight.DoChan(key, func() (any, error) {
			if cached, ok := d.proofs.Get(key).(catalogEvidence); ok {
				return cached, nil
			}
			evidence, err := d.runCatalogCheck(ctx, check)
			if ctx.Err() != nil {
				return catalogEvidence{}, errCatalogCheckCanceled
			}
			if err == nil && evidence.complete {
				if evidence.proof == nil {
					// Keep rejected candidates from crowding out reusable proofs.
					d.proofs.SetFor(key, evidence, 2*time.Minute)
				} else {
					d.proofs.Set(key, evidence)
				}
			}
			return evidence, err
		})
		select {
		case <-ctx.Done():
		case got := <-result:
			// Another live caller can take ownership if the first one left.
			if got.Err != errCatalogCheckCanceled && ctx.Err() == nil {
				evidence, _ := got.Val.(catalogEvidence)
				return evidence, got.Err
			}
		}
	}
	return catalogEvidence{}, ctx.Err()
}

func (d *HubDiscovery) runCatalogCheck(ctx context.Context, check func(context.Context) (catalogEvidence, error)) (catalogEvidence, error) {
	if d != nil {
		select {
		case d.verifying <- struct{}{}:
			defer func() { <-d.verifying }()
		case <-ctx.Done():
			return catalogEvidence{}, ctx.Err()
		}
	}
	return check(ctx)
}

// HubRateLimitError reports the next time a discovery request can reach the Hub.
type HubRateLimitError struct {
	Reset time.Time
}

func (e *HubRateLimitError) Error() string {
	return "Hugging Face is rate limiting model discovery."
}

func hubRetryDelay(headers http.Header, now time.Time) time.Duration {
	retry := strings.TrimSpace(headers.Get("Retry-After"))
	if until, err := http.ParseTime(retry); err == nil && until.After(now) {
		return until.Sub(now)
	}
	if seconds, err := strconv.ParseInt(retry, 10, 32); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	for _, value := range headers.Values("RateLimit") {
		if match := hubRateReset.FindStringSubmatch(value); match != nil {
			if seconds, err := strconv.ParseUint(match[1], 10, 32); err == nil {
				return time.Duration(max(seconds, 1)) * time.Second
			}
		}
	}
	return 30 * time.Second
}

func hubDiscoveryBucket(path, basePath string) string {
	if basePath != "" {
		if relative, found := strings.CutPrefix(path, basePath+"/"); found {
			path = "/" + relative
		}
	}
	if strings.HasPrefix(path, "/api/") {
		return "api"
	}
	if parts := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 4); len(parts) == 4 && parts[2] == "resolve" {
		return "resolvers"
	}
	return "pages"
}

// Do shares a Hub cooldown among requests made with the same registry connection.
// A nil receiver still classifies failures for clients without a shared cache.
func (d *HubDiscovery) Do(target *backend.Resolved, client *http.Client, req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	var key, basePath string
	if d != nil && target != nil && target.Revision != "" {
		if endpoint, err := url.Parse(target.Endpoint); err == nil {
			basePath = strings.TrimRight(endpoint.Path, "/")
		}
		key = target.Revision + "/" + hubDiscoveryBucket(req.URL.Path, basePath)
		if previous, ok := d.cooldowns.Get(key).(*HubRateLimitError); ok {
			return nil, previous
		}
	}
	response, err := client.Do(req)
	if err != nil {
		var requestError *url.Error
		if errors.As(err, &requestError) {
			return nil, requestError.Err
		}
		return nil, err
	}
	if response.StatusCode != http.StatusTooManyRequests {
		return response, nil
	}
	_ = response.Body.Close()
	now := utils.Now()
	limited := &HubRateLimitError{Reset: now.Add(hubRetryDelay(response.Header, now))}
	if key != "" && response.Request != nil {
		final := response.Request.URL
		if final.Scheme == req.URL.Scheme && final.Host == req.URL.Host {
			key = target.Revision + "/" + hubDiscoveryBucket(final.Path, basePath)
			if stored, ok := d.cooldowns.extend(key, limited, limited.Reset).(*HubRateLimitError); ok {
				limited = stored
			}
		}
	}
	return nil, limited
}
