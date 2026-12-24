# Workbench 服务注册与前后端声明式能力/区块挂载架构方案

> 状态：**已完成**（2026-12-23 启动，2026-12-24 Phase 5 收官并发布内核 v0.5.0；各阶段见文末「实施记录」）。设计确认于 2026-12-22。
> 前置：`docs/plans/flagship-on-workbench-app.md`（M0–M6）、`docs/plans/module-data-unify.md`（U0–U6）；与 `docs/plans/shell-convergence.md`（v0.4 壳层收敛）前端 C3/C4 协同演进。

## 0. 实施前核查与决定（2026-12-23）

**分支与版本**：旗舰 `feat/service-registry`（自未合并的 `feat/shell-convergence` 切出，整体完善后再一并合入 main）；内核 `feat/v0.5-registry`。内核 Go 由 v0.3.0 直接升至 **v0.5.0**（与前端版本号对齐），打 tag / 发版前单独确认。Phase 4（托管型外部连接器）**纳入范围**，推翻此前「外部连接器不做进程托管」的决定，按 Phase 1→4 顺序实施。

**与本文现状描述的出入（以此为准）**：
- `web/src/shell/notesHost/` 与 16 个 `*Host/` 目录已在壳层收敛 C8 删除；胶水现位于 `web/src/integrations/notes/`（articleRef/collectRef/marketRef/warningRef/pluginRef/editor）与 `web/src/integrations/projects/`（LocalRunCard、ProjectsCapabilityHost）。下文 Phase 1/3 中「删除 notesHost / *Host」均指删除这两个目录。
- 模块私有 `LLMRequest` 实为 10 处；前端跨模块导入 42 处（schedule 24、notes 15、projects 3）。
- 旗舰的 `workbench.App` 由 `internal/apphost` 在 `main.go` 末尾才构建，模块此前已手工装配并启动：Phase 1 起须先建 App（或至少先取得 `HostContext`），再注册模块。

**追加的架构护栏（Phase 0 起作为门禁）**：
1. **契约叶子包**：每个提供方模块有 `modules/<x>/contract`，只放能力 ID 常量、请求/响应结构体、错误码与 `broker.Capability[Req,Res]` 描述符；只允许导入标准库与 `workbench/broker`，不得导入 `dashbord/*` 或其他契约包（共用类型下沉内核）；不得出现 interface 与非 `Validate()` 方法。业务包跨模块只允许导入对方的 `/contract`（`hostkit` 例外）。
2. **契约版本**：`.v1` 只增可选字段，不兼容走 `.v2`；每个能力由提供方用 `moduletest.GoldenJSON` 锁定 JSON 金样。
3. **前端契约**：`@workbench-modules/<x>/contract` 只导出类型与 ID 常量；lint 仅放行 `import type` 导入 contract（Phase 3 门禁由「跨模块导入 = 0」改为「仅剩 contract 的 type-only 导入」）。
4. **事件登记**：Manifest 声明 `Emits` / `Subscribes`，`App.ValidateTopology()` 拒绝悬空订阅与不合规事件名。
5. **区块无损保留**：贡献方被关闭时，容器必须原样保留未注册块的原始属性；须有「关闭模块 → 编辑 → 保存 → 重新开启」字节一致测试。
6. **表访问门禁**：模块 SQL 只能访问自身前缀表（静态扫描）。
7. **本地能力类型**：`ProvideWithLocal` 传递的 Go 类型只能来自 `hostkit` 或内核。
8. **运行时加固**：模块后台 goroutine 统一经 `module.Go` / `host.Context.Go`（recover 并记录）。隔离表述修正为「源码隔离不变，第三方依赖版本统一」。
9. **同步清单等价**：自动收集的同步模块元数据（优先级、默认勾选、本机专属、刷新事件）须与旧版 `internal/syncer/flagship.go` 快照比对一致。
10. 备选（Phase 4 再定）：由契约结构体导出 JSON Schema 供第三方连接器与 TS 生成类型。

## 目标说明

将 `github.com/tp-life/workbench` 确立为真正的**入口与服务注册层（Service Registry & Capability/Slot Bus）**，消除目前 `cmd/dashbord/main.go`（1,484 行）、`cmd/dashbord/ai_adapters.go`（222 行）、`internal/broker/adapters*.go`（581 行）以及前端 `web/src/shell/notesHost/` 与 `modules/*/web/src/integrations.tsx` 中大量手写的跨模块适配器与硬编码集成胶水。

重构后的核心模型：

1. **后端——模块自注册与能力协议化**：
   - `workbench.App` 是唯一的宿主入口与服务注册表；模块在 `app.Register(mod)` 时自动获得宿主平台服务（`Broker`、`Bus`、`AI`、`Tokens`、`Features`、`Capabilities`、`ProxyResolver`、`BlobChannel`、`Store` 等），主动声明自己提供的能力（`CapabilitySpec`）、扩展点（`SlotSpec` / `ExtensionPoint`）、依赖的能力（`Consumes`）、同步适配器、首页块与生命周期绑定。
   - 当模块 A（如阅读 `rss`）需要向模块 B（如笔记 `notes`）写入内容时，不再通过 `main.go` 手写 `rssNoteSinkAdapter`，而是直接查询 `Broker` 确认 `notes.create.v1` 已注册且启用，按能力协议通过 `broker.Invoke[Req, Res]` 发送内容；若 `notes` 未注册或被关闭，按 Gate 1 优雅降级。
2. **前端——声明式能力与区块/插槽挂载**：
   - 容器型模块（如 `notes`）只声明自己开放的扩展槽位与区块协议（如 `notes.editor.slash`、`notes.content.block`、`notes.toolbar.actions`、`notes.editor.selection`），以及供其他模块调用的前端能力（如 `notes.pick_and_append.v1`、`notes.open.v1`），**绝不硬编码任何其他模块的名字或组件**。
   - 贡献方模块（如 `rss`、`collect`、`market`、`warnings`、`assets`、`practice`、`plugins`）在自身 `setup(ctx)` 中按声明挂载到目标槽位/区块，并通过 `ctx.capabilities.isAvailable(...)` / `ctx.capabilities.call(...)` 调用已注册模块的能力，彻底移除跨模块直接 `import` 和 `web/src/shell/notesHost/` 手工胶水。

---

## 现状根因盘点

| 层级 | 现状问题 | 代码位置与规模 |
| --- | --- | --- |
| **后端装配入口** | `main.go` 手工逐个构造模块、逐个赋值 `.Events`/`.AI`/`.ProxyResolver`/`.PublicOnly`、逐个 `RegisterCapabilities`、`featReg.Bind`、`syncMod.Register`、`defaultHomeCatalog` 枚举 | `cmd/dashbord/main.go`（1,484 行，后 700 行为手写适配器） |
| **后端 AI 桥接** | 12 个模块各自私有定义 `LLMRequest`/`LLMResult`，被迫手写 12 个桥接函数（尽管 `workbench/ai` 已在内核） | `cmd/dashbord/ai_adapters.go`（222 行） |
| **后端跨模块调用** | 19 个模块中仅 `schedule` 直接调用 `Broker`；其余 18 个模块各自定义私有 `NoteSink`/`CollectSource` 等接口，导致 `internal/broker/adapters*.go` + `main.go` 出现双重适配（仅 `NoteSink` 就重复写了 7 个 struct） | `internal/broker/adapters*.go`（581 行） |
| **后端多源聚合** | `schedule.External` 由 `main.go` 手工把 `projects`/`market`/`practice`/`plugins` 4 个日历源拼成切片，缺少通用「扩展点多提供者聚合」原语 | `cmd/dashbord/main.go` |
| **前端区块挂载** | `modules/notes/web` 在 `integrations.tsx`/`slash.tsx`/`BlockEditor.tsx`/`NotePage.tsx` 硬编码 `ArticlePickerPanel`/`MarketBlock`/`CollectBlock`/`WarningBlock`/`AssetPickerModal`，由 `web/src/shell/notesHost/` 手工拼装 | `web/src/shell/notesHost/editor.tsx`、`modules/notes/web/src/integrations.tsx` |
| **前端跨模块调用** | `modules/rss/web/src/NoteTarget.tsx` 直接 `import { notesApi } from '@workbench-modules/notes/api'`，未检测 `notes` 能力注册状态，亦无法由 `notes` 统一演化选择/写入体验 | `modules/rss/web/src/NoteTarget.tsx` 及 20+ 处 `@workbench-modules/*` 跨模块引用 |

---

## 已确认的核心架构决策

1. **同步演进 `github.com/tp-life/workbench` 内核 + `dashbord`**
   - 内核仓严格保持**零业务字面量**（不得出现 `notes`/`rss`/`market`/`collect`/`schedule` 等业务词），每批修改须通过 `workbench/scripts/check-kernel-boundary.mjs`。
   - 开发联调沿用仓外 `GOWORK` 与前端本地 tarball 链接；打 tag / 发版前单独确认。
2. **能力协议驱动（零模块间 Go/TS 直接依赖）**
   - 后端模块直接持 `Broker`，按能力 ID（如 `notes.create.v1`）查验并泛型调用，内置模块与第三方插件走同一协议。
   - 前端模块通过 `ctx.capabilities` 与 `ctx.slots` 交互，逐步清零 `@workbench-modules/<other>` 跨模块源码导入。
3. **端到端标杆先行，前端融入 `shell-convergence`**
   - 先打通内核基础原语（Phase 0）+ **笔记 (`notes`) ↔ 阅读 (`rss`)** 前后端双向闭环（Phase 1），再分批清理其余 17 个模块后端适配器（Phase 2）与前端区块挂载（Phase 3，替代原 `shell-convergence.md` §4.3 的 `configureXxxIntegrations` 手写胶水）。
4. **数据面、同步与首页布局零破坏（遵循 `AGENTS.md` §1 & §2）**
   - 不新增/修改任何 SQLite 业务表、不改动任何 `sync_state`/outbox `entityID` 或 payload 格式；各模块 `SyncAdapter()` 由 `App.Register(...)` 自动收集，与既有设备 100% 字节等价。
   - 首页块 ID 保持不变，改为由已注册模块的 `HomeContributor` 自动汇总。
5. **收口为单一根 `go.mod`（删除 19 个 `modules/*/go.mod`）**
   - `modules/*` 属于当前业务仓内模块，不再各自维护独立 `go.mod` / `go.sum`（消除 19 条 `replace`、20 处版本联动升级与 21 行 `GOWORK`）。
   - 模块隔离改由「独立包边界 + CapabilityBroker 通信 + `scripts/check-kernel-boundary.mjs` 静态导入门禁（禁止 `modules/<A>` 导入 `dashbord/internal/*` 或其他 `modules/<B>`）」强制保障，隔离强度不变、维护成本降为 1/20。

---

## 整体目标架构

### 1. 后端：Workbench 服务注册与能力协议总线

```mermaid
flowchart TB
    Main["cmd/dashbord/main.go (~280行)<br/>仅做配置加载 + app.Register(mods...)"]

    subgraph Kernel["github.com/tp-life/workbench (入口与服务注册层)"]
        App["workbench.App"]
        Host["host.Context (平台服务上下文)<br/>Broker / Bus / AI / Tokens / Features /<br/>Capabilities / Proxy / Blobs / Store / DataDir"]
        Broker["broker.Broker<br/>• Capability Registry (1对1能力)<br/>• Extension Point Registry (1对多聚合)<br/>• Slot Topology (前端槽位元数据)<br/>• 4-Gate 门控 + 泛型 Invoke"]
    end

    subgraph Notes["modules/notes (独立业务模块)"]
        NotesReg["Register(host)"]
        NotesCap["声明能力:<br/>notes.create.v1 / notes.append.v1 /<br/>notes.append_daily.v1 / notes.search.v1 /<br/>notes.list.v1 / notes.get_markdown.v1"]
        NotesSlot["声明槽位:<br/>notes.toolbar.actions / notes.editor.slash /<br/>notes.content.block / notes.editor.selection"]
    end

    subgraph RSS["modules/rss (独立业务模块)"]
        RSSReg["Register(host)"]
        RSSCap["声明能力:<br/>rss.extract_page.v1 / rss.html_to_markdown.v1 /<br/>rss.article_markdown.v1 / rss.list_articles.v1"]
        RSSConsume["按需调用:<br/>if broker.Available('notes.create.v1')<br/>broker.Invoke(ctx, b, 'rss', 'notes.create.v1', req)"]
    end

    Main -->|"app.Register(notesMod, rssMod, ...)"| App
    App -->|"自动注入 Host"| NotesReg
    App -->|"自动注入 Host"| RSSReg
    NotesReg --> NotesCap & NotesSlot --> Broker
    RSSReg --> RSSCap --> Broker
    RSSConsume -->|"4-Gate 校验 + 协议发送"| Broker
    Broker -->|"路由至已注册且启用的 notes"| NotesCap
```

### 2. 前后端端到端交互时序（以「阅读 ↔ 笔记」双向协作为例）

```mermaid
sequenceDiagram
    participant WB as Workbench (Backend App + Frontend Shell)
    participant Notes as Notes 模块 (Go + Web)
    participant RSS as RSS 阅读模块 (Go + Web)

    Note over WB,RSS: 启动注册阶段（顺序无关）
    WB->>Notes: Go: Register(host) / Web: setup(ctx)
    Notes->>WB: 声明后端能力 notes.create.v1 / notes.append.v1 ...
    Notes->>WB: 声明前端能力 notes.pick_and_append.v1 / notes.open.v1
    Notes->>WB: 声明前端槽位/区块 notes.editor.slash & notes.content.block

    WB->>RSS: Go: Register(host) / Web: setup(ctx)
    RSS->>WB: 声明后端能力 rss.article_markdown.v1 / rss.list_articles.v1 ...
    RSS->>WB: 向 notes.editor.slash 挂载「引用文章 / AI 摘要」项及选择器
    RSS->>WB: 向 notes.content.block 挂载 rss 文章引用块渲染器（可选）

    Note over WB,RSS: 场景 1：阅读把文章/划词内容发送到笔记
    RSS->>WB: 检查 isAvailable("notes.create.v1") / isAvailable("notes.pick_and_append.v1")
    alt notes 已注册且已启用
        RSS->>WB: Invoke("notes.create.v1", {title, markdown, source})
        WB->>Notes: Gate 1-4 校验通过 → 执行 createNoteCapability
        Notes-->>RSS: 返回 {id, title, updated_at}
    else notes 未注册或已停用
        WB-->>RSS: 按钮自动隐藏 / 后端返回 ERR_CAPABILITY_UNAVAILABLE (409/503)
    end

    Note over WB,RSS: 场景 2：用户在笔记编辑器输入 "/" 或渲染扩展块
    Notes->>WB: useSlotSlashItems("notes.editor.slash") / useSlotBlocks("notes.content.block")
    WB-->>Notes: 返回当前所有已启用模块挂载的斜杠项与区块定义（含 RSS）
    Notes->>RSS: 用户点击「引用文章」→ 调用 RSS 挂载的 picker 回调并传入 EditorInsertContext
    RSS->>Notes: ctx.insertMarkdown(...) / ctx.insertBlock(...)
```

---

## 核心运行机制设计（通讯、发现、平台底座与前端调用）

### 3. 跨模块通讯：四通道分层模型（而非单一 EventBus）

模块间交互按「是否需要返回值 / 权限门控 / 聚合方向 / 是否涉及 UI」分为 4 条正交通道，各司其职：

| 通讯通道 | 语义与拓扑 | 门控与错误处理 | 适用场景与示例 |
| --- | --- | --- | --- |
| **CapabilityBroker** | 同步请求-响应（1 → 1） | 4-Gate 门控（模块启用/可见性/授权/宿主能力）+ 超时/环路保护，直接返回错误码 | 写操作或有明确返回值的查询：`rss → notes.create.v1`（需返回笔记 ID 或 423 加锁错误）、`notes → market.note_snapshot.v1`、`rss 前端 → notes.pick_and_append.v1` |
| **ExtensionPoint** | 同步多源聚合（1 ← N） | 自动跳过未启用提供方，单方失败隔离不拖垮整体 | 聚合多个未知提供方的数据：`schedule` 声明 `schedule.calendar_items.v1`，`projects`/`market`/`practice`/`plugins` 各自贡献日历条目 |
| **EventBus** | 异步事件广播（1 → N） | 异步非阻塞，发布方不感知订阅者 | 状态通知、事后联动与前端 SSE 实时刷新：`notes` 广播 `notes.purged` → `warnings` 自动解绑；`proxyd` 广播 `connector.status` → `market` 重置代理；同步完成发 `<mod>.changed` → 前端刷新 |
| **Slot Registry** | 前端 UI 声明式挂载（容器 ↔ N 贡献方） | 自动按贡献方启用状态与 `when(meta)` 过滤 | 界面区块/动作/命令拼装：`rss` 向 `notes.editor.slash` 挂「引用文章」，`collect`/`market`/`warnings` 向 `notes.content.block` 挂各自渲染块 |

### 4. 模块与能力发现机制（Capability-Based Discovery）

模块**不发现“某个 Go 结构体或具体模块实例”**，而是向 Workbench 注册中心发现**“某个能力 ID / 槽位 ID / 扩展点 ID 当前是否已注册且可用”**，天然消除启动注册顺序依赖，并支持运行时热开关：

```mermaid
flowchart LR
    subgraph Reg["① 注册阶段（顺序无关）"]
        M1["模块 A (notes)<br/>Provide('notes.create.v1')<br/>DeclareSlot('notes.content.block')<br/>Frontend provide('notes.pick_and_append.v1')"]
        M2["模块 B (rss)<br/>DeclareConsumer('notes.create.v1')<br/>ContributeSlash('notes.editor.slash')"]
    end

    subgraph Center["② Workbench 注册与发现中心"]
        BackendReg["Backend Broker + Features + HostCaps<br/>• 实时 4-Gate 可用性计算<br/>• GET /api/modules (清单)<br/>• GET /api/broker/v1/topology (实时拓扑)"]
        SSE["EventBus → SSE<br/>features.changed / plugins.changed"]
        FrontReg["Frontend ShellBroker<br/>• 合并后端拓扑 + 前端本地能力/槽位<br/>• 订阅 SSE 自动刷新<br/>• 懒唤醒 onCapability / onSlot 插件"]
    end

    subgraph Discover["③ 运行时发现与降级"]
        BCheck["后端调用前:<br/>broker.Available(b, 'notes.create.v1')<br/>→ 可用则 Invoke / 不可用优雅降级"]
        FCheck["前端渲染期:<br/>useCapabilityAvailable('notes.pick_and_append.v1')<br/>useSlotBlocks('notes.content.block')<br/>useSlotSlashItems('notes.editor.slash')"]
    end

    M1 & M2 --> BackendReg
    BackendReg -->|"GET /api/broker/v1/topology"| FrontReg
    BackendReg --> SSE -->|"拓扑变更推送"| FrontReg
    BackendReg --> BCheck
    FrontReg --> FCheck
```

- **顺序无关**：`rss` 即使在 `notes` 之前 `app.Register`，`DeclareConsumer` 只记录拓扑边；真正查找发生在请求/调用当下（Late Binding）。
- **实时热响应**：用户在「模块与功能」关闭 `notes` 时，后端 Gate 1 立即拦截 `notes.*` 调用，同时 SSE 通知前端 `ShellBroker` 刷新，阅读器内所有依赖 `notes` 能力的按钮瞬时隐藏，无需刷新页面或重启服务。

### 5. 全模块共用平台底座：全局 AI 与多端同步的实现

AI 与多端同步属于 **Workbench 内核一等基础设施**，而不是业务模块；它们通过「**内核托管 + 双向契约（Push 服务注入 / Pull 声明收集）**」服务所有模块：

```mermaid
flowchart TB
    subgraph KernelInfra["Workbench 内核平台底座"]
        AI["workbench/ai.Service (Push 注入)<br/>• 统一加密配置 / 代理路由 / SSE 流式<br/>• OpenAI 兼容 + ASR + TTS<br/>• Provider 扩展点 (anthropic SDK 子模块)"]
        Sync["workbench/syncer.Engine (Pull 收集 + 托管)<br/>• E2EE 口令派生 / HLC 时钟 / 三路冲突合并<br/>• S3/R2 后端 / 快照回滚 / GC<br/>• 加密 BlobChannel 通道工厂"]
        ModData["workbench/moduledata (零代码托管)<br/>• ctx.collection() 字段级 HLC 自动同步<br/>• ctx.blobs 加密文件同步"]
        Prefs["PreferencesAdapter<br/>• 按 PrefEntitySpec 注册全局偏好项<br/>• ai / layout / sidebar / module_settings"]
    end

    subgraph HeavyMod["重业务模块 (notes / rss / schedule / ...)"]
        UseAI["Register(h): m.AI = h.AI()<br/>直接调用 Stream / TranscribeFile (0 适配器)"]
        ImplSync["实现 syncer.Provider + syncer.MetaProvider<br/>• 写操作记 RecordSyncChange<br/>• App.Register 自动收集 Adapter 与刷新事件<br/>• 大文件直接取 h.BlobChannel(modID)"]
    end

    subgraph LightMod["轻量模块 / 第三方插件"]
        UseCol["直接用 ctx.collection() / ctx.blobs<br/>零同步代码自动享受 E2EE 多端同步"]
        UseAI2["直接用 ctx.ai.generate() / Broker AI 能力"]
    end

    AI -->|"host.Context 注入"| UseAI
    AI --> UseAI2
    AI -.->|"注册 ai PrefEntitySpec"| Prefs
    ImplSync -->|"App.Register 自动收集"| Sync
    Sync -.->|"合并后自动发 <mod>.changed"| HeavyMod
    ModData -->|"内置 RecordsAdapter"| Sync
    Prefs -->|"内置 preferences 适配器"| Sync
    UseCol --> ModData
```

- **AI 能力具体变化**：`modules/*` 统一依赖内核 `github.com/tp-life/workbench/ai`，直接从 `host.Context.AI()` 获取 `*ai.Service`，彻底删除 `cmd/dashbord/ai_adapters.go` 中的 12 个手写桥接；第三方 LLM SDK（如 Anthropic）继续以内核子模块 `aianthropic.Register(app.AI())` 挂载，保持内核轻量。
- **同步能力具体变化**：
  - 在 `workbench/syncer` 新增可选接口 `MetaProvider`（`SyncMeta() ModuleMeta` + `SyncRefreshEvents() []string`），由各模块自行声明同步元数据与同步后触发的刷新事件；
  - `App.Register(mods...)` 自动收集 `syncer.Provider` 和 `MetaProvider`，消除 `cmd/dashbord/main.go` 的 22 行 `syncMod.Register(...)` 和 `internal/syncer/flagship.go` 中手工维护的 `switch mod` 刷新事件表；
  - 大文件加密通道（如 `collect`/`books`）统一通过 `host.Context.BlobChannel(moduleID)` 获取内核封装好的 `SealedBlobStore`，消除 `main.go` 中两份重复的 80 行加密 Blob 适配器；
  - 既有 SQLite 表、outbox `entityID`、payload 字节与 `CanonicalHash` 保持 **100% 不变**，确保与老版本设备无缝互同步（`AGENTS.md` §1）。

### 6. 跨模块前端组件调用与页面跳转规范（4 种标准模式）

前端**严禁模块 A 直接 `import` 模块 B 的 React 组件或 API 文件**。所有跨模块 UI 协作统一收口为以下 4 种模式，由 `@workbench/sdk` + `@workbench/shell` 提供标准支撑：

```mermaid
flowchart TB
    Caller["调用方模块 (如 首页 / 待办 / 阅读 / 项目)"]

    Caller -->|"模式 1：弹窗/抽屉交互<br/>ctx.capabilities.call('schedule.open_event_editor.v1', input)"| CapUI["目标模块注册的前端能力 (UI Delegation)<br/>schedule 自行经 ctx.ui.openModal() 渲染 EventDialog<br/>Promise 返回 { saved, data }"]
    Caller -->|"模式 2：跨模块跳转/深链<br/>ctx.capabilities.call('rss.open_article.v1', {articleId})<br/>或 ctx.navigate({module:'rss', tab:'reader', ref:id})"| NavUI["目标模块注册的导航能力 / Shell 路由器<br/>自动检查模块启用状态 + 路由演进完全内聚"]
    Caller -->|"模式 3：页面内嵌组件/区块<br/><SlotCardHost/> / <SlotActionBar/> / HomeBlock / BlockSlot"| SlotUI["目标模块在 setup(ctx) 声明挂载<br/>容器只认槽位 ID，零外部组件 import"]
    Caller -->|"模式 4：纯无状态通用 UI<br/>import { MarkdownView, Dialog } from '@workbench/ui'"| SharedUI["@workbench/ui 公共设计系统<br/>不属于任何业务模块"]
```

| 场景类型 | 典型例子 | 推荐机制 | 具体调用方式与解耦效果 |
| --- | --- | --- | --- |
| **1. 弹窗 / 抽屉交互** | 首页点击「新建日程」调用日程编辑框；项目页调用待办编辑框；阅读页调用「选择笔记并追加」弹窗 | **Level-3 前端能力委托**<br/>`ctx.capabilities.provide` + `ctx.ui.openModal` / `openDrawer` | 日程在 `setup(ctx)` 注册 `schedule.open_event_editor.v1`（内部按需懒加载 `EventDialog` 并通过 `ctx.ui.openModal` 挂载）；首页只需 `useCapabilityAvailable('schedule.open_event_editor.v1')` + `await ctx.capabilities.call(...)` 拿回 `{ saved, event }`。**日程表单怎么改版，首页 0 改动** |
| **2. 跨模块跳转 / 深链** | 待办里点击关联条目跳转到阅读的某篇文章；笔记点击跳转到收藏项 | **语义化打开能力**（优先）或 **标准 `RouteTarget` 导航** | ① 推荐：阅读注册 `rss.open_article.v1`，待办调用 `ctx.capabilities.call('rss.open_article.v1', { articleId })`（阅读内部改 URL 结构不影响待办）；② 通用数据携带 `Link{Module, Tab, Ref}`，直接 `ctx.navigate(link)`，由 Shell 统一校验模块开关并优雅提示未启用 |
| **3. 页面内嵌组件 / 区块** | 首页显示日程卡片；笔记正文嵌行情/收藏块；阅读侧栏挂插件伴读卡 | **声明式 Slot / Block / HomeBlock** | 首页卡片由日程模块通过 `WorkbenchModuleUI.homeBlocks` 自带导出；文档内嵌块由贡献方注册到 `notes.content.block`；侧栏/顶栏通过 `<SlotCardHost>` / `<SlotActionBar>` 声明挂载 |
| **4. 纯无状态展示组件** | Markdown 渲染、代码高亮、Mermaid 图表、通用表单 | **下沉到 `@workbench/ui`** | 彻底杜绝 `rss`/`collect`/`market` 从 `@workbench-modules/notes/markdown` 偷引内部文件 |

> **内核小增补（Phase 0 前端）**：在 `@workbench/sdk` 的 `HostUIApi` 中除已有的 `openDrawer`、`confirm`、`toast` 外，补充 `openModal({ title, description?, width?, render: ({ close }) => ReactNode }): CleanupFn`，让任意模块在 `setup(ctx)` 提供的 UI 能力都能直接拉起宿主统一风格且无挂载点依赖的模态框。

### 7. 修改隔离性评估：能否达到「改一个模块 95% 不影响其他模块」？

**结论：可以达到 95%+ 的修改隔离率，但前提是把约束变成自动化门禁，而不是靠人工自觉。**

#### 7.1 为什么 95%+ 的日常修改完全隔离？
采用本架构后，以下高频改动全部被封装在**单个模块目录内**，其他模块 0 文件修改、0 编译级联、0 运行时破坏：
- 修改模块内部 SQLite 表结构（新增字段/表/索引）、内部 HTTP 接口、业务逻辑与后台任务；
- 重构模块前端页面、拆分组件、替换编辑弹窗/表单交互、调整样式或本地缓存；
- 调整模块内部的 AI Prompt、同步合并细节、或新增可选能力（如 `notes` 新增一个 `.v1` 能力）。

#### 7.2 剩下的 ~5%（真正会跨越模块边界的变更）与应对策略

| 剩余 ~5% 耦合来源 | 影响方式 | 工程化防爆措施 |
| --- | --- | --- |
| **1. 能力契约破坏性变更** | 改动已发布能力（如 `notes.create.v1`）的必填入参或删改返回字段 | **强制版本化**：`.v1` 只允许向后兼容地新增可选字段；不兼容变更必须发 `.v2`，老版本保留过渡期并配契约单测 |
| **2. 业务语义/权限策略收紧** | 如笔记新增「加密目录禁止写入」返回新错误状态 | 统一经 Broker 返回结构化错误，消费方按通用失败提示展示，不假设内部实现 |
| **3. 平台内核契约演进** | 升级 `@workbench/sdk` 或 `workbench/host` 公共接口 | 极低频变更，内核遵循语义化版本（semver）与显式升级批次 |
| **4. 存量紧耦合子域** | 如当前 `modules/deploy` 直接导入了 `hostkit`/`projects`/`localsvc`/`frp` | 明确区分「纯基础设施库（`hostkit`）」与「业务模块」；其余跨业务模块 Go 直接导入随 Phase 2D 清零 |

#### 7.3 守住 95% 隔离率的 4 条自动化 CI 护栏

1. **禁止跨业务模块源码导入门禁（最核心，替代多 `go.mod` 维护开销）**：
   - **Go 侧**：在 `scripts/check-kernel-boundary.mjs` 中基于包导入检查执行两条硬门禁——① 禁止任何 `modules/*` 导入 `dashbord/internal/*`；② 除纯底层库 `dashbord/modules/hostkit`（及 Phase 2D 完成前的过渡白名单）外，禁止 `modules/<A>` 导入 `dashbord/modules/<B>`。
   - **前端侧**：增加静态检查规则——禁止 `modules/<A>/web/` 出现 `import ... from '@workbench-modules/<B>/'`（随 Phase 1–3 清零并锁定为 CI 硬门禁）。
2. **契约版本兼容与单测保护**：每个提供能力的模块自带契约测试，锁定 `.v1` 请求/响应 JSON 结构不被意外破坏。
3. **单模块独立编译与测试门禁**：每个 `modules/<A>` 必须能在不注册其他业务模块的情况下独立通过 `go test ./...`（验证优雅降级而非 nil panic）。
4. **注册表拓扑一致性校验**：启动/集成测试自动校验所有模块 `Manifest().Consumes` 声明的能力 ID 均符合命名规范且无拼写悬空。

---

### 8. 全局音视频播放归属判断 & Workbench 现状完整盘点

#### 8.1 全局音频/视频播放组件：放 `workbench` 还是放业务模块？

**结论：全局播放器底座放 `workbench`（`@workbench/shell`），业务解析与内容编排留业务模块。**

为什么全局音视频播放必须归 `workbench`：
1. **跨页面持久存活**：用户在「阅读」打开播客/视频后切去「笔记」记笔记或切去「日程」，悬浮播放坞不能随页面卸载而中断。
2. **多业务模块共享**：当前已有 `rss`（播客/视频笔记/听书）、`collect`（收藏音视频）、`assets`（素材库预览）、`schedule`（专注白噪音与提示音）、`notes`（录音/音频块互斥）共 **5 个模块**依赖播放与声音焦点管理。
3. **硬件声音焦点互斥（`mediaBus` / `autoDuck`）**：主音视频播放、录音、听书必须互斥，且主音播放时自动压低专注白噪音，这只能由全局唯一的壳层媒体总线协调。

清晰的分层红线：

| 归属 | 负责内容 | 示例 |
| --- | --- | --- |
| **进 `workbench`（`@workbench/shell`）** | 全局播放器状态机、悬浮坞 UI、多轨互斥与进度持久化 | 主音频坞（倍速/进度记忆/来源回跳 `sourceRoute`）、全局视频悬浮/画中画坞（通用 `<video>` 与标准 embed）、环境白噪音轨（`ambient`）+ 音效轨（`sfx`）、媒体互斥与自动闪避（`mediaBus`/`autoDuck`）、通用播放队列/稍后看 |
| **留业务模块** | 平台站点解析、业务鉴权 URL、内容同步高亮、AI 字幕/摘要 | B 站/YouTube 解析与字幕翻译（`rss`）、AI 听书的段落切分与阅读器滚动高亮（`rss`，底层只调内核 TTS 与 `ctx.media` 占焦点）、收藏/素材文件的鉴权流地址（`collect`/`assets`）、笔记内嵌录音块（`notes`） |

#### 8.2 `github.com/tp-life/workbench` 现有后端模块盘点（基于 `v0.3.0`）

| 分层 | Go 子包 | 核心职责 |
| --- | --- | --- |
| **宿主入口与装配** | `workbench`（`app.go`/`brand.go`/`distro.go`/`sync.go`） | `workbench.App` 生命周期、白标品牌解析、发行版清单（`DistroManifest`）、优雅启停 |
| **HTTP 壳与安全** | `core`、`httpx`、`apitokens`、`webui` | 根路由器、AuthProvider 鉴权扩展点、Origin 守卫、幂等层、作用域 API Token、嵌入式前端静态托管、SSRF/内网拦截（`netguard`）与熔断器 |
| **模块与能力总线** | `module`、`broker`、`features` | 统一模块契约（`Module`/`Migrator`/`Lifecycle`/`Describer`/`HomeContributor`/`Summarizer`/`WeeklyReporter`）、4-Gate 能力与槽位总线（`/api/broker/v1/*`）、每设备功能开关（`Registry`）与宿主运行画像能力门控（`Capabilities`/`CapGate`） |
| **事件与工作台首页** | `events`、`activity`、`workspace` | 异步事件总线 `Bus`、活动中心 `Hub`（SSE 回放/未读/后台任务托盘 `/api/tasks`）、声明式首页布局与汇总引擎（`Home`/`Engine`/侧栏排序） |
| **数据存储与安全底座** | `datadir`、`crypto`、`store`、`objstore`、`moduledata` | 数据目录文件锁、主密钥与 AEAD 加密、SQLite 内核存储与模块迁移、通用 S3/R2 客户端、结构化记录与加密 Blob 服务（`/api/collections/v1`、`/api/blobs/v1`） |
| **多端同步与全局 AI** | `syncer`、`ai`（+ 子模块 `ai/anthropic`） | 通用 E2EE 多端同步引擎（HLC/三路合并/冲突解决/快照恢复/GC/`PreferencesAdapter`/`RecordsAdapter`）、全局 LLM 流式 + 视觉 + ASR + TTS 服务 |
| **扩展与连接器宿主** | `extensions/plugins`、`extensions/connectors`、`connector` | ESM 插件全生命周期（ZIP/GitHub Release/dev 热载/权限审批/KV/受控 Fetch）、动态外部连接器代理（iframe 嵌入 SDK/Tier 3 同步代理/本机服务生成） |
| **契约测试工具** | `moduletest`、`synctest` | 独立模块一致性测试与同步回归验收工具 |

#### 8.3 `github.com/tp-life/workbench` 现有前端能力盘点（基于 `@workbench/*@0.3.1`）

| 前端包 | 已有能力 | 备注（与 `shell-convergence` v0.4 的关系） |
| --- | --- | --- |
| **`@workbench/sdk`** | 完整 TypeScript 契约：`WorkbenchModuleUI`、`WorkbenchModuleContext`（`ui`/`media`/`events`/`capabilities`/`slots`/`commands`/`blobs`/`collection`/`navigate`/`apiFetch`）、`ActionSlotContribution`、`CardSlotContribution`、Broker 拓扑快照类型、iframe 嵌入桥接 `connectEmbedBridge` | **本方案 Phase 0 将扩展**：`HostUIApi.openModal`、`SlotRegistryClient` 增补 `declareSlot`/`contributeSlash`/`contributeBlock` 与原生 React `Card` |
| **`@workbench/ui`** | 基础设计令牌（`tokens.css`/`styles.css`）、动效 hooks（`motion.ts`）、焦点捕获与模态壳（`ModalShell`）、表单防误关（`useFormGuard`）、基础展示组件（`Page`/`PageHeader`/`Card`/`Pill`/`Tag`/`StatusDot`/`StatGrid`/`StatTile`/`MeterBar`/`Sparkline`/`Toolbar`/`SearchField`/`Segmented` 等） | `shell-convergence` C2 将把旗舰 `web/src/ui` 与完整视觉令牌并入此包；本方案 Phase 3 将无状态 Markdown 渲染等通用展示工具也统一收口至此 |
| **`@workbench/shell`** | ① **应用入口与布局**：`createWorkbenchApp`、`WorkbenchRoot`、`ModuleSidebarLayout`/`SidebarNav`；<br/>② **壳层服务**：`WorkbenchBrokerRuntime`（能力与槽位运行时）、`HostUIProvider`（Toast/Confirm/Drawer）、`MediaProvider`/`useMedia`（基础主轨+白噪音+音效+自动闪避）、主题（`theme`）、页面可见性（`visibility`）、平台快捷键（`platform`）；<br/>③ **通用面板**：`SlotActionBar`/`SlotCardHost`、`CapabilityBusPanel`、`AISettingsPane`、`SyncSettingsPane`、`APITokensPane`、`ModuleDataPane`；<br/>④ **完整插件与连接器运行时**：`PluginHost`/`PluginMount`/`PluginWidget`/`RightDockHost`/`ConnectorFrame`/`SnapshotCard`/`PluginsPanelLazy`/`DynamicConnectors` | `shell-convergence` C3–C6 将把旗舰打磨过的完整响应式布局、首页拖拽、通知中心、视频坞/音频进度记忆/稍后看、完整设置中心全部收敛进此包，删除旧版简陋 `ShellInner` |

---

### 9. 扩展中心升级：托管型外部连接器（GitHub 一键安装 + 本地压缩包导入 + 主进程托管）

针对目前外部连接器「必须先手动跑起程序再填接口地址（鸡生蛋）」以及「强依赖 systemd/launchd、需手配端口与 Token」的痛点，在 `workbench/extensions/connectors` 中引入**应用中心安装协议与主进程托管器（Managed Connector Runtime）**。

#### 9.1 统一软件中心入口（3 种接入来源并存）

| 接入形态 | 安装/接入来源 | 适用场景 | 进程归属 |
| --- | --- | --- | --- |
| **纯前端插件（ESM Plugin）** | GitHub Release ZIP / 本地导入 `.zip` | 纯 UI 与轻量数据应用（数据存内核 `ctx.collection`/`ctx.blobs`） | 无独立进程 |
| **托管型外部连接器（Managed，新默认）** | ① **GitHub 仓库 / Release 一键安装**；<br/>② **本地导入压缩包（`.zip` / `.tar.gz`）** | 带独立后端进程的工具/应用（Go/Rust/单文件服务等），零端口/零 Token 手动配置 | **直接跟随 Workbench 主进程启停**（内置 Supervisor 托管） |
| **外联型外部连接器（External，保留兼容）** | 填写已有 HTTP(S) URL + 凭据 | NAS / 远程服务器 / 团队共享服务 / 开发者本地 `go run` 调试 | 外部自行管理 |

#### 9.2 离线清单与托管启动协议（`workbench-managed-v1`）

彻底消除“程序未启动就拿不到清单”的问题——无论是 **GitHub Release** 还是 **本地导入压缩包**，都共用同一套**离线清单 + 二进制打包约定**：

- **GitHub Release 附件要求**：
  1. 离线清单：`workbench-connector.json`（兼容旧名 `dashbord-connector.json`），安装前直接拉取展示预览与权限确认；
  2. 平台二进制包：按清单 `runtime.asset` 模板匹配 `{version}`/`{os}`/`{arch}`（支持 `.tar.gz` / `.zip` / `.gz` / 单二进制）；
  3. 强制完整性校验：GitHub 原生 asset digest / `checksums.txt` / `<asset>.sha256`（三者皆无则拒绝安装）。
- **本地导入压缩包（`.zip` / `.tar.gz`）结构要求**：
  1. 包根目录包含离线清单 `workbench-connector.json`（或 `dashbord-connector.json`）；
  2. 包含当前平台可执行文件（单平台直接放 `<bin>`，或多平台按 `bin/<os>_<arch>/<bin>` 存放）；
  3. 解压安全防护：强制防路径穿越（Zip Slip 校验）、单文件与总解压体积上限（沿用 `maxToolBinary`）、先解压至隔离临时目录校验通过后再展示预览；用户点击确认授权后原子落盘至 `<data>/tools/<id>/<version>/`。

离线清单新增 `runtime` 托管段（**同时支持 TCP 随机端口与 Unix Domain Socket**）：

```json
{
  "manifest_version": 2,
  "id": "task-shelf",
  "name": "书签架",
  "version": "1.2.0",
  "health_path": "/health",
  "api_prefix": "/api",
  "ui": { "mode": "esm", "base_path": "/ui", "entry": "index.js" },
  "runtime": {
    "protocol": "workbench-managed-v1",
    "asset": "task-shelf_{version}_{os}_{arch}.tar.gz",
    "bin": "task-shelf",
    "args": ["--serve"],
    "transports": ["unix", "tcp"],
    "preferred_transport": "unix",
    "graceful_timeout_sec": 10
  },
  "capabilities": [],
  "slots": [],
  "permissions": ["notify", "cap:notes.create.v1"]
}
```

#### 9.3 主进程托管器（`workbench/extensions/connectors/supervisor`）

```mermaid
flowchart LR
    Src["安装来源<br/>• GitHub owner/repo<br/>• 本地上传 .zip/.tar.gz"]
    Verify["① 离线解析与预览<br/>校验清单 + SHA-256 / Zip Slip<br/>展示权限列表等待用户确认"]
    Stage["② 原子安装<br/>落盘 <data>/tools/<id>/<ver>/<br/>切换 current 指针"]
    Sup["③ Supervisor 拉起子进程<br/>注入 LISTEN_ADDR / LISTEN_UNIX<br/>动态 AUTH_TOKEN / DATA_DIR / PARENT_PID"]
    Ready["④ 就绪握手与反向代理<br/>健康探测 / stdout ready 行<br/>挂载 /api/x/<id>/* + 接入 Broker/Slots"]

    Src --> Verify --> Stage --> Sup --> Ready
```

1. **双传输协议协商（TCP + UDS）**：
   - 若连接器声明支持 `unix` 且当前系统为 Linux/macOS 且 `preferred_transport == "unix"`，Workbench 分配专属 Socket 路径并注入 `WORKBENCH_LISTEN_UNIX=<data>/run/<id>.sock`（权限 `0600`，零端口占用、进程级访问隔离），代理层自动使用 Unix Socket `http.Transport` 转发；
   - 若选择 `tcp`（或运行在 Windows 平台自动降级为 `tcp`），Workbench 分配本机回环空闲端口并注入 `WORKBENCH_LISTEN_ADDR=127.0.0.1:<port>`（亦支持连接器监听 `127.0.0.1:0` 后向 stdout 输出约定的首行 JSON `{"ready":true,"addr":"127.0.0.1:54321"}` 上报实际地址）。
2. **零配置环境变量注入（密钥绝不走命令行 argv）**：
   - `WORKBENCH_TRANSPORT=unix|tcp`
   - `WORKBENCH_LISTEN_ADDR` / `WORKBENCH_LISTEN_UNIX`
   - `WORKBENCH_AUTH_TOKEN=<每次启动动态生成的 32 字节高熵随机 Token>`（仅存内存，由 Workbench 反向代理自动注入，浏览器不可见）
   - `WORKBENCH_DATA_DIR=<data>/connectors-data/<id>`（独立持久化数据目录）
   - `WORKBENCH_PARENT_PID=<主进程 PID>`
3. **严格跟随主进程启停（防孤儿进程）**：
   - **启动**：Workbench 主进程启动完成扩展加载后，自动拉起所有状态为 `enabled` 的托管连接器；在扩展中心停用/启用即实时停止/拉起对应子进程。
   - **优雅停机与防孤儿**：主进程关闭时并发向所有托管子进程发送 `SIGTERM`，等待 `graceful_timeout_sec`（默认 10s）后强杀；Linux 使用 `Setpgid` + `Pdeathsig: SIGTERM`，macOS/Windows 配合进程组 / Job Object + `WORKBENCH_PARENT_PID` 守护，确保主进程异常崩溃时零孤儿进程残留。
   - **崩溃退避与熔断**：异常退出按 `1s → 2s → 5s → 15s` 退避重启；60 秒内连续崩溃 5 次自动熔断标记为 `crashed` 并通过 `EventBus` 推送活动中心告警。
   - **日志、升级与卸载**：stdout/stderr 写入带 5 MiB 上限的滚动日志（`<data>/logs/connectors/<id>.log`），可在扩展中心实时查看；支持从 GitHub 检查新版或再次上传本地压缩包进行**原子升级**（新版本就绪探测失败自动回滚上一版本）；卸载时停止进程并由用户勾选是否清理专属数据目录。

#### 9.4 安全门控与多端同步归属（遵循 `AGENTS.md` §1）

- **安全门控**：沿用宿主 `CapLocalInstall`（服务器模式默认关闭，须显式开启 `DASHBORD_ALLOW_EXEC=1`）；安装与本地导入前必须经用户明确确认来源与权限；绝不静默执行任何远程二进制。
- **同步归属（纳入现有 `connectors` 同步模块，扩展 3 个可选元数据字段）**：
  - **同步字段**：`runtime_mode`（`managed` / `external`）、`install_source`（`github` / `local_archive`）、`source_repo` / `installed_version`、以及既有连接器登记名、已批准权限与 Tier 3 业务数据（若有）。
  - **显式排除（不同步）**：本机二进制文件、动态端口 / UDS 路径、每次启动生成的运行时 Token、子进程 PID、运行日志与专属本地临时文件。
  - **跨设备体验**：设备 B 同步收到登记后，若来源为 `github`，状态显示为「待在本机安装」，用户点击「一键安装并启动」即可按 B 设备 OS/Arch 拉取运行；若来源为 `local_archive`，提示「此连接器由其他设备本地压缩包导入，请在本机导入对应压缩包以启用」。

---

## 详细改动设计

### 第一层：Workbench 内核（`github.com/tp-life/workbench`）

#### 1.1 后端模块注册与平台服务上下文

##### [NEW] `workbench/host/host.go` & `workbench/module/host.go`

为避免 `module` 与 `broker`/`events`/`ai`/`store` 之间的包循环依赖：
- 在 `workbench/module` 新增极简可选接口 `FeatureBinder`（`FeatureID() string`，用于声明子模块归属的开关 ID，如 `books` → `"rss"`、`deploy`/`local` → `"projects"`）。
- 新增独立包 **`workbench/host`**（导入 `module`/`broker`/`events`/`ai`/`store`/`apitokens`/`features`/`syncer`/`objstore`），定义强类型的宿主平台上下文与自注册接口：

```go
package host

type Context interface {
	Broker() *broker.Broker
	Bus() *events.Bus
	Store() *store.Store
	AI() *ai.Service
	Features() *features.Registry
	Capabilities() *features.Capabilities
	Tokens() *apitokens.Service
	DataDir() string
	ModuleEnabled(id string) bool
	ProxyResolver() func(context.Context) (string, error)
	BlobChannel(ctx context.Context, moduleID string) (syncer.BlobStore, error)
	BlobChannelHint(moduleID string) string
	ObjectStore(cfg objstore.Config) (*objstore.Client, error)
	DeviceInfo() (id, name string)
}

// Registrar 由支持向 Workbench 自注册的业务模块实现；App.Register(mod) 自动回调。
type Registrar interface {
	Register(h Context) error
}
```

##### [MODIFY] `workbench/broker/broker.go` + [NEW] `workbench/broker/invoke.go` + [NEW] `workbench/broker/extension.go`

在现有 `workbench/broker` 上补齐 3 个核心原语，使模块直接以协议方式通信而不再写任何 Go Adapter：

1. **可用性查询与泛型能力调用（`invoke.go`）**：
```go
// Available reports whether capabilityID is registered AND currently usable (module enabled + host cap satisfied).
func Available(b *Broker, capabilityID string) bool

// Invoke executes capabilityID on behalf of callerID with automatic JSON marshaling/unmarshaling,
// 4-gate enforcement, and consumer topology tracking.
func Invoke[Req, Res any](ctx context.Context, b *Broker, callerID, capabilityID string, req Req) (Res, error)

// InvokeVoid is Invoke for capabilities with no meaningful response payload.
func InvokeVoid[Req any](ctx context.Context, b *Broker, callerID, capabilityID string, req Req) error
```
2. **多提供者扩展点聚合（`extension.go`）**：
```go
type ExtensionSpec struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

func (b *Broker) RegisterExtensionPoint(ownerID string, spec ExtensionSpec)
func (b *Broker) ContributeExtension(contributorID, extensionPointID string, handler HandlerFunc) error
func CollectExtensions[Req, Res any](ctx context.Context, b *Broker, callerID, extensionPointID string, req Req) ([]ExtensionResult[Res], error)
```

##### [MODIFY] `workbench/app.go` & `workbench/syncer/types.go`

- `workbench/syncer` 新增可选接口 `MetaProvider`（`SyncMeta() ModuleMeta` + `SyncRefreshEvents() []string`）。
- `App` 新增选项：`WithProxyResolver(fn)`、`WithBlobChannelProvider(p)`、`WithDeviceInfoProvider(fn)`。
- `App.Register(mods...)` 统一完成 6 件事：
  1. 执行 `Migrator`（未设置 `WithHostSchema` 时）。
  2. 若模块实现 `host.Registrar`，注入 `app.hostContext()` 调用 `mod.Register(h)`。
  3. 自动登记 `Manifest` 中的 `Slots`、`SlotItems`、`Consumes` 到 `Broker`。
  4. 自动收集 `syncer.Provider` 与 `syncer.MetaProvider`（消除 `main.go` 手写 22 行 `syncMod.Register` 与 `flagship.go` 刷新事件 `switch`）。
  5. 自动收集 `HomeContributor` 到 `App.HomeBlocks()`（消除 `main.go` 顶部 19 行 `defaultHomeCatalog`）。
  6. 自动绑定 `Lifecycle` 到 `Features`（尊重 `module.FeatureBinder`）。

---

#### 1.2 前端：声明式区块与扩展槽位注册引擎（`@workbench/sdk` & `@workbench/shell`）

##### [MODIFY] `workbench/packages/sdk/src/index.ts`

扩展 `HostUIApi`（补齐 `openModal`）和 `SlotRegistryClient`（完全向后兼容现有 `contributeAction` / `contributeCard`，零业务词）：

```ts
export interface DeclaredSlotSpec {
  id: string
  ownerId: string
  kind: 'action' | 'card' | 'slash-command' | 'block' | 'selection-action'
  title: string
  description?: string
}

export interface CommandInsertContext {
  insertMarkdown: (md: string) => void
  insertBlock: (blockType: string, attrs: Record<string, any>) => void
  openPopover: (render: (props: { rect: DOMRect; close: () => void }) => ReactNode) => void
  openModal: (render: (props: { close: () => void }) => ReactNode) => void
  rect: DOMRect | null
  meta: Record<string, any>
}

export interface SlashSlotContribution {
  id: string
  contributorId: string
  target: string
  title: string
  hint?: string
  icon?: string | ComponentType<{ className?: string }>
  keywords?: string
  group?: string
  badge?: string
  when?: (meta: Record<string, any>) => boolean
  run: (insertCtx: CommandInsertContext, ctx: WorkbenchModuleContext) => void | Promise<void>
}

export interface BlockSlotContribution<TAttrs = Record<string, any>> {
  id: string
  contributorId: string
  target: string
  dataAttr: string
  parseAttrs: (rawAttrs: Record<string, string>) => TAttrs | null
  serializeMarkdown: (attrs: TAttrs) => string
  render: ComponentType<{
    attrs: TAttrs
    editable: boolean
    meta?: Record<string, any>
    onUpdateAttrs?: (patch: Partial<TAttrs>) => void
    onRemove?: () => void
  }>
  fallbackText?: (attrs: TAttrs) => string
}
```

并在 `@workbench/shell` 提供对应响应式 Hooks：`useSlotSlashItems(slotId, meta)`、`useSlotBlocks(slotId)`、`useCapabilityAvailable(capId)`。

---

### 第一层半：Phase 0.5 收口为单一根 `go.mod`（前置减负，在 Phase 1 之前完成）

在进入全模块重构前先合并 Go 模块，使后续所有批次的 `workbench` 联调只需 2 行 `GOWORK`（`.` + `../workbench`），且根目录单条 `go test ./...` 即可覆盖全部 19 个业务模块：

- `[DELETE]` 删除全部 19 个 `modules/*/go.mod` 与 `modules/*/go.sum` 以及过时的多模块发版脚本 `scripts/release-workbench-modules.sh`。
- `[MODIFY]` 根 `go.mod`：移除 19 条 `github.com/tp-life/dashbord/modules/*` 的 `require` 与 `replace`，执行 `go mod tidy` 统一收敛全部第三方依赖版本至根 `go.mod` / `go.sum`。
- `[MODIFY]` 统一包导入路径：将全仓 `github.com/tp-life/dashbord/modules/<x>` 批量替换为 `dashbord/modules/<x>`（与现有 `dashbord/internal/*` 风格完全一致）；`examples/schedule-workbench/go.mod` 改为 `replace dashbord => ../..`。
- `[MODIFY]` `scripts/check-kernel-boundary.mjs`：移除 `modules/*/go.mod` 检查，升级为基于 Go 包导入的隔离门禁（禁止 `modules/*` 导入 `dashbord/internal/*`，禁止跨业务 `dashbord/modules/<B>` 导入，放行纯底层库 `dashbord/modules/hostkit` 及 Phase 2D 前的 `deploy`/`frp` 过渡白名单）。
- **退出门禁**：根目录下 `go vet ./...`、`go test -race ./...`（一次跑完 `cmd` + `internal` + 全部 19 个 `modules/*`）和 `make check-kernel-boundary` 全绿。

---

### 第二层：Phase 1 端到端标杆——笔记（`notes`）↔ 阅读（`rss`）

#### 2.1 后端标杆迁移
- **`modules/notes`**：实现 `Register(h host.Context)`，直接消费 `h.Bus()` / `h.Broker()` / `h.AI()` / `h.ObjectStore()` / `h.Capabilities()`；声明全部 `notes.*.v1` 能力与 4 个前端槽位；永久删除笔记时在 `Bus` 广播 `notes.purged`。
- **`modules/rss`**：实现 `Register(h host.Context)`，直接消费 `h.Bus()` / `h.Broker()` / `h.AI()` / `h.Tokens()` / `h.ProxyResolver()`；`modules/rss/notes.go` 改为直接查验 `broker.Available(m.Broker, "notes.create.v1")` 并 `broker.Invoke(...)`，删除 `NoteSink` 外部适配器注入。
- **`cmd/dashbord/main.go` & `ai_adapters.go`**：删除 `rssNoteSinkAdapter`、`rssTokenVerifierAdapter`、`aiNotes`、`aiRSS`。

#### 2.2 前端标杆迁移
- **`modules/notes/web`**：
  - 在 `setup(ctx)` 中声明 `notes.editor.slash`、`notes.content.block`、`notes.toolbar.actions`、`notes.editor.selection` 四个槽位，并注册前端能力 `notes.pick_and_append.v1`（由 `notes` 自带「选择笔记/新建/今日笔记」弹窗）与 `notes.open.v1`。
  - 新增 `registryBlocks.tsx`，用单一通用 TipTap 节点工厂与单一 Preview 匹配器消费 `useSlotBlocks('notes.content.block')`；`BlockEditor.tsx` 消费 `useSlotSlashItems('notes.editor.slash', ...)`，移除 `ArticlePickerPanel` 硬编码。
- **`modules/rss/web`**：
  - 将原 `web/src/shell/notesHost/articleRef.tsx` 迁入 `modules/rss/web/src/ArticlePickerPanel.tsx`，并在 `rss` 的 `setup(ctx)` 挂载到 `notes.editor.slash`。
  - 所有「存为笔记 / 引用到笔记 / 打开笔记」入口改为检测 `useCapabilityAvailable('notes.create.v1')` / `useCapabilityAvailable('notes.pick_and_append.v1')` 并调用能力，删除对 `@workbench-modules/notes/api` 的直接导入。
  - 删除 `web/src/shell/notesHost/articleRef.tsx`。

---

### 第三层：Phase 2 后端全模块去适配器与 `main.go` 瘦身（分 4 小批）

> 精确审计结论：19 个 `modules/*` 中已有 14 个模块 `go.mod` 零跨业务依赖；仅 `modules/deploy`（依赖 `frp`/`localsvc`/`projects`）与 `modules/frp`（依赖 `localsvc`）存在 4 条跨业务 Go 导入（`modules/hostkit` 为纯底层共享库，保留）。

| 批次 | 涉及模块 | 后端改造内容（自注册 + 能力协议 + 同步自声明） | 删除的旧胶水/适配器 | 退出门禁 |
| --- | --- | --- | --- | --- |
| **2A：笔记写入方 & 全局 AI 统一** | `hot`、`collect`、`books`、`practice`、`codelab`、`market`、`github`、`assets`、`projects`、`schedule`、`weekly`、`trending` | ① 全部实现 `host.Registrar`（自动拿 `Bus`/`Broker`/`AI`/`ProxyResolver`/`Capabilities`/`DataDir`）与 `syncer.MetaProvider`；<br/>② 所有笔记写入方统一 `broker.Invoke("notes.create.v1")`；<br/>③ `hot` 建待办改 `broker.Invoke("schedule.create_todo.v1")`；<br/>④ `market` 查阅读改 `broker.Invoke("rss.list_articles.v1")`；<br/>⑤ `books` 实现 `FeatureBinder` 返回 `"rss"` | 删除整文件 `cmd/dashbord/ai_adapters.go`（222 行）；删除 `hotNoteSinkAdapter`、`collectNoteSinkAdapter`、`booksNoteSinkAdapter`、`practiceNoteSinkAdapter`、`codelabNoteSinkAdapter`、`marketNoteSinkAdapter`、`hotTodoSinkAdapter`、`marketMod.RSSSearch` 闭包；清理 `main.go` 中 12 个模块的 `.AI`/`.Events`/`.ProxyResolver` 手工赋值 | `go test -race ./...` + 19 模块独立 `go test` 全绿；`ai_adapters.go` 归零 |
| **2B：日程聚合点 & 跨模块只读能力** | `schedule`、`projects`、`market`、`practice`、`codelab`、`collect`、`assets`、`books`、`rss`、`notes`、`pluginhost` | ① `schedule` 声明多提供者扩展点 `schedule.calendar_items.v1`，`projects`/`market`/`practice`/`pluginhost` 各自 `ContributeExtension`；<br/>② `collect` 新增 `collect.get_item.v1`、`collect.rss_bridge.*`（或 `rss` 暴露只读能力给 `collect`）；<br/>③ `practice` 补 `practice.due_summary.v1`、`codelab` 补 `codelab.activity.v1`、`notes` 补 `notes.get_meta.v1` 与 `notes.decrypt_lock.v1`（`compiled_only`）；<br/>④ `projects`/`codelab`/`schedule`/`rss`/`books`/`assets` 改为直接 `broker.Invoke` | 删除 `projectsCalendarAdapter`、`marketCalendarAdapter`、`practiceCalendarAdapter`、`projectsNoteTreeAdapter`、`practiceScheduleAdapter`、`codelabProjectSourceAdapter`、`rssCollectItemsAdapter`、`booksCollectItemsAdapter`、`assetsCollectItemsAdapter`、`collectRSSBridgeAdapter`、`scheduleMod.External` 手工组装、`scheduleMod.ExcludedNotesFn`/`NoteDecryptor` 闭包 | 日程日历聚合、项目关联笔记、学习计划汇总、收藏转书架/素材单测全绿 |
| **2C：基础设施桥接 & `internal/broker` 清零** | `notes`、`assets`、`deploy`、`frp`、`localsvc`、`warnings`、`collect`、`books`、`devtools`、`push`、`autostart` | ① `collect`/`books` 加密大文件通道改走 `h.BlobChannel(m.ID())`；<br/>② `assets` 新增 `assets.resolve_upload.v1` + `assets.register_upload.v1`，供 `notes` 经 Broker 调用；<br/>③ `deploy` 新增 `deploy.host_lookup.v1` + `deploy.host_dial.v1`（`compiled_only` local）；<br/>④ `warnings` 订阅 `Bus` 的 `notes.purged` 事件；<br/>⑤ `notes` 直接 `broker.Invoke` 消费 `schedule`/`market`/`warnings`/`collect`；<br/>⑥ `push` 在 `Register(h)` 内自主订阅 `schedule.reminder`；<br/>⑦ `devtools`/`github` 旧数据恢复迁移钩子转为 `syncer` 兼容回调或能力调用 | 删除 `collectBlobChannelAdapter`、`collectSealedBlobStore`、`booksBlobChannelAdapter`、`booksSealedBlobStore`、`notesAssetSourceBridge`、`notesSSHWriter`、`noteCalendar`、`noteMarket`、`notesMod.OnPurged`；删除 `internal/broker/adapters.go`、`adapters_ext.go`、`adapters_schedule.go`；消除 `main.go` 顶部 `defaultHomeCatalog` 19 行枚举、`featReg.Bind` 11 行、`syncMod.Register` 22 行与 `flagship.go` 22 个 `switch case` | `cmd/dashbord/main.go` 缩减至 **≤ 350 行**；同步双端回归（二次同步 0 字节防回环）全绿 |
| **2D：解除 `deploy`/`frp` 存量跨业务 Go 包导入** | `deploy`、`frp`、`localsvc`、`projects`（`hostkit` 保留为纯底层库） | ① `localsvc` 暴露 `localsvc.list.v1` / `localsvc.control.v1` / `localsvc.register.v1` 能力；<br/>② `frp` 改为通过 `Broker` 调用 `localsvc.*` 与 `deploy.*`，移除对 `dashbord/modules/localsvc` 的导入；<br/>③ `deploy` 改为通过 `Broker` 调用 `projects.*` / `localsvc.*` / `frp.*`，移除对三者的直接包导入 | 清零全部 4 条非 `hostkit` 跨业务 Go 导入，移除 `scripts/check-kernel-boundary.mjs` 中的 `deploy`/`frp` 过渡白名单并锁定 CI 硬门禁 | `go test -race ./modules/deploy/... ./modules/frp/...` 独立通过；CI 跨模块零导入门禁全绿 |

---

### 第四层：Phase 3 前端全模块声明式区块、组件委托与槽位迁移（融入 `shell-convergence` C2–C4，分 4 小批）

> 精确审计结论：全仓前端跨模块引用集中在 8 个模块（`codelab`/`collect`/`deploy`/`localsvc`/`market`/`notes`/`projects`/`rss`）及 16 个 `web/src/shell/*Host/` 胶水目录。

| 批次 | 涉及模块 / 包 | 前端改造内容 | 删除的旧胶水 / 跨模块导入 | 退出门禁 |
| --- | --- | --- | --- | --- |
| **3A：纯无状态工具下沉 `@workbench/ui`** | `@workbench/ui`、`notes`、`schedule`、`collect`、`market`、`projects`、`rss`、`codelab` | ① 将无状态 `renderMarkdown`/`MarkdownView`、代码高亮主题 `useCodeTheme`/`NOTE_THEMES`、`MermaidFigure` 下沉至 `@workbench/ui`（独立 subpath 保持主包按需懒加载）；<br/>② 将纯函数 `dates`（日期格式化/范围计算）与 `quickParse`（自然语言时间解析）下沉至 `@workbench/ui/datetime` | 一次性消除 14+ 处跨模块纯工具导入（`collect`/`market`/`projects`/`rss` → `@workbench-modules/notes/{markdown,theme}`、`codelab` → `MermaidFigure`、`notes`/`projects` → `@workbench-modules/schedule/{dates,quickParse}`） | `pnpm run build` 通过；主包 gzip 体积不回退 |
| **3B：笔记生态区块全量声明化（消灭 `notesHost`）** | `notes`、`collect`、`market`、`warnings`、`assets`、`practice`、`@workbench/shell`（插件运行时） | ① `collect` 在 `setup(ctx)` 向 `notes.content.block` 挂载 `data-collect` 块、向 `notes.editor.slash` 挂「嵌入收藏」、向 `notes.editor.selection` 挂「收藏为摘抄」、向 `rss.article.actions`/`hot.item.actions` 挂「收藏」；<br/>② `market` 向 `notes.content.block` 挂 `data-market` 块 + `notes.editor.slash`「行情卡片」；<br/>③ `warnings` 向 `notes.content.block` 挂 `data-warning` 块 + `notes.editor.slash`「警示块」；<br/>④ `assets` 向 `notes.editor.slash` 挂「插入素材」+ 提供前端/后端能力 `assets.list_sources.v1`；<br/>⑤ `practice` 向 `notes.toolbar.actions`/`notes.editor.selection`/`rss.article.actions`/`hot.item.actions` 挂「生成知识卡片」；<br/>⑥ 插件运行时向 `notes.content.block` 挂 `data-plugin-block` + `notes.editor.slash` 动态项 | 删除整个 `web/src/shell/notesHost/`（`collectRef`/`marketRef`/`warningRef`/`pluginRef`/`editor`/`index`）；删除 `modules/notes/web/src/integrations.tsx`、`modules/hot/web/src/integrations.tsx` | 笔记编辑/源码/预览/发布 HTML 全部内嵌块往返一致；关闭任意子模块后对应斜杠项自动消失且已有块优雅降级 |
| **3C：日程组件委托 & 跨模块打开能力** | `schedule`、`notes`、`projects`、`market`、`rss`、`books`、`github`、`codelab` | ① `schedule` 在 `setup(ctx)` 注册前端能力 `schedule.open_event_editor.v1`、`schedule.open_todo_editor.v1`、`schedule.promote_todo.v1`、`schedule.open_occurrence.v1`，并向 `notes.content.block` 挂 `data-calendar` 块、向 `notes.editor.slash`/`selection` 挂「日程/转为日程」、向 `projects.detail.panels` 挂项目计划/日程面板；<br/>② `notes`/`projects`/`market`/`rss`/`books` 全部改调 `notes.open.v1`/`notes.pick_and_append.v1`/`schedule.open_*`/`rss.open_article.v1`；<br/>③ `codelab` 注册 `codelab.add_repo.v1`、`projects` 注册 `projects.import_remote.v1` 与 `projects.open_clone_dialog.v1`，供 `github` 调用 | 消除 `notes` → `@workbench-modules/schedule/*`、`projects` → `@workbench-modules/{schedule,notes}/*`、`market`/`rss` → `@workbench-modules/notes/api`；删除 `modules/github/web/src/integrations.tsx` | 首页/项目/笔记调用日程编辑弹窗、待办跳转阅读、GitHub 导入项目/源码阅读端到端全绿 |
| **3D：项目/部署/本机服务槽位反转 & 清零 `*Host`** | `projects`、`deploy`、`localsvc`、`frp`、`assets`、`devtools`、`proxyd`、`tailscale` | ① `projects` 声明容器槽位 `projects.nav.sections`、`projects.detail.panels`、`projects.overview.sections` 及能力 `projects.open_local.v1`、`projects.list_scripts.v1`；<br/>② `deploy`、`localsvc`、`assets` 在 `setup(ctx)` 反向挂载到 `projects` 槽位（取代 `useDeployController`/`useLocalController`/`LocalRunCard`/`ProjectAssetsCard` 硬注入）；<br/>③ 随 `shell-convergence` C4 完成剩余模块切换为纯 `ctx` 消费 | 消除 `deploy`/`localsvc` → `@workbench-modules/projects/*`；删除 `modules/projects/web/src/integrations.tsx` 与**全部 16 个 `web/src/shell/*Host/` 目录**；锁定前端跨模块导入 0 条 CI 硬门禁 | 全仓 `modules/*/web/src` 跨业务模块 `@workbench-modules/*` 导入数 = **0**；`e2e-shell` 与 `e2e-plugins` 全绿 |

---

### 第五层：Phase 4 托管型外部连接器运行时（`workbench/extensions/connectors` + 扩展中心 UI）

- **内核后端（`../workbench/extensions/connectors/`）**：
  - `[NEW] supervisor.go`（+ `supervisor_unix.go` / `supervisor_windows.go`）：主进程托管子进程生命周期、TCP 随机端口 / UDS 双传输协商、动态高熵 Token 注入、进程组与 `Pdeathsig`/Job Object 防孤儿、指数退避重启与熔断、滚动日志缓冲。
  - `[NEW] package_install.go`：统一离线清单（`workbench-connector.json`）解析、GitHub Release 直接拉取预览与安装、本地 `.zip`/`.tar.gz` 上传安全解压（Zip Slip / 体积门控）、原子版本切换与启动失败自动回滚。
  - `[MODIFY] proxy.go` / `manifest.go` / `sqlstore.go` / `syncadapter.go`：反向代理支持 Unix Domain Socket Transport 与动态内存 Token；登记表增加 `runtime_mode`/`install_source`/`source_repo` 字段并纳入 `connectors` 同步（严禁同步二进制/端口/运行时 Token）。
- **扩展中心前端（`@workbench/shell`）**：
  - 统一「从 GitHub 安装」「导入本地压缩包」「接入远程地址」三入口，展示离线清单权限预览、安装进度、运行状态（`running`/`starting`/`crashed`）、重启/升级/卸载与实时日志查看器。
- **示例验证**：改造 `examples/connectors/task-shelf` 支持 `workbench-managed-v1`（TCP + UDS + `WORKBENCH_AUTH_TOKEN` + `WORKBENCH_DATA_DIR`），补充一键打包脚本供本地压缩包导入与 GitHub Release 测试。

---

### 第六层：Phase 5 架构门禁收官 & 逐模块全量总表

#### 6.1 总体推进路线与依赖关系

```mermaid
flowchart LR
    P0["Phase 0<br/>Workbench 内核原语<br/>(host.Context / Invoke /<br/>ExtensionPoint / Slot v2)"]
    P05["Phase 0.5<br/>合并单一根 go.mod<br/>(删 19 个子 go.mod +<br/>上包导入隔离门禁)"]
    P1["Phase 1<br/>端到端标杆<br/>notes ↔ rss 全栈闭环"]
    P2A["Phase 2A<br/>AI 统一 & 笔记写入方<br/>(删 ai_adapters.go)"]
    P2B["Phase 2B<br/>日程聚合 & 只读能力"]
    P2C["Phase 2C<br/>Blob/Infra 统一<br/>(main.go ≤ 350行)"]
    P2D["Phase 2D<br/>清零 deploy/frp 跨包导入<br/>锁 Go 隔离硬门禁"]
    P3A["Phase 3A<br/>无状态工具进 @workbench/ui"]
    P3B["Phase 3B<br/>笔记区块槽位化<br/>(删 notesHost)"]
    P3C["Phase 3C<br/>日程委托 & 导航能力"]
    P3D["Phase 3D<br/>项目/部署反转<br/>(删全部 *Host + 锁 TS 门禁)"]
    P4["Phase 4<br/>托管型外部连接器<br/>(GitHub + ZIP + Supervisor)"]
    P5["Phase 5<br/>全量回归 + 内核发版"]

    P0 --> P05 --> P1
    P1 --> P2A --> P2B --> P2C --> P2D --> P5
    P1 --> P3A --> P3B --> P3C --> P3D --> P5
    P0 --> P4 --> P5
```

#### 6.2 全量模块逐项迁移清单（19 个 `modules/*` + 旗舰本地模块）

| 模块 | 后端批次 | 前端批次 | 后端核心改造（提供/消费能力与自注册） | 前端核心改造（声明槽位/能力与消除跨导入） | 同步与首页影响 |
| --- | :---: | :---: | --- | --- | --- |
| **`notes`** | **Phase 1** + 2B/2C | **Phase 1** + 3A/3B/3C | 实现 `Registrar`；直连 `h.AI()`/`h.ObjectStore()`；补 `notes.get_meta.v1`/`decrypt_lock.v1`；广播 `notes.purged`；经 Broker 调 `schedule`/`market`/`warnings`/`collect`/`assets`/`deploy` | 声明 `notes.editor.slash` / `notes.content.block` / `notes.toolbar.actions` / `notes.editor.selection`；提供 `notes.pick_and_append.v1`、`notes.open.v1`；通用区块工厂取代 `notesHost` | 零变更；同步由 `App.Register` 自动收集 |
| **`rss`** | **Phase 1** + 2B | **Phase 1** + 3A/3C | 实现 `Registrar`；直连 `h.AI()`/`h.Tokens()`/`h.ProxyResolver()`；`handleToNote` 直调 `notes.create.v1`；读收藏改调 `collect.get_item.v1`/`local_file.v1` | 接收 `ArticlePickerPanel` 挂载到 `notes.editor.slash`；提供 `rss.open_article.v1`；删 `NoteTarget` 对 `notesApi` 直引；删 `rssHost` | 零变更；同步自动收集 |
| **`books`** | 2A + 2B + 2C | 3C + 3D | 实现 `Registrar` + `FeatureBinder("rss")`；直连 `h.AI()`/`h.BlobChannel("books")`；写笔记改调 `notes.create.v1`；读收藏改调 `collect.get_item.v1` | 打开笔记改调 `notes.open.v1`；随 `rss` 清理跨引用 | 零变更；Blob 通道改内核统一实现 |
| **`schedule`** | 2A + 2B | 3A + 3C | 实现 `Registrar`；直连 `h.AI()`；声明多提供者扩展点 `schedule.calendar_items.v1`；调 `practice.due_summary.v1` 与 `notes.decrypt_lock.v1` | 提供 `schedule.open_event_editor.v1`/`open_todo_editor.v1`/`promote_todo.v1`；向 `notes.content.block` 挂 `data-calendar`；向 `projects.detail.panels` 挂计划面板；dates/quickParse 下沉 UI | 零变更；自动收集 |
| **`collect`** | 2A + 2B + 2C | 3A + 3B + 3D | 实现 `Registrar`；直连 `h.AI()`/`h.BlobChannel("collect")`；新增 `collect.get_item.v1`；写笔记改调 `notes.create.v1`；去 `collectRSSBridgeAdapter` | 接收 `CollectBlock`/`CollectPickerPanel` 挂 `notes.content.block`+`slash`+`selection`；向 `rss.article.actions`/`hot.item.actions` 挂收藏按钮；删 `collectHost` | 零变更；Blob 通道改内核统一实现 |
| **`market`** | 2A + 2B | 3A + 3B + 3C | 实现 `Registrar`；直连 `h.AI()`/`h.ProxyResolver()`；写笔记调 `notes.create.v1`；查阅读调 `rss.list_articles.v1`；向 `schedule.calendar_items.v1` 贡献日历项 | 接收 `MarketBlock`/`MarketPickerPanel` 挂 `notes.content.block`+`slash`；打开笔记调 `notes.open.v1`；删 `marketHost` | 零变更；自动收集 |
| **`hot`** | 2A | 3B + 3D | 实现 `Registrar`；直连 `h.AI()`/`h.ProxyResolver()`；写笔记调 `notes.create.v1`；建待办调 `schedule.create_todo.v1`；网页提取调 `rss.*` | 声明 `hot.item.actions` 槽位承接 `collect`/`practice` 动作；删 `hot/web/src/integrations.tsx` 与 `hotHost` | 零变更；自动收集 |
| **`warnings`** | 2C | 3B + 3D | 实现 `Registrar`；订阅 `Bus` 的 `notes.purged` 自动解绑；保留 `warnings.get_summary.v1`/`detach_note.v1` | 接收 `WarningBlock`/`WarningEditorModal` 挂 `notes.content.block`+`slash`；删 `warningsHost` | 零变更；自动收集 |
| **`assets`** | 2A + 2B + 2C | 3B + 3D | 实现 `Registrar`；直连 `h.AI()`；新增 `assets.resolve_upload.v1` + `assets.register_upload.v1`；查收藏调 `collect.get_item.v1` | 挂 `AssetPickerModal` 到 `notes.editor.slash`；提供 `assets.list_sources.v1`；向 `projects.detail.panels` 挂 `ProjectAssetsCard`；删 `assetsHost` | 零变更；自动收集 |
| **`practice`** | 2A + 2B | 3B + 3D | 实现 `Registrar`；直连 `h.AI()`；写笔记调 `notes.create.v1`；新增 `practice.due_summary.v1`；向 `schedule.calendar_items.v1` 贡献日历；查源码阅读活跃调 `codelab.activity.v1` | 挂 `GenerateCardsModal` 动作到 `notes`/`rss`/`hot` 槽位；删 `practiceHost` | 零变更；自动收集 |
| **`codelab`** | 2A + 2B | 3A + 3C + 3D | 实现 `Registrar`；直连 `h.AI()`；写笔记调 `notes.create.v1`；新增 `codelab.activity.v1`；查项目调 `projects.list.v1`/`get.v1` | 提供 `codelab.add_repo.v1`；改用 `@workbench/ui` 的 `MermaidFigure`；删 `codelabHost` | 零变更；自动收集 |
| **`projects`** | 2A + 2B + 2D | 3A + 3C + 3D | 实现 `Registrar`；直连 `h.AI()`/`h.ProxyResolver()`；查笔记改调 `notes.list.v1`/`get_meta.v1`；向 `schedule.calendar_items.v1` 贡献日历；项目探测调 `deploy.detect_project.v1` | 声明 `projects.nav.sections`/`detail.panels`/`overview.sections`；提供 `projects.import_remote.v1`/`open_clone_dialog.v1`/`open_local.v1`；日程/笔记弹窗改调能力；删 `projects/integrations.tsx` 与 `projectsHost` | 零变更；自动收集 |
| **`deploy`** | 2C + 2D | 3D | 实现 `Registrar` + `FeatureBinder("projects")`；新增 `deploy.host_lookup.v1`/`host_dial.v1`；通过 Broker 调用 `projects`/`localsvc`/`frp`，移除 `go.mod` 跨业务依赖 | 反向挂载到 `projects.nav.sections`/`detail.panels`/`overview.sections`；通过 `projects.*` 能力读写项目；删 `deployHost` | 零变更；`hosts` 同步自动收集 |
| **`localsvc`** | 2C + 2D | 3D | 实现 `Registrar` + `FeatureBinder("projects")`；新增 `localsvc.list.v1`/`control.v1`/`register.v1` | 反向挂载 `LocalRunCard` 与本机服务面板到 `projects` 槽位；运行脚本改调 `projects.list_scripts.v1`；删 `localsvcHost` | 本机运行态不同步（符合 `AGENTS.md` §1.1 #3） |
| **`frp`** | 2C + 2D | 3D | 实现 `Registrar`；经 Broker 调 `deploy.ensure_caddy.v1`/`upsert_wildcard_dns.v1` 与 `localsvc.*`，移除 `go.mod` 对 `localsvc` 依赖 | 改纯 `ctx` 消费；删 `frpHost` | 零变更；自动收集 |
| **`github`** | 2A | 3C + 3D | 实现 `Registrar`；直连 `h.AI()`；保留 `github.inbox_summary.v1`/`stars_search.v1` | 导入项目/源码阅读改调 `projects.import_remote.v1` / `codelab.add_repo.v1`；删 `github/integrations.tsx` 与 `githubHost` | 零变更；自动收集 |
| **`devtools`** | 2A + 2C | 3D | 实现 `Registrar`；直连 `h.ProxyResolver()`/`h.Capabilities()`；保留 `devtools.collections.v1` | 改纯 `ctx` 消费；删 `devtoolsHost` | 零变更；保留旧 GitHub 配置恢复兼容 |
| **`push`** | 2C | — | 实现 `Registrar`；自主订阅 `Bus` 的 `schedule.reminder` 事件推送 Web Push（删 `main.go` 手写 `bus.Subscribe`） | 保留 `web/src/shell/push.ts` 接入 `schedule` 设置（经能力/集成点） | 本机订阅凭据按既有规则处理 |
| **`hostkit`** | 保留不变 | — | 纯底层基础设施库（SSH/Caddy/Cloudflare/Headscale/cmdkit/model），保持为合法白名单底层包，不持有业务逻辑 | — | — |
| **旗舰本地模块**（`weekly`/`trending`/`autostart`/`pluginhost`/`proxyd`/`tailscale`/`connector`） | 2A + 2B + 2C | 3D + Phase 4 | `weekly`/`trending`/`autostart` 实现 `Registrar` 接入 `App.Register`；`pluginhost` 向 `schedule.calendar_items.v1` 贡献扩展；`proxyd` 经 `WithProxyResolver` 注入宿主；`tailscale` 订阅同步完成事件自刷新 | `proxyd`/`tailscale` 改纯 `ctx`；`pluginhost` 融入 `@workbench/shell` 插件与托管连接器运行时 | 零变更；`proxyd`/`tailscale` 保留 `PerMachine` 同步规则 |

---

## 验证计划

### 自动化测试

1. **内核边界与单元测试（`../workbench`）**：
   - `go test -race ./...`（覆盖 `host.Registrar`、`broker.Invoke` 4 层门控与降级、`broker.CollectExtensions` 多提供者按开关过滤、托管连接器 Supervisor 的 TCP/UDS 双传输启动、优雅停机、崩溃熔断、本地 `.zip`/`.tar.gz` Zip Slip 防护与原子回滚）
   - `node scripts/check-kernel-boundary.mjs`（确认内核零业务字面量、跨模块导入禁令、包体门禁通过）
   - `pnpm --filter @workbench/sdk --filter @workbench/shell build && pnpm test`
2. **旗舰后端全量回归（`dashbord` 单一 `go.mod`）**：
   - `go vet ./...`
   - `go test -race ./...`（Phase 0.5 合并单 `go.mod` 后，单条命令自动覆盖 `cmd/` + `internal/` + 全部 19 个 `modules/*`）
   - `make check-kernel-boundary`（校验零 `modules/* → internal/*` 与零跨业务 `modules/<A> → modules/<B>` 导入）
   - 新增架构守护测试：`TestNotesRSSCapabilityRoundtrip`（注册/停用/未注册三态验证）+ 既有 `internal/syncer/adapters/*_test.go`（含 `connectors` 同步新字段往返与二次同步 0 字节防回环回归）。
3. **前端编译与端到端测试**：
   - `cd web && pnpm run build`
   - `node scripts/e2e-shell.mjs` & `node scripts/e2e-plugins.mjs`
   - 新增声明式区块/槽位 E2E：动态启停 `notes` 与 `rss`，验证斜杠菜单项自动显隐、「存为笔记/引用到笔记」自动显隐、无控制台报错。
   - 新增托管连接器 E2E：本地上传 `task-shelf` 压缩包 → 预览授权 → 自动拉起并挂载 UI → 触发崩溃验证熔断告警 → 停用/关闭主进程验证零残留进程。

### 手工验收

1. 进入「设置 › 能力总线（CapabilityBusPanel）」，确认拓扑图准确展示 `notes` 与 `rss` 的能力提供者、消费者边（`rss → notes.create.v1`）与槽位挂载（`rss → notes.editor.slash`）。
2. 按 `AGENTS.md` §2.3 要求，进入首页编辑模式对各模块首页块执行拖动换位、移入/移出侧栏、调整宽度、隐藏再恢复，保存并刷新页面验证持久化。
3. 验证笔记编辑态、源码态、预览态与发布 HTML 中嵌入区块往返一致。
4. 在扩展中心分别通过「GitHub 地址」与「本地导入 `.zip`/`.tar.gz`」安装托管连接器，验证免填地址/端口/Token 自动启动、UDS 与 TCP 模式正常代理、查看实时日志、主进程退出后无孤儿进程残留。

---

## 实施记录

### Phase 0 内核原语（2026-12-23，内核 `feat/v0.5-registry`）

- **P0a 后端（内核 e9877e4）**：新增 `host` 包（`Context` + `Registrar`；比原设计多 `ModuleID()` 与 `Go(name, fn)`；`BlobChannel` 返回内核 `*syncer.SealedBlobStore`）；`broker` 增 `Available`/`Invoke`/`InvokeVoid`、类型描述符 `Capability[Req,Res]`（经描述符注册的能力进程内直传请求，其余走 JSON；调用均有超时与 panic 隔离）、扩展点 `RegisterExtensionPoint`/`ContributeExtension`/`CollectExtensions` 与 `ExtensionPoint[Req,Res]`（并行、单方失败隔离、跳过停用贡献方、按贡献方 ID 排序），拓扑增 `extensions`；`module` 增 `FeatureBinder`/`FeatureOf`、`ExtensionPointSpec`、`EventSpec`、`Manifest.Emits/Subscribes/ExtensionPoints`、`module.Go/Recover`；`syncer` 增 `MetaProvider` + `RefreshEvent`、`SealedBlobStore`/`BlobChannelProvider`/`ModuleBlobChannelHint`；`App.Register` 按「迁移 → Registrar → 槽位/消费/扩展点 → 同步适配器与元数据 → 特性归属」执行，`ModuleEnabled` 跟随父特性，生命周期按 `FeatureOf` 绑定，新增 `SyncModules`/`SyncRefreshEvents`/`HomeCatalog`/`HomeBlocks`/`ValidateTopology`、`WithProxyResolver`/`WithBlobChannelProvider`/`WithDeviceInfoProvider`；`moduletest.NewHost`（单模块独立测试宿主）与 `moduletest.GoldenJSON`（契约金样）。
- **P0b 前端（内核 bd2627c）**：`@workbench/sdk` 增 `HostUIApi.openModal`、`SlotKind`/`DeclaredSlotSpec`/`CommandInsertContext`/`SlashSlotContribution`/`BlockSlotContribution`，`SlotRegistryClient` 增 `declareSlot`/`getSlot`/`contributeSlash`/`getSlash`/`contributeBlock`/`getBlocks`；`@workbench/shell` 的 broker 支持声明插槽（命名空间 + 防抢占）与斜杠/区块贡献并入拓扑，新增 `useSlotSlashItems`/`useSlotBlocks`/`useDeclaredSlot`/`useCapabilityAvailable`，`ctx.ui.openModal` 渲染为根层 Dialog 栈。
- **与设计的偏差**：`BlockSlotContribution` 增 `serializeAttrs`（解析的逆操作，保证属性往返）；`selection-action` / 工具栏动作沿用 `ActionSlotContribution`（payload 为选区等容器数据），未另设类型；内核的 `ModuleBlobChannelHint` 以完整配置（含密钥与口令）判定「尚未配置」，比旗舰书架现有提示更严格，Phase 2C 迁移时统一。
- **验证**：内核 `go test -race ./...` 173 项通过（含新增 `broker/invoke_test.go`、`registry_test.go`、`moduletest/host_test.go`），`check-kernel-boundary` 通过（Blank Host 248.7/250 KiB）；broker 新插槽 API 节点冒烟 12/12；旗舰经仓外 go.work 对新内核 `go build ./...`、`go vet`、`cmd`+`internal` 测试 270 项通过，19 个模块 336 项通过（另 5 项为 go.work / GOTMPDIR 环境所致，按常规环境复跑通过）；旗舰 web 叠加新内核包后 `tsc -b` 与 `pnpm build` 通过。旗舰代码本阶段未改动。

### Phase 0.5 单一根 go.mod（2026-12-23，旗舰 `feat/service-registry`）

- 删除 19 个 `modules/*/go.mod`/`go.sum`、`examples/schedule-workbench/go.mod`/`go.sum`（示例并入根模块，`make build-pilot` 不变）与 `scripts/release-workbench-modules.sh`；全仓 `github.com/tp-life/dashbord/modules/<x>` → `dashbord/modules/<x>`（178 个 Go 文件，goimports 按 std / 第三方 / `dashbord` 分组）；根 `go.mod` 去掉 15 条 require 与 19 条 replace，`go mod tidy` 后**第三方依赖版本零变化**（仅 indirect → direct），`go.sum` 不变；`make test-modules` 改为 `go test ./modules/...`。
- `scripts/check-kernel-boundary.mjs` 重写为按包导入（`go list`，含测试导入）的门禁：禁止 `modules/*` 导入任何宿主包（`dashbord/internal`、`cmd` 等）；跨模块只允许导入对方 `/contract`（`hostkit` 为唯一共享库，且 hostkit 不得导入业务模块）；契约包只能导入标准库与 `workbench/broker`、不得声明 interface 与非 `Validate` 方法；模块 SQL 只能访问自有表（`<id>_` 前缀或登记的旧表名，宿主表一律禁止）；模块前端跨模块只允许 `import type … from '@workbench-modules/<B>/contract'`。
- 既有越界登记在 `scripts/module-boundary-baseline.json`（**只减不增**：新增越界失败，已消除却仍在基线的条目也失败，`--prune-baseline` 清理）：Go 导入 deploy→frp/localsvc/projects、frp→localsvc；表访问 rss→books（`books`、`book_annotations`，书架高亮回顾）、deploy→宿主 `app_settings`；前端跨模块导入 44 处。表访问的两项为本次新发现，分别在 Phase 2B（books 暴露只读能力）与 Phase 2C（deploy 改用宿主设置能力）清除。
- 验证：`go build ./...`、`go vet ./...`、根目录 `go test ./...` 612 项全部通过（`localsvc` 的进程嗅探测试对 GOTMPDIR 敏感，默认临时目录下通过）；`go test -race ./...` 通过（首次在根目录对模块跑 -race，暴露并修复 notes 测试替身每次拨号新建互斥锁的数据竞争）；门禁正反向自测（伪造契约包导入业务模块 / interface / 非 Validate 方法、模块导入 internal 与他模块均被拦截）。

### Phase 1 notes ↔ rss 端到端标杆（2026-12-23，旗舰 `feat/service-registry`，内核 799cf60）

- **契约叶子包**：`modules/notes/contract`（`notes.create/append/append_daily/search/list/get_markdown.v1` 六个类型描述符、`notes.purged` 事件与 `PurgedEvent`、4 个槽位 ID 常量；`contract.Note` 逐字段镜像 `notes.Note` 的 JSON，`TestContractNoteMatchesNoteJSON` 保证两者不漂移）与 `modules/rss/contract`（`rss.extract_page/extract_html/sanitize_html/html_to_markdown/article_markdown.v1` 描述符，`list_articles`/`http_client` 暂以 ID 常量保留旧调用方式）。每个能力的请求/响应都有提供方维护的 JSON 金样（`modules/*/testdata/contract/`），`.v1` 只增可选字段。
- **自注册**：notes、rss、warnings 实现 `Register(h host.Context)`，自行取 `Bus`/`AI`/`Tokens`/`ProxyResolver`/`ObjectStore`/`ModuleEnabled`/`net.private` 并注册能力；`main.go` 删去这三个模块的全部手工装配以及 `rssNoteSinkAdapter`/`rssTokenVerifierAdapter`，`ai_adapters.go` 删去 `aiNotes`/`aiRSS`。rss 存笔记改为 `notescontract.CreateV1.Invoke`，笔记模块关闭时返回 503「笔记模块不可用」；notes 转换 HTML 改为 `rsscontract.HTMLToMarkdownV1.Invoke`（可选消费）。
- **事件替代回调**：notes 清除笔记（本地彻底删除、清空回收站、同步合入删除）时发布 `notes.purged`（`from_sync` 区分来源），warnings 在 `Register` 中订阅并 `DetachNote`，取代 `main.go` 里的 `OnPurged` 接线；`notes.purged` 为内部事件，不写入活动流水。Manifest 登记了 Emits / Subscribes / Consumes，`ValidateTopology` 无问题。
- **启动次序**：`Register(h)` 在 `srv.App()` 内执行，因此 `featReg.StartEnabled()`、周报调度与 `syncMod.Start()` 移到 `srv.App()` 之后，避免模块在注入前启动；`apphost` 新增 `ProxyResolver` 透传为 `workbench.WithProxyResolver`。
- **内核修正（799cf60）**：默认 broker 在 server 构建前一律视模块为启用，注册期与测试中关闭的模块仍报告可用；改为直接使用 `app.ModuleEnabled`，并补回归测试。
- **前端**：notes 的 `setup` 声明 `notes.toolbar.actions` / `notes.editor.slash` / `notes.content.block` / `notes.editor.selection` 四个槽位，并提供前端能力 `notes.pick_and_append.v1`（经 `ctx.ui.openModal` 打开笔记自己的选择器，原 rss `QuoteToNoteDialog` 的主体迁入 `notes/NotePickAppend.tsx`，沿用 `dashbord_rss_last_note` 键）与 `notes.open.v1`；`@workbench-modules/notes/contract` 只导出类型。编辑器斜杠菜单经 `useSlotSlashItems` 合入外部贡献（插入 Markdown / 块 / 浮层 / 弹窗）。rss 的 `setup` 把「引用文章」「AI 摘要」贡献到 `notes.editor.slash`，`ArticlePickerPanel` 从旗舰 `integrations/notes/articleRef.tsx`（已删除）迁入 rss；`NoteTarget` / `BookReader` 改调前端能力，不再导入 notes 的 api。两个 `setup` 的界面组件按需加载，入口包体积不变。旗舰 `App.tsx` 给模块声明挂上 `setup`。
- **与设计的偏差**：通用 TipTap 区块工厂（`notes.content.block` 的贡献渲染）推迟到 Phase 3B，因为本阶段还没有区块贡献方；rss 前端仍从 notes 导入 `markdown`/`theme`（4 处，Phase 3A 下沉到 `@workbench/ui` 后清除）。
- **验证**：经仓外 go.work 对新内核 `go build`/`go vet`/`go test ./...` 通过（另 5 项与 Phase 0 相同，为 go.work / GOTMPDIR 环境所致）；`go test -race ./...` 通过（`internal/syncer/adapters` 在 -race 下单包约 610s，超过默认 10 分钟，`make test-race` 改为 `-timeout 30m`）；新增 `internal/contracts` 跨模块契约测试（拓扑、rss→notes 存笔记、笔记关闭时 503 / unavailable、`notes.purged` → warnings 解绑）与契约金样测试；门禁通过，基线由 49 降到 47；web 叠加新内核包后 `tsc -b` 与 `pnpm build` 通过；新增 `scripts/e2e-registry.mjs`（`make e2e-registry`，19/19：令牌校验、存笔记、斜杠菜单出现并插入文章引用、阅读中「引用到笔记」打开笔记选择器并写入、关闭阅读后斜杠项消失、无控制台错误），`e2e-shell` 104/104。旗舰 `go.mod` 仍钉内核 v0.3.0，在内核 v0.5.0 发版前需配合仓外 go.work 构建。

### Phase 2A 笔记写入方 & 全局 AI 统一（2026-12-23，旗舰 `feat/service-registry`，内核 b381679）

- **自注册**：hot、collect、books、practice、codelab、market、github、assets、projects、schedule 与旗舰本地的 weekly、trending 实现 `Register(h host.Context)`，自行取 `Bus`/`Broker`/`AI`/`ProxyResolver`/`Capabilities`/`ModuleEnabled` 并在其中注册能力；`main.go` 删去这 12 个模块的 `.AI`/`.Events`/`.ProxyResolver`/`PublicOnly`/`LocalAllowed`/`LocalFS`/`FeatureEnabled` 手工赋值与 `RegisterCapabilities` 调用（1442 → 1298 行）。宿主能力在模块内以字符串 ID 判定（`net.private`、`deploy.fs`、`local.services`），不再导入旗舰 `internal/features`。构造函数随之收窄：`practice`/`codelab` 为 `New(wb, dataDir)`；`schedule.New(wb, nil, nil)` 由 `Register` 接线（独立宿主仍可 `New(wb, bus, brk)`，`Register` 不重复注册能力）；`market` 的代理参数在旗舰传 nil，由 `Register` 取宿主代理。
- **全局 AI 统一**：删除 `cmd/dashbord/ai_adapters.go`；10 个模块的私有 `LLMRequest`/`LLMMessage`/`LLMResult`/`LLMImage` 全部改为内核 `ai.Request`/`ai.Message`/`ai.Result`/`ai.ImagePart`，各模块只保留两三个方法的消费方接口（`*ai.Service` 直接满足，测试替身不变），`Register` 中 `m.AI = h.AI()`（为 nil 时不赋值，保持「未配置」分支）。github 的 `TextSummarizer` 改为 `Complete(ai.Request)`。两处线上格式保留私有 DTO：collect 对话请求的图片字段是 `images[].data`（`chatMessage`/`chatImage`，调用时转 `ai.Message`），schedule 的 `ai.chat.v1` 回退保留原 JSON 形状（`aiChatReq`/`aiChatRes`）。书架对话请求体现解码为 `ai.Message`，处理时清空 `Images`，保持纯文本（此前该字段被忽略）。
- **契约调用替代适配器**：hot、collect、books、practice、codelab、market、weekly 存笔记统一 `notescontract.CreateV1.Invoke`（books 带固定 ID + 覆盖，weekly 同），删除 `hot/collect/books/practice/codelab/marketNoteSinkAdapter`、`hotTodoSinkAdapter`、`marketMod.RSSSearch` 闭包与 `internal/broker` 的 `NoteSinkAdapter`/`TodoSinkAdapter`/`TodoCreateLocalArg`。各模块保留原有错误语义：目标模块关闭 → 409 `module_disabled`（`module` 为目标）；未安装 → hot 503、其余按原分支处理。hot 读网页改为直接调 `rss.extract_page.v1`/`rss.html_to_markdown.v1`（不再经 `PageToolsFor`）。消费关系在 Manifest 的 `Consumes` 中登记（practice/codelab 没有 Manifest，在 `Register` 中 `Consume`，避免改动 `/api/modules` 输出）；weekly 的调用方身份由 `workspace` 改为模块自身 `weekly`。
- **新契约**：`modules/schedule/contract`（`schedule.create_todo.v1`：`CreateTodoReq` 中 `AllDay`/`RemindMinutes` 为指针，缺省即原默认值「全天、不提醒、不重复」；`Todo` 逐字段镜像原 `TodoItem` JSON，`TestContractTodoMatchesTodoItemJSON` 防漂移）；`rss.list_articles.v1` 由字符串常量改为类型描述符（`Article`/`Feed` 镜像原 JSON，`TestContractArticleMatchesJSON` 防漂移）。两个提供方都改用描述符 `Provide`，JSON 调用方得到与之前相同的字节；唯一差异是 `include_feeds` 且没有任何订阅源时，`feeds` 由 `[]` 变为省略。schedule 原 `ProvideWithLocal` 的本地分支随 `TodoCreateLocalArg` 一并删除。两份新金样在 `modules/{schedule,rss}/testdata/contract/`。
- **书架归属阅读**：books 实现 `module.FeatureBinder`（`FeatureID() = "rss"`，首页块 feature 不变）。**内核修正**：`core.Server` 的路由门控与 `/api/modules` 状态此前只看模块自身 ID（`books` 不是 feature，因此 `/api/books` 在阅读关闭时仍可访问，HEAD 上即如此）；现同时检查 `FeatureBinder` 的父特性，返回 409 且 `module` 为需打开的开关（`rss`），与 broker 门控一致，并补内核回归测试（内核 b381679）。旗舰 `internal/broker` 中 `books → rss` 的特判保留到 2C 删除该包时处理。
- **行为变化**：market 详情页「阅读」匹配改经 broker，阅读关闭时不再读取 rss 表；收藏的「在书架中阅读」在阅读关闭时会提示失败（原先会跳到不可用的阅读页），Phase 3 改为按能力可用性隐藏按钮。
- **与设计的偏差**：`syncer.MetaProvider` 推迟到 2C，与删除 `flagship.go` 刷新事件 switch、同步清单快照比对一并完成（Phase 1 的 notes/rss 同样尚未实现，提前实现没有消费方也无法比对）。notes/rss 在 Phase 1 写的 `kernelLLM` 适配器（含 ASR、图表生成）不在 2A 范围，保留。仍留在 `main.go` 的胶水按计划归入 2B–2D：collect 的 Pages/RSS/Blobs/DeviceName，books 的 Blobs/Collect/CollectItems/Chats/DeviceInfo/ClientFor，assets 的收藏桥，practice 的 `CodelabActivityTimestamps`/`RunGuard`，codelab 的项目来源，projects 的笔记树/项目探测/刷新监听，schedule 的 External/Practice/笔记解密，market 的代理变化监听。
- **验证**：经仓外 go.work 对新内核 `go build`/`go vet ./...` 通过；`go test ./...` 除 devtools、localsvc 外全部通过，这两项在 HEAD 上同样失败（go.work / GOTMPDIR 环境所致），常规环境下复跑通过；`go test -race ./...` 无数据竞争（`internal/syncer/adapters` 约 494s），失败的 devtools、deploy/deployer（测试内部 `go build` 继承了仓外 go.work）与 localsvc（GOTMPDIR）均为环境所致：以 go.work 编译测试二进制、去掉 `GOWORK` 运行后通过；`TestFrontend` 首页块校验通过；门禁通过（基线仍为 47，2A 不涉及基线条目）；新增 `internal/contracts/writers_test.go`（拓扑无悬空、hot → 笔记/待办、目标关闭时 409、`rss.list_articles.v1` 类型化调用、书架跟随阅读开关）与两份契约金样/防漂移测试；内核 `go vet`、`go test -race ./...` 与内核门禁通过。真实二进制冒烟 31/31（各模块能力注册、拓扑边 hot/market/collect/books/practice/codelab/weekly → `notes.create.v1`、hot → `schedule.create_todo.v1`、market → `rss.list_articles.v1`，hot 存笔记/建待办落库，日程关闭 409，阅读关闭时 `/api/books` 409 `module=rss`）；`e2e-registry` 19/19，`e2e-shell` 104/104。


### Phase 2B 日程聚合点 & 跨模块只读能力（2026-12-23，旗舰 `feat/service-registry`，内核不变 b381679）

- **日历扩展点**：schedule 在 Manifest 中声明 `schedule.calendar_items.v1`（`CalendarRange` → `CalendarItems`）与新增的 `schedule.calendar_reminded.v1`（提醒送达回写，广播带 `Owner`，只有该贡献方处理）。projects（任务/里程碑）、market（财报/除权等，`RemindMinutes = NoReminder`）、practice（复习计划，链接原样）、pluginhost（贡献方 `plugins`，`Source = "plugin"`、`Link.Module` 为插件 ID）各自 `Contribute`。schedule 的 `externalItems` 以 5s 超时 `Collect`，只有全部贡献方都失败时才报错；模块关闭由 broker 跳过，不再需要 `GatedSource`。删除 `schedule.ExternalSource`/`GatedSource`/`Sources`、`pluginhost.CalendarSource`、`projectsCalendarAdapter`/`marketCalendarAdapter`/`practiceCalendarAdapter` 与 `scheduleMod.External` 组装。
- **只读能力**（均有金样）：`practice.due_summary.v1`（学习计划汇总，替代 `practiceScheduleAdapter`/`scheduleMod.Practice`）、`codelab.activity.v1`（替代 `CodelabActivityTimestamps` 闭包）、`projects.local_refs.v1`（`compiled_only`，含本机路径与已归档项目，替代 `codelabProjectSourceAdapter`）、`notes.decrypt_lock.v1`（`compiled_only`，替代 `NoteDecryptor` 闭包）、`books.highlights.v1`（书摘 SQL 从 rss 移入 books）、`collect.get_item.v1` 与 `collect.local_file.v1`（后者由字符串常量改为类型描述符，仍需宿主能力 `file_browser`），以及 collect ↔ rss 的 `rss.article_ref.v1`/`rss.find_article.v1`/`rss.starred_articles.v1`/`rss.clear_later.v1`（`compiled_only`）。`notes.list.v1` 增加可选的 `IncludeContent` 请求字段与 `Icon`/`Pinned`/`SortOrder`/`Excerpt`/`Content` 返回字段（原金样不变）。
- **消费方改造**：schedule 的规划上下文与 AI 记忆改经 `practice.due_summary.v1`、`notes.list.v1`（`IncludeContent`）、`notes.decrypt_lock.v1`，排除笔记由 `AIExclude` 推出（删除 `ExcludedNotesFn`）；待办的项目名只走 `projects.list.v1`（带 `include_archived`），删除 `External.ProjectName` 兜底。projects 的项目笔记树改经 `notes.list.v1`（删除 `NoteTreeBridge` 与 `projectsNoteTreeAdapter`）。collect 的 `RSSBridge` 接口保留，由模块内 `rssBridge` 经 rss 契约实现；收藏星标迁移、文章/摘抄转收藏输入（`RSSArticleInput`/`RSSExcerptInput`）随之从 `internal/store` 移入 collect，删除 `collectRSSBridgeAdapter` 与 `internal/store` 的整段 rss ↔ collect 桥（271 行）。rss（转写与学习用的收藏文件/条目）、books（从收藏导入）、assets（从收藏导入素材；无 broker 的独立测试仍回退 `DataDir/collect/blobs`）改经 `collect.*`，删除 `CollectFiles`/`CollectItemSource`/`CollectItemRef` 接口、`rss/books/assetsCollectItemsAdapter` 与 `internal/broker.CollectFilesAdapter`。rss 的划线列表合并 `books.highlights.v1`，`rss → books` 两条表访问基线清零（基线 47 → 45）。practice 的运行守卫（`practice.run`）移入 `Register`。`main.go` 1298 → 978 行。
- **补回的回归**：2026-12-20 迁移（5187fd3）后 schedule 的 AI 记忆摘要从 `notes.list.v1` 拿不到正文与加密载荷（且按 `ai_excluded` 解码，而 notes 发送的是 `ai_exclude`），加密笔记解密成了死代码；现经 `IncludeContent` + `notes.decrypt_lock.v1` 恢复 06ffd85 的行为。
- **与设计的偏差**：未做 `notes.get_meta.v1`，项目笔记树所需字段由 `notes.list.v1` 新增的可选字段提供。日历贡献不再携带项目名回退，项目名统一由 projects 自身填写。新增 `schedule.calendar_reminded.v1`（设计中只有条目扩展点，但提醒回写同样跨模块）。codelab 读项目用新增的 `projects.local_refs.v1` 而非 `projects.list.v1`，因为后者不暴露本机路径。`collect.local_file` 提前在 2B 改为类型描述符。
- **行为变化**：日历外部条目按贡献方 ID 字母序合并（market、plugins、practice、projects），开始时间相同的条目先后可能不同；源码关闭时其进度不再计入刷题连续天数；笔记关闭时项目笔记树显示「missing」；阅读不可用时收藏星标迁移跳过、下次启动重试；书架「从收藏导入」对不存在的条目返回 404（原 500）；`collect.get_item`/`local_file` 随收藏开关门控（原适配器直接读表）。
- **验证**：经仓外 go.work `go build`/`go vet ./...` 通过；`go test ./...` 与 `go test -race ./...` 无数据竞争，除 devtools、deploy/deployer、localsvc（与 2A 相同的 go.work / GOTMPDIR 环境问题，以 go.work 编译测试二进制、去掉 `GOWORK` 运行后通过）外全部通过；`internal/syncer/adapters` 的 `TestRSSSync_ViewLaterQueueAndConflictAndSnapshot` 偶发「二次同步 pushed=1 pulled=1」，在未改动的 HEAD（c222b60）上同样复现（2/24），为既有的不稳定测试，与本批无关，待单独排查。`TestFrontend` 通过；门禁通过，基线 47 → 45。新增 `internal/contracts/schedule_hub_test.go`（拓扑无悬空、项目任务经扩展点上日历 + 提醒回写只作用于 `Owner` + 项目关闭后消失、学习汇总随开关、项目笔记树经 `notes.list.v1` 且笔记关闭时 missing、codelab/practice 查询、收藏 ↔ 阅读往返、阅读划线合并书摘且书架关闭后不含书摘），`internal/features` 的日历门控测试改为扩展点门控；新增 28 份契约金样（原金样字节不变）。web 叠加本地内核包后 `pnpm build` 通过（前端本批未改动；不叠加时 Phase 1b 的 v0.5 API 无法通过 v0.4.0 发布包的类型检查，属预期）。真实二进制冒烟 29/29（11 个新能力注册、两个日历扩展点及 market/plugins/practice/projects 四个贡献方、任务上日历与项目关闭后消失、笔记树 linked/missing、划线与回顾、codelab 可导入项目、书架从收藏导入不存在条目 404）；`e2e-registry` 19/19，`e2e-shell` 104/104（首次与 -race 套件并行时退出 1，复跑两次均全绿）。

### Phase 2C 基础设施桥接 & `internal/broker` 清零（2026-12-23，旗舰 `feat/service-registry`，内核不变 b381679）

- **新契约**（均有金样，`compiled_only` 除非注明）：`deploy.host_lookup.v1`（`modules/deploy/contract`；查无此机器返回 `Found:false`）；`schedule.occurrences.v1` / `schedule.next_occurrence.v1`（public，由字符串常量 + 模块内 DTO 改为类型描述符，JSON 形状不变）；`warnings.get_summary.v1`（public）/ `warnings.detach_note.v1`（新叶子包 `modules/warnings/contract`）；`collect.get_card.v1`（public）；`market.note_snapshot.v1`（public，新叶子包 `modules/market/contract`）；`assets.upload_source.v1` / `assets.resolve_upload.v1` / `assets.register_upload.v1`（新叶子包 `modules/assets/contract`；键模板与来源校验逻辑从 `main.go` 移入 assets）；`rss.get_chat.v1` / `rss.save_chat.v1`（书架对话仍存 `reading_chats`）；`github.restore_legacy_settings.v1`（新叶子包 `modules/github/contract`）。宿主 Go 类型的本机能力（`deploy.ensure_caddy/upsert_wildcard_dns/detect_project/host_dial.v1`，参数含 `*sshkit.Client`/`*model.Host`）的 ID、参数类型与调用助手放在 `modules/hostkit/hostcaps`，deploy 提供、frp/projects/notes 消费。
- **模块自装桥**：notes 在 `Register` 中为未注入的 `Calendar`/`Market`/`Warnings`/`Collect`/`AssetSourceBridge`/`HostLookup`/`HostDial` 装上经契约实现的桥（`modules/notes/host_bridges.go`）；collect 装 `Pages`（rss 页面提取 + `rss.http_client.v1`）、`Blobs`（`h.BlobChannel("collect")`，`ErrNotFound` 映射为 `ErrBlobNotFound`）、`DeviceName`（`h.DeviceInfo`，回退主机名）；books 装 `Blobs`/`BooksChannelHint`（`h.BlobChannel("books")` / `h.BlobChannelHint`，用量经 `wbsyncer.ComputeUsage`）、`Chats`、`DeviceInfo`、`ClientFor`；frp/projects 经 `hostcaps` 调 deploy；push 在 `Register` 中订阅 `schedule.reminder`（schedule Manifest 声明 Emits，push 声明 Subscribes）；market 在 `Register` 中监听 proxyd 连接器状态；deploy、devtools 成为 `host.Registrar`；devtools 的旧快照 `github_settings` 记录改经 `github.restore_legacy_settings.v1` 交给 github。各模块 Manifest 的 Consumes 同步补齐（均为可选），`ValidateTopology` 无问题。宿主经 `apphost.Server.BlobChannels`（`WithBlobChannelProvider(syncMod)`）与 `DeviceInfo`（`WithDeviceInfoProvider`）提供平台服务。
- **同步自声明**：15 个业务模块实现 `syncer.MetaProvider`（`sync_meta.go`：标题、默认勾选、优先级、本机专属、Blob 通道与刷新事件）。`internal/syncer/flagship.go` 的 `flagshipModules`（22 项）缩为宿主自有的 7 项 `hostModules`（hosts、proxyd、tailscale、preferences、plugins、module_data、connectors），新增 `Engine.RegisterModule(adapter, meta, refresh)`：展示顺序仍取 `store.AllSyncModules`，`NoticeModuleChanged` 先发模块声明的刷新事件，宿主模块沿用缩短后的 switch（22 → 6 个 case）。`main.go` 在 App 构建后遍历 `app.SyncModules()` 注册业务模块，宿主模块经 `registerHostSync` 注册。`cmd/dashbord/testdata/sync_catalog.golden.json` 冻结了重构前 22 个模块的清单与 23 个刷新事件，`TestSyncCatalogMatchesPreRegistrySnapshot` 用真实 App 装配比对（逐项一致；改动任一标题即失败）。
- **main.go 瘦身**：978 → 346 行。删除 `internal/broker` 整个包（含 books→rss 特例：broker 的模块开关改为 App 构建后走 `App.ModuleEnabled`，书架经 `FeatureBinder` 跟随阅读）及其全部适配器，删除 `notesSSHWriter`/`notesAssetSourceBridge`/`noteCalendar`/`noteMarket`/`collectBlobChannelAdapter`/`collectSealedBlobStore`/`booksBlobChannelAdapter`/`booksSealedBlobStore`/`booksChatStoreAdapter`；`featReg.Bind` 11 行改为 `bindFeatures`（有 Start/Stop 且 `App.FeatureOf` 为已登记特性的模块；localsvc 由 main 自行启动，deploy 仍显式绑定到「项目」，因其 API 不应随项目开关 409）；`defaultHomeCatalog` 枚举移到测试文件 `home_catalog_test.go`（生产经 `newHome`/`AssembleHome`，不受影响）；主密钥、事件令牌、数据库打开、远端同步配置、proxyd 控制台代理等启动助手移到 `cmd/dashbord/hostenv.go`。
- **与设计的偏差**：assets 多出 `assets.upload_source.v1`（笔记上传需要来源的对象存储配置，设计只列了 resolve/register）。`deploy.host_dial.v1` 的 Effect 为 `write` 而非 `privileged`，服务器模式下笔记发布到机器仍可用（与原闭包一致）。warnings 订阅 `notes.purged` 已在 Phase 1 完成。表访问基线 `deploy->host:app_settings`（deploy 读取 `enc:v1:` 旧格式的机器快捷操作偏好）未在本批清除：内核 `GetSealedSetting` 不识别该前缀，需宿主一次性迁移旧值或内核兼容读取，归入 2D 与 deploy 其余越界一并处理；基线仍为 45。
- **行为变化**：书架同步提示改用内核更严格的「尚未配置」判定（端点、桶、密钥与口令都需填写），标题取自模块声明；projects 在 deploy 缺失时的本地探测返回 `ErrCapabilityUnavailable`（原为 `ErrModuleDisabled`）；`collect.quick_save` / `lookup_sources` 只保留 JSON 处理器（原有的进程内处理器无调用方）；features 绑定顺序中书架移到素材之后；broker 在 App 构建前（仅注册期间）按特性开关判断，构建后与 App 的父特性规则一致。

- **验证**：经仓外 go.work `go build`/`go vet ./...` 通过；`go test ./...` 与 `go test -race ./...` 无数据竞争，除 devtools、deploy/deployer、localsvc（同 2A/2B 的 go.work / GOTMPDIR 环境问题，去掉 `GOWORK` 运行后含 -race 均通过）外全部通过；`internal/syncer` 两个引擎测试与 projects 同步测试改为按模块声明注册（`RegisterModule`）。`TestFrontend`、`TestSyncCatalogMatchesPreRegistrySnapshot` 通过；门禁通过，基线 45。新增 `internal/contracts/host_bridges_test.go`（拓扑无悬空且各桥由 `Register` 装上、笔记日程/预警卡片经契约渲染、未配置同步时 Blob 通道报原因、旧开发快照的 GitHub 设置经能力恢复）与 26 份契约金样（原金样字节不变）。web 叠加本地内核包后 `pnpm build` 通过（前端本批未改动）。真实二进制冒烟 24/24（16 个新能力注册、同步状态按序列出 22 个模块、笔记与书架路由、日志无 panic）；`e2e-registry` 19/19，`e2e-shell` 104/104。

### Phase 2D 解除 deploy/frp 跨业务 Go 导入（2026-12-23，旗舰 `feat/service-registry`，内核不变 b381679）

- **deploy → projects**：deploy 只用到 `projects.Project`（及 `ProjectKindDeploy`）这一类型，数据本就经宿主实现的 `records.Records` 读写。`Project`、`ProjectLink`、`GitSnapshot`（含 `Dirty`）与项目类型常量移到 `modules/hostkit/model/project.go`，projects 以类型别名保留原名（JSON 与表结构不变）；deploy 全部改用 `model.Project`。
- **frp → localsvc**：新叶子包 `modules/localsvc/contract`（服务类型 / 状态常量与四个 `compiled_only` 能力 `local.ref_status.v1`、`local.control_ref.v1`、`local.register.v1`（同类型 / 作用域 / 名称已登记则返回 `Existed`）、`local.unregister.v1`，均有金样），localsvc 成为 `host.Registrar` 并以这些常量为准。frp 的 `LocalServices` 接口改用契约类型并吸收原 `LocalServiceRecords`（`EnsureListed`/`Unlist`），`Register` 在未注入时装上经 broker 的实现；删除 `frpMod.LocalRecords` 与 `main.go` 中把 `localMod` 交给 frp 的接线。
- **deploy 测试夹具**：`modules/deploy/deploytest` 不再构建 projects/frp/localsvc 的真实存储，项目与 frp 记录改为内存实现（`records_mem.go`，套用与 projects 存储相同的创建默认值）；deploy/store 测试的项目钩子改为内存表；依赖本机服务的 `TestLocalDeploySupervisedProcessAndRollback` 移到 `internal/contracts/local_deploy_test.go`，在宿主真实存储组合（`store.DeployRecords()` + `LocalServicesStore()`）上运行。
- **deploy → 宿主 `app_settings`**：deploy 读取旧版 `enc:v1:` 机器快捷操作偏好的直接 SQL 删除，改由宿主在打开数据库时一次性把该值改写为内核密封格式（去掉前缀即为内核格式，同一密钥、同一明文，不产生同步变更，旧版本仍可读）；`TestHostActionsPrefsStorageCompat` 改为验证迁移。
- **门禁锁定**：基线 45 → 40（Go 导入 4 → 0，表访问 1 → 0，余下 40 项为 Phase 3 的前端导入）；`check-kernel-boundary.mjs` 把 `go_imports`、`tables` 两段锁定为零（基线中再出现即失败），`make test`（发布 CI 所用）先跑门禁。
- **与设计的偏差**：设计中 deploy 经 broker 调用 `projects.*`/`localsvc.*`/`frp.*`；实际 deploy 对项目与 frp 记录的读写本就经宿主实现的 `records.Records`（宿主组合各模块存储），只剩类型耦合，故以共享类型解决，未新增能力。localsvc 能力命名为 `local.*`（拓扑要求能力 ID 位于提供方模块 ID `local` 的命名空间），且按 frp 的实际需要拆为状态 / 启停 / 登记 / 移除四项，而非设计中的 `list`/`control`/`register`。
- **行为变化**：本机服务不可用时（未注册或被移除），frp 查询本机 frpc 状态返回 `unknown`、启停返回能力不可用，登记 / 移除静默跳过（原先由 `main.go` 直接注入，始终可用）。

- **验证**：经仓外 go.work `go build`/`go vet ./...` 通过；`go test ./...` 与 `go test -race ./...` 无数据竞争，除 devtools、localsvc 与迁到 `internal/contracts` 的本机部署测试（均为 go.work / GOTMPDIR 环境问题，去掉 `GOWORK` 运行后含 -race 通过）外全部通过。`TestFrontend`、`TestSyncCatalogMatchesPreRegistrySnapshot` 通过；门禁通过且锁定生效（向 `go_imports` 段写回一条即失败）。新增 `internal/contracts/frp_localsvc_test.go`（拓扑无悬空、四个 `local.*` 能力对 frp 可用、登记幂等与移除、不支持的启停动作被拒）、localsvc 登记 / 移除单测与 8 份契约金样。web 叠加本地内核包后 `pnpm build` 通过（前端未改动）。真实二进制冒烟 31/31（在 2C 的 24 项上增加 4 个 `local.*` 能力、frp 概览与本机 Web、本机服务列表）；`e2e-registry` 19/19，`e2e-shell` 104/104。

### Phase 3A 无状态工具下沉 `@workbench/ui`（2026-12-23，内核 `feat/v0.5-registry` a43dff5）

- **内核**：`@workbench/ui` 新增两个子入口。`@workbench/ui/markdown`：`renderMarkdown`（marked + DOMPurify，原 notes `markdown.ts`）、lowlight 高亮（原 notes `highlight.ts`）、`PROSE_THEMES`/`CODE_THEMES`/`useCodeTheme`（代码主题 CSS 仍按需拆块）；`@workbench/ui/datetime`：日期格式化 / 过去日判定、工作日与节假日、`parseQuick` 快速输入解析（原 schedule `dates.ts`/`workdays.ts`/`quickParse.ts`，`Repeat` 改为本地类型）。marked/dompurify/lowlight/hast-util-to-html/highlight.js 为可选 peer，不进主入口，Blank Host 体积不变。
- **旗舰**：notes `markdown.ts`/`highlight.ts`、schedule `dates.ts`/`workdays.ts`/`quickParse.ts` 改为再导出（保留原导入路径）；notes 主题只保留 `NoteSettingsContext`；projects/rss/market/collect 与 `web/src` 的 MarkdownView、highlightLines、全局搜索、首页组件直接从子入口导入，不再跨模块取 notes/schedule 的工具。`PAST_DAY_MSG`（日程文案）留在 schedule 与 notes `rich.tsx`。
- **Mermaid（偏差）**：`mermaid` 在内核门禁的禁用依赖清单中，未下沉。codelab 的 Mermaid 预览改为 `configureCodelabIntegrations({ MermaidFigure })` 接缝（缺省显示 `<pre>`），由分发层懒加载 notes 的 `MermaidFigure`，codelab 不再导入 notes。
- **验证**：`tsc -b`、`pnpm build` 通过，主入口 gzip 221.23 → 221.13 kB（不回退）；门禁通过，基线 40 → 21；内核门禁通过（Blank Host 248.7 KiB）；`e2e-registry` 19/19。`e2e-shell` 103/104：`[settings] focus segment is dropped…` 偶发得到 `#notes/`，HEAD 构建 104/104，单独复现脚本在两个构建上均未复现，判为时序相关，3B 后复查（见下）。

### Phase 3B 笔记内嵌区块声明化（2026-12-23，内核 `feat/v0.5-registry`）

- **内核**：`SlashSlotContribution.toolbarLabel`（同时出现在编辑器工具栏）；`BlockSlotContribution.removal`（删除块后的后续操作提示，如「同时删除警示 / 保留为独立警示」）；`ModalOptions.chromeless`（贡献方自带对话框外壳时不再套一层）；shell 新增 `useSlotActions(slotId, payload)`。
- **notes 通用区块**：`blockHtml.ts`（块行解析 / 序列化，内置块 diagram/audio/file/calendar/plugin-block 除外）、`slotBlocks.tsx`（每个贡献的块类型一个 TipTap atom 节点，外加兜底节点 `preservedBlock`；两者都保存原始属性和原始 Markdown 行，未编辑的块逐字节写回）、`blockView.tsx`（不依赖 TipTap 的渲染，供编辑器节点视图与只读预览共用；错误边界 + 降级占位）。贡献变化（模块开关）时编辑器按 `blocksKey` 重建。`notes.page.menu` 新槽位（更多菜单）；`notes.editor.selection` 动作接到浮动格式栏与右键菜单；`notes.editor.slash` 的 `insertBlock` 经块工厂插入；插件块（`pluginRef.tsx`）迁入 notes，快照卡片 / 刷新直接取 `@workbench/shell`；`assets.list_sources.v1` 前端能力替代 `listAssetSources` 注入。
- **贡献方**：collect（`data-collect` 块、/收藏、选区「收藏为摘抄」、热点「收藏」）、market（`data-market` 块、/行情走势 + 工具栏「行情」）、warnings（`data-warning` 块 + 删除提示、/警示）、assets（/素材中心、`assets.list_sources.v1`）、practice（/生成知识卡片、更多菜单与热点「生成卡片」；`GenerateCardsModal` 从 `web/src/components` 移入 practice）。各模块 `setup.tsx` 只类型导入 `@workbench-modules/notes/contract`、`hot/contract`，API 客户端在首次动作时动态加载（不进主入口）。没有页面的模块（warnings）在 `App.tsx` 以无页面模块登记，`setup` 照常随开关运行。
- **hot**：声明 `hot.item.actions`（`modules/hot/web/src/contract.ts` / `setup.tsx`），详情抽屉改用 `SlotActionBar`；`hot:<id>` 来源在收藏端收敛为一条，再次收藏提示「已在收藏中」（原按钮的「已收藏」常亮状态不再显示）。
- **删除**：`web/src/integrations/notes/`（index/editor/collectRef/marketRef/warningRef，pluginRef 迁入 notes）、`modules/notes/web/src/integrations.tsx`、`modules/hot/web/src/integrations.tsx` 及其 `configure*` 接线。
- **无损验证**：`e2e-registry` 新增「notes.content.block」段：收藏 / 行情 / 警示块、未安装插件的插件块、无人贡献的 `data-future-block` 在编辑后逐字节一致；关闭收藏、行情后编辑仍逐字节一致且卡片不渲染、斜杠项消失；重新开启后恢复渲染。HEAD 构建上该段 `data-future-block` 行在首次编辑即丢失（旧实现只认识固定几种块），新实现修正。
- **验证**：`tsc -b`、`pnpm build` 通过，主入口 gzip 221.70 kB（3A 后 +0.6 kB，为 6 个模块的槽位登记）；门禁通过（基线 21，余 3C/3D 的 schedule/projects/notes 导入）；内核门禁通过；`TestFrontend`、`TestSyncCatalogMatchesPreRegistrySnapshot` 通过；`e2e-registry` 27/27，`e2e-plugins` 45/45，`e2e-shell` 104/104。
- **3A 遗留的 e2e-shell 失败**：冷启动 `#settings/general/panel-password` 时壳层把上次的模块（笔记）挂在设置中心下面，笔记的 `[active]` 副作用 `writeHash('notes', …)` 把地址改成 `#notes/`；两者谁后写取决于分块加载时序，故 HEAD 构建碰巧通过。内核 `writeHash` 改为设置中心占用地址时不写（关闭时壳层会恢复模块地址），内核 047f7ef。

### Phase 3C 日程能力委托 + 项目面板（2026-12-23，内核 `feat/v0.5-registry`）

- **内核**：新增 `panel` 槽位类型（`PanelSlotContribution`：`render` 为接受 `{payload, ctx}` 的组件，按 `order` → 贡献方排序；broker 在 `slotsFor` 里绑定贡献方自己的 ctx）；shell `useSlotPanels` / `SlotPanels`（每个面板自带错误边界 + Suspense，坏面板只隐藏自己）。`@workbench/ui/datetime` 增加 `REPEAT_LABEL`、`repeatText`、`whenLabel`、`todoDueLabel`（日程与笔记共用的标签）。
- **schedule 前端能力**（`modules/schedule/web/src/contract.ts` / `setup.tsx`）：`schedule.get_event.v1`、`upcoming.v1`、`quick_create_event.v1`（「明天 15:00 评审会」→ 关联笔记的日程）、`open_event_editor.v1`（编辑已有或按草稿新建）、`open_occurrence.v1`、`open_todo_editor.v1`、`promote_todo.v1`、`reminder_options.v1`（带「设置 › 日程」全天提醒时间的标签）。弹窗类能力用 chromeless `openModal`，关闭时返回 `{saved}` / `{promoted}`；编辑器、API 客户端在首次调用时动态加载。
- **schedule 贡献**：`data-calendar` 块（`NoteCalendar.tsx`，从 notes `rich.tsx` 迁出；日程关闭时按 3B 的无损兜底保留原行）与 /日历 · 本周/本月/近期 + 工具栏「日历」选择；项目页的「近期安排」卡片（`projects.overview.sections`）与「关联的个人待办」（`projects.plan.sections`），均在 `ProjectPanels.tsx`，替代 ProjectDetail 的 `UpcomingCard` 与 PlanTab 内嵌的待办区。
- **与方案的偏差**：① 方案写「schedule 贡献选区『转为日程』」，实际 notes 保留日程芯片节点、`@` 菜单、`EventPickerPanel` 与「转为日程」，因为插入芯片需要编辑器本身；这些入口改为调用 schedule 能力，并按 `useScheduleLinked()`（`schedule.quick_create_event.v1` 是否可用）显隐，已存在的芯片保留保存时的标签。② 项目槽位比方案多一个：`projects.overview.sections`（概览网格卡片）、`projects.plan.sections`（计划看板下方），`projects.detail.panels`（整行面板）留给 3D 的 deploy/localsvc/assets。③ github 的 README 渲染不走 codelab 接缝：发布说明直接用 `@workbench/ui/markdown`，README 的相对链接 / 图片解析经 `projects.render_readme.v1`，项目关闭时退回纯 Markdown 渲染。
- **projects**：新增 `setup.tsx`（声明 3 个 `panel` 槽位；提供 `projects.import_remote.v1`、`projects.open_clone_dialog.v1`、`projects.render_readme.v1` 给 Star 管理）。笔记写入改走 notes 后端能力 `notes.create.v1`（契约新增可选 `icon`，新建时生效）、`notes.append.v1`、`notes.search.v1`（`notesLink.ts`）；「关联已有笔记」改为按标题搜索（`notes.search.v1` 只返回未删除笔记、最多 50 条），追加摘要沿用能力的约束（加锁笔记不可追加，原 HTTP 路径在已解锁时可以）。截止日期提醒选项经 `reminders.ts` 调 `schedule.reminder_options.v1`，日程关闭时用同样分钟数的纯文字标签；`NO_REMINDER` 改为本地常量。
- **其他**：market 打开笔记改调 `notes.open.v1`；codelab 新增 `codelab.add_repo.v1`；github 新增仅保存 ctx 的 `setup.tsx`，删除 `integrations.tsx` 与宿主 `configureGitHubIntegrations` / `loadGitHubPageIntegrations`，「加入源码阅读」「克隆为项目」按能力可用性显隐。App 的 `SETUPS` 增加 schedule/projects/codelab/github。
- **后续修正**：本阶段经 `openModal` 打开的日程编辑弹窗渲染在 `LiveProvider` 之外，`useScheduleSettings` 的 `useLiveEvent` 会抛错（笔记芯片「编辑日程」等），在 3D 由内核 fa2a4b2 修正并补 e2e，见下节。
- **同步归属**：无新表、新键或新偏好；notes 契约新增的 `icon` 只影响新建笔记，笔记仍随 `notes` 模块同步，无需单独评估。
- **验证**：`tsc -b`、`pnpm build` 通过，主入口 gzip 225.14 kB（3B 后 +3.4 kB：schedule 的能力 / 槽位声明约 9.9 kB 源码，加上 projects/codelab/github 的 setup；schedule 的 views/QuickAdd/api 此前已在主入口，未新增）；门禁通过（基线 21 → 3）；内核门禁通过；`TestFrontend`、`TestSyncCatalog`、`go test ./modules/notes/...` 通过；`e2e-registry` 37/37（新增：日历块随日程开关渲染 / 无损保留、/日历斜杠项、`@` 菜单经能力创建日程并写入芯片、项目概览「近期安排」随日程开关显隐、计划页「关联的个人待办」），`e2e-shell` 104/104，`e2e-plugins` 45/45。

### Phase 3D 项目侧栏分区反转 + 前端导入锁定（2026-12-23，内核 `feat/v0.5-registry`）

- **`projects.nav.sections`**：部署（概览 / 部署实例 / 机器 / 初始化脚本 / DNS、项目的「部署」标签页、全部项目的实例计数、侧栏「快速部署」、页脚巡检标记）与本机服务（机器之后的「本机」页、项目的本机运行）不再由宿主注入 `useDeployController` / `useLocalController`，而是各自在 `setup` 里向该槽位贡献一个组件：组件内运行原控制器，每次渲染经 `payload.publish(section)` 发布 `ProjectsNavSection`（侧栏条目、`owns(key)`、`page(key)`、`deployTab`、`localRuntime`…），并在项目页可见时渲染自己的弹窗。projects 用 `navSections.tsx` 承载这些组件（memo 边界保证发布不回环，错误边界隔离单个分区），按 `place: 'lead'` / `after` 排列条目（本机紧跟机器）。部署与本机的代码随项目页懒加载，主入口 gzip 225.14 → 213.49 kB。
- **其他槽位**：`projects.overview.sections` 现为「概览」页的分区（部署的概览页承载，projects 自己贡献「研发态速览」，替代 deploy 对 `DevOverviewSection` 的直接导入）；3C 的项目概览卡片槽位改名 `projects.detail.cards`（避免与方案中的概览页槽位重名）；`projects.detail.panels` 由素材贡献「关联素材包」，替代 `ProjectAssetsCard` 注入；本机运行卡片（原 `web/src/integrations/projects/LocalRunCard.tsx`）移入 localsvc，经 `localRuntime(project).card` 显示在原位置。
- **能力**：projects 提供 `projects.open_local.v1`（按打开方式 id 或类型，如 deploy 用终端打开本机部署目录）、`projects.list_scripts.v1`（本机服务的运行对话框列脚本与运行目标）、`projects.open_task_editor.v1`（从宿主 `ProjectsCapabilityHost` 移入 projects setup，改用 chromeless `openModal`）。deploy 新增前端契约 `modules/deploy/web/src/contract.ts`：`deploy.pick_path.v1`（服务端目录选择，作为桌面原生选择器的后备）、`deploy.open_service_editor.v1`（新建服务）、`deploy.show_host.v1`（机器名跳转）；projects 的 `HostLink` / `FolderPickerModal` / `ServiceTypeBadge` 改为本地实现（`hostLinks.tsx`），部署关闭时机器名为纯文本、路径手动输入。
- **删除**：`modules/projects/web/src/integrations.tsx`、`web/src/integrations/projects/`（index、LocalRunCard、ProjectsCapabilityHost）及 App overlays 中的 `ProjectsCapabilityHost`。deploy / local 以无页面模块登记在 `SETUPS`（与 warnings 相同；二者不是独立功能开关，跟随项目页挂载）。宿主 `web/src/integrations/index.tsx` 仍保留 codelab / practice / collect / rss / deploy / frp / local 的 `configure*` 接线（发行版装配，不在模块门禁范围内）。
- **门禁锁定**：`check-kernel-boundary.mjs` 的 `LOCKED_SECTIONS` 加入 `web_imports`；`modules/*/web/src` 的跨模块导入只允许 `import type … from '@workbench-modules/<x>/contract'`，基线三节全部为空。
- **内核修正（fa2a4b2）**：`ctx.ui.openModal` / `openDrawer` 的内容此前渲染在 `HostUIProvider` 层，位于 `LiveProvider` / `FeaturesProvider` 之外；贡献方弹窗一用 `useLiveEvent` / `useFeatures` 就抛错。3D 的项目任务编辑器首先暴露此问题，**3C 已提交的日程弹窗（笔记芯片「编辑日程」、日期芯片「在这天添加日程」、`open_todo_editor` / `promote_todo` / `open_occurrence`）同样受影响**，3C 的 e2e 未覆盖打开编辑器的路径。修正：`WorkbenchShell` 在自身 Provider 内渲染 `HostModalOutlet`，无出口时（锁屏）仍在原处渲染。
- **同步归属**：无新表、新键或新偏好；本机运行态本就不同步，部署 / 本机数据归属不变。
- **验证**：`tsc -b`、`pnpm build` 通过；门禁通过（基线 0，三节均锁定）；内核门禁通过（Blank Host 249.1 KiB < 250 KiB）；`TestFrontend`、`TestSyncCatalog` 通过；`e2e-registry` 50/50（新增：侧栏条目顺序与「快速部署」、概览页「研发态速览」、本机 · 服务列表、本地项目的部署标签页 / 本机运行卡片 / 关联素材包、运行对话框经 `projects.list_scripts.v1` 列出脚本、日程打开项目任务编辑器、笔记芯片「编辑日程」打开日程编辑器），`e2e-shell` 104/104，`e2e-plugins` 45/45。
- **已知（非本阶段引入）**：日程 › 待办在页面打开前创建的项目任务要等下一次实时刷新才显示，HEAD 构建同样如此（推测是首次加载时 `isAvailable('projects.list_tasks.v1')` 尚未就绪而返回空，未核实）。

### Phase 4 托管型外部连接器（2026-12-23，内核 `feat/v0.5-registry`）

- **Supervisor**（`extensions/connectors/supervisor.go`）：按清单 `runtime.transports` 选择 Unix Socket（`<data>/run/<id>.sock`，路径超过 100 字节时退回 TCP）或 `127.0.0.1` 空闲端口；每次启动生成 32 字节运行时令牌，只在内存里；环境变量白名单（PATH/HOME/LANG 等 + `WORKBENCH_*`，面板自身环境不传）。就绪判定：`health_path` 返回 < 500 或能连上，或标准输出 `{"ready":true,"addr":…}`（只接受回环地址）。进程组 SIGTERM → `graceful_timeout_sec` 后 SIGKILL；Linux 设 Pdeathsig；Windows 用 `CREATE_NEW_PROCESS_GROUP`。崩溃退避 1/2/5/15 秒，60 秒内 5 次熔断（`crashed`，活动流告警）。日志 `<data>/logs/connectors/<id>.log`，5 MiB 轮转。`StartWait` 返回首次启动结果，供安装 / 升级判定。
- **包安装**（`package_install.go`）：离线清单 `workbench-connector.json`（兼容 `dashbord-connector.json`），`Manifest.Runtime`（协议 `workbench-managed-v1`）；本地 `.tar.gz` / `.zip`（按内容嗅探）与 GitHub Release（附件模板 + sha256 必须可校验：附件摘要 / `.sha256` / checksums）。解压拒绝绝对路径、`..`、反斜杠、链接与特殊文件、重复条目，限制文件数与总大小；先进暂存区（30 分钟 TTL）预览，确认后原子 rename 到 `<tools>/<id>/<version>/`，保留当前 + 上一版本。升级新版本未就绪时自动回滚并删除失败版本。
- **代理**：托管连接器的地址是占位 `http://<id>.managed.invalid`，`managedRT` 包在模块 transport 外，按 Supervisor 端点拨 Unix Socket / 回环端口并注入 `Authorization: Bearer <运行时令牌>`；清单从已安装的离线清单读取（etag 取文件摘要），探活走 Supervisor 状态 + `health_path`。浏览器仍只访问 `/api/x/<id>/…`。
- **数据与同步**：`ext_connectors` 新增 `runtime_mode` / `install_source` / `source_repo` / `installed_version`（`Migrate` 以 `ALTER TABLE ADD COLUMN` 补列，旗舰 schema 27 → 28）；本机行新增 `managed_json`（安装目录、可执行文件、sha256、上一版本），不同步。同步 payload 新增独立合并组 `managed`（`omitempty`，外部型连接器的 payload 字节不变），一台设备升级、另一台改名可离线并发合并。收到托管登记的设备显示「待在本机安装」，同步与恢复永远不会安装或启动程序。
- **路由与权限**：`POST /connectors/managed/stage-archive`、`stage-github`、`install`、`DELETE /connectors/managed/stage/{token}`、`GET/POST /connectors/dynamic/{id}/managed`（start/stop/restart、日志）；写操作需要 `CapLocalInstall`（旗舰 capgate 登记，服务器模式默认关闭），GET 只读不需要。托管连接器拒绝改地址 / 绑定服务 / 改运行方式；本机停用即停止进程，启用即启动；删除可选 `?purge_data=1` 删除专属数据目录。模块 `Start` 时启动已启用的托管连接器，`Close` 时 `StopAll`。
- **前端**（`@workbench/shell` 懒加载块 `ManagedConnectors.tsx`）：「添加外部连接器」三入口（从 GitHub 安装 / 导入本地压缩包 / 接入远程地址）；安装向导（暂存 → 预览：来源与完整性、平台、监听方式、权限可逐项取消、ID、步骤 → 确认）；详情页「本机托管」区块（状态、启动 / 停止 / 重启、实时日志、升级）与「待在本机安装」区块；列表与状态胶囊的托管状态。旗舰 `DynamicConnectors.tsx` 同步改造。
- **示例**：`examples/connectors/task-shelf` 1.1.0 支持托管协议（Unix / TCP 监听、令牌、`WORKBENCH_DATA_DIR`、父进程消失即退出、`--print-manifest`），`pack.sh` 生成各平台 `.tar.gz`、全平台 zip、离线清单与 `checksums.txt`。
- **与方案的偏差**：① 内核 Blank Host 的 gzip 预算 250 → 260 KiB（托管 UI 约 7 KiB，已放入独立懒加载块，Blank Host 仍把扩展中心打进主包；实测 255.8 KiB）。② 方案的「备选：从契约结构体导出 JSON Schema」**本阶段不做**：第三方托管连接器只需要清单（`docs/connectors.md` §8 已完整描述 `runtime` 段与启动约定），契约能力目前只在仓内 Go / TS 两侧使用、各有金样测试；等出现仓外消费方时再做。③ GitHub 来源只做「安装指定 / 最新版本」，不做后台自动升级检查。
- **同步归属**：纳入现有 `connectors` 模块（登记字段）；程序文件、Socket / 端口、运行时令牌、PID、日志、数据目录明确排除（本机绑定 / 运行态），`SyncPane` 文案已更新。双设备测试 `TestConnectorsManagedRegistrationSyncMergeAndRestore`：双向同步、接收端无本机行、导出不含本机路径 / 令牌、二次同步 0 字节、本机安装不上传、`managed` 与 `base` 组离线并发合并、整机备份恢复与模块快照回滚。
- **验证**：内核 `go vet`（linux / darwin / windows）、`go test ./...`、`go test -race ./extensions/connectors`（Supervisor 传输 / 令牌 / 环境隔离、优雅超时强杀、退避熔断、就绪行、日志轮转、Zip Slip、清单校验、压缩包安装 → 代理 → 升级 → 回滚 → 卸载、GitHub 摘要校验与篡改、模块重启自动拉起、无安装能力时拒绝、父进程 SIGKILL 后无孤儿）；内核门禁通过；旗舰 `pnpm build` 通过（主入口 gzip 213.98 kB）、门禁通过、capgate 测试；新增 `make e2e-managed` 23/23（pack.sh 打包 → 浏览器导入预览确认 → Unix Socket 运行 → 代理与数据目录 → 连接器页面挂载界面 → 反复 SIGKILL 至熔断、活动流告警、「已熔断」→ 启动恢复 → 停用 / 启用 → 面板 SIGTERM / SIGKILL 后无残留进程、重启面板自动拉起）。

### Phase 5 全量回归与内核发版（2026-12-24）

- **回归（工作区联调）**：内核 `go vet ./...`、`go test ./...`、starter-app 测试、`check-boundary`（Blank Host 255.8 KiB < 260 KiB）；旗舰 `go vet ./...`、`go test -race ./...`（含 `TestFrontend`、`TestSyncCatalogMatchesPreRegistrySnapshot`）、`make check-kernel-boundary`（基线 0，三节锁定）、`pnpm build`（主入口 gzip 213.99 kB）；`e2e-shell` 104/104、`e2e-plugins` 45/45、`e2e-registry` 50/50、`e2e-managed` 23/23。
- **发版**（经确认）：内核 `9ecf25e` 包版本 0.5.0、README v0.5 说明与升级说明、重建 Blank Host / starter-app 产物；PR #5 CI 通过后合入 main（20b7464），打 tag `v0.5.0`，GitHub Release 附 `workbench-{sdk,ui,shell}-0.5.0.tgz`。
- **旗舰钉版**：`go.mod` `github.com/tp-life/workbench v0.3.0 → v0.5.0`，`web/package.json` 依赖改为 v0.5.0 Release 包（lockfile 已更新）。`GOWORK=off` 下 `make build`、`go vet ./...`、`go test ./...`、`check-kernel-boundary`、`e2e-managed` 23/23、`e2e-registry` 50/50 通过。
- **环境注意**：`devtools` / `internal/contracts` 中编译 Go 代码的测试在仓外 GOWORK 下失败（`go work use` / `-mod`），`GOWORK=off` 下通过；`localsvc` 的 `TestConfigSniffingFromRunningProcess` 在 TMPDIR / GOTMPDIR 位于 `~/.cache/` 下时失败（配置嗅探有意跳过 `/.cache/` 路径，`config_sniff.go`），换到其他临时目录后通过。均与本次改动无关。
- **pnpm 对等依赖告警**（`lucide-react ^0.468.0` 与已装 0.487.0 等）在 0.4.0 时已存在，0.5.0 的 peerDependencies 与 0.4.0 相同。
