// Package contract is the rss (阅读) module's public protocol: capability IDs with their request and
// response types. It is a leaf package (standard library and workbench/broker only), see
// docs/plans/service-registry-architecture.md §0. `.v1` types only ever gain optional fields.
package contract

import (
	"time"

	"github.com/tp-life/workbench/broker"
)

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
	// ListArticlesV1 pages through articles, optionally with the feed directory.
	ListArticlesV1 = broker.Cap[ListArticlesReq, ListArticlesRes]("rss.list_articles.v1")
)

// Capabilities provided by rss without a typed descriptor.
const (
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

// ListArticlesReq is ListArticlesV1's request (all filters optional). View is unread, starred, later
// or all (default); Limit defaults to 50 and is capped at 200.
type ListArticlesReq struct {
	FeedID       string `json:"feed_id,omitempty"`
	Folder       string `json:"folder,omitempty"`
	View         string `json:"view,omitempty"`
	Query        string `json:"query,omitempty"`
	Limit        int    `json:"limit,omitempty"`
	IncludeFeeds bool   `json:"include_feeds,omitempty"`
}

// ListArticlesRes is ListArticlesV1's response; Feeds is only filled with IncludeFeeds.
type ListArticlesRes struct {
	Articles []Article `json:"articles"`
	Feeds    []Feed    `json:"feeds,omitempty"`
}

// Article is a feed entry as rss lists it (the rss module's article JSON).
type Article struct {
	ID          string     `json:"id"`
	FeedID      string     `json:"feed_id"`
	GUID        string     `json:"guid"`
	URL         string     `json:"url"`
	Title       string     `json:"title"`
	TitleZh     string     `json:"title_zh,omitempty"`
	Author      string     `json:"author,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	SortAt      time.Time  `json:"sort_at"`
	Image       string     `json:"image,omitempty"`
	Audio       string     `json:"audio,omitempty"`
	MediaKind   string     `json:"media_kind,omitempty"`
	VideoID     string     `json:"video_id,omitempty"`
	DurationS   int        `json:"duration_s,omitempty"`
	Summary     string     `json:"summary"`
	Content     string     `json:"content,omitempty"`
	FullContent string     `json:"full_content,omitempty"`
	FullError   string     `json:"full_error,omitempty"`
	Read        bool       `json:"read"`
	Starred     bool       `json:"starred"`
	Later       bool       `json:"later"`
	LaterAt     *time.Time `json:"later_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	FeedTitle   string     `json:"feed_title"`
	FeedKind    string     `json:"feed_kind"`
}

// Feed is a subscription as rss lists it (the rss module's feed JSON).
type Feed struct {
	ID            string     `json:"id"`
	Kind          string     `json:"kind"`
	URL           string     `json:"url"`
	Title         string     `json:"title"`
	SiteURL       string     `json:"site_url"`
	Folder        string     `json:"folder"`
	FullText      string     `json:"full_text"`
	LastFetchedAt *time.Time `json:"last_fetched_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	ErrorCount    int        `json:"error_count"`
	SortOrder     int        `json:"sort_order"`
	CreatedAt     time.Time  `json:"created_at"`
	Unread        int        `json:"unread"`
	Total         int        `json:"total"`
}
