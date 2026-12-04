# Dashbord 插件系统架构设计方案

## 1. 背景、定位与安全边界

Dashbord 定位为个人本机工作台，目前已内置项目/部署、本机服务、日程与待办、笔记、RSS 阅读、行情、外部工具（proxyd / Tailscale）等模块。为避免后续工具不断耦合进主仓库，引入**纯前端 JS 插件系统**（类 Obsidian 插件模型）：

* **前端承载功能与交互**：插件以标准 ES Module（ESM）形式动态加载，运行在浏览器侧，负责页面、桌面小组件、右侧常驻面板、笔记引用、插件设置与后台轻逻辑（定时器、音频播放、轮询等）。
* **后端专注数据与能力底座**：Go 后端不托管插件子进程，只负责插件包安装与静态托管、权限声明与审计校验、数据读写接口、事件总线接入、KV 持久化存储、受限跨域 HTTP 代理以及 AI 能力转发。
* **框架无关的 UI 挂载契约**：所有插件 UI 统一采用 `mount({ container, ctx, theme, data }) => cleanup` 原生 DOM 容器挂载，不绑定宿主 React 大版本，兼顾轻量性能（原生 JS / Preact 可控制在数 KB）与长期升级稳定性。

### 1.1 安全与信任模型（明确边界）

* **信任代码模型（Obsidian 风格）**：由于 Dashbord 面板鉴权基于同域 `dashbord_session` Cookie（见 `internal/core/auth.go`），且插件作为同域 ESM 直接挂载到宿主页面 DOM，**安装并启用一个插件即代表用户信任该插件代码**。
* **权限机制的真实定位**：`permissions` 与 `host_permissions` **并非**用于抵御恶意第三方代码的强沙箱，而是用于：
  1. **最小权限与防误用**：后端对 `/api/plugin-host/v1/{id}/*` 逐接口校验已授权权限，约束正常插件行为边界；
  2. **透明知情与审计**：安装与升级扩容时向用户清晰展示权限清单与增量差异；
  3. **后端 SSRF 防护与凭据保护**：限制跨域代理目标地址、防止 DNS Rebinding / 重定向绕过，并对 `storage:secret` 落盘加密与多端同步 `sync_credentials` 开关做硬隔离。
* **宿主能力红线**：重运维与底层系统模块（`deploy`、`local`、`hosts`、`proxyd`、`tailscale`）原则上不向前端插件开放；`rss`、`market`、`projects` 等其余业务域暂不开放，待真实插件需求出现时按需增量加权。
* **安全模式逃生舱**：URL 携带 `?safe_mode=1` 时宿主跳过所有插件激活，确保任意异常插件都不会导致面板无法打开或无法进入扩展中心卸载。

---

## 2. 插件包格式与 `manifest.json` 规范

无论是 GitHub 在线安装、本地上传 `.zip`，还是本地开发目录链接，插件根目录必须包含 `manifest.json` 和入口 JS 文件：

```text
/
├── manifest.json       # 必填：元数据、权限声明、配置项与扩展点配置
├── index.js            # 必填：ESM 入口文件（可打包自 TS/React/Preact/Vue/原生 JS）
├── style.css           # 可选：插件样式表（默认注入插件专属 ShadowRoot）
└── assets/             # 可选：图标、图片、音频等静态资源
```

### 2.1 `manifest.json` 完整 Schema

```json
{
  "manifest_version": 1,
  "id": "pomodoro-player",
  "name": "白噪音与番茄钟",
  "version": "1.0.0",
  "description": "跨模块常驻的白噪音播放器与番茄专注计时器",
  "author": "your-name",
  "homepage": "https://github.com/owner/dashbord-plugin-pomodoro",
  "min_host_version": "0.1.0",
  "entry": "index.js",
  "style": "style.css",
  "icon": "assets/icon.svg",
  "shadow_dom": true,
  "permissions": [
    "storage",
    "storage:secret",
    "notify",
    "tasks",
    "activity",
    "schedule:read",
    "schedule:write",
    "todos:read",
    "todos:write",
    "notes:read",
    "notes:write",
    "ai:invoke"
  ],
  "host_permissions": [
    "https://api.github.com/*",
    "https://music.example.com/*"
  ],
  "settings_schema": [
    {
      "key": "focus_minutes",
      "type": "number",
      "label": "单次专注时长（分钟）",
      "default": 25,
      "min": 5,
      "max": 120
    },
    {
      "key": "api_token",
      "type": "secret",
      "label": "外部服务 Token",
      "description": "使用宿主加密存储，受多端同步凭据开关保护"
    }
  ],
  "contributes": {
    "page": {
      "title": "专注空间",
      "icon": "headphones",
      "sub": "白噪音与番茄钟"
    },
    "widgets": [
      {
        "id": "mini-timer",
        "title": "番茄钟",
        "description": "快速开始专注并查看今日番茄数",
        "default_span": 4,
        "allow_side": true
      }
    ],
    "right_dock": {
      "title": "白噪音",
      "icon": "music",
      "default_width": 320,
      "persistent": true
    },
    "note_references": [
      {
        "kind": "session",
        "label": "引用番茄记录",
        "mode": "block"
      },
      {
        "kind": "track",
        "label": "引用白噪音曲目",
        "mode": "chip"
      }
    ]
  }
}
```

### 2.2 字段约束与权限列表

* **`id`**：`^[a-z0-9][a-z0-9-]{1,47}$`，全局唯一；不得与内置模块及保留路由（`home`、`projects`、`deploy`、`local`、`schedule`、`notes`、`rss`、`market`、`proxyd`、`tailscale`、`plugins`、`extensions`）冲突。
* **`version`**：遵循 SemVer（如 `1.0.0`），用于静态资源 URL 版本化防缓存与升级对比。
* **`min_host_version`**：安装/启用前与宿主版本比对；当宿主处于本地开发构建（`version == "dev"`，见 `cmd/dashbord/main.go`）时仅输出告警而不阻断安装。
* **`shadow_dom`**：布尔值，默认 `true`（宿主为每个挂载点创建 open ShadowRoot 并自动注入 `style.css`）；显式声明 `false` 时回退 Light DOM 挂载。
* **`settings_schema`**：可选声明式设置项数组，支持类型 `text` | `secret` | `number` | `boolean` | `select`（含 `options`），由宿主扩展中心统一渲染并持久化至 `plugin_kv`（`secret` 类型自动以 `secret=1` 加密落库），方便无独立 `page` 的插件快速拥有设置页。
* **`permissions`**（安装及升级扩容时向用户展示确认，后端逐接口校验）：
  * `storage` / `storage:secret`：读写插件隔离 KV 存储 / 加密敏感 KV
  * `notify`：发送通知中心消息与弹窗提醒
  * `tasks`：向顶栏任务托盘上报后台任务状态
  * `activity`：写入最近活动记录
  * `schedule:read` / `schedule:write`：读取日程 / 写入插件外部日程项或创建日程
  * `todos:read` / `todos:write`：读写待办事项
  * `notes:read` / `notes:write`：搜索笔记元数据 / 追加或新建 Markdown 笔记
  * `ai:invoke`：通过后端复用 Dashbord 已配置的 `internal/ai` 服务发起文本/流式补全（不暴露用户 API Key）
* **`host_permissions`**：URL 匹配模式（仅允许 `http://` 或 `https://`，如 `https://api.example.com/*`），用于后端跨域 `fetch` 代理白名单校验。

---

## 3. 安装、开发调试、更新与安全机制

### 3.1 三种安装与加载模式

1. **在线安装（GitHub 仓库模式，`source = "github"`）**
   * 用户输入 `owner/repo`、`owner/repo@v1.2.0` 或完整 GitHub URL。
   * 后端通过 `ProxyResolver`（自动复用 `proxyd` 代理）并**自动复用 `preferences` 中已配置的 GitHub Token**（若启用，见 `internal/syncer/adapters/preferences.go`）请求 GitHub API，规避未鉴权 60 次/小时限流并自然支持个人私有插件仓库：
     * **优先 Release 附件**：读取对应 Tag（或 Latest Release）中的 `.zip` 资产（推荐插件作者用 GitHub Actions 发布构建后的 `dist` 压缩包）。
     * **回退仓库 zipball**：若无 Release `.zip`，下载对应 Tag / 默认分支的 zipball，自动定位根目录或 `dist/` 下的 `manifest.json`。
   * 记录 `source = "github"`、`repo`、`ref`、`release_tag`，支持一键检查更新与原子升级。
2. **本地安装（上传 `.zip` 文件，`source = "local"`）**
   * 前端在「扩展中心 → 前端插件」拖拽或选择 `.zip` 上传至 `POST /api/plugins/preview/zip`。
   * 后端先解析预览 `manifest.json` 与权限清单，用户二次确认后落盘并启用；记录 `source = "local"`。
3. **本地开发链接模式（`source = "dev"`）**
   * 允许开发者在扩展中心绑定本机插件目录（如 `~/work/my-plugin/dist`，存入 `dev_path` 字段，**明确排除出多端同步**）。
   * 后端直接从 `dev_path` 读取 `manifest.json` 与静态文件，响应头固定返回 `Cache-Control: no-store`。
   * 扩展中心提供「热重载」按钮（后端生成新的 `reload_nonce` 并通过 SSE 广播 `plugins.changed`），前端以 `/plugins/{id}/{version}/index.js?v={nonce}` 重新 `import()`，彻底绕过浏览器 ESM 模块缓存。

### 3.2 升级与权限扩容复审

* 升级采用**目录双写原子切换**：先解压到 `~/.dashbord/plugins/<plugin_id>/<new_version>/`，数据库记录更新成功后再清理旧版本目录。
* **权限增量审计**：对比新旧版本的 `permissions` 与 `host_permissions`：
  * 若权限集合**未扩容**（无新增权限、无新增 host 白名单），允许直接完成升级并热重载；
  * 若存在**任意新增权限或 host 白名单**，升级预览接口返回 `perm_diff`，前端必须弹出二次确认弹窗，用户显式确认后才提交升级。

### 3.3 目录布局、鉴权托管与 SSRF 防护

* **落盘路径**：`~/.dashbord/plugins/<plugin_id>/<version>/`。
* **解压安全**：严格防御 Zip Slip（校验每个条目 `filepath.Clean` 后必须位于目标目录下，禁止软链接与绝对路径）；限制单包体积（默认 20 MB）、解压后总大小（默认 50 MB）和文件数上限（默认 500 个）。
* **静态资源托管鉴权（关键）**：当前 `internal/core/server.go` 中 `apiAuthMiddleware` 仅挂载在 `/api` 路由组下；`GET /plugins/{id}/{version}/*` **必须显式挂载同一套 `s.apiAuthMiddleware` 登录态保护**（禁止落入未鉴权的 `webui.Handler()`），同时返回 `X-Content-Type-Options: nosniff`；正式版本返回长效缓存头，`dev` 模式返回 `Cache-Control: no-store`。
* **跨域 `fetch` 代理安全（`/api/plugin-host/v1/{id}/fetch`）**：
  * 仅允许请求命中该插件 `granted_hosts`（基于 `host_permissions` 授权）的目标 URL。
  * **抗 DNS Rebinding 的 SSRF 防护**：必须在自定义 `net.Dialer` / `DialContext` 建连阶段校验解析后的真实目标 IP，默认拒绝回环地址（`127.0.0.1`、`::1`）、内网保留段（`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`、`169.254.0.0/16`、`fc00::/7`、`fe80::/10`）及多播/未指定地址，除非该插件已获得用户的显式本机例外授权（`allow_local_network = 1`，可审计、可随时撤销）。
  * **重定向复验**：自定义 `CheckRedirect`（最多 5 跳），每一跳重定向目标都必须重新通过 `granted_hosts` 白名单与内网 IP 校验，防止开放重定向绕过。
  * **体积与头隔离**：限制请求超时（默认 30s，上限 60s）与响应体上限（默认 10 MB），严禁透传面板 Cookie / Authorization 头。大体积流媒体（如长音频）建议打包在插件 `assets/` 或由 `<audio>` 直接播放远端 URL，不经 `/fetch` 缓冲。
  * **流式代理（`POST /fetch/stream`，SDK `ctx.net.fetch`）**：请求元数据（url/method/headers/timeout_ms）放在 URL 编码的 `X-Plugin-Fetch` 请求头，请求体为原始字节（≤ 32 MB）；成功时 HTTP 200，上游状态码、最终 URL 与响应头分别放在 `X-Plugin-Fetch-Status` / `X-Plugin-Fetch-Url` / `X-Plugin-Fetch-Headers`（base64 JSON 键值对，剔除 `Set-Cookie`），响应体逐块转发并 flush（不缓冲、不限大小）；没有 `X-Plugin-Fetch-Status` 的响应即宿主错误（JSON `{error}`），SDK 以 `TypeError` 拒绝。超时只约束到收到响应头为止，之后由浏览器端 `signal` 取消。白名单、SSRF、重定向复验与 `/fetch` 完全一致。
  * **完全网络访问**：`host_permissions` 允许 `<all_urls>`、`*://*/*`、`https://*/*`（主机为 `*`），安装预览给出醒目警告、权限面板标注「完全网络访问」；SSRF 防护不因此放宽，内网仍需 `allow_local_network`。

---

## 4. 数据模型设计（SQLite）

在 `internal/store/plugins.go` 中迁移以下 3 张表：

```sql
CREATE TABLE IF NOT EXISTS plugins (
    id                  TEXT PRIMARY KEY,
    name                TEXT NOT NULL,
    version             TEXT NOT NULL,
    description         TEXT NOT NULL DEFAULT '',
    author              TEXT NOT NULL DEFAULT '',
    source              TEXT NOT NULL,             -- github | local | dev
    repo                TEXT NOT NULL DEFAULT '',
    ref                 TEXT NOT NULL DEFAULT '',
    dev_path            TEXT NOT NULL DEFAULT '',  -- 仅 source='dev' 使用，不参与多端同步
    enabled             INTEGER NOT NULL DEFAULT 1,
    manifest_json       TEXT NOT NULL,
    granted_perms       TEXT NOT NULL DEFAULT '[]',
    granted_hosts       TEXT NOT NULL DEFAULT '[]',
    allow_local_network INTEGER NOT NULL DEFAULT 0,
    installed_at        DATETIME NOT NULL,
    updated_at          DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS plugin_kv (
    plugin_id   TEXT NOT NULL,
    key         TEXT NOT NULL,
    value_json  TEXT NOT NULL DEFAULT '',
    sealed      BLOB,
    secret      INTEGER NOT NULL DEFAULT 0,
    local_only  INTEGER NOT NULL DEFAULT 0,        -- 1 = 仅本机保存，不进入多端同步
    updated_at  DATETIME NOT NULL,
    PRIMARY KEY (plugin_id, key)
);

CREATE TABLE IF NOT EXISTS plugin_schedule_items (
    id          TEXT PRIMARY KEY,                  -- "plugin:<plugin_id>:<external_id>"
    plugin_id   TEXT NOT NULL,
    external_id TEXT NOT NULL,
    title       TEXT NOT NULL,
    start_at    DATETIME NOT NULL,
    end_at      DATETIME NOT NULL,
    all_day     INTEGER NOT NULL DEFAULT 0,
    remind_min  INTEGER NOT NULL DEFAULT 0,
    reminded_at DATETIME,
    done        INTEGER NOT NULL DEFAULT 0,
    link_tab    TEXT NOT NULL DEFAULT '',
    link_ref    TEXT NOT NULL DEFAULT '',
    updated_at  DATETIME NOT NULL,
    UNIQUE (plugin_id, external_id)
);
CREATE INDEX IF NOT EXISTS idx_plugin_sched_range ON plugin_schedule_items(start_at, end_at);
```

### 4.1 关键存储约束

* **派生运行态 `install_state`（不落库，接口按磁盘实况计算）**：
  * `ready`：磁盘文件就绪，可正常激活；
  * `pending_download`：`source = "github"` 且数据库有记录（如多端同步拉回），但本机 `~/.dashbord/plugins/<id>/<version>/` 尚未下载；
  * `local_only`：`source = "local"` 且本机缺少文件（如另一台设备通过 zip 安装后同步了清单）；
  * `missing_dev_dir`：`source = "dev"` 但 `dev_path` 不存在或缺少 `manifest.json`。
* **KV 容量与同步保护**：同步键与 `local_only` 键分别计量——同步键单值上限 **`256 KB`**、单插件总量 **`10 MB`**（会进 outbox 与对象存储，保持精简）；`local_only` 键单值上限 **`4 MB`**、单插件总量 **`64 MB`**（只在本机，适合缓存与历史）；`local_only = 1` 的写入不触发 `RecordSyncChange`；若已有同步 key 被改为 `local_only = 1`，需同时发出对应同步墓碑以保持远端收敛。
* **日程项生命周期**：`schedule.ExternalSource` 查询 `plugin_schedule_items` 时自动关联 `plugins.enabled = 1`（停用插件后其外部日程立即隐藏且停止提醒）；卸载插件时默认清理该插件的 `plugin_schedule_items`。

---

## 5. 后端 API 协议设计

### 5.1 插件管理接口

| 方法与路径 | 说明 |
| :---- | :---- |
| `GET /api/plugins` | 获取已安装插件列表（含 `manifest`、启用状态、来源、版本、`granted_perms`、`granted_hosts`、`allow_local_network` 及派生 `install_state`） |
| `POST /api/plugins/preview/zip` | 上传 `.zip` 解析并返回 `manifest`、权限清单与 `install_token` |
| `POST /api/plugins/preview/github` | 解析 GitHub 仓库 Release / Ref（复用 `ProxyResolver` 与 GitHub Token），返回 `manifest`、权限清单（升级时附 `perm_diff`）与 `install_token` |
| `POST /api/plugins/install` | 用户确认权限后根据 `install_token` 落盘安装并发布 `plugins.changed` |
| `POST /api/plugins/dev/link` | 绑定本机开发目录（`dev_path`），校验 `manifest.json` 后以 `source = "dev"` 注册 |
| `POST /api/plugins/{id}/reload` | 针对 `dev` 插件重新读取 `manifest.json`、递增 `reload_nonce` 并广播 `plugins.changed` |
| `POST /api/plugins/{id}/download` | 为处于 `pending_download` 状态的同步 GitHub 插件拉取静态产物到本地目录 |
| `POST /api/plugins/{id}/toggle` | 启用或停用插件（停用时清理该插件仍处于 `running` 的后台任务） |
| `POST /api/plugins/{id}/update` | 对 GitHub 来源插件检查更新；若无权限扩容可直接应用，若扩容返回 `perm_diff` 与 `install_token` 待确认 |
| `PUT /api/plugins/{id}/permissions` | 调整插件授权（如撤销/开启 `allow_local_network` 或细粒度开关可选权限） |
| `DELETE /api/plugins/{id}` | 卸载插件（自动清理 `plugin_schedule_items`；可选 `?purge_data=true` 一并清理 `plugin_kv`） |
| `GET /plugins/{id}/{version}/*` | **受 `apiAuthMiddleware` 保护**的插件静态托管（ESM / CSS / 资源文件） |

### 5.2 宿主数据与基础设施接口（`/api/plugin-host/v1/{id}/...`）

所有接口均校验插件存在、已启用且具备对应 `granted_perms`：

1. **KV 存储（`storage` / `storage:secret`）**：`GET /kv`、`GET/PUT/DELETE /kv/{key}`（支持 `secret` 与 `local_only` 参数，校验同步键 256 KB 单键 / 10 MB 总量、`local_only` 键 4 MB 单键 / 64 MB 总量；`GET /kv` 返回两类用量，变更后广播 `plugins.kv_changed`）。
2. **受限跨域代理（`host_permissions`）**：`POST /fetch`（自动走 `ProxyResolver` + DialContext SSRF 防护 + 重定向复验）。
3. **通知、任务与活动（`notify` / `tasks` / `activity`）**：`POST /notify`、`POST /tasks`、`PATCH /tasks/{taskId}`、`POST /activity`，统一发布至 `events.Bus` 与 SSE 流；插件任务标记归属 `plugin:<id>`，插件停用/卸载或长时间无心跳时自动标记 `cancelled` 避免僵尸任务常驻顶栏。
4. **日程与待办（`schedule:*` / `todos:*`）**：日程/待办 CRUD + `PUT/DELETE /schedule/external/{externalId}`（接入 `schedule.ExternalSource`，关浏览器后后端仍可到点提醒）。
5. **笔记读写（`notes:read` / `notes:write`）**：`GET /notes`（仅返回元数据，不泄露加密笔记正文）、`POST /notes`、`POST /notes/{noteId}/append`（复用 `CreateFromMarkdown` 与 `Append`；对已锁定的加密笔记返回 `423 Locked`，严禁绕过解锁状态）。
6. **AI 能力转发（`ai:invoke`，Phase 2/3）**：`POST /ai/complete`（复用 `internal/ai`，由后端注入用户已配置的 Provider/Model/API Key，插件侧仅传 `messages` / `system` / `max_tokens`）。
7. **工作台布局与侧栏顺序（`internal/workspace/layout.go`）**：识别 `plugin:<plugin_id>:<widget_id>` 块 ID；在 `Merge()` 中对尚未在本机落盘（`pending_download`）或暂时停用的已知插件块保留原位置、列宽与侧栏归属，重新启用或拉取后自动归位。

---

## 6. 前端运行时、SDK 与 UI 融合设计

### 6.1 插件入口契约与生命周期管理

插件入口 `index.js` 须导出标准生命周期函数：

```ts
export function activate(ctx: DashbordPluginContext): CleanupFn | Promise<CleanupFn | void>
export function deactivate?(): void | Promise<void> // 可选补充清理钩子
```

* **激活策略**：面板鉴权通过后，宿主通过 `GET /api/plugins` 获取所有 `enabled === true && install_state === 'ready'` 的插件，以 `Promise.allSettled` **异步并行加载并执行 `activate(ctx)`**（除非 URL 带 `?safe_mode=1`）。
* **错误隔离**：单个插件加载超时、抛错或渲染崩溃仅将该插件标记为 `runtime_error` 并在其容器内展示降级错误卡，绝不影响宿主壳层或其他插件。
* **卸载与热重载清理**：停用、卸载、版本升级或 `dev` 热重载时，运行时按序执行：
  1. 卸载该插件所有活跃 UI 挂载点（调用各自的 `unmount()`，移除对应 ShadowRoot / 节点）；
  2. 注销该插件注册的页面导航、小组件、RightDock、笔记引用、⌘K 命令、事件监听器及设置面板；
  3. 调用 `activate` 返回的 `cleanup()` 与可选 `deactivate()`；
  4. 移除该插件注入的 Light DOM `<link data-plugin-id="...">`（如有）。

### 6.2 `DashbordPluginContext` 核心类型

```ts
export type CleanupFn = () => void

export interface MountProps<T = Record<string, unknown>> {
  /** 默认指向宿主创建的 open ShadowRoot 内挂载容器；manifest.shadow_dom === false 时为 Light DOM 元素 */
  container: HTMLElement
  ctx: DashbordPluginContext
  theme: 'light' | 'dark'
  data?: T
}

export interface PageNavItem {
  id: string
  label: string
  icon?: string
  badge?: number
  section?: string
}

export interface NoteSnapshotPayload {
  card?: {
    title: string
    subtitle?: string
    badge?: string
    cover?: string
    url?: string
    metrics?: { label: string; value: string; tone?: 'ok' | 'warn' | 'error' | 'muted' }[]
    summary?: string
    /** 纯数据趋势点数组，由后端安全生成适配主题的 SVG（禁止直接传原始 svg 字符串） */
    sparkline?: { points: number[]; tone?: 'ok' | 'warn' | 'error' | 'info' }
    updatedAt?: string
  }
  /** 可选自定义静态 HTML，发布态由后端经严格 bluemonday 白名单净化 */
  html?: string
}

export interface NoteRefHandler {
  search: (query: string) => Promise<{ id: string; title: string; subtitle?: string; data?: unknown }[]>
  toMarkdown?: (item: { id: string; title: string; data?: unknown }) => Promise<string> | string
  mount?: (props: MountProps<{ ref: string; snapshot?: NoteSnapshotPayload }>) => CleanupFn | void
  renderSnapshot?: (ref: string) => Promise<NoteSnapshotPayload>
  onChipClick?: (ref: string) => void
}

export interface DashbordPluginContext {
  readonly pluginId: string
  readonly version: string
  readonly assetBaseUrl: string

  // UI 扩展点注册
  registerPage(mount: (props: MountProps<{ tab?: string; ref?: string }>) => CleanupFn | void): void
  /** 可选：让多视图插件页原生接入 Dashbord 二级侧栏与顶栏面包屑 */
  setPageNav(items: PageNavItem[], activeId: string, onSelect: (id: string) => void): void
  registerWidget(widgetId: string, mount: (props: MountProps<{ span: number; inSide: boolean }>) => CleanupFn | void): void
  registerRightDock(mount: (props: MountProps<{ width: number; collapsed: boolean }>) => CleanupFn | void): void
  registerSettings(mount: (props: MountProps) => CleanupFn | void): void
  registerNoteReference(kind: string, handler: NoteRefHandler): void
  registerCommands(items: { id: string; title: string; sub?: string; run: () => void }[]): void
  setRightDockBadge(badge: { text?: string; pulse?: boolean; tone?: 'ok' | 'info' | 'warn' | 'error' } | null): void

  // 主题、路由与多标签页协作
  getTheme(): 'light' | 'dark'
  onThemeChange(cb: (theme: 'light' | 'dark') => void): CleanupFn
  navigate(target: { module?: string; tab?: string; ref?: string }): void
  /** 基于 BroadcastChannel / Web Locks 的多标签页选主原语，防止重复轮询、重复通知与叠音 */
  isLeaderTab(): boolean
  runAsLeader(taskKey: string, fn: (signal: AbortSignal) => void | Promise<void>): CleanupFn
  /** 按插件已授权权限过滤转发宿主 SSE 变更事件（如 schedule.changed / notes.changed / todos.changed） */
  onHostEvent(type: string, cb: (payload: unknown) => void): CleanupFn

  // 持久化 KV 与同步通知
  storage: {
    get<T = unknown>(key: string): Promise<T | null>
    set(key: string, value: unknown, opts?: { secret?: boolean; localOnly?: boolean }): Promise<void>
    remove(key: string): Promise<void>
    keys(): Promise<string[]>
    /** 监听来自本机其他标签页或多端同步拉回的 KV 变更 */
    onChange(cb: (ev: { keys: string[]; source: 'local' | 'sync' }) => void): CleanupFn
  }

  // 宿主基础设施能力
  fetch(url: string, init?: {
    method?: string
    headers?: Record<string, string>
    body?: string
    responseType?: 'text' | 'json' | 'base64'
    timeoutMs?: number
  }): Promise<{ status: number; headers: Record<string, string>; body: any }>

  notify(input: { severity?: 'info' | 'ok' | 'warn' | 'error'; title: string; detail?: string; tab?: string; ref?: string }): Promise<void>
  tasks: {
    start(input: { title: string; stage?: string; tab?: string; ref?: string }): Promise<string>
    update(taskId: string, patch: { status?: 'running' | 'success' | 'error' | 'cancelled'; stage?: string; message?: string }): Promise<void>
  }
  activity: {
    log(input: { summary: string; detail?: string; severity?: 'info' | 'ok' | 'warn' | 'error'; tab?: string; ref?: string }): Promise<void>
  }
  schedule: {
    listEvents(fromISO: string, toISO: string): Promise<any[]>
    createEvent(ev: Record<string, unknown>): Promise<any>
    upsertExternalItem(externalId: string, item: { title: string; startAt: string; endAt: string; allDay?: boolean; remindMin?: number; done?: boolean; tab?: string; ref?: string }): Promise<void>
    deleteExternalItem(externalId: string): Promise<void>
  }
  todos: {
    list(params?: Record<string, string>): Promise<any[]>
    create(todo: Record<string, unknown>): Promise<any>
    update(id: string, patch: Record<string, unknown>): Promise<any>
    remove(id: string): Promise<void>
  }
  notes: {
    search(q: string): Promise<{ id: string; title: string; parent_id: string; locked: boolean }[]>
    create(input: { parentId?: string; title: string; markdown: string }): Promise<any>
    append(noteId: string, markdown: string): Promise<any>
  }
  ai?: {
    complete(input: { system?: string; prompt: string; maxTokens?: number }): Promise<{ text: string; model: string }>
  }
}
```

### 6.3 样式隔离与 Design Token 契约

* **默认 Shadow DOM 隔离**：宿主为每个插件挂载点（Page / Widget / RightDock / NoteBlock / Settings）创建 `attachShadow({ mode: 'open' })`，自动在 ShadowRoot 内注入基础盒模型重置及插件的 `style.css`，杜绝插件样式污染宿主或其他插件；卸载时随宿主容器销毁自动回收。
* **复用 Dashbord 现有主题变量**：Dashbord 在 `web/src/index.css` 中定义的语义化 CSS Custom Properties（`--color-canvas`、`--color-page`、`--color-surface`、`--color-ink`、`--color-body`、`--color-muted`、`--color-hairline`、`--color-primary`、`--color-tone-*`、`--radius-*`、`--shadow-*`、`--font-sans`、`--font-mono`）天然穿透 Shadow DOM 并在亮暗主题切换时自动更新，作为插件官方推荐的视觉契约。
* **Light DOM 回退**：若插件依赖宿主全局样式或特殊外部库，可在 `manifest.json` 设置 `"shadow_dom": false`，由宿主以 `<link rel="stylesheet" data-plugin-id="...">` 注入并在卸载时移除。

### 6.4 Shell 导航整合与路由防竞态

* **统一「扩展中心」入口**：将现有「外部工具（`ConnectorsModal`）」与「前端插件管理」整合为统一的 **扩展中心**（两个 Tab：`外部连接器` | `前端插件`），避免左侧 Rail 图标泛滥；每张插件卡片均支持启用/停用、升级、权限查看、设置抽屉（渲染 `settings_schema` 或 `registerSettings`）及卸载操作。
* **插件 Page 与二级侧栏**：拥有 `contributes.page` 的插件自动进入左侧 Rail（支持 `sidebarOrder` 拖拽排序），默认以纯主内容区（bleed 模式）渲染；若插件调用了 `ctx.setPageNav(...)`，则原生接入 Dashbord 二级侧栏与顶栏面包屑。
* **URL Hash 首屏加载竞态修复（`web/src/shell/hash.ts`）**：当用户直接打开或刷新 `#pomodoro-player/stats` 时，在 `/api/plugins` 清单返回前保留待解析的目标路由，待插件清单加载完毕后再决定激活该插件页或回退到 `home`，避免刷新跳回工作台。

### 6.5 全局右侧常驻 Dock 交互规范

* 在 `AppShell` 中与 `<main>` 并列挂载 `<RightDockHost />`（位于 `TickerBar` 上方），无插件注册时占用 `0px`。
* **三态**：展开态（默认 `320px`，可拖宽 `260px–480px`）、收起态（右侧 `44px` 窄图标条，展示多插件切换图标与徽标/脉冲状态）、窄屏自适应（`< 1024px` 切换为右侧悬浮抽屉）。
* **保活**：`persistent: true` 的插件在收起或切换标签时通过 CSS 隐藏而不调用 `unmount()`，确保音频播放与倒计时不中断。
* **与现有右下角浮层防遮挡**：`<RightDockHost />` 实时向 `:root` 发布 CSS 变量 `--right-dock-w`（收起态 `44px` / 展开态实时宽度 / 无插件 `0px`），`App.tsx` 中的 `CornerDock`（`TerminalDock`、`AudioFloatingDock`）与 `Toast` 统一采用 `right: calc(var(--right-dock-w, 0px) + 1rem)` 避让，彻底消除遮挡。

### 6.6 笔记引用编辑态与发布态渲染

* **编辑态**：接入 Tiptap `/` 斜杠菜单与搜索浮层，支持静态 Markdown、行内胶囊（`<span data-plugin-chip="id:kind" data-ref="...">...</span>`）和块级卡片（单行紧凑格式 `<div data-plugin-block="id:kind" data-ref="..." data-snapshot="base64url"></div>`）。单块 `data-snapshot` 经 Base64URL 编码并硬限 **`16 KB`**，避免引号/换行破坏 goldmark 解析或撑爆笔记同步体积；插件停用或卸载时自动解码 `data-snapshot` 降级渲染为静态灰卡。
* **纯 Markdown 导出兼容**：当笔记以 `.md` 格式发布到远端主机时，自动剥离 `data-snapshot` 属性并替换为简洁可读的 Markdown 摘要文本，保证导出 `.md` 的可读性。
* **HTML 发布态安全渲染**：
  * 点击发布前前端并发调用已启用插件的 `renderSnapshot(ref)`（3 秒超时，失败回退既有快照）；后台/非交互发布直接回退至笔记已保存的快照。
  * 后端 `internal/modules/notes/rich.go` 与 `render.go` 优先渲染标准 `.note-plugin-card`（自动适配 6 套发布主题与暗黑模式）；其中趋势图仅接收 `sparkline.points` 数值数组并由 Go 后端安全生成内联 SVG，**不接受插件传入的原始 `<svg>` 字符串**。
  * 若提供可选 `html` 字段，经项目已引入的 `github.com/microcosm-cc/bluemonday` 严格白名单净化后嵌入，完全兼容加密笔记发布流程。

---

## 7. 多端同步与备份归属决策（严格遵循 `AGENTS.md`）

| 数据实体 | 同步归属 | 说明 |
| :---- | :---- | :---- |
| `plugins`（`github` / `local` 来源的清单、版本、启用态与授权） | **新增独立同步模块 `plugins`** | 同步仓库/版本/启用态/`granted_perms`/`granted_hosts`；不覆盖本机 `allow_local_network` 例外；换机后派生 `pending_download` 提示一键拉取 GitHub 插件，`local` zip 标记为 `local_only` |
| `plugins`（`source = "dev"` 及 `dev_path`） | **明确排除（不同步）** | 仅限本机开发目录绑定，按 `AGENTS.md` §1.1 规则 3 排除 |
| `plugin_kv`（`local_only = 0`） | **归属 `plugins` 同步模块** | 按 `(plugin_id, key)` 独立实体合并；`secret = 1` 严格受 `sync_credentials` 控制，关闭时不上传且合入时保留本机已有凭据 |
| `plugin_kv`（`local_only = 1`） | **明确排除（不同步）** | 本机缓存或高频运行态（如播放进度、本机音量），防止污染 `sync_outbox` 与 R2 配额 |
| `plugin_schedule_items` | **明确排除（不同步）** | 插件运行态外部日程投影，由各端插件自行刷新生成 |
| `~/.dashbord/plugins/` 静态文件 | **明确排除（不同步）** | 可再生安装产物，由 GitHub 源在目标端一键重新拉取 |
| 插件通知 / 任务 / 活动流水 | **明确排除（不同步）** | 运行态流水，与现有活动中心同步规则一致 |

### 7.1 `AGENTS.md` 8 项检查清单落实要点

1. **Outbox 写入钩子与自然键一致**：统一使用 `SyncDeterministicUUID5` 生成实体 ID（`plugin-meta:<plugin_id>` 与 `plugin-kv:<plugin_id>:<key>`）；所有本地写操作均传入同一自然键，`dev` 插件与 `local_only=1` KV 严禁写入 Outbox。
2. **严格防回环（0 字节收敛）**：同步引擎调用的 `SyncUpsertPlugin*` / `SyncDeletePlugin*` / `SyncUpsertPluginKV` 严禁回调 `RecordSyncChange`；Device B 拉回 `pending_download` 插件时保留远端 `enabled` 状态、**严禁因缺文件而自动写回 `enabled = 0`**；导出 payload 剔除 `dev_path`、`install_state`、`allow_local_network` 等本机字段。
3. **跨模块弱引用与布局保护**：`preferences` 同步 `workbench_layout` 和 `sidebar_order` 时，即使目标设备尚未下载插件静态文件（`pending_download`）或未启用 `plugins` 同步，`workspace/layout.go` 的 `Merge()` 与 `sidebarOrder.ts` 均须保留已记录的 `plugin:*` ID，避免跨模块同步顺序导致首页小组件与侧栏排序丢失。
4. **凭据隔离**：`plugin_kv.secret = 1` 仅在 `opts.IncludeCredentials == true` 时导出明文（经同步端到端加密上传）；关闭时仅同步非敏感元数据或跳过敏感项，远端合入时绝不清空本机已存在的加密值。
5. **离线并发收敛**：`ApplyRemote` 在 `base != nil && base.LocalDirty` 时遵守 HLC 比较与按字段合并（`plugins` 元数据与各 `plugin_kv` 键独立合并，避免修改一个 KV 覆盖其他键）。
6. **快照与整机备份往返**：完整实现 `ExportAll` / `ExportEntity` / `ApplyRemote` / `RestoreSnapshot`，支持按时间点回滚与整机按模块恢复（恢复后 GitHub 插件自动进入 `pending_download` 一键恢复）。
7. **实时刷新（SSE）与 UI 文案**：在 `internal/syncer/engine.go` 的 `emitModuleChanged` 发出 `plugins.changed` / `plugins.kv_changed` 事件，前端运行时自动刷新扩展中心并触发受影响插件的 `ctx.storage.onChange({ source: 'sync' })`；同步更新 `web/src/components/SyncSettingsPanel.tsx` 的 `MODULE_META` 说明。
8. **同步回归测试**：在 `internal/syncer/adapters/plugins_test.go` 补充双设备模拟同步测试，覆盖：双向增删改、`dev` 与 `local_only` 排除、`pending_download` 0 字节防回环、`sync_credentials` 开关隔离、离线并发冲突、跨模块布局保留以及快照/整机备份往返。

---

## 8. 分期实施路线图

* **Phase 1（核心底座、开发体验与最小闭环）**
  * 后端：`plugins` / `plugin_kv` 表（含 `dev_path`、`local_only`、`granted_hosts`、`allow_local_network`）、本地 `.zip` / GitHub（复用 `ProxyResolver` + GitHub Token） / `dev` 目录链接安装、权限扩容比对、受 `apiAuthMiddleware` 保护的静态托管、KV（同步键 256 KB / 10 MB、本机键 4 MB / 64 MB 分别限额）与抗 DNS Rebinding SSRF 代理、通知/任务/活动 API。
  * 前端：统一「扩展中心」（外部连接器 | 前端插件）、ESM 并行加载器与生命周期清理、默认 Shadow DOM 容器与 Design Token 契约、`?safe_mode=1` 安全模式、URL Hash 延迟解析修复 + 官方类型定义（`dashbord-plugin-sdk.d.ts`）与 1 个演示插件。
* **Phase 2（工作台融合、右侧常驻 Dock 与生态能力）**
  * 布局与交互：`workspace/layout.go` 支持 `plugin:*` Widget 持久化与首页网格渲染、`AppShell` 全局 `RightDockHost`（三态 + 保活 + 多插件切换 + `--right-dock-w` 避让 `CornerDock`/Toast）、插件页可选 `ctx.setPageNav` 二级侧栏、⌘K 命令注册。
  * 能力扩展：`settings_schema` 声明式设置渲染 + `ctx.registerSettings`、`ctx.storage.onChange` / `ctx.onHostEvent` / `ctx.isLeaderTab` 多标签页协作、后端 `ai:invoke` 转发接口。
* **Phase 3（日程/笔记生态互通与多端同步）**
  * 生态互通：`plugin_schedule_items` 接入 `schedule.ExternalSource`（含停用隐藏与卸载清理）、日程/待办/笔记写入 API（加密笔记返回 `423 Locked`）、Tiptap 插件引用节点（`16 KB` `base64url` 紧凑快照 + `.md` 导出剥离）与发布态安全渲染（`.note-plugin-card` + 后端安全 `sparkline` SVG + `bluemonday` 净化）。
  * 多端同步：新增 `plugins` 同步适配器、换机 `pending_download` 一键拉取交互、`SyncSettingsPanel` 登记及双设备全量回归测试。

---

## 9. 实施状态（2026-12-04，分支 `feat/plugins`）

Phase 1–3 已全部落地：

* **后端**：`internal/plugins`（manifest 校验与权限 diff、zip 安全解压、GitHub Release/zipball 下载、SSRF 防护 fetch、管理 API、宿主 API、静态托管、任务/日历条目）、`internal/store/plugins.go`（三张表、KV 限额与加密）、`internal/syncer/adapters/plugins.go`（`plugins` 同步模块，分组字段合并）、`workspace` 保留 `plugin:*` 布局 ID、笔记插件引用的发布渲染与 `.md` 摘要。
* **前端**：`web/src/plugins/`（注册表、并行加载运行时、上下文、Shadow DOM 挂载、扩展中心「前端插件」、插件页面保活 + `setPageNav`、右侧 Dock 三态/窄屏抽屉/`--right-dock-w`、工作台组件、⌘K 命令）、`hash.ts` 首屏竞态修复、Tiptap 插件 chip/block 节点与发布前快照刷新、日程中的插件条目。
* **交付物**：`sdk/dashbord-plugin-sdk.d.ts`（`make plugin-sdk` 生成）、开发文档 `docs/plugins.md`、演示插件 `examples/plugins/pomodoro-player`（`make plugin-example` 打包）。
* **测试**：`internal/plugins/plugins_test.go`、`internal/syncer/adapters/plugins_test.go`（双设备：双向增删改、dev/local_only 排除、0 字节收敛、凭据开关、离线并发字段合并、布局保留、整机备份与快照回滚）、`internal/workspace`、`internal/modules/notes` 插件卡片安全渲染；无头 Chrome 端到端验证了演示插件的页面、组件、Dock、笔记引用与扩展中心。

* **端到端验证（2026-12-04）**：两台独立实例经 S3 兼容存储同步——A 写入插件数据、收回权限后，B 已打开的插件页面经 `storage.onChange({source:'sync'})` 实时刷新、权限同步；B 停用插件后 A 的页面实时卸载；`local_only` 键只留在本机；二次同步 pushed/pulled 均为 0。笔记点「发布」先刷新插件快照，再经真实 SFTP 写出 `.html`（静态卡片、无 `data-snapshot`）与 `.md`（引用块摘要）。此轮修复：同步拉取同时停用插件时，`storage.onChange` 会先于停用到达导致 403——现在等插件列表刷新后只通知仍启用且有 `storage` 权限的插件。
* **逐节核对（2026-12-04）**：§1 安全模式与权限定位、保留 ID ✔；§2 manifest 全字段与权限 ✔；§3 GitHub（Release 优先 / zipball 回退 / Token / 代理）、zip、dev（`no-store`、`reload_nonce`）、升级 `perm_diff`、Zip Slip 与限额、鉴权托管 + `nosniff`、SSRF（拨号期校验、重定向逐跳复查）✔；§4 三张表、`install_state` 四态、KV 限额、`local_only` 墓碑、停用隐藏日程 ✔；§5 管理接口与宿主接口全部（含任务停用/卸载/热重载取消与心跳回收、`ai/complete`、加密笔记 423、布局保留）✔；§6 生命周期与错误隔离、ctx 全部方法、Shadow DOM / Light DOM、扩展中心、Rail 与 `setPageNav`、hash 竞态、RightDock 三态与 `--right-dock-w`、笔记引用编辑态 / `.md` / HTML 发布 ✔；§7 同步归属与 8 项清单 ✔（适配器测试 + 双实例端到端）。核对中补齐两处：`todos.changed` 宿主事件（待办写入与同步拉取时发出，需 `todos:read`，不进活动流），以及笔记引用的「插入为 Markdown 文本」（`NoteRefHandler.toMarkdown`）。
* **右侧 Dock 契约（2026-12-04）**：`registerRightDock` 的 `data = { width, collapsed }` 改为实时对象——拖宽、收起、展开时原地更新并派发 `db-data-change`，不重新挂载（此前拖宽会触发重新挂载，打断白噪音）。浏览器验证 1440 / 1100 / 1023 / 700 px：拖宽到 444px、拖窄到最小 260px（演示插件切换紧凑布局）、收起为 44px 且 `collapsed=true`、再展开，始终是同一挂载节点；< 1024px 为悬浮抽屉，只占 44px。
* **可重复的端到端检查**：`make e2e-plugins`（`scripts/e2e-plugins.mjs`）。全新两个实例经内置 S3 替身同步，无头 Chrome 跑 44 项按章节标注的检查（§1.1 安全模式、§3 安装 / dev 链接 / 托管 / `allow_local_network` 开关、§2.2 `settings_schema` 表单与 §6.2 `registerSettings`、§6.4 ⌘K 命令与 URL 子视图切换、§6.2–§6.6 页面 / 保活 / onChange / Dock 实时数据与 600–1920px 宽度、笔记插入与发布前快照刷新、§7 双设备数据 / 权限 / 停用 / local_only / 0 字节收敛、全程无控制台错误）；Go 侧为 `go test ./...`。
* **URL ↔ 插件子视图**：e2e 发现已保活的插件页在地址变为另一子视图（前进后退、通知 / ⌘K 链接）时不会切换——现在宿主在页面激活时把地址中的子视图交给 `setPageNav` 的 `onSelect`，并把插件自己的切换用 `replaceState` 写回地址。
* **方案追溯检查**：`make plan-check`（`scripts/plan-check.mjs` + `docs/plans/plugin-plan-coverage.json`）把 §1–§8 的 62 条要求逐条映射到 Go 测试与 e2e 检查：任一章节无要求、任一要求无可执行测试、任一测试缺失或失败都会失败；`make plan-check-e2e` 另跑浏览器套件并要求每条映射的检查通过。补齐的测试：保留 ID、GitHub zipball 回退、更新流程（不扩权直接应用 / 扩权待确认）、`ai/complete`、任务心跳回收、静态托管鉴权、`kv_changed` 事件、fetch 头隔离 / 超时 / 体积上限、运维模块不暴露、同步键改为 `local_only` 的墓碑。
