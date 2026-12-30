// 本模块独立声明所消费的版本化消息，按公开协议解码，忽略未使用的可选字段。
package hot

import (
	"github.com/tp-life/workbench/broker"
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
