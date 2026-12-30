// 本模块独立声明所消费的版本化消息，按公开协议解码，忽略未使用的可选字段。
package collect

import (
	"github.com/tp-life/workbench/broker"
	"time"
)

// 提取和转换分开声明，避免网页正文被当作可直接展示的净化结果。
type readerPageReq struct {
	URL  string `json:"url"`
	HTML string `json:"html,omitempty"`
}
type readerHTML struct {
	HTML string `json:"html"`
}

var readerExtractPageV1 = broker.Cap[readerPageReq, readerHTML]("rss.extract_page.v1")
var readerHTMLToMarkdownV1 = broker.Cap[readerPageReq, struct {
	Markdown string `json:"markdown"`
}]("rss.html_to_markdown.v1")

var readerExtractHTMLV1 = broker.Cap[readerPageReq, readerHTML]("rss.extract_html.v1")
var readerSanitizeHTMLV1 = broker.Cap[readerPageReq, readerHTML]("rss.sanitize_html.v1")

const readerHTTPClientV1 = "rss.http_client.v1"

// ReadingArticle 表示收藏所需的来源摘要。按订阅源和文章自然键派生引用，不依赖其他设备上的本地编号。
type ReadingArticle struct {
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
	Image       string     `json:"image,omitempty"`
	Audio       string     `json:"audio,omitempty"`
	MediaKind   string     `json:"media_kind,omitempty"`
	VideoID     string     `json:"video_id,omitempty"`
	DurationS   int        `json:"duration_s,omitempty"`
	Summary     string     `json:"summary"`
	CreatedAt   time.Time  `json:"created_at"`
	Body        string     `json:"body,omitempty"`
}

// ReadingStar 只用于一次性迁入，允许原文快照缺失。查询普通收藏来源时不携带正文。
type ReadingStar struct {
	Article  ReadingArticle `json:"article"`
	Snapshot string         `json:"snapshot,omitempty"`
}
type readerStarredArticlesReq struct{}
type readerStarredArticlesRes struct {
	Articles []ReadingStar `json:"articles"`
}
type readerArticleRefReq struct {
	ID          string `json:"id"`
	IncludeBody bool   `json:"include_body,omitempty"`
}
type readerArticleRefRes struct {
	Found   bool            `json:"found"`
	Article *ReadingArticle `json:"article,omitempty"`
}
type readerFindArticleReq struct {
	SyncID string `json:"sync_id"`
	URL    string `json:"url,omitempty"`
	Title  string `json:"title,omitempty"`
}
type readerFindArticleRes struct {
	Found bool   `json:"found"`
	ID    string `json:"id,omitempty"`
}
type readerClearLaterReq struct {
	ID string `json:"id"`
}

var readerArticleRefV1 = broker.Cap[readerArticleRefReq, readerArticleRefRes]("rss.article_ref.v1")
var readerFindArticleV1 = broker.Cap[readerFindArticleReq, readerFindArticleRes]("rss.find_article.v1")
var readerStarredArticlesV1 = broker.Cap[readerStarredArticlesReq, readerStarredArticlesRes]("rss.starred_articles.v1")
var readerClearLaterV1 = broker.Cap[readerClearLaterReq, struct{}]("rss.clear_later.v1")
