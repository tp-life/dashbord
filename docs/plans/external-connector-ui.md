# Dashbord 外部连接器动态 UI 注入架构设计方案

## 1. 背景、目标与架构定位

### 1.1 问题背景

Dashbord 当前有两类扩展机制：

1. **外部连接器（`internal/connector`、`internal/integrations/*`、`web/src/modules/registry.ts`）**：
   - 用于管理独立运行的外部程序（目前为 `proxyd`、`tailscale`）。
   - 局限在于**前后端均在编译期写死在 Dashbord 主仓库中**：每接入一个外部程序，都必须在 Go 后端编写 `Integration` 实现并在前端 `web/src/modules/` 手写完整 React 页面与工作台组件。
2. **前端插件（`internal/plugins`、`web/src/plugins/`）**：
   - 已经具备成熟的动态 UI 注入运行时（原生 ES Module + Shadow DOM + `DashbordPluginContext`，支持注册页面、二级侧栏 `setPageNav`、工作台 Widget、右侧常驻面板、⌘K 命令与笔记引用）。
   - 但前端插件没有自己的后端进程，业务数据受限于宿主的键值存储 `ctx.storage`。

### 1.2 核心目标

让**外部程序能够自行托管并向 Dashbord 注入 UI 界面**，实现「后端逻辑与数据存储完全归外部程序自主掌控，Dashbord 只负责连接代理、进程托管、宿主壳层集成与权限治理」：

* **支持动态添加任意外部连接器**：用户只需在扩展中心填写外部程序地址与可选凭据，Dashbord 后端主动拉取清单即可发现其页面、组件与能力，无需修改 Dashbord 源码。
* **外部 UI 自由操作原始程序存储**：注入的 UI 通过 Dashbord 后端同源反代通道直接读写原始外部程序的 API（JSON / 表单 / 文件上传 / SSE / WebSocket），业务数据的存储（数据库、文件、配置等）完全由原始程序负责。
* **兼容并渐进支持现有内置连接器**：架构上允许 `proxyd`、`tailscale` 等内置 Go 连接器按需由上游暴露的外部 UI 覆盖，缺省平滑回退到内置 React UI；首期保持 `proxyd` / `tailscale` 现有界面不变，聚焦通用框架与官方示例落地。
* **复用现有前端插件运行时**：ESM + Shadow DOM 作为默认 UI 承载底座，使外部连接器界面与 Dashbord 主题、二级侧栏、工作台和命令面板原生融合；同时支持 **iframe 兜底模式**，兼容已有完整独立 Web 后台的外部程序。

### 1.3 与「前端插件」的边界划分

| 维度 | 前端插件（`plugins`） | 外部连接器（`connectors`） |
| --- | --- | --- |
| 后端进程 | 无（纯浏览器侧 ESM + 宿主代理） | 独立运行的服务进程（本机 / 局域网 / 远程） |
| 业务数据存储 | Dashbord 宿主 `ctx.storage`（受配额约束） | **原始外部程序自主存储**（数据库、磁盘、配置等） |
| UI 托管方式 | 静态包安装到 `~/.dashbord/plugins` | 外部程序自身托管，Dashbord 同源反代并缓存清单 |
| 进程管理 | 无 | 支持绑定系统服务（systemd/launchd/brew/docker）或由 Dashbord 直接启动命令拉起 |
| 典型场景 | 番茄钟、热力图、轻量效率小工具 | 代理核心、下载器、自研守护进程、HomeLab 管理后台 |

### 1.4 安全与信任模型

沿用 Dashbord 前端插件的**同页信任模型（Obsidian 风格）**：

* **信任前提**：ESM 模式下的连接器 UI 与面板运行在同源页面，启用即代表用户信任该外部程序；只应接入用户自己运行或可信来源的外部程序。
* **权限边界**：
  - 连接器 UI **默认免授权**享有全部 UI 扩展点以及 `ctx.connector` 专属通道（仅限反代访问**它自己绑定的那一个上游外部程序**，含 HTTP/SSE/WebSocket 与关联服务控制）。
  - 连接器 UI 如需访问 Dashbord 跨模块宿主能力（通知、任务托盘、活动、日程、待办、笔记、AI、KV 存储、或除自身之外的第三方域名 `ctx.net.fetch`），必须在清单中声明 `permissions` / `host_permissions`，由用户在接入或清单增权时显式批准，且可随时撤销。
* **凭据与网络隔离**：上游认证凭据（Bearer Token / Basic Auth / 自定义 Header）仅加密保存在 Dashbord 后端，由反代自动注入，浏览器端永不接触明文凭据；同时外部程序无需开放公网或配置 CORS。
* **iframe 同源提示**：`iframe` 模式经 Dashbord 同源反代解决远程访问与鉴权问题；默认启用 `sandbox="allow-scripts allow-forms allow-downloads allow-popups"`（不默认授予 `allow-same-origin`，仅当上游 Web 应用依赖本地存储/同源特性且清单显式声明 `allow_same_origin: true` 时在接入页醒目提示并由用户确认）。
* **安全模式逃生舱**：URL 携带 `?safe_mode=1` 时同时跳过所有前端插件与动态连接器 ESM 的激活，确保异常外部脚本不会阻塞面板进入扩展中心禁用或移除该连接器。

---

## 2. 外部连接器发现协议与清单规范

### 2.1 Pull 发现机制

用户在扩展中心填写外部程序的 `base_url`（如 `http://127.0.0.1:9090`）、可选清单路径（默认 `/.well-known/dashbord-connector.json`）与可选认证凭据。Dashbord 后端携带凭据请求：

```http
GET <base_url><manifest_path>
Accept: application/json
```

外部程序返回清单 JSON（大小上限 `256 KiB`），并建议返回 `ETag` 或清单内的 `ui.revision` / `version` 用于变更检测。

### 2.2 清单完整 Schema（`dashbord-connector.json`）

清单结构与 `internal/plugins/manifest.go` 高度同构，直接复用 `Contributes`、`SettingField` 与 `permissions` 定义，新增连接器专属字段（`health_path`、`api_prefix`、`ui`、`services`）：

```json
{
  "manifest_version": 1,
  "id": "my-tool",
  "name": "My Tool",
  "version": "1.2.0",
  "description": "本地自研外部工具",
  "author": "your-name",
  "homepage": "https://github.com/owner/my-tool",
  "min_host_version": "0.1.0",

  "health_path": "/healthz",
  "api_prefix": "/api",

  "ui": {
    "mode": "esm",
    "base_path": "/dashbord-ui",
    "entry": "index.js",
    "style": "style.css",
    "icon": "assets/icon.svg",
    "shadow_dom": true,
    "revision": "sha256:9f86d081..."
  },

  "contributes": {
    "page": {
      "title": "My Tool",
      "icon": "terminal",
      "sub": "外部工具"
    },
    "widgets": [
      {
        "id": "overview",
        "title": "运行概览",
        "description": "展示队列与存储使用情况",
        "default_span": 6,
        "allow_side": true
      }
    ],
    "right_dock": {
      "title": "实时日志",
      "icon": "activity",
      "default_width": 340,
      "persistent": true
    },
    "note_references": [
      { "kind": "record", "label": "外部记录", "mode": "block" }
    ]
  },

  "permissions": ["notify", "tasks"],
  "host_permissions": [],
  "settings_schema": [
    {
      "key": "poll_interval_sec",
      "type": "number",
      "label": "页面轮询间隔（秒）",
      "default": 5,
      "min": 1,
      "max": 60
    }
  ],

  "services": [
    {
      "kind": "systemd",
      "scope": "user",
      "ref": "my-tool.service",
      "name": "My Tool 服务"
    }
  ]
}
```

#### `ui` 模式说明

| 字段 | 说明 |
| --- | --- |
| `ui.mode` | `"esm"`（默认，推荐）\| `"iframe"` \| `"hybrid"`（主页面用 iframe，工作台 Widget / 右侧栏 / 命令用轻量 ESM） |
| `ui.base_path` | ESM 资源在外部程序中的根路径（如 `"/dashbord-ui"`），`entry`、`style`、`icon` 及 `ctx.asset(...)` 均相对于此路径解析 |
| `ui.entry` | ESM 入口相对路径（`mode` 为 `esm` 或 `hybrid` 时必填） |
| `ui.style` | 可选样式表相对路径，默认注入 Shadow DOM |
| `ui.shadow_dom` | 默认 `true`；设为 `false` 时挂载到 Light DOM |
| `ui.iframe_path` | `mode` 为 `iframe` 或 `hybrid` 时的嵌入路径（如 `"/"` 或 `"/ui/"`） |
| `ui.allow_same_origin` | 仅 `iframe` 有效，默认 `false`；设为 `true` 时接入向导会明确提示并由用户确认 |
| `ui.revision` | 可选静态资源版本号/哈希；缺省时后端退化为结合 `version` 与上游 `ETag` 生成缓存破坏版本号 |

#### 校验规则

1. **ID 合法性与防冲突**：
   - `id` 遵循 `^[a-z0-9][a-z0-9-]{1,47}$`。
   - 禁止与系统保留词（复用 `internal/plugins/manifest.go` 的 `reservedIDs`）、已注册的内置连接器（`proxyd`、`tailscale`）以及已安装前端插件的 `id` 冲突（仅内置连接器启用「外部 UI 覆盖」时允许与自身 ID 匹配）。
   - 允许用户在接入时自定义本地别名 ID（当同一外部程序在多台机器运行多个实例时，如 `my-tool-home`、`my-tool-vps`）。
2. **路径安全**：`health_path`、`api_prefix`、`ui.base_path`、`ui.iframe_path` 必须以 `/` 开头且禁止 `..` 与 scheme 注入；`entry`/`style` 必须为相对路径（同 `relPathRe`）。
3. **版本检测**：清单变化判定键 `manifest_sig = hash(version, ui.revision, raw_manifest_json)`。

---

## 3. 连接认证、透明反代与资源托管

### 3.1 上游认证方式

扩展现有 `connector.HTTPClient`（[httpclient.go](file:///home/tp/Work/dashbord/internal/connector/httpclient.go)），支持四种认证配置：

| `auth_type` | 说明 | 凭据字段（加密存 `secrets`） |
| --- | --- | --- |
| `none` | 无认证 | — |
| `bearer` | `Authorization: Bearer <token>` | `token` |
| `basic` | HTTP Basic Auth | `username`（明文设置）+ `password` |
| `header` | 自定义认证头（如 `X-API-Key`） | `header_name`（明文设置）+ `header_value` |

### 3.2 API 透明反向代理（`/api/x/{id}/*`）

* **路由挂载**：`connector.Manager` 将固定静态路由改为支持动态查表的通配路由 `/x/{id}` 与 `/x/{id}/*`：
  - 先查内置连接器 `builtin[id]`；未命中则查动态连接器 `dynamic[id]`。
  - 若连接器未启用返回 `409 Conflict`；若不存在返回 `404`。
* **转发规则**：
  - 将 `/api/x/{id}/{rest}` 转发至 `<base_url><api_prefix>/{rest}`（保留原始 QueryString、Method、Content-Type 与请求体，流式转发不强行缓冲，支持大文件上传与分块请求）。
  - 自动附加连接器配置的认证头；剥离浏览器 `Cookie`、`Origin`、`Referer`、`X-Dashbord-*`，丢弃上游响应中的 `Set-Cookie`（避免污染 Dashbord 会话 Cookie）。
  - 设置 `FlushInterval: -1`（支持 SSE 逐事件立即推送）。
  - **WebSocket 透传**：当请求携带 `Connection: Upgrade` 与 `Upgrade: websocket` 时，使用后端 WebSocket 双向隧道代理至上游 `ws(s)://<host><api_prefix>/{rest}`，并同样自动注入上游认证头（可复用 `internal/integrations/proxyd` 现有的 WebSocket 代理模式）。

### 3.3 UI 静态资源与 iframe 反代（`module.RootMounter`）

参考 `internal/plugins/module.go` 与 `internal/core/server.go` 的 `RootMounter` 机制，`connector.Manager` 实现 `MountRoot(r chi.Router, authMiddleware func(http.Handler) http.Handler)`，所有连接器前端资源均受面板会话鉴权保护：

1. **ESM 资源路径**：`GET /connectors-ui/{id}/{rev}/*`
   - 校验 `id` 存在且已启用，将 `*` 规范化防路径穿越后反代至 `<base_url><ui.base_path>/*`。
   - 保留/规范 `Content-Type`（`.js`/`.mjs` 强制 `application/javascript; charset=utf-8`，`.css` 为 `text/css; charset=utf-8`），设置 `X-Content-Type-Options: nosniff`。
   - 非开发模式且 `{rev}` 非 `dev` 时允许短缓存；开发模式或 `rev` 变化时设置 `Cache-Control: no-store`。
2. **iframe 嵌入路径**：`ALL /connectors-embed/{id}/*`
   - 反代至 `<base_url><ui.iframe_path>/*`（同样支持 HTTP、SSE 与 WebSocket）。
   - 自动注入 `X-Forwarded-Prefix: /connectors-embed/{id}`、`X-Forwarded-Proto`、`X-Forwarded-Host`。
   - 自动注入上游认证头；剥离上游响应中阻止嵌入的 `X-Frame-Options` 与 `frame-ancestors` 指令，同时丢弃与面板冲突的 `Set-Cookie`（或按路径限定 `Path=/connectors-embed/{id}/`）。

---

## 4. 进程托管与运行态管理

外部连接器支持三种互相解耦的运行模式，同一套协议无缝适用：

| 运行模式（`runtime_mode`） | 适用场景 | 启停与日志能力 |
| --- | --- | --- |
| `external`（默认） | 远程机器、Docker 外部容器、用户自行启动的进程 | 仅 HTTP 探活，不干预进程 |
| `service` | 已配置 systemd / launchd / brew / docker 的本机服务 | 复用现有 `localsvc`（`ServiceRef`），支持启动/停止/重启与系统服务日志 |
| `command` | 轻量本机可执行文件 / 脚本（不想写 systemd unit） | 由 Dashbord `ProcessSupervisor` 直接拉起、优雅停机并捕获环形日志 |

### 4.1 `ProcessSupervisor`（`internal/connector/process.go`）

仅在本机具备本地服务能力（`features.CapLocalServices` 可用，尊重 `server-mode` 能力门控）时启用 `command` 模式：

* **配置字段**（仅保存在本机覆盖表，严禁同步）：
  - `command`：可执行文件路径或命令名（支持 `~/` 展开）
  - `args`：`[]string` 参数列表（数组存储，禁止 shell 拼接注入）
  - `workdir`：工作目录（可选，默认进程所在目录）
  - `env`：附加环境变量（含敏感键值加密存储）
  - `auto_start`：`bool`，是否随 Dashbord 启动自动拉起
* **生命周期**：
  - `Start(id)`：使用 `exec.CommandContext`（独立进程组 `Setpgid: true`）拉起进程，异步采集 `stdout` / `stderr` 写入环形缓冲（最近 1000 行，每行带时间戳与流标记），发布 `connector.service` 事件。
  - `Stop(id)`：先向进程组发送 `SIGTERM`，等待最多 `10s` 优雅退出，超时再发 `SIGKILL`。
  - `Restart(id)`：`Stop` → `Start`，随后触发一次健康检查与清单刷新。
  - **Dashbord 退出清理**：在 `Manager.Close()` 中并发对所有托管运行中的子进程执行优雅停机，防止产生孤儿进程。
* **日志查看**：
  - `GET /api/connectors/{id}/logs`：返回最近缓冲日志快照。
  - `GET /api/connectors/{id}/logs/stream`：SSE 实时增量日志流，供扩展中心与连接器离线页展示。

---

## 5. 后端数据模型、状态机与接口设计

### 5.1 SQLite 表结构（严格区分便携配置与本机配置）

为天然满足多端同步「便携配置同步、本机路径与进程命令隔离」原则，将动态连接器拆分为**便携主表**、**本机运行表**与**独立 KV 表**：

```sql
-- 1. 动态连接器便携配置表（参与 connectors 模块多端同步）
CREATE TABLE IF NOT EXISTS dynamic_connectors (
    id                 TEXT PRIMARY KEY,          -- 连接器路由与模块 ID（自然键）
    name               TEXT NOT NULL DEFAULT '',  -- 用户可覆写的显示名
    base_url           TEXT NOT NULL DEFAULT '',  -- 上游基础地址（如 http://127.0.0.1:9090）
    manifest_path      TEXT NOT NULL DEFAULT '/.well-known/dashbord-connector.json',
    auth_type          TEXT NOT NULL DEFAULT 'none', -- none | bearer | basic | header
    settings_enc       TEXT NOT NULL DEFAULT '',  -- 加密 JSON：{username, header_name, custom_settings}
    secrets_enc        TEXT NOT NULL DEFAULT '',  -- 加密 JSON：{token, password, header_value, custom_secrets}
    enabled            INTEGER NOT NULL DEFAULT 1,
    granted_perms_json TEXT NOT NULL DEFAULT '[]',
    granted_hosts_json TEXT NOT NULL DEFAULT '[]',
    allow_iframe_same_origin INTEGER NOT NULL DEFAULT 0,
    created_at         DATETIME NOT NULL,
    updated_at         DATETIME NOT NULL
);

-- 2. 动态连接器本机运行态与缓存表（严禁同步，严格仅限本机）
CREATE TABLE IF NOT EXISTS dynamic_connector_local (
    connector_id        TEXT PRIMARY KEY,         -- 弱关联 dynamic_connectors.id（不设硬外键，防同步乱序）
    override_base_url   TEXT NOT NULL DEFAULT '', -- 可选：本机覆盖远端 URL（例如本机连 127.0.0.1 而他端连局域网 IP）
    runtime_mode        TEXT NOT NULL DEFAULT 'external', -- external | service | command
    service_ref_json    TEXT NOT NULL DEFAULT '', -- JSON: connector.ServiceRef
    command_enc         TEXT NOT NULL DEFAULT '', -- 加密 JSON: {command, args, workdir, env, auto_start}
    dev_mode            INTEGER NOT NULL DEFAULT 0,
    allow_local_network INTEGER NOT NULL DEFAULT 0, -- 供 ctx.net.fetch 访问额外本机/局域网地址
    cached_manifest_json TEXT NOT NULL DEFAULT '', -- 最近一次成功拉取的清单 JSON（离线占位用）
    manifest_etag       TEXT NOT NULL DEFAULT '',
    manifest_sig        TEXT NOT NULL DEFAULT '',
    pending_perms_json  TEXT NOT NULL DEFAULT '[]', -- 上游升级新增的待审批权限
    pending_hosts_json  TEXT NOT NULL DEFAULT '[]',
    ui_nonce            INTEGER NOT NULL DEFAULT 1, -- 每次清单/UI 变更或手动重载自增
    manifest_fetched_at DATETIME,
    updated_at          DATETIME NOT NULL
);

-- 3. 连接器 UI 私有键值存储（仅在连接器申请 storage 权限时使用；与插件 KV 同构）
CREATE TABLE IF NOT EXISTS connector_kv (
    connector_id TEXT NOT NULL,
    key          TEXT NOT NULL,
    value_enc    TEXT NOT NULL DEFAULT '',
    is_secret    INTEGER NOT NULL DEFAULT 0,
    local_only   INTEGER NOT NULL DEFAULT 0,
    updated_at   DATETIME NOT NULL,
    PRIMARY KEY (connector_id, key)
);
```

> **设计要点**：
> - `dynamic_connector_local` 不依赖 `FOREIGN KEY ... ON DELETE CASCADE`，避免同步删除/重建主记录时误删本机启动命令和本机覆盖地址；删除连接器时仅在本地用户主动删除操作中一并清理。
> - `override_base_url` 允许同一连接器在不同设备使用不同地址（例如主机 A 用 `http://127.0.0.1:9090`，主机 B 通过 Tailscale 用 `http://100.64.0.10:9090`），既同步了连接器元信息与凭据，又不破坏本机连接。

### 5.2 清单缓存、热更新与权限变更状态机

健康检查循环（每 30 秒，以及保存配置/启动进程/点击「刷新」时）对已启用的动态连接器执行：

1. 请求 `<effective_base_url><health_path>`（若 `health_path` 未声明则直接请求 `manifest_path`）更新健康态 `ok` / `error`。
2. 当状态由离线变为在线、或距离上次拉取清单超过间隔（或收到手动刷新）时，携带 `If-None-Match: <manifest_etag>` 拉取清单：
   - `304 Not Modified`：无变更。
   - `200 OK`：校验新清单并计算 `manifest_sig`：
     - **权限未扩容**（新清单 `permissions` ⊆ `granted_perms` 且 `host_permissions` ⊆ `granted_hosts`）：立即更新 `cached_manifest_json` 与 `manifest_sig`，递增 `ui_nonce`，发布 `connectors.changed` SSE 事件 → 前端自动热重载新版 UI。
     - **权限发生扩容**：将新增权限差集写入 `pending_perms_json` / `pending_hosts_json`，**仅以已授权子集继续运行旧权限边界**，并发布通知提醒用户到扩展中心确认新增权限（审批通过后写回 `granted_perms_json` 并触发重载）。
3. **离线降级**：健康检查失败时保留 `cached_manifest_json` 不清空，前端仍可渲染侧栏入口与工作台离线占位卡片，并提供「启动服务 / 重试连接 / 查看日志 / 配置」操作。

### 5.3 内置连接器 UI 覆盖机制（为 `proxyd` 等预留）

在 `internal/connector` 中定义可选接口：

```go
// ExternalUIProvider may be implemented by a builtin Integration whose upstream process
// optionally serves a Dashbord connector manifest and UI bundle.
type ExternalUIProvider interface {
    ExternalUIBaseURL(cfg Config) (baseURL string, manifestPath string, client *HTTPClient, ok bool)
}
```

* 当内置连接器实现该接口且用户开启「优先使用外部程序自带 UI」（或在探活时检测到上游提供合法清单）时，`Manager` 复用同一套清单缓存与 `/connectors-ui/{id}/{rev}/*` 反代；
* 当上游未提供清单、版本不兼容或连接器处于离线状态时，前端自动回退到 `CONNECTOR_MODULES[id]` 的内置 React 组件，保证零回归风险。

### 5.4 后端 HTTP API 列表

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/connectors` | 扩展返回列表，统一包含内置连接器与动态连接器（新增 `dynamic: bool`、`manifest`、`ui_mode`、`ui_nonce`、`pending_perms`、`runtime_mode`、`dev_mode` 等字段） |
| `POST /api/connectors/dynamic/probe` | 输入 `base_url`、`manifest_path`、认证信息，后端试探拉取并校验清单，返回预览（含页面/Widget/权限/声明的 services）与状态，不落库 |
| `POST /api/connectors/dynamic` | 创建并保存动态连接器（含初次授予权限、可选本机服务/启动命令配置） |
| `PUT /api/connectors/dynamic/{id}` | 更新动态连接器配置（便携配置 + 本机运行配置分开落库） |
| `DELETE /api/connectors/dynamic/{id}` | 停止托管进程（如有）并删除连接器及其本机配置与 KV |
| `POST /api/connectors/dynamic/{id}/refresh` | 立即重拉清单、递增 `ui_nonce` 并广播重载（开发模式快捷键） |
| `PUT /api/connectors/dynamic/{id}/permissions` | 授予或撤销单项 `permissions` / `host_permissions` / `allow_iframe_same_origin` / `allow_local_network` |
| `GET /api/connectors/{id}/logs` | 读取托管子进程最近日志（`command` 模式） |
| `GET /api/connectors/{id}/logs/stream` | SSE 订阅托管子进程实时日志 |
| `ALL /api/x/{id}/*` | 透明反代到外部程序业务 API（HTTP / SSE / WebSocket，自动注入认证） |
| `ALL /api/connector-host/v1/{id}/*` | 连接器 UI 调用 Dashbord 宿主能力的权限校验端点（复用 `internal/plugins/host.go` 的共享处理器，覆盖 KV、net.fetch、notify、tasks、activity、schedule、todos、notes、ai） |
| `GET /connectors-ui/{id}/{rev}/*` | 经会话鉴权的 ESM 静态资源反代 |
| `ALL /connectors-embed/{id}/*` | 经会话鉴权的 iframe Web 应用反代 |

---

## 6. 前端统一运行时、SDK 与交互设计

### 6.1 抽取共享 UI 挂载运行时

当前 `web/src/plugins/` 已经实现了非常完整的扩展挂载与生命周期管理（[PluginMount.tsx](file:///home/tp/Work/dashbord/web/src/plugins/PluginMount.tsx)、[PluginHost.tsx](file:///home/tp/Work/dashbord/web/src/plugins/PluginHost.tsx)、[PluginWidget.tsx](file:///home/tp/Work/dashbord/web/src/plugins/PluginWidget.tsx)、[runtime.ts](file:///home/tp/Work/dashbord/web/src/plugins/runtime.ts)）。

改造思路：**不另起炉灶，将插件运行时抽象为「扩展运行时内核」**，支持两种扩展来源（`kind: 'plugin' | 'connector'`）：

* **模块加载源差异**：
  - 插件：`/plugins/<id>/<version>/<entry>?v=<nonce>`
  - 连接器：`/connectors-ui/<id>/<ui_nonce>/<entry>`
* **宿主 API 前缀差异**：
  - 插件：`/api/plugin-host/v1/<id>`
  - 连接器：`/api/connector-host/v1/<id>`
* **复用全部 UI 挂载与桥接基础设施**：
  - Shadow DOM 隔离容器 + `db-*` 宿主样式变量继承 + `data-theme` 实时响应
  - `PageKeeper` Keep-Alive 保活机制（切模块不丢页面状态）
  - `setPageNav` 二级侧栏 + URL Hash `#<id>/<tab>` 双向同步
  - 工作台 Widget 渲染（id 命名空间 `connector:<id>:<widgetId>`，与 `plugin:<id>:<widgetId>` 平行）
  - 右侧常驻面板 `RightDockHost` + 角标 `setRightDockBadge`
  - ⌘K 命令面板注册、笔记引用（`chip` / `block` 快照渲染）、多标签页 Web Locks `runAsLeader`

### 6.2 `DashbordConnectorContext`（Connector SDK）

连接器 ESM 入口同样导出 `export function activate(ctx)` 与可选 `deactivate()`。`ctx` 继承 `DashbordPluginContext` 全部标准能力，并增加专属的 `ctx.connector` 命名空间（同步生成类型声明 `sdk/dashbord-connector-sdk.d.ts`）：

```ts
export interface ConnectorRuntimeInfo {
  mode: 'external' | 'service' | 'command'
  state: 'running' | 'stopped' | 'failed' | 'not_installed' | 'unknown'
  services?: { kind: string; scope: string; ref: string; name: string; state: string; message?: string }[]
}

export interface ConnectorStatusInfo {
  state: 'ok' | 'error' | 'unknown' | 'disabled'
  message?: string
  version?: string
  checked_at?: string
}

export interface DashbordConnectorContext extends DashbordPluginContext {
  readonly connectorId: string
  connector: {
    /** 请求原始外部程序自身 API（自动走 /api/x/<id>/<path> 透明反代与凭据注入，支持 JSON/FormData/SSE/流式响应） */
    fetch(path: string, init?: RequestInit): Promise<Response>
    /** 生成经 Dashbord 后端代理的 WebSocket 地址（同源 ws:// 或 wss://） */
    wsUrl(path: string): string
    /** 读取当前连接器健康状态 */
    getStatus(): ConnectorStatusInfo
    /** 订阅连接器健康状态变化 */
    onStatusChange(cb: (status: ConnectorStatusInfo) => void): CleanupFn
    /** 查询本机进程/服务运行态 */
    getRuntime(): Promise<ConnectorRuntimeInfo>
    /** 控制关联系统服务或托管子进程 */
    controlService(action: 'start' | 'stop' | 'restart', ref?: string): Promise<ConnectorRuntimeInfo>
    /** 打开扩展中心并聚焦当前连接器配置页 */
    openSettings(): void
  }
}
```

### 6.3 iframe 与混合模式渲染

* 当连接器 `ui.mode === 'iframe'` 或 `'hybrid'` 时：
  - 主页面由宿主渲染全高度 `<iframe src="/connectors-embed/{id}/" sandbox={...} />`，并用 `PageKeeper` 保持切换模块时不刷新 iframe。
  - 若目标页面希望响应 Dashbord 深浅色主题或通知导航，额外提供可选轻量 `postMessage` 桥接协议（`dashbord:theme` / `dashbord:navigate`），外部程序不接入也能直接正常使用。
  - 在 `hybrid` 模式下，主页面走 iframe，同时后台激活 `ui.entry` ESM 用于注册工作台 Widget、右侧栏与 ⌘K 命令。

### 6.4 离线占位与降级体验

当动态连接器启用但当前不可达（`status.state === 'error' | 'unknown'`）或离线时：

* **侧栏入口保留**：基于 `cached_manifest_json` 的 `contributes.page` 保留导航图标与名称，并附加异常状态点。
* **主页面宿主兜底卡片**：不加载失效的外部 ESM，而是由宿主渲染统一的「外部程序未连接」页面：
  - 展示错误原因、目标地址与上次健康检查时间；
  - 若配置了 `service` 或 `command`，直接提供**「启动服务 / 重启」**按钮与**实时日志折叠面板**；
  - 提供「立即重试」与「打开配置」按钮；
  - 一旦后台健康探活恢复为 `ok`，自动无缝切换并挂载外部 UI。
* **工作台 Widget 占位**：展示紧凑的离线状态卡（连接器名 + 状态 + 快捷启动/跳转按钮），不阻塞其他工作台卡片渲染。

### 6.5 路由、侧栏与扩展中心 UI

1. **路由解析（[hash.ts](file:///home/tp/Work/dashbord/web/src/shell/hash.ts)）**：
   - 将 `setKnownPluginPages` 扩展为 `setKnownDynamicPages(ids)`，同时涵盖前端插件页面与动态连接器页面，刷新直达 `#<connector-id>/<tab>` 不误跳回工作台。
2. **工作台与侧栏（[Layout.tsx](file:///home/tp/Work/dashbord/web/src/shell/Layout.tsx)、[HomeModule.tsx](file:///home/tp/Work/dashbord/web/src/workbench/HomeModule.tsx)）**：
   - 侧栏「扩展/工具」分区同时展示已启用的内置连接器与动态连接器（保留用户自定义侧栏排序 `sidebarOrder.ts` 兼容）。
   - `workspace.Service` 新增 `ConnectorWidgets` / `ConnectorPages` 回调（与现有 `PluginWidgets` / `PluginPages` 平行），纳入首页布局与模块清单。
3. **扩展中心（[ConnectorsModal.tsx](file:///home/tp/Work/dashbord/web/src/components/ConnectorsModal.tsx)）**：
   - 在「外部连接器」标签页左上角增加 **「＋ 添加外部连接器」** 向导：
     1. 填写连接地址、清单路径（默认折叠）与认证方式/凭据 → 点「探测连接」；
     2. 自动预览发现的外部程序名称、版本、UI 模式（ESM / iframe / 混合）、注册的页面/Widget/右侧栏，以及申请的宿主权限清单（含 iframe `allow_same_origin` 风险提示）；
     3. 可选展开「本机进程托管」选择绑定系统服务或填写本机启动命令（含「随 Dashbord 启动」开关）；
     4. 确认添加并立即启用。
   - 已有动态连接器详情页提供：连接配置（含「本机覆盖地址」）、权限管理（增权审批条 + 单项开关）、进程托管与实时日志查看器、开发模式（关闭缓存 + 「重载清单与 UI」按钮）、删除连接器。

---

## 7. 多端同步与整机备份设计（遵循 `AGENTS.md` 强制清单）

### 7.1 同步归属决策

按 `AGENTS.md` §1.1 明确归属为：**新增独立同步模块 `connectors`（`store.SyncModConnectors = "connectors"`）**。

* **包含（同步）**：
  - `entity_type = "connector"`（`entity_id = <connector.id>`）：动态连接器的 `id`、`name`、`base_url`、`manifest_path`、`auth_type`、非敏感设置、`enabled`、`granted_perms`、`granted_hosts`、`allow_iframe_same_origin`；凭据字段（`secrets`）仅在 `opts.IncludeCredentials == true` 时导出。
  - `entity_type = "kv"`（`entity_id = SyncDeterministicUUID5("connector-kv", connectorID, key)`）：`connector_kv` 中 `local_only = 0` 的条目；`is_secret = 1` 的值受 `opts.IncludeCredentials` 控制。
* **明确排除（不同步）**：
  - `dynamic_connector_local` 全表（本机覆盖地址 `override_base_url`、本机启动命令/参数/工作目录/环境变量、`auto_start`、本机 systemd/launchd/docker 服务绑定、本机 `allow_local_network` 开关、缓存的 manifest 快照与 `ui_nonce`、开发模式开关）。
  - 托管子进程内存日志与运行态探活指标。
  - `connector_kv` 中标记 `local_only = 1` 的条目。
  - 原始外部程序自己内部存储的业务数据（归原始程序自行管理）。

### 7.2 8 项同步实现检查清单落实方案

1. **Outbox 写入钩子一致**：
   - 本地所有增/改/删/开关/权限变更操作调用 `s.RecordSyncChange(SyncModConnectors, "connector", id, deleted)`；
   - 非 `local_only` 的 KV 写删调用 `s.RecordSyncChange(SyncModConnectors, "kv", ConnectorKVSyncID(connectorID, key), deleted)`；
   - `ConnectorKVSyncID` 与适配器 `ExportAll`/`ExportEntity` 使用同一确定性 UUIDv5 键。
2. **严格防回环（No Re-Emit）**：
   - 提供专用 `SyncUpsertDynamicConnector`、`SyncDeleteDynamicConnector`、`SyncUpsertConnectorKV`、`SyncDeleteConnectorKV`，**严禁**调用 `RecordSyncChange`。
   - 导出 Payload 对 `granted_perms`、`granted_hosts`、map 键排序并剥离易变运行态字段，保证同步收敛后二次同步上传 **0 字节**。
3. **跨模块弱引用与级联安全**：
   - `dynamic_connector_local`、`connector_kv` 均不设 SQLite 硬外键 `ON DELETE CASCADE`，远端删除/重放 `connector` 实体时不会误删未同步的本机启动命令配置；同步删除主连接器时按业务规则清理关联的同步 KV。
   - 笔记引用（`data-plugin-block` / `data-connector-block`）按既有快照降级机制容忍悬空引用。
4. **凭据与本机路径隔离**：
   - `opts.IncludeCredentials == false` 时导出 payload 不含 `secrets` 与 `is_secret` KV 的密文值，且 `ApplyRemote` 合入时保留本机已存在的 `secrets` 与密钥 KV。
   - 本机启动命令、工作目录与 `ServiceRef` 物理隔离在 `dynamic_connector_local` 表，永不离开本机。
5. **离线并发与确定性收敛**：
   - `ApplyRemote` 在 `base != nil && base.LocalDirty` 时对比本机未推送修改时间/字段合并：权限集合（`granted_perms` / `granted_hosts`）按显式三方合并（尊重任一端显式撤销），基础配置按 HLC 决定并保留本机未清空的凭据；KV 条目独立按实体级 HLC 合并，避免互相覆盖。
6. **快照与整机备份往返**：
   - 完整实现 `internal/syncer/adapters/connectors.go` 的 `ExportAll`、`ExportEntity`、`ApplyRemote`、`RestoreSnapshot`，确保模块时间点回滚与整机按模块恢复后连接器便携配置、权限与同步 KV 均完整还原，且保留本机 `dynamic_connector_local` 中已有覆盖。
7. **实时刷新（SSE）与 UI 文案同步**：
   - 新增事件 `events.TypeConnectorsChanged`（`connectors.changed`）与 `events.TypeConnectorsKVChanged`（`connectors.kv_changed`）。
   - 在 [engine.go](file:///home/tp/Work/dashbord/internal/syncer/engine.go) 的 `emitModuleChanged` 中增加 `case store.SyncModConnectors:` 发出上述事件，并触发 `connector.Manager.ReloadFromStore()` 刷新内存表与探活任务；前端监听该事件刷新连接器列表、侧栏、工作台与 `ctx.storage.onChange`。
   - 在 [SyncSettingsPanel.tsx](file:///home/tp/Work/dashbord/web/src/components/SyncSettingsPanel.tsx) 的 `MODULE_META`、[sync.go](file:///home/tp/Work/dashbord/internal/store/sync.go) 的 `AllSyncModules`/`SyncModules`、[main.go](file:///home/tp/Work/dashbord/cmd/dashbord/main.go) 中同步登记 `connectors` 模块及包含/排除说明。
8. **同步回归测试**：
   - 新增 `internal/syncer/adapters/connectors_test.go`，覆盖双设备模拟同步的：双向增删改、无凭据同步保留本机密钥、`dynamic_connector_local` 隔离不受远端影响、离线并发冲突收敛、二次同步 0 字节防回环、以及快照与整机备份恢复往返。

---

## 8. 官方示例外部连接器（`examples/connectors/task-shelf`）

为验证协议完整闭环并作为开发者模板，新增一个零外部依赖（纯 Go 标准库 + 原生 ESM）的示例外部程序 `examples/connectors/task-shelf`（例如「轻量书签/片段库」）：

* **自主存储**：数据持久化在示例程序自己目录下的 JSON/SQLite 文件中，展示连接器 UI 自由增删改查原始程序数据。
* **认证**：启动时可选 `--token <secret>` 开启 Bearer 鉴权，验证 Dashbord 反代自动注入凭据且浏览器侧无泄露。
* **协议暴露**：
  - `GET /.well-known/dashbord-connector.json`
  - `GET /healthz`
  - `GET/POST/DELETE /api/items` + `GET /api/events`（SSE 实时推送）
  - `GET /dashbord-ui/*`（ESM `index.js` + `style.css`，演示 `registerPage`、`setPageNav` 二级导航、`registerWidget`、`registerCommands`、`ctx.connector.fetch` 与 `notify`）
  - `GET /embed/`（可选 `--mode iframe` 启动，演示 iframe 兜底模式与 `X-Forwarded-Prefix`）
* **配套文档**：补充 `docs/connectors.md` 开发者指南（对标 [docs/plugins.md](file:///home/tp/Work/dashbord/docs/plugins.md)）。

---

## 9. 分阶段实施计划与验收测试

### Phase 1：协议校验、数据存储与动态连接器后端底座
- 抽取共享清单类型（`internal/extmanifest` 或复用 `internal/plugins` 导出结构体），实现连接器清单解析与校验。
- 新增 SQLite 迁移（`dynamic_connectors`、`dynamic_connector_local`、`connector_kv`）与 store CRUD + SyncUpsert 方法。
- 实现 `internal/connector/dynamic.go`（动态连接器驱动、HTTP/SSE/WS 透明反代、探活与清单热更新/增权拦截）。
- 实现 `internal/connector/process.go`（`command` 子进程托管、优雅停机、环形日志缓冲与 SSE 日志流）。
- 实现 `connector.Manager` 动态路由查表、`MountRoot`（`/connectors-ui/*`、`/connectors-embed/*`）与 `/api/connector-host/v1/{id}/*` 复用插件宿主 API。
- 预留 `ExternalUIProvider` 接口供内置连接器渐进采用。

### Phase 2：前端统一运行时、SDK 与扩展中心交互
- 重构 `web/src/plugins/` 运行时内核使其同时驱动前端插件与动态连接器，注入 `ctx.connector` 命名空间并更新 SDK 类型声明与构建脚本。
- 接入 `hash.ts`、`Layout.tsx`、`App.tsx`、`HomeModule.tsx`、`RightDockHost`、`CommandPalette`。
- 实现离线占位页（带一键启动/重启/实时日志/配置入口）与工作台离线占位卡片。
- 实现 `iframe` / `hybrid` 渲染器及 `sandbox` 权限提示。
- 升级 `ConnectorsModal.tsx`：添加外部连接器探测向导、进程托管配置、实时日志面板、权限审批与开发模式热重载按钮。

### Phase 3：多端同步接入与整机备份
- 在 `internal/store/sync.go`、`internal/syncer/adapters/connectors.go`、`internal/syncer/engine.go`、`cmd/dashbord/main.go`、`web/src/components/SyncSettingsPanel.tsx` 完整接入 `connectors` 同步模块。
- 编写 `internal/syncer/adapters/connectors_test.go` 回归测试套件。

### Phase 4：示例程序、文档与端到端验证
- 实现 `examples/connectors/task-shelf` 与 `docs/connectors.md`。
- 补充单元与集成测试：
  - 后端测试：清单校验、ID 冲突、Bearer/Basic/Header 反代与防 Cookie 泄露、SSE/WS 透传、增权拦截、子进程拉起/优雅停机/日志流、离线清单保留、本机覆盖地址。
  - 前端/端到端测试：启动示例外部连接器 → 探测接入 → 验证页面/二级侧栏/Widget 渲染与对原始程序写入持久化 → 停掉示例程序验证离线占位与一键重启恢复 → 验证升级清单增权拦截 → 验证 iframe 模式与 `?safe_mode=1`。
