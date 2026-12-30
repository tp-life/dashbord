// 本模块独立声明所消费的版本化消息，按公开协议解码，忽略未使用的可选字段。
package books

import (
	"github.com/tp-life/workbench/broker"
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

// 书籍导入只消费文件名、标题和摘要，不接收收藏笔记或附加元数据。
type savedItem struct {
	Title      string `json:"title"`
	FileName   string `json:"file_name,omitempty"`
	FileSHA256 string `json:"file_sha256,omitempty"`
}

// 书籍伴读用独立主题读写本机对话，不经学习同步或模型授权。
type readerGetChatReq struct {
	Subject string `json:"subject"`
}
type readerChat struct {
	Subject string           `json:"subject"`
	Turns   []readerChatTurn `json:"turns"`
}
type readerChatTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Quote   string `json:"quote,omitempty"`
}

var readerGetChatV1 = broker.Cap[readerGetChatReq, readerChat]("rss.get_chat.v1")
var readerSaveChatV1 = broker.Cap[readerChat, struct{}]("rss.save_chat.v1")

const readerHTTPClientV1 = "rss.http_client.v1"
