# Dashbord 通用宿主框架与模块能力总线架构设计方案

## 1. 背景、战略定位与安全边界

### 1.1 现状诊断：为什么需要先把主框架独立出来？

Dashbord 目前已成长为涵盖运维、效率、信息与学习的综合个人工作台，仓库内部在持续迭代中演化出了 **四套模块机制并存** 的格局：

1. **第一方内置模块（Builtin Modules，约 17 个）**：`projects`、`deploy`、`localsvc`、`frp`、`schedule`、`notes`、`collect`、`assets`、`rss`、`books`、`github`、`market`、`hot`、`practice`、`codelab`、`devtools`、`warnings`，全部在 `cmd/dashbord/main.go`、`internal/store/`（60+ 文件共享同一个 `Store` 与 `dashbord.db`）及 `web/src/shell/builtinModules.ts` 中硬编码装配。
2. **静态内置外部工具（Static Connectors）**：`proxyd`、`tailscale`（位于 `internal/integrations/` 与 `web/src/modules/registry.ts`）。
3. **纯前端 ESM 插件（Frontend Plugins）**：`internal/plugins` 与 `web/src/plugins/runtime.ts`，已落地 `manifest.json`、Shadow DOM 样式隔离、`plugin_kv` 多端同步与 `contributes`（页面、首页小组件、右侧常驻 Dock、笔记引用）。
4. **动态外部连接器（Dynamic External Connectors）**：`internal/extconn`，支持外部独立运行进程通过 `/.well-known/dashbord-connector.json` 注入 ESM 或沙箱 `iframe` 界面，由宿主代发 API、注入凭据并管理 systemd / launchd 服务绑定。

当前 `internal/core/server.go` 虽然已经在路由层做到了仅依赖 `module.Module` 抽象接口而不反向引用具体业务模块，但如果希望 **「先把主框架独立出来，不仅承载现有 Dashbord，还允许其他开发者基于该主框架独自打造属于自己的独立应用」**，现有代码仍存在 **8 处核心阻碍**：

* **阻碍 1：Go 包可见性与模块命名封闭**
  `go.mod` 使用本地模块名 `module dashbord`，且核心壳层全部位于 `internal/` 目录下（Go 编译器硬性禁止外部项目 `import` 另一个模块的 `internal` 包），外部开发者无法将其作为 SDK 引入自有项目。
* **阻碍 2：单体数据库迁移与重型业务依赖捆绑**
  `internal/store` 将系统底座表与 17 个业务模块的数十张表全部绑在单一 `SchemaVersion = 21`（`PRAGMA user_version`）和全库 `SchemaFingerprint` 下；后端 `go.mod` 被迫绑定 `gofeed`、`go-readability`、`sftp` 等业务依赖，前端 `web/package.json` 更是捆绑了 `@excalidraw/excalidraw`、`mermaid`、`pdfjs-dist`、`@tiptap/*`、`@xterm/xterm`、`lightweight-charts` 等重型库，导致空壳体积庞大、无法按需裁剪。
* **阻碍 3：品牌、路径与桌面壳标识硬编码（缺乏 White-Label 白标能力）**
  代码各处写死了 `~/.dashbord`、`dashbord.db`、`DASHBORD_*` 环境变量、`dashbord_session` Cookie、`localStorage['dashbord_*']` 以及 Tauri 桌面壳的 `com.dashbord.desktop` 与 `dashbord://` 协议。别人基于它编译出的程序会与用户电脑上已安装的 Dashbord 争抢同一个数据目录、文件锁和端口。
* **阻碍 4：跨模块依赖靠 `main.go` 手工胶水硬连，无法动态开放与注入**
  `cmd/dashbord/main.go` 手工装配了大量跨模块结构体引用（如 `notesMod.Calendar = noteCalendar{scheduleMod}`、`notesMod.Market = noteMarket{marketMod}`、`notesMod.Collect = collectMod`、`booksMod.ClientFor = rssMod.ClientFor`、`frpMod.EnsureCaddy = deployMod.EnsureCaddy`），第三方模块无法平等地向外暴露数据能力或向其他模块注入扩展槽。
* **阻碍 5：首页（工作台）布局存在前后端双写硬编码陷阱**
  内置首页块必须在 `web/src/workbench/HomeModule.tsx` 和 `cmd/dashbord/main.go` 的 `defaultHomeOrder` / `defaultBlockFeature` 双端同步登记，漏登记的块 ID 会在保存布局时被 `workspace.Merge()` 静默丢弃（见 `AGENTS.md` §2）。
* **阻碍 6：全局播放器等公共壳层能力与阅读（RSS）模块强耦合**
  `web/src/shell/audio.tsx` 的 `AudioTrack` 硬编码了 `articleId`、`feedTitle`，并直接 `import { openArticle } from '../modules/rss/api'`；`mediaBus.ts` 的 `MediaOwner` 写死字面量类型，其他模块无法复用宿主播放器或参与多通道混音。
* **阻碍 7：存储与多端同步能力呈“断层两极化”**
  内置模块手写 Go `syncer.Adapter`，而插件仅有扁平 `plugin_kv`（同步单键上限 `256 KB`），复杂应用（如 `qiaomu-cover-design`）被迫退回不同步的浏览器 `IndexedDB`；外部连接器自身业务数据也无法接入宿主的 R2 加密同步与整机备份。
* **阻碍 8：`iframe` 模式连接器沦为“无桥接孤岛”且插件首屏全量加载**
  沙箱 `iframe` 无 `allow-same-origin` 且缺少 `postMessage` 宿主桥接 SDK，无法跟随深浅色主题或调用宿主能力；同时 `startPluginRuntime()` 首屏全量并行加载所有插件脚本，模块增多后启动开销线性膨胀。

---

### 1.2 核心演进目标：「独立白标主框架（Workbench Kernel） + 官方/第三方发行版」

本方案确立 **「先独立主框架，再承载模块生态」** 的双层产品架构（对标 **PocketBase + Backstage** 的开发体验）：

1. **底层：独立可复用的通用主框架（Workbench Host Kernel）**
   主框架本身不包含任何具体业务心智（不含 SSH 部署、不含 RSS、不含股票行情），专职提供 **白标应用底座（White-Label Host）** 与 **6 大核心基础设施**：
   * **白标品牌与多端壳层（Brand & Shell）**：一行配置定制应用名、Logo、主题强调色、独立数据目录、环境变量前缀与 Tauri 桌面客户端包名；自带左栏 Rail、二级侧栏、右侧常驻 Dock、⌘K 命令面板与窄屏/移动端壳层；
   * **声明式首页引擎（Home Engine）**：统一网格拖拽编排、四格状态摘要卡、组件级跨端布局记忆；
   * **统一视觉与宿主交互契约（Design & Host UI）**：语义化 CSS Token 穿透、`@workbench/ui` 原子组件库、`ctx.ui` 顶层弹窗/抽屉/Toast 委托栈；
   * **统一设置中心（Unified Settings）**：Schema 驱动自动表单渲染 + 自定义设置面板插槽 + 外部连接器远端配置映射；
   * **全局多轨媒体中心（Global Media Service）**：主媒体独占轨 `main`、环境混音轨 `ambient`（支持自动音量闪避 Ducking）、瞬态音效轨 `sfx`、系统 `MediaSession` 与流式鉴权代理；
   * **分层存储与多端同步底座（Layered Storage & Sync）**：模块命名空间独立数据库迁移（`Migrator`）+ 隔离 KV + 通用结构化同步集合（`module_records`）+ R2 端到端加密同步与整机备份。
2. **中层：双向能力与插槽总线（Capability & Slot Broker）**
   所有接入主框架的功能模块对等通过 `Manifest v2` 注册，支持按需懒激活（`activation_events`），并可声明式标记 **对外开放的能力（`provides.capabilities`）**、**对外开放的扩展槽（`provides.slots`）** 以及 **向其他模块注入的功能（`contributes.slots`）**。
3. **上层：面向外部开发者的两种建站/造应用模式 + Dashbord 官方旗舰版**
   * **外部玩法 A（可编程底座 SDK 模式）**：Go + TS/React 开发者引入公开的 Go 内核包与 NPM `@workbench/shell` 包，注册自有业务模块，编译出完全独立品牌、独立数据目录、体积极小的单二进制或桌面客户端应用（如自媒体创作台、团队内部研发台、量化终端）；
   * **外部玩法 B（零编译发行版装配模式）**：非 Go 开发者直接基于官方发布的 **纯净空壳宿主（Blank Host Binary）** 编写一份声明式 `distro.json`（指定品牌图文、预置 ESM 插件与外部连接器、默认首页布局），免编译打包垂直领域工作台；
   * **官方旗舰版（Dashbord Official Distribution）**：`tp-life/dashbord` 本身作为基于该主框架组装 17 个第一方模块而成的官方全能发行版。

### 1.3 非目标与安全红线

* **保住单文件零依赖基因**：无论是官方 Dashbord 还是外部开发者用 SDK 构建的衍生应用，默认编译产物均为内嵌静态前端与纯 Go SQLite（`CGO_ENABLED=0`）的**单二进制可执行文件**。
* **同机零冲突硬隔离**：不同衍生应用在同一台 macOS / Linux 机器上同时运行时，监听端口、数据目录、文件锁（`datadir.Acquire`）、主密钥 `master.key`、Cookie、浏览器存储与系统服务名必须 100% 隔离。
* **严防「越权代理（Confused Deputy）」与保持向下兼容**：跨模块能力调用强制执行双因子权限校验与 `server` 运行画像门控；100% 兼容现有 `manifest_version: 1` 的前端插件与外部连接器。

---

## 2. 总体架构拓扑与代码分包设计

### 2.1 架构分层图

```text
┌───────────────────────────────────────────────────────────────────────────────────────┐
│                    衍生应用层 (Distributions built on Workbench Kernel)                │
│  ┌──────────────────────────┐  ┌──────────────────────────┐  ┌──────────────────────┐ │
│  │ 官方旗舰版: Dashbord       │  │ 第三方独立应用 (SDK 编译)  │  │ 零编译定制版          │ │
│  │ • Brand: "dashbord"      │  │ • Brand: "creator-hub"   │  │ • Blank Host Binary  │ │
│  │ • ~/.dashbord (:9527)    │  │ • ~/.creator-hub (:9627) │  │   + distro.json      │ │
│  │ • 17 个内置模块 + 插件市场 │  │ • 开发者自有 Go/TS 模块   │  │ • 预装垂直插件/连接器 │ │
│  └────────────┬─────────────┘  └────────────┬─────────────┘  └──────────┬───────────┘ │
└───────────────┼─────────────────────────────┼───────────────────────────┼─────────────┘
                └─────────────────────────────┼───────────────────────────┘
                                              ▼ 公开 SDK / Manifest v2 契约
┌───────────────────────────────────────────────────────────────────────────────────────┐
│                 独立主框架内核: Workbench Host Kernel (零业务模块依赖)                   │
│                                                                                       │
│  ┌──────────────┐ ┌──────────────┐ ┌──────────────┐ ┌──────────────┐ ┌──────────────┐ │
│  │ Brand & Shell│ │ Home Engine  │ │ Design & UI  │ │   Unified    │ │ Global Media │ │
│  │ White-Label  │ │ Declarative  │ │ @workbench/ui│ │   Settings   │ │ main/ambient │ │
│  │ Rail/Nav/Dock│ │ Summary Grid │ │ Tokens+ctx.ui│ │ Schema+Custom│ │ /sfx + Proxy │ │
│  └──────┬───────┘ └──────┬───────┘ └──────┬───────┘ └──────┬───────┘ └──────┬───────┘ │
│         └────────────────┴────────────────┼────────────────┴────────────────┘         │
│                                           ▼                                           │
│  ┌──────────────────────────────────────────────────────────────────────────────────┐ │
│  │                Capability & Slot Broker (消息中介 + 双因子权限审计)                 │ │
│  │  • Activation Scheduler (按需懒激活: onPage / onWidget / onCapability / onSlot)   │ │
│  │  • Capability Router    (provide / call + 环路检测 + 超时隔离 + 停用优雅降级)        │ │
│  │  • Typed Slot Registry  (Level 1 结构化动作/数据源插槽 + Level 2 沙箱视图卡片插槽)   │ │
│  └────────────────────────────────────────┬─────────────────────────────────────────┘ │
│                                           ▼                                           │
│  ┌──────────────────────────────────────────────────────────────────────────────────┐ │
│  │          Kernel Store & Multi-Device Sync Engine (pkg/workbench/store & syncer)  │ │
│  │  • Kernel Tables (PRAGMA user_version) + Per-Module Migrator (_module_schemas)   │ │
│  │  • Tier 1 KV (plugin_kv) | Tier 2 Structured Sync (module_records) | Tier 3 Sync │ │
│  └──────────────────────────────────────────────────────────────────────────────────┘ │
└───────────────────────────────────────────────────────────────────────────────────────┘
```

### 2.2 仓库演进路径：「同仓先立纯净内核区 → 样板验收 → 物理分仓」

为避免一开始脱离真实业务在空仓库“闭门造车”导致后期接口无法合流，采用 **Workspace 同仓物理隔离先行、成熟后一键拆出独立仓库** 的目录结构：

```text
dashbord/
├── go.mod                          # 升级模块名为 github.com/tp-life/dashbord（拆仓时直接迁出 pkg/workbench）
├── pnpm-workspace.yaml             # 前端 Monorepo 工作区定义
│
├── pkg/workbench/                  # 【公开 Go 主框架 SDK — 严禁 import internal/modules/*】
│   ├── app.go                      # workbench.New(BrandConfig), Register(...), Run(ctx)
│   ├── brand.go                    # BrandConfig 白标默认值派生、环境变量读取、/api/brand 接口
│   ├── distro.go                   # distro.json 零编译发行版加载与预置插件引导
│   ├── core/                       # HTTP Server、鉴权中间件、Host/Origin 守卫、API Token
│   ├── module/                     # Module、Lifecycle、Migrator、HomeContributor、Summarizer 契约
│   ├── broker/                     # 进程内与跨连接器 Capability & Slot Broker、双因子权限网关
│   ├── store/                      # 纯净内核数据库（仅含系统底座表 + _module_schema_versions 迁移器）
│   ├── syncer/                     # HLC 同步引擎、R2 加密存储后端、module_records 通用集合适配器
│   ├── workspace/                  # 声明式首页布局聚合与侧栏排序服务
│   ├── ext/                        # 前端 ESM 插件托管（plugins）与动态外部连接器（extconn）
│   └── webui/                      # 默认内嵌空壳静态资源（供 Blank Host 或未自定义前端的衍生应用直接使用）
│
├── packages/                       # 【公开前端主框架 NPM 包 — 零重型业务库依赖】
│   ├── ui/                         # @workbench/ui: index.css 语义变量、Button/Card/Dialog/Drawer/Forms
│   ├── shell/                      # @workbench/shell: createWorkbenchApp、Layout、Home、Settings、Media、PluginRuntime
│   └── sdk/                        # @workbench/sdk: 插件/连接器 TS 类型声明 + dashbord-embed-sdk.js (Iframe 桥接)
│
├── examples/
│   ├── starter-app/                # 【独立衍生应用样板】模拟外部开发者用 100 行代码打造的全新独立应用
│   ├── plugins/                    # 示例前端插件
│   └── connectors/                 # 示例外部连接器
│
├── internal/modules/               # Dashbord 官方旗舰版的 17 个第一方业务模块（逐步迁移至新契约）
├── web/                            # Dashbord 官方旗舰版前端入口（组装 @workbench/shell + 17 个内置模块视图）
└── cmd/
    ├── workbench-host/             # 纯净空壳宿主二进制入口（支持 --distro distro.json）
    └── dashbord/                   # Dashbord 官方旗舰版二进制入口
```

**CI 零业务依赖门禁（`make check-kernel-boundary`）**：
1. Go 静态检查：`go list -deps ./pkg/workbench/...` 输出中严禁出现 `internal/modules`、`gofeed`、`go-readability`、`pkg/sftp`、`chroma` 等业务包；
2. 前端依赖检查：`packages/ui` 与 `packages/shell` 的 `package.json` 仅依赖 `react`、`react-dom`、`lucide-react`，严禁引入 `@excalidraw`、`@tiptap`、`@xterm`、`mermaid`、`pdfjs-dist`、`lightweight-charts`，确保纯净主框架前端构建产物体积控制在 **`< 250 KB`（gzipped）**。

---

## 3. 独立主框架的白标定制（White-Label）与数据库分治规范

### 3.1 `BrandConfig` 白标配置与同机多应用隔离契约

任何基于主框架构建的应用通过传入 `BrandConfig` 完成全方位品牌定制与系统资源隔离：

```go
package workbench

import "io/fs"

type BrandConfig struct {
    // AppID 为全局机器可读标识（必填，匹配 ^[a-z][a-z0-9-]{1,31}$），如 "dashbord" 或 "creator-hub"
    AppID string `json:"app_id"`
    // AppName 为界面展示名称，如 "Dashbord" 或 "CreatorHub"
    AppName string `json:"app_name"`
    // Tagline 为登录页、启动页与关于弹窗的一句话副标题
    Tagline string `json:"tagline,omitempty"`
    // Version 为当前衍生应用版本号（注入自 -ldflags）
    Version string `json:"version,omitempty"`

    // EnvPrefix 决定读取的环境变量前缀（默认自动取大写下划线形式的 AppID，如 "CREATOR_HUB"）
    // 自动映射：<PREFIX>_ADDR, <PREFIX>_DATA_DIR, <PREFIX>_PROFILE, <PREFIX>_ALLOW_EXEC,
    //          <PREFIX>_ALLOWED_HOSTS, <PREFIX>_TRUSTED_PROXIES
    EnvPrefix string `json:"env_prefix,omitempty"`

    // DefaultAddr 为未设置 <PREFIX>_ADDR 时的默认监听地址（如 Dashbord 用 "127.0.0.1:9527"，衍生应用可设 "127.0.0.1:9627"）
    DefaultAddr string `json:"default_addr,omitempty"`
    // DefaultDataDir 为未设置 <PREFIX>_DATA_DIR 时的默认目录名（默认 "~/.<AppID>"）
    DefaultDataDir string `json:"default_data_dir,omitempty"`

    // 视觉定制：可选覆盖主强调色、默认明暗模式与自定义 SVG 图标
    PrimaryColor string `json:"primary_color,omitempty"` // 如 "#3b6cf6"
    DefaultTheme string `json:"default_theme,omitempty"` // "system" | "light" | "dark"
    LogoSVG      string `json:"logo_svg,omitempty"`

    // WebFS 为衍生应用打包后的前端静态资源（若留空则自动回退至内核自带的纯净壳层 UI）
    WebFS fs.FS `json:"-"`
}
```

**自动派生的全链路隔离项（无需开发者手动处理）**：

| 隔离维度 | 原版 Dashbord 派生值 | 第三方应用（例：`creator-hub`）派生值 | 隔离效果 |
| :--- | :--- | :--- | :--- |
| 数据根目录与进程锁 | `~/.dashbord/`（`lock`） | `~/.creator-hub/`（`lock`） | `datadir.Acquire` 互不抢锁，可同时常驻运行 |
| SQLite 数据库与主密钥 | `dashbord.db` / `master.key` | `creator-hub.db` / `master.key` | AES-256-GCM 密钥与业务表物理隔离 |
| 登录态 Cookie 名称 | `dashbord_session` | `creator_hub_session` | 同在 `127.0.0.1` 不同端口打开时登录态不互踢 |
| 浏览器本地存储前缀 | `dashbord:theme` 等 | `creator-hub:theme` 等 | `localStorage` 与 `Web Locks` 选主互不串台 |
| 探活身份标识（`/api/health`） | `"app": "dashbord"` | `"app": "creator-hub"` | 桌面端 Tauri 外壳精确识别并附着对应后端进程 |
| 本机生成连接器服务前缀 | `dashbord-connector-<id>` | `creator-hub-connector-<id>` | systemd / LaunchAgent 服务单元命名零冲突 |
| R2 多端同步前缀 | 桶根路径或指定 prefix | 默认隔离在 `<app_id>/sync/...` | 即使共用同一个个人 R2 存储桶也不会污染备份 |

**桌面客户端（Tauri）白标打包支持**：
提供脚本 `scripts/build-desktop-brand.mjs --brand brand.json`，自动将 `AppName`、`BundleIdentifier`（如 `com.creatorhub.desktop`）、深链协议（`creator-hub://`）、Sidecar 二进制名称与图标注入生成的 Tauri 配置，外部开发者无需修改 Rust 源码即可打包出专属桌面客户端。

---

### 3.2 数据库迁移解耦：「内核基线版本 + 模块命名空间独立迁移（`module.Migrator`）」

现有 `internal/store/schema_version.go` 使用单一 `PRAGMA user_version = 21` 和全库 `SchemaFingerprint()` 锁定整库表结构。独立主框架后，不同衍生应用装载的模块集合完全不同，因此必须拆分为 **双层独立迁移体系**：

#### 3.2.1 第一层：Kernel Store（由 `PRAGMA user_version` 管理）
内核数据库 `workbench/store` 仅创建并维护 **11 张与具体业务无关的系统底座表**：
1. `app_settings`（面板口令哈希、通用偏好、工作台布局与侧栏顺序 JSON）
2. `api_tokens` / `idempotency_keys`（API 令牌与写接口幂等键）
3. `activity_events`（全局通知中心与活动流水）
4. `sync_state` / `sync_outbox` / `sync_conflicts`（多端同步引擎元数据与离线队列）
5. `plugins` / `plugin_kv`（前端插件登记、权限授权与隔离 KV）
6. `dynamic_connectors`（动态外部连接器登记与本机信任状态）
7. `module_records`（面向插件与轻量模块的通用结构化同步集合表）
8. `_module_schema_versions`（记录各内置/自定义 Go 模块的独立表结构版本）

```sql
CREATE TABLE IF NOT EXISTS _module_schema_versions (
    module_id   TEXT PRIMARY KEY,
    version     INTEGER NOT NULL,
    updated_at  DATETIME NOT NULL
);
```

#### 3.2.2 第二层：Module Scoped Migrations（由各业务模块自管）
需要自有高性能 SQLite 表的 Go 业务模块（无论是官方的 `notes`、`rss`，还是外部开发者在自有应用中编写的 `video_studio` 模块），实现 `module.Migrator` 接口：

```go
type Migration struct {
    Version int    // 从 1 开始连续递增
    UpSQL   string // 仅允许操作以 "<module_id>_" 开头的表、索引与触发器
    UpFunc  func(tx *sql.Tx) error
}

type Migrator interface {
    Migrations() []Migration
}
```

* **防降级安全继承**：`app.Run()` 启动时逐模块比对 `_module_schema_versions[mod.ID()]` 与 `len(mod.Migrations())`；若数据库中的模块版本高于当前二进制代码版本，拒绝启动并返回明确的 `ErrModuleSchemaTooNew`（与现有 `ErrSchemaTooNew` 保护语义完全一致）。
* **命名空间守卫**：在测试辅助器 `workbench/moduletest` 中校验模块创建的 `sqlite_master` 对象必须以 `<module_id>_` 为前缀，防止不同开发者编写的 Go 模块发生表名冲突。
* **存量 `dashbord.db` 无损兼容**：官方旗舰版 Dashbord 在检测到存量数据库 `PRAGMA user_version == 21` 且尚无 `_module_schema_versions` 表时，执行一次性基线映射（将现有 17 个模块当前版本写入 `_module_schema_versions`），老用户升级零感知、零数据搬迁。

---

### 3.3 外部开发者的最小工程体验（`examples/starter-app` 规范）

主框架独立的完成标志，是外部开发者仅需极少量代码即可跑起一个功能完备的自有应用：

**后端入口示例（`cmd/starter-app/main.go`）**：
```go
package main

import (
    "context"
    "log"
    "os/signal"
    "syscall"

    "github.com/tp-life/dashbord/pkg/workbench"
    "starter-app/modules/bookmarks"
)

func main() {
    ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
    defer stop()

    app, err := workbench.New(workbench.BrandConfig{
        AppID:       "starter-hub",
        AppName:     "StarterHub",
        Tagline:     "基于 Workbench Kernel 构建的个人书签与灵感台",
        DefaultAddr: "127.0.0.1:9627",
        WebFS:       embeddedFrontend,
    })
    if err != nil {
        log.Fatal(err)
    }

    // 注册开发者自己的 Go 业务模块（自带独立 SQLite 表、首页卡片、同步适配器与对外能力）
    app.Register(bookmarks.New(app.DB(), app.Cipher(), app.Broker()))

    if err := app.Run(ctx); err != nil {
        log.Fatal(err)
    }
}
```

**前端入口示例（`web/main.tsx`）**：
```tsx
import { createWorkbenchApp } from '@workbench/shell'
import '@workbench/ui/styles.css'
import { bookmarksModuleUI } from './modules/bookmarks'

createWorkbenchApp({
  modules: [bookmarksModuleUI],
}).mount('#root')
```

---

## 4. 统一模块清单协议（`Manifest v2`）与按需激活

### 4.1 `manifest.json` v2 完整结构示例

在主框架之上，编译期模块（Builtin / Custom SDK Module）、纯前端插件（ESM Plugin）与外部连接器（External Connector）共享统一的 `Manifest v2` 描述模型。`manifest_version: 1` 的历史包自动按 `activation_events: ["onStartupFinished"]` 向下兼容。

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

### 4.2 按需懒激活（Activation Events）机制

宿主将模块前端生命周期拆分为 **「注册态（Registered，仅读取静态 JSON 清单）」** 与 **「激活态（Activated，加载并执行 JS 入口）」**：

1. **启动期零业务 JS 开销**：解锁后 `GET /api/modules/registry` 返回所有已启用模块的静态 `Manifest`。宿主仅凭静态清单即可渲染左侧 Rail 图标、设置表单、⌘K 静态入口以及插槽占位菜单，**无需下载和执行未访问模块的 JS chunk**。
2. **七类唤醒事件**：
   * `onPage:<id>`：用户打开 `#<id>` 页面时激活；
   * `onWidget:<widget_id>`：工作台首页渲染且该 Widget 未隐藏时激活；
   * `onRightDock`：用户展开右侧常驻面板（或 `persistent: true` 且上次处于展开态）时激活；
   * `onCommand:<cmd_id>`：用户在 ⌘K 触发该命令时先激活再执行；
   * `onCapability:<cap_id>`：其他模块首次调用 `ctx.capabilities.call('<cap_id>')` 时自动唤醒目标模块；
   * `onSlot:<slot_id>`：目标插槽所在视图挂载时按需激活贡献者；
   * `onStartupFinished`：首屏空闲后（`requestIdleCallback`）后台激活，仅供确需后台常驻定时器的轻模块使用。

---

## 5. 双向能力总线（Capability & Slot Broker）设计

### 5.1 能力输出与调用（Provides / Consumes Capabilities）

模块之间严禁直接持有对方的 JS 对象或 Go 结构体指针，一切跨模块数据输出与动作调用统一经过 **Capability Broker**。

* **版本化命名**：能力 ID 固定为 `<module_id>.<domain_action>.v<N>`（如 `notes.append.v1`、`market.quote.v1`、`deploy.ensure_caddy.v1`）。不兼容演进时并存发布 `.v2`，杜绝升级雪崩。
* **统一调用与可用性感知 SDK**：
  ```ts
  export interface CapabilityBrokerApi {
    provide<Req = unknown, Res = unknown>(
      capabilityId: string,
      handler: (input: Req, meta: { callerId: string; signal: AbortSignal }) => Promise<Res> | Res,
    ): CleanupFn

    isAvailable(capabilityId: string): boolean
    onAvailabilityChange(capabilityId: string, cb: (available: boolean) => void): CleanupFn

    call<Req = unknown, Res = unknown>(
      capabilityId: string,
      input: Req,
      opts?: { timeoutMs?: number; signal?: AbortSignal },
    ): Promise<Res>
  }
  ```
* **时序解耦与防死锁**：
  * 目标模块未安装、在当前设备被功能开关停用、或外部连接器离线时，Broker 标准返回 `ERR_CAPABILITY_UNAVAILABLE`（Go 侧返回 `module.ErrModuleDisabled`），消费方据此隐藏联动按钮或降级提示，彻底告别空指针崩溃；
  * Broker 在上下文中追踪调用链栈 `callChain`（最大深度 `4`），一旦发现 `A -> B -> A` 同步环路立即返回 `ERR_CAPABILITY_CYCLE`。

### 5.2 防「越权代理（Confused Deputy）」四重门控模型

每次跨模块 `call` 均由宿主强制执行四重安全判定：

```text
Allowed(Caller, Provider, Capability) =
  1. ModuleActive(Caller) && ModuleActive(Provider)
  2. VisibilityCheck(Caller.Kind, Capability.Visibility)
  3. CallerHasGrant(Caller, "cap:" + Capability.ID)
  4. HostGateCheck(Capability.Effect, Capability.RequiredHostCap)
```

1. **`visibility: "compiled_only"` vs `"public"`**：编译期模块（如官方 `deploy`、`localsvc` 或衍生应用的高权限原生模块）可将涉及系统命令/私钥的能力标记为 `"compiled_only"`，运行期外部插件与连接器在安装校验阶段即被硬性拒绝申请。
2. **细粒度用户授权**：插件或连接器调用 `"public"` 能力须在 `permissions` 中声明 `"cap:<id>"`，安装与升级扩容弹窗明确展示提供方与权限用途，支持用户随时单项撤回。
3. **宿主运行画像穿透**：绑定了宿主高危门控（如 `CapLocalServices`、`CapPrivateNet`）的能力，在 `PROFILE=server` 且未开启 `ALLOW_EXEC=1` 时由 Broker 直接拦截。

### 5.3 受控功能注入（Typed Slots — 两级插槽机制）

为兼顾「开放注入」与「**DESIGN.md** 视觉统一」，跨模块 UI 扩展划分为两个受控等级：

1. **Level 1：结构化动作与数据源插槽（占 85%+ 场景，不传 DOM）**
   * `action`（如 `notes.toolbar.actions`、`rss.article.actions`）：注入方仅提供 `{ label, icon, when?, run(ctxPayload) }`，由目标模块使用 `@workbench/ui` 的 `Button` / `RowMenu` 原生渲染；
   * `slash-command`（如 `notes.editor.slash`）：注入编辑器 `/` 菜单指令，返回标准 Markdown 或快照引用块；
   * `data-source`（如 `schedule.external_sources`、`search.global_providers`）：注入异步数据查询器，由宿主并发拉取并做 3 秒超时降级隔离。
2. **Level 2：受控沙箱视图插槽（限固定卡片区域）**
   * 仅限首页组件（`home.widgets`）、右侧常驻面板（`shell.right_dock`）、笔记块嵌入（`notes.block_embed`，保留 `16 KB` 静态快照降级）及详情侧栏检查器卡片（`<module>.inspector.cards`）；
   * 宿主强制包裹 `Shadow DOM` + `PluginErrorBoundary` + `contain: layout paint`；任何模态对话框或抽屉必须通过宿主委托 `ctx.ui.*` 打开到顶层 `<body>`。

---

## 6. 六大宿主公共底座规范

### 6.1 全局多轨媒体中心（`@workbench/shell/media`）

剥离原 `web/src/shell/audio.tsx` 中所有 RSS 业务字段（`articleId`、`openArticle`），下沉为宿主级 **`MediaService`** 并通过 `ctx.media` 向所有模块开放：

* **通用 `MediaTrack`**：`{ id, src, title, subtitle?, artist?, artwork?, sourceRoute?, rememberPosition? }`，点击播放器「回到来源」统一执行 `navigate(track.sourceRoute)`。
* **三通道音频混音与焦点调度**：
  * `main`（主内容独占轨，需 `media:main`）：播客、课程音视频、有声书、音乐；同一时刻全浏览器（跨标签页 `BroadcastChannel` 同步）仅一个源播放，独占播放器 Dock 与系统 `navigator.mediaSession`；
  * `ambient`（环境混音轨，需 `media:ambient`）：白噪音、专注背景音；可与 `main` 同时播放，支持 `autoDuck: true`（主轨或语音播报时环境轨平滑压低至 `30%` 音量）；
  * `sfx`（瞬态提示音轨，基础可用）：番茄钟到点、任务完成短音效（`≤ 10s`），不打断主轨、不污染 `MediaSession`。
* **私有鉴权流代理**：外部连接器可通过 `ctx.connector.mediaUrl(path)` 生成带会话保护且支持 HTTP `Range` 寻址的同源流地址。

### 6.2 声明式首页组件引擎（`pkg/workbench/workspace`）

新增 `module.HomeContributor` 接口（声明 `ID`、`Title`、`FeatureID`、`Priority`、`DefaultSpan`、`DefaultSide`、`Lead`），由内核 `workspace` 服务自动收集系统内置块、Go 模块 `HomeBlocks()` 与前端插件/连接器 `contributes.widgets`，彻底废除 `cmd/dashbord/main.go` 的 `defaultHomeOrder` / `defaultHomeSide` / `defaultBlockFeature` 手工双写表。

### 6.3 视觉统一底座与宿主 UI 委托（`@workbench/ui` & `ctx.ui`）

* 将语义化设计变量（`--color-*`、`--radius-*`、`--shadow-*`、`--ease-*`）与基础组件抽离为独立包 `@workbench/ui`，支持衍生应用通过 `BrandConfig.PrimaryColor` 动态生成主题强调色阶。
* 模块上下文提供 `ctx.ui.confirm(...)`、`ctx.ui.openDrawer(...)`、`ctx.ui.toast(...)`，所有弹窗统一挂载于宿主顶层 `<body>`，天然遵守风险复选框默认不勾选、焦点陷阱回退与全局 `Esc` 关闭栈规范。

### 6.4 统一设置中心（Unified Settings Center）

收拢工作台系统设置（通用安全、外观布局、多端同步、AI 模型底座、API 令牌）与所有已启用模块设置：
* 支持 `settings_schema` 自动表单渲染（机密项统一加密落库且前端只回显「已保存」状态）；
* 扩展支持外部连接器在 `dashbord-connector.json` 中声明 `settings_schema` + `settings_path`，由宿主自动代理 `GET/PUT` 请求读写上游配置；
* 复杂模块仍可通过 `ctx.registerSettings(mount)` 注册自定义设置视图。

### 6.5 Iframe 外部应用的混合桥接协议（`dashbord-embed-sdk.js`）

针对不愿重写为 ESM 的独立 Web 应用，在保持 `iframe` 无 `allow-same-origin` 强沙箱的前提下，提供轻量 `/sdk/dashbord-embed-sdk.js`：
* 宿主通过 `postMessage` 完成带一次性 `channelNonce` 的握手，实时向 iframe 同步 `data-theme` 与语义 CSS 变量；
* 嵌入页可通过 `DashbordEmbed.connect()` 安全调用双向子路由同步、`host.ui.confirm()`、`host.media.play()`、`host.notify()` 以及已获用户授权的跨模块 `host.capabilities.call(...)`。

---

## 7. 分层存储与多端同步设计（严格遵循 `AGENTS.md`）

主框架自带完整的端到端加密 R2 多端同步引擎，为不同形态的模块提供四级存储方案：

1. **Tier 0（原生 SQLite 表 + 自定义 Go `syncer.Adapter`）**：适合对复杂 SQL 关联查询有极致要求的编译期 Go 模块（结合 §3.2 `module.Migrator` 使用）。
2. **Tier 1（轻量键值 `plugin_kv`）**：同步键单值 `≤ 256 KB` / 单模块 `≤ 10 MB`；`local_only` 键单值 `≤ 4 MB` / 单模块 `≤ 64 MB`。
3. **Tier 2（通用结构化同步集合 `module_records` + 加密 Blob 桶）**：
   * 单条 JSON 文档上限 `1 MiB`、单模块默认同步配额 `50 MB`（`local_only` 集合上限 `256 MB`）；
   * 支持声明提取索引列（`idx_str_1`、`idx_str_2`、`idx_num_1`）与可选 FTS5 全文检索；
   * 配套 SDK `ctx.db.collection(name)`（`put` / `patch` / `get` / `delete` / `query` / `onChange`）与 `ctx.blobs`（复用同步引擎内容寻址加密 Blob 存储）；
   * 内核自带 `ModuleDataSyncAdapter`，外部开发者**无需编写任何同步代码**即可自动获得顶层字段级 HLC 离线并发合并、Outbox 追踪与整机快照恢复能力。
4. **Tier 3（独立进程连接器同步协议 `/dashbord-sync/v1`）**：`per_device` 外部连接器可选实现标准的 `/export`、`/apply`、`/restore` 本地接口，由宿主同步引擎代理加密备份至 R2。

### 7.1 `AGENTS.md` 8 项同步检查清单逐条落实

1. **自然键一致**：`module_records` 统一以 `SyncDeterministicUUID5("module-record:" + moduleID + ":" + collection + ":" + recordID)` 作为唯一 `EntityID` 写入 Outbox；衍生应用在 R2 桶中默认以 `<app_id>/` 为对象键前缀隔离。
2. **严格防回环（二次同步 0 字节）**：同步引擎回放路径严禁触发 `RecordSyncChange`；导出 JSON 键字典序规范化并剔除本机运行态字段，确保收敛后二次同步上传 `0` 字节。
3. **跨模块弱引用安全**：跨模块引用统一使用 `<module>:<kind>:<id>` 软引用，不建跨模块外键；目标模块未安装或已停用时优雅降级。
4. **凭据与本机路径隔离**：`sealed_secret` 与 `plugin_kv.secret` 严格受 `sync_credentials` 开关控制，关闭时不上传且远端合入不覆盖本机已有凭据。
5. **离线并发收敛**：`module_records` 维护顶层字段级 `field_hlcs`，双端离线修改不同字段无损合并，同字段冲突确定性收敛并支持冲突中心回溯。
6. **快照与整机备份往返**：内核级 `ModuleDataSyncAdapter` 完整实现 `ExportAll` / `ExportEntity` / `ApplyRemote` / `RestoreSnapshot`。
7. **SSE 实时刷新与 UI 同步说明**：远端合入后广播 `module_data.changed`，同步中心动态展示当前应用已注册模块的同步说明与存储配额占用。
8. **双实例同步回归测试**：在 `pkg/workbench/syncer` 内置通用双设备同步测试套件（`synctest.VerifyAdapter`），不仅验证内核自身适配器，也直接导出供外部开发者一行代码测试其自定义模块的同步合规性。

---

## 8. 核心风险评估与工程防护矩阵

| 风险维度 | 具体故障场景 | 架构级缓解与硬约束措施 |
| :--- | :--- | :--- |
| **同机多衍生应用互相污染** | 用户同时运行 Dashbord 与某第三方衍生应用时抢占端口、锁或 Cookie | `BrandConfig` 强制要求唯一 `AppID`，自动派生独立 `~/.<app_id>`、Cookie 名、localStorage 前缀与 R2 路径前缀。 |
| **内核腐化（业务依赖倒灌）** | 迭代中不小心在 `pkg/workbench` 或 `@workbench/shell` 引入具体业务库 | Makefile 与 GitHub Actions 强制执行 `check-kernel-boundary`，发现任何业务依赖或超标体积立即阻断构建。 |
| **首屏性能与内存膨胀** | 安装十余个模块后，启动瞬间加载全部脚本导致卡顿 | 推行 `activation_events` 懒加载；静态清单驱动首屏导航与菜单渲染，未命中模块零 JS 执行。 |
| **跨模块循环依赖与雪崩** | 模块 A 调 B、B 又调 A 导致死锁；或 B 离线拖垮 A 页面 | Broker 限制调用栈深度（上限 `4`）并检测环路；单次调用默认 `5s` 超时；数据源插槽并发拉取、超时静默降级。 |
| **越权代理（Confused Deputy）** | 低权限前端插件借道高权限原生模块的开放能力执行危险操作 | `visibility: "compiled_only"` 物理隔离系统级能力；Broker 双因子校验调用方 `cap:*` 授权与宿主 `server` 画像门控。 |
| **恶意或缺陷模块刷爆同步配额** | 高频运行态写入同步集合耗尽 R2 免费请求配额 | 高频状态引导至 `local_only`；内核对单模块同步写入实施令牌桶合并与默认 `50 MB` 配额硬上限。 |
| **窄屏与移动端不可用** | 第三方模块仅适配宽屏，手机打开错位溢出 | 页面容器注入 `@container` 查询；未声明 `"mobile_ready": true` 的重模块在移动端自动收折为摘要状态卡。 |

---

## 9. 分阶段实施路线图（先独立主框架，再演进生态与回迁）

按照 **「先立纯净独立主框架 → 外部样板应用验收 → 补齐高阶总线与同步 → 原版模块渐进回迁」** 的顺序，分 5 个阶段稳步推进：

### Phase 0：独立白标主框架剥离与 `starter-app` 样板打通（第一优先级，立即启动）
* **目标**：先把零业务依赖的前后端主框架独立出来，验证外部开发者可以用不到 100 行代码构建出完全独立品牌、独立数据库、独立端口的单二进制应用。
* **落地交付物**：
  1. 升级仓库 Workspace 结构：建立后端公开内核包 `pkg/workbench`（含 `BrandConfig`、双层迁移器 `_module_schema_versions`、鉴权路由、SSE 事件流、插件/连接器宿主底座）与前端 `pnpm-workspace.yaml`（`packages/ui`、`packages/shell`、`packages/sdk`）；
  2. 新增 `cmd/workbench-host`（纯净空壳宿主入口，支持 `--distro`）与 `examples/starter-app`（包含 1 个自定义 Go+React 模块的完整独立应用样板）；
  3. 落地 `make check-kernel-boundary`、`make build-starter` 与内核单元测试，确保原版 `./cmd/dashbord` 现有构建与测试 100% 不受影响。
* **验收标准**：`./bin/starter-app` 与 `./bin/dashbord` 可在同一台机器上同时启动运行，拥有各自独立的品牌界面、Cookie、SQLite 库（`starter-app` 库中不含任何 Dashbord 的 17 个业务表），且内核前端 gzip 体积 `< 250 KB`。

### Phase 1：宿主公共底座提纯（三轨播放器、声明式首页与 `ctx.ui`）
* **目标**：在 `pkg/workbench` 与 `@workbench/shell` 内完成公共组件去业务化。
* **落地交付物**：
  1. 在 `@workbench/shell` 实现通用三轨媒体中心 `MediaService`（`main` / `ambient` / `sfx` + `autoDuck` + 跨标签页防叠音）；
  2. 落地 `module.HomeContributor` 自动聚合声明式首页块，消除双端手工列表；
  3. 落地 `ctx.ui`（`confirm`、`openDrawer`、`toast`）顶层交互委托服务。

### Phase 2：双向能力总线（`Capability & Slot Broker`）与懒激活引擎
* **目标**：赋予主框架跨模块“开放数据能力 + 受控注入功能”的核心扩展力。
* **落地交付物**：
  1. 支持 `Manifest v2` 解析与前端 `activation_events` 按需懒激活调度器；
  2. 实现前后端 `CapabilityBroker`（含双因子防越权校验、环路检测、可用性订阅）与两级 `SlotHost`（动作/数据源插槽 + Shadow DOM 沙箱卡片插槽）；
  3. 在 `examples/starter-app` 及原版 `notes ↔ collect ↔ rss` 试点模块上完成无指针直连互通验证。

### Phase 3：通用结构化同步集合（`module_records`）与统一设置中心
* **目标**：让任何基于该框架开发的模块或插件，零同步代码即可享受字段级 HLC 多端加密同步与整机备份。
* **落地交付物**：
  1. 在内核落地 `module_records` 表、JSON1/FTS5 动态查询接口、`ModuleDataSyncAdapter` 及导出的同步合规测试套件 `synctest.VerifyAdapter`；
  2. 开放 `ctx.db.collection()` 与 `ctx.blobs` SDK；
  3. 收拢统一设置中心并支持外部连接器声明式 `settings_schema` 代理读写。

### Phase 4：Iframe 混合桥接 SDK、连接器同步协议与独立模板仓库发布
* **目标**：打通存量独立 Web 应用嵌入体验，并将主框架正式发布为可一键克隆的应用模板。
* **落地交付物**：
  1. 发布 `/sdk/dashbord-embed-sdk.js` 沙箱 `postMessage` 桥接网关与连接器 `/dashbord-sync/v1` 协议；
  2. 将原版 Dashbord 其余内置模块分批迁入新内核契约；
  3. 导出独立的 `workbench-starter-template` GitHub 模板仓库，供外部开发者点击 `Use this template` 直接开启自己的工作台项目。
