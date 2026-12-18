# Dashbord 通用宿主框架与模块能力总线架构设计方案

## 1. 背景、演进目标与安全边界

### 1.1 现状诊断：为什么需要从「单体面板 + 边缘插件」走向「通用宿主框架」？

Dashbord 目前已成长为涵盖运维、效率、信息与学习的综合个人工作台，仓库内部在持续迭代中自然演化出了 **四套模块机制并存** 的格局：

1. **第一方内置模块（Builtin Modules，约 17 个）**：`projects`、`deploy`、`localsvc`、`frp`、`schedule`、`notes`、`collect`、`assets`、`rss`、`books`、`github`、`market`、`hot`、`practice`、`codelab`、`devtools`、`warnings`，全部在 `cmd/dashbord/main.go`、`internal/store/`（60+ 文件共享同一个 `Store` 与 `dashbord.db`）及 `web/src/shell/builtinModules.ts` 中硬编码装配。
2. **静态内置外部工具（Static Connectors）**：`proxyd`、`tailscale`（位于 `internal/integrations/` 与 `web/src/modules/registry.ts`）。
3. **纯前端 ESM 插件（Frontend Plugins）**：`internal/plugins` 与 `web/src/plugins/runtime.ts`，已落地 `manifest.json`、Shadow DOM 样式隔离、`plugin_kv` 多端同步与 `contributes`（页面、首页小组件、右侧常驻 Dock、笔记引用）。
4. **动态外部连接器（Dynamic External Connectors）**：`internal/extconn`，支持外部独立运行进程通过 `/.well-known/dashbord-connector.json` 注入 ESM 或沙箱 `iframe` 界面，由宿主代发 API、注入凭据并管理 systemd / launchd 服务绑定。

随着接入模块与独立应用（如复杂画布类应用 `qiaomu-cover-design`、外部 Web 工具 `live-board`）增多，现有架构暴露出 **6 处明显的结构性瓶颈**：

* **瓶颈 1：跨模块依赖靠 `main.go` 手工胶水硬连，无法动态扩展**
  `cmd/dashbord/main.go` 充当了全局装配工（如 `notesMod.Calendar = noteCalendar{scheduleMod}`、`notesMod.Market = noteMarket{marketMod}`、`notesMod.Collect = collectMod`、`booksMod.ClientFor = rssMod.ClientFor`、`frpMod.EnsureCaddy = deployMod.EnsureCaddy`）。第三方模块既无法向其他模块安全输出数据能力，也无法向内置模块（除笔记引用和日历外部项这几个特例）动态注入扩展点。
* **瓶颈 2：首页（工作台）布局存在前后端双写硬编码陷阱**
  内置首页块必须在 `web/src/workbench/HomeModule.tsx` 和 `cmd/dashbord/main.go` 的 `defaultHomeOrder` / `defaultBlockFeature` 双端同步登记，漏登记的块 ID 会在保存布局时被 `workspace.Merge()` 静默丢弃（见 `AGENTS.md` §2）。
* **瓶颈 3：全局播放器等公共壳层能力与具体业务模块强耦合**
  `web/src/shell/audio.tsx` 的 `AudioTrack` 硬编码了 `articleId`、`feedTitle`，并直接 `import { openArticle } from '../modules/rss/api'`；`web/src/shell/mediaBus.ts` 的 `MediaOwner` 写死为 `'audio' | 'video' | 'listen'`。其他模块或插件（如白噪音、本地有声书、自定义播客/音乐应用）既不能复用宿主播放器，也无法参与全局音频焦点仲裁或混音。
* **瓶颈 4：存储与多端同步能力呈“断层两极化”**
  内置模块直接读写单体 SQLite 并手写复杂的 Go `syncer.Adapter`；而前端插件仅有扁平 `plugin_kv`（同步单键限 `256 KB`、总量 `10 MB`），导致复杂应用被迫自建浏览器 `IndexedDB`（无法进入 Dashbord 的 R2 多端同步与整机备份）；外部连接器（`extconn`）则只同步“登记信息”，自身业务数据完全脱离宿主备份体系。
* **瓶颈 5：`iframe` 模式外部连接器沦为“无桥接孤岛”**
  `extconn` 的 `iframe` 模式移除了 `allow-same-origin`，虽保证了安全隔离，但嵌入应用完全拿不到宿主上下文——无法感知深浅色主题切换、无法调用宿主播放器与通知中心、也无法参与跨模块联动。
* **瓶颈 6：全量立即激活与设置入口分散**
  `startPluginRuntime()` 在面板解锁后对所有启用插件立即并行 `import()` 并执行 `activate()`，模块规模扩大后首屏解析与常驻内存开销线性膨胀；同时面板设置、内置模块设置与扩展中心设置分散在不同弹窗中。

---

### 1.2 核心演进目标：「一核三态 + 双向能力总线」

本方案旨在**不破坏现有单二进制零依赖体验**、**100% 向下兼容 `manifest_version: 1` 插件与连接器**的前提下，将 Dashbord 演进为通用的应用宿主框架：

1. **主 Dashbord 收敛为纯粹的「工作台微内核宿主（Workbench Host Kernel）」**
   主框架不再硬编码具体业务模块，专职定义并托管 **6 大标准底座**：
   * **整体壳层与多端自适应布局**（左栏 Rail、二级导航、顶栏面包屑、右侧常驻 Dock、⌘K 全局命令、窄屏与移动端降级壳层）；
   * **声明式首页组件引擎**（统一网格编排、四格状态摘要卡、组件级跨端布局记忆）；
   * **统一视觉与宿主交互契约**（Design Token 主题穿透、原子样式集、宿主级顶层确认框/抽屉/提示委托服务）；
   * **统一设置中心**（Schema 驱动表单自动渲染 + 模块自定义设置面板插槽 + 连接器远端配置映射）；
   * **全局多轨媒体中心**（主内容独占轨 `main`、环境背景混音轨 `ambient`、瞬态音效轨 `sfx`、系统 `MediaSession` 与流式鉴权代理）；
   * **分层数据存储与多端同步引擎**（KV 存储 + 通用结构化同步集合 `module_records` + Blob 对象同步 + 外部连接器标准同步协议）。
2. **模块注册对等化（一核三态）**
   无论模块物理形态是 **编译期内置模块（Builtin）**、**纯前端扩展包（ESM Plugin）** 还是 **独立进程应用（External Connector：ESM / Iframe）**，逻辑上均作为对等公民通过统一的 `Manifest v2` 协议向宿主注册，并支持基于 `activation_events` 的按需懒激活。
3. **受控的跨模块双向互通（Capability & Slot Broker）**
   * **向外开放能力（`provides.capabilities`）**：模块可声明自己对外暴露的数据查询或业务动作，经由宿主 Broker 进行路由、超时保护、离线降级与权限审计；
   * **向外开放插槽（`provides.slots`）与注入功能（`contributes.slots`）**：模块可声明结构化扩展点（工具栏动作、数据源提供者、侧栏检查器卡片、富文本嵌入块），允许其他模块在不破坏宿主视觉统一与安全边界的前提下注入功能。

### 1.3 非目标与安全红线

* **不破坏单二进制开箱即用**：第一方核心模块完成接口解耦（“狗粮化”）后，编译期仍默认打包进 `./bin/dashbord` 单文件，不拆分为零散微服务。
* **严防「越权代理（Confused Deputy）」**：任何模块开放的能力绝不能成为绕过宿主权限与运行画像（`DASHBORD_PROFILE=server`、`DASHBORD_ALLOW_EXEC`）的后门；Broker 必须同时校验**调用方授权（Caller Grant）**与**宿主环境门控（Host Capability Gate）**。
* **不开放无约束的任意跨模块 DOM 篡改**：跨模块功能注入优先走结构化数据/动作契约；确需挂载自定义 UI 的插槽必须限制在固定容器内，默认包裹 `Shadow DOM`、尺寸边界与错误降级卡。

---

## 2. 总体架构拓扑

```text
┌─────────────────────────────────────────────────────────────────────────────────────┐
│                          Dashbord Workbench Host Kernel                             │
│                                                                                     │
│  ┌──────────────┐ ┌──────────────┐ ┌──────────────┐ ┌──────────────┐ ┌────────────┐ │
│  │ Shell Layout │ │ Home Engine  │ │ Design & UI  │ │   Unified    │ │   Global   │ │
│  │ Rail / Nav / │ │ Declarative  │ │ CSS Tokens + │ │   Settings   │ │   Media    │ │
│  │ Dock / ⌘K /  │ │ Summary &    │ │ db-* + Host  │ │ Schema Form  │ │ main/amb/  │ │
│  │ Mobile Shell │ │ Grid Layout  │ │ Modal/Drawer │ │ + Custom Tab │ │ sfx Tracks │ │
│  └──────┬───────┘ └──────┬───────┘ └──────┬───────┘ └──────┬───────┘ └─────┬──────┘ │
│         └────────────────┴────────────────┼────────────────┴───────────────┘        │
│                                           ▼                                         │
│  ┌────────────────────────────────────────────────────────────────────────────────┐ │
│  │                Capability & Slot Broker (消息中介 + 双因子权限审计)               │ │
│  │  • Activation Scheduler (按需懒激活: onPage / onWidget / onCapability / onSlot) │ │
│  │  • Capability Router    (ctx.capabilities.provide / call + 超时与离线优雅降级)   │ │
│  │  • Typed Slot Registry  (Action Slots / Data-Source Slots / Sandboxed Cards)   │ │
│  └────────────────────────────────────────┬───────────────────────────────────────┘ │
│                                           ▼                                         │
│  ┌────────────────────────────────────────────────────────────────────────────────┐ │
│  │             Layered Storage & Multi-Device Sync Engine (internal/syncer)       │ │
│  │  • Tier 0: Builtin SQLite Tables + Native Go Sync Adapters                     │ │
│  │  • Tier 1: Isolated KV Store (plugin_kv: sync ≤ 256KB, local_only ≤ 4MB)       │ │
│  │  • Tier 2: Structured Sync Collections (module_records + JSON1/FTS5 + Blobs)   │ │
│  │  • Tier 3: External Connector Sync Protocol (/dashbord-sync/v1/export & apply) │ │
│  └────────────────────────────────────────┬───────────────────────────────────────┘ │
└───────────────────────────────────────────┼─────────────────────────────────────────┘
                                            │ 统一 Manifest v2 注册契约
        ┌───────────────────────────────────┼───────────────────────────────────┐
        ▼                                   ▼                                   ▼
┌───────────────────────┐   ┌───────────────────────────────┐   ┌───────────────────────────────┐
│ 形态 A: 编译期内置模块  │   │   形态 B: 纯前端 ESM 插件包     │   │  形态 C: 独立进程外部连接器     │
│ (Builtin Modules)     │   │   (Frontend Plugins .zip/git) │   │  (External Connectors)        │
│ • Go + React 分包编译  │   │ • 托管于 ~/.dashbord/plugins/ │   │ • 独立进程 (本地/NAS/Docker)   │
│ • 禁止跨模块直接持指针 │   │ • 默认 Shadow DOM 隔离挂载     │   │ • 模式 1: 同源代理 ESM 注入    │
│ • 通过 Broker 互通能力 │   │ • 使用 KV / Collection 同步   │   │ • 模式 2: 沙箱 Iframe +        │
│   (notes/rss/deploy…) │   │   (pomodoro / cover-design…)  │   │   postMessage Embed Bridge    │
└───────────────────────┘   └───────────────────────────────┘   └───────────────────────────────┘
```

---

## 3. 统一模块清单协议（`Manifest v2`）与按需激活

### 3.1 `manifest.json` v2 完整结构示例

`manifest_version: 2` 在完全保留 v1 字段的基础上，新增 **`activation_events`**（懒加载时机）、**`provides`**（对外开放的能力与插槽）、**`consumes`**（消费的外部能力）以及扩展的 **`contributes`**（向宿主及其他模块插槽注入功能）。`manifest_version: 1` 的包在加载时自动按 `activation_events: ["onStartupFinished"]` 兼容处理。

```json
{
  "manifest_version": 2,
  "id": "podcast-studio",
  "name": "播客工作台",
  "version": "1.0.0",
  "min_host_version": "0.5.0",
  "entry": "index.js",
  "style": "style.css",
  "icon": "headphones",
  "shadow_dom": true,

  "activation_events": [
    "onPage:podcast-studio",
    "onWidget:recent-episodes",
    "onCapability:podcast-studio.transcribe.v1",
    "onSlot:notes.editor.slash"
  ],

  "permissions": [
    "storage",
    "collections",
    "media:main",
    "notify",
    "ai:invoke",
    "cap:notes.append.v1"
  ],

  "host_permissions": [
    "https://*.podcastcdn.example.com/*"
  ],

  "collections": [
    {
      "name": "episodes",
      "sync": "portable",
      "indexed_fields": {
        "str_1": "feed_id",
        "str_2": "status",
        "num_1": "published_at"
      },
      "fts_fields": ["title", "shownotes"]
    }
  ],

  "provides": {
    "capabilities": [
      {
        "id": "podcast-studio.transcribe.v1",
        "title": "提取单集时间轴逐字稿",
        "effect": "read",
        "visibility": "public",
        "permission_label": "读取播客单集信息与逐字稿"
      }
    ],
    "slots": [
      {
        "id": "podcast-studio.episode.actions",
        "title": "单集详情页操作栏",
        "kind": "action",
        "description": "在播客单集标题栏右侧注入快捷操作（如导出到外部知识库）"
      }
    ]
  },

  "consumes": {
    "capabilities": [
      { "id": "notes.append.v1", "optional": true }
    ]
  },

  "settings_schema": [
    {
      "key": "default_speed",
      "type": "select",
      "label": "默认播放倍速",
      "default": "1.25",
      "options": [
        { "value": "1", "label": "1.0x" },
        { "value": "1.25", "label": "1.25x" },
        { "value": "1.5", "label": "1.5x" }
      ]
    }
  ],

  "contributes": {
    "page": {
      "title": "播客",
      "icon": "headphones",
      "sub": "订阅收听与逐字稿整理",
      "group": "信息"
    },
    "widgets": [
      {
        "id": "recent-episodes",
        "title": "待听单集",
        "default_span": 6,
        "allow_side": true,
        "priority": 45
      }
    ],
    "slots": [
      {
        "target": "notes.editor.slash",
        "id": "insert-episode-quote",
        "label": "插入播客时间戳摘录",
        "icon": "headphones"
      }
    ]
  }
}
```

### 3.2 按需懒激活（Activation Events）机制

为解决模块增多后的首屏加载瓶颈，宿主将模块生命周期拆分为 **「注册态（Registered，仅解析 JSON 清单）」** 与 **「激活态（Activated，加载并执行 JS 入口）」**：

1. **启动期零 JS 开销**：面板解锁后，`GET /api/modules/registry` 一次性返回所有已启用内置模块、插件和连接器的静态 `Manifest`。宿主仅凭静态清单即可渲染左侧 Rail 图标、设置中心表单、⌘K 静态入口以及笔记 `/` 菜单候选项，**无需执行模块 JS**。
2. **事件触发激活**：
   * `onPage:<id>`：用户切换到 `#<id>` 路由时激活；
   * `onWidget:<widget_id>`：工作台首页进入视口且该 Widget 未被用户隐藏时激活；
   * `onRightDock`：用户展开右侧常驻面板（或 `persistent: true` 且上次处于开启态）时激活；
   * `onCommand:<cmd_id>`：用户在 ⌘K 选中该模块声明的命令时先激活再回调；
   * `onCapability:<cap_id>`：其他模块首次调用 `ctx.capabilities.call('<cap_id>')` 时由 Broker 自动唤醒目标模块；
   * `onSlot:<slot_id>`：宿主或目标模块渲染指定扩展槽（如打开笔记编辑器触发 `onSlot:notes.editor.slash`）时按需激活贡献者；
   * `onStartupFinished`：首屏空闲后（`requestIdleCallback`）后台激活，仅用于确需常驻轮询或定时器的轻模块。

---

## 4. 双向能力总线（Capability & Slot Broker）设计

### 4.1 能力输出与调用（Provides / Consumes Capabilities）

模块之间严禁直接持有对方的 JS 实例或 Go 结构体指针，一切跨模块数据读取与动作触发统一经过 **Capability Broker**。

#### 4.1.1 命名与版本契约
* 能力 ID 必须以提供方模块 ID 为命名空间前缀，并带主版本号后缀：`<module_id>.<domain_action>.v<N>`（正则：`^[a-z0-9-]+\.[a-z0-9_.]+\.v[1-9][0-9]*$`），例如 `notes.append.v1`、`market.quote.v1`、`schedule.upsert_external.v1`、`deploy.ensure_caddy.v1`。
* 当提供方需要做不兼容的参数调整时，新增 `.v2` 并保留 `.v1` 兼容适配器，避免破坏既有接入模块。

#### 4.1.2 前端与后端 SDK 接口

```ts
export interface CapabilityCallOptions {
  /** 单次跨模块调用超时（毫秒，默认 5000，上限 30000） */
  timeoutMs?: number
  signal?: AbortSignal
}

export interface CapabilityError extends Error {
  /**
   * ERR_CAPABILITY_UNAVAILABLE: 提供方未安装、已在当前设备停用或连接器离线
   * ERR_CAPABILITY_DENIED:      调用方缺少 cap:<id> 权限或当前运行画像禁止该能力
   * ERR_CAPABILITY_TIMEOUT:     提供方处理超时
   * ERR_CAPABILITY_BAD_INPUT:   请求参数不符合契约
   * ERR_CAPABILITY_INTERNAL:    提供方执行抛错
   */
  code:
    | 'ERR_CAPABILITY_UNAVAILABLE'
    | 'ERR_CAPABILITY_DENIED'
    | 'ERR_CAPABILITY_TIMEOUT'
    | 'ERR_CAPABILITY_BAD_INPUT'
    | 'ERR_CAPABILITY_INTERNAL'
}

export interface CapabilityBrokerApi {
  /** 注册本模块在 manifest.provides.capabilities 中声明的能力处理器 */
  provide<Req = unknown, Res = unknown>(
    capabilityId: string,
    handler: (input: Req, meta: { callerId: string; signal: AbortSignal }) => Promise<Res> | Res,
  ): CleanupFn

  /** 查询某个能力当前是否可用（提供方已安装、已启用且连接器在线） */
  isAvailable(capabilityId: string): boolean

  /** 监听能力可用性变化（用户开关功能模块、安装卸载插件、连接器上下线时实时触发） */
  onAvailabilityChange(capabilityId: string, cb: (available: boolean) => void): CleanupFn

  /** 调用其他模块开放的能力；若提供方尚未激活但满足 onCapability，宿主自动先激活再派发 */
  call<Req = unknown, Res = unknown>(
    capabilityId: string,
    input: Req,
    opts?: CapabilityCallOptions,
  ): Promise<Res>
}
```

#### 4.1.3 Go 后端进程内与跨连接器 Broker（`internal/broker`）
对于内置模块（如 `notes`、`market`、`schedule`、`deploy`）及外部连接器后端提供的能力，在 Go 侧建立统一的 `broker.Registry`：
* **内置模块解耦示例**：`frpMod` 不再直接引用 `deployMod.EnsureCaddy`，而是调用 `broker.Call(ctx, "frp", "deploy.ensure_caddy.v1", req)`；当用户在某台设备上关闭 `projects/deploy` 模块时，Broker 标准返回 `module.ErrModuleDisabled`，`frpMod` 据此提示「需先启用项目部署模块」而不会空指针崩溃。
* **前端跨模块路由**：前端模块调用内置后端或外部连接器能力时，统一请求 `POST /api/module-broker/v1/call`（携带 `X-Dashbord-Caller: <module_id>`，对于插件/连接器由其专属 `/api/plugin-host/v1/{id}/call` 注入可信 `callerId`，防止前端伪造调用方身份）。
* **防死锁环路检测**：Broker 在调用上下文透传调用链栈 `callChain: ["notes", "collect"]`（最大深度 `4`），一旦检测到 `A -> B -> A` 同步重入环路，立即拒绝并返回 `ERR_CAPABILITY_CYCLE`。

---

### 4.2 防「越权代理（Confused Deputy）」双因子权限模型

当模块自己标记对外开放能力时，必须防止低权限模块借由高权限模块越权操作。Broker 在每次 `call` 时强制执行 **四重门控校验**：

```text
Allowed(Caller, Provider, Capability) =
  1. ModuleActive(Caller) && ModuleActive(Provider)
  2. VisibilityCheck(Caller.Kind, Capability.Visibility)
  3. CallerHasGrant(Caller, "cap:" + Capability.ID)
  4. HostGateCheck(Capability.Effect, Capability.RequiredHostCap)
```

1. **可见性分级（`visibility`）**：
   * `"public"`：允许任意已获用户授权 `cap:<id>` 的内置模块、前端插件、外部连接器调用（如 `notes.append.v1`、`market.quote.v1`、`schedule.upsert_external.v1`）。
   * `"builtin_only"`：仅限编译期内置模块之间调用（如 `deploy.ensure_caddy.v1`、`localsvc.control.v1`），**前端插件与外部连接器在安装阶段即拒绝申请该权限**，坚守运维与底层系统红线。
2. **显式授权审计**：
   插件或连接器若要消费 `notes.append.v1`，必须在 `permissions` 中声明 `"cap:notes.append.v1"`（向下兼容旧写法的 `"notes:write"` 自动映射为对应 `cap:*` 集合）。安装与升级扩容时，权限确认弹窗会明确展示提供方声明的 `permission_label`（如「允许向笔记追加内容（由『笔记』模块提供）」），用户可以随时单项撤回。
3. **宿主运行画像穿透门控（`RequiredHostCap`）**：
   若某能力底层涉及本机能力（如 `features.CapFileBrowser`、`features.CapPrivateNet`），即使调用方拥有 `cap:*` 授权，在 `DASHBORD_PROFILE=server` 且未开启 `DASHBORD_ALLOW_EXEC=1` 时，Broker 依然在网关层直接拦截。

---

### 4.3 受控功能注入（Typed Slots — 两级插槽机制）

为同时满足「允许其他模块注入功能」与「严守 **DESIGN.md** 视觉统一和交互稳定性」，插槽（Slots）严格划分为两个等级，**禁止开放无边界的任意 DOM 篡改**：

#### Level 1：结构化动作与数据源插槽（Action & Data-Source Slots，推荐优先使用）
目标模块在界面特定位置预留语义插槽，注入方**只提供元数据与处理函数，不渲染 DOM**，所有按钮、菜单项、列表行均由目标模块使用 `web/src/ui/kit.tsx` 原生组件统一渲染：

| 插槽类型 (`kind`) | 典型插槽 ID 示例 | 注入方注册内容 | 渲染与交互控制权 |
| :--- | :--- | :--- | :--- |
| `action` | `notes.toolbar.actions`<br>`rss.article.actions`<br>`collect.item.menu` | `{ label, icon, when?, run(ctxPayload) }` | 目标模块按 **DESIGN.md** §4.2 行内操作规则渲染（超量自动收进 `RowMenu`），天然杜绝样式割裂。 |
| `slash-command` | `notes.editor.slash` | `{ label, icon, keywords?, execute(editorCtx) }` | 接入 Tiptap `/` 斜杠菜单，返回标准 Markdown 或受控引用块。 |
| `data-source` | `schedule.external_sources`<br>`search.global_providers` | `{ query(rangeOrKeyword) => Item[] }` | 宿主/日程模块并发拉取（3 秒超时隔离），单个源超时或报错不影响主视图。 |

#### Level 2：受控沙箱卡片插槽（Sandboxed View Slots）
仅在目标模块明确划定的独立卡片区域开放自定义视图挂载（`mount({ container, theme, data }) => cleanup`）：
* **允许位置**：工作台首页组件（`home.widgets`）、右侧常驻面板（`shell.right_dock`）、笔记块级卡片（`notes.block_embed`，强制保留 `16 KB` `NoteSnapshotPayload` 静态快照降级）、实体详情侧栏检查器（`<module>.inspector.cards`）。
* **宿主硬约束**：
  1. 默认创建独立 `ShadowRoot` 并自动注入语义化设计变量；
  2. 外层统一包裹 React `PluginErrorBoundary`（崩溃时仅该卡片降级为灰底重试卡）与 CSS `contain: layout paint`；
  3. 弹窗、确认框、全局抽屉一律通过宿主委托 `ctx.ui.*` 打开到顶层 `<body>`，严禁在局部插槽 Shadow DOM 内自建全屏遮罩（防止被父级 `overflow: hidden` 裁切或破坏 `Esc` 关闭栈）。

---

## 5. 六大宿主公共底座的去耦合改造设计

### 5.1 全局多轨播放器底座（`web/src/shell/media/`）

将现有 `web/src/shell/audio.tsx`、`video.tsx` 与 `mediaBus.ts` 重构为完全业务无关的 **`MediaService`**，并对所有内置模块、插件和连接器统一开放 `ctx.media`：

1. **剥离 RSS 强耦合**：
   删除 `audio.tsx` 中对 `../modules/rss/api` 的直接导入与 `articleId` / `feedTitle` 字段，升级为通用曲目结构：
   ```ts
   export interface MediaTrack {
     /** 全局唯一曲目键，格式自动归一为 "<moduleId>:<trackId>" */
     id: string
     src: string
     title: string
     subtitle?: string
     artist?: string
     artwork?: string
     /** 点击播放器「回到来源」时跳转的宿主路由，如 { module: 'rss', tab: 'all', ref: '123' } */
     sourceRoute?: { module: string; tab?: string; ref?: string }
     /** 是否记忆断点续播进度（播客/有声书为 true，直播流/白噪音为 false） */
     rememberPosition?: boolean
   }
   ```
2. **三通道协同模型（替代原有的单点硬互斥）**：
   * **`main` 通道（主内容独占轨，需 `media:main` 权限）**：用于播客、有声书、课程音视频、音乐。同一时刻仅一个 `main` 源播放（新源自动暂停旧源），独占底部/右下角播放器 Dock、全局 ⌘K 媒体命令与操作系统 `navigator.mediaSession`（硬件媒体键、AirPods 控制）。
   * **`ambient` 通道（环境背景混音轨，需 `media:ambient` 权限）**：用于白噪音、专注背景音（如 `pomodoro-player`）。允许与 `main` 通道同时发声，并提供可选 `autoDuck: true`（当 `main` 通道或 TTS 朗读播放时，环境轨音量自动平滑降至 `30%`，暂停后恢复）。
   * **`sfx` 通道（瞬态提示音轨，基础可用）**：用于番茄钟到点提示音、任务完成音效（单次时长限制 `≤ 10s`），不打断 `main` 通道，不改写 `MediaSession`。
3. **多标签页防叠音与私有流代理**：
   宿主播放器内部结合 `BroadcastChannel`：当标签页 B 启动 `main` 播放时，标签页 A 的 `main` 自动暂停；外部连接器（`extconn`）提供的私有音频流可直接传入 `ctx.connector.mediaUrl('audio/123.mp3')`（走同源会话鉴权流式反代，支持 HTTP `Range` 拖动寻址，不暴露上游凭据）。

---

### 5.2 声明式首页组件引擎（彻底根治双端手工登记）

改造 `internal/module/module.go`、`internal/workspace/workspace.go` 与 `web/src/workbench/HomeModule.tsx`：

1. **单一事实来源（Single Source of Truth）**：
   在 Go `module.Module` 可选接口新增 `HomeContributor`：
   ```go
   type HomeBlockSpec struct {
       ID          string `json:"id"`           // 如 "today-focus", "market-cn", "books-reading"
       Title       string `json:"title"`
       FeatureID   string `json:"feature_id"`   // 归属功能开关（留空默认等于模块自身 ID）
       Priority    int    `json:"priority"`     // 默认排序权重（越小越靠前，替代 defaultHomeOrder）
       DefaultSpan int    `json:"default_span"` // 3 | 4 | 6 | 8 | 12
       DefaultSide bool   `json:"default_side"` // 是否默认置于右侧 1/4 栏（替代 defaultHomeSide）
       Lead        bool   `json:"lead"`         // 是否为老布局置顶补位块（替代 SetLeadBlocks）
   }

   type HomeContributor interface {
       HomeBlocks() []HomeBlockSpec
   }
   ```
2. **自动聚合**：
   `workspace.New(...)` 启动时自动遍历所有已注册宿主系统块（`getting-started`、`alerts`、`tasks`、`activity`）、内置模块的 `HomeBlocks()`、以及已安装插件/连接器 `Manifest.Contributes.Widgets`，自动生成 `knownHome()`、`visibleHome()` 与 `BlockFeature` 映射。
   * **效果**：删除 `cmd/dashbord/main.go` 中的 `defaultHomeOrder`、`defaultHomeSide`、`defaultBlockFeature` 三张手工表；以后任何新增模块只需在自身模块定义中声明 `HomeBlocks()`（或 `manifest.json` 的 `widgets`），永远不会再发生“前端能拖、保存丢失”的事故。

---

### 5.3 视觉统一底座与宿主 UI 委托（`ctx.ui`）

在保留 **DESIGN.md** 全部语义 Token 与 `db-*` 原子类的基础上，向所有模块上下文新增 **`ctx.ui` 宿主交互委托接口**：

```ts
export interface HostUIApi {
  /** 调用宿主标准确认弹窗（遵循 DESIGN.md §5.6：风险复选框默认不勾选、焦点默认落在取消按钮、接入全局 Esc 栈） */
  confirm(opts: {
    title: string
    description: string
    impacts?: string[]
    extraCheck?: { label: string; riskHint?: string; defaultChecked?: boolean }
    confirmLabel?: string
    tone?: 'primary' | 'danger'
  }): Promise<{ confirmed: boolean; extraChecked: boolean }>

  /** 打开宿主右侧标准滑出抽屉（挂载在顶层 body，提供 Shadow DOM 容器，不受局部卡片裁切） */
  openDrawer(opts: {
    title: string
    subtitle?: string
    width?: 'sm' | 'md' | 'lg'
    mount: (props: MountProps<{ close: () => void }>) => CleanupFn | void
  }): CleanupFn

  /** 轻量右下角提示（自动避让 --right-dock-w，不写数据库流水；重要事件仍用 ctx.notify） */
  toast(opts: { tone?: 'ok' | 'info' | 'warn' | 'error'; message: string }): void
}
```

---

### 5.4 统一设置中心（Unified Settings Center）

将现有 `PanelSettingsModal` 与扩展中心的分散配置收拢为统一的设置注册架构：

1. **左侧分类导航自动生成**：
   * **工作台**：通用与安全、外观与布局、多端同步与备份、AI 模型底座、通知与推送；
   * **功能模块**：按模块开关与排序列出所有已启用的内置模块与外部模块（未启用的集中在「模块与扩展管理」页启停）。
2. **双模式渲染**：
   * 声明了 `settings_schema` 的模块，由宿主统一使用 `SettingRow` / `Switch` / `Field`（`web/src/ui/forms.tsx`）自动渲染标准设置表单（机密项自动显示「已保存（留空保持不变）」）；
   * 对于外部连接器（`extconn`），允许在 `dashbord-connector.json` 中声明 `settings_schema` + `settings_path: "/api/settings"`，宿主读取时代理 `GET`，保存时代理 `PUT`，免去小型独立工具重复编写设置界面的负担；
   * 复杂配置场景仍可通过 `ctx.registerSettings(mount)` 注入自定义设置区块。

---

### 5.5 Iframe 连接器的混合桥接协议（`dashbord-embed-sdk`）

针对已有完整前端工程（Vue / Svelte / Next / 第三方开源面板）、不希望重写为 ESM 但又想融入 Dashbord 的独立应用，升级 `extconn` 的 `iframe` 模式：

1. **安全边界保持不变**：`iframe` 依然保持无 `allow-same-origin` 的不透明源沙箱（无法直接读取宿主 Cookie 或 DOM）。
2. **注入轻量桥接脚本 `/sdk/dashbord-embed-sdk.js`**：
   * 宿主在挂载 `<iframe src="/connectors-embed/<id>/<token>/">` 后，通过 `postMessage` 发送带一次性 `channelNonce` 的初始化握手包（内含当前 `theme: 'light' | 'dark'`、核心语义 CSS 变量表 `--color-*`、已授权能力列表）；
   * 嵌入页面调用 `const host = await DashbordEmbed.connect()` 后即可：
     * **自动同步视觉主题**：SDK 自动将宿主语义颜色变量写入嵌入页 `:root` 并监听实时切换；
     * **双向子路由同步**：嵌入页内部路由变化可上报宿主更新 `#<id>/<subpath>`，前进后退双向联动；
     * **受控调用宿主底座**：通过 `postMessage` RPC 调用宿主 `host.ui.confirm()`、`host.media.play()`、`host.notify()` 以及已获授权的 `host.capabilities.call(...)`（宿主侧 `ConnectorFrame.tsx` 严格校验 `event.source === iframeRef.current.contentWindow` 与 `channelNonce`，再转发至后端受权限保护的 `/api/connector-host/v1/{id}/*`）。

---

## 6. 分层存储与多端同步设计（严格遵循 `AGENTS.md`）

为彻底打通接入模块的持久化与多端同步能力，宿主提供四级存储阶梯，每一级均严格对齐 `AGENTS.md` §1 的同步规则：

### 6.1 新增通用结构化同步集合（Tier 2：`module_records`）

在 `internal/store/` 中新增通用多租户集合表，供声明了 `collections` 权限与集合配置的插件及新模块使用（单条记录上限 `1 MiB`，单模块同步总配额默认 `50 MB`，本机集合 `local_only` 上限 `256 MB`）：

```sql
CREATE TABLE IF NOT EXISTS module_records (
    module_id     TEXT NOT NULL,
    collection    TEXT NOT NULL,
    record_id     TEXT NOT NULL,
    body_json     TEXT NOT NULL DEFAULT '{}',
    sealed_secret BLOB,                            -- 加密保存 secret_fields 指定的敏感键值
    field_hlcs    TEXT NOT NULL DEFAULT '{}',      -- 顶层字段级 HLC 映射，支持双端离线并发按字段合并
    idx_str_1     TEXT NOT NULL DEFAULT '',        -- 按 manifest.collections.indexed_fields 提取的索引列
    idx_str_2     TEXT NOT NULL DEFAULT '',
    idx_num_1     REAL NOT NULL DEFAULT 0,
    local_only    INTEGER NOT NULL DEFAULT 0,      -- 1 = 本机专属集合，不进 sync_outbox
    created_at    DATETIME NOT NULL,
    updated_at    DATETIME NOT NULL,
    PRIMARY KEY (module_id, collection, record_id)
);

CREATE INDEX IF NOT EXISTS idx_mod_rec_s1 ON module_records(module_id, collection, idx_str_1, idx_num_1 DESC);
CREATE INDEX IF NOT EXISTS idx_mod_rec_s2 ON module_records(module_id, collection, idx_str_2, updated_at DESC);
```

配套 SDK 接口 `ctx.db.collection(name)` 支持：`put(id, doc)`、`patch(id, partial)`、`get(id)`、`delete(id)`、`query({ where, orderBy, limit, cursor, search })` 以及大二进制附件存取 `ctx.blobs.put/get`（底层直接复用 `syncMod` 现有的加密内容寻址对象桶，同 `collect` / `books` 附件机制）。

### 6.2 外部连接器可选同步协议（Tier 3：`/dashbord-sync/v1`）

独立进程应用（`extconn`）若为 `per_device`（每机一份实例）且希望借助 Dashbord 的 R2 加密桶同步自身便携数据，可在 `dashbord-connector.json` 中声明：

```json
"sync": {
  "mode": "portable_records",
  "base_path": "/dashbord-sync/v1"
}
```

连接器只需实现 3 个幂等本地接口：`GET /export`（返回规范化实体列表）、`POST /apply`（接收远端合入实体，**必须承诺不重触发本地变更序号**）、`POST /restore`（快照恢复），宿主同步引擎即可将其纳入加密增量日志与整机备份。未声明 `sync` 的连接器维持现状（仅同步连接器登记信息）。

### 6.3 `AGENTS.md` 同步归属与 8 项检查清单逐条落实

| 新增/调整数据实体 | 同步归属决策 | 说明 |
| :--- | :--- | :--- |
| 模块能力授权 `granted_caps`（`plugins` / `dynamic_connectors` 表扩展字段） | **归入现有 `plugins` / `connectors` 同步模块** | 同步用户已批准的跨模块 `cap:*` 授权；若目标设备模块版本升级请求新 `cap:*`，进入待确认态。 |
| `module_records`（`local_only = 0` 的可同步集合记录） | **新增独立同步模块 `module_data`** | 支持在 `SyncSettingsPanel.tsx` 统一开关与查看各插件/模块集合占用配额。 |
| `module_records`（`local_only = 1` 的本机缓存集合） | **明确排除（不同步）** | 仅存本机运行缓存、大体积临时草稿或设备绑定状态，不写 Outbox。 |
| 全局媒体播放器状态（本机音量、倍速、`ambient` 混音开关） | **明确排除（不同步）** | 本机外设播放偏好存 `localStorage`；但播客/有声书的**单集收听进度**若归属具体集合，按模块集合同步。 |

**8 项强制检查清单对齐：**
1. **自然键完全一致**：`module_records` 统一以 `SyncDeterministicUUID5("module-record:" + moduleID + ":" + collection + ":" + recordID)` 作为唯一 `EntityID` 写入 `RecordSyncChange("module_data", "record", entityID, deleted)`，严禁使用自增行号。
2. **二次同步 0 字节防回环**：`SyncApplyModuleRecord` 写入路径严禁调用 `RecordSyncChange`；JSON 顶层键序列化前按字典序规范化，剔除 `updated_at` 等非业务运行态字段，保证双端收敛后二次同步上传 `0` 字节。
3. **跨模块弱引用容忍**：模块间通过 `ref`（如 `<module>:<collection>:<id>`）互相引用时，不建跨模块 SQLite 外键；提供方记录被删或模块停用时，消费方通过 Broker 或快照优雅渲染「引用项不可用」。
4. **凭据与本机路径隔离**：`sealed_secret` 字段严格受 `opts.IncludeCredentials`（`sync_credentials` 开关）门控；关闭时导出跳过密文字段且远端合入保留本机已有密文。
5. **离线并发按字段合并**：`module_records` 原生维护顶层 JSON 字段级 `field_hlcs`，双端离线修改同一记录的不同字段时无损自动合并，同一字段冲突时按 HLC 确定性收敛并可选记录冲突中心。
6. **快照与整机备份往返**：`ModuleDataAdapter` 完整实现 `ExportAll`、`ExportEntity`、`ApplyRemote`、`RestoreSnapshot`，纳入整机备份与按模块时间点回滚。
7. **实时刷新（SSE）与 UI 说明**：远端合入后发出 `module_data.changed` 事件（附带 `module_id` 与 `collection`），触发对应模块 `ctx.db.collection(name).onChange({ source: 'sync' })`；同步更新 `SyncSettingsPanel.tsx` 的 `MODULE_META`。
8. **双设备同步回归测试**：新增 `internal/syncer/adapters/module_data_test.go`，覆盖双向增删改、按字段并发合并、`local_only` 切换墓碑、`sync_credentials` 隔离、二次同步 `0` 字节收敛及快照恢复往返。

---

## 7. 核心风险评估与工程防护矩阵

| 风险维度 | 具体故障场景 | 架构级缓解与硬约束措施 |
| :--- | :--- | :--- |
| **首屏性能与内存膨胀** | 安装十余个模块后，启动瞬间加载几十 MB 脚本导致面板卡顿 | 强制推行 `activation_events` 懒加载；静态渲染 Rail / 首页骨架 / ⌘K 索引不加载入口 JS；非活跃页面支持内存压力下卸载视图。 |
| **跨模块循环依赖与雪崩** | 模块 A 调 B、B 又调 A 导致死锁；或 B 离线拖垮 A 页面渲染 | Broker 维护调用栈深度（上限 `4`）与环路检测；强制单次调用超时（默认 `5s`）；`data-source` 插槽并发隔离且超时降级为空结果。 |
| **越权代理（Confused Deputy）** | 无权限前端插件调用高权限内置模块的开放接口执行危险操作 | `visibility: "builtin_only"` 硬隔离运维模块；Broker 双因子校验调用方 `cap:*` 授权与宿主 `Capabilities`（`server` 画像门控）。 |
| **视觉失控与全局快捷键冲突** | 注入微件自带怪异配色，或局部弹窗被裁切、抢占全局 `Esc` | 90% 扩展走 Level 1 纯数据/动作插槽由宿主渲染；视图插槽包裹 `Shadow DOM` + `contain`；模态框统一走 `ctx.ui` 宿主委托栈。 |
| **能力契约升级破坏兼容性** | 模块 A 升级修改返回字段，导致依赖它的模块 B 报错 | 能力 ID 强制携带 `.v1` 主版本号；宿主安装/升级模块时校验 `consumes.capabilities` 兼容性并提示受影响的下游模块。 |
| **恶意或缺陷模块刷爆同步配额** | 循环写入高频状态到同步集合，耗尽 Cloudflare R2 免费请求配额 | 高频运行态强制引导至 `local_only`；后端对单模块同步写入实施令牌桶限流（突发后合并批次）与单模块 `50 MB` 配额硬顶。 |
| **窄屏与移动端（Mobile Shell）不可用** | 第三方模块只写了 1280px 宽屏布局，手机访问面板时错位溢出 | Page 容器注入标准 CSS Container Queries（`@container`）；未声明 `"mobile_ready": true` 的重型桌面模块在 `MobileApp` 中自动归入「桌面专属工具」折叠分组并展示摘要卡。 |

---

## 8. 分阶段渐进实施路线图（零停机平滑迁移）

为避免大规模爆炸式重构带来的回归风险，分 4 个独立可验收阶段推进，每一阶段均可独立合并发版：

### Phase 1：宿主公共底座提纯（不动现有业务数据库表）
* **目标**：消除主框架对单一业务模块的反向依赖，先让“首页、播放器、宿主 UI 委托”成为干净的公共底座。
* **改造项**：
  1. 抽离 `web/src/shell/media/`（`main` / `ambient` / `sfx` 三轨播放器），将内置 `rss` 播客与示例插件 `pomodoro-player` 迁移至统一媒体底座，删除 `audio.tsx` 对 `rss/api` 的反向引用；
  2. 落地 `module.HomeContributor` 接口，改造 `internal/workspace/workspace.go` 自动收集首页块，彻底删除 `cmd/dashbord/main.go` 的 `defaultHomeOrder` / `defaultBlockFeature` 双端硬编码；
  3. 在插件与内置模块上下文补齐 `ctx.ui`（`confirm`、`openDrawer`、`toast`）。
* **验收标准**：`go test ./...` 与现有 `make e2e-plugins` 全绿；新增首页组件只需单点声明，保存刷新后布局 100% 保持；播客与白噪音可同时混音播放且支持自动音量闪避。

### Phase 2：双向能力总线（Broker & Slots）与首批内置模块“狗粮化”
* **目标**：跑通 `Manifest v2`、按需懒激活与跨模块双向开放/注入机制，消除首批内置模块间的硬编码指针依赖。
* **改造项**：
  1. 实现后端 `internal/broker` 与前端 `CapabilityBroker` + `SlotHost`（支持 Level 1 动作/数据源插槽与 Level 2 沙箱卡片插槽），实装双因子权限校验与环路检测；
  2. 实现前端 `activation_events` 按需激活调度器，首屏未命中的插件与重模块零 JS 执行；
  3. **试点解耦**：选取交互最密集的 **`notes` ↔ `collect` ↔ `rss` ↔ `schedule`** 四个内置模块，将其跨模块调用（保存为笔记、拉取日程块、插入收藏卡片）全部迁移至 Broker 与 Typed Slots，清理 `cmd/dashbord/main.go` 中对应的结构体字段直连。
* **验收标准**：任意单独关闭 `notes`、`collect`、`rss`、`schedule` 中的一个或多个模块开关，其余模块均无报错、入口按钮自动隐藏或优雅提示不可用；环路调用与未授权 `cap:*` 调用在单元测试中 100% 拦截。

### Phase 3：通用结构化同步集合（`module_records`）与统一设置中心
* **目标**：让外部接入应用拥有与第一方模块同等强大的结构化查询、大附件同步与统一设置体验。
* **改造项**：
  1. 新增 `module_records` 表、JSON1 / FTS5 动态索引查询接口及 `ModuleDataAdapter` 多端同步适配器（含 `SyncSettingsPanel` 配额展示）；
  2. 开放 `ctx.db.collection()` 与 `ctx.blobs` SDK，将 `examples/plugins/qiaomu-cover-design` 的画布工程存储从本地 `IndexedDB` 迁移至 `ctx.db` 做端到端验证；
  3. 整合 `PanelSettingsModal` 与模块设置，支持外部连接器声明式 `settings_schema` 代理读写。
* **验收标准**：通过 `internal/syncer/adapters/module_data_test.go` 全套 8 项双设备同步回归测试（含离线按字段合并与二次同步 `0` 字节收敛）。

### Phase 4：Iframe `postMessage` 桥接 SDK 与外部连接器同步协议
* **目标**：彻底打通独立进程 Web 应用（零重写嵌入）的最后一公里。
* **改造项**：
  1. 发布 `/sdk/dashbord-embed-sdk.js` 并升级 `ConnectorFrame.tsx` 的受控消息网关（支持主题同步、路由同步、调用宿主播放器/弹窗/已授权 Capability）；
  2. 落地外部连接器可选 `/dashbord-sync/v1` 导出/合入协议；
  3. 升级 `examples/connectors/live-board` 演示主题跟随、调用宿主通知及向笔记模块开放插槽能力。
* **验收标准**：沙箱 `iframe` 应用在不开启 `allow-same-origin` 的前提下，深浅色切换零闪烁跟随宿主，且能安全消费与提供跨模块能力。
