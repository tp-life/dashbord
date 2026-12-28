# Dashbord v4+ 高价值功能演进路线图与总体设计

> 进度（2026-12-28）　F1–F5 已有专项设计。F6、F7 首轮实现已进入验证，具体交付范围、同步归属和待验收项见 [P2 实施与验收](./v4-p2-implementation.md)。方案定稿和正式发布分别跟踪。

## 1. 背景与定位

经过 `v0.1`–`v0.6` 连续架构收敛，Dashbord 已形成完备的模块化底座：

- **18 个物理隔离的业务模块**（单根 `go.mod`，Go/TS 边界门禁清零锁定）；
- **76 个模块声明后端契约能力**（其中 **46 个 `public`**、**30 个 `compiled_only`**，`Effect` 为 `read | write | privileged`）与 **18 个前端插槽**；
- **22 个模块统一 E2EE 多端同步** + **Tier 2 结构化模块数据底座（`module_records` + 加密 Blob）**；
- **全局服务层**：AI（LLM 流式 / Vision / ASR / TTS）、三轨音频/视频媒体中心、`events.Bus`、Web Push、`dbt_` 作用域 API Token、`Idempotency-Key` 持久化中间件；
- **多端触达**：Web / PWA、Tauri v2 桌面端、Chrome MV3 扩展 v1.5、ESM 插件与托管连接器。

后续功能演进的核心原则是：**不再横向堆叠孤立模块，而是充分复用已建成的能力总线、事件总线与多端底座，把 18 个模块编织成协同工作的「个人 OS」**。

---

## 2. 全局架构共识（P0–P1 共性底座决议）

在细化 `F1`–`F5` 过程中确立了以下跨方向统一约束：

1. **一等运行形态**：以**本机桌面/Web + 多端 E2EE 同步**（手机 PWA / 多台电脑）为一等公民，服务器模式保持严格安全降级（`CapGate`、SSRF `net.private` 拦截、对外入口默认显式开关）。
2. **两大可复用基础层（P0 支撑 P1）**：
   - **旗舰统一 `ToolRegistry`（F1）**：不强绑改造外部内核 `github.com/tp-life/workbench@v0.6.0`，在旗舰侧基于 `invopop/jsonschema` 反射生成标准 JSON Schema，精选暴露能力并受控桥接笔记正文读取（保持 `notes.get_markdown.v1` 为 `compiled_only` 不向第三方 ESM 插件放开）；**同时服务 F1 MCP Server、F3 自动化动作库与 F5 全域副驾驶**。
   - **统一实体标识 `EntityRef(module, type, id)` + 聚合检索与反向引用底座（F2）**：统一映射 `UiLink`，沉淀 `workbench.search.v1` 与 `workbench.backlinks.v1`，供 `⌘K`、F1 MCP 与 F5 副驾驶共用。
3. **统一隐私与安全红线**：
   - 外部 MCP、自动化引擎与全域副驾驶**一律禁止读取 `locked` 加密笔记与 `ai_exclude` 排除笔记**，且**永久禁止 `Effect == "privileged"` 与删除/彻底清理类操作**；
   - 设备敏感开关与外发渠道（`mcp.enabled`、`push_webhooks`、`automation_local`、`briefing_local` 定时任务）**严格本机专属、排除同步**，防止本机操作意外暴露公网服务器或造成多端重复推送/重复扣费。
4. **首页块零侵入（`AGENTS.md §2`）**：`F1`–`F5` 均**不新增**独立首页工作台组件（晨间简报直接集成进现有「今日」卡片与日程「今日」页），不改动 `homeRegistry.tsx` 与 `HomeBlocks()`。
5. **数据库合规（`AGENTS.md §3`）**：可再生索引与本机审计/执行日志/临时缓存（`mcp_audit_logs`、`entity_refs`、`automation_runs`、`morning_briefings`、`copilot_*`）统一落盘 `cache.db`（宿主缓存表登记至 `hostCacheTables`，或模块表走 `CacheUpSQL`）；模块新增持久化表仅追加模块 `Migrations()` vN+1，绝不改动已冻结的 `legacy_schema.go`。

---

## 3. 功能方向总览与优先级矩阵

| 编号 | 功能方向 | 核心价值 | 依托底座 | 优先级 | 细化状态与专项方案 | 同步归属结论（`AGENTS.md §1`） |
| --- | --- | --- | --- | --- | --- | --- |
| F1 | **Dashbord as MCP Server** | 让 Claude Code / Codex / Cursor 直接读写个人工作台记忆 | `internal/toolregistry`、`workbench/broker`、`apitokens`、官方 Go MCP SDK | P0 | **已定稿** → [mcp-server.md](./mcp-server.md) | `mcp_prefs` 入 `preferences`；`mcp.enabled` / `dbt_` 令牌 / `mcp_audit_logs` 严格本机不同步 |
| F2 | **全域检索（⌘K 全覆盖）+ 跨模块反向引用图谱** | 后端聚合检索补齐全部 18 模块（含 `warnings`），盘活跨模块双向关联 | `GET /api/search`、`workbench.search.v1`、`entity_refs`（`cache.db`）、`UiLink` | P0 | **已定稿** → [global-search-backlinks.md](./global-search-backlinks.md) | 全部明确排除（检索实时查询，`entity_refs` 为 `cache.db` 可再生派生索引） |
| F3 | **统一推送中心扩容 + 轻量个人自动化引擎** | 多渠道主动触达（Web Push / 桌面 / Webhook）+ 事件驱动自动化联动 | `events.Bus`、`modules/push`、`ToolRegistry`、`module_records` | P1 | **已定稿** → [push-automation.md](./push-automation.md) | 自动化规则走 `module_records` 同步、RSS `notify` 规则入 `rss`；订阅/Webhook/免打扰/本机开关/执行日志不同步 |
| F4 | **知识沉淀流水线、全模块周报与有声晨间简报** | 书籍/源码/阅读一键转 SM-2 闪卡；全模块 `WeeklyReporter` + 月/季汇总 + 3 分钟有声晨报 | `PracticeCard` 溯源、`planner_collector`、`WeeklyReporter`、AI TTS + 三轨媒体中心 | P1 | **已定稿** → [knowledge-pipeline-briefing.md](./knowledge-pipeline-briefing.md) | 闪卡入 `practice`、归档笔记入 `notes`、规划/简报版块音色偏好入 `preferences`；定时预生成与音文缓存本机不同步 |
| F5 | **工作台级全域个人知识副驾驶** | 泛化 `codelab` 厂商无关工具循环至全工作台，右侧停靠 + 受控写确认 | `ToolRegistry`、`workbench.search/backlinks`、`workbench/ai`、右侧停靠 Dock | P1 | **已定稿** → [workbench-copilot.md](./workbench-copilot.md) | 对话历史本机留存不同步；通过「确认写清单」与「存为笔记/提炼闪卡」沉淀至对应业务模块同步 |
| F6 | **研发与运维闭环补强** | GitHub→Codelab、Codelab→Devtools、行情组合复盘、产物自动 GC、统一 SSH 池与审计日志 | `deploy`/`localsvc`/`github`/`codelab`/`devtools`/`market` | P2 | [首轮实现与验收](./v4-p2-implementation.md) | 审计日志/运行态指标明确排除同步；配置与复盘笔记归原模块 |
| F7 | **端侧体验升维与生态文档冷启动** | 扩展 SPA 划线恢复/离线队列/浏览期召回、桌面快速捕手浮窗、PWA 离线写队列、官方扩展目录与文档刷新 | Chrome MV3 扩展、Tauri v2、`Idempotency-Key`、`extensions` | P2 | [首轮实现与验收](./v4-p2-implementation.md) | 离线队列与目录缓存为本机待发缓存，不同步 |

---

## 4. P0–P1 专项方案索引（已定稿）

- **F1（P0）**：[docs/plans/mcp-server.md](./mcp-server.md) — 旗舰统一 `ToolRegistry`（`invopop/jsonschema`）、精选工具目录与 `notes_read` 受控桥接、官方 Go MCP SDK Streamable HTTP `/api/mcp` + `dashbord mcp-stdio` 薄代理、只读 Resources、`dbt_` MCP 分层 Scope、审计日志与「MCP 接入」设置面板。
- **F2（P0）**：[docs/plans/global-search-backlinks.md](./global-search-backlinks.md) — `GET /api/search` + `workbench.search.v1` 18 模块并发扇出（含 `warnings`、`@模块/#tag` 语法、单模块超时熔断）、`EntityRef` 统一寻址、`cache.db` `entity_refs` 派生边索引与三层自愈、`GET /api/refs` + `workbench.backlinks.v1` 双向查询与嵌入式 `<RelatedEntities>` UI。
- **F3（P1）**：[docs/plans/push-automation.md](./push-automation.md) — Web Push + Tauri 桌面原生通知 + 本机外部 Webhook（Bark/通用 JSON + SSRF 保护）、8 类主动事件源补齐与 RSS `"notify"` 动作、基于 `module_records` + `ToolRegistry` 的自动化引擎及多端确定性幂等 ID / 递归深度上限 / 限流设计。
- **F4（P1）**：[docs/plans/knowledge-pipeline-briefing.md](./knowledge-pipeline-briefing.md) — 4 类阅读/源码入口共享 `<CreateCardsModal />`（AI 提炼 + 直转双模式）、`planner_collector` 增补 `github`/`books`/`warnings`、13 模块 `WeeklyReporter` 全面接口化与月/季实时汇总、600–900 字单次 TTS 有声晨间简报与三轨媒体中心集成。
- **F5（P1）**：[docs/plans/workbench-copilot.md](./workbench-copilot.md) — 泛化 `codelab/explorer.go` 厂商无关 JSON 探索循环（4 轮 / 3 次每轮 / 32K 预算）、可点击 `UiLink` 引用防幻觉校验、对话流内可勾选/编辑的写操作确认清单、零内核侵入右侧停靠 Dock 与自动页面上下文感知。

---

## 5. P2 目标与首轮范围

### F6. 研发与运维闭环补强

- **研发联动**：`github` Stars 一键导入 `codelab` 并保留备注；`codelab` 识别当前文件的静态 HTTP 路由，确认后导入 `devtools` 调试集合。按 `market` 自选分组生成带采样时间的 AI 复盘笔记，未确认收盘时按行情快照描述。
- **运维增强**：
  - `deploy` 本地产物库按 `project.KeepReleases` 自动 GC 未钉选旧包，并支持部署前 `.env` / 共享配置 / Caddyfile Dry-Run Diff 预演；
  - `localsvc` 启动前复用端口采集做冲突预检，异常退出自动发告警事件；
  - 在现有 `modules/hostkit/sshkit/pool.go`（`SFTPPool`）基础上抽象宿主级统一 SSH Transport Pool（带主机修改失效与优雅关闭）与高危运维操作审计流水；
  - 服务器模式增加「安全暴露面自检面板」及端到端 `403` 门禁契约测试。

### F7. 端侧体验升维与生态文档冷启动

- **浏览器扩展**：监听 SPA 路由变化自动恢复页内划线；新增离线剪藏队列（`chrome.storage.local`）；侧边栏 AI 伴读按 URL 暂存会话；浏览期自动召回关联的历史笔记/收藏。
- **Tauri 桌面端**：全局快捷键呼出独立轻量「快速捕手」浮窗（闪记/待办/收藏）；提供沉浸式标题栏、托管后端崩溃守护和用户确认后的签名更新。终端窗口从主机选择页进入，笔记和行情可独立打开。macOS 已验证托管恢复，交互与正式升级仍需验收。
- **Web 移动端**：复用后端已完整接入的 `Idempotency-Key` 持久化中间件，为主壳层补回轻量离线写队列（闪记/待办/收藏）及语音速记入口。
- **文档与生态**：全面重写 `README.md`、补全 `docs/plugins.md`（`ctx.db` / `ctx.blobs` / `ctx.capabilities` / `ctx.slots` / `ctx.media` / `ctx.ui`）与 `docs/connectors.md`（`embed-sdk` 与 Tier 3 `/dashbord-sync/v1` 协议），并在扩展中心提供官方精选目录与 1–2 个标杆插件。

---

## 6. 后续细化与验收纪律

后续实现与发版验收均按以下五项核对。
1. 数据模型与模块迁移（`Migrations()` vN+1 / `CacheUpSQL` / `hostCacheTables`，`TestModuleMigrationsMatchFlagshipSchema` 通过）；
2. 多端同步归属与 8 项检查清单（`AGENTS.md §1`）；
3. 首页块前后端同步登记（如涉及，`AGENTS.md §2`，`TestFrontend` 通过）；
4. 安全边界与服务器模式策略；
5. 自动化回归测试与验收用例。
