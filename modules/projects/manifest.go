// 项目模块清单声明项目提供的协议及各项外部能力缺席时的处理方式。
package projects

import (
	"github.com/tp-life/workbench/module"

	"dashbord/modules/projects/contract"
)

// projectsCapabilitySpecs 统一声明项目能力。注册时从清单取得相同的规格，避免宿主展示与实际授权不一致。
var projectsCapabilitySpecs = []module.CapabilitySpec{
	{ID: tutorExcerptID, Title: "按次读取项目名称与说明选段", Description: "限内置学习模块按本人指定的起始行读取至多五百字脱敏内容并复核版本", Effect: "read", Visibility: "compiled_only", PermissionLabel: "本次讲解所选项目名称与说明"},
	{ID: localBindingV1, Title: "核对本机服务关联", Description: "仅返回指定项目能否建立新的服务关联，不读取私有配置", Effect: "read", Visibility: "compiled_only", PermissionLabel: "核对本机服务关联的项目"},
	{ID: projectNamesV1, Title: "按标识解析项目名称", Description: "仅供素材模块解析关联项目名称，不返回本机路径或账号", Effect: "read", Visibility: "compiled_only", PermissionLabel: "读取素材关联的项目名称"},
	{ID: deploymentCIV1, Title: "核对发布归档的 CI 运行", Description: "仅供部署执行器按项目和运行号核实完整提交及平台产物摘要", Effect: "read", Visibility: "compiled_only", PermissionLabel: "核对单次发布的 CI 运行"},
	{ID: "projects.deployment.v1", Title: "读取发布所需项目配置", Description: "仅供部署执行器按标识读取单项发布配置、批量展示摘要或统计可部署项目数量", Effect: "read", Visibility: "compiled_only", PermissionLabel: "读取单项发布配置与项目展示摘要"},
	{ID: decisionTasksV1, Title: "核对决策关联任务", Description: "仅供内置笔记核对主目录绑定和已指定的任务，返回当前摘要及版本", Effect: "read", Visibility: "compiled_only"},
	{ID: "projects.references.v1", Title: "读取项目引用元数据", Description: "向宿主反向引用索引提供项目标识、名称和关联笔记标识", Effect: "read", Visibility: "compiled_only", PermissionLabel: "读取项目关联标识"},
	{
		ID: "projects.search.v1", Title: "检索项目与看板任务", Description: "按关键词、标签返回项目与任务导航摘要，助手查询先过滤敏感信息再匹配", Effect: "read", Visibility: "compiled_only", PermissionLabel: "检索项目与任务摘要",
	},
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
		Description:     "按项目 ID 返回仓库状态及计划统计，外部调用不返回本机目录、关联笔记或常用链接",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "按 ID 读取项目概览与任务里程碑统计",
	},
	{
		ID:              "projects.list_tasks.v1",
		Title:           "查询项目看板任务列表",
		Description:     "按项目、任务类型、状态（open / done / all）、里程碑、优先级、逾期标记或关键词查询任务列表",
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
		Description:     "向指定项目写入带自动编号（#N）和可选类型的看板任务，同步刷新项目看板与日历视图",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "在指定项目下创建看板任务",
	},
	{
		ID:              "projects.update_task.v1",
		Title:           "更新项目看板任务或流转状态",
		Description:     "更新已有项目看板任务的标题、描述、类型、状态、优先级、里程碑或截止时间（支持仅传 status 的快捷流转）",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "修改项目看板任务或变更任务状态",
	},
	{
		ID:          contract.LocalRefsV1.ID,
		Title:       "列出项目本机目录（内部）",
		Description: "仅供同进程源码阅读模块导入本机项目，按需读取名称与检出目录",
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

// Manifest 无参数，返回项目模块的能力、事件和宿主依赖声明，不访问外部服务，无错误返回。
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
			{Type: TypeProjectsChanged, Title: "项目数据变更", Description: "本机编辑或同步更新项目与计划后通知订阅方刷新"},
			{Type: contract.EventDeleted, Title: "项目已删除", Description: "本机删除或远端墓碑删除项目后发出（payload: project_id, from_sync），本机服务与日程可解除关联，部署实例和产物保留"},
		},
		// 只把宿主同步刷新当作重读提示，日程未装配时仍可独立使用项目模块。
		Subscribes: []string{TypeProjectsChanged, TypeScheduleChanged},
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
			{PointID: extScheduleCalendarItemsV1, Description: "向日程日历提供带截止日期的项目任务与里程碑", Optional: true},
			{PointID: extScheduleCalendarRemindedV1, Description: "记录项目任务与里程碑已发送的提醒状态", Optional: true},
		},
		Consumes: []module.ConsumedCapability{
			{ID: todayPreview, Optional: true, Degradation: "暂停预览今日安排，项目任务仍可编辑"},
			{ID: todayConfirm, Optional: true, Degradation: "仅预览今日安排，不创建时间块"},
			{ID: todayPending, Optional: true, Degradation: "任务照常结束，恢复后核对未来安排"},
			{ID: todayRelease, Optional: true, Degradation: "暂时保留占用，恢复后重新核对"},
			{ID: capKnowledgeSelection, Optional: true, Degradation: "助手暂停使用所选资料，仍可单独核对项目或任务"},
			{ID: capKnowledgeQuery, Optional: true, Degradation: "笔记检索暂停，其余来源仍可单独查询"},
			{ID: capKnowledgeCreate, Optional: true, Degradation: "知识模板暂不可用，可查看原资料或手工创建空白笔记"},
			{ID: capNotesSubtreeV1, Optional: true, Degradation: "保留原笔记引用，暂停读取目录和建立新关联，允许解除关联"},
			{ID: localWorkflowProcessV1, Optional: true, Degradation: "服务步骤无法执行，短任务工作流仍可用"},
			{ID: localProjectImpactV1, Optional: true, Degradation: "回收和清理时提示本机服务关联未核实，保留服务及独立管理入口"},
			{ID: "deploy.project_impact.v1", Optional: true, Degradation: "回收前明确标记实例与运行状态未核实，保留部署管理入口"},
			{ID: "deploy.detect_project.v1", Optional: true, Degradation: "导入本地目录时不自动识别构建与部署类型"},
		},
		RequiresHost: []module.HostRequirement{
			{Kind: "service", Name: "ai", Optional: true, Degradation: "关闭 AI 提交信息生成、项目 README 与变更分析功能"},
			{Kind: "service", Name: "proxy", Optional: true, Degradation: "GitHub/Git 平台 API 与仓库克隆直连，不经代理分流"},
		},
	}
}
