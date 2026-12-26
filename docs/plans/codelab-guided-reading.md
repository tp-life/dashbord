# 源码阅读（Codelab）全局引导与全仓 AI 领读升级设计方案

> 状态：Phase 1 & Phase 2 已实现并通过验证  
> 涉及模块：`modules/codelab`（后端 Go + 前端 React）、`internal/syncer/adapters`、`web/src/components/settings/SyncPane.tsx`

---

## 1. 背景与现状诊断

当前 `modules/codelab` 已经具备基础的仓库克隆/导入、文件树、全文搜索、Go 静态分析、Go/TS 符号跳转、行级笔记、单文件检验与多端同步，但在实际「从零读懂一个开源仓库」的场景下存在四个核心痛点：

1. **冷启动没有全局入口**：打开仓库直接掉进某个文件的三栏代码编辑器；`auto_gen_map` 默认关闭，右侧默认停在空白的「路线」页（要求用户自己想好目标手动输入），不知道该从哪看起。
2. **非 Go 仓库全局能力基本失效**：
   - `AnalyzeRepo`（`modules/codelab/analyzer.go`）只解析 `.go` 文件（且跳过 `_test.go`）。
   - 非 Go 仓库（TS/JS/Python/Rust/Java 等）左侧的 `包图 / 类型 / 入口` 全空且仍占据 Tab 位置。
   - `handleGenRoute` 依赖 `analysis.Files` 校验路径，导致非 Go 仓库生成阅读路线直接失败；`handleGenMap` 仅能看到前 2,500 字 README。
3. **全局引导内容过于单薄**：
   - 「地图」挤在右侧 4 栏窄栏里，仅是一段摘要 + 不可点击跳转的 Mermaid 图。
   - 「路线」只是 `file:line + 一句思考题` 的平铺清单，缺少上下文衔接、代码段高亮与逐步讲解；生成路线时 AI 甚至不看具体源码。
4. **AI 提问隔离在单轮与单文件内**：
   - `POST /repos/{id}/ask` 为单次非流式调用，仅看当前文件或选区，无多轮对话上下文，无法跨文件回答架构与调用链问题，等待体验差。

---

## 2. 已对齐的核心设计决策

| 维度 | 决策结论 |
| --- | --- |
| **语言覆盖** | 全语言通用底座（目录结构、manifest/配置文件、入口候选、README）+ Go/TS 已有深度静态分析叠加增强 |
| **核心产品形态** | **结构化全局导览**（总览 + 讲解式交互路线）+ **全仓多轮 AI 领读**（支持引用跳转代码） |
| **界面视图结构** | 仓库顶部切换 **`[ 总览 | 代码 ]`**；总览页宽屏承载架构/模块/推荐路线，代码页三栏右侧精简为 `导读路线 / AI 领读 / 笔记 / 检验` |
| **冷启动策略** | 秒出 **0-token 静态基础总览** + 显眼「生成 AI 全局导览」主按钮与预设阅读目标；`auto_gen_map` 保持默认关闭、开启后自动触发；老仓库支持一键「继续上次阅读」 |
| **总览深度** | **单页结构化总览（4 块内容）+ 按模块按需生成路线**，不做预先批量生成的多章节 Wiki 文档库 |
| **导读路线升级** | 每步升级为 `标题 + 行范围高亮 + 精读讲解 + 关注要点 + 衔接说明 + 可选思考题`，代码区配备轻量步骤导读条与「追问 AI」快捷入口 |
| **AI 探索与流式** | 基于现有 `workbench/ai` 的 `LLMStreamer` 实现 **SSE 流式输出 + 受控多步按需读文件**（硬预算上限 + 前端可停止生成） |
| **多轮 AI 领读** | 每仓库支持多会话；输入框带智能作用域胶囊（默认「全仓」，选代码/点符号/点路线自动附带当前文件/选区/步骤）；展示折叠查阅轨迹与可点击 `file:line` 跳转；支持存知识卡片 |
| **非 Go 左侧栏** | Go 仓库保留 `文件 / 搜索 / 包图 / 类型 / 入口`；非 Go 仓库隐藏无效 Go Tab，收敛为 `文件 / 搜索 / 结构` |
| **检验与导出联动** | 保留单文件检验不变，轻量新增「按本条路线出题检验」；升级「汇总存为笔记」以导出新版总览、讲解式路线与领读精华 |
| **大仓库与版本护栏** | 全程尊重 `subdir` 聚焦范围；AI 探索强制步数/文件数/字符上限；切换 commit/`subdir` 保留旧导览和进度并展示「版本已变更 · 重新生成」提示 |
| **多端同步与兼容** | 多轮 AI 领读会话纳入 `codelab` 同步模块（剔除工具调用原始文件大文本）；保留旧 `codelab_qa` 记录兼容可读可删 |
| **交付节奏** | 分 **Phase 1（全局引导核心闭环）** → **Phase 2（全仓多轮流式 AI 领读与同步）** 两阶段交付 |

---

## 3. 系统架构与详细设计

### 3.1 全语言仓库画像引擎（Universal Repo Profile）

新增 `modules/codelab/profile.go`，在打开仓库或刷新分析时运行（纯本地文件扫描，**0 token，< 1 秒**），输出语言无关的 `RepoProfile`：

```go
type RepoProfile struct {
    Commit          string            `json:"commit"`
    Subdir          string            `json:"subdir"`
    TotalFiles      int               `json:"total_files"`
    PrimaryLanguage string            `json:"primary_language"` // 如 "Go" / "TypeScript" / "Python" / "Rust"
    Languages       []LangStat        `json:"languages"`        // 按文件数/体积排序的语言分布
    TechStack       []string          `json:"tech_stack"`       // 基于 manifest 识别的框架/工具栈标签
    TopDirs         []DirSummary      `json:"top_dirs"`         // 1-2 层目录概览（文件数、主要语言、代表文件）
    Manifests       []ManifestSnippet `json:"manifests"`        // go.mod / package.json / Cargo.toml / pyproject.toml 等关键内容节选
    EntryCandidates []EntryCandidate  `json:"entry_candidates"` // 启发式入口候选（main.*, cmd/*, src/index.*, app.*, manage.py 等）
    ReadmeExcerpt   string            `json:"readme_excerpt"`   // README 前 3500 runes
    PresetGoals     []PresetGoal      `json:"preset_goals"`     // 基于技术栈/入口生成的 3-5 个零成本预设阅读目标
    HasGoAnalysis   bool              `json:"has_go_analysis"`  // 是否有 Go 深度静态分析结果
    AnalyzedAt      int64             `json:"analyzed_at"`
}
```

- **路径范围**：全程以 `repo.Subdir` 为根（未设置时为仓库根），复用 `browse.go` 忽略规则（跳过 `.git`、`node_modules`、`vendor`、`dist`、`target`、`__pycache__` 等构建产物目录）。
- **缓存方式**：复用 `cache.db` 中的 `codelab_analysis` 表，使用独立缓存键 `profile|v1|<repoID>|<commit>|<subdir>`，可随时重建，**不同步**。
- **Go/TS 深度叠加**：
  - Go 仓库仍执行现有 `AnalyzeRepo`，将包/核心类型/入口/调用链统计注入 AI 上下文，并保留左侧 `包图 / 类型 / 入口` 和 `SymbolPanel`。
  - TS/JS 仓库继续复用现有 `tsNavigator`（TS 7 原生 LSP）提供悬停、定义、引用、语义高亮，并为左侧「结构」Tab 提供当前文件符号列表能力。

---

### 3.2 受控多步 AI 仓库探索引擎与 SSE 流式输出

`workbench/ai` 的 `LLMStreamer` 接口签名为：

```go
Stream(ctx context.Context, req ai.Request, onDelta func(string)) (ai.Result, error)
```

该接口不绑定特定厂商的原生 tool-calling schema。为兼容用户可能配置的任意 OpenAI/Anthropic/第三方 Provider，新增 `modules/codelab/explorer.go`，实现**厂商无关的受控多步探索循环**：

1. **探索阶段（Bounded Inspect Loop）**：
   - 首轮给模型提供 `RepoProfile` 紧凑摘要（Go 仓库附加 `formatAnalysisSummary`）+ 用户任务（生成总览 / 生成路线 / 领读问答）+ 当前选区/步骤上下文（若有）。
   - 允许模型以约定 JSON 块发起只读仓库动作：
     - `{"action": "list_dir", "path": "src/core"}`
     - `{"action": "search", "query": "NewRouter", "path_prefix": ""}`
     - `{"action": "read_file", "path": "cmd/main.go", "start_line": 1, "end_line": 160}`
     - `{"action": "go_symbol", "name": "Engine.Run"}`（仅 Go 仓库可用，返回定义 + 1 跳调用链）
     - `{"action": "done"}`（信息充足，进入最终生成）
   - 后端通过 `resolveSafeRepoPath` 并校验 `repo.Subdir` 边界后执行本地只读查询，结果截断后回喂给下一轮。
2. **硬预算护栏**：
   - `MaxRounds = 4`（总览/路线默认 2–3 轮，复杂问答最多 4 轮）
   - `MaxFilesRead = 8`（去重计数）
   - `MaxReadRunes = 24000`（单次请求累计读入源码上限，单文件单次最多 250 行）
   - 任一预算触顶即自动收口进入最终回答阶段，不报错中断。
   - 全程传递 `r.Context()`，前端点击「停止生成」中止 HTTP 连接时立即取消上游 LLM 流。
3. **最终输出阶段（SSE 流式推送）**：
   - 统一采用 `text/event-stream`：
     - `event: status`：`{"phase":"profiling"|"exploring"|"generating","message":"正在查阅 cmd/main.go..."}`
     - `event: trace`：`{"action":"read_file","target":"cmd/main.go:1-120","summary":"读取入口文件"}`
     - `event: delta`：`{"text":"..."}`（用于 AI 领读对话正文实时流式渲染）
     - `event: done`：`{...}`（包含已持久化的完整结果对象与解析出的 `citations`）
     - `event: error`：`{"error":"..."}`

---

### 3.3 Phase 1：全局总览 + 讲解式导读路线 + 非 Go 适配 + 路线检验

#### A. 结构化全局总览（扩展 `codelab_maps`）

在 `codelab_maps` 新增 `guide_json` 列（见第 4 节迁移 v2），同时保持原有 `one_liner`、`summary_md`、`mermaid` 字段填充，确保旧客户端/旧导出完全兼容：

```go
type CodelabGuide struct {
    Subdir            string              `json:"subdir,omitempty"`
    TechStack         []string            `json:"tech_stack,omitempty"`
    EntryFiles        []GuideEntry        `json:"entry_files,omitempty"`        // {path, line, role}
    Modules           []GuideModule       `json:"modules,omitempty"`            // {name, role, key_files[], suggested_goal}
    DiagramLinks      []GuideDiagramLink  `json:"diagram_links,omitempty"`      // {label, path, line} 与 Mermaid 节点对应的可点击索引
    RecommendedRoutes []GuideRoutePreset  `json:"recommended_routes,omitempty"` // {title, goal, difficulty, est_min}
    ExploredFiles     []string            `json:"explored_files,omitempty"`     // 本次生成实际查阅的文件列表
}
```

- **路径校验**：生成完成后，后端基于当前仓库 `repoTree`（受 `subdir` 约束）校验 `entry_files`、`modules[].key_files`、`diagram_links` 中的路径，剔除幻觉路径；Go 文件若给符号名则自动校准行号。
- **架构图可点击跳转**：在总览页的 `MermaidFigure` 下方/右侧渲染关联的 `DiagramLinks` 芯片列表，同时为 Mermaid 渲染容器绑定轻量文本匹配点击代理（命中 `DiagramLinks.label` 或 `path` 时直接跳转代码），无需修改 `modules/notes` 的 Mermaid 渲染插件即可实现点图跳源码。

#### B. 讲解式导读路线（向后兼容扩展 `codelab_routes.steps_json`）

现有 `CodelabRouteStep` 结构扩展为向后兼容超集（旧路线记录缺少新字段时前端自动降级正常展示）：

```go
type CodelabRouteStep struct {
    Title       string   `json:"title,omitempty"`        // 步骤标题（如「请求进入路由器」）
    File        string   `json:"file"`
    Symbol      string   `json:"symbol,omitempty"`
    Line        int      `json:"line"`
    EndLine     int      `json:"end_line,omitempty"`     // 推荐高亮的结束行（0 表示单行）
    Guide       string   `json:"guide,omitempty"`        // 2-4 句精读讲解：做什么、为何重要
    Transition  string   `json:"transition,omitempty"`   // 与上一步的衔接说明
    FocusPoints []string `json:"focus_points,omitempty"` // 2-3 条具体关注要点
    Question    string   `json:"question,omitempty"`     // 可选思考/自检题
    EstMin      int      `json:"est_min"`
}
```

- **全语言路径校验**：重构 `modules/codelab/context.go` 中的 `validRouteSteps`，改为针对 `repoTree` 真实文件列表校验（不再仅校验 Go 的 `analysis.Files`）；行号限制在文件实际总行数内；若为 Go 仓库则继续用 `analysis.Symbols` 做精确行号对齐。
- **探索后再规划**：生成路线时先跑 2–3 轮受控探索读关键源码再输出步骤，显著降低「编造文件名/行号」与「讲解空泛」问题。

#### C. 前端 `[ 总览 | 代码 ]` 视图与精读交互

1. **顶部视图切换**：在 `RepoReader.tsx` 顶栏新增分段切换 **`[ 总览 | 代码 ]`**。
   - **默认落点逻辑**：
     - 若仓库无 `localStorage` 上次阅读记录且未完成任何路线步骤 → 默认落在 **`总览`**；
     - 已有阅读进度的仓库 → 可落在上次视图，并在总览页顶部提供显眼的 **`继续上次阅读（file / 路线步骤）`** 卡片。
2. **总览视图（新增 `RepoOverview.tsx`）**：
   - 顶部：仓库定位（AI `one_liner` 或静态技术栈摘要）+ `生成 / 重新生成 AI 全局导览` 主按钮（流式展示探索进度）+ 版本变更提示条（commit/`subdir` 不匹配时保留旧内容并提示重新生成）。
   - 区域 1：**关键入口直达**（静态入口候选 + AI 精选入口，点击切到 `代码` 并定位文件）。
   - 区域 2：**核心模块划分卡片**（名称、职责、关键文件点击直跳、以及一键「为该模块生成导读路线」）。
   - 区域 3：**架构与数据流图**（宽屏展示 `MermaidFigure` + 可点击节点/文件跳转索引 + 精炼文字说明）。
   - 区域 4：**阅读路线中心**（已有路线进度卡 + AI/静态推荐的 3–5 条阅读目标一键生成）。
3. **代码视图（重构 `RepoReader.tsx`）**：
   - **左侧栏自适应**：
     - Go 仓库（`profile.has_go_analysis`）：`文件 / 搜索 / 包图 / 类型 / 入口`。
     - 非 Go 仓库：`文件 / 搜索 / 结构`（新增 `StructurePanel.tsx`：展示识别出的入口文件、核心配置文件、顶层目录导航，以及当前文件大纲/说明）。
   - **中间代码区增强**：
     - 跟随路线阅读时，利用 `CodeEditor` 已有的 `activeRange={{ from: step.line, to: step.end_line }}` 自动高亮当前步骤目标代码段。
     - 代码区顶部/底部展示紧凑 **步骤导读条（`RouteStepBar.tsx`）**：`← 上一步 | 步骤 3/8：标题 | 下一步 → | 标记完成 | 追问 AI`（可折叠/展开本步 `guide` 与 `focus_points`），无需频繁切换右侧 Tab。
   - **右侧栏精简为 4 Tab**：`导读路线` / `AI 领读`（Phase 1 保留现有提问并在 Phase 2 升级为多轮流式领读）/ `笔记` / `检验`。

#### D. 路线检验与导出笔记联动

- **按路线出题检验**：在路线卡片与 `QuizPanel` 中增加「按本条路线检验」入口。后端 `handleQuiz` 接受可选参数 `route_id`：
  - 汇总该路线覆盖的关键文件代码片段（总上限 12,000 runes，按步骤均分窗口）生成 3 道串联式理解题；
  - 持久化复用 `codelab_quizzes` 表，以 `file = "route:" + routeID` 作为规范键，ID 仍为确定性 `CodelabQuizID(repoID, "route:"+routeID)`，天然兼容现有同步、批改与「制成知识卡片」链路。
- **汇总存为笔记（`handleExportNote`）**：更新 Markdown 生成逻辑，输出新版结构化总览（技术栈、核心模块、入口、架构图）、讲解式路线（含每步讲解、思考题与用户心得）、行级笔记，以及 Phase 2 接入后的领读会话精选。

---

### 3.4 Phase 2：全仓多轮流式 AI 领读

#### A. 会话与消息模型

新增两张主库表（见第 4 节迁移 v3）：
- `codelab_chat_sessions`：按仓库隔离的多会话，自动用首条问题提炼标题（可重命名/删除）。
- `codelab_chat_messages`：有序消息记录（`user` / `assistant`），保存：
  - `scope_json`：该轮提问时的作用域上下文（`mode: "repo" | "file" | "selection" | "route_step"`、`file`、`start_line`、`end_line`、`route_id`、`step_index`、`symbol`）。
  - `citations_json`：从回答中解析并经仓库文件树验证过的引用列表 `[{path, start_line, end_line, label}]`。
  - `trace_summary_json`：仅保存轻量摘要（如 `[{"action":"read_file","target":"pkg/raft/node.go:1-120"}]`，**不保存**读入的原始源码全文，保证数据库与同步体积轻量）。

#### B. 多轮上下文组装与流式问答

`POST /api/codelab/repos/{id}/chats/{sessionId}/messages`（SSE 响应）：
1. 写入 `user` 消息并记录同步变更；
2. 组装上下文：系统提示词 + `RepoProfile` 摘要 + 最近 N 轮历史对话（按 token 预算滑动窗口截断，默认保留最近 6 轮）+ 本轮 `scope` 附带代码片段（若有）；
3. 若 `scope.mode == "repo"` 或问题涉及跨文件调用/架构，启动 `explorer.go` 进行受控多步读文件，实时推送 `event: status` / `event: trace`；
4. 流式生成回答并实时推送 `event: delta`；
5. 完成后正则提取并校验回答中的 `path:line` / `path:start-end` 引用，写入 `assistant` 消息、记录同步变更，并推送 `event: done`。

#### C. 前端 AI 领读面板（`ChatGuidePanel.tsx`）

- 顶部：会话下拉切换 + `+ 新对话` + 删除当前会话；若有旧 `codelab_qa` 历史记录，底部/下拉提供「历史单轮问答（只读/可删/可存卡片）」分组，不丢历史数据。
- 消息流：
  - 每条 AI 回复顶部显示可折叠的 **「AI 查阅了 N 个文件」** 轨迹胶囊；
  - 正文 Markdown 中所有 `path:line` 引用渲染为可点击代码徽章，点击直接切到代码视图并定位高亮；
  - 每条回答支持「存为知识卡片」（复用 `practice.generate_cards.v1`）。
- 输入区：
  - 上方展示智能作用域胶囊：默认 **`全仓`**；当用户在编辑器选中代码、点击符号菜单、或点击路线导读条的「追问 AI」时，自动附带 **`当前文件 / 第 X-Y 行 / 步骤 N`**，点 `×` 一键回退到纯全仓。
  - 生成中发送按钮切换为 **`停止生成`**（触发 `AbortController.abort()`）。

---

## 4. 数据库迁移与多端同步设计（强制规范检查）

### 4.1 数据库迁移（严格遵循 `AGENTS.md` 第 3 节）

只修改 `modules/codelab/migrations.go` 的 `Migrations()` 追加新版本，**不修改 v1，不修改 `internal/store/legacy_schema.go`，不升 `store.SchemaVersion`**：

- **Version 2（Phase 1）**：
  ```sql
  ALTER TABLE codelab_maps ADD COLUMN guide_json TEXT NOT NULL DEFAULT '';
  ```
- **Version 3（Phase 2）**：
  ```sql
  CREATE TABLE IF NOT EXISTS codelab_chat_sessions (
      id         TEXT PRIMARY KEY,
      repo_id    TEXT NOT NULL,
      commit_sha TEXT NOT NULL DEFAULT '',
      subdir     TEXT NOT NULL DEFAULT '',
      title      TEXT NOT NULL DEFAULT '',
      created_at INTEGER NOT NULL,
      updated_at INTEGER NOT NULL
  );
  CREATE INDEX IF NOT EXISTS idx_codelab_chat_sessions_repo
      ON codelab_chat_sessions(repo_id, updated_at DESC);

  CREATE TABLE IF NOT EXISTS codelab_chat_messages (
      id                 TEXT PRIMARY KEY,
      session_id         TEXT NOT NULL,
      repo_id            TEXT NOT NULL,
      role               TEXT NOT NULL,
      content            TEXT NOT NULL,
      scope_json         TEXT NOT NULL DEFAULT '',
      citations_json     TEXT NOT NULL DEFAULT '[]',
      trace_summary_json TEXT NOT NULL DEFAULT '[]',
      created_at         INTEGER NOT NULL
  );
  CREATE INDEX IF NOT EXISTS idx_codelab_chat_messages_session
      ON codelab_chat_messages(session_id, created_at ASC);
  ```

> 说明：不新增跨模块外键；缓存表 `codelab_analysis` 仍在 `CacheUpSQL`（`cache.db`），无需新增缓存表。迁移后必须通过 `go test ./cmd/dashbord -run TestModuleMigrationsMatchFlagshipSchema`。

### 4.2 多端同步归属与 8 项检查清单（严格遵循 `AGENTS.md` 第 1 节）

- **同步归属**：全部纳入现有同步模块 **`codelab`**（`SyncModCodelab`），不新增独立同步模块。
- **纳入同步的数据**：
  1. `map`（已有）：payload 新增 `guide_json` 字段；旧端忽略未知字段，新端兼容空字符串。
  2. `route`（已有）：`steps_json` 向后兼容新增字段，无需改同步实体类型。
  3. `quiz`（已有）：路线检验复用 `file = "route:" + routeID` 键，沿用现有 `mergeQuiz` 逻辑。
  4. `chat_session`（Phase 2 新增）：同步 `id, repo_id, commit_sha, subdir, title, created_at, updated_at`。
  5. `chat_message`（Phase 2 新增）：同步 `id, session_id, repo_id, role, content, scope_json, citations_json, trace_summary_json, created_at`。
  6. `qa`（已有）：继续保留同步与删除，确保历史问答不丢失。
- **明确排除（不同步）的数据及原因**：
  1. `RepoProfile` 静态画像缓存（存于 `cache.db` 的 `codelab_analysis`）：可由本地源码秒级再生，属于可再生缓存。
  2. AI 多步探索过程中读入的原始源码片段与运行态 SSE 进度：属于临时运行态与大体积中间数据，仅保留轻量的 `trace_summary_json` 文件名摘要。
  3. 前端视图状态（当前在总览还是代码页、上次打开的文件路径 `localStorage`）：本机 UI 瞬态偏好。

**8 项同步落地清单**：
1. **Outbox 钩子一致**：新增/重命名/删除会话、写入用户/AI 消息均调用 `RecordSyncChange("codelab", "chat_session"|"chat_message", id, deleted)`；`DeleteCodelabRepo` 级联删除并写出 `chat_session`、`chat_message` 墓碑；`DeleteCodelabChatSession` 级联写出下属 `chat_message` 墓碑。
2. **防回环**：所有 `SyncUpsertChatSession` / `SyncDeleteChatSession` / `SyncUpsertChatMessage` / `SyncDeleteChatMessage` 严禁调用 `RecordSyncChange`；导出 payload 规范化空 JSON 为 `""` / `"[]"`，确保收敛后二次同步上传 **0 字节**。
3. **弱引用与级联安全**：不设硬外键，允许 `chat_message` 在 `chat_session` 到达前乱序合入，前端按 `session_id` 容错聚合。
4. **凭据与本机路径隔离**：`guide_json`、`steps_json`、`citations_json`、`trace_summary_json` 中所有文件路径一律为相对仓库根的 POSIX 路径，严禁写入 `local_dir` 绝对路径或任何 AI API Key。
5. **离线并发收敛**：
   - `chat_session` 采用标准 LWW（`ApplyStandardLWW`）；
   - `chat_message` 每条消息使用独立不可变 UUID（只增或随会话级联删），双端离线同会话续写时天然按 `created_at` 并集合并、互不覆盖。
   - `map` 沿用「较新的 `CreatedAt` 胜出」策略，合入时携带 `guide_json`。
6. **快照与整机备份往返**：完善 `CodelabAdapter` 的 `ExportAll`、`ExportEntity`、`ApplyRemote`、`RestoreSnapshot`，完整覆盖 `chat_session` / `chat_message` 及 `map.guide_json`。
7. **实时刷新与 UI 文案**：沿用现有 `"codelab.changed"` 事件通知前端刷新（同步检查 `TestSyncCatalogMatchesPreRegistrySnapshot`）；同步更新 `web/src/components/settings/SyncPane.tsx` 中 `codelab` 的 `include` / `exclude` 文案（补充「AI 领读会话」纳入、「静态画像与探索过程原文」排除）。
8. **同步回归测试**：在 `internal/syncer/adapters/codelab_test.go` 补充双设备模拟测试，覆盖 `guide_json` 同步、讲解式路线步骤同步、路线检验同步、多轮会话双端离线并发新增消息合并、删除仓库/会话级联墓碑、二次同步 0 字节防回环、快照恢复往返。

> 首页组件检查（`AGENTS.md` 第 2 节）：本次不新增首页块 ID，继续复用已有 `codelab-reading`（无需改动 `homeRegistry.tsx` / `home_blocks.go`）。

---

## 5. HTTP API 变更清单（挂载在 `/api/codelab`）

| 阶段 | 方法与路径 | 类型 | 说明 |
| --- | --- | --- | --- |
| Phase 1 | `GET /repos/{id}/profile` | 新增 | 获取/触发 0-token 全语言仓库画像（支持 `?refresh=1`） |
| Phase 1 | `POST /repos/{id}/map` | 升级 | 支持 SSE 流式进度（`Accept: text/event-stream`）与 JSON 兼容模式；多步探索后生成结构化 `guide_json` + `one_liner` + `mermaid` + `summary_md` |
| Phase 1 | `POST /repos/{id}/routes` | 升级 | 支持 SSE 流式进度与 JSON 兼容模式；全语言可用，多步读源码后生成讲解式 `steps_json`（支持传 `goal` 与可选 `module_name`/`focus_files`） |
| Phase 1 | `POST /repos/{id}/quiz` | 扩展 | 新增可选 `route_id`，支持按路线覆盖的关键文件出题与批改 |
| Phase 1 | `POST /repos/{id}/export-note` | 升级 | 导出新版结构化总览、讲解式路线、心得与标注笔记 |
| Phase 2 | `GET /repos/{id}/chats` | 新增 | 列出仓库下的多轮领读会话 |
| Phase 2 | `POST /repos/{id}/chats` | 新增 | 创建新领读会话 |
| Phase 2 | `PATCH /chats/{sessionId}` | 新增 | 重命名会话 |
| Phase 2 | `DELETE /chats/{sessionId}` | 新增 | 删除会话及消息（级联同步墓碑） |
| Phase 2 | `GET /chats/{sessionId}/messages` | 新增 | 获取会话消息列表 |
| Phase 2 | `POST /chats/{sessionId}/messages` | 新增 | 发送问题并以 SSE 流式返回探索轨迹、流式正文与可点击代码引用 |

---

## 6. 分阶段实施计划与验收标准

### Phase 1：全局引导核心闭环

**后端任务**
1. 新增 `modules/codelab/profile.go`：全语言仓库画像、入口识别、manifest 提取、预设阅读目标、`cache.db` 缓存与 `GET /repos/{id}/profile`。
2. 新增 `modules/codelab/explorer.go`：受控多步仓库只读探索循环、硬预算控制、安全路径与 `subdir` 校验、SSE 推送辅助。
3. 升级 `modules/codelab/migrations.go`（Version 2：`codelab_maps.guide_json`）、`store.go`、`sync_adapter.go`。
4. 升级 `handleGenMap`、`handleGenRoute`、`validRouteSteps`（全语言文件校验 + Go 符号行号校准）、`handleQuiz`（支持 `route_id`）、`handleExportNote`。
5. 补充单元测试与双设备同步测试（`modules/codelab/*_test.go`、`internal/syncer/adapters/codelab_test.go`）。

**前端任务**
1. 扩展 `modules/codelab/web/src/api.ts`（含 SSE fetch 流解析辅助与 `AbortSignal` 支持）。
2. 新增 `RepoOverview.tsx`（宽屏 4 块结构化总览 + 静态 0-token 冷启动 + 一键续读 + Mermaid 点击跳转代理）。
3. 新增 `RouteStepBar.tsx`（代码区轻量步骤导读条 + 上下步切换 + 标记完成 + 追问 AI）与 `StructurePanel.tsx`（非 Go 左侧栏「结构」Tab）。
4. 重构 `RepoReader.tsx`：顶部 `[ 总览 | 代码 ]` 切换、非 Go 左侧栏自适应、路线步骤 `activeRange` 行段高亮、右侧精简为 4 Tab、路线卡片支持讲解/关注点/按路线检验。

**Phase 1 验收标准**
- 打开任意 **非 Go 仓库**（如 TypeScript / Python / Rust 仓库）：1 秒内呈现基础总览；左侧无报错/空 Go Tab；可成功一键生成全局导览与讲解式阅读路线，点击任何入口、模块文件、架构图索引、路线步骤均可精准跳到代码并高亮行段。
- 打开 **Go 仓库**：保留全部既有包图/类型/入口/调用链体验，并获得新版总览与讲解式路线。
- 切换 commit 或 `subdir` 后旧导览与路线保留可读并提示重新生成。
- 路线完成后可一键「按本条路线出题检验」并支持存为知识卡片；「汇总存为笔记」完整导出新版内容。
- 全部测试通过：
  - `go test ./modules/codelab/... ./internal/syncer/adapters/...`
  - `go test ./cmd/dashbord -run "TestModuleMigrationsMatchFlagshipSchema|TestSyncCatalogMatchesPreRegistrySnapshot|TestFrontend"`
  - 前端类型检查与构建通过。

---

### Phase 2：全仓多轮流式 AI 领读与同步

**后端任务**
1. 升级 `modules/codelab/migrations.go`（Version 3：`codelab_chat_sessions` + `codelab_chat_messages`）。
2. 新增 `modules/codelab/store_chat.go`、`modules/codelab/chat.go`（会话 CRUD、多轮窗口截断、多步探索 SSE 流式问答、引用提取与仓库路径校验）。
3. 扩展 `modules/codelab/sync_adapter.go`（新增 `chat_session` / `chat_message` 同步与级联墓碑）、更新 `web/src/components/settings/SyncPane.tsx` 文案。
4. 补充双设备并发合并、防回环 0 字节、快照恢复回归测试。

**前端任务**
1. 新增 `ChatGuidePanel.tsx` 替换原单轮 `qa` 面板：多会话管理、智能作用域胶囊（全仓 / 当前文件 / 选区 / 路线步骤）、查阅轨迹折叠条、流式渲染与「停止生成」、正文 `path:line` 可点击代码跳转、回答「存为知识卡片」。
2. 打通编辑器选区、符号弹窗与 `RouteStepBar` 的「追问 AI」入口直达多轮领读。
3. 保留旧 `codelab_qa` 历史记录只读/可删/可存卡片入口。

**Phase 2 验收标准**
- 在「全仓」作用域下提出跨文件架构问题（如「请求是如何从路由流转到存储层的？」），AI 能自主查阅多个文件并实时流式回答，顶部可展开查阅轨迹，点击回答中的 `file:line` 徽章直接跳转并定位代码，支持连续追问与中途停止。
- 选中代码或点击路线导读条「追问 AI」时，自动带上对应上下文胶囊并可一键切回全仓。
- 双设备模拟同步测试全绿（含离线同会话并发续写合并、删除仓库/会话级联清理、二次同步 0 字节、快照恢复往返），且旧 `codelab_qa` 数据完整保留。
