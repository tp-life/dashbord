# 模块声明式契约（Provides / Requires）统一架构设计方案

> 状态：**已完成**（2026-12-26 完成 Phase 1–4 全量落地与门禁锁定）。
> 前置：`docs/plans/service-registry-architecture.md`（v0.5.0 服务注册与能力/插槽总线）、`docs/plans/host-assembly.md`（模块迁移与宿主装配）。

---

## 1. 背景与现状诊断

在 `v0.5.0` 完成服务注册与能力总线重构后，Dashbord 的 18 个业务模块（`modules/*`，不含共享基础库 `modules/hostkit`）已经物理隔离、零跨模块直接依赖。但从**代码可读性、架构门禁、运行态拓扑与跨宿主复用**四个维度审视，目前的模块“提供什么 / 需要什么”仍处于**分散且半成品**状态：

| 维度 | 现状问题 | 实测基线（18 个业务模块） |
| --- | --- | --- |
| **Go `Manifest()`** | 声明散落在 `module.go` / `summary.go` 中段；`codelab`、`practice` 未实现 `Manifest()` | 16/18 有 `Manifest()`；仅 `schedule` 填了 `Capabilities`/`Slots` |
| **后端提供的能力** | 17 个模块在 `capabilities.go` 内联把 `CapabilitySpec` 传给 `Provide(...)`，`Manifest().Capabilities` 留空；而 `GET /api/modules` 只读 `module.Describe(m)`，导致接口返回空 `capabilities` | 17/18 在 `/api/modules` 中缺失能力清单 |
| **后端消费的能力与事件** | `Manifest.Consumes`/`Emits`/`Subscribes` 仅用于拓扑登记与 `ValidateTopology()` 检查；`broker.Invoke` 与 `events.Bus` **不校验**调用方是否已声明，存在隐式依赖回流风险 | `broker.Invoke` 无声明校验 |
| **宿主平台服务依赖** | 模块需要的 `h.AI()`、`ASR`、`h.Tokens()`、`h.ProxyResolver()`、`h.ObjectStore()`、`h.BlobChannel()`、`net.private`、`exec` 等完全隐式散落在 `register.go` | 0/18 有结构化宿主依赖声明 |
| **前端能力与插槽** | 提供方类型在 `web/src/contract.ts`，注册逻辑在 `web/src/setup.tsx`，消费方调用（`ctx.capabilities.call` 等，全仓 97 处）散落在各组件里，壳层启动前不可见 | 11/18 有 `contract.ts`；14/18 有 `setup.tsx`；0/18 有前端清单 |
| **模块级可读入口** | 打开任意 `modules/<x>/` 目录，人类开发者和 AI 必须同时读 `module.go`、`register.go`、`capabilities.go`、`contract/contract.go`、`web/src/contract.ts`、`web/src/setup.tsx` 才能拼出完整 I/O 边界 | 0/18 有 `modules/<x>/README.md` |

**核心结论**：完全有必要为每个模块建立统一的“提供/需要”声明，但**绝不做纯手写的重复文档**，而是升级为**代码即单一事实源（SSOT）+ 双层架构门禁 + 自动生成可读文档 + 运行态拓扑展示**的一等公民架构契约。

---

## 2. 目标与非目标

### 2.1 四大核心目标
1. **一眼可读（人类 & AI）**：打开任意 `modules/<x>/` 即可通过 `manifest.go`、`web/src/manifest.ts` 和自动生成的 `README.md` 立即看清该模块的全部提供面与依赖面。
2. **双层防回流门禁**：静态检查（CI 必拦）+ 运行态可切换严格模式（dev/test 对未声明调用直接拒调），杜绝隐式跨模块/宿主依赖回流。
3. **运行态完整可见**：补齐 `GET /api/modules` 与 `GET /api/broker/v1/topology` 的完整聚合数据，并在设置页「功能开关」直接呈现模块提供/依赖摘要及停用影响提示。
4. **跨宿主可移植**：任意其他 `workbench` 宿主引入某模块时，仅凭其 Manifest 即可明确所需宿主服务（AI/Proxy/Tokens 等）与可选兄弟模块及降级行为。

### 2.2 非目标与边界
- **不引入语言中立的外部 Schema 代码生成流水线**（不建 `manifest.yaml` 生成 Go/TS 代码）：保持 Go 与前端就近声明，消除多余构建层。
- **不手工重复抄写代码里已有的对外面**：HTTP 路由、SQLite 数据表、同步元数据、首页块由内核/脚本自动采集，绝不在 Manifest 里手写第二遍。
- **不破坏数据面、同步协议与首页布局**（遵循 `AGENTS.md` §1–§3）：不改任何业务表、不改任何同步 `entityID`/payload、不改任何首页块 ID。
- **一期覆盖范围**：优先完成 `modules/*` 下全部 18 个业务模块（`modules/hostkit` 定位为共享基础库，不作为业务模块）；同步设计的内核原语天然兼容 `internal/*` 宿主模块（如 `internal/weekly`、`internal/trending`）及未来外部插件。

---

## 3. 总体架构与单一事实源（SSOT）模型

```mermaid
flowchart TB
    subgraph Mod["单个业务模块 modules/<x>/"]
        GoMan["manifest.go<br/>(Go 声明 SSOT)<br/>Capabilities / Consumes / Emits /<br/>Subscribes / ExtensionPoints / RequiresHost"]
        GoImpl["capabilities.go / register.go /<br/>module.go / store_schema.go / sync_meta.go / home_blocks.go<br/>(引用 manifest.go 绑定实现 + 自动采集对外面)"]
        WebMan["web/src/manifest.ts<br/>(前端声明 SSOT · 纯元数据零重依赖)<br/>provides / consumes / slots / contributes"]
        WebImpl["web/src/setup.tsx + 组件<br/>(引用 manifest.ts 绑定实现)"]
        WebCtr["web/src/contract.ts<br/>(跨模块 import type 协议)"]
        Readme["README.md<br/>(区块标记混合 · 自动刷新区 + 人工背景区)"]
    end

    subgraph Kernel["github.com/tp-life/workbench 内核"]
        App["workbench.App<br/>• 先读 Manifest 再 Register<br/>• 自动采集 Routes/Tables/Sync/HomeBlocks<br/>• 严格模式门控 Broker/Bus/HostContext"]
        API["GET /api/modules<br/>GET /api/broker/v1/topology"]
        Shell["@workbench/shell<br/>• 启动期加载轻量 manifest.ts<br/>• 合并前后端拓扑<br/>• 严格模式校验 capabilities/slots<br/>• FeaturesPane 展示摘要与停用影响"]
    end

    subgraph Gates["CI 静态门禁与文档生成"]
        Static["go test ValidateTopology + AST 扫描<br/>scripts/check-kernel-boundary.mjs"]
        DocGen["scripts/gen-module-docs.mjs / --check<br/>生成 modules/<x>/README.md + docs/modules/OVERVIEW.md"]
    end

    GoMan --> GoImpl
    GoMan --> App
    GoImpl --> App
    App --> API --> Shell
    WebMan --> WebImpl
    WebMan --> Shell
    GoMan & GoImpl & WebMan --> Static
    GoMan & GoImpl & WebMan --> DocGen --> Readme
```

### 职责划分原则（零重复）
1. **Go 后端契约**唯一真值在 `modules/<x>/manifest.go`；`capabilities.go` 通过辅助函数直接引用 `manifest.go` 中声明的 `CapabilitySpec`，绝不再内联手写第二份 `CapabilitySpec`。
2. **Go 对外面（路由/表/同步/首页块）**唯一真值仍在既有实现（`Mount` / `Migrations` / `SyncMeta` / `HomeBlocks`），由内核 `App.Register` 与文档生成器自动采集并填入 `Manifest.Surface`。
3. **前端契约**唯一真值在 `modules/<x>/web/src/manifest.ts`；`setup.tsx` 引用其中的 slot/capability 定义绑定 handler；`web/src/contract.ts` 保持纯类型叶子文件，继续作为跨模块唯一允许的 `import type` 目标。

---

## 4. 后端声明规范与 `workbench` 内核演进

### 4.1 扩展 `workbench/module.Manifest`（内核仓）

在 `github.com/tp-life/workbench/module` 新增以下类型与字段（保持 JSON 向后兼容，全为 `omitempty`）：

```go
// HostRequirement 声明模块对宿主可选/特权/外部服务的依赖。
// 不包含人人皆有的基础原语（store / bus / broker / data_dir）。
type HostRequirement struct {
	// Kind 为 "service"（平台服务）或 "capability"（宿主能力门控）。
	Kind string `json:"kind"`
	// Name 规范枚举：
	//   service:    "ai" | "ai.asr" | "tokens" | "proxy" | "objstore" | "blob_channel" | "device_info"
	//   capability: "net.private" | "exec" | "local_build"
	Name string `json:"name"`
	// Optional 为 true 表示宿主未提供该服务时模块可优雅降级运行。
	Optional bool `json:"optional,omitempty"`
	// Degradation 说明缺失或未配置时的具体降级表现（面向开发者与设置页展示）。
	Degradation string `json:"degradation,omitempty"`
}

// ExtensionContribution 声明模块向其他模块的扩展点贡献实现。
type ExtensionContribution struct {
	PointID     string `json:"point_id"`
	Description string `json:"description,omitempty"`
	Optional    bool   `json:"optional,omitempty"`
}

// ModuleSurface 由内核/工具从现有代码自动采集，禁止模块手写重复维护。
type ModuleSurface struct {
	RoutePrefixes []string       `json:"route_prefixes,omitempty"` // 从 Mount(chi.Router) 采集
	MainTables    []string       `json:"main_tables,omitempty"`    // 从 Migrations().UpSQL 解析
	CacheTables   []string       `json:"cache_tables,omitempty"`   // 从 Migrations().CacheUpSQL 解析
	Sync          *SyncSurface   `json:"sync,omitempty"`           // 从 SyncAdapter() + SyncMeta() 采集
}

type SyncSurface struct {
	ModuleID      string   `json:"module_id"`
	Title         string   `json:"title,omitempty"`
	DefaultOn     bool     `json:"default_on,omitempty"`
	LocalOnly     bool     `json:"local_only,omitempty"`
	HasBlobs      bool     `json:"has_blobs,omitempty"`
	RefreshEvents []string `json:"refresh_events,omitempty"`
}
```

在 `module.Manifest` 上追加：

```go
type Manifest struct {
	// ... 既有字段保持不变 ...
	RequiresHost          []HostRequirement       `json:"requires_host,omitempty"`
	ContributesExtensions []ExtensionContribution `json:"contributes_extensions,omitempty"`
	Surface               *ModuleSurface          `json:"surface,omitempty"`
}
```

### 4.2 消除 `CapabilitySpec` 双写：`Manifest` 驱动 `Provide`

现状问题：`capabilities.go` 中内联写 `module.CapabilitySpec{Title: ..., Description: ...}`，而 `Manifest().Capabilities` 留空。

新规范：
1. 在 `modules/<x>/manifest.go` 中定义包级声明函数或变量，集中列出本模块提供的全部 `CapabilitySpec`（每条必须填写 `ID`、`Title`、`Description`、`Effect`、`Visibility`、`PermissionLabel`）。
2. 在 `workbench/broker` 提供便捷绑定辅助（或 `Manifest.CapabilitySpec(id)` 查找方法）：
   ```go
   // modules/notes/manifest.go
   var capabilitySpecs = []module.CapabilitySpec{
       {
           ID:              contract.CreateV1.ID,
           Title:           "从 Markdown 或 HTML 新建笔记",
           Description:     "将文章、摘录或外部摘要保存为新笔记...",
           Effect:          "write",
           Visibility:      "public",
           PermissionLabel: "新建笔记（无法读取既有加密笔记）",
       },
       // ...
   }

   func (m *Module) Manifest() module.Manifest {
       return module.Manifest{
           ManifestVersion: 2,
           ID:              m.ID(),
           // ...
           Capabilities:    capabilitySpecs,
           Consumes:        consumedCapabilities,
           Emits:           emittedEvents,
           Subscribes:      subscribedEvents,
           RequiresHost:    hostRequirements,
           HomeBlocks:      m.HomeBlocks(),
       }
   }

   // modules/notes/capabilities.go
   _ = contract.CreateV1.Provide(b, contract.ModuleID, m.Manifest().MustCapability(contract.CreateV1.ID), handler)
   ```
3. 效果：**Spec 只写一次**；如果 `capabilities.go` 注册了 `manifest.go` 未声明的能力，或者 `manifest.go` 声明了却忘记注册 handler，`ValidateTopology()` 直接报错。

### 4.3 `workbench.App` 注册时序与自动采集

改动 `../workbench/registry.go` 与 `../workbench/core/server.go`：

1. **先读 `Manifest` 再执行 `Register`**：
   - 调整 `registerOne(m)`，在调用 `r.Register(a.HostContext(m.ID()))` 之前先读取 `man := module.Describe(m)` 并登记到 `a.reg` 和 `a.broker`（`DeclareConsumer`、`RegisterExtensionPoint`、宿主服务白名单）。
   - 这样 `a.HostContext(m.ID())` 在 `Register` 期间即可感知该模块声明的 `RequiresHost`。
2. **自动采集 `Surface`**：
   - `Migrations()`：通过 SQL 词法提取 `CREATE TABLE [IF NOT EXISTS] <name>` 自动得到 `MainTables` / `CacheTables`。
   - `SyncAdapter()` + `SyncMeta()`：直接填充 `Surface.Sync`。
   - `Mount(chi.Router)`：用一个轻量 recording `chi.NewRouter()` 在注册时（或 `App.CollectSurface()` 阶段）经 `chi.Walk` 采集路由列表并归并为去重后的路径模板或前缀，写入 `Surface.RoutePrefixes`。
   - `HomeBlocks()`：若模块实现 `module.HomeContributor` 且 `man.HomeBlocks` 为空，自动由 `registerOne` 补齐。
3. **补齐 `GET /api/modules`**：
   - `Server.handleListModules` 优先读取 `App` 聚合后的完整 `Manifest`（含 `Capabilities`、`RequiresHost`、`Surface` 及运行态 `Enabled`/`State`），彻底解决当前 17/18 模块在 `/api/modules` 中 `capabilities` 为空的问题。

---

## 5. 前端声明规范与 `@workbench/sdk` / `@workbench/shell` 演进

### 5.1 扩展 `@workbench/sdk`

在 `packages/sdk/src/index.ts` 新增纯元数据声明接口：

```ts
export interface FrontendCapabilitySpec {
  id: string
  title: string
  description?: string
}

export interface FrontendConsumedCapability {
  id: string
  optional?: boolean
  /** 该能力面向前端注册还是后端 Broker，便于拓扑合并与文档分类 */
  layer?: 'frontend' | 'backend'
  degradation?: string
}

export interface FrontendSlotContributionSpec {
  id: string
  target: string
  kind: SlotKind
  title: string
  description?: string
}

export interface ModuleFrontendManifest {
  id: string
  /** 本模块通过 ctx.capabilities.provide 提供的前端能力 */
  provides?: FrontendCapabilitySpec[]
  /** 本模块通过 ctx.capabilities.call / isAvailable 消费的能力 */
  consumes?: FrontendConsumedCapability[]
  /** 本模块通过 ctx.slots.declareSlot 开放的槽位 */
  slots?: Omit<DeclaredSlotSpec, 'ownerId'>[]
  /** 本模块通过 ctx.slots.contribute* 挂载到其他模块槽位的贡献 */
  contributes?: FrontendSlotContributionSpec[]
  /** 本模块依赖的可选前端宿主服务（如 media / blobs / commands / search） */
  hostServices?: { name: 'media' | 'blobs' | 'commands' | 'search' | 'events'; optional?: boolean; note?: string }[]
}
```

并在 `WorkbenchModuleUI` 上追加可选字段：

```ts
export interface WorkbenchModuleUI {
  id: string
  title: string
  // ... 既有字段 ...
  manifest?: ModuleFrontendManifest
}
```

### 5.2 模块内文件分工与分包护栏

以 `modules/notes/web/src/` 为例，三个文件的边界完全清晰：

| 文件 | 角色 | 允许导入 | 加载时机 |
| --- | --- | --- | --- |
| `contract.ts` | 对外类型契约（供其他模块 `import type`） | 仅纯类型、无运行时代码 | 编译期擦除 |
| `manifest.ts` | 本模块前端声明 SSOT（提供/消费/槽位/贡献） | 仅 `@workbench/sdk` 类型、`./contract` 类型、其他模块 `contract` 的 `import type`（**严禁导入 React、组件、API 实现、重依赖**） | 随 `App.tsx` 轻量加载（每模块 < 1KB） |
| `setup.tsx` | 运行态装配，引用 `manifest.ts` 绑定 handler 与懒加载组件 | `manifest.ts` + `lazyComponent(...)` + 必要图标 | 模块启用时执行 |

`setup.tsx` 直接引用 `manifest.ts` 中的 `slots` / `provides` / `contributes` 元数据，确保 ID、标题、描述只写一处：

```ts
// modules/notes/web/src/manifest.ts
import type { ModuleFrontendManifest } from '@workbench/sdk'

export const notesManifest: ModuleFrontendManifest = {
  id: 'notes',
  provides: [
    { id: 'notes.pick_and_append.v1', title: '选择笔记并追加内容', description: '弹出笔记选择器并将 Markdown 追加到目标笔记或今日闪记' },
    { id: 'notes.open.v1', title: '打开指定笔记' },
  ],
  slots: [
    { id: 'notes.toolbar.actions', kind: 'action', title: '笔记编辑器工具栏操作', description: '...' },
    { id: 'notes.page.menu', kind: 'action', title: '笔记更多菜单', description: '...' },
    { id: 'notes.editor.slash', kind: 'slash-command', title: '笔记斜杠命令菜单', description: '...' },
    { id: 'notes.content.block', kind: 'block', title: '笔记内嵌区块', description: '...' },
    { id: 'notes.editor.selection', kind: 'selection-action', title: '笔记选区动作', description: '...' },
  ],
  contributes: [
    { id: 'notes.mermaid', target: 'codelab.diagram.renderers', kind: 'panel', title: 'Mermaid 图' },
  ],
  consumes: [
    { id: 'schedule.open_event_editor.v1', optional: true, layer: 'frontend', degradation: '隐藏内嵌日程编辑按钮' },
    // ...
  ],
}
```

### 5.3 前后端拓扑合并

`@workbench/shell` 的 `ShellBroker` 持有全部已注册 `WorkbenchModuleUI.manifest`，并提供 `getMergedModuleTopology(moduleId)`：
- **提供面** = 后端 `Manifest.Capabilities` + 后端 `ExtensionPoints` + 后端 `Emits` + 前端 `manifest.provides` + 前端 `manifest.slots`
- **依赖面** = 后端 `Manifest.Consumes` + 后端 `Subscribes` + 后端 `ContributesExtensions` + 后端 `RequiresHost` + 前端 `manifest.consumes` + 前端 `manifest.contributes`
- **停用影响（反向索引）** = 自动找出所有在 `Consumes` / `Subscribes` / `ContributesExtensions` / 前端 `consumes` / `contributes` 中引用了本模块能力、事件或槽位的其他已启用模块。

---

## 6. 双层架构门禁设计

### 6.1 静态门禁（CI / `go test` / Lint 必拦）

1. **后端拓扑与声明一致性校验（扩展 `workbench.App.ValidateTopology()`）**：
   - **必须声明 `Manifest()`**：所有注册到 `App` 的业务模块必须实现 `module.Describer`（立即补齐当前缺失的 `codelab` 与 `practice`）。
   - **提供端双向核对**：
     - 凡 `Broker.Provide` 注册的能力，必须存在于该模块 `Manifest.Capabilities` 中，且 spec 一致；
     - 凡 `Manifest.Capabilities` 声明的能力，必须在 `Register` 阶段完成 `Broker.Provide`（不允许僵尸声明）。
   - **消费端静态核对（Go AST 测试）**：
     - 在 `cmd/dashbord/declaration_gate_test.go`（或内核 `moduletest` 辅助）使用 `go/ast` 扫描每个 `modules/<x>/*.go`（非 `_test.go`）：
       - 所有 `*.Invoke(...)` / `broker.Invoke(...)` / `broker.Available(...)` 调用的能力 ID 必须在 `Manifest.Consumes` 中声明；
       - 所有 `bus.Publish(events.Event{Type: ...})`（模块自有事件）必须在 `Manifest.Emits` 中声明，所有 `bus.Subscribe(...)` 过滤的跨模块事件必须在 `Manifest.Subscribes` 中声明；
       - 所有 `h.AI()` / `h.Tokens()` / `h.ProxyResolver()` / `h.ObjectStore()` / `h.BlobChannel()` / `h.Capabilities().Available(...)` 调用必须在 `Manifest.RequiresHost` 中声明。
2. **前端静态门禁（扩展 `scripts/check-kernel-boundary.mjs`）**：
   - 新增检查段 `web_declarations`：
     - 有 `web/src/setup.tsx` 的业务模块必须存在 `web/src/manifest.ts`；
     - `web/src/manifest.ts` 禁止任何非 `import type` 的组件/业务导入（保障纯元数据、零重依赖）；
     - 扫描 `modules/<x>/web/src/**/*.{ts,tsx}` 中所有 `capabilities.provide(...)`、`capabilities.call(...)`、`capabilities.isAvailable(...)`、`slots.declareSlot(...)`、`slots.contribute*(...)`，核对每一项都已在 `manifest.ts` 对应字段中声明（无漏报、无僵尸声明）。
   - 跨模块导入规则不变：禁止其他模块导入 `@workbench-modules/<B>/manifest`，只允许 `import type ... from '@workbench-modules/<B>/contract'`。
3. **文档防漂移门禁**：
   - `node scripts/gen-module-docs.mjs --check` 接入 CI / `Makefile`：若任何 `modules/<x>/README.md` 的生成区块或 `docs/modules/OVERVIEW.md` 与当前代码声明不一致，直接报错失败。

### 6.2 运行态可切换严格模式（`StrictDeclarations`）

在 `workbench` 内核新增选项 `workbench.WithStrictDeclarations(mode DeclarationMode)`：
- `DeclarationOff`：不拦截（向后兼容旧宿主默认行为）。
- `DeclarationWarn`：**生产环境默认**，检测到未声明的跨模块/宿主调用时打印结构化告警日志并计数（不影响业务可用性）。
- `DeclarationEnforce`：**开发模式（`dev`）与集成测试默认**，直接返回 `ErrUndeclaredDependency` / 拒绝调用。

覆盖 4 个运行态拦截点：
1. **Go `Broker.Invoke`**：当 `caller.Kind == CallerBuiltin` 且 `callerID` 在 `App` 已注册时，检查 `capabilityID` 是否在 `callerID` 的 `Manifest.Consumes` 集合中。
2. **Go `host.Context` 包装**：`HostContext(moduleID)` 在访问 `AI()`、`Tokens()`、`ProxyResolver()`、`ObjectStore()`、`BlobChannel()`、`Capabilities().Available(cap)` 时核对 `Manifest.RequiresHost`（`Enforce` 模式下未声明则 `panic`/返回 nil 或 error；`Warn` 模式下记录告警并放行）。
3. **Go `events.Bus` 作用域包装**：`HostContext(moduleID).Bus()` 返回带 `moduleID` 的轻量视图，核对 `Publish` 的非内核事件是否在 `Emits` 中声明。
4. **前端 `@workbench/shell`**：创建 `WorkbenchModuleContext` 时传入 `strictDeclarations`（`import.meta.env.DEV` 或测试环境开启 `enforce`，生产默认 `warn`），在 `ctx.capabilities.provide`、`ctx.capabilities.call`、`ctx.slots.declareSlot`、`ctx.slots.contribute*` 处对照 `manifest` 校验。

---

## 7. 自动生成可读文档规范

### 7.1 单模块文档：`modules/<x>/README.md`（区块标记混合模式）

每个业务模块根目录生成 `modules/<x>/README.md`，结构如下：

```markdown
# 笔记（notes）

<!-- 这里允许人工补充模块职责、核心领域模型、设计约定，脚本不会覆盖 -->

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`notes` · **分组**：`knowledge` · **同步模块**：`notes`（默认开启，含 Blob）

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `notes.create.v1` | 从 Markdown 或 HTML 新建笔记 | write | public | ... |

### 前端能力与开放插槽（Frontend Capabilities & Slots）
...

### 发出的事件（Emits）
...

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 缺失降级说明 |
| --- | --- | --- | --- | --- |

### 订阅的事件（Subscribes） & 挂载的槽位贡献（Contributes）
...

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 是否可选 | 降级说明 |
| --- | --- | --- | --- |
| service | `ai` | 是 | 关闭 AI 图表生成功能 |
| service | `objstore` | 是 | 仅使用本地附件存储，禁用 S3 图床 |
| capability | `net.private` | 是 | 仅允许抓取公网地址，拦截内网 SSRF |

## 模块能力面（自动采集）
- **HTTP 路由前缀**：`/api/notes/*`（共 N 条）
- **首页块（HomeBlocks）**：`notes`
- **数据表**：主库 `notes`, `note_tags`, ... · 缓存库 `...`
<!-- END GENERATED:MODULE_MANIFEST -->
```

### 7.2 顶层全景拓扑：`docs/modules/OVERVIEW.md`

全文件自动生成，包含：
1. **全局模块能力面矩阵**（18 个模块 × 提供能力数 / 消费能力数 / 开放槽位数 / 宿主服务依赖 / 同步 / 首页块 / 链接到 `modules/<x>/README.md`）。
2. **Mermaid 跨模块依赖拓扑图**（区分必选实线与可选虚线，按能力/事件/插槽汇总边）。
3. **宿主服务依赖总表**（反查每个宿主服务 `ai`、`proxy`、`tokens`、`net.private`、`exec` 等分别被哪些模块依赖，方便裁剪轻量发行版）。

### 7.3 生成器实现方式

- 提供一个 Go 工具子命令（如 `go run ./cmd/modulemeta`）输出全部 18 个模块的完整后端聚合 JSON（含 `Manifest` + 自动采集的 `Surface`），避免用脆弱的正则解析 Go 源码；
- `scripts/gen-module-docs.mjs` 调用该工具获取后端 JSON，并直接解析各模块 `web/src/manifest.ts`（纯静态对象），合并后渲染 `modules/<x>/README.md` 与 `docs/modules/OVERVIEW.md`。
- 支持 `--check` 参数：在内存中渲染并与磁盘文件逐字节比对，不一致时输出 diff 路径并以非零状态码退出。

---

## 8. 运行态展示（`/api/modules` 与设置页「功能开关」）

1. **后端接口补齐**：
   - `GET /api/modules`：返回每个已注册模块的完整聚合 `Manifest`（含 `Capabilities`、`Consumes`、`Emits`、`Subscribes`、`ExtensionPoints`、`ContributesExtensions`、`RequiresHost`、`HomeBlocks`、`Surface`）。
   - `GET /api/broker/v1/topology`：保持现有结构不变，并确保 `capabilities` 与 `Manifest.Capabilities` 100% 一致。
2. **设置页 `FeaturesPane`（`@workbench/shell/src/settings/FeaturesPane.tsx`）增强**：
   - **行内摘要与可展开详情**：每个功能模块行下方/展开区展示精简徽章与分组列表：
     - 「提供」：后端/前端能力数、开放插槽数、首页块
     - 「依赖」：消费的兄弟模块（带启用/未启用状态点）、所需宿主服务（例如 `AI`、`代理`、`内网访问`，带已就绪/未配置提示）
   - **停用影响自动提示**：升级现有的 `requestDisable(f)` 确认弹窗——除静态 `f.affects` 外，**自动合并运行时反向拓扑中依赖该模块的已启用兄弟模块与受影响能力/插槽**（例如停用「笔记」时自动列出：「阅读：引用到笔记、斜杠菜单」、「收藏：笔记内嵌卡片引用」等受影响项，且标明均为可选降级、数据无损保留）。

---

## 9. 全量 18 个业务模块现状与分阶段实施计划

### 9.1 18 个业务模块基线清单

| 模块 | 当前 `Manifest()` | 当前宿主依赖（实测） | 同步 | 首页块 | 前端 `web/src` | 迁移重点 |
| --- | --- | --- | --- | --- | --- | --- |
| `notes` | 有（缺 Capabilities/Slots） | `ai`, `objstore`, `net.private` | ✓ | ✓ | ✓ | **Phase 2 试点** |
| `rss` | 有（缺 Capabilities） | `ai`, `ai.asr`, `tokens`, `proxy`, `net.private` | ✓ | ✓ | ✓ | **Phase 2 试点** |
| `schedule` | 有（最完整） | `ai` | ✓ | ✓ | ✓ | 拆 `manifest.go` + 补 `RequiresHost` + 前端 `manifest.ts` |
| `projects` | 有（缺 Capabilities） | `ai`, `proxy` | ✓ | ✓ | ✓ | 拆 `manifest.go` + 补前端 `manifest.ts` |
| `collect` | 有（缺 Capabilities） | `ai`, `blob_channel`, `net.private` | ✓ | ✓ | ✓ | 拆 `manifest.go` + 补前端 `manifest.ts` |
| `assets` | 有（缺 Capabilities） | `ai` | ✓ | ✓ | ✓ | 拆 `manifest.go` + 补前端 `manifest.ts` |
| `market` | 有（缺 Capabilities） | `ai`, `proxy` | ✓ | ✓ | ✓ | 拆 `manifest.go` + 补前端 `manifest.ts` |
| `warnings` | 有（缺 Capabilities） | 无 | ✓ | ✓ | ✓ | 拆 `manifest.go` + 补前端 `manifest.ts` |
| `codelab` | **缺失** | `ai` | ✓ | ✓ | ✓ | **新建 `manifest.go`** + 前端 `manifest.ts` |
| `practice` | **缺失** | `ai` | ✓ | ✓ | ✓ | **新建 `manifest.go`** + 前端 `manifest.ts` |
| `hot` | 有（缺 Capabilities） | `ai`, `proxy` | ✓ | ✓ | ✓ | 拆 `manifest.go` + 补前端 `manifest.ts` |
| `github` | 有（缺 Capabilities） | `ai` | ✓ | ✓ | ✓ | 拆 `manifest.go` + 补前端 `manifest.ts` |
| `deploy` | 有（在 `summary.go`） | 无 | - | ✓ | ✓ | 移至 `manifest.go` + 补前端 `manifest.ts` |
| `localsvc` | 有（在 `summary.go`） | `exec` | - | ✓ | ✓ | 移至 `manifest.go` + 补前端 `manifest.ts` |
| `frp` | 有（缺 Capabilities） | 无 | ✓ | ✓ | ✓ | 拆 `manifest.go` + 补前端 `manifest.ts` |
| `devtools` | 有（缺 Capabilities） | `proxy`, `net.private` | - | ✓ | ✓ | 拆 `manifest.go` + 补前端 `manifest.ts` |
| `books` | 有（缺 Capabilities） | `ai`, `blob_channel`, `net.private` | ✓ | ✓ | 无（复用 `rss`） | 拆 `manifest.go`（纯后端） |
| `push` | 有（缺 Capabilities） | 无 | - | - | 无 | 拆 `manifest.go`（纯后端） |

> 注：`modules/hostkit` 为跨模块共享基础设施库（非 `module.Module`），单独在 `modules/hostkit/README.md` 注明定位，不纳入业务模块列表。

### 9.2 分阶段实施路线

#### Phase 1：内核原语与工具链（`workbench` + `dashbord` 基础设施）
- [ ] `workbench` Go：`module.Manifest` 新增 `RequiresHost` / `ContributesExtensions` / `Surface`；`Manifest.MustCapability` 辅助；`registerOne` 先读 Manifest 再 Register + 自动采集 `Surface`；`handleListModules` 返回完整聚合 Manifest；`ValidateTopology()` 双向校验 `Capabilities` 与 `Broker.Provide`。
- [ ] `workbench` Go：实现 `WithStrictDeclarations(Off | Warn | Enforce)`，覆盖 `Broker.Invoke`、`HostContext` 可选服务与能力门控、`Bus.Publish`。
- [ ] `workbench` 前端：`@workbench/sdk` 新增 `ModuleFrontendManifest` 与 `WorkbenchModuleUI.manifest`；`@workbench/shell` 实现前后端拓扑合并与前端严格模式校验；升级 `FeaturesPane` 展示提供/依赖摘要与动态停用影响提示。
- [ ] `dashbord` 工具链：新增 `cmd/modulemeta`（导出聚合后端 Manifest JSON）与 `scripts/gen-module-docs.mjs`（支持 `--check` 区块标记生成）；在 `scripts/check-kernel-boundary.mjs` 增加 `web_declarations` 检查；新增 Go AST 声明一致性测试框架（初期支持白名单按阶段收缩）。

#### Phase 2：端到端标杆试点（`notes` + `rss`）
- [ ] 为 `notes`、`rss` 建立 `manifest.go` 与 `web/src/manifest.ts`，重构 `capabilities.go` 与 `setup.tsx` 直接引用声明（零重复）。
- [ ] 在 `web/src/App.tsx` 接入 `notesManifest`、`rssManifest`，验证打包分包体积无回退。
- [ ] 运行严格模式测试（`DeclarationEnforce`）与 `scripts/gen-module-docs.mjs`，生成 `modules/notes/README.md`、`modules/rss/README.md` 与初版 `docs/modules/OVERVIEW.md`。
- [ ] 人工验证设置页「功能开关」中「笔记」与「阅读」的摘要展示及停用影响弹窗。

#### Phase 3：其余 16 个业务模块分批迁移
- **Batch 3A（核心生产力 & 知识域）**：`schedule`、`projects`、`collect`、`assets`、`books`、`push`
- **Batch 3B（资讯 & 学习域）**：`market`、`warnings`、`codelab`（补全缺失 Manifest）、`practice`（补全缺失 Manifest）、`hot`、`github`
- **Batch 3C（运维 & 工具域）**：`deploy`、`localsvc`、`frp`、`devtools`
- 每批完成即刻收紧 Go AST 门禁与 `check-kernel-boundary.mjs` 白名单，同步刷新各模块 `README.md` 与 `docs/modules/OVERVIEW.md`。

#### Phase 4：门禁锁定与收官验证
- [ ] 锁定 Go AST 门禁与 `web_declarations` 门禁白名单为零（任何新增未声明调用 CI 必挂）。
- [ ] 全量回归：`go test ./...`（含 `TestFrontend`、`TestModuleMigrationsMatchFlagshipSchema`、`TestSyncCatalogMatchesPreRegistrySnapshot`、`ValidateTopology`）、`node scripts/check-kernel-boundary.mjs`、`node scripts/gen-module-docs.mjs --check`、前端 `tsc` + `vite build`。
- [ ] （可选跟进）为 `internal/weekly`、`internal/trending`、`internal/connector` 等宿主内嵌模块按需补充 `RequiresHost`。

---

## 10. `AGENTS.md` 强制规则核查

1. **多端同步（`AGENTS.md` §1）**：**明确排除（不同步）**。本次所有新增声明均为编译期/代码级元数据与运行态只读拓扑视图，不新增任何 SQLite 业务表、不改 `app_settings`、不改任何同步模块的 `entityID` 或 payload 格式；`SyncMeta()` 仅被自动采集为只读文档与 `/api/modules` 展示。
2. **首页组件（`AGENTS.md` §2）**：不新增或修改任何首页块 ID；`HomeBlocks()` 仍保持既有前后端登记规则，仅由自动采集并入文档与 Manifest 展示。
3. **数据库迁移（`AGENTS.md` §3）**：不涉及任何表结构变更，`Migrations()` 仅被只读解析表名用于文档与 `Surface` 展示。
