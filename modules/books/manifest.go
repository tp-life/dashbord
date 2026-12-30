// 书籍书签与划线等能力由清单与总线共用同一份声明。
package books

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/books/contract"
	collectcontract "dashbord/modules/collect/contract"
	rsscontract "dashbord/modules/rss/contract"
)

// booksCapabilitySpecs is the single source of truth for books' backend capabilities.
// RegisterCapabilities and provideHighlights bind handlers via Manifest().MustCapability(...) so
// each capability is declared once and reported identically by GET /api/modules and Broker.
var booksCapabilitySpecs = []module.CapabilitySpec{
	{ID: tutorPassage.ID, Title: "按次提供书籍划线给学习导师", Description: "仅限内置学习核对单条已选划线，须另行确认模型和发送范围", Effect: "read", Visibility: "compiled_only"},
	{ID: readingMark.ID, Title: "核对书籍书签与划线", Description: "仅供内置学习按次选择标记、确认版本或预览单处摘录", Effect: "read", Visibility: "compiled_only"},
	{
		ID:              "books.list.v1",
		Title:           "查询书架书籍与阅读时长",
		Description:     "按阅读状态、关键词或标签检索书架电子书元数据、本机/云端文件状态与累计阅读秒数（隐藏本机绝对路径）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取书架书籍目录与阅读进度",
	},
	{
		ID:              "books.export_annotations.v1",
		Title:           "导出书籍划线与批注 Markdown",
		Description:     "按书籍 ID 与可选高亮颜色过滤，导出按章节聚合的完整读书笔记 Markdown",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "按书籍 ID 导出划线高亮与读书批注",
	},
	{
		ID:              contract.HighlightsV1.ID,
		Title:           "列出书架划线",
		Description:     "按颜色或关键词（划线原文、批注、书名）列出书中的划线，最新在前，供阅读的划线回顾使用",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取书架中的划线与批注",
	},
}

// Manifest 无参数，返回当前模块的能力及可选依赖，不读取原件，无错误。
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "书架",
		Description:     "本地 EPUB/PDF 电子书阅读、多端进度与划线笔记",
		Kind:            module.KindBuiltin,
		Group:           "knowledge",
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    booksCapabilitySpecs,
		Consumes: []module.ConsumedCapability{
			{ID: capNotesCreateV1, Optional: true, Degradation: "禁用将读书划线与批注一键导出为新笔记"},
			{ID: collectcontract.GetItemV1.ID, Optional: true, Degradation: "无法从收藏条目直接导入电子书"},
			{ID: collectcontract.LocalFileV1.ID, Optional: true, Degradation: "无法读取收藏中缓存的本地电子书文件"},
			{ID: rsscontract.GetChatV1.ID, Optional: true, Degradation: "无法读取保存的书籍 AI 伴读对话历史"},
			{ID: rsscontract.SaveChatV1.ID, Optional: true, Degradation: "无法保存书籍 AI 伴读对话历史"},
			{ID: rsscontract.HTTPClientV1, Optional: true, Degradation: "通过 URL 导入电子书时直连，不复用阅读代理分流"},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭书籍 AI 伴读对话与章节摘要功能"},
			{Kind: "service", Name: "blob_channel", Optional: true, Degradation: "仅在本地保存电子书文件，不进行多端加密书库同步"},
			{Kind: "capability", Name: "net.private", Optional: true, Degradation: "通过 URL 导入电子书时拦截内网地址以防 SSRF"},
		},
	}
}
