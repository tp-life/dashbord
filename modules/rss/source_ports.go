// 本模块独立声明所消费的版本化消息，按公开协议解码，忽略未使用的可选字段。
package rss

import (
	"github.com/tp-life/workbench/broker"
	"time"
)

// 收藏文件的元信息与本地可用性分开查询。路径只在本次获准读取中使用，不写入便携消息。
type savedGetItemReq struct {
	ID string `json:"id"`
}
type savedLocalFileReq struct {
	SHA string `json:"sha"`
}

var savedGetItemV1 = broker.Cap[savedGetItemReq, struct {
	Found bool       `json:"found"`
	Item  *savedItem `json:"item,omitempty"`
}]("collect.get_item.v1")
var savedLocalFileV1 = broker.Cap[savedLocalFileReq, struct {
	Path  string `json:"path"`
	Found bool   `json:"found"`
}]("collect.local_file.v1")

// 音视频学习只读取媒体定位需要的字段。收藏有效来源的清单用于文章清理时的保留判断。
type savedItem struct {
	ID         string         `json:"id"`
	URL        string         `json:"url"`
	Title      string         `json:"title"`
	Meta       map[string]any `json:"meta"`
	FileName   string         `json:"file_name,omitempty"`
	FileSHA256 string         `json:"file_sha256,omitempty"`
	FileMIME   string         `json:"file_mime,omitempty"`
}
type savedRSSSourcesReq struct{}

var savedRSSSourcesV1 = broker.Cap[savedRSSSourcesReq, struct {
	Sources []string `json:"sources"`
}]("collect.rss_sources.v1")

// 划线回顾只需要定位、原句、批注及时间。书籍内容和文件位置均不在请求范围内。
type shelfHighlightsReq struct {
	Color string `json:"color,omitempty"`
	Query string `json:"query,omitempty"`
	Limit int    `json:"limit,omitempty"`
}
type shelfMark struct {
	ID        string    `json:"id"`
	BookID    string    `json:"book_id"`
	BookTitle string    `json:"book_title"`
	Chapter   string    `json:"chapter,omitempty"`
	Locator   string    `json:"locator,omitempty"`
	Exact     string    `json:"exact"`
	Note      string    `json:"note"`
	Color     string    `json:"color"`
	CreatedAt time.Time `json:"created_at"`
}

var shelfHighlightsV1 = broker.Cap[shelfHighlightsReq, struct {
	Highlights []shelfMark `json:"highlights"`
}]("books.highlights.v1")
