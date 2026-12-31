// 日程清单声明公开事件与可选能力，业务数据仍由日程模块维护。
package schedule

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/schedule/contract"
)

// scheduleCapabilitySpecs is the single source of truth for schedule's backend capabilities.
// RegisterCapabilities binds handlers to these specs via Manifest().MustCapability(...) so each
// capability is declared once and reported identically by GET /api/modules and Broker.
var scheduleCapabilitySpecs = []module.CapabilitySpec{
	{ID: previewBatch, Title: "预览任务今日空档", Description: "读取当前来源的安排和今日可用时间", Effect: "read", Visibility: "compiled_only", PermissionLabel: "预览任务今日空档"},
	{ID: planBatch, Title: "批量确认今日安排", Description: "复核任务约束后一次保存多个时间块", Effect: "write", Visibility: "compiled_only", PermissionLabel: "批量确认今日安排"},
	{ID: pendingRefs, Title: "核对未开始的安排", Description: "只读取本来源未来计划的引用和版本", Effect: "read", Visibility: "compiled_only", PermissionLabel: "核对未开始的安排"},
	{ID: releaseRefs, Title: "释放已结束任务的占用", Description: "保留历史，仅释放版本相符的未来时间块", Effect: "write", Visibility: "compiled_only", PermissionLabel: "释放已结束任务的占用"},
	{ID: previewRefV1, Title: "预览外部任务空档", Description: "只返回可选的起止时间或原任务已占用的时段", Effect: "read", Visibility: "compiled_only", PermissionLabel: "查看可用于安排任务的空档"},
	{ID: planRefV1, Title: "确认外部任务时间块", Description: "复核可用性并按来源与任务标识幂等创建执行时间块", Effect: "write", Visibility: "compiled_only", PermissionLabel: "安排已确认任务的执行时间块"},
	{ID: referenceLookupV1, Title: "查询日程与待办关联", Description: "仅按指定标识向内置反向引用索引返回日程与待办的可见名称和关联标识", Effect: "read", Visibility: "compiled_only", PermissionLabel: "读取日程与待办关联摘要"},
	{
		ID:              contract.OccurrencesV1.ID,
		Title:           "查询时间区间日程展开项",
		Description:     "展开指定起止时间内的日程、重复事件与待办（支持笔记日历视图与跨模块联动）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取指定时间区间的日程安排",
	},
	{
		ID:              contract.NextOccurrenceV1.ID,
		Title:           "查询单个日程的最近一次发生时间",
		Description:     "按事件 ID 查询当前或下一次发生的日程摘要（用于笔记内嵌日程卡片渲染）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "按 ID 读取单条日程时间摘要",
	},
	{
		ID:              "schedule.upcoming.v1",
		Title:           "获取未来 N 天近期日程摘要",
		Description:     "返回未来 1–30 天内未完成的近期日程列表（默认 7 天）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取近期日程安排摘要",
	},
	{
		ID:              "schedule.create_event.v1",
		Title:           "创建日程事件",
		Description:     "新增单次或重复日程事件，自动执行过去日期防误写校验并通知日历与到点提醒刷新",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "新建日历日程事件",
	},
	{
		ID:              "schedule.list_todos.v1",
		Title:           "查询 GTD 待办列表与智能视图统计",
		Description:     "按智能视图（inbox / today / upcoming / overdue / all）、清单、项目、标签或关键词查询待办与统计计数",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取 GTD 待办列表与智能视图计数",
	},
	{
		ID:              contract.CreateTodoV1.ID,
		Title:           "创建 GTD 待办事项",
		Description:     "写入待办事项（支持截止日期、优先级、清单、项目关联、重复周期与提醒），自动触发待办与日历刷新",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "新建 GTD 待办事项",
	},
	{
		ID:              "schedule.toggle_todo.v1",
		Title:           "切换待办完成状态",
		Description:     "完成或重新打开指定待办事项，自动处理重复待办下一周期的推进与回收",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "勾选完成或重新打开待办事项",
	},
}

var scheduleSlots = []module.SlotSpec{
	{ID: "schedule.toolbar.actions", Title: "日程工具栏扩展动作", Kind: "action", Description: "在日程与待办顶部工具栏注入快捷动作"},
	{ID: "schedule.todo.item.actions", Title: "待办条目扩展菜单", Kind: "action", Description: "对单条 GTD 待办执行自定义操作"},
}

// Manifest 无参数，返回日程提供的能力、插槽及可选依赖，声明兼容的周报协议，无异常。
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion:  2,
		ID:               m.ID(),
		Title:            "日程",
		Description:      "日历日程、重复规则与法定节假日调休、GTD 待办清单、远短期目标及今日聚焦规划",
		Version:          "1.0.0",
		Kind:             module.KindBuiltin,
		Icon:             "calendar",
		Group:            "productivity",
		Enabled:          true,
		State:            "ok",
		MobileReady:      true,
		ActivationEvents: []string{"onStartup"},
		Emits: []module.EventSpec{
			{Type: contract.EventReminder, Title: "日程提醒到期"},
			{Type: EventTypeScheduleChanged, Title: "日程数据变更", Description: "日程编辑或同步合入后通知订阅方按授权重新读取"},
		},
		Subscribes: []string{eventNotesPurged, eventNotesDigestsChanged, eventProjectsDeleted},
		Page: &module.PageSpec{
			Title: "日程",
			Icon:  "calendar",
			Sub:   "今日 · 日历 · 待办 · 目标",
			Group: "效率",
		},
		HomeBlocks:      m.HomeBlocks(),
		Capabilities:    scheduleCapabilitySpecs,
		ExtensionPoints: calendarPointSpecs(),
		Slots:           scheduleSlots,
		Consumes: []module.ConsumedCapability{
			{ID: "projects.list.v1", Optional: true, Degradation: "今日规划与待办视图不显示关联项目名称"},
			{ID: "projects.get.v1", Optional: true, Degradation: "无法读取关联项目里程碑与概览"},
			{ID: "projects.list_tasks.v1", Optional: true, Degradation: "今日规划与日程视图不汇总项目看板任务"},
			{ID: "projects.get_task.v1", Optional: true, Degradation: "无法读取单个项目看板任务详情"},
			{ID: "projects.create_task.v1", Optional: true, Degradation: "禁用待办转入项目看板功能"},
			{ID: "projects.update_task.v1", Optional: true, Degradation: "无法在日程视图中直接更新项目任务状态"},
			{ID: "notes.search.v1", Optional: true, Degradation: "日程关联笔记检索不可用"},
			{ID: "notes.list.v1", Optional: true, Degradation: "今日规划 AI 记忆不读取笔记目录"},
			{ID: "notes.get_markdown.v1", Optional: true, Degradation: "今日规划 AI 记忆不读取笔记正文"},
			{ID: "notes.decrypt_lock.v1", Optional: true, Degradation: "今日规划 AI 记忆跳过加锁笔记"},
			{ID: capNotesListDigestsV1, Optional: true, Degradation: "笔记摘要能力未启用时回退到空摘要"},
			{ID: capNotesUpsertDigestV1, Optional: true, Degradation: "笔记摘要写入能力未启用时跳过跨模块写入"},
			{ID: capNotesDeleteDigestsV1, Optional: true, Degradation: "笔记摘要删除能力未启用时跳过跨模块清理"},
			{ID: "notes.create.v1", Optional: true, Degradation: "禁用从日程快速新建关联笔记"},
			{ID: "ai.chat.v1", Optional: true, Degradation: "今日规划降级为直接调用宿主 AI 服务"},
			{ID: "practice.due_summary.v1", Optional: true, Degradation: "今日规划不汇总待复习题目与记忆卡片"},
			{ID: "practice.resolve_problems.v1", Optional: true, Degradation: "规划目标不关联刷题进度"},
			{ID: "codelab.repos.v1", Optional: true, Degradation: "今日规划不参考源码阅读仓库"},
			{ID: "collect.search.v1", Optional: true, Degradation: "今日规划不参考收藏夹条目"},
			{ID: "rss.list_articles.v1", Optional: true, Degradation: "今日规划不参考未读/稍后读文章"},
			{ID: "github.inbox_summary.v1", Optional: true, Degradation: "今日规划不参考 GitHub 待审 PR 与动态"},
			{ID: "books.list.v1", Optional: true, Degradation: "今日规划不参考在读书籍进度"},
			{ID: capWeeklyLatest, Optional: true, Degradation: "今日规划降级到旧版周报能力"},
			{ID: capWorkspaceWeeklyLatest, Optional: true, Degradation: "旧宿主缺少周报时不参考下周建议"},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭每日 AI 聚焦规划、自动拆解与个人日常画像生成"},
		},
	}
}
