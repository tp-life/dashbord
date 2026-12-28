# F2：全域检索（⌘K 全覆盖）与跨模块反向引用图谱专项设计方案

> 状态：已定稿（2026-12-28）—— 对应 [v4-feature-roadmap.md](./v4-feature-roadmap.md) `F2`（P0），同时通过 `workbench.search.v1` 与 `workbench.backlinks.v1` 为 `F1`（MCP Server）与 `F5`（全域知识副驾驶）提供检索与图谱召回底座。

---

## 1. 现状痛点与目标定位

### 现有代码缺口

1. **⌘K 覆盖不全且存在连接瓶颈**：
   - `web/src/shell/globalSearch.ts` 的 `FALLBACK_SEARCHES` 仅覆盖 5 个模块（`notes`、`rss`、`schedule`、`collect`、`assets`）；`local` 与 `network` 仅在页面挂载后通过 `useRegisterShellSearch` 生效；
   - 其余 **11 个模块**（`projects`、`codelab`、`practice`、`books`、`github`、`market`、`hot`、`deploy`、`frp`、`devtools` 以及路线图此前漏列的 **`warnings`**）尚未接入 `⌘K`；
   - 前端按模块分散发 HTTP 请求若扩展至 18 个模块，会受限于浏览器 HTTP/1.1 并发连接数（6 条）且无法跨模块统一排序。
2. **跨模块引用碎片化**：
   - 笔记双链在 `notes_links`；收藏/警示嵌块各自维护 `collect_note_links` / `warning_note_refs`（依赖 `notes.refs_changed`）；行情维护 `market_note_links`；日程/项目/闪卡/素材/部署的关联散落在弱外键列中；
   - 缺少全工作台统一的**实体标识**与**双向关联索引**。

### 核心架构决议

1. **后端统一聚合检索（`GET /api/search` + `workbench.search.v1`）**：Go 侧并发扇出至 18 个模块的 `SearchProvider`，复用现有 SQLite 索引/FTS，统一解析 `@模块` 与 `#标签` 前缀、超时熔断与排序；前端 `⌘K` 收口为单次请求。
2. **统一实体标识与派生边索引（`entity_refs`）**：在 `cache.db` 新增宿主派生索引表 `entity_refs`（明确不同步），不破坏现有各模块业务表，覆盖全部现有显式跨模块引用边，提供双向查询 API `GET /api/refs` + `workbench.backlinks.v1`。
3. **上下文嵌入式 UI**：升级笔记底部「引用本页」支持跨模块来源，并抽共享 `<RelatedEntities>` 面板嵌入高关联模块详情页，v1 不做全屏可视化关系图。

---

## 2. 统一实体寻址规范（全工作台共用）

为打通检索跳转、反向引用、F1 MCP Resources 与 F5 副驾驶引用卡片，确立全工作台统一实体标识：

```go
// EntityRef 唯一标识工作台内任意模块的一条业务实体。
type EntityRef struct {
    Module string `json:"module"` // 如 "notes", "projects", "schedule", "books", "collect"
    Type   string `json:"type"`   // 模块内子类型，如 "note", "project", "task", "event", "todo", "book", "card"
    ID     string `json:"id"`     // 实体主 ID（与各模块 API / 同步键一致）
}
```

每个 `EntityRef` 均可确定性映射为现有前端标准导航对象 `UiLink { module, tab?, ref? }`（`@workbench/shell` `openLink`），例如：

| `(module, type)` | `UiLink` 映射 |
| --- | --- |
| `("notes", "note")` | `{ module: "notes", ref: id }` |
| `("projects", "project")` | `{ module: "projects", tab: id }` |
| `("projects", "task")` | `{ module: "projects", tab: projectID, ref: "task:" + id }` |
| `("schedule", "event")` | `{ module: "schedule", tab: "agenda", ref: id }` |
| `("schedule", "todo")` | `{ module: "schedule", tab: "todos", ref: "todo:" + id }` |
| `("books", "book")` | `{ module: "books", ref: id }` |
| `("collect", "item")` | `{ module: "collect", ref: id }` |
| `("practice", "card")` | `{ module: "practice", tab: "cards", ref: "card:" + id }` |
| `("codelab", "repo")` | `{ module: "codelab", tab: "repo:" + id, ref: "repo:" + id }` |
| `("warnings", "warning")` | `{ module: "warnings", ref: id }` |
| `("market", "symbol")` | `{ module: "market", ref: id }` |
| `("assets", "item")` | `{ module: "assets", tab: "item/" + id }` |
| `("deploy", "project")` | `{ module: "deploy", tab: "projects", ref: id }` |
| `("local", "service")` | `{ module: "local", tab: "services", ref: id }` |

---

## 3. 全域聚合检索设计（`GET /api/search`）

### 3.1 后端接口与查询语法

**HTTP 端点**：`GET /api/search?q=<query>&modules=<csv>&tag=<tag>&limit=<n>`（面板会话鉴权）
**Broker 能力**：`workbench.search.v1`（`Visibility: "public"`, `Effect: "read"`，供 F1 MCP `workbench_search` 与 F5 副驾驶调用）

**内置查询语法解析器（`internal/search/query.go`）**：
- `@<alias>` 限定模块域（支持多前缀并集），常用短别名：
  - `@note` → `notes`，`@proj` → `projects`，`@cal`/`@todo` → `schedule`，`@rss` → `rss`，`@book` → `books`，`@col` → `collect`，`@asset` → `assets`，`@code` → `codelab`，`@card`/`@prac` → `practice`，`@gh` → `github`，`@mkt` → `market`，`@hot` → `hot`，`@warn` → `warnings`，`@dep` → `deploy`，`@frp` → `frp`，`@dev` → `devtools`，`@svc`/`@local` → `local`，`@net` → `network`。
- `#<tag>` 限定标签过滤（透传给支持标签的模块：`notes`、`schedule`、`collect`、`assets`、`books`、`github`、`practice`）。
- 其余文本作为关键词 `Term` 传给各模块。

### 3.2 18 模块 `SearchProvider` 接口与并发扇出

```go
type SearchQuery struct {
    Raw     string
    Term    string
    Tags    []string
    Limit   int  // 单模块默认 Top 6（限定单模块时提升至 20）
    ForAI   bool // true 时（MCP/Copilot 调用）严格过滤 ai_exclude 笔记
}

type SearchHit struct {
    Entity    EntityRef `json:"entity"`
    Category  string    `json:"category"`         // 中文分组名，如 "笔记"、"项目任务"、"书籍划线"
    Title     string    `json:"title"`
    Subtitle  string    `json:"subtitle,omitempty"`
    Tags      []string  `json:"tags,omitempty"`
    Score     float64   `json:"score"`            // 0~100 统一分值（精确标题 > 前缀 > 标题包含 > 标签 > 摘要/正文）
    UpdatedAt string    `json:"updated_at,omitempty"`
    Locked    bool      `json:"locked,omitempty"`
    Link      UiLink    `json:"link"`
}

type Provider interface {
    ModuleID() string
    Aliases() []string
    Search(ctx context.Context, q SearchQuery) ([]SearchHit, error)
}
```

**并发执行与防雪崩机制**：
- 仅调度**已启用**且当前运行模式允许（如服务器模式下按 `CapGate` 跳过不可用的本机模块）的 Provider；
- 使用 `errgroup` + 每模块独立 `context.WithTimeout(ctx, 120*time.Millisecond)`，超时模块静默降级并在响应的 `timed_out_modules` 字段记录，绝不拖慢整体 `⌘K` 体验；
- 响应合并后按 `Score DESC, UpdatedAt DESC` 排序，默认总计返回最多 40 条。

### 3.3 18 个模块覆盖明细与隐私约束

| 模块 | 检索对象 | 复用现有索引/查询 | 敏感/隐私过滤 |
| --- | --- | --- | --- |
| `notes` | 笔记标题、标签、未锁摘要 | 现有笔记查询 | **绝不检索加密笔记正文**，加密笔记隐藏标签与摘要；`ForAI=true` 时跳过 `ai_exclude` 摘要 |
| `schedule` | 日程事件、GTD 待办、目标 | `schedule` 现有搜索 | — |
| `projects` | 项目、看板任务、里程碑 | `projects` 表 LIKE/索引 | 隐藏本机敏感脚本凭据 |
| `rss` | 订阅源、文章标题/摘要/视频笔记 | `rss` 现有 FTS/检索 | — |
| `books` | 书名、作者、标签、书籍划线批注 | `books` + 划线表查询 | 隐藏本机文件绝对路径 |
| `collect` | 收藏标题、URL、摘录、备注、标签 | `collect` 现有检索 | — |
| `assets` | 素材标题、文件名、来源、备注、合集 | `assets` 现有检索 | 绝不暴露存储密钥/AK/SK |
| `codelab` | 源码仓库名、简介、导读路线标题 | `codelab` 表查询 | 隐藏本机仓库绝对路径 |
| `practice` | 题库题目、SM-2 复习卡正反面/标签 | `practice` 表查询 | — |
| `github` | Star 仓库名/个人备注/标签、缓存通知与 PR | `github` 缓存表查询 | 绝不暴露 GitHub Token |
| `market` | 自选标的代号/名称、分组、复盘备注 | `market` 表查询 | — |
| `hot` | 已缓存热点标题与来源 | `hot` 缓存表查询 | — |
| `warnings` | 自我警示标题、内容、分类标签 | `warnings` 表查询 | — |
| `deploy` | 部署项目、部署主机名称/备注 | `deploy` 表查询 | 绝不暴露 SSH 私钥/环境变量密文 |
| `frp` | 隧道名称、域名、关联主机 | `frp` 表查询 | 绝不暴露 Auth Token |
| `devtools` | 调试集合、请求名称与 URL 模板 | `devtools` 表查询 | 绝不检索/暴露 Auth Secret 与密文环境变量 |
| `local` | 本机托管服务名称、命令备注、端口 | `localsvc` 内存/配置表 | 服务器模式受 `CapLocalServices` 门禁控制 |
| `network` | Tailscale 节点主机名、标签、IP | `tailscale` 缓存状态 | — |

### 3.4 前端 `⌘K` 改造

- 在 `web/src/shell/globalSearch.ts` 以**单一全局后端检索提供者**调用 `GET /api/search`（自带 120ms 输入防抖与 `AbortController` 取消旧请求），取代原先分散的 5 路 `FALLBACK_SEARCHES` 及 `local`/`network` 挂载后注册逻辑；
- 在输入框占位符与帮助提示中展示 `@模块` / `#标签` 快捷过滤提示，点击模块筛选芯片可快速补全 `@proj ` 等前缀；
- 客户端本地导航命令（`useRegisterCommands`）保持零延迟即时匹配，置于结果列表顶部或独立分区。

---

## 4. 跨模块反向引用图谱设计（`entity_refs`）

### 4.1 派生边表结构（`cache.db`，宿主缓存表）

在 `internal/store/cache.go` 创建 `entity_refs` 与索引元信息表 `entity_refs_meta`，登记至 `cmd/dashbord/schema_parity_test.go` 的 `hostCacheTables`（严格遵循 `AGENTS.md §3`，不碰冻结的 `legacy_schema.go`）：

```sql
CREATE TABLE IF NOT EXISTS entity_refs (
    src_module  TEXT NOT NULL,
    src_type    TEXT NOT NULL,
    src_id      TEXT NOT NULL,
    dst_module  TEXT NOT NULL,
    dst_type    TEXT NOT NULL,
    dst_id      TEXT NOT NULL,
    relation    TEXT NOT NULL, -- 'wikilink' | 'embed' | 'linked_note' | 'belongs_project' | 'source' | 'host_service'
    context     TEXT NOT NULL DEFAULT '', -- 简短上下文片段（<= 160 字；若源为加密笔记必须置空）
    updated_at  DATETIME NOT NULL,
    PRIMARY KEY (src_module, src_type, src_id, dst_module, dst_type, dst_id, relation)
);
CREATE INDEX IF NOT EXISTS idx_entity_refs_dst ON entity_refs(dst_module, dst_type, dst_id);
CREATE INDEX IF NOT EXISTS idx_entity_refs_src ON entity_refs(src_module, src_type, src_id);

CREATE TABLE IF NOT EXISTS entity_refs_meta (
    key   TEXT PRIMARY KEY, -- 如 'index_version', 'last_full_rebuild_at'
    value TEXT NOT NULL
);
```

### 4.2 v1 覆盖的全部显式引用边提取器

通过统一接口 `EdgeExtractor`（每个关联模块或宿主适配器实现 `ExtractAll(ctx)` 与 `ExtractBySource(ctx, ref)`），保留现有业务表结构不变，集中抽取以下显式边：

| 源实体 `(src)` | 目标实体 `(dst)` | `relation` | 数据来源 |
| --- | --- | --- | --- |
| `notes:note` | `notes:note` | `wikilink` | 笔记正文 `[...](#notes/<id>)`（仅未加锁笔记） |
| `notes:note` | `collect:item` / `warnings:warning` / `market:symbol` / 未来 `data-<kind>` | `embed` | `notes.refs_changed` 的 `data-<kind>="<id>"`（预留通用 `data-<kind>` 映射注册表） |
| `projects:project` | `notes:note` | `linked_note` | `projects.note_id` |
| `schedule:event` / `schedule:todo` | `projects:project` / `notes:note` | `belongs_project` / `linked_note` | `schedule` 弱外键 `project_id` / `note_id` |
| `practice:card` | `books:book` / `codelab:repo` / `rss:article` / `notes:note` / `collect:item` | `source` | `practice_cards.source_kind` + `source_id` |
| `collect:item` | `notes:note` | `derived_note` | `collect_note_links`（`kind=derived`） |
| `market:symbol` | `notes:note` | `linked_note` | `market_note_links` |
| `assets:collection` / `assets:item` | `projects:project` | `belongs_project` | 素材项目关联关系 |
| `deploy:project` | `projects:project` / `local:service` | `belongs_project` / `host_service` | 部署配置关联的项目与本地服务 ID |

> 隐私约束：加密笔记在锁定态下**绝不扫描正文**，既不产生出边也不暴露上下文片段；当其他实体引用到加密笔记时，反向引用仅展示笔记标题与锁图标，不展示摘要与标签。

### 4.3 双向查询 API 与能力契约

- **HTTP 端点**：`GET /api/refs?module=<m>&type=<t>&id=<id>`
- **Broker 能力**：`workbench.backlinks.v1`（`Visibility: "public"`, `Effect: "read"`，供 F1 MCP `workbench_related` 与 F5 副驾驶复用）
- **返回结构**：

```json
{
  "entity": { "module": "projects", "type": "project", "id": "p1" },
  "inbound": [
    {
      "entity": { "module": "schedule", "type": "todo", "id": "t9" },
      "relation": "belongs_project",
      "title": "完成 MCP 协议联调",
      "subtitle": "待办 · 今日到期",
      "icon": "CheckSquare",
      "locked": false,
      "missing": false,
      "link": { "module": "schedule", "tab": "todos", "ref": "todo:t9" }
    }
  ],
  "outbound": [
    {
      "entity": { "module": "notes", "type": "note", "id": "n42" },
      "relation": "linked_note",
      "title": "v4 架构设计备忘",
      "subtitle": "笔记",
      "icon": "FileText",
      "locked": false,
      "missing": false,
      "link": { "module": "notes", "ref": "n42" }
    }
  ]
}
```

- 实体元数据由轻量 `EntityResolver` 批量按模块解析；若目标已被删除或所在模块已关闭，返回 `missing: true`（静默忽略或灰态提示，不报错，完全兼容跨模块弱引用规范）。

### 4.4 三层自愈与增量更新机制

1. **启动自愈**：主进程启动后检查 `entity_refs_meta['index_version']` 与行数；若表空（如首次升级或用户删除了 `cache.db`）或版本变更，异步在后台协程执行一次全量重建（不阻塞启动）。
2. **运行期事件防抖增量更新**：
   - 订阅 `notes.refs_changed`：精准重写该 `note_id` 的 `embed` 与 `wikilink` 出边；
   - 订阅 `notes.purged` / `projects.deleted`：精准清理该实体的出入边；
   - 订阅 `projects.changed`、`schedule.changed`、`todos.changed`、`practice.changed`、`collect.changed`、`market.changed`、`assets.changed`、`deploy.changed`：按模块设 500ms 防抖窗口，刷新该模块的边集。
3. **同步对账 + 手动重建**：
   - 监听同步完成事件（`TypeSyncStatus` 完成拉取且存在远端合入模块），对受影响模块异步执行增量对账；
   - 提供 `POST /api/refs/rebuild` 并在设置页提供手动**「重建引用索引」**按钮（含上次构建时间与总边数展示）。

---

## 5. 前端嵌入式反向引用组件

1. **升级笔记底部「引用本页」**：扩展 `modules/notes/web/src/noteLink.tsx` 的 `<Backlinks />`，由单一 `/api/notes/{id}/backlinks` 升级为调 `/api/refs?module=notes&type=note&id={id}`，分组展示「引用本页的笔记」与「跨模块关联（项目/日程/闪卡/收藏/警示/行情）」。
2. **公共组件 `<RelatedEntities entity={...} />`**：
   - 放在前端共享层（供各模块通过 `runtime.tsx` 引入），支持按 `inbound`（被谁引用）与 `outbound`（关联到谁）两栏折叠展示，点击任意条目直接调用 `openLink(item.link)` 跳转，并监听相关 `*.changed` SSE 自动刷新；
   - v1 嵌入高关联模块详情页/抽屉：`projects`（项目详情）、`schedule`（日程/待办详情）、`books`（书籍详情）、`collect`（收藏详情）、`codelab`（仓库详情）、`warnings`（警示详情）、`market`（标的详情）、`deploy`（部署项目详情）、`assets`（素材详情）。

---

## 6. 多端同步归属与 8 项检查清单（`AGENTS.md §1`）

- **同步归属决策**：**全部明确排除（不同步）**。
  - `GET /api/search` 为实时查询，无持久化用户数据；
  - `entity_refs` 与 `entity_refs_meta` 为严格可再生的派生索引，落盘于 `cache.db`，随业务数据多端同步后在本机自动重建，不产生额外同步流量、不引入任何同步回环风险。
- **8 项检查核对**：不写入 Outbox（`RecordSyncChange`）、不改写任何业务表、跨模块引用保持弱引用（目标缺失时返回 `missing: true` 而非报错）、不触碰加密笔记明文与任何凭据。

---

## 7. 首页组件核对（`AGENTS.md §2`）

本功能**不新增**首页工作台组件，无需修改 `homeRegistry.tsx` 与后端 `HomeBlocks()`。

---

## 8. 分阶段实施与验收用例

### 实施阶段

1. **Phase 1（聚合检索）**：实现 `internal/search` 引擎、18 个模块 `SearchProvider`、`GET /api/search` 与 `workbench.search.v1`，并将 `web/src/shell/globalSearch.ts` 切换至统一聚合检索。
2. **Phase 2（边索引后端）**：在 `cache.db` 建 `entity_refs` 表、实现全部显式边提取器、三层自愈、`GET /api/refs`、`POST /api/refs/rebuild` 与 `workbench.backlinks.v1`。
3. **Phase 3（嵌入式 UI）**：升级 `noteLink.tsx` 与抽公共 `<RelatedEntities>` 面板接入 9 个高关联模块。

### 关键自动化验收用例

- **检索全覆盖与性能**：18 个模块逐一构造样本数据，`GET /api/search` 均可命中并返回有效 `UiLink`；注入单个慢 Provider（300ms）验证超时熔断（整体响应 `< 180ms`）且其他 17 个模块正常返回。
- **查询语法与隐私**：验证 `@proj`、`@warn`、`@book`、`#tag` 组合过滤正确；验证加密笔记不因正文关键词被命中、`devtools`/`deploy`/`assets` 检索结果不含任何密钥字段。
- **图谱增量与自愈**：新建/修改/删除笔记双链、收藏嵌块、关联项目任务、带溯源闪卡，验证 `entity_refs` 增量一致；清空 `cache.db` 后重启，验证自动全量重建后边数一致；模拟多端同步合入远端笔记与项目后验证对账更新。
- **Schema 门禁**：`go test ./cmd/dashbord -run TestModuleMigrationsMatchFlagshipSchema` 通过（`entity_refs` / `entity_refs_meta` 正确登记在 `hostCacheTables`）。
