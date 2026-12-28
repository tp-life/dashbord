# F3：统一推送中心扩容与轻量个人自动化引擎专项设计方案

> 状态：已定稿（2026-12-28）—— 对应 [v4-feature-roadmap.md](./v4-feature-roadmap.md) `F3`（P1），分阶段一（推送中心扩容）与阶段二（轻量自动化引擎）推进，复用 `F1` 的 `ToolRegistry` 安全动作目录。

---

## 1. 现状与核心目标

### 现有基础与缺口

- `modules/push` 目前仅挂载 Web Push（`push_subscriptions` + 本地 VAPID 密钥，不同步），且只订阅 `schedule.reminder` 与 `market.alert` 两个事件源；缺少按事件源过滤、免打扰时段与外部 Webhook 渠道。
- `events.Bus` 已具备 `schedule.reminder`、`market.alert`、`local.service.state`、`tailscale.alert`、`sync.conflict` 等事件，但尚缺 `github`、`rss` 规则通知、`hot` 关键词命中、`deploy` 异常与 `weekly` 周报生成等主动领域事件。
- `modules/rss/store_rules.go` 的 `RSSRule.Action` 当前仅支持 `"read"` 与 `"later"`，尚未支持 `"notify"`。
- Tier 2 `module_records`（`workbench/moduledata`）已自带字段级 HLC E2EE 多端同步，并提供 `local_only=1` 标记。

### 核心架构决议

1. **阶段一 · 多渠道推送中心**：支持 **Web Push + Tauri 桌面原生通知 + 外部 Webhook（Bark / 通用 JSON）**；所有通道凭据、订阅、源开关与免打扰时段**严格本机专属（不同步）**，从根源避免多端向手机发送重复推送及密钥外泄。
2. **阶段二 · 轻量自动化引擎**：采用 `Trigger(EventType + Filter)` → `Action(ToolRegistry 安全动作 + 模板)` 模型，规则存 `module_records` 实现 E2EE 多端同步；通过**本机总开关 + 单规则本机暂停覆盖 + `(rule_id, dedup_key)` 确定性幂等 ID + 递归深度上限（≤2）+ 频率限流**，彻底解决多端并发重复写入与死循环风险。

---

## 2. 阶段一：统一推送中心扩容设计

### 2.1 补全主动领域事件（`events.Bus`）

| 事件类型 | 发出模块 | 触发条件 | 建议默认优先级 | 关键 Payload 字段 |
| --- | --- | --- | --- | --- |
| `schedule.reminder` | `schedule`（已有） | 日程/待办到期提醒 | `normal` | `id, title, when, link` |
| `market.alert` | `market`（已有） | 价格/涨跌幅预警触发 | `high` | `symbol, name, price, rule, link` |
| `local.service.state` | `localsvc`（已有） | 托管服务异常退出/恢复 | `critical`（异常退出） | `service_id, name, from, to, error` |
| `github.alert` | `github`（新增） | 新待审 PR / CI 失败 / 关注仓库新 Release | `normal` / `high`（CI 失败） | `kind, repo, title, url, dedup_key` |
| `rss.rule_matched` | `rss`（新增） | RSS 规则 `action == "notify"` 命中新文章 | `normal` | `rule_id, feed_title, article_id, title, url, dedup_key` |
| `hot.keyword_matched` | `hot`（新增） | 热点抓取命中用户关注关键词 | `normal` | `keyword, source, title, url, dedup_key` |
| `deploy.failed` | `deploy`（新增） | 部署流水线执行失败 | `critical` | `project_id, project_name, env, error, task_id` |
| `weekly.generated` | `weekly`（新增） | 每周回顾自动生成完成 | `low` | `week, note_id, summary, link` |

> `modules/rss/store_rules.go` 扩展：`RuleActionNotify = "notify"`；规则校验与前端规则表单增加「发送通知」选项，同步适配器保持原 `entityType == "rule"` 兼容升级。

### 2.2 三渠道统一分发器（`modules/push/dispatcher.go`）

```mermaid
flowchart LR
    Bus["events.Bus 领域事件"] --> Norm["统一 NotifyMessage 归一化 + 去重键"]
    Norm --> Filter["本机 PushPrefs 过滤 (源开关 / 免打扰 / critical 穿透)"]
    Filter --> WP["Web Push (PWA 浏览器)"]
    Filter --> Desk["SSE 推送 -> Tauri 桌面原生通知 (notify-rust)"]
    Filter --> WH["外部 Webhook (Bark / 通用 JSON + SSRF 门禁)"]
```

1. **Web Push**：复用现有 `push_subscriptions` 与 VAPID 签名链路。
2. **Tauri 桌面原生通知**：向已连接的桌面端 SSE 广播规范化 `push.desktop` 事件，由 `desktop/src-tauri/src/sse.rs` 调 `notify-rust` 弹出原生通知，点击通知沿用 `DesktopBridge` 的 `openLink` 跳转目标实体。
3. **外部 Webhook（本机专属）**：
   - 支持两种内置格式：`bark`（Bark URL + 标题/正文/分组/点击跳转）与 `generic_json`（自定义 URL + 可选 `Authorization` / `X-Signature-HMAC-SHA256` 签名头 + 标准 JSON 负载）；
   - **安全与 SSRF 护栏**：复用 `modules/push/module.go` 已有的 `httpx.PublicOnlyControl(errPrivateEndpoint)`（在服务器模式且无 `net.private` 能力时严格拦截 RFC1918/Loopback 地址，禁用系统代理绕过）；Webhook Secret 在本机数据库使用已有 `seal` 机制加密存储；
   - 提供「发送测试消息」端点与最近投递错误展示。

### 2.3 本机推送偏好（`push_local_prefs`，不同步）

- `sources`: 按事件源开关（如 `github.alert: true`、`hot.keyword_matched: false`）与渠道勾选（Web Push / 桌面 / Webhook）。
- `quiet_hours`: `{ enabled, start: "23:00", end: "08:00", timezone }`，免打扰时段内静默 `low`/`normal` 级通知，允许用户配置 `critical`（如 `deploy.failed`、`local.service.state` 崩溃）强制穿透。

---

## 3. 阶段二：轻量个人自动化引擎设计（`internal/automation` 或 `modules/automation`）

### 3.1 规则数据模型（存 Tier 2 `module_records`）

集合名：`module_id = "automation"`, `collection = "rules"`（`local_only = 0`，天然走内核 `RecordsAdapter` 字段级 HLC E2EE 多端同步）：

```json
{
  "id": "uuid-v4",
  "name": "关注仓库发版自动建待办",
  "enabled": true,
  "trigger": {
    "event_type": "github.alert",
    "filters": [
      { "field": "kind", "op": "eq", "value": "release" },
      { "field": "repo", "op": "contains", "value": "tp-life/" }
    ]
  },
  "actions": [
    {
      "tool": "schedule_create_todo",
      "args_template": {
        "title": "评估升级 {{.repo}} {{.title}}",
        "note": "来源：{{.url}}",
        "tags": ["upgrade", "github"]
      }
    },
    {
      "tool": "push_notify",
      "args_template": {
        "title": "新版本发布：{{.repo}}",
        "body": "{{.title}}"
      }
    }
  ],
  "cooldown_sec": 60,
  "max_runs_per_hour": 20
}
```

### 3.2 模板渲染与可用动作目录

- 使用 Go `text/template`（禁用危险函数，仅注入只读字符串/日期辅助函数 `trim`、`truncate`、`nowDate`），严格输出为目标工具 `InputSchema` 校验通过的 JSON 参数。
- **动作目录完全复用 F1 `ToolRegistry` 中 `AutoAction == true` 的工具** + 内置 `push_notify`：
  - 允许：`notes_create`、`notes_append`、`notes_append_daily`、`schedule_create_todo`、`schedule_create_event`、`projects_create_task`、`collect_quick_save`、`practice_create_card`、`push_notify`；
  - **永久禁止**：任何 `privileged` 能力、删除/清理动作、修改系统配置或触发外部任意脚本的能力。

### 3.3 防死循环、限流与多端防重复写入设计

1. **本机激活总闸与单规则本机暂停（不同步）**：
   - 在本机 `app_settings["automation_local"]` 维护 `{ "engine_enabled": true, "paused_rule_ids": [...] }`；
   - 用户可在副机/公网服务器关闭总开关或暂停特定规则，彻底避免不需要的设备重复执行。
2. **确定性幂等防重（多端同时开启时）**：
   - 引擎为每次触发计算确定性去重键：`dedup_key = sha256(rule.ID + "|" + event.DedupKey)`，派生标准 UUIDv5 作为写入动作的确定性实体 ID（支持 `notes.create.v1` 的 `ID`/`Overwrite: false`、`collect.quick_save.v1` 幂等来源键，以及为 `schedule.create_todo.v1` / `projects.create_task.v1` 补充可选幂等 `client_id`）；
   - 同时在本机 `automation_runs` 表检查 `dedup_key` 唯一约束：同设备 24 小时内绝不重复执行同一事件；两台设备同时触发时落盘相同确定性 ID，E2EE 同步时自动收敛为同一实体而非产生双份脏数据。
3. **递归深度硬上限**：
   - 自动化动作在 `context` 与发出事件元数据中携带 `automation_depth`（每层 +1）；当 `automation_depth >= 2` 时，自动化引擎直接拒绝再次触发并记录 `status = "blocked_recursion"`。
4. **单规则限流**：
   - 内存滑窗强制执行 `cooldown_sec` 与 `max_runs_per_hour`（硬上限不超过 60 次/小时），防止异常事件风暴写爆数据库或刷爆通知。

---

## 4. 数据模型与迁移方案（`AGENTS.md §3`）

1. **`modules/push` 模块迁移（v2）**：在 `modules/push/migrations.go` 追加 v2 迁移，新增本机表 `push_webhooks`（所有字段本机专属，不同步）与本机配置键 `push_local_prefs`：
   ```sql
   CREATE TABLE IF NOT EXISTS push_webhooks (
       id          TEXT PRIMARY KEY,
       name        TEXT NOT NULL,
       kind        TEXT NOT NULL, -- 'bark' | 'generic_json'
       url_sealed  TEXT NOT NULL, -- seal 加密存储（Bark URL 含设备 key）
       secret_sealed TEXT NOT NULL DEFAULT '',
       enabled     INTEGER NOT NULL DEFAULT 1,
       last_ok_at  DATETIME,
       last_error  TEXT NOT NULL DEFAULT '',
       created_at  DATETIME NOT NULL
   );
   ```
2. **自动化规则与本机执行日志**：
   - 规则本体存入现有内核 `module_records`（`module_id="automation", collection="rules"`），**无需新增主库业务表**；
   - 执行历史表 `automation_runs` 落盘于 `cache.db`（若为独立模块则写在 `CacheUpSQL`，否则作为宿主缓存表登记进 `hostCacheTables`）：
     ```sql
     CREATE TABLE IF NOT EXISTS automation_runs (
         id           TEXT PRIMARY KEY,
         rule_id      TEXT NOT NULL,
         rule_name    TEXT NOT NULL DEFAULT '',
         event_type   TEXT NOT NULL,
         dedup_key    TEXT NOT NULL,
         depth        INTEGER NOT NULL DEFAULT 0,
         status       TEXT NOT NULL, -- 'ok' | 'partial_error' | 'error' | 'blocked_recursion' | 'rate_limited'
         actions_json TEXT NOT NULL DEFAULT '[]',
         error_msg    TEXT NOT NULL DEFAULT '',
         created_at   DATETIME NOT NULL
     );
     CREATE INDEX IF NOT EXISTS idx_auto_runs_created ON automation_runs(created_at DESC);
     CREATE UNIQUE INDEX IF NOT EXISTS idx_auto_runs_dedup ON automation_runs(rule_id, dedup_key);
     ```
   - 滚动保留最近 500 条 / 14 天日志。

---

## 5. 多端同步归属与 8 项检查清单（`AGENTS.md §1`）

### 5.1 同步归属决策

| 数据项 | 归属决策 | 理由 |
| --- | --- | --- |
| `rss` 规则新增 `action="notify"` | **纳入现有 `rss` 同步模块** | 属于用户订阅过滤规则的一部分 |
| 自动化规则（`module_records` `automation/rules`） | **纳入现有 Tier 2 `module_records` 同步底座** | 便携工作流配置，走内核字段级 HLC E2EE 自动同步 |
| `push_subscriptions` / `push_webhooks` / `push_local_prefs` | **明确排除（本机专属）** | 防止多端向同一手机发送双份通知，且 Webhook URL/Secret 绝不出本机 |
| `automation_local`（本机总开关/单规则暂停） | **明确排除（本机专属）** | 允许不同设备（桌面端 vs 公网服务器）独立控制是否运行自动化 |
| `automation_runs`（执行历史流水） | **明确排除（本机 `cache.db`）** | 运行态执行流水，可随时清理 |

### 5.2 8 项检查清单核对

1. **Outbox 一致**：`rss` 规则沿用现有 `RecordSyncChange("rss", "rule", id, deleted)`；自动化规则走 `workbench/moduledata` 写入 API 自动记 Outbox；本机推送与执行日志绝不调用 `RecordSyncChange`。
2. **严格防回环**：`rss` 的 `SyncUpsertRule` 规范化 `action` 白名单（`read | later | notify`），不重发 Outbox；`module_records` 遵循内核防回环机制，确保二次同步上传 0 字节。
3. **跨模块弱引用安全**：规则中引用的 `project_id` / `parent_note_id` / `deck_id` 均为弱引用字符串；目标不存在时动作失败记入 `automation_runs` 而不阻塞同步合入。
4. **凭据隔离**：Webhook URL/Secret 仅本机 `seal` 存储且彻底排除同步；自动化规则模板严禁引用/读取任何密钥字段。
5. **离线并发收敛**：`module_records` 天然字段级 HLC 合并；规则触发生成的目标实体采用确定性 ID 避免双端重复生成。
6. **快照与整机备份往返**：`rss` 规则同步测试补齐 `"notify"` 动作；`module_records` 自动纳入整机快照恢复。
7. **实时刷新与文案**：规则变更沿用 `module_data.changed` SSE 刷新前端；同步更新 `web/src/components/settings/SyncPane.tsx` 文案说明。
8. **同步回归测试**：在 `internal/syncer/adapters/rss_test.go` 补充 `action="notify"` 双向同步与 0 字节防回环用例；补充自动化引擎双设备同事件并发触发的确定性 ID 收敛测试。

---

## 6. 首页组件核对（`AGENTS.md §2`）

本功能**不新增**首页工作台组件，无需修改 `homeRegistry.tsx` 与后端 `HomeBlocks()`。

---

## 7. 安全边界与服务器模式策略

- **Webhook SSRF 防护**：服务器模式禁用 `net.private` 时，强制禁止访问本机/内网地址（含 DNS 解析后复检 IP）；
- **自动化权限上限**：仅可调用 `ToolRegistry` 标记 `AutoAction == true` 的非破坏性动作，受 `CapGate` 与模块启用状态双重限制；
- **执行隔离**：每条动作独立 10s 超时与 panic recover，不拖垮事件总线主协程。

---

## 8. 前端 UI 设计

1. **推送中心设置面板（扩展现有 Push 设置）**：
   - 分区管理 Web Push 订阅、Tauri 桌面通知状态、外部 Webhook（新增/测试/启停/脱敏展示）；
   - 按事件源勾选接收渠道矩阵 + 免打扰时间段与 `critical` 穿透开关。
2. **自动化规则管理面板（设置页或独立面板）**：
   - 顶部显示本机自动化总开关（标注「仅当前设备生效」）；
   - 规则列表支持：全局启用/停用、本机临时暂停、手动「模拟测试（Dry-Run）」与查看最近执行历史；
   - 规则编辑器：选择触发事件 → 表单化添加过滤条件 → 从 `ToolRegistry` 下拉选动作并按 JSON Schema 自动渲染参数表单（支持插入 `{{.field}}` 变量芯片）。

---

## 9. 分阶段验收用例

- **阶段一**：逐一触发 8 类事件验证按源过滤、免打扰拦截与 `critical` 穿透；验证 `rss` 规则 `action="notify"` 触发推送且同步往返 0 字节；验证 Webhook 指向 `127.0.0.1` / `192.168.1.1` 在无 `net.private` 时被拦截。
- **阶段二**：验证 `Trigger -> Filter -> Template -> ToolRegistry` 端到端执行；构造 A 触发 B、B 触发 A 的循环规则验证在 `depth == 2` 时被截断；验证双设备针对同一事件与同一同步规则生成的实体 ID 一致且同步后无重复条目；验证关闭本机总开关或暂停单规则后不执行且不同步影响对端。
