package rss

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

// ExtractPage downloads pageURL and returns its readable article as sanitized HTML. The 收藏 module
// reuses it for optional web snapshots (docs/plans/collect.md §3).
func (m *Module) ExtractPage(ctx context.Context, pageURL string) (string, error) {
	return extractArticle(ctx, m, pageURL)
}

// ExtractHTML extracts the readable article from page HTML captured by the browser extension (so
// pages behind a login can be snapshotted without the server fetching them).
func (m *Module) ExtractHTML(pageHTML, pageURL string) (string, error) {
	u, err := url.Parse(pageURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("网页地址无效")
	}
	return readableFromHTML([]byte(pageHTML), u)
}

// HTMLToMarkdown sanitizes an HTML fragment (relative links resolved against pageURL) and converts it
// to Markdown, the notes format. Used for formatted excerpts and for 收藏转笔记 with a snapshot.
func (m *Module) HTMLToMarkdown(fragment, pageURL string) string {
	var base *url.URL
	if u, err := url.Parse(pageURL); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		base = u
	}
	return htmlToMarkdown(sanitizeHTML(fragment, base))
}

// SanitizeHTML cleans a readable fragment extracted in the browser (relative links resolved
// against pageURL, lazy images promoted) without running readability over it.
func (m *Module) SanitizeHTML(fragment, pageURL string) string {
	var base *url.URL
	if u, err := url.Parse(pageURL); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		base = u
	}
	return sanitizeHTML(fragment, base)
}

// ClientFor returns the reader's HTTP client for rawURL, going through proxyd for hosts that need it
// (YouTube and friends) the same way feed fetching does.
func (m *Module) ClientFor(ctx context.Context, rawURL string) *http.Client {
	return m.httpClientFor(ctx, shouldUseProxyForURL(rawURL))
}
