# F5：工作台级全域个人知识副驾驶专项设计方案

> 状态：已定稿（2026-12-28）—— 对应 [v4-feature-roadmap.md](./v4-feature-roadmap.md) `F5`（P1），深度复用 `F1` 的 `ToolRegistry` 与 `F2` 的全域检索/反向引用图谱底座。

---

## 1. 目标与核心定位

将 `modules/codelab/explorer.go` 已验证成熟的**受控多步工具探索循环**泛化至整个 Dashbord 工作台，在全局右侧常驻停靠面板中提供一个懂上下文、有引用依据、写操作完全受控的个人知识副驾驶：

- **读得全**：一键跨 18 个模块检索（`workbench_search`）、沿跨模块反向引用顺藤摸瓜（`workbench_related`）并精读相关笔记/文章/书摘/项目/日程；
- **答得准**：每条引用均经当轮工具返回结果校验，渲染为可点击跳转的 `UiLink` 实体引用卡片，杜绝编造 ID；
- **写得稳**：涉及写入工作台的动作绝不静默执行，必须在对话流内渲染**可勾选、可编辑参数的「待确认操作清单」卡片**，由用户显式点击确认后再通过 Broker 执行；
- **护隐私**：与 F1 MCP 严格共享 `locked` 加密笔记与 `ai_exclude` 拦截红线。

---

## 2. 总体架构

```mermaid
flowchart TB
    UI["前端右侧停靠 CopilotDock (overlays + --right-dock-w)"] -->|POST /api/copilot/chat SSE| API["internal/copilot"]
    UI -->|携带当前页面 PageContext (entity/route)| API
    UI -->|POST /api/copilot/actions/confirm| Exec["受控写动作执行器"]

    API --> Loop["厂商无关 JSON 探索循环 (MaxRounds=4, MaxCalls/Round=3, MaxRunes=32K)"]
    Loop --> AI["workbench/ai 流式模型"]
    Loop --> Reg["internal/toolregistry (F1/F5 共用)"]
    Exec --> Reg

    Reg --> Search["F2 workbench_search / workbench_related"]
    Reg --> Guard["locked / ai_exclude / 禁删 / 禁 privileged"]
    Guard --> Broker["workbench/broker (18 模块能力)"]

    API --> Store["copilot_sessions / copilot_messages (cache.db 或本机表，不同步)"]
    UI -->|一键沉淀| Sink["notes.create.v1 / practice.create_card.v1 (进入多端同步)"]
```

---

## 3. 核心探索循环与协议设计（泛化 `codelab/explorer.go`）

### 3.1 厂商无关两阶段循环（全模型通用）

为确保 OpenAI、Anthropic、Gemini、DeepSeek、本地 Ollama 等所有已配置模型开箱即用（不依赖各家不兼容的 Function Calling 协议），延续 `codelab/explorer.go` 的两阶段设计：

1. **探索阶段（`Exploring`，最多 `MaxRounds = 4` 轮）**：
   - 将可用只读工具目录（来自 `ToolRegistry` 中 `CopilotRead == true` 且模块已启用的工具，附精简参数说明）、当前页面上下文 `PageContext` 与对话滑窗（最近 10 条消息）输入模型；
   - 提示模型仅输出严格 JSON：
     ```json
     {
       "done": false,
       "thought": "先检索与 v4 路线图相关的笔记与项目任务",
       "actions": [
         { "tool": "workbench_search", "args": { "query": "v4 路线图", "limit": 8 } },
         { "tool": "schedule_list_todos", "args": { "view": "today" } }
       ]
     }
     ```
   - 每轮最多并行执行 **3 个只读工具调用**，单次工具调用超时 10s；
   - 工具结果统一脱敏截断并计入累积上下文预算（总计 `MaxContextRunes = 32000` 字符）；同时在内存记录本会话中所有真实返回过的 `EntityRef -> (Title, UiLink)` 映射表（`VerifiedEntities`），用于回答阶段引用校验。
2. **回答与提议阶段（`Generating`）**：
   - 当模型返回 `done: true` 或达到预算上限时，流式生成最终回答；
   - **可点击实体引用格式**：约定模型在正文中使用 `[[entity:<module>:<type>:<id>|<label>]]` 标记引用；后端在流式结束时校验所有实体 ID 均存在于 `VerifiedEntities` 中，输出结构化 `citations` 数组（未命中的幻觉 ID 自动降级为纯文本，不渲染假链接）；
   - **可选写动作提议**：若用户请求包含创建/记录/安排意图，模型在正文末尾附加结构化 ```copilot-actions``` JSON 块（仅限 `ToolRegistry` 中允许的写工具），后端解析并用 `InputSchema` 校验后，作为 `proposed_actions` 随 `done` 事件下发给前端渲染确认卡片。

### 3.2 SSE 流式事件协议（对齐 `codelab/chat.go`）

`POST /api/copilot/sessions/{id}/chat` 返回 `text/event-stream`：

| Event | Payload | 用途 |
| --- | --- | --- |
| `status` | `{ phase: "exploring" \| "generating", round?, message }` | 展示当前思考阶段（如「第 1 轮：检索笔记与待办…」） |
| `trace` | `{ tool, module, summary, count, duration_ms, denied_reason? }` | 折叠式探索轨迹，透明展示副驾驶查了哪些模块（若遇到加密/排除笔记透明提示已跳过） |
| `delta` | `{ text }` | 正文流式增量 |
| `done` | `{ session, user_message, assistant_message, citations, proposed_actions }` | 最终落盘消息、已校验引用列表与待确认写动作清单 |
| `error` | `{ message }` | 错误提示 |

### 3.3 受控写操作确认与执行协议

- **绝对铁律**：探索阶段**绝不调用**任何 `RiskWrite` 工具；所有写提议均以 `pending` 状态随 `assistant_message` 持久化在本机。
- 用户在前端确认卡片中可：
  1. 勾选/取消某几条动作（如批量提议 1 篇笔记 + 3 条待办时只选其中 2 条）；
  2. 直接行内修改参数（如改待办截止日期、改笔记标题或目标父目录）；
  3. 点击**「确认执行所选动作」**，触发 `POST /api/copilot/messages/{msgID}/actions/execute`。
- 后端逐条校验工具白名单（禁删、禁 `privileged`）与 `InputSchema`，通过 `ToolRegistry` 走 Broker 执行，记入 `mcp_audit_logs`（`channel = "copilot"`），并把每条动作的执行状态（`executed` / `failed` + 新建实体的 `UiLink`）回写消息卡片，同时发出对应模块 `*.changed` SSE 刷新页面。

---

## 4. 前端右侧停靠 Dock 与页面上下文感知

### 4.1 零内核侵入的右侧停靠方案

为避免强绑发版外部 `@workbench/shell` 内核：
- 在旗舰前端新增 `web/src/components/copilot/CopilotDock.tsx`，通过 `createWorkbenchHost({ overlays })` 挂载于全局壳层；
- 打开时主动同步 CSS 变量 `--right-dock-w`（默认 380px，支持拖拽调宽 320–560px，移动端自动降级为全屏/底部抽屉），与主内容区并排联动不遮挡正文；
- 内部接口保持标准 `DockPanelProps` 形态，预留未来直接升入 `@workbench/shell` `RightDockHost` 一等停靠栏的平滑迁移路径；
- **全局唤起方式**：
  1. 快捷键 `⌘J` / `Ctrl+J` 随时打开/收起；
  2. 顶栏或右下角常驻轻量触发图标；
  3. `⌘K` 命令面板支持输入问题后按「问副驾驶」直接带入当前查询开启会话。

### 4.2 自动页面上下文感知（`PageContext`）

前端上下文探针监听当前路由/激活实体，在不读取加密内容的前提下，自动向副驾驶栏底部展示轻量「当前上下文胶囊」（用户可一键点 `×` 取消附带）：

- 在**笔记页**：附带当前 `note_id` 与标题（若当前笔记已加锁或已开启 `ai_exclude`，胶囊显示灰态提示「加密/已排除 AI，副驾驶无法读取正文」）；
- 在**项目页**：附带当前 `project_id` 与项目名；
- 在**书籍页 / 源码导读页 / 收藏页 / 日程页 / 行情标的页**：附带对应 `EntityRef`，让用户直接说「帮我基于当前项目整理下周待办」或「结合这本书的划线写一篇总结」而无需手动报名字。

### 4.3 高价值结论一键沉淀

每条副驾驶回答底部提供两个一键沉淀按钮：
1. **「存为笔记」**：打开预览弹窗调用 `notes.create.v1`（自动附带引用链接），沉淀后随 `notes` 多端同步；
2. **「提炼闪卡」**：复用 F4 的 `<CreateCardsModal />` 将结论一键转为 SM-2 记忆卡片，随 `practice` 多端同步。

---

## 5. 数据模型与迁移方案（`AGENTS.md §3`）

对话历史仅存本机、不参与多端同步，落盘于本机 `cache.db`（宿主缓存表，登记进 `cmd/dashbord/schema_parity_test.go` 的 `hostCacheTables`，或作为独立模块写在 `CacheUpSQL`；与阅读伴读/源码导读本机对话保持一致，不改冻结的 `legacy_schema.go`）：

```sql
CREATE TABLE IF NOT EXISTS copilot_sessions (
    id            TEXT PRIMARY KEY,
    title         TEXT NOT NULL DEFAULT '',
    model_override TEXT NOT NULL DEFAULT '', -- 可选会话级模型切换，空则跟随全局 AI 设置
    pinned        INTEGER NOT NULL DEFAULT 0,
    created_at    DATETIME NOT NULL,
    updated_at    DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_copilot_sessions_updated ON copilot_sessions(updated_at DESC);

CREATE TABLE IF NOT EXISTS copilot_messages (
    id                TEXT PRIMARY KEY,
    session_id        TEXT NOT NULL REFERENCES copilot_sessions(id) ON DELETE CASCADE,
    role              TEXT NOT NULL, -- 'user' | 'assistant'
    content           TEXT NOT NULL DEFAULT '',
    context_json      TEXT NOT NULL DEFAULT '', -- 发送时附带的 PageContext 摘要
    traces_json       TEXT NOT NULL DEFAULT '[]',
    citations_json    TEXT NOT NULL DEFAULT '[]',
    actions_json      TEXT NOT NULL DEFAULT '[]', -- 待确认/已执行的写动作清单及状态
    created_at        DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_copilot_messages_session ON copilot_messages(session_id, created_at ASC);
```

---

## 6. 多端同步归属与 8 项检查清单（`AGENTS.md §1`）

- **同步归属决策**：**对话历史明确排除（仅存本机，不同步）**。
  - **排除原因**：跨模块探索对话属于高体量临时过程上下文（含多轮轨迹与中间草稿），与现有 `rss` 伴读对话、`codelab` 导读对话保持一致策略，避免放大 E2EE 同步体积；用户确认的高价值产出通过「待确认写操作清单」与「一键沉淀为笔记/闪卡」自然进入 `notes`、`schedule`、`projects`、`practice` 等业务模块完成多端同步。
- **8 项检查核对**：`copilot_sessions`/`copilot_messages` 绝不写入 Outbox；所有经确认的写动作通过标准模块能力执行并由目标模块自身写入 Outbox，零同步回环风险；历史消息中引用的实体 ID 均为弱引用，点击时若目标已删则友好提示。

---

## 7. 首页组件核对（`AGENTS.md §2`）

本功能挂载于全局右侧停靠 Dock，**不新增**首页工作台组件，无需修改 `homeRegistry.tsx` 与后端 `HomeBlocks()`。

---

## 8. 安全边界与服务器模式策略

1. **隐私红线（与 F1 完全一致）**：
   - `ToolRegistry` 强制拦截 `locked` 加密笔记与 `ai_exclude`（含父目录继承）笔记，即便用户在浏览器当前已解锁该笔记，副驾驶探索循环也**绝不读取其明文**，并在轨迹中明确告知「已跳过加锁/排除 AI 笔记」；
   - 严禁调用任何 `privileged` 能力或读取 SSH 私钥、API Token、图床密钥、环境变量密文。
2. **预算与防失控**：
   - 严格执行硬预算：`MaxRounds = 4`、`MaxToolCallsPerRound = 3`、`MaxContextRunes = 32000`、总流式超时 90s；前端支持随时点击「停止生成」取消 `context`。
3. **写操作零静默**：
   - 任何写工具绝不在探索阶段自动触发，必须显式走 `/actions/execute` 人工确认端点，并复用防重提交保护（单条动作执行后立即标为 `executed`，阻止重复点击二次创建）。
4. **服务器模式**：
   - 仅限已通过面板登录态鉴权的用户调用（不向外部 `dbt_` 令牌开放）；自动继承 `CapGate` 与模块启停状态，未配置全局 AI 服务时给出清晰引导而非报错。

---

## 9. 分阶段实施与验收用例

### 实施阶段

1. **Phase 1（探索引擎与只读问答）**：实现 `internal/copilot` 探索循环、SSE 协议、实体引用校验器与 `copilot_sessions`/`copilot_messages` 存储。
2. **Phase 2（受控写确认清单）**：实现 `proposed_actions` 解析、Schema 校验、`/actions/execute` 执行与幂等状态落盘、写入 `mcp_audit_logs`。
3. **Phase 3（右侧 Dock 与沉淀闭环）**：实现 `CopilotDock.tsx`、`--right-dock-w` 布局联动、`⌘J` 快捷键、页面上下文探针与「存为笔记/提炼闪卡」沉淀入口。

### 关键自动化验收用例

- **探索预算与幻觉拦截**：Mock LLM 持续返回 `done: false`，验证在第 4 轮硬截断并进入最终生成；Mock LLM 在回答中捏造未查过的 `[[entity:notes:note:fake123|假笔记]]`，验证校验器将其剔出 `citations` 并降级为纯文本。
- **隐私红线测试**：构造加锁笔记与 `ai_exclude` 目录下的子笔记，验证副驾驶探索过程绝不返回明文且轨迹中记录跳过原因。
- **写确认安全测试**：验证探索阶段收到写工具调用请求时被硬拒绝；验证仅当用户显式调用 `/actions/execute` 才执行 Broker 写能力，且重复提交同一已执行动作 ID 返回幂等结果不重复建单。
- **Schema 与边界门禁**：`TestModuleMigrationsMatchFlagshipSchema` 通过；确认 `copilot_*` 表不产生任何 Outbox 记录。
