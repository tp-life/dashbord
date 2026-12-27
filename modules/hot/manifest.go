package hot

import (
	"github.com/tp-life/workbench/module"

	notescontract "dashbord/modules/notes/contract"
	rsscontract "dashbord/modules/rss/contract"
	schedulecontract "dashbord/modules/schedule/contract"
)

// hotCapabilitySpecs is the single source of truth for hot's backend capabilities.
// RegisterCapabilities references these specs via Manifest().MustCapability(...) so each
// capability is declared once and reported identically by GET /api/modules and Broker.
var hotCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:              "hot.clusters.v1",
		Title:           "查询多平台热点聚合榜",
		Description:     "按分类（tech / general）、上升趋势、关键词命中或未读状态读取跨平台热点聚类列表",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取多平台热点聚类与趋势排行",
	},
	{
		ID:              "hot.to_note.v1",
		Title:           "将热点话题存为结构化笔记",
		Description:     "按聚类 ID（自动补全已缓存的 AI 解读与社区讨论总结）或显式字段保存为结构化 Markdown 笔记",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "将热点聚类及 AI 解读保存为笔记",
	},
}

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "热点",
		Description:     "多平台热榜、趋势与 AI 解读",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    hotCapabilitySpecs,
		Consumes: []module.ConsumedCapability{
			{ID: notescontract.CreateV1.ID, Optional: true, Degradation: "禁用将热点话题及 AI 解读一键存为笔记"},
			{ID: schedulecontract.CreateTodoV1.ID, Optional: true, Degradation: "禁用将热点话题加入日程稍后读待办"},
			{ID: rsscontract.ExtractPageV1.ID, Optional: true, Degradation: "AI 解读不抓取热点链接网页正文，仅基于标题与摘要分析"},
			{ID: rsscontract.HTMLToMarkdownV1.ID, Optional: true, Degradation: "无法将抓取的热点正文转换为 Markdown 供 AI 阅读"},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭热点「为什么火」与社区讨论 AI 总结"},
			{Kind: "service", Name: "proxy", Optional: true, Degradation: "海外热榜源（如 HN / Reddit）直连抓取，不经代理分流"},
		},
	}
}
