// Package contract is the rss (阅读) module's public protocol: capability IDs with their request and
// response types. It is a leaf package (standard library and workbench/broker only), see
// docs/plans/service-registry-architecture.md §0. `.v1` types only ever gain optional fields.
package contract

import "github.com/tp-life/workbench/broker"

// ModuleID is the rss module's ID.
const ModuleID = "rss"

// Capabilities provided by rss.
var (
	// ExtractPageV1 fetches a web page (proxy-aware) and returns its readable, sanitized HTML.
	ExtractPageV1 = broker.Cap[PageReq, HTMLRes]("rss.extract_page.v1")
	// ExtractHTMLV1 runs readability + sanitizing on already captured page HTML.
	ExtractHTMLV1 = broker.Cap[PageReq, HTMLRes]("rss.extract_html.v1")
	// HTMLToMarkdownV1 sanitizes an HTML fragment (absolute links) and converts it to Markdown.
	HTMLToMarkdownV1 = broker.Cap[PageReq, MarkdownRes]("rss.html_to_markdown.v1")
	// SanitizeHTMLV1 strips scripts / unsafe attributes and normalizes lazy images.
	SanitizeHTMLV1 = broker.Cap[PageReq, HTMLRes]("rss.sanitize_html.v1")
	// ArticleMarkdownV1 exports one article version as Markdown with a source line on top.
	ArticleMarkdownV1 = broker.Cap[ArticleMarkdownReq, ArticleMarkdown]("rss.article_markdown.v1")
)

// Capabilities provided by rss without a typed descriptor.
const (
	// ListArticlesV1 pages through articles (JSON: {"articles": [...], "feeds": [...]}).
	ListArticlesV1 = "rss.list_articles.v1"
	// HTTPClientV1 hands compiled modules rss's proxy-routing *http.Client (local calls only; the
	// argument is the URL to be fetched).
	HTTPClientV1 = "rss.http_client.v1"
)

// Frontend slots owned by rss.
const (
	SlotArticleActions   = "rss.article.actions"
	SlotArticleInspector = "rss.article.inspector"
)

// PageReq is the request of the page / HTML capabilities. ExtractPageV1 only reads URL; the others
// read HTML and use URL to resolve relative links.
type PageReq struct {
	URL  string `json:"url"`
	HTML string `json:"html,omitempty"`
}

// HTMLRes carries sanitized HTML.
type HTMLRes struct {
	HTML string `json:"html"`
}

// MarkdownRes carries converted Markdown.
type MarkdownRes struct {
	Markdown string `json:"markdown"`
}

// ArticleMarkdownReq is ArticleMarkdownV1's request; Version defaults to "original".
type ArticleMarkdownReq struct {
	ArticleID string `json:"article_id"`
	Version   string `json:"version,omitempty"`
}

// ArticleMarkdown is an article version converted for notes.
type ArticleMarkdown struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	FeedTitle string `json:"feed_title"`
	Version   string `json:"version"`
	// Markdown is the body with a source line on top.
	Markdown string `json:"markdown"`
}
