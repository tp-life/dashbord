# 日程（schedule）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`schedule` · **分组**：`productivity` · **同步模块**：`schedule`（默认开启）
- **描述**：日历日程、重复规则与法定节假日调休、GTD 待办清单、远短期目标及今日聚焦规划

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `schedule.preview_ref.v1` | 预览外部任务空档 | `read` | `compiled_only` | 只返回可选的起止时间或原任务已占用的时段 |
| `schedule.plan_ref.v1` | 确认外部任务时间块 | `write` | `compiled_only` | 复核可用性并按来源与任务标识幂等创建执行时间块 |
| `schedule.references.v1` | 查询日程与待办关联 | `read` | `compiled_only` | 仅按指定标识向内置反向引用索引返回日程与待办的可见名称和关联标识 |
| `schedule.occurrences.v1` | 查询时间区间日程展开项 | `read` | `public` | 展开指定起止时间内的日程、重复事件与待办（支持笔记日历视图与跨模块联动） |
| `schedule.next_occurrence.v1` | 查询单个日程的最近一次发生时间 | `read` | `public` | 按事件 ID 查询当前或下一次发生的日程摘要（用于笔记内嵌日程卡片渲染） |
| `schedule.upcoming.v1` | 获取未来 N 天近期日程摘要 | `read` | `public` | 返回未来 1–30 天内未完成的近期日程列表（默认 7 天） |
| `schedule.create_event.v1` | 创建日程事件 | `write` | `public` | 新增单次或重复日程事件，自动执行过去日期防误写校验并通知日历与到点提醒刷新 |
| `schedule.list_todos.v1` | 查询 GTD 待办列表与智能视图统计 | `read` | `public` | 按智能视图（inbox / today / upcoming / overdue / all）、清单、项目、标签或关键词查询待办与统计计数 |
| `schedule.create_todo.v1` | 创建 GTD 待办事项 | `write` | `public` | 写入待办事项（支持截止日期、优先级、清单、项目关联、重复周期与提醒），自动触发待办与日历刷新 |
| `schedule.toggle_todo.v1` | 切换待办完成状态 | `write` | `public` | 完成或重新打开指定待办事项，自动处理重复待办下一周期的推进与回收 |

### 后端扩展点（Extension Points）
| 扩展点 ID | 标题 | 说明 |
| --- | --- | --- |
| `schedule.calendar_items.v1` | 日历外部条目 | 其他模块向日历提供带日期的条目（项目任务与里程碑、行情事件、今日学习、插件条目） |
| `schedule.calendar_reminded.v1` | 日历条目已提醒 | 日程发出外部条目的提醒后通知其所属模块记录提醒时间 |

### 发出的事件（Emits）
| 事件类型 | 标题 | 说明 |
| --- | --- | --- |
| `schedule.reminder` | 日程提醒到期 | - |

### 前端能力（Frontend Capabilities）
| 能力 ID | 标题 | 说明 |
| --- | --- | --- |
| `schedule.get_event.v1` | 读取单条日程详情 | 按 ID 获取日程事件信息（供笔记内嵌卡片渲染） |
| `schedule.upcoming.v1` | 查询近期日程列表 | 返回未来指定天数内的日程发生项 |
| `schedule.quick_create_event.v1` | 自然语言快速创建日程 | 解析选中文本中的时间与标题并创建关联日程 |
| `schedule.open_event_editor.v1` | 打开日程编辑弹窗 | 弹出新建或编辑日程对话框 |
| `schedule.open_occurrence.v1` | 打开日程或待办发生项 | 根据发生项类型打开对应日程或待办编辑弹窗 |
| `schedule.open_todo_editor.v1` | 打开待办编辑弹窗 | 弹出指定待办的编辑对话框（支持转入项目看板） |
| `schedule.promote_todo.v1` | 将待办转入项目看板 | 弹出待办转入项目任务对话框 |
| `schedule.reminder_options.v1` | 读取提醒提前量选项 | 返回定时与全天日程的提醒选项列表供项目任务复用 |

### 开放前端插槽（Slots）
| 插槽 ID | 类型 | 标题 | 说明 |
| --- | --- | --- | --- |
| `schedule.toolbar.actions` | `action` | 日程工具栏扩展动作 | 在日程与待办顶部工具栏注入快捷动作 |
| `schedule.todo.item.actions` | `action` | 待办条目扩展菜单 | 对单条 GTD 待办执行自定义操作 |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `projects.list.v1` | `projects` | `backend` | 是 | 今日规划与待办视图不显示关联项目名称 |
| `projects.get.v1` | `projects` | `backend` | 是 | 无法读取关联项目里程碑与概览 |
| `projects.list_tasks.v1` | `projects` | `backend` | 是 | 今日规划与日程视图不汇总项目看板任务 |
| `projects.get_task.v1` | `projects` | `backend` | 是 | 无法读取单个项目看板任务详情 |
| `projects.create_task.v1` | `projects` | `backend` | 是 | 禁用待办转入项目看板功能 |
| `projects.update_task.v1` | `projects` | `backend` | 是 | 无法在日程视图中直接更新项目任务状态 |
| `notes.search.v1` | `notes` | `backend` | 是 | 日程关联笔记检索不可用 |
| `notes.list.v1` | `notes` | `backend` | 是 | 今日规划 AI 记忆不读取笔记目录 |
| `notes.get_markdown.v1` | `notes` | `backend` | 是 | 今日规划 AI 记忆不读取笔记正文 |
| `notes.decrypt_lock.v1` | `notes` | `backend` | 是 | 今日规划 AI 记忆跳过加锁笔记 |
| `notes.list_digests.v1` | `notes` | `backend` | 是 | 笔记摘要能力未启用时回退到空摘要 |
| `notes.upsert_digest.v1` | `notes` | `backend` | 是 | 笔记摘要写入能力未启用时跳过跨模块写入 |
| `notes.delete_digests.v1` | `notes` | `backend` | 是 | 笔记摘要删除能力未启用时跳过跨模块清理 |
| `notes.create.v1` | `notes` | `backend` | 是 | 禁用从日程快速新建关联笔记 |
| `ai.chat.v1` | `ai` | `backend` | 是 | 今日规划降级为直接调用宿主 AI 服务 |
| `practice.due_summary.v1` | `practice` | `backend` | 是 | 今日规划不汇总待复习题目与记忆卡片 |
| `practice.resolve_problems.v1` | `practice` | `backend` | 是 | 规划目标不关联刷题进度 |
| `codelab.repos.v1` | `codelab` | `backend` | 是 | 今日规划不参考源码阅读仓库 |
| `collect.search.v1` | `collect` | `backend` | 是 | 今日规划不参考收藏夹条目 |
| `rss.list_articles.v1` | `rss` | `backend` | 是 | 今日规划不参考未读/稍后读文章 |
| `github.inbox_summary.v1` | `github` | `backend` | 是 | 今日规划不参考 GitHub 待审 PR 与动态 |
| `books.list.v1` | `books` | `backend` | 是 | 今日规划不参考在读书籍进度 |
| `weekly.latest.v1` | `weekly` | `backend` | 是 | 今日规划降级到旧版周报能力 |
| `workspace.weekly_latest.v1` | `workspace` | `backend` | 是 | 旧宿主缺少周报时不参考下周建议 |
| `notes.search.v1` | `notes` | `backend` | 是 | 日程关联笔记选择器不可用 |
| `notes.list.v1` | `notes` | `backend` | 是 | 日程关联笔记列表不可用 |
| `notes.create.v1` | `notes` | `backend` | 是 | 禁用从日程直接新建关联笔记 |
| `projects.list.v1` | `projects` | `backend` | 是 | 待办与日程不显示关联项目选项 |
| `projects.list_tasks.v1` | `projects` | `backend` | 是 | 日程与今日视图不合并项目看板任务 |
| `projects.get.v1` | `projects` | `backend` | 是 | 待办转入项目时不显示里程碑列表 |
| `projects.get_task.v1` | `projects` | `backend` | 是 | 无法从日程读取单条项目任务详情 |
| `projects.create_task.v1` | `projects` | `backend` | 是 | 禁用待办转入项目看板 |
| `projects.update_task.v1` | `projects` | `backend` | 是 | 无法在日程中直接更新项目任务状态 |
| `projects.open_task_editor.v1` | `projects` | `frontend` | 是 | 点击项目任务时回退为简易编辑弹窗 |

### 订阅的事件（Subscribes）
- `notes.purged`
- `notes.digests_changed`
- `projects.deleted`

### 挂载的前端槽位贡献（Contributes）
| 目标插槽 | 贡献 ID | 类型 | 标题 |
| --- | --- | --- | --- |
| `notes.content.block` | `schedule.calendar` | `block` | 日历视图 |
| `notes.editor.slash` | `schedule.calendar-week` | `slash-command` | 日历 · 本周 |
| `notes.editor.slash` | `schedule.calendar-month` | `slash-command` | 日历 · 本月 |
| `notes.editor.slash` | `schedule.calendar-upcoming` | `slash-command` | 日历 · 未来 7 天 |
| `notes.editor.slash` | `schedule.calendar-pick` | `slash-command` | 日历视图… |
| `projects.detail.cards` | `schedule.project-upcoming` | `panel` | 近期安排 |
| `projects.plan.sections` | `schedule.project-todos` | `panel` | 关联的个人待办 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `ai` | AI 服务 | 是 | 关闭每日 AI 聚焦规划、自动拆解与个人日常画像生成 |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/schedule/*`（共 89 条）
- **首页块（HomeBlocks）**：`today-focus`, `schedule`
- **主库数据表**：`schedule_daily_plans`, `schedule_events`, `schedule_global_snoozes`, `schedule_goals`, `schedule_kv`, `schedule_note_digests`, `schedule_snoozes`, `schedule_time_blocks`, `schedule_todo_lists`, `schedule_todo_subtasks`, `schedule_todos`
- **缓存库数据表**：`schedule_holidays`, `schedule_search_cache`
<!-- END GENERATED:MODULE_MANIFEST -->
