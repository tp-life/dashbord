# 日程模块 · 进阶 GTD 待办（Todos）

> 状态：方案已确认，待实施 · 2026-12-03  
> 排期：第 1 期（优先级最高）

## 1. 目标与已确认决策

解决当前「日程」模块只能建强依赖 `start_at` 的日程事件、无法记录独立个人待办的问题：

1. **独立待办实体 + 与「项目」深度双向联动**：
   - 新建独立个人待办模型（支持无截止日期的收集箱）；有截止日的待办自动呈现在日历（日程列表 / 周视图 / 月视图）中。
   - **双向可见与勾选**：「待办」视图聚合展示未完成的项目任务（`project_tasks`），勾选即同步更新项目看板状态（`todo/doing ↔ done`）；反过来，项目「概览（近期安排）」与「计划」页也展示关联了该 `project_id` 的个人待办并支持直接勾选。
   - **按项目分组视图**：待办侧栏自动列出有未完成事项（任务或关联待办）的活跃项目，点击即可集中查看该项目的任务 + 关联待办。
   - **一键「转为项目任务」**：收集箱或清单里的个人待办可一键升级为某项目的正式任务（自动分配 `#任务号`、保留标题/备注/优先级/截止日/提醒、若含子任务自动转写入任务描述的 Markdown 复选框、进入看板并支持 Git Commit `fix #n` 自动关闭）。
   - **待办页直接建项目任务**：QuickAdd 或新建弹窗选定项目后，可直接选择落入「项目看板任务」或「关联项目的个人待办」。
2. **进阶 GTD 能力**：
   - 字段：标题、备注（Markdown/纯文本）、完成状态与 `done_at`、优先级（0 无 / 1 低 / 2 中 / 3 高）、可选截止日（全天或具体时刻）与提前提醒（`remind_minutes`）、可选关联项目（`project_id`）与笔记（`note_id`）。
   - 组织：自定义清单分组（`list_id`）+ 多标签（`tags`）+ 子任务清单（`subtasks`）。
   - 自动化：未完成的过期项自动归类置顶在「今天 / 逾期」分组；支持周期重复待办（`daily | weekdays | weekly | monthly | yearly` + `repeat_until`）。
3. **重复待办流转规则**：勾选完成周期待办时，保留本次已完成记录在「已完成」历史中，并自动生成/推进下一周期的新待办（子任务重置为未完成、重新武装提醒），避免逾期时在日历中堆叠大量历史实例。
4. **入口与工作台联动**：
   - 「日程」侧栏新增一级 Tab：`待办`（与 `日程列表 / 周视图 / 月视图` 并列），内置智能视图（收集箱 / 今天 / 近期 7 天 / 全部 / 已完成）、自定义清单分组、以及「项目任务」聚合开关。
   - 顶部 `QuickAdd` 支持一键切换「日程 / 待办」（并支持输入 `todo ` 或 `待办 ` 前缀直达待办），沿用中文自然语言日期解析（无日期词时直接落入收集箱）。
   - 工作台首页 `AgendaWidget` 升级为「日程与待办」双 Tab（或上下分栏），支持首页直接勾选与快记。
5. **多端同步**：全部待办表纳入 `SyncModSchedule` 同步模块，弱外键设计（不强依赖 `projects` / `notes` 行存在）。

---

## 2. 数据模型（SQLite，`internal/store/schedule_todos.go`）

```sql
CREATE TABLE IF NOT EXISTS todo_lists (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    color TEXT NOT NULL DEFAULT '',
    icon TEXT NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS schedule_todos (
    id TEXT PRIMARY KEY,
    list_id TEXT,                              -- NULL = 收集箱
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    done INTEGER NOT NULL DEFAULT 0,
    done_at DATETIME,
    priority INTEGER NOT NULL DEFAULT 0,       -- 0 none | 1 low | 2 medium | 3 high
    tags_json TEXT NOT NULL DEFAULT '[]',
    due_at DATETIME,                           -- 可空；UTC 存储
    all_day INTEGER NOT NULL DEFAULT 1,
    remind_minutes INTEGER NOT NULL DEFAULT -1,
    reminded_at DATETIME,
    repeat TEXT NOT NULL DEFAULT 'none',       -- none|daily|weekdays|weekly|monthly|yearly
    repeat_until DATETIME,
    note_id TEXT,                              -- 弱引用 notes.id
    project_id TEXT,                           -- 弱引用 projects.id
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_schedule_todos_due ON schedule_todos(done, due_at);
CREATE INDEX IF NOT EXISTS idx_schedule_todos_list ON schedule_todos(list_id, done, sort_order);

CREATE TABLE IF NOT EXISTS schedule_todo_subtasks (
    id TEXT PRIMARY KEY,
    todo_id TEXT NOT NULL REFERENCES schedule_todos(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    done INTEGER NOT NULL DEFAULT 0,
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_todo_subtasks_todo ON schedule_todo_subtasks(todo_id, sort_order);
```

关键约定：
- 删除清单（`todo_lists`）时，其下待办的 `list_id` 置空回落到「收集箱」，不误删待办。
- 完成周期待办的事务逻辑（`ToggleTodoDone(id, true)`）：
  1. 原记录置 `done = 1, done_at = now, repeat = 'none'`（锁定为历史完成记录，并保留当前子任务快照）。
  2. 计算下一次 `nextDue`（若原 `due_at` 已过期，按锚定规则推进到不早于今天的下一次，避免连续补打历史），在 `repeat_until` 范围内插入一条新的未完成 `schedule_todos`（继承标题、备注、清单、标签、优先级、提醒偏移、关联项、重复规则）并克隆所有子任务（`done = 0`）。
  3. 同步记录三条/多条 `RecordSyncChange(SyncModSchedule, ...)` 变更。

---

## 3. 后端设计（`internal/modules/schedule`）

### 3.1 API 接口

| 接口 | 说明 |
|---|---|
| `GET /api/schedule/todo-lists` | 获取所有清单分组（含各分组未完成计数） |
| `POST /api/schedule/todo-lists` / `PUT·DELETE …/{id}` | 清单增删改与排序 |
| `GET /api/schedule/todos` | 查询个人待办（支持 `view=inbox\|today\|upcoming\|all\|done`、`list_id`、`tag`、`priority`、`q`），返回含 `subtasks` |
| `POST /api/schedule/todos` | 新建待办（含初始子任务） |
| `GET·PUT·DELETE /api/schedule/todos/{id}` | 待办详情、更新、删除（修改 `due_at` / `remind_minutes` 重置 `reminded_at`） |
| `POST /api/schedule/todos/{id}/toggle` | 勾选完成 / 取消完成；若为重复待办且勾选完成，返回 `{completed, next}` |
| `POST /api/schedule/todos/reorder` | 同视图内拖拽排序（`{ids: [...]}`） |
| `POST /api/schedule/todos/{id}/subtasks` / `PUT·DELETE …/{sid}` | 子任务增删改与勾选 |
| `POST /api/schedule/todos/{id}/promote` | `{project_id, milestone_id?}`：一键将个人待办转为目标项目的正式 `project_task`（分配 `#任务号`，子任务转写为任务描述 checklist，可选归档/删除原待办，返回新任务） |
| `GET /api/projects-hub/tasks` | 跨项目任务聚合接口（支持 `status=open\|done\|all`、`project_id`），供「待办」视图与侧栏按项目分组计数使用 |

### 3.2 与日历视图 & 提醒引擎的集成

- **`occurrences` 合并**：`GET /api/schedule/occurrences?from=&to=` 将 `due_at` 落在时间窗内的个人待办（含已完成项以便回溯，用 `done: true` 标记）以 `source: "todo"`、`ref: todo.ID` 返回。
- **提醒循环**：复用 `internal/modules/schedule/module.go` 的 30 秒提醒检查，对未完成且有 `due_at` + `remind_minutes >= 0` 的待办触发 `schedule.reminder` 事件，通知链接指向 `#schedule/todos` 并携带 `ref: todo.ID`。
- **工作台摘要（`Summarizer`）**：在日程模块摘要指标中增加「待办数 / 逾期数」，逾期个人待办与日程提醒一同反馈。

---

## 4. 前端设计（`web/src/modules/schedule` & `web/src/workbench`）

1. **导航与路由**：
   - `ScheduleTab` 扩展为 `'todos' | 'agenda' | 'week' | 'month'`（对应 `#schedule/todos` 等）。
   - 左侧栏新增「待办」入口（显示今日+逾期角标），并在进入待办 Tab 时展示清单分组过滤列表（收集箱、今天、近期、全部、已完成、各自定义清单、项目任务聚合开关）。
2. **待办视图（`TodosView.tsx` + `TodoDialog.tsx`）**：
   - 支持分组展示：逾期（醒目置顶） / 今天 / 近期 / 无日期；行内支持直接勾选、展开子任务清单、优先级色标、截止日期、标签、重复图标、关联项目/笔记跳转。
   - **项目联动**：
     - 侧栏增加「按项目」分组（自动列出有未完成项目任务或关联待办的活跃项目及计数），点击进入该项目聚合视图。
     - 行内可直接勾选聚合进来的 `project_tasks`（调用 `PUT /api/projects-hub/tasks/{tid}`）并一键跳转到项目计划看板。
     - 个人待办菜单/详情中提供「转为项目任务…」操作，选择目标项目（与可选里程碑）后升级为正式 `#任务号`。
     - 新建待办弹窗 / QuickAdd 选定项目后，支持切换落点：「个人待办（关联项目）」或「项目任务（进看板）」。
     - 项目详情的「概览 · 近期安排」与「计划」页同步展示关联该项目的未完成个人待办（含无日期项的轻量折叠区），支持直接勾选与跳转。
   - 详情抽屉/弹窗支持编辑所有 GTD 字段、管理子任务（支持回车连加）与设置重复规则。
3. **日历视觉与交互**：
   - `KIND_COLOR` / `KIND_LABEL` 新增 `todo` 视觉色系与复选框图标；日历中点击待办可直接打开待办编辑弹窗或快速勾选。
4. **`QuickAdd` 升级**：
   - 输入框左侧提供轻量模式切换 `[日程 | 待办]`，在待办 Tab 下默认选中「待办」；任意视图输入 `todo ` / `待办 ` 自动切到待办模式。
   - 复用 `quickParse.ts` 解析日期/优先级（如 `!高`）/清单（如 `#工作`），无日期时直接创建收集箱待办。
5. **首页 `AgendaWidget` 升级**：
   - 顶部增加 `日程 | 待办` 切换（并显示今日待办/逾期数），支持在首页直接勾选个人待办与快速录入。

---

## 5. 验证清单

- 后端单测：待办 CRUD、清单删除回落收集箱、子任务级联删除、重复待办完成推进与子任务重置、`occurrences` 合并、提醒触发、`SyncModSchedule` 同步导入导出。
- 前端类型与构建：`pnpm build` 无错误；手测创建无日期/有日期/重复/带子任务待办、日历联动展示、项目任务聚合勾选、QuickAdd 切换、首页卡片同步更新。
