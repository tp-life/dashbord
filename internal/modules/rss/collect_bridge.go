package rss

import (
	"context"
	"net/http"
)

// ExtractPage downloads pageURL and returns its readable article as sanitized HTML. The 收藏 module
// reuses it for optional web snapshots (docs/plans/collect.md §3).
func (m *Module) ExtractPage(ctx context.Context, pageURL string) (string, error) {
	return extractArticle(ctx, m, pageURL)
}

// ClientFor returns the reader's HTTP client for rawURL, going through proxyd for hosts that need it
// (YouTube and friends) the same way feed fetching does.
func (m *Module) ClientFor(ctx context.Context, rawURL string) *http.Client {
	return m.httpClientFor(ctx, shouldUseProxyForURL(rawURL))
}
