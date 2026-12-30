// 学习模块对宿主声明能力、插槽与权限，供注册和文档生成共用。
package practice

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/practice/contract"
)

// practiceCapabilitySpecs is the single source of truth for practice's backend capabilities.
// RegisterCapabilities and provideContracts bind handlers via Manifest().MustCapability(...)
// so each capability is declared once and reported identically by GET /api/modules and Broker.
var practiceCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:              "practice.today.v1",
		Title:           "获取今日算法与知识卡复习计划",
		Description:     "返回多端确定性的今日题目清单、待复习算法题数、待复习卡片数与连续打卡天数",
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

// Manifest 无参数，返回本模块可选协议及不可用时的降级行为，无外部错误。
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "学习",
		Description:     "算法刷题、多语言编程实验室、多策略知识卡片复习与模拟面试",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Icon:            "GraduationCap",
		Group:           "learning",
		Enabled:         true,
		State:           "ok",
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    practiceCapabilitySpecs,
		Subscribes:      append([]string(nil), passageEvents...),
		Consumes: []module.ConsumedCapability{
			{ID: previewStudySlot, Optional: true, Degradation: "仅在学习内安排任务，停用日程空档预览"},
			{ID: reserveStudySlot, Optional: true, Degradation: "保留学习计划，无法确认日程时间块"},
			{ID: capNotesCreateV1, Optional: true, Degradation: "禁用将题解、知识卡或面试复盘保存为笔记"},
			{ID: bookPassage.ID, Optional: true, Degradation: "可手写导师问题，不读取书籍划线"},
			{ID: articlePassage.ID, Optional: true, Degradation: "可手写导师问题，不读取文章划线"},
			{ID: savedPassage.ID, Optional: true, Degradation: "可手写导师问题，不读取收藏划线"},
			{ID: bookMarks.ID, Optional: true, Degradation: "保留书籍引用，暂停核对书签和划线"},
			{ID: collectMarks.ID, Optional: true, Degradation: "保留收藏引用，暂停核对网页快照和划线"},
			{ID: articleMarks.ID, Optional: true, Degradation: "保留文章引用，暂停核对阅读划线"},
			{ID: cacheProjects.ID, Optional: true, Degradation: "保留实战和既有项目标识，暂停新增关联"},
			{ID: cacheTasks.ID, Optional: true, Degradation: "保留独立验收，无法对照实际项目需求"},
			{ID: sourceTrace.ID, Optional: true, Degradation: "保留研究任务和独立复述，暂停版本和调用路径核对"},
			{ID: sourceActivity.ID, Optional: true, Degradation: "学习打卡与热力图不计入源码阅读完成步骤"},
		},
		ContributesExtensions: []module.ExtensionContribution{
			{PointID: extScheduleCalendarItemsV1, Description: "向日程日历贡献今日学习计划与待复习题目", Optional: true},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai.asr", Optional: true, Degradation: "关闭音频选段转写，保留本地字幕载入和校对"},
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭 AI 题解辅导、知识卡片生成与模拟面试"},
			{Kind: "capability", Name: capCodeRunner, Optional: true, Degradation: "无代码执行权限时禁用题库与实验室运行，保留编辑和版本回看"},
		},
	}
}
