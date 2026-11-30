package search

import (
	"errors"
	"net/http"
	"strings"
)

// HuggingFaceFileClient follows signed CDN redirects without copying registry
// credentials. Only the unsigned byte range is needed by the storage origin.
func HuggingFaceFileClient(base *http.Client) *http.Client {
	client := *base
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many upstream redirects")
		}
		first := via[0]
		if req.URL.User != nil || first.URL.Scheme == "https" && req.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		if req.URL.Scheme != first.URL.Scheme || !strings.EqualFold(req.URL.Host, first.URL.Host) {
			req.Header = make(http.Header) //nolint:gosec // G119: discard all registry headers on a CDN hop before restoring the byte range.
			if r := first.Header.Get("Range"); r != "" {
				req.Header.Set("Range", r)
			}
		}
		if base.CheckRedirect != nil {
			return base.CheckRedirect(req, via)
		}
		return nil
	}
	return &client
}
