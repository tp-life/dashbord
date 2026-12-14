package rss

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"strings"
	"unicode/utf8"

	"dashbord/internal/store"

	readability "github.com/go-shiori/go-readability"
)

// shortContentRunes is the length below which a feed body counts as a summary only.
const shortContentRunes = 400

// needsFullText decides whether to extract the article from its web page.
func needsFullText(feed *store.RSSFeed, a *store.RSSArticle) bool {
	if a.URL == "" || a.FullContent != "" || a.FullError != "" {
		return false
	}
	switch feed.FullText {
	case store.FullTextNever:
		return false
	case store.FullTextAlways:
		return true
	}
	return utf8.RuneCountInString(plainText(a.Content)) < shortContentRunes
}

// extractArticle downloads pageURL and extracts the readable article as sanitized HTML.
func extractArticle(ctx context.Context, m *Module, pageURL string) (string, error) {
	body, resp, err := get(ctx, m.httpClientFor(ctx, false), pageURL, "", "", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5", maxPageBytes)
	if err != nil {
		return "", err
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" && !strings.Contains(ct, "html") && !strings.Contains(ct, "xml") {
		return "", errors.New("原文不是网页（" + ct + "）")
	}
	return readableFromHTML(body, resp.Request.URL)
}

// readableFromHTML extracts the readable article of a downloaded or browser-captured page.
func readableFromHTML(body []byte, final *url.URL) (string, error) {
	// Keep classes through extraction so code blocks keep their language-* class; the sanitizer
	// drops every other class afterwards.
	parser := readability.NewParser()
	parser.KeepClasses = true
	art, err := parser.Parse(bytes.NewReader(body), final)
	if err != nil {
		return "", errors.New("没能从网页中提取出正文")
	}
	base, _ := url.Parse(final.String())
	out := sanitizeHTML(art.Content, base)
	if utf8.RuneCountInString(plainText(out)) < 80 {
		return "", errors.New("没能从网页中提取出正文")
	}
	return out, nil
}

// bodyOf returns the best available HTML body of an article.
func bodyOf(a *store.RSSArticle) string {
	if a.FullContent != "" && utf8.RuneCountInString(plainText(a.FullContent)) > utf8.RuneCountInString(plainText(a.Content)) {
		return a.FullContent
	}
	return a.Content
}
