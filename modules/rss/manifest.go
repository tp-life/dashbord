// 阅读划线等能力由清单与总线共用同一份声明。
package rss

import (
	"github.com/tp-life/workbench/module"

	bookscontract "dashbord/modules/books/contract"
	collectcontract "dashbord/modules/collect/contract"
	"dashbord/modules/rss/contract"
)

// rssCapabilitySpecs is the single source of truth for rss' backend capabilities.
// RegisterCapabilities, provideCollectBridge and provideChats bind handlers to these specs via
// Manifest().MustCapability(...) so each capability is declared once.
var rssCapabilitySpecs = []module.CapabilitySpec{
	{ID: tutorPassage.ID, Title: "按次提供文章划线给学习导师", Description: "仅限内置学习核对单条已选划线，须另行确认模型和发送范围", Effect: "read", Visibility: "compiled_only"},
	{ID: readingMark.ID, Title: "核对阅读划线", Description: "仅供内置学习按次选择标记、确认版本或预览单处摘录", Effect: "read", Visibility: "compiled_only"},
	{
		ID:              contract.ExtractPageV1.ID,
		Title:           "抓取网页并提取可读正文",
		Description:     "通过代理感知的阅读器抓取网页并净化提取主文章 HTML（供收藏快照与热点全文摘要复用）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "抓取网页并提取净化后的可读正文",
	},
	{
		ID:              contract.ExtractHTMLV1.ID,
		Title:           "从原始 HTML 提取可读正文",
		Description:     "对浏览器扩展捕获的页面 HTML 运行可读性提取与安全净化",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "解析 HTML 片段提取可读正文",
	},
	{
		ID:              contract.HTMLToMarkdownV1.ID,
		Title:           "净化 HTML 并转换为 Markdown",
		Description:     "补全相对链接、清洗危险标签并将 HTML 片段转换为干净的 Markdown",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "将 HTML 片段转换为 Markdown",
	},
	{
		ID:              contract.SanitizeHTMLV1.ID,
		Title:           "安全净化 HTML 阅读片段",
		Description:     "清洗 HTML 中的脚本与不安全属性并标准化图片懒加载地址",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "安全净化 HTML 片段",
	},
	{
		ID:              contract.ArticleMarkdownV1.ID,
		Title:           "导出阅读文章完整 Markdown",
		Description:     "按文章 ID 与指定版本（原文/译文/改写或视频 AI 章节摘要）导出带来源链接头的完整高质量 Markdown",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "按 ID 读取订阅文章并转换为完整 Markdown",
	},
	{
		ID:              contract.ListArticlesV1.ID,
		Title:           "查询订阅源与文章列表",
		Description:     "按订阅源、分组、视图（unread / starred / later / all）或搜索词分页读取文章摘要，可选附带订阅源目录",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "查询阅读器文章与订阅源列表",
	},
	{
		ID:          contract.HTTPClientV1,
		Title:       "获取代理路由感知的 HTTP 客户端",
		Description: "供编译期模块（收藏、书架）复用阅读器的域名分流与 proxyd 代理客户端",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.ArticleRefV1.ID,
		Title:       "读取阅读文章收藏信息（内部）",
		Description: "供收藏按文章 ID 读取标题、来源订阅、跨设备自然 ID 与正文，用于收藏文章或摘抄",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.FindArticleV1.ID,
		Title:       "按跨设备自然 ID 查找本机文章（内部）",
		Description: "供收藏把「阅读」来源的收藏条目定位回本机文章",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.StarredArticlesV1.ID,
		Title:       "列出阅读星标文章（内部）",
		Description: "供收藏一次性把阅读星标文章及其星标快照迁入收藏",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.ClearLaterV1.ID,
		Title:       "移出稍后读（内部）",
		Description: "收藏「稍后读」文章后把它移出阅读的稍后读列表",
		Effect:      "write",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.GetChatV1.ID,
		Title:       "读取伴读对话",
		Description: "按主题读取本机保存的 AI 伴读对话（书架、文章共用，仅本机）",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
	{
		ID:          contract.SaveChatV1.ID,
		Title:       "保存伴读对话",
		Description: "按主题覆盖本机保存的 AI 伴读对话，空对话即删除（仅本机，不同步）",
		Effect:      "write",
		Visibility:  "compiled_only",
	},
}

var rssSlots = []module.SlotSpec{
	{ID: contract.SlotArticleActions, Title: "阅读器文章顶栏动作槽", Kind: "action", Description: "在文章阅读器顶部工具栏注入跨模块或自定义插件动作"},
	{ID: contract.SlotArticleInspector, Title: "阅读器右侧伴读卡片槽", Kind: "card", Description: "在文章阅读器宽屏侧栏注入受 Shadow DOM 隔离的上下文辅助卡片"},
}

// Manifest 无参数，返回当前模块的能力及可选依赖，不读取原件，无错误。
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "阅读",
		Description:     "RSS 订阅、乔木精选、视频/播客精读、伴读与划线高亮",
		Kind:            module.KindBuiltin,
		Group:           "knowledge",
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    rssCapabilitySpecs,
		Slots:           rssSlots,
		Consumes: []module.ConsumedCapability{
			{ID: capNotesCreateV1, Optional: true, Degradation: "文章无法直接一键导出为新笔记"},
			{ID: collectcontract.GetItemV1.ID, Optional: true, Degradation: "无法从收藏条目直接打开精读视频"},
			{ID: collectcontract.LocalFileV1.ID, Optional: true, Degradation: "无法直接读取收藏中的本地音视频文件"},
			{ID: collectcontract.RSSSourcesV1.ID, Optional: true, Degradation: "自动清理旧文章时不豁免已收藏来源"},
			{ID: bookscontract.HighlightsV1.ID, Optional: true, Degradation: "划线汇总视图不合并本地书籍划线"},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭文章摘要、双语翻译、精读伴读与 AI 章节分析"},
			{Kind: "service", Name: "ai.asr", Optional: true, Degradation: "关闭视频与播客本地音频转写字幕功能"},
			{Kind: "service", Name: "tokens", Optional: true, Degradation: "外部入站推送接口不校验作用域 API Token"},
			{Kind: "service", Name: "proxy", Optional: true, Degradation: "订阅抓取与全文提取直连，不经代理分流"},
			{Kind: "capability", Name: "net.private", Optional: true, Degradation: "抓取订阅源与网页正文时拦截内网地址以防 SSRF"},
		},
	}
}
