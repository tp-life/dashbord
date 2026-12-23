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
	// ArticleRefV1 reads one local article with its feed and natural sync ID (and, with
	// IncludeBody, its best stored HTML body), for collecting it (compiled modules only).
	ArticleRefV1 = broker.Cap[ArticleRefReq, ArticleRefRes]("rss.article_ref.v1")
	// FindArticleV1 resolves an article's natural sync ID to the local article (compiled modules
	// only); URL and Title narrow the search first.
	FindArticleV1 = broker.Cap[FindArticleReq, FindArticleRes]("rss.find_article.v1")
	// StarredArticlesV1 lists every starred article with its starred snapshot, for the one-time
	// move of reader stars into collect (compiled modules only).
	StarredArticlesV1 = broker.Cap[StarredArticlesReq, StarredArticlesRes]("rss.starred_articles.v1")
	// ClearLaterV1 takes an article off the read-later list.
	ClearLaterV1 = broker.Cap[ClearLaterReq, ClearLaterRes]("rss.clear_later.v1")
)

// Capabilities provided by rss without a typed descriptor.
const (
	// HTTPClientV1 hands compiled modules rss's proxy-routing *http.Client (local calls only; the
	// argument is the URL to be fetched).
	HTTPClientV1 = "rss.http_client.v1"
)

// Video feed kinds (ArticleRef.FeedKind); other kinds are "rss", "push" ….
const (
	FeedKindYouTube    = "youtube"
	FeedKindBilibili   = "bilibili"
	FeedKindVideoInbox = "video_inbox"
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

// ArticleRefReq is ArticleRefV1's request.
type ArticleRefReq struct {
	ID          string `json:"id"`
	IncludeBody bool   `json:"include_body,omitempty"`
}

// ArticleRefRes is ArticleRefV1's response; Found is false for an unknown article.
type ArticleRefRes struct {
	Found   bool        `json:"found"`
	Article *ArticleRef `json:"article,omitempty"`
}

// ArticleRef is a local article with its feed. SyncID is the article's natural ID shared by every
// device (from feed kind, feed URL and GUID); Body is the longer of the stored full text and feed
// content (only when asked for).
type ArticleRef struct {
	ID          string     `json:"id"`
	SyncID      string     `json:"sync_id"`
	FeedKind    string     `json:"feed_kind"`
	FeedURL     string     `json:"feed_url"`
	FeedTitle   string     `json:"feed_title"`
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
	CreatedAt   time.Time  `json:"created_at"`
	Body        string     `json:"body,omitempty"`
}

// FindArticleReq is FindArticleV1's request.
type FindArticleReq struct {
	SyncID string `json:"sync_id"`
	URL    string `json:"url,omitempty"`
	Title  string `json:"title,omitempty"`
}

// FindArticleRes is FindArticleV1's response.
type FindArticleRes struct {
	Found bool   `json:"found"`
	ID    string `json:"id,omitempty"`
}

// StarredArticlesReq is StarredArticlesV1's request (no fields yet).
type StarredArticlesReq struct{}

// StarredArticlesRes is StarredArticlesV1's response.
type StarredArticlesRes struct {
	Articles []StarredArticle `json:"articles"`
}

// StarredArticle is a starred article and the longer of its starred snapshot's bodies ("" when it
// has none).
type StarredArticle struct {
	Article  ArticleRef `json:"article"`
	Snapshot string     `json:"snapshot,omitempty"`
}

// ClearLaterReq is ClearLaterV1's request.
type ClearLaterReq struct {
	ID string `json:"id"`
}

// ClearLaterRes is ClearLaterV1's (empty) response.
type ClearLaterRes struct{}

// GetChatV1 reads a saved reading-companion conversation (books keep theirs under "book:<id>";
// compiled_only, device-local data).
var GetChatV1 = broker.Cap[GetChatReq, Chat]("rss.get_chat.v1")

// SaveChatV1 replaces a saved reading-companion conversation (an empty Turns deletes it;
// compiled_only).
var SaveChatV1 = broker.Cap[Chat, SaveChatRes]("rss.save_chat.v1")

// GetChatReq names the conversation.
type GetChatReq struct {
	Subject string `json:"subject"`
}

// Chat is a conversation and its subject.
type Chat struct {
	Subject string     `json:"subject"`
	Turns   []ChatTurn `json:"turns"`
}

// ChatTurn is one message.
type ChatTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Quote   string `json:"quote,omitempty"`
}

// SaveChatRes is empty.
type SaveChatRes struct{}
