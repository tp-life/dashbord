package practice

import (
	"github.com/tp-life/workbench/module"

	codelabcontract "dashbord/modules/codelab/contract"
	notescontract "dashbord/modules/notes/contract"
	"dashbord/modules/practice/contract"
	schedulecontract "dashbord/modules/schedule/contract"
)

// practiceCapabilitySpecs is the single source of truth for practice's backend capabilities.
// RegisterCapabilities and provideContracts bind handlers via Manifest().MustCapability(...)
// so each capability is declared once and reported identically by GET /api/modules and Broker.
var practiceCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:              "practice.today.v1",
		Title:           "获取今日算法与知识卡复习计划",
		Description:     "返回多端确定性的今日题目清单、待复习算法题数、待复习 SM-2 卡片数与连续打卡天数",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取今日学习与间隔重复复习计划",
	},
	{
		ID:              "practice.create_card.v1",
		Title:           "新建间隔重复知识卡片",
		Description:     "向指定牌组新增问答或填空知识卡（禁止覆盖既有卡片 ID），支持记录跨模块来源引用",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "向知识牌组新建复习卡片",
	},
	{
		ID:              contract.DueSummaryV1.ID,
		Title:           "今日待学习与待复习摘要",
		Description:     "供今日规划读取当天未完成的题目、到期复习的题目（最多 5 道）与剩余待复习卡片数",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取今日待学习与待复习摘要",
	},
	{
		ID:              contract.ResolveProblemsV1.ID,
		Title:           "解析题目引用",
		Description:     "按 slug 批量查询题目信息，或从待办与今日规划文本中识别提及的一道或多道题目及今日完成状态",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "解析学习题目引用",
	},
}

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "学习",
		Description:     "算法刷题、本地 Go 运行器、SM-2 知识卡片复习与模拟面试",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Icon:            "GraduationCap",
		Group:           "learning",
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    practiceCapabilitySpecs,
		Consumes: []module.ConsumedCapability{
			{ID: notescontract.CreateV1.ID, Optional: true, Degradation: "禁用将题解、知识卡或面试复盘保存为笔记"},
			{ID: codelabcontract.ActivityV1.ID, Optional: true, Degradation: "学习打卡与热力图不计入源码阅读完成步骤"},
		},
		ContributesExtensions: []module.ExtensionContribution{
			{PointID: schedulecontract.CalendarItemsV1.ID, Description: "向日程日历贡献今日学习计划与待复习题目", Optional: true},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭 AI 题解辅导、知识卡片生成与模拟面试"},
			{Kind: "capability", Name: capCodeRunner, Optional: true, Degradation: "服务端无代码执行权限时禁用本地 Go 代码运行器"},
		},
	}
}
