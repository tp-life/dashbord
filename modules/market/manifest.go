package market

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/market/contract"
	notescontract "dashbord/modules/notes/contract"
	rsscontract "dashbord/modules/rss/contract"
	schedulecontract "dashbord/modules/schedule/contract"
)

// marketCapabilitySpecs is the single source of truth for market's backend capabilities.
// RegisterCapabilities references these specs via Manifest().MustCapability(...) so each
// capability is declared once and reported identically by GET /api/modules and Broker.
var marketCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:              contract.NoteSnapshotV1.ID,
		Title:           "获取标的实时报价与趋势快照",
		Description:     "按市场代码与周期返回最新价格、涨跌幅与分时/K 线序列（供笔记嵌入卡片与分析扩展使用）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "查询股票与加密资产实时行情快照",
	},
	{
		ID:              "market.watchlist.v1",
		Title:           "读取自选标的观察列表",
		Description:     "按市场板块（cn / hk / us / crypto 或全部）返回用户自选标的代码与排序列表",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取自选股票与加密资产列表",
	},
}

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "行情",
		Description:     "A 股、港股、美股与加密货币行情",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    marketCapabilitySpecs,
		Emits: []module.EventSpec{
			{Type: TypeMarketAlert, Title: "行情价格提醒触发", Description: "监控标的触发价格上下限或涨跌幅提醒时发出"},
		},
		Consumes: []module.ConsumedCapability{
			{ID: notescontract.CreateV1.ID, Optional: true, Degradation: "禁用在行情详情中新建关联笔记"},
			{ID: notescontract.AppendV1.ID, Optional: true, Degradation: "禁用向关联笔记追加行情记录"},
			{ID: notescontract.SearchV1.ID, Optional: true, Degradation: "禁用按关键词搜索可关联的笔记"},
			{ID: notescontract.MetaV1.ID, Optional: true, Degradation: "标的详情不显示已关联笔记的标题"},
			{ID: rsscontract.ListArticlesV1.ID, Optional: true, Degradation: "标的资讯页不聚合阅读模块的相关文章"},
		},
		ContributesExtensions: []module.ExtensionContribution{
			{PointID: schedulecontract.CalendarItemsV1.ID, Description: "向日程日历贡献自选 A 股除权除息、财报等公司事件", Optional: true},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭标的 AI 解读功能"},
			{Kind: "service", Name: "proxy", Optional: true, Degradation: "加密货币交易所请求直连，不经代理分流"},
		},
	}
}
