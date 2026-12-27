package projects

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/hostkit/hostcaps"
	notescontract "dashbord/modules/notes/contract"
	"dashbord/modules/projects/contract"
	schedulecontract "dashbord/modules/schedule/contract"
)

// projectsCapabilitySpecs is the single source of truth for projects' backend capabilities.
// RegisterCapabilities and provideLocalRefs bind handlers via Manifest().MustCapability(...) so
// each capability is declared once and reported identically by GET /api/modules and Broker.
var projectsCapabilitySpecs = []module.CapabilitySpec{
	{
		ID:              "projects.list.v1",
		Title:           "查询受管项目目录摘要",
		Description:     "按关键词检索非归档项目的名称、类型、远端仓库标识与当前分支状态（不含凭据与本机绝对路径敏感细节）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取项目列表与分支状态摘要",
	},
	{
		ID:              "projects.get.v1",
		Title:           "读取单个项目概览与计划统计",
		Description:     "按项目 ID 返回脱敏后的仓库状态、关联笔记、常用链接以及里程碑与看板任务统计（不含凭据与私钥）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "按 ID 读取项目概览与任务里程碑统计",
	},
	{
		ID:              "projects.list_tasks.v1",
		Title:           "查询项目看板任务列表",
		Description:     "按项目、状态（open / done / all）、里程碑、优先级、逾期标记或关键词查询任务列表",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取项目看板任务与里程碑关联",
	},
	{
		ID:              "projects.get_task.v1",
		Title:           "按 ID 读取单条项目看板任务",
		Description:     "按任务 ID 返回看板任务详情及其所属项目名称与里程碑标题",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "按 ID 读取项目看板任务详情",
	},
	{
		ID:              "projects.create_task.v1",
		Title:           "新建项目看板任务",
		Description:     "向指定项目写入带自动编号（#N）的看板任务，同步刷新项目看板与日历视图",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "在指定项目下创建看板任务",
	},
	{
		ID:              "projects.update_task.v1",
		Title:           "更新项目看板任务或流转状态",
		Description:     "更新已有项目看板任务的标题、描述、状态、优先级、里程碑或截止时间（支持仅传 status 的快捷流转）",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "修改项目看板任务或变更任务状态",
	},
	{
		ID:          contract.LocalRefsV1.ID,
		Title:       "列出项目本机目录（内部）",
		Description: "供编译期同进程模块（如源码阅读导入本地项目）读取项目名称与本机工作目录；本机路径不出进程",
		Effect:      "read",
		Visibility:  "compiled_only",
	},
}

var projectsSlots = []module.SlotSpec{
	{
		ID:          "projects.detail.actions",
		Title:       "项目详情页扩展操作",
		Kind:        "action",
		Description: "在项目概览顶部工具栏注入跨模块动作（如关联笔记、触发巡检或外部连接器动作）",
	},
}

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "项目",
		Description:     "本地 Git 代码仓库、GitHub/GitLab/Gitea 平台集成、脚本任务、里程碑与计划看板",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Icon:            "FolderGit2",
		Group:           "dev",
		Enabled:         true,
		State:           "ok",
		Emits: []module.EventSpec{
			{Type: contract.EventDeleted, Title: "项目已删除", Description: "本机删除或远端墓碑删除项目后发出（payload: project_id, from_sync），部署 / 本机服务 / 日程据此清理或解除关联"},
		},
		Page: &module.PageSpec{
			Title: "项目",
			Icon:  "FolderGit2",
			Sub:   "代码仓库、计划与脚本",
			Group: "dev",
		},
		HomeBlocks:   m.HomeBlocks(),
		Capabilities: projectsCapabilitySpecs,
		Slots:        projectsSlots,
		ContributesExtensions: []module.ExtensionContribution{
			{PointID: schedulecontract.CalendarItemsV1.ID, Description: "向日程日历提供带截止日期的项目任务与里程碑", Optional: true},
			{PointID: schedulecontract.CalendarRemindedV1.ID, Description: "记录项目任务与里程碑已发送的提醒状态", Optional: true},
		},
		Consumes: []module.ConsumedCapability{
			{ID: notescontract.ListV1.ID, Optional: true, Degradation: "项目详情页不展示关联笔记树"},
			{ID: hostcaps.DetectProjectV1, Optional: true, Degradation: "导入本地目录时不自动识别构建与部署类型"},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭 AI 提交信息生成、项目 README 与变更分析功能"},
			{Kind: "service", Name: "proxy", Optional: true, Degradation: "GitHub/Git 平台 API 与仓库克隆直连，不经代理分流"},
		},
	}
}
