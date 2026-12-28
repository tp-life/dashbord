# F1：Dashbord as MCP Server（兼 F5 共用工具底座）专项设计方案

> 状态：已定稿（2026-12-28）—— 对应 [v4-feature-roadmap.md](./v4-feature-roadmap.md) `F1`（P0），同时为 `F3`（自动化动作库）与 `F5`（全域个人知识副驾驶）提供统一的 `ToolRegistry` 底座。

---

## 1. 目标与核心定位

将 Dashbord 已经建成的 `workbench/broker` 能力总线、18 个业务模块和 `dbt_` 作用域令牌体系，通过标准 **Model Context Protocol (MCP)** 暴露给外部 AI 编程/办公代理（Claude Code、Codex、Cursor 等），让外部 Agent 在最小权限和严格隐私红线下，直接检索、阅读、关联并受控写入用户的个人工作台记忆。

### 关键架构决议

1. **统一旗舰侧 `ToolRegistry`**：不强绑改动外部内核 `github.com/tp-life/workbench@v0.6.0`，在旗舰侧构建 `internal/toolregistry`，复用 `go.mod` 中已有的 `github.com/invopop/jsonschema` 从 `modules/*/contract` 结构体反射生成标准 JSON Schema。**F1（MCP Server）、F3（自动化引擎动作目录）与 F5（工作台副驾驶）共用同一套工具定义、Schema、脱敏与权限校验层**。
2. **精选暴露 + 笔记正文受控桥接**：
   - 从当前 46 个 `public` 能力中剔除内部管道/底层运维能力，精选高价值工作台能力，并纳入 F2 新增的 `workbench.search.v1` 与 `workbench.backlinks.v1`；
   - **保持 `notes.get_markdown.v1` 为 `compiled_only`**（不向第三方 ESM 插件放开），由 `ToolRegistry` 内部受控桥接为 `notes_read`，严格拦截 `locked` 加密笔记与 `ai_exclude` 排除笔记。
3. **双传输形态**：
   - 核心：**Streamable HTTP** 挂载于 `/api/mcp`（基于官方 Go MCP SDK `github.com/modelcontextprotocol/go-sdk`）；
   - 本地桥接：**`dashbord mcp-stdio`** 薄代理子命令，自动发现运行中的本机 Dashbord HTTP 端口并转发至 `/api/mcp`（规避 `datadir.ErrLocked` 数据目录锁冲突），仍显式要求 `--token` / `DASHBORD_TOKEN` 鉴权。
4. **v1 原语范围**：以 **Tools** 为核心 + 少量高价值只读 **Resources**（`dashbord://today`、`dashbord://notes/{id}` 等），暂不做 Prompts。

---

## 2. 总体架构

```mermaid
flowchart LR
    CC["Claude Code / Codex / Cursor"] -->|Streamable HTTP + Bearer dbt_| HTTP["/api/mcp (internal/mcp)"]
    CC2["Local stdio MCP Client"] -->|JSON-RPC stdio| CLI["dashbord mcp-stdio 薄代理"]
    CLI -->|HTTP localhost + Bearer dbt_| HTTP

    HTTP --> Auth["Token Auth + Scope Gate + mcp.enabled 检查"]
    Auth --> Reg["internal/toolregistry (F1/F3/F5 共用)"]
    F5["F5 全域副驾驶"] --> Reg
    F3["F3 自动化引擎"] --> Reg

    Reg --> Schema["invopop/jsonschema 反射 Schema"]
    Reg --> Audit["mcp_audit_logs (cache.db 本机)"]
    Reg --> Guard["隐私护栏 (locked / ai_exclude / 禁删 / 禁 privileged)"]
    Guard --> Broker["workbench/broker"]
    Guard --> NoteBridge["受控内部桥接 notes.get_markdown.v1"]
    Broker --> Mods["18 个业务模块 + F2 search/backlinks"]
```

---

## 3. `internal/toolregistry` 统一工具注册层设计

### 3.1 工具描述符模型

```go
package toolregistry

import (
    "context"
    "encoding/json"
)

type RiskLevel string

const (
    RiskRead  RiskLevel = "read"
    RiskWrite RiskLevel = "write" // 仅限新建/追加/状态切换，绝不包含 delete/purge/privileged
)

// ToolSpec 描述一个同时面向 MCP、F5 副驾驶与 F3 自动化的标准工具。
type ToolSpec struct {
    Name         string          // MCP 规范名：去 .v1、点号转下划线，满足 ^[a-zA-Z0-9_-]{1,64}$
    CapabilityID string          // 对应的 Broker 能力 ID（或内部桥接 ID）
    Module       string          // 归属模块 ID，如 "notes"、"schedule"、"workbench"
    Title        string          // 人类可读标题
    Description  string          // 面向 LLM 的清晰调用说明与边界提示
    Risk         RiskLevel       // "read" | "write"
    MCPExposed   bool            // 是否向外部 MCP 暴露
    CopilotRead  bool            // F5 副驾驶只读探索阶段是否可用
    AutoAction   bool            // F3 自动化引擎动作库是否可选
    InputSchema  json.RawMessage // invopop/jsonschema 从 Req 结构体反射生成
    Invoke       func(ctx context.Context, call CallContext, rawArgs json.RawMessage) (any, error)
}

type CallContext struct {
    Channel    string   // "mcp" | "copilot" | "automation"
    TokenID    string   // MCP 令牌 ID（用于审计）
    TokenHint  string   // 令牌脱敏前缀
    Scopes     []string // 授权作用域
    IdemKey    string   // 可选幂等键（F3 自动化多端防重复用）
}
```

### 3.2 工具命名规范与 v1 精选清单

所有工具名严格遵循 `^[a-zA-Z0-9_-]{1,64}$`（兼容 Claude Code / OpenAI Codex / Cursor）：去 `.v1` 后缀，`.` 替换为 `_`。

#### A. 全局底座（依赖 F2，优先暴露）

| MCP 工具名 | 底层能力 | 风险级别 | 说明 |
| --- | --- | --- | --- |
| `workbench_search` | `workbench.search.v1` | `read` | 跨 18 模块聚合检索，支持 `@module` / `#tag` 过滤，返回标准实体标识与摘要 |
| `workbench_related` | `workbench.backlinks.v1` | `read` | 查询任意 `(module, type, id)` 的双向关联实体（被谁引用 + 关联到谁） |

#### B. 知识与效率类读工具（`mcp:read`）

| MCP 工具名 | 底层能力 | 所属模块 | 关键脱敏/隐私规则 |
| --- | --- | --- | --- |
| `notes_search` | `notes.search.v1` | `notes` | 仅搜标题/标签，加锁笔记隐藏标签，不返正文 |
| `notes_read` | `notes.get_markdown.v1`（内部受控桥接） | `notes` | **严禁返回 `locked` 或 `ai_exclude` 正文**，返回结构化错误码 `ERR_NOTE_LOCKED` / `ERR_NOTE_AI_EXCLUDED` |
| `schedule_upcoming` | `schedule.upcoming.v1` | `schedule` | 未来 1–30 天近期日程摘要 |
| `schedule_occurrences` | `schedule.occurrences.v1` | `schedule` | 指定时间区间日程与重复事件展开 |
| `schedule_list_todos` | `schedule.list_todos.v1` | `schedule` | 按智能视图（today/upcoming/overdue/inbox/all）、项目、标签查待办 |
| `projects_list` | `projects.list.v1` | `projects` | 列出项目目录与状态 |
| `projects_get` | `projects.get.v1` | `projects` | 读取单项目概览、里程碑与关联信息 |
| `projects_list_tasks` | `projects.list_tasks.v1` | `projects` | 查询项目看板任务列表 |
| `projects_get_task` | `projects.get_task.v1` | `projects` | 读取单个项目任务详情 |
| `rss_list_articles` | `rss.list_articles.v1` | `rss` | 按订阅源/视图（unread/starred/later/all）/关键词分页查询文章 |
| `rss_article_markdown` | `rss.article_markdown.v1` | `rss` | 按文章 ID 导出完整 Markdown（支持原文/译文/视频章节摘要） |
| `books_list` | `books.list.v1` | `books` | 检索书架电子书元数据与阅读进度（自动隐藏本机绝对路径） |
| `books_highlights` | `books.highlights.v1` | `books` | 按关键词/颜色检索全书架划线与批注 |
| `books_export_annotations` | `books.export_annotations.v1` | `books` | 导出指定书籍按章节聚合的划线批注 Markdown |
| `collect_search` | `collect.search.v1` | `collect` | 支持 `tag:`/`kind:`/`site:`/`source:` 检索收藏夹 |
| `collect_get_card` | `collect.get_card.v1` | `collect` | 读取单条收藏渲染卡片与备注 |
| `practice_today` | `practice.today.v1` | `practice` | 获取今日学习计划与待复习项 |
| `practice_due_summary` | `practice.due_summary.v1` | `practice` | 统计待复习题目与 SM-2 记忆卡片 |
| `codelab_repos` | `codelab.repos.v1` | `codelab` | 读取源码导读仓库与路线进度（隐藏本机路径） |
| `github_inbox_summary` | `github.inbox_summary.v1` | `github` | 读取已缓存通知、待审 PR、关注仓库动态（绝不暴露 Token） |
| `github_stars_search` | `github.stars_search.v1` | `github` | 检索 Star 仓库与个人标签备注 |
| `market_watchlist` | `market.watchlist.v1` | `market` | 读取自选行情分组与标的概览 |
| `warnings_get_summary` | `warnings.get_summary.v1` | `warnings` | 读取指定自我警示条目摘要 |
| `assets_search` | `assets.search.v1` | `assets` | 检索素材元数据（绝不暴露图床密钥） |
| `assets_collections` | `assets.collections.v1` | `assets` | 列出素材合集 |
| `devtools_collections` | `devtools.collections.v1` | `devtools` | 查询已脱敏的接口调试集合（已剔除 Auth Secret 与密文环境变量） |

#### C. 受控写工具（`mcp:write` 或 `mcp:<module>:write`，仅限新建/追加/状态切换）

| MCP 工具名 | 底层能力 | 所属模块 | 写保护约束 |
| --- | --- | --- | --- |
| `notes_create` | `notes.create.v1` | `notes` | 禁止写入已加锁父目录；支持幂等 ID |
| `notes_append` | `notes.append.v1` | `notes` | 禁止向加锁笔记/加锁目录追加；永不回传既有正文；自动落修订快照 |
| `notes_append_daily` | `notes.append_daily.v1` | `notes` | 追加今日/指定日期闪记；多端自动合并 |
| `schedule_create_event` | `schedule.create_event.v1` | `schedule` | 保留过去日期防误写校验 |
| `schedule_create_todo` | `schedule.create_todo.v1` | `schedule` | 新建 GTD 待办 |
| `schedule_toggle_todo` | `schedule.toggle_todo.v1` | `schedule` | 勾选完成或重新打开待办 |
| `projects_create_task` | `projects.create_task.v1` | `projects` | 新建项目看板任务 |
| `projects_update_task` | `projects.update_task.v1` | `projects` | 更新项目任务状态/字段（非删除） |
| `collect_quick_save` | `collect.quick_save.v1` | `collect` | 幂等写入链接/摘录收藏 |
| `practice_create_card` | `practice.create_card.v1` | `practice` | 新建 SM-2 记忆卡片（自动标记来源） |

#### D. 明确排除不暴露给 MCP 的能力

- **内部数据管道**：`rss.extract_page.v1`、`rss.extract_html.v1`、`rss.html_to_markdown.v1`、`rss.sanitize_html.v1`、`collect.lookup_sources.v1`、`codelab.activity.v1`、`schedule.next_occurrence.v1`、`market.note_snapshot.v1`、`practice.resolve_problems.v1`。
- **存储/运维/特权类**：`assets.upload_source/resolve_upload/register_upload`、`deploy.*`、`frp.*`、`localsvc.*`、`host.*` 及一切 `Effect == "privileged"` 能力。
- **所有删除/永久清理动作**与 `notes.decrypt_lock.v1`。

### 3.3 v1 只读 MCP Resources

| Resource URI / Template | MIME Type | 内容说明 | 所需 Scope |
| --- | --- | --- | --- |
| `dashbord://today` | `application/json` | 今日聚合快照（今日日程、到期/逾期/今日待办、待复习闪卡统计、GitHub 未读摘要），供 Agent 开场零步获取当天上下文 | `mcp:read` |
| `dashbord://notes/{id}` | `text/markdown` | 读取指定未加锁且非 `ai_exclude` 笔记正文，遇加锁或排除返回标准 JSON-RPC 错误 | `mcp:read` 或 `mcp:notes:read` |
| `dashbord://projects/{id}` | `application/json` | 指定项目概览、里程碑与活跃任务列表 | `mcp:read` 或 `mcp:projects:read` |

---

## 4. 协议接入与 `dashbord mcp-stdio` 桥接

### 4.1 Streamable HTTP（`/api/mcp`）

- 引入 `github.com/modelcontextprotocol/go-sdk/mcp`，通过 `mcp.NewStreamableHTTPHandler` 挂载于 `/api/mcp`（同时兼容 GET SSE / POST JSON-RPC / DELETE 会话终止）。
- 在 `internal/apphost/token_scopes.go` 注册 `/api/mcp` 路由放行给持有有效 MCP Scope 的 `dbt_` 令牌（仍经过 `panel.Auth` 的 `Host` 白名单校验；非浏览器 MCP 客户端不带 `Origin` 可通过 `CheckSameOrigin`）。
- 每次 `tools/list` 根据**当前令牌持有 Scope + 当前已启用模块 + `mcp.disabled_modules`** 动态裁剪返回的工具列表，客户端不会看到无权调用或已关闭模块的工具。

### 4.2 `dashbord mcp-stdio` 本地薄代理

由于主进程运行时会持有数据目录文件锁（`datadir.ErrLocked`），`dashbord mcp-stdio` **严禁直接打开 SQLite**，仅作为标准输入输出到本机 HTTP 的轻量透明桥接：

1. **端点发现**：优先读取 `--url` / `DASHBORD_URL`；未指定时读取 `<datadir>/runtime.json`（主进程启动时写入 `{ "port": 18080, "pid": ..., "started_at": ... }`，优雅退出时清理）。
2. **显式鉴权**：必须提供 `--token` 或环境变量 `DASHBORD_TOKEN`（`dbt_...`），缺失时立即向 `stderr` 输出配置指引并以非零退出，不做免密旁路。
3. **协议转发**：将 `stdin` 收到的 JSON-RPC 消息按 Streamable HTTP 转发至 `<url>/api/mcp`（附带 `Authorization: Bearer <token>` 与 `Mcp-Session-Id`），响应流写回 `stdout`。

---

## 5. 令牌作用域与安全护栏

### 5.1 新增 `dbt_` Token Scopes（`internal/store/api_tokens.go`）

| Scope ID | 展示名 | 含义 |
| --- | --- | --- |
| `mcp:read` | MCP 全局只读 | 可调用全部已开放的只读 MCP Tools 与 Resources |
| `mcp:write` | MCP 全局受控写 | 在只读外额外允许全部已开放的受控写 Tools（不含删除/特权） |
| `mcp:<module>:read` | 按模块只读（可选） | 如 `mcp:notes:read`、`mcp:schedule:read`，仅开放指定模块读工具 |
| `mcp:<module>:write` | 按模块受控写（可选） | 如 `mcp:notes:write`、`mcp:schedule:write`，仅开放指定模块写工具 |

校验逻辑：`VerifyMCPTool(scopes, tool)` 检查：
- 若 `tool.Risk == RiskRead`：拥有 `mcp:read` 或 `mcp:write` 或 `mcp:<tool.Module>:read` 或 `mcp:<tool.Module>:write` 即可；
- 若 `tool.Risk == RiskWrite`：必须拥有 `mcp:write` 或 `mcp:<tool.Module>:write`；
- 无论何种 Scope，`mcp.enabled` 为 `false`、所属模块未启用、模块在 `mcp.disabled_modules` 中、或能力为 `privileged`，一律拒绝。

### 5.2 隐私与服务器模式红线

1. **加密笔记（Locked）**：
   - `notes_read` 与 `dashbord://notes/{id}` 检查 `note.Locked`；哪怕面板浏览器当前存在 `X-Note-Unlock` 内存解锁会话，MCP 也**绝不读取或解密**，固定返回 `{ "error_code": "ERR_NOTE_LOCKED", "locked": true }`。
2. **AI 排除标记（`ai_exclude`）**：
   - 继承父目录 `ai_exclude` 语义（与 `ListAIExcludedNoteIDs()` 一致），命中时返回 `{ "error_code": "ERR_NOTE_AI_EXCLUDED", "ai_exclude": true }`。
3. **服务器模式（`cfg.IsServer()`）**：
   - `/api/mcp` **默认关闭**（`mcp.enabled` 默认 `false`），必须由管理员在本机/服务器显式开启开关 + 签发 `dbt_` MCP 令牌后方可接入；
   - 同步继承 `DASHBORD_ALLOWED_HOSTS`、`CapGate` 与模块启停状态；
   - 建议单令牌速率限制（如 60 req/min 令牌桶）与单次工具调用超时（沿用 Broker 默认 10s，最大 30s）。

---

## 6. 数据模型与迁移方案（`AGENTS.md §3`）

### 6.1 配置存储（`app_settings`）

| 键名 | 位置 | 结构 | 说明 |
| --- | --- | --- | --- |
| `mcp_local` | 主库 `app_settings` | `{ "enabled": false }` | 本机 MCP 开关，不同步 |
| `mcp_prefs` | 主库 `app_settings` | `{ "disabled_modules": ["market"] }` | 模块暴露过滤偏好，随 `preferences` 同步 |

### 6.2 调用审计表（`cache.db`，宿主缓存表）

不修改冻结的 `legacy_schema.go` 业务模块表，也不升模块业务表版本；在 `internal/store/cache.go` 初始化宿主缓存表 `mcp_audit_logs`，并登记到 `cmd/dashbord/schema_parity_test.go` 的 `hostCacheTables`：

```sql
CREATE TABLE IF NOT EXISTS mcp_audit_logs (
    id           TEXT PRIMARY KEY,
    created_at   DATETIME NOT NULL,
    channel      TEXT NOT NULL DEFAULT 'mcp', -- 'mcp' | 'copilot' | 'automation'
    token_hint   TEXT NOT NULL DEFAULT '',
    tool_name    TEXT NOT NULL,
    module_id    TEXT NOT NULL DEFAULT '',
    risk         TEXT NOT NULL DEFAULT 'read',
    args_summary TEXT NOT NULL DEFAULT '',    -- 脱敏截断 <= 512 字节
    status       TEXT NOT NULL,               -- 'ok' | 'denied' | 'error'
    error_code   TEXT NOT NULL DEFAULT '',
    duration_ms  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_mcp_audit_created ON mcp_audit_logs(created_at DESC);
```

写入时按滚动策略自动清理（仅保留最近 500 条或 7 天内记录），严禁记录原始 Token、密码或完整笔记正文。

---

## 7. 多端同步归属与 8 项检查清单（`AGENTS.md §1`）

### 7.1 同步归属决策

| 数据项 | 归属决策 | 理由 |
| --- | --- | --- |
| `mcp_prefs`（屏蔽/开放的模块列表） | **纳入现有 `preferences` 模块** | 跨设备一致的工具暴露面偏好，无敏感信息 |
| `mcp_local`（`mcp.enabled` 总开关） | **明确排除（本机专属）** | 防止在本机开启 MCP 后意外同步打开公网自托管服务器的 `/api/mcp` |
| `api_tokens`（`dbt_` MCP 令牌） | **明确排除（已排除）** | 令牌本机签发与吊销，泄露不扩散至其他设备 |
| `mcp_audit_logs`（调用审计流水） | **明确排除（本机 `cache.db`）** | 本机运行态访问流水，可随时清空 |

### 7.2 8 项检查清单核对

1. **Outbox 写入钩子**：修改 `mcp_prefs` 时调用 `s.RecordSyncChange("preferences", "pref", "mcp_prefs", false)`，与 `PreferenceSpecs` 的 `ID: "mcp_prefs"` 严格一致；修改 `mcp_local` 严禁调用 `RecordSyncChange`。
2. **严格防回环**：`SyncSaveMCPPrefs` 不触发 `RecordSyncChange`；导出时对 `disabled_modules` 去重排序规范化，保证二次同步上传 0 字节。
3. **弱引用与级联安全**：`disabled_modules` 仅存模块 ID 字符串，不建外键，保留未安装/未启用模块 ID 不报错。
4. **凭据隔离**：`mcp_prefs` 不含任何密钥或本机路径；`dbt_` 令牌与本机端口文件不参与同步。
5. **离线并发收敛**：`mcp_prefs` 沿用 `preferences` 单例偏好标准合并策略（保留较新 LWW 或 `disabled_modules` 规范化合并）。
6. **快照与整机备份往返**：在 `internal/syncer/adapters/preferences.go` 新增 `prefOrderMCP = 95` 的 `singleton` spec，自动覆盖 `ExportAll` / `ExportEntity` / `ApplyRemote` / `RestoreSnapshot`。
7. **实时刷新与文案**：`preferences` 同步应用后沿用现有 `preferences.changed` SSE 刷新；更新 `web/src/components/settings/SyncPane.tsx` 中 `preferences` 的包含/排除说明（注明包含 MCP 模块暴露偏好、排除 MCP 本机开关/令牌/审计日志）；如同步目录黄金快照变化，同步更新 `testdata/sync_catalog.golden.json`。
8. **同步回归测试**：在 `internal/syncer/adapters/preferences_test.go` 补充双设备测试：验证 `mcp_prefs` 双向同步 + 二次同步 0 字节防回环 + 快照恢复往返，且 `mcp_local.enabled` 与 `mcp_audit_logs` 绝不跨设备同步。

---

## 8. 首页组件核对（`AGENTS.md §2`）

本功能**不新增**首页工作台组件，无需修改 `web/src/workbench/homeRegistry.tsx` 与后端 `HomeBlocks()`。

---

## 9. 前端设置页设计

在 `web/src/components/settings/` 新增独立 **「MCP 接入」面板（`MCPSettingsPanel.tsx`）**，并在 `flagshipPanes.tsx` 注册：

1. **服务状态区**：本机 MCP 启用开关（醒目标注「仅对当前设备生效，不同步到其他设备」；服务器模式下附安全提醒）与端点地址展示（如 `http://127.0.0.1:<port>/api/mcp`）。
2. **快捷接入配置生成器**：
   - 一键签发 MCP 令牌（预设「只读推荐 (`mcp:read`)」/「读写 (`mcp:read + mcp:write`)」/「按模块自定义」）；
   - 自动生成并支持一键复制 **Claude Code (`claude mcp add`)**、**Codex (`config.toml`)**、**Cursor (`mcp.json`)** 的 HTTP 与 `dashbord mcp-stdio` 两种配置片段。
3. **暴露能力控制**：按模块开关过滤对外暴露的工具，并可展开预览当前开放的工具与 Resource 清单（带读写风险徽章）。
4. **调用审计日志**：展示最近 100 条本机 MCP 调用记录（时间、令牌尾号、工具名、结果、耗时），支持一键清空。

---

## 10. 分阶段实施与验收用例

### 实施阶段

1. **Phase 1（底座）**：实现 `internal/toolregistry`（含 `invopop/jsonschema` 反射生成、精选清单、`notes_read` 受控桥接与 `mcp_audit_logs` 表）。
2. **Phase 2（协议与鉴权）**：接入 `github.com/modelcontextprotocol/go-sdk`，挂载 `/api/mcp`、扩展 `dbt_` MCP Scopes、实现 `dashbord mcp-stdio` 与 `runtime.json`。
3. **Phase 3（UI 与同步）**：实现 `MCPSettingsPanel.tsx`、`mcp_prefs` 偏好同步接入与单测。

### 关键自动化验收用例

- **Schema 与契约测试**：所有注册工具名满足 `^[a-zA-Z0-9_-]{1,64}$`，JSON Schema 均可被反序列化且与 `modules/*/contract` 字段一致；确认无 `privileged` 或删除类工具混入。
- **权限矩阵测试**：只读令牌调写工具返回拒绝；按模块令牌调跨模块工具返回拒绝；`mcp.enabled=false` 时全部返回 403/拒绝；已关闭模块不出现在 `tools/list`。
- **隐私红线测试**：对加密笔记调用 `notes_read` / `dashbord://notes/{id}` 返回 `ERR_NOTE_LOCKED`（即使面板有解锁态）；对 `ai_exclude` 及其子笔记调用返回 `ERR_NOTE_AI_EXCLUDED`；对加密笔记调 `notes_append` 被拒。
- **审计与同步测试**：每次调用均写入 `mcp_audit_logs` 且不含原始令牌/明文正文；`TestModuleMigrationsMatchFlagshipSchema` 与 `preferences_test.go` 双设备同步测试全部通过。
- **端到端联通验收**：使用真实 Claude Code / Cursor 通过 Streamable HTTP 与 `dashbord mcp-stdio` 完成 `tools/list`、`workbench_search`、`notes_read`、`notes_append_daily` 全链路验证。
