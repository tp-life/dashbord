# 目标与每日智能规划（Daily Planner）· 设计方案

> 状态：✅ 已完成（2026-12-14）
> 形态：扩展现有「日程（`schedule`）」模块（新增「今日规划」「目标」视图）+ 首页工作台「今日专注」卡片 + 移动端日程页联动 + 笔记增量记忆能力；不新增独立顶层侧栏模块。
> 关联：[日程与待办](../../internal/modules/schedule/module.go)、[每周回顾](weekly-review.md)、[笔记与加密](../../internal/modules/notes/lock.go)、[工作台设计规范](../../DESIGN.md)、[项目开发规则](../../AGENTS.md)。

解决「一天里常常不知道该干什么」的核心痛点：基于用户的**远期与短期目标**，结合**可配置的 Dashbord 多模块数据源**（含全量笔记的增量记忆压缩与加密笔记读取），每天提供清晰聚焦的行动清单，并在白天任何空闲时刻回答「我现在该干嘛？」。

---

## 0. 已确认的设计决策

| 维度 | 决策 |
|---|---|
| 产品形态与入口 | 扩展现有「日程 (`schedule`)」模块，新增「今日规划」与「目标」视图；首页工作台增加「今日专注 / 下一步」卡片；移动端 [AgendaPage.tsx](../../web/src/mobile/AgendaPage.tsx) 同步展示今日聚焦与快捷打勾 |
| 目标体系结构 | **轻量两层目标**：远期目标（长期 / 年度 / 季度）→ 可选拆出短期阶段目标（月 / 周）；支持弱关联项目、笔记、待办；支持自动（按关联任务完成率）或手动调整进度，含状态、优先级与目标日期 |
| 每日规划呈现 | **「今日聚焦清单 + 随时推荐下一步」**：每天生成 3~5 件核心任务（标出 Top 1 必做、预计耗时、推荐理由与目标归属），支持一键排入日历时间块（`ScheduleEvent`）；白天随时可点「我现在有 X 分钟 / 精力状态，该干嘛？」即时推荐 |
| 任务落库策略 | **单一数据源**：AI 可从已有 `ScheduleTodo` / `ProjectTask` / 其他模块待办中挑选，也可直接把未拆细的目标现拆成具体行动；点击「采纳」后，新任务落库为关联 `goal_id` 的真实 `ScheduleTodo`，多处打勾实时同步 |
| AI 数据源控制 | **全数据源可配置**：10 个独立数据源开关持久化于 `planner_settings`（多端同步），且在「规划今日」与「我现在该干嘛？」触发时支持**单次临时覆盖**；关闭 `notes` 源时同步暂停自动笔记消化 |
| 笔记读取与加密 | 默认读取全部笔记（含加密笔记），除非对**单篇或整棵目录树**显式标记「AI 排除（`ai_exclude`）」；允许在设置中用面板主密钥加密保存一个**常用笔记解锁密码**（严格受 `sync_credentials` 门控），实现后台自动解密消化 |
| Token 控制与防重读 | **两层增量记忆（单篇摘要 + 个人日常画像）**：每篇笔记按内容哈希只消化一次（未改动 0 Token），提炼结构化摘要并增量合入紧凑且可手动编辑的「个人画像」；日常规划只读紧凑画像 + 少量近期摘要；标记排除后自动清除对应摘要并重整画像 |
| 触发与冷启动护栏 | 支持每日早间定时自动生成 + 随时手动触发；增量笔记消化默认优先近 30 天有改动笔记，并设单批篇数/总字符上限，更早历史笔记提供手动「分批回溯消化」按钮 |
| 作息约束与次日流转 | 支持配置工作日 / 周末可用时长与每日聚焦上限（默认 3~5 件）；未完成的已采纳待办留在待办箱，次日规划由 AI 重新评估是否顺延/拆小/延后；AI 发现的潜在新目标或停滞目标仅以**建议卡片**呈现，由用户一键确认创建 |
| 多端同步归属 | 不新增同步模块：目标/今日计划/`todo.goal_id` 归入 `schedule`；`notes.ai_exclude` 与单篇摘要归入 `notes`；规划偏好、加密笔记密码（受 `sync_credentials` 保护）与个人画像归入 `preferences`；本机定时执行状态归入 `planner_local`（**明确排除、不同步**） |

---

## 1. 定位、边界与核心使用场景

### 1.1 模块职责边界

- **目标 (`goals`)**：回答「我长期/近期想去哪」——表达跨项目、跨生活维度的方向与阶段节点，而非替代项目看板中的 `project_milestones`。一个目标可以弱关联某个 `Project` 或某篇 `Note`，也可以完全独立（如健康、阅读、技能学习）。
- **待办 (`schedule_todos`) & 项目任务 (`project_tasks`)**：回答「具体要做什么事」——仍是任务执行的唯一数据源（Single Source of Truth）。
- **日历 (`schedule_events`)**：回答「哪些时间已被占用 / 哪段空档要专注做什么」——为规划器提供可用时间窗，并承接聚焦任务的「一键排入时间轴」。
- **今日规划 (`daily_plans`) & 即时推荐（「我现在该干嘛？」）**：回答「今天先做哪 3~5 件事 / 现在这 30 分钟干什么最值」。
- **笔记增量记忆 (`ai_note_digests` + `ai_user_profile`)**：让 AI 持续理解用户的日常状态、思考脉络、隐性关注与作息偏好，同时把 Token 消耗压到最低且避免重复阅读同一篇笔记。

### 1.2 核心日常闭环

```mermaid
flowchart LR
    G["远期 / 短期目标"] --> C["可配置数据源采集器"]
    N["全量笔记 (含加密 / 排除过滤)"] --> D["增量哈希消化 (未改 0 Token)"]
    D --> P["个人日常画像 (可查看/编辑)"]
    P --> C
    S["日历 / 待办 / 项目 / 周报 / 学习 / 阅读"] --> C
    C --> DP["早间或手动: 规划今日 (3~5 件)"]
    C --> WN["白天随时: 我现在该干嘛?"]
    DP -->|"采纳"| T["落库 ScheduleTodo / 关联既有任务"]
    DP -->|"排入时间轴"| E["生成 ScheduleEvent"]
    DP -->|"目标建议卡片"| G
    T -->|"打勾完成 -> 更新目标进度 & 次日再评估"| G
```

---

## 2. 数据模型（`dashbord.db`）

所有新增业务表遵循项目弱引用规范：**跨模块不建 SQLite 硬外键**，允许目标、待办、笔记、项目独立同步。

### 2.1 `goals`（远期 / 短期目标）

```sql
CREATE TABLE IF NOT EXISTS goals (
  id              TEXT PRIMARY KEY,              -- UUID
  parent_id       TEXT NOT NULL DEFAULT '',      -- "" = 顶层远期目标；非空 = 隶属父目标的短期阶段目标（最多两层）
  title           TEXT NOT NULL,
  description     TEXT NOT NULL DEFAULT '',
  horizon         TEXT NOT NULL DEFAULT 'short', -- long | quarterly | monthly | weekly | short
  status          TEXT NOT NULL DEFAULT 'active',-- active | paused | done | archived
  priority        INTEGER NOT NULL DEFAULT 2,    -- 0 none | 1 low | 2 medium | 3 high
  target_date     DATETIME,                      -- 可选目标截止日（本地午夜转 UTC）
  progress_mode   TEXT NOT NULL DEFAULT 'auto',  -- auto | manual
  manual_progress INTEGER NOT NULL DEFAULT 0,    -- 0..100，仅 progress_mode='manual' 时生效
  color           TEXT NOT NULL DEFAULT '',
  project_id      TEXT NOT NULL DEFAULT '',      -- 弱关联 projects.id
  note_id         TEXT NOT NULL DEFAULT '',      -- 弱关联 notes.id（如目标路线图笔记）
  sort_order      INTEGER NOT NULL DEFAULT 0,
  completed_at    DATETIME,
  created_at      DATETIME NOT NULL,
  updated_at      DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_goals_parent ON goals(parent_id);
CREATE INDEX IF NOT EXISTS idx_goals_status ON goals(status);
```

- **两层约束**：应用层限制 `parent_id` 指向的父目标自身 `parent_id == ""`，防止多级嵌套带来维护负担。
- **自动进度计算（读时计算，不落盘冗余数字）**：
  - 若目标有子目标（短期阶段）：按活跃+已完成子目标的平均进度计算；
  - 否则按关联到该目标的 `schedule_todos`（含未删已完成）完成率计算；若同时弱关联 `project_id` 且无直接关联待办，可回退参考该项目活跃任务完成率；均无数据时返回 `0`（UI 提示「尚无关联任务，可一键 AI 拆解或切换手动进度」）。
- **停滞天数计算**：统计该目标及其子目标下最近一次关联待办完成/新建或目标更新时间距今的天数，供 AI 规划器与前端停滞提醒使用。

### 2.2 `schedule_todos` 扩展

通过 `s.ensureColumn("schedule_todos", "goal_id", "TEXT NOT NULL DEFAULT ''")` 增量迁移：
- 新增 `goal_id TEXT NOT NULL DEFAULT ''`（弱引用 `goals.id`，不建硬外键）及索引 `idx_todos_goal`。
- 删除目标时，将关联该 `goal_id` 的待办 `goal_id` 置空（应用层处理，避免误删待办），并记录对应同步变更。

### 2.3 `daily_plans`（每日聚焦计划）

```sql
CREATE TABLE IF NOT EXISTS daily_plans (
  id                    TEXT PRIMARY KEY,             -- 确定性 UUIDv5("daily-plan", date)
  plan_date             TEXT NOT NULL UNIQUE,         -- 本地日期 YYYY-MM-DD
  status                TEXT NOT NULL DEFAULT 'draft',-- draft | active
  summary               TEXT NOT NULL DEFAULT '',     -- AI 对今日节奏的一两句说明
  focus_note            TEXT NOT NULL DEFAULT '',     -- 今日能量/主题提示
  items_json            TEXT NOT NULL DEFAULT '[]',   -- []DailyPlanItem
  goal_suggestions_json TEXT NOT NULL DEFAULT '[]',   -- []GoalSuggestion（潜在新目标 / 停滞提醒卡片）
  sources_used_json     TEXT NOT NULL DEFAULT '[]',   -- 本次生成实际使用的数据源列表
  model                 TEXT NOT NULL DEFAULT '',     -- 生成模型名；规则降级时为 "rule-fallback"
  generated_at          DATETIME NOT NULL,
  created_at            DATETIME NOT NULL,
  updated_at            DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_daily_plans_date ON daily_plans(plan_date DESC);
```

`DailyPlanItem` 结构（`items_json`）：

```go
type DailyPlanItem struct {
    ID            string `json:"id"`                       // 项内稳定 UUID
    Title         string `json:"title"`                    // 具体可执行的行动标题
    Description   string `json:"description,omitempty"`    // 执行要点/拆分说明
    IsTop         bool   `json:"is_top"`                   // 是否为今日 Top 1 必做
    EstMinutes    int    `json:"est_minutes"`              // 预计耗时（分钟，如 25/45/60）
    Reason        string `json:"reason"`                   // 为何安排在今天（目标推进/截止临近/笔记线索）
    GoalID        string `json:"goal_id,omitempty"`        // 关联目标 ID（弱引用）
    SourceKind    string `json:"source_kind"`              // todo | project_task | goal_new | practice | codelab | collect | rss | weekly
    SourceID      string `json:"source_id,omitempty"`      // 原有实体 ID（如已有 todo_id / project_task_id）
    TodoID        string `json:"todo_id,omitempty"`        // 采纳后落库/绑定的 ScheduleTodo ID
    EventID       string `json:"event_id,omitempty"`       // 一键排入时间轴后绑定的 ScheduleEvent ID
    Adopted       bool   `json:"adopted"`                  // 是否已被用户采纳
    Dismissed     bool   `json:"dismissed"`                // 是否被用户跳过/忽略
    SortOrder     int    `json:"sort_order"`
}

type GoalSuggestion struct {
    ID          string `json:"id"`
    Kind        string `json:"kind"`        // new_goal | new_milestone | stalled_nudge
    Title       string `json:"title"`
    Description string `json:"description"`
    Horizon     string `json:"horizon,omitempty"`
    ParentID    string `json:"parent_id,omitempty"` // 针对 new_milestone / stalled_nudge
    Reason      string `json:"reason"`
    Status      string `json:"status"`      // pending | accepted | dismissed
}
```

> **为什么 `daily_plans.id` 使用确定性 `UUIDv5("daily-plan", plan_date)`？**
> 遵循 [AGENTS.md](../../AGENTS.md) 1.2-5：若两台设备离线时用户都在同一天点击「规划今日」，同步后对应同一个实体 ID，按合并规则自然收敛，不会出现同一天出现两份重复今日计划。

### 2.4 `notes` 扩展与 `ai_note_digests`（笔记排除与增量摘要）

1. `notes` 表增量字段：
   - `s.ensureColumn("notes", "ai_exclude", "INTEGER NOT NULL DEFAULT 0")`
   - 语义：当某篇笔记 `ai_exclude = 1` 时，**该笔记及其所有子孙笔记**均对 AI 不可见（目录树递归排除）。
2. `ai_note_digests` 表：

```sql
CREATE TABLE IF NOT EXISTS ai_note_digests (
  note_id            TEXT PRIMARY KEY,              -- 与 notes.id 1:1 弱关联（无硬外键）
  content_hash       TEXT NOT NULL,                 -- SHA-256(title + "\n" + plaintext)
  summary            TEXT NOT NULL DEFAULT '',      -- 80~200 字结构化精炼摘要
  themes_json        TEXT NOT NULL DEFAULT '[]',    -- 关注主题标签，如 ["Rust", "体能训练"]
  goal_hints_json    TEXT NOT NULL DEFAULT '[]',    -- 笔记中流露的目标/计划线索
  daily_signals_json TEXT NOT NULL DEFAULT '[]',    -- 日常习惯、精力状态、近期卡点线索
  source_locked      INTEGER NOT NULL DEFAULT 0,    -- 是否源自加密笔记
  note_updated_at    DATETIME NOT NULL,             -- 消化时笔记的 updated_at
  digested_at        DATETIME NOT NULL,
  updated_at         DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_note_digests_updated ON ai_note_digests(note_updated_at DESC);
```

- **物理删除 / 回收站 / 标记 `ai_exclude` 清理**：
  - 笔记进入回收站、被永久删除、或自身/任一祖先节点被设为 `ai_exclude = 1` 时，立即删除对应 `ai_note_digests` 记录并触发 `RecordSyncChange(SyncModNotes, "note_digest", noteID, true)`，同时标记 `ai_user_profile` 需在下次周期重整以移除残留痕迹。

### 2.5 `app_settings` 键设计（便携配置 vs 个人画像 vs 本机状态）

| `app_settings` Key | 同步归属 | 存储结构说明 |
|---|---|---|
| `planner_settings` | `preferences` | 便携规划设置（含可配置数据源开关、早间规划时间、工作日/周末可用时长、每日聚焦上限、**加密存储的常用笔记解锁密码**） |
| `ai_user_profile` | `preferences` | 个人日常与状态画像（Markdown 文本 + `updated_at` + `needs_rebuild` 标记 + `digested_count`），受上限控制（默认 ≤ 2000 字），用户可随时直接查看与手动编辑 |
| `planner_local` | **排除（仅本机）** | `auto_gen_on_this_device`（默认 `true`）、`last_auto_plan_date`、`last_digest_run_at`、`last_digest_error`、`backfill_cursor`、`total_digested_notes`；**严禁调用 `RecordSyncChange`** |

`PlannerSettings` 结构：

```go
type PlannerSources struct {
    Goals          bool `json:"goals"`
    ScheduleEvents bool `json:"schedule_events"`
    Todos          bool `json:"todos"`
    Projects       bool `json:"projects"`
    Notes          bool `json:"notes"`
    WeeklyReview   bool `json:"weekly_review"`
    Practice       bool `json:"practice"`
    Codelab        bool `json:"codelab"`
    Collect        bool `json:"collect"`
    RSS            bool `json:"rss"`
}

type PlannerSettings struct {
    AutoDailyEnabled     bool           `json:"auto_daily_enabled"`     // 早间自动生成今日计划
    AutoDailyHour        int            `json:"auto_daily_hour"`        // 默认 8
    AutoDailyMinute      int            `json:"auto_daily_minute"`      // 默认 30
    MaxDailyFocus        int            `json:"max_daily_focus"`        // 默认 4（范围 3..8）
    WorkdayHours         float64        `json:"workday_hours"`          // 工作日可支配专注小时数，默认 4.0
    WeekendHours         float64        `json:"weekend_hours"`          // 周末可支配专注小时数，默认 5.0
    Sources              PlannerSources `json:"sources"`                // 可配置 AI 数据源开关（默认全开）
    NoteDigestRecentDays int            `json:"note_digest_recent_days"`// 增量消化默认近 N 天，默认 30
    NoteDigestBatchSize  int            `json:"note_digest_batch_size"` // 单批最多消化篇数，默认 5
    NoteDigestMaxChars   int            `json:"note_digest_max_chars"`  // 单批明文总字符上限，默认 16000
    // 常用加密笔记解锁密码：落盘时经 store cipher 加密（note_unlock_password_enc），
    // API GET 只返回 has_note_unlock_password: bool，永不向前端明文回显；
    // 多端同步时严格受 opts.IncludeCredentials（sync_credentials）门控。
    NoteUnlockPassword   string         `json:"-"`
    HasNoteUnlockPassword bool          `json:"has_note_unlock_password,omitempty"`
}
```

---

## 3. 可配置 AI 数据源与采集器（`PlannerContextCollector`）

每次生成「今日规划」或执行「我现在该干嘛？」时，后端先根据**生效的数据源开关**（默认取 `planner_settings.sources`，若请求体携带 `sources_override` 则按单次覆盖生效；若某模块在 Dashbord 功能开关中未启用则自动跳过）组装紧凑、可控长度的结构化上下文。

| 数据源键 | 对应后端来源 | 注入 Prompt 的摘要内容与裁剪护栏 |
|---|---|---|
| `goals` | `goals` 表 | 全部 `active` 远期/短期目标（含进度、截止日、优先级、停滞天数，最多 25 条） |
| `schedule_events` | `schedule_events` 展开 | 今日及未来 2 天的日历日程（计算今日已占用时段与可用空档） |
| `todos` | `schedule_todos` | 逾期 + 今日到期 + 近期高优/关联目标未完成待办（最多 30 条，携带 `id` 供直接引用） |
| `projects` | `project_tasks` + `project_milestones` | 进行中/即将到期里程碑 + `doing`/高优 `todo` 任务（最多 20 条，携带 `id`） |
| `notes` | `ai_user_profile` + `ai_note_digests` | 紧凑个人日常画像（≤ 2000 字）+ 最近 14 天内更新的 Top 8 篇笔记摘要（**绝不注入原始长文**） |
| `weekly_review` | `weekly_review_local` / 最新周报笔记 | 最近一份周报的 `NextSteps`（3~5 条下周行动项） |
| `practice` | `practice` 模块 | 今日到期复习卡片数、薄弱题型 Top 3、近期未完成题目（最多 5 条） |
| `codelab` | `codelab` 模块 | 正在阅读的仓库与当前卡住/下一步路线节点（最多 5 条） |
| `collect` | `collect` 模块 | 待复习或近期收藏条目（最多 6 条） |
| `rss` | `rss` 模块 | 稍后阅读队列或未读星标重点（最多 6 条） |

**数据源关闭护栏**：
- 当某个数据源被关闭时，后端**完全不查询该模块数据**也不写入 Prompt；
- 当 `notes` 数据源关闭时，后台定时笔记增量消化任务也**同步暂停**（0 Token）；用户仍可在设置页手动触发或重新开启。

---

## 4. 全量笔记增量记忆引擎（防重读 + 加密笔记 + Token 护栏）

### 4.1 排除树解析与防重读机制

1. **目录树排除集合**：加载所有未进回收站笔记的 `(id, parent_id, ai_exclude)`，一次内存 DFS 构建 `excludedSet`——只要自身或任意祖先 `ai_exclude == 1`，立即跳过。
2. **加密笔记解密顺序**：
   - 若笔记未加密：直接读取 `notes.content`。
   - 若笔记已加密（`locked == true`）：
     1. 若当前由用户解锁触发（例如用户在笔记页刚解锁某笔记），优先使用内存中的解锁明文/密钥；
     2. 否则读取 `planner_settings` 中经面板主密钥解密出的**常用笔记解锁密码**，复用 `internal/modules/notes` 导出的 PBKDF2-SHA256 + AES-256-GCM 解密 helper 尝试解开；
     3. 若某篇加密笔记使用了独立密码导致解密失败：不报错中断整批任务，静默记为 `locked_skipped` 并在统计中提示「有 N 篇加密笔记密码不匹配，解锁浏览时可顺带消化」。
3. **内容哈希去重（严防重复消耗 Token）**：
   - 计算 `content_hash = sha256(strings.TrimSpace(title) + "\n" + normalizeNewlines(plaintext))`。
   - 对比 `ai_note_digests[note_id].content_hash`：**一致则直接跳过，绝不重复调用 AI**。
   - 空笔记或纯短标题无实质内容（如 < 20 字）直接记录空摘要与哈希，不调 AI。

### 4.2 两层增量压缩流程

1. **阶段 A：单篇批量摘要（按批打包，降低系统提示词重复开销）**
   - 从候选变更笔记中筛选：
     - **日常自动模式**：仅选 `updated_at >= now - NoteDigestRecentDays`（默认 30 天）的变更笔记，按最近更新优先，单次最多 `NoteDigestBatchSize`（默认 5 篇）且累计截断明文 ≤ `NoteDigestMaxChars`（默认 16,000 字符；单篇超长截断保留首尾及标题骨架，上限 4,000 字符）。
     - **手动历史回溯模式**：解除 30 天窗口限制，按 `updated_at DESC` 每次消化 1 批（同样受 `BatchSize` 与 `MaxChars` 护栏保护），前端实时展示「已消化 X / 总计 Y 篇（跳过排除 Z 篇，密码未匹配 W 篇）」，用户可随时停止或继续下一批。
   - 一次 AI 请求批量输出 JSON 数组，每篇落库 `ai_note_digests`（含 `summary`、`themes`、`goal_hints`、`daily_signals`），调用 `RecordSyncChange(SyncModNotes, "note_digest", noteID, false)`。
2. **阶段 B：增量更新个人日常画像（`ai_user_profile`）**
   - 仅当阶段 A 产生了新/变更摘要，或有笔记被排除触发了 `needs_rebuild` 时才执行。
   - **增量合并**：输入「现有 `ai_user_profile`」+「本批新增/更新的单篇摘要」，要求 AI 输出更新后的紧凑画像（固定分段：**长期关注与身份背景 / 近期重心与项目 / 日常习惯与作息规律 / 近期情绪卡点与待跟进线索**，总长度严格限制 ≤ 2000 中文字），保留用户手动写下的 `[固定偏好]` 段落不轻易覆盖。
   - **排除回退重整（`needs_rebuild`）**：当用户把已消化过的笔记/目录标记为 `ai_exclude` 时，删除对应 `ai_note_digests`，并基于剩余近期活跃摘要重新综合一份干净的画像，确保被排除内容不再残留于记忆中。

---

## 5. 核心业务流与 AI / 规则降级策略

### 5.1 每日聚焦规划（`POST /api/schedule/planner/generate`）

1. **定时调度**：后台每 5 分钟检查一次（复用与 `weekly-review` 相同的轻量 ticker 模式）：
   - 仅当 `planner_settings.auto_daily_enabled == true` 且 `planner_local.auto_gen_on_this_device == true` 且当前本地时间已过 `AutoDailyHour:AutoDailyMinute` 且 `planner_local.last_auto_plan_date != today` 且今天尚无 `daily_plans` 记录时触发。
   - 生成前先跑一轮「近 30 天单批笔记增量消化」（仅当 `sources.notes == true` 时）。
2. **AI 规划 Prompt 原则**：
   - 严格要求返回结构化 JSON（`summary`, `focus_note`, `items[]`, `goal_suggestions[]`）。
   - **禁止编造 ID**：引用已有 `todo` / `project_task` / `goal` 时，后端校验所有返回的 `source_id` 和 `goal_id` 必须真实存在于本次注入的候选白名单中；不合法引用自动降级清洗为 `goal_new` 或置空，杜绝幻觉。
   - **任务量与时间预算守恒**：限制 `len(items) <= MaxDailyFocus`，且预计总耗时不超过当日可用时长（扣除今日 `schedule_events` 已占用时段后的剩余值，留出 20% 缓冲）。
   - **Top 1 唯一性**：强制恰好 1 条 `is_top = true`（最能推进高优目标或最紧迫截止项的任务）。
   - **防遗忘均衡**：若某高优活跃目标停滞超过 7 天，优先安排一个 15~30 分钟的最小启动步，并在 `goal_suggestions` 中生成 `stalled_nudge` 提醒。
3. **采纳与落库（`POST /api/schedule/planner/plans/{date}/adopt`）**：
   - 支持单条采纳或「全部采纳」：
     - `source_kind == "todo"`：关联既有 `ScheduleTodo`；若该待办尚无 `due_at`，可选将其 `due_at` 设为今天，并补全 `goal_id`（若原待办为空）。
     - `source_kind == "goal_new"` / `practice` / `codelab` / `collect` / `rss` / `weekly`：创建一条真实 `ScheduleTodo`（`due_at = today`、`goal_id = item.GoalID`、`description` 附带推荐理由/来源链接），回写 `item.TodoID` 并标记 `adopted = true`。
     - `source_kind == "project_task"`：绑定 `source_id`，在今日聚焦卡片直接可勾选完成并同步回写项目任务状态。
4. **一键排入日历时间轴（`POST /api/schedule/planner/plans/{date}/schedule-item`）**：
   - 自动扫描今日 `schedule_events`，推荐下一个足够容纳 `est_minutes` 的空闲时间段（允许用户微调起止时间），创建 `ScheduleEvent` 并回写 `item.EventID`。

### 5.2 白天即时推荐（「我现在该干嘛？」`POST /api/schedule/planner/what-now`）

- **请求入参**：
  - `available_minutes`（如 `15 | 30 | 60 | 120` 或自定义）
  - `energy`（`low | medium | high`）
  - `mood_note`（可选一句话，如「刚开完会有点累，想做点轻松的」）
  - `sources_override`（可选临时数据源开关覆盖）
- **输出**：返回 1 个**主推荐行动** + 2 个**备选行动**（含具体第一步怎么开始、预计耗时、匹配精力原因、关联目标/已有待办），并支持一键「开始做 / 加入今日待办 / 排进接下来的时间块」。
- **零持久化污染**：即时推荐默认不覆写今日计划，仅当用户点击「采纳」时落库对应待办/日程。

### 5.3 目标 AI 拆解（`POST /api/schedule/goals/{id}/breakdown`）

- 读取目标详情 + 关联笔记摘要（若存在且未排除）+ 已有子目标/待办，由 AI 建议拆解为 2~5 个**短期阶段目标**或 3~8 条**具体可执行待办**。
- 前端以勾选列表预览，用户修改标题/勾选后点击确认才批量创建。

### 5.4 未完成任务次日流转

- 今日已采纳但未勾选完成的 `ScheduleTodo` 保留在待办体系中（变为逾期或今日待办）；
- 次日生成新计划时，`PlannerContextCollector` 自动将「昨日计划中未完成项」标注给 AI，由 AI 结合今天的新日程、剩余时间与目标优先级决定：**继续置顶 / 拆小成更易启动的一步 / 暂缓延后**，避免无脑机械顺延导致待办堆积与挫败感。

### 5.5 无 AI 降级策略（规则引擎）

遵循 [DESIGN.md](../../DESIGN.md)「可降级」原则，当未配置 AI 模型或接口临时不可用时：
- **今日规划降级**：按公式对已启用数据源中的候选任务打分排序，取前 `MaxDailyFocus` 条：
  - `score = 逾期权重(+40) + 今日截止(+30) + 优先级(priority*12) + 关联高优目标(+15) + 目标停滞超过7天(+12)`；
  - 若活跃目标完全没有关联待办，自动生成 1 条「推进目标《XXX》：明确下一步并投入 25 分钟」作为可采纳建议；
  - `model` 标记为 `"rule-fallback"`，前端温和提示「当前使用本地规则推荐，配置 AI 后可结合笔记与目标深度规划」。
- **「我现在该干嘛？」降级**：按 `energy` 过滤优先级/耗时（低精力优先短待办、复习卡片或稍后阅读；高精力优先高优项目任务与核心目标待办），返回 Top 3。

---

## 6. 后端 API 与 SSE 事件设计

路由统一挂在 `internal/modules/schedule`（`/api/schedule/...`）及 `internal/modules/notes`（笔记排除标记），复用现有鉴权中间件与 `httpx` 响应规范：

### 6.1 目标管理 API
- `GET    /api/schedule/goals` — 获取全部目标树（附带计算后的自动进度、关联待办计数、停滞天数）
- `POST   /api/schedule/goals` — 创建远期/短期目标
- `PATCH  /api/schedule/goals/{id}` — 更新目标（标题、周期、状态、进度模式、手动进度、弱关联项目/笔记等）
- `DELETE /api/schedule/goals/{id}` — 删除目标（子目标提升或级联确认，关联待办 `goal_id` 置空）
- `POST   /api/schedule/goals/{id}/breakdown` — AI 拆解目标（预览）
- `POST   /api/schedule/goals/{id}/breakdown/apply` — 批量采纳拆解出的子目标与待办

### 6.2 今日规划与即时推荐 API
- `GET    /api/schedule/planner/plans/{date}` — 获取指定日期的今日计划（附带关联 `todo`/`project_task` 实时完成状态）
- `GET    /api/schedule/planner/plans` — 获取近期历史计划列表（如近 14 天，用于复盘）
- `POST   /api/schedule/planner/generate` — 生成/重生成今日计划（支持 `date`、`sources_override`、`focus_hint`；流式 SSE 或异步 JSON）
- `POST   /api/schedule/planner/plans/{date}/adopt` — 采纳单条或全部建议任务（落库为 `ScheduleTodo`）
- `POST   /api/schedule/planner/plans/{date}/dismiss` — 跳过/忽略单条建议或目标建议卡片
- `POST   /api/schedule/planner/plans/{date}/accept-goal-suggestion` — 一键采纳 AI 发现的新目标/阶段目标建议
- `POST   /api/schedule/planner/plans/{date}/schedule-item` — 将聚焦任务排入当日日历时间块（创建 `ScheduleEvent`）
- `POST   /api/schedule/planner/what-now` — 白天即时推荐（「我现在有 X 分钟 / 精力 Y，该干嘛？」）

### 6.3 规划设置、数据源与笔记记忆 API
- `GET    /api/schedule/planner/settings` — 获取 `planner_settings` + `planner_local` + 各模块启用状态
- `PUT    /api/schedule/planner/settings` — 保存便携配置（数据源开关、作息参数、早间时间、常用笔记解锁密码）与本机定时开关
- `GET    /api/schedule/planner/memory` — 获取个人日常画像 `ai_user_profile` + 消化统计（已消化 / 待消化 / 已排除 / 加密未匹配数）+ 近期笔记摘要列表
- `PUT    /api/schedule/planner/memory/profile` — 用户手动编辑/纠偏个人日常画像
- `POST   /api/schedule/planner/memory/digest` — 手动触发增量笔记消化（`mode: "recent" | "backfill"`，受单批预算护栏限制）
- `POST   /api/schedule/planner/memory/rebuild-profile` — 基于当前未排除摘要重整个人画像
- `PATCH  /api/notes/{id}/ai-exclude` — 切换单篇笔记（连同其子树语义）的 `ai_exclude` 标记；开启排除时立即清理对应子树摘要并标记画像待重整

### 6.4 实时事件（SSE）
- 复用已有事件并补充细粒度触发：
  - 目标与计划变更发布 `events.TypeScheduleChanged`（及必要时 `events.TypeTodosChanged`）；
  - `notes.ai_exclude` 与摘要变更发布 `events.TypeNotesChanged`；
  - `planner_settings` 与 `ai_user_profile` 变更发布 `events.TypePreferencesChanged`。
- `internal/syncer/engine.go` 的 `emitModuleChanged` 对应分支已覆盖 `schedule`、`notes`、`preferences`，同步拉取后前端自动无感刷新。

---

## 7. 前端桌面端、首页工作台与移动端设计

严格遵循 [DESIGN.md](../../DESIGN.md)（清透中性界面、钴蓝唯一主色、状态色克制、浅/深双主题一致、卡片密度适中）。

### 7.1 「日程（`ScheduleModule`）」扩展
在现有侧栏/顶部标签 `todos | agenda | week | month` 基础上新增两个一等视图（默认或快捷键可达）：
1. **「今日规划 (`today`)」视图**：
   - **顶部动作条**：日期切换 + 「规划今日 / 重新规划」主按钮 + **数据源胶囊条**（直观展示当前启用的数据源，点击可就地开关作为本次生成的临时覆盖）+ 「我现在该干嘛？」快速触发按钮 + 「规划设置」入口。
   - **今日聚焦区**：
     - 顶部突出展示 **Top 1 今日最重要任务**（带目标标签、预计耗时、推荐理由、一键勾选 / 排入今日时间轴）。
     - 下方列出其余 2~4 条聚焦任务；未采纳建议带清晰虚线边框与「采纳 / 跳过」按钮，采纳后转为实心任务行与 GTD 待办实时同步状态。
   - **右侧/底部辅助区**：
     - 今日时间轴缩略预览（展示已有日历日程与可用空档）；
     - AI 目标建议卡片（新目标线索 / 停滞目标唤醒，一键「采纳为目标」或「忽略」）。
2. **「目标 (`goals`)」视图**：
   - 按状态筛选（进行中 / 已暂停 / 已完成），按两层卡片展示：远期目标卡片内嵌短期阶段目标列表与进度条、截止日倒计时、停滞天数提示（超过 7 天显示温和 `tone-warn` 提醒）。
   - 目标详情抽屉/弹窗：编辑目标、切换自动/手动进度、关联现有项目/笔记、查看该目标下的所有待办、**「AI 拆解目标」**按钮。

### 7.2 首页工作台 Widget（`today-focus`）
- 在 [HomeWidgets.tsx](../../web/src/workbench/HomeWidgets.tsx) 新增 `TodayFocusWidget`（并注册进 [HomeModule.tsx](../../web/src/workbench/HomeModule.tsx) 可选工作台卡片布局）：
  - 若今天已有计划：展示 Top 1 + 今日聚焦清单（最多 4~5 条，可直接打勾完成）+ 进度比例；
  - 若今天尚未规划：展示「还没规划今天？一键根据目标安排今日任务」主按钮；
  - 卡片右上角常驻**「现在干嘛？」**轻量按钮，弹窗选择「空闲时长 + 精力状态」3 秒拿到下一步建议。

### 7.3 笔记模块集成（`NotesModule`）
- 在笔记树右键菜单与笔记顶部更多菜单中增加**「对 AI 隐藏（不参与规划记忆）」**开关；
- 被标记排除的笔记（及继承父级排除的子笔记）在目录树显示低调的隐藏图标提示；开启排除时提示「将清除该笔记（及子笔记）已生成的 AI 记忆摘要」。

### 7.4 规划设置与记忆抽屉（`PlannerSettingsModal`）
四个清晰的分组标签：
1. **数据源配置**：10 个数据源独立开关 + 说明（未启用的 Dashbord 模块置灰提示并可跳转启用）。
2. **节奏与定时**：工作日/周末可用小时数、每日聚焦上限（3~8）、早间自动规划时间 + 本机是否参与自动生成开关（明确标注「仅本机生效，不同步」）。
3. **笔记记忆与加密**：
   - 常用加密笔记解锁密码输入框（只写不回显明文、支持清除，注明受面板主密钥与 `sync_credentials` 保护）；
   - 消化统计仪表（已消化 / 待消化 / 已排除 / 密码未匹配）、近 N 天与单批上限配置；
   - 「立即增量消化」与「分批回溯更早历史笔记」按钮。
4. **个人日常画像**：可阅读、可直接编辑并保存的 Markdown 文本框，以及「根据现有摘要重整画像」按钮。

### 7.5 移动端联动（`web/src/mobile/AgendaPage.tsx`）
- 在移动端「日程」页顶部新增紧凑的**「今日聚焦」**折叠/置顶卡片：展示今日 Top 1 与其余已采纳聚焦任务，支持拇指一键打勾完成，以及在尚未生成时触发「规划今日」或「现在干嘛？」。

---

## 8. 多端同步与备份方案（严格遵循 `AGENTS.md`）

### 8.1 同步归属决策（`AGENTS.md` 1.1）

**决策：纳入现有同步模块（不新增独立同步模块），本机运行态明确排除。**

| 数据表 / 配置键 | 归属决策 | 同步模块 | EntityType / EntityID 规范 |
|---|---|---|---|
| `goals` | 纳入现有模块 | `schedule` | `entityType="goal"`, `entityID=goal.ID` |
| `daily_plans` | 纳入现有模块 | `schedule` | `entityType="daily_plan"`, `entityID=UUIDv5("daily-plan", plan_date)` |
| `schedule_todos.goal_id` | 纳入现有模块 | `schedule` | 随既有 `entityType="todo"`, `entityID=todo.ID` payload 扩展 |
| `notes.ai_exclude` | 纳入现有模块 | `notes` | 随既有 `entityType="note"`, `entityID=note.ID` payload 扩展 |
| `ai_note_digests` | 纳入现有模块 | `notes` | `entityType="note_digest"`, `entityID=note_id` |
| `planner_settings` | 纳入现有模块 | `preferences` | `entityType="pref"`, `entityID="planner_settings"` |
| `ai_user_profile` | 纳入现有模块 | `preferences` | `entityType="pref"`, `entityID="ai_user_profile"` |
| `planner_local` | **明确排除（不同步）** | — | 仅本机设备自动定时触发状态、上次消化时间与本机历史回溯游标，防止多端重复自动调 AI |

### 8.2 8 项同步实现强制检查清单（`AGENTS.md` 1.2）

1. **Outbox 写入钩子一致**：
   - `goals` 的 Create / Update / Reorder / Delete 全部调用 `s.RecordSyncChange(SyncModSchedule, "goal", id, deleted)`；
   - `daily_plans` 的 Save / Adopt / Dismiss / Delete 全部以确定性 ID `DailyPlanID(planDate)` 调用 `s.RecordSyncChange(SyncModSchedule, "daily_plan", planID, deleted)`；
   - `ai_note_digests` 的 Upsert / Delete 全部以 `noteID` 调用 `s.RecordSyncChange(SyncModNotes, "note_digest", noteID, deleted)`；
   - `notes.ai_exclude` 修改调用既有 `s.RecordSyncChange(SyncModNotes, "note", noteID, false)`；
   - `planner_settings` / `ai_user_profile` 修改分别调用 `s.RecordSyncChange(SyncModPreferences, "pref", "planner_settings", false)` 与 `s.RecordSyncChange(SyncModPreferences, "pref", "ai_user_profile", false)`；
   - `planner_local` 任何写入**严禁**调用 `RecordSyncChange`。
2. **严格防回环（No Re-Emit & 二次同步 0 字节）**：
   - 为同步引擎提供专用的 `SyncUpsertGoal` / `SyncDeleteGoal` / `SyncUpsertDailyPlan` / `SyncDeleteDailyPlan` / `SyncUpsertNoteDigest` / `SyncDeleteNoteDigest` / `SyncSavePlannerSettings` / `SyncSaveAIUserProfile`，内部严禁调用 `RecordSyncChange`；
   - 导出 payload 统一时间截断至 UTC 秒级（`UTC().Truncate(time.Second)`）、空切片归一化为 `[]`、排序稳定，排除任何计算字段（如自动进度、停滞天数）和本机字段，保证收敛后二次同步上传 **0 字节**。
3. **跨模块弱引用与级联安全**：
   - `goals.project_id`、`goals.note_id`、`schedule_todos.goal_id`、`ai_note_digests.note_id`、`daily_plans.items_json` 均无跨模块 SQLite 硬外键；
   - 业务层更新目标或待办时，跨模块引用仅在新建或目标变更时校验存在性（`old == nil || newID != old.ID`），允许保留远端同步过来的悬空 ID；
   - `notes` 同步硬删除（`OnNotePurged`）时同步清理对应 `ai_note_digests` 且不触发反向回环。
4. **凭据与隐私隔离（`opts.IncludeCredentials`）**：
   - `planner_settings` 中的 `note_unlock_password` 在本机由 `s.cipher` 加密存储；
   - `PreferencesAdapter` 导出 `planner_settings` 时，仅当 `opts.IncludeCredentials == true` 才附带 `note_unlock_password` 并置 `has_secrets = true`；关闭时清空该字段且 `has_secrets = false`；
   - `ApplyRemote` 合入 `planner_settings` 时，若远端 `has_secrets == false`，保留本机已保存的 `note_unlock_password` 不被覆盖清空。
5. **离线并发与确定性收敛**：
   - `daily_plans` 采用确定性 ID `UUIDv5("daily-plan", plan_date)`，双端离线同日规划合并为单实体；当 `base != nil && base.LocalDirty` 时，对 `items` 按 `ID` / `(SourceKind, SourceID)` 优先保留已采纳/已绑定 `TodoID`/`EventID` 的项，不因旧 HLC 盲目丢弃本地刚采纳的改动；
   - `ai_note_digests` 并发冲突时，优先保留 `note_updated_at` 较新（对应更新版本笔记）的摘要；若本地对应笔记已被标记 `ai_exclude = 1`，拒绝写入远端旧摘要；
   - `goals` 与 `ai_user_profile` 在 `base != nil && base.LocalDirty` 时比较本地实际 `updated_at` 与远端时间戳做确定性收敛。
6. **快照与整机备份往返**：
   - 同步补齐 `ScheduleAdapter`、`NotesAdapter`、`PreferencesAdapter` 的 `ExportAll`、`ExportEntity`、`ApplyRemote`、`RestoreSnapshot`，确保模块时间点回滚与整机备份恢复完整还原目标、每日计划、笔记排除标记、摘要与画像。
7. **实时刷新（SSE）与 UI 文案同步**：
   - 复用并验证 `internal/syncer/engine.go` 的 `emitModuleChanged` 对 `schedule`、`notes`、`preferences` 的事件推送；
   - 同步更新 [SyncSettingsPanel.tsx](../../web/src/components/SyncSettingsPanel.tsx) 中 `MODULE_META` 的说明文案：
     - `schedule`：补充「目标、每日规划与待办目标关联」；
     - `notes`：补充「AI 排除标记与单篇笔记增量摘要」；
     - `preferences`：补充「每日规划偏好（含受凭据开关保护的常用笔记解锁密码）与个人日常画像；排除本机自动生成开关」。
8. **同步回归测试**：
   - 在 `internal/syncer/adapters/personal_test.go`、`preferences_test.go`（或新建 `planner_sync_test.go`）覆盖：
     - 目标、每日计划、`todo.goal_id`、`notes.ai_exclude`、`ai_note_digests`、`planner_settings`、`ai_user_profile` 的双设备双向增删改同步；
     - `IncludeCredentials = false` 时不上传 `note_unlock_password` 且合入保留本机密码；
     - 跨模块悬空 `project_id` / `note_id` / `goal_id` 弱引用同步不报错；
     - 双端离线同日生成 `daily_plans` 确定性 ID 收敛 + `ai_exclude` 覆盖旧摘要冲突；
     - 收敛后二次同步 **0 字节** 防回环；
     - 模块快照与整机备份恢复往返。

---

## 9. 分阶段实施路线与验证计划

### Phase 1：数据模型、存储层与多端同步（后端基础）
- 新增 `internal/store/planner.go`（`goals`、`daily_plans`、`ai_note_digests`、`planner_settings`、`ai_user_profile`、`planner_local` 迁移与 CRUD + Sync 专用方法）；
- 扩展 `internal/store/schedule_todos.go`（`goal_id`）与 `internal/store/notes.go`（`ai_exclude` 及递归排除树查询）；
- 更新 `internal/syncer/adapters/schedule.go`、`notes.go`、`preferences.go` 及 `web/src/components/SyncSettingsPanel.tsx` 文案；
- 编写完整的存储单元测试与双端同步回归测试（`go test ./internal/store/... ./internal/syncer/...`）。

### Phase 2：笔记增量记忆引擎与 AI 规划服务（后端核心）
- 在 `internal/modules/notes` 暴露供同进程调用的加密笔记尝试解密 helper（复用 `lock.go` 的 PBKDF2 + AES-GCM 逻辑，不破坏任何既有接口）；
- 新增 `internal/modules/schedule/planner.go`、`planner_collector.go`、`planner_memory.go`、`planner_fallback.go`：
  - 实现 10 项可配置数据源采集器与单次覆盖逻辑；
  - 实现加密笔记解密、SHA-256 防重读、单批预算护栏、两层摘要/画像压缩及排除重整；
  - 实现今日规划生成、采纳落库、排入日历、「我现在该干嘛？」、目标 AI 拆解、无 AI 规则兜底与早间定时调度；
- 在 `cmd/dashbord/main.go` 完成跨模块依赖注入（AI 服务、各数据源 provider、笔记模块解密接口）；
- 编写规划器单元测试（哈希去重 0 调用、数据源开关裁剪、排除树清理、无 AI 降级、加密笔记解密与跳过）。

### Phase 3：前端桌面端、首页工作台与移动端
- 扩展 `web/src/modules/schedule/api.ts` 与 `ScheduleModule.tsx`：新增 `TodayPlanView.tsx`、`GoalsView.tsx`、`WhatNowModal.tsx`、`PlannerSettingsModal.tsx`；
- 在 `web/src/modules/notes/` 目录树与笔记菜单加入 `ai_exclude` 开关与状态标识；
- 在 `web/src/workbench/HomeWidgets.tsx` 与 `HomeModule.tsx` 新增并注册 `TodayFocusWidget`；
- 在 `web/src/mobile/AgendaPage.tsx` 接入移动端今日聚焦卡片与一键打勾。

### Phase 4：端到端验收与回归
- 运行后端全量测试：`go test ./...`
- 运行前端类型检查与构建：`cd web && npm run build`
- 核对关键场景：配置不同数据源组合验证 Prompt 裁剪、验证同一篇笔记修改前后 Token 行为（未改不调 AI）、验证加密笔记自动消化与排除后摘要清除、验证双端同步 0 字节收敛。

---

## 10. 风险与边界对策

| 风险 | 对策 |
|---|---|
| 首次启用历史笔记过多导致 Token 飙升 | 自动增量仅覆盖近 30 天改动笔记，并强制单批篇数（默认 5）与字符上限（默认 16,000）；历史笔记仅通过手动「分批回溯」逐批消化，前端可见进度与随时停止 |
| 加密笔记解锁密码安全边界 | 密码由用户主动开启填写，落盘使用 Dashbord 主密钥加密，接口永不明文回显，同步严格受 `sync_credentials` 开关门控；用户随时可清除，清除后退回仅靠手动解锁顺带消化 |
| AI 幻觉编造不存在的 `todo_id` / `goal_id` | 后端构建本次 Prompt 注入的实体 ID 白名单，解析 AI 返回 JSON 后强制校验，非法 ID 自动清洗或回退为新建待办 |
| 多设备重复触发早间自动规划 | `planner_local.auto_gen_on_this_device` 仅存本机不同步；`daily_plans` 采用按日期的确定性 UUIDv5，即使两台设备离线同日生成，同步后也会合并为单份计划 |
| 被排除笔记的敏感信息残留在个人画像中 | 标记 `ai_exclude` 时立即删除该笔记及子树的 `ai_note_digests`，并置 `ai_user_profile.needs_rebuild = true`，下次或一键重整时仅基于未排除摘要重建画像 |
