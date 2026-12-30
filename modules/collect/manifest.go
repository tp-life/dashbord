// 收藏模块能力与依赖清单，统一登记按版本核对的只读定位协议。
package collect

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/collect/contract"
)

// 清单和总线注册使用同一份能力说明，保证宿主展示的协议与运行时核对的权限一致。
var collectCapabilitySpecs = []module.CapabilitySpec{
	{ID: tutorPassage.ID, Title: "按次提供收藏划线给学习导师", Description: "仅限内置学习核对单条已选划线，须另行确认模型和发送范围", Effect: "read", Visibility: "compiled_only"},
	{ID: snapshotMarks.ID, Title: "核对收藏快照与划线", Description: "仅供内置学习按次查询有正文的快照或核对单条划线，不返回完整快照", Effect: "read", Visibility: "compiled_only"},
	{
		ID:              "collect.quick_save.v1",
		Title:           "完整写入收藏与网页快照",
		Description:     "支持链接/摘录/订阅文章幂等收藏、网页正文快照提取与图片本地化、格式化摘抄转 Markdown 及元数据补全",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "向收藏夹保存链接、摘抄或网页快照",
	},
	{
		ID:              "collect.lookup_sources.v1",
		Title:           "查询收藏夹去重与已收藏状态",
		Description:     "按跨模块确定性来源键、本地订阅文章 ID 或标准化 URL 批量查询已收藏条目 ID",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "查询链接或来源键是否已在收藏夹中",
	},
	{
		ID:              contract.GetCardV1.ID,
		Title:           "读取收藏条目渲染卡片",
		Description:     "按收藏 ID 返回标题、链接、备注与摘要供笔记静态发布或跨模块引用使用",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "按 ID 读取单条收藏摘要信息",
	},
	{
		ID:              "collect.search.v1",
		Title:           "检索与筛选收藏夹条目",
		Description:     "支持按关键词与语法（tag: / kind: / site: / source:）、置顶、归档、类型及标签分页查询收藏条目",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "检索与筛选收藏夹条目列表",
	},
	{
		ID:              contract.LocalFileV1.ID,
		Title:           "定位本机已缓存收藏媒体文件",
		Description:     "供阅读、书架与素材中心按 SHA-256 寻址本机收藏音视频或文档文件（仅限编译期模块）",
		Effect:          "read",
		Visibility:      "compiled_only",
		RequiredHostCap: "file_browser",
	},
	{
		ID:          contract.RSSSourcesV1.ID,
		Title:       "列出收藏的阅读文章来源（内部）",
		Description: "供阅读清理过期文章时保留已收藏的文章：返回未删除收藏的 rss:<文章 ID> 来源",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.GetItemV1.ID,
		Title:       "读取单条收藏元信息（内部）",
		Description: "供编译期同进程模块（阅读学媒体、书架与素材中心转存）按 ID 读取收藏的标题、链接、来源、元数据与文件信息（不含正文与快照）",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
}

var collectSlots = []module.SlotSpec{
	{
		ID:          "collect.item.actions",
		Title:       "收藏条目详情动作槽",
		Kind:        "action",
		Description: "在收藏详情与批量菜单中注入跨模块或自定义插件动作",
	},
}

// Manifest 无参数，返回本模块声明的能力和可选依赖。读取静态元数据不发起请求，无外部错误。
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "收藏",
		Description:     "链接、摘抄、视频、音频与文件收藏",
		Kind:            module.KindBuiltin,
		Group:           "knowledge",
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    collectCapabilitySpecs,
		Emits: []module.EventSpec{
			{Type: TypeCollectChanged, Title: "收藏变更", Description: "本机编辑或同步更新收藏后通知订阅方刷新"},
		},
		Slots: collectSlots,
		Consumes: []module.ConsumedCapability{
			{ID: capNotesCreateV1, Optional: true, Degradation: "无法直接将收藏条目保存为新笔记"},
			{ID: capNotesMetaV1, Optional: true, Degradation: "收藏条目不展示反向引用它的笔记标题"},
			{ID: capNotesScanContentV1, Optional: true, Degradation: "无法重建收藏在笔记中的内嵌引用索引"},
			{ID: readerArticleRefV1.ID, Optional: true, Degradation: "无法从阅读文章直接生成带出处的收藏条目"},
			{ID: readerFindArticleV1.ID, Optional: true, Degradation: "无法从收藏条目跳回对应的本机阅读文章"},
			{ID: readerStarredArticlesV1.ID, Optional: true, Degradation: "禁用一键迁入阅读星标文章"},
			{ID: readerClearLaterV1.ID, Optional: true, Degradation: "收藏稍后读文章后不自动移出稍后读"},
			{ID: readerExtractPageV1.ID, Optional: true, Degradation: "无法抓取网页并生成可读正文快照"},
			{ID: readerExtractHTMLV1.ID, Optional: true, Degradation: "浏览器扩展提交的网页 HTML 不做可读性提取"},
			{ID: readerHTMLToMarkdownV1.ID, Optional: true, Degradation: "HTML 摘抄降级为纯文本保存"},
			{ID: readerSanitizeHTMLV1.ID, Optional: true, Degradation: "无法净化扩展提取的 HTML 片段"},
			{ID: readerHTTPClientV1, Optional: true, Degradation: "链接元数据与快照图片抓取直连，不复用阅读代理分流"},
		},
		Subscribes: []string{eventNotesPurged, eventNotesRefsChanged},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭收藏条目 AI 摘要、自动标签与多条综合整理"},
			{Kind: "service", Name: "blob_channel", Optional: true, Degradation: "仅在本地保存收藏文件与图片快照，不进行多端加密文件同步"},
			{Kind: "capability", Name: "net.private", Optional: true, Degradation: "抓取链接元数据与网页快照时拦截内网地址以防 SSRF"},
		},
	}
}
