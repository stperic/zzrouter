package search

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/stperic/common/retry"
)

// HTTP timeouts and retry knobs.
//
// httpTimeout is aggressive (5s) so the search path fails fast when a
// source is unreachable — the caller is typically an interactive request
// that would rather degrade to fewer results than stall. Shared between
// the HF client, Ollama scraper, and model-card fetchers.
const (
	httpTimeout       = 5 * time.Second
	defaultMaxRetries = 3
)

type retryConfig struct {
	backoff        retry.Backoff
	maxRetries     int
	retryableCodes map[int]bool
}

func defaultRetryConfig() retryConfig {
	return retryConfig{
		backoff: retry.Backoff{
			Initial:    1 * time.Second,
			Max:        30 * time.Second,
			Multiplier: 2.0,
			Jitter:     0.25, // ±25% to avoid thundering-herd retries
		},
		maxRetries: defaultMaxRetries,
		retryableCodes: map[int]bool{
			500: true, // Internal Server Error
			502: true, // Bad Gateway
			503: true, // Service Unavailable
			504: true, // Gateway Timeout
		},
	}
}

// discoveryRequestWithRetry retries transient card failures. A Hub rate limit
// returns immediately so an interactive request cannot burn another quota call.
func (c *Client) discoveryRequestWithRetry(ctx context.Context, client *http.Client, req *http.Request) (*http.Response, error) {
	config := defaultRetryConfig()
	var lastErr error

	for attempt := 0; attempt <= config.maxRetries; attempt++ {
		if attempt > 0 {
			if err := retry.Sleep(ctx, config.backoff.Delay(attempt-1)); err != nil {
				return nil, err
			}
		}

		reqCopy := req.Clone(ctx)
		resp, err := c.discovery.Do(c.target, client, reqCopy)
		if err != nil {
			var limited *HubRateLimitError
			if errors.As(err, &limited) {
				return nil, err
			}
			lastErr = err
			if attempt < config.maxRetries {
				continue
			}
			break
		}

		if config.retryableCodes[resp.StatusCode] && attempt < config.maxRetries {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d: retryable error", resp.StatusCode)
			continue
		}

		return resp, nil
	}

	if lastErr != nil {
		return nil, fmt.Errorf("request failed after %d attempts: %w", config.maxRetries+1, lastErr)
	}
	return nil, fmt.Errorf("request failed after %d attempts", config.maxRetries+1)
}
