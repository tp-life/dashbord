# 项目（projects）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`projects` · **分组**：`dev` · **同步模块**：`projects`（默认开启）
- **描述**：本地 Git 代码仓库、GitHub/GitLab/Gitea 平台集成、脚本任务、里程碑与计划看板

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `projects.names.v1` | 按标识解析项目名称 | `read` | `compiled_only` | 仅供素材模块解析关联项目名称，不返回本机路径或账号 |
| `projects.deployment.v1` | 读取发布所需项目配置 | `read` | `compiled_only` | 仅供部署执行器按标识读取单项发布配置、批量展示摘要或统计可部署项目数量 |
| `projects.references.v1` | 读取项目引用元数据 | `read` | `compiled_only` | 向宿主反向引用索引提供项目标识、名称和关联笔记标识 |
| `projects.search.v1` | 检索项目与看板任务 | `read` | `compiled_only` | 按关键词、标签返回项目与任务导航摘要，助手查询先过滤敏感信息再匹配 |
| `projects.list.v1` | 查询受管项目目录摘要 | `read` | `public` | 按关键词检索非归档项目的名称、类型、远端仓库标识与当前分支状态（不含凭据与本机绝对路径敏感细节） |
| `projects.get.v1` | 读取单个项目概览与计划统计 | `read` | `public` | 按项目 ID 返回仓库状态及计划统计，外部调用不返回本机目录、关联笔记或常用链接 |
| `projects.list_tasks.v1` | 查询项目看板任务列表 | `read` | `public` | 按项目、任务类型、状态（open / done / all）、里程碑、优先级、逾期标记或关键词查询任务列表 |
| `projects.get_task.v1` | 按 ID 读取单条项目看板任务 | `read` | `public` | 按任务 ID 返回看板任务详情及其所属项目名称与里程碑标题 |
| `projects.create_task.v1` | 新建项目看板任务 | `write` | `public` | 向指定项目写入带自动编号（#N）和可选类型的看板任务，同步刷新项目看板与日历视图 |
| `projects.update_task.v1` | 更新项目看板任务或流转状态 | `write` | `public` | 更新已有项目看板任务的标题、描述、类型、状态、优先级、里程碑或截止时间（支持仅传 status 的快捷流转） |
| `projects.local_refs.v1` | 列出项目本机目录（内部） | `read` | `compiled_only` | 仅供同进程源码阅读模块导入本机项目，按需读取名称与检出目录 |

### 发出的事件（Emits）
| 事件类型 | 标题 | 说明 |
| --- | --- | --- |
| `projects.deleted` | 项目已删除 | 本机删除或远端墓碑删除项目后发出（payload: project_id, from_sync），本机服务与日程可解除关联，部署实例和产物保留 |

### 前端能力（Frontend Capabilities）
| 能力 ID | 标题 | 说明 |
| --- | --- | --- |
| `projects.list_deployment_configs.v1` | 读取部署模板 | 仅向部署模块提供已启用服务的配置和版本 |
| `projects.save_deployment_config.v1` | 保存部署模板 | 仅允许部署模块创建服务或按原版本提交项目部署配置 |
| `projects.import_remote.v1` | 导入远端 Git 仓库为项目 | 将 GitHub/GitLab/Gitea 远端仓库登记为受管项目 |
| `projects.open_clone_dialog.v1` | 打开克隆项目弹窗 | 弹出本地克隆仓库对话框并跟踪进度 |
| `projects.render_readme.v1` | 渲染仓库 README HTML | 将远端仓库 README 渲染为可展示的 HTML 片段 |
| `projects.open_local.v1` | 用本机工具打开项目目录 | 调用已配置的编辑器或终端打开指定项目路径 |
| `projects.mark_deployable.v1` | 标记项目为可部署 | 将项目类型切换为可部署项目（kind=deploy） |
| `projects.list_scripts.v1` | 查询项目脚本与运行目标 | 返回项目自定义脚本与检测到的可运行目标列表 |
| `projects.open_task_editor.v1` | 打开项目任务编辑弹窗 | 供日程与待办视图直接编辑含里程碑和提醒的项目看板任务 |

### 开放前端插槽（Slots）
| 插槽 ID | 类型 | 标题 | 说明 |
| --- | --- | --- | --- |
| `projects.nav.sections` | `panel` | 项目侧栏分区 | 项目侧栏中由其他模块提供的页面分区（部署的概览 / 机器、本机等） |
| `projects.overview.sections` | `panel` | 概览页分区 | 研发概览的可选扩展分区 |
| `projects.detail.cards` | `panel` | 项目概览卡片 | 项目概览右栏中由其他模块提供的卡片（日程的近期安排等） |
| `projects.detail.panels` | `panel` | 项目详情面板 | 项目概览下方由其他模块提供的整行面板（素材等） |
| `projects.plan.sections` | `panel` | 项目计划附加区 | 项目计划看板下方由其他模块提供的区块（关联的个人待办等） |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `notes.list.v1` | `notes` | `backend` | 是 | 项目详情页不展示关联笔记树 |
| `deploy.project_impact.v1` | `deploy` | `backend` | 是 | 回收前明确标记实例与运行状态未核实，保留部署管理入口 |
| `deploy.detect_project.v1` | `deploy` | `backend` | 是 | 导入本地目录时不自动识别构建与部署类型 |
| `notes.create.v1` | `notes` | `backend` | 是 | 禁用在项目详情页一键新建关联笔记 |
| `notes.append.v1` | `notes` | `backend` | 是 | 禁用向项目关联笔记追加内容 |
| `notes.search.v1` | `notes` | `backend` | 是 | 项目关联笔记选择器不可用 |
| `schedule.reminder_options.v1` | `schedule` | `frontend` | 是 | 项目任务提醒下拉回退为默认选项 |
| `deploy.show_host.v1` | `deploy` | `frontend` | 是 | 点击部署主机标签不跳转主机详情 |
| `deploy.pick_path.v1` | `deploy` | `frontend` | 是 | 禁用通过部署模块选择本机或远端路径 |
| `deploy.open_service_editor.v1` | `deploy` | `frontend` | 是 | 隐藏从项目快速创建部署服务入口 |

### 后端扩展点贡献（Contributes Extensions）
| 目标扩展点 | 是否可选 | 说明 |
| --- | --- | --- |
| `schedule.calendar_items.v1` | 是 | 向日程日历提供带截止日期的项目任务与里程碑 |
| `schedule.calendar_reminded.v1` | 是 | 记录项目任务与里程碑已发送的提醒状态 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `ai` | AI 服务 | 是 | 关闭 AI 提交信息生成、项目 README 与变更分析功能 |
| `service` | `proxy` | 出站代理路由 | 是 | GitHub/Git 平台 API 与仓库克隆直连，不经代理分流 |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/projects/*`, `/api/projects-hub/*`（共 101 条）
- **首页块（HomeBlocks）**：`projects`
- **主库数据表**：`projects_account_events`, `projects_git_accounts`, `projects_items`, `projects_milestones`, `projects_pending_removals`, `projects_pending_unlinks`, `projects_release_plans`, `projects_release_receipts`, `projects_task_commits`, `projects_tasks`
- **缓存库数据表**：无
<!-- END GENERATED:MODULE_MANIFEST -->
