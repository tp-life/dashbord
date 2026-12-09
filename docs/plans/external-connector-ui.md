# Dashbord 外部连接器动态 UI 注入架构设计方案

> 修订记录
> - v1：初稿。
> - v2（2026-12-09）：评审后修订——去掉 `command` 进程托管（改为「生成系统服务」交给 `localsvc`）、去掉 `hybrid` 与 `connector_kv`、iframe 降为后期能力并重做鉴权、新增本机信任确认与 `scope`（共享实例 / 每机一份）、重写多端同步设计、新增「安装与启动」章节（§4）、补齐服务器模式 SSRF 门控与反代安全细节、阶段重排。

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

让**外部程序能够自行托管并向 Dashbord 注入 UI 界面**，实现「后端逻辑与数据存储完全归外部程序自主掌控，Dashbord 只负责连接代理、宿主壳层集成、权限治理与（经 `localsvc` 的）服务控制」：

* **支持动态添加任意外部连接器**：用户只需在扩展中心填写外部程序地址与可选凭据，Dashbord 后端主动拉取清单即可发现其页面、组件与能力，无需修改 Dashbord 源码。
* **外部 UI 自由操作原始程序存储**：注入的 UI 通过 Dashbord 后端同源反代通道读写原始外部程序的 API（JSON / 表单 / 文件上传 / SSE，后期 WebSocket），业务数据（数据库、文件、配置等）完全由原始程序负责。**Dashbord 不为连接器提供额外的业务存储**。
* **复用现有前端插件运行时**：ESM + Shadow DOM 作为 UI 承载底座，使外部连接器界面与 Dashbord 主题、二级侧栏、工作台和命令面板原生融合。iframe 模式作为后期能力（§3.4）。
* **内置连接器渐进兼容**：预留 `ExternalUIProvider` 接口，首期 `proxyd` / `tailscale` 界面不变。

### 1.3 与「前端插件」的边界划分

| 维度 | 前端插件（`plugins`） | 外部连接器（`connectors`） |
| --- | --- | --- |
| 后端进程 | 无（纯浏览器侧 ESM + 宿主代理） | 独立运行的服务进程（本机 / 局域网 / 远程） |
| 业务数据存储 | Dashbord 宿主 `ctx.storage`（受配额约束） | **原始外部程序自主存储** |
| UI 托管方式 | 静态包安装到 `~/.dashbord/plugins` | 外部程序自身托管，Dashbord 同源反代并缓存清单 |
| 进程生命周期 | 无 | **不归 Dashbord**：用户自管 / 绑定系统服务 / 由 Dashbord 生成系统服务后交给 init 系统（§4） |
| 典型场景 | 番茄钟、热力图、轻量效率小工具 | 下载器、自研守护进程、HomeLab 管理后台 |

### 1.4 安全与信任模型

沿用前端插件的**同页信任模型（Obsidian 风格）**，并增加**按设备的信任确认**：

* **信任前提**：ESM 连接器 UI 运行在面板同源页面，可以做面板能做的一切。启用即代表用户信任该外部程序；只应接入自己运行或可信来源的程序。
* **本机信任确认（Per-device Trust）**：信任是「这台设备 × 这个有效地址 × 这个清单身份」三者绑定的本机状态，**不随同步传播**：
  - 任何连接器在一台设备上首次加载 ESM 前，必须在该设备上点过一次「在本机启用」（本机新建时即视为确认）。
  - 信任记录 `trusted_url`（确认时的有效地址）与 `expected_manifest_id`；有效地址变化（远端改了 `base_url`、本机改了覆盖地址）或上游清单 `id` 与预期不符时，自动退回「待确认」，不加载任何代码。
  - 目的：防止同步过来的登记在另一台设备 / 另一个网络环境下，把同一个地址解析到别的机器并在同源执行其脚本。
* **权限边界**：
  - 连接器 UI **默认免授权**享有全部 UI 扩展点与 `ctx.connector` 专属通道（仅限反代访问**它自己绑定的那一个上游**，以及对清单声明且用户绑定的服务做启停）。
  - 访问 Dashbord 跨模块宿主能力（通知、任务托盘、活动、日程、待办、笔记、AI、或第三方域名 `ctx.net.fetch`）必须在清单声明 `permissions` / `host_permissions`，由用户批准，可随时撤销。
* **凭据与网络隔离**：上游认证凭据仅加密保存在 Dashbord 后端，由反代注入，浏览器端永不接触明文；外部程序无需开放公网或配置 CORS。
* **服务器模式 SSRF 门控**：动态连接器的上游地址若为 loopback / 私网 / 云元数据地址，受 `features.CapPrivateNet` 约束（与插件 `net.fetch` 同一判定）；服务器模式未放开时，添加向导与反代均拒绝此类地址并给出原因。
* **安全模式逃生舱**：`?safe_mode=1` 同时跳过所有前端插件与动态连接器 ESM 的激活（复用 `web/src/plugins/store.ts` 的 `SAFE_MODE`）。

---

## 2. 外部连接器发现协议与清单规范

### 2.1 Pull 发现机制

用户在扩展中心填写外部程序的 `base_url`（如 `http://127.0.0.1:9090`）、可选清单路径（默认 `/.well-known/dashbord-connector.json`）与可选认证凭据。Dashbord 后端携带凭据请求：

```http
GET <base_url><manifest_path>
Accept: application/json
```

* 清单大小上限 `256 KiB`，超时 `5s`；**不跟随跨主机重定向**（同主机重定向最多 3 次）。
* 建议上游返回 `ETag`，或在清单中提供 `ui.revision`，用于变更检测。

### 2.2 清单 Schema（`dashbord-connector.json`）

与 `internal/plugins/manifest.go` 同构，复用 `Contributes`、`SettingField` 与 `permissions` 定义，新增连接器专属字段（`health_path`、`api_prefix`、`ui`、`services`、`install`）：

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
    "page": { "title": "My Tool", "icon": "terminal", "sub": "外部工具" },
    "widgets": [
      { "id": "overview", "title": "运行概览", "default_span": 6, "allow_side": true }
    ],
    "right_dock": { "title": "实时日志", "icon": "activity", "default_width": 340, "persistent": true },
    "note_references": [ { "kind": "record", "label": "外部记录", "mode": "block" } ]
  },

  "permissions": ["notify", "tasks"],
  "host_permissions": [],

  "services": [
    { "kind": "systemd", "scope": "user", "ref": "my-tool.service", "name": "My Tool 服务" }
  ],

  "install": {
    "docs": "https://github.com/owner/my-tool#install",
    "methods": [
      { "kind": "docker", "image": "ghcr.io/owner/my-tool:1.2.0", "ports": ["9090:9090"] },
      { "kind": "brew", "formula": "owner/tap/my-tool" },
      { "kind": "github_release", "repo": "owner/my-tool", "asset": "my-tool_{os}_{arch}.tar.gz", "bin": "my-tool", "args": ["serve", "--addr", "127.0.0.1:9090"] }
    ]
  }
}
```

> 说明：
> - 去掉 `settings_schema`：连接器的配置属于外部程序自身，由其 UI 通过 `ctx.connector.fetch` 读写，Dashbord 不代存。
> - `services` 是「建议绑定的系统服务」提示，用户在本机确认后才写入本机绑定。
> - `install` 仅为**安装提示**，Dashbord 不会因同步或清单刷新自动执行（§4.3）。

#### `ui` 字段

| 字段 | 说明 |
| --- | --- |
| `ui.mode` | `"esm"`（默认，首期唯一支持）\| `"iframe"`（后期，§3.4） |
| `ui.base_path` | ESM 资源在外部程序中的根路径；`entry`、`style`、`icon`、`ctx.asset(...)` 相对其解析 |
| `ui.entry` | ESM 入口相对路径（`esm` 必填） |
| `ui.style` | 可选样式表，默认注入 Shadow DOM |
| `ui.shadow_dom` | 默认 `true`；`false` 时挂载到 Light DOM |
| `ui.iframe_path` | `iframe` 模式的嵌入路径（后期） |
| `ui.revision` | 可选静态资源版本号/哈希；缺省时由 `version` + 上游 `ETag` 生成缓存破坏版本号 |

#### 校验规则

1. **ID 合法性与防冲突**：
   - 清单 `id` 遵循 `^[a-z0-9][a-z0-9-]{1,47}$`，记录为 `expected_manifest_id`。
   - 本地连接器 ID（路由、模块、同步自然键）默认等于清单 `id`；同一程序接入多个实例时由用户改为别名（如 `my-tool-nas`）。
   - 本地 ID 禁止与 `reservedIDs`、内置连接器（`proxyd`、`tailscale`）、已安装前端插件 ID 冲突。
2. **路径安全**：`health_path`、`api_prefix`、`ui.base_path`、`ui.iframe_path` 必须以 `/` 开头，禁止 `..` 与 scheme 注入；`entry`/`style` 必须为相对路径（同 `relPathRe`）。
3. **`install` 校验**：`docker.image` 必须为显式 tag 或 digest（禁止裸 `latest`）；`github_release.repo` 为 `owner/name`；不接受任意脚本 URL。
4. **版本检测**：`manifest_sig = hash(version, ui.revision, raw_manifest_json)`。

---

## 3. 连接认证、透明反代与资源托管

### 3.1 上游认证方式

扩展现有 `connector.HTTPClient`（`internal/connector/httpclient.go`）：

| `auth_type` | 说明 | 明文设置 | 加密凭据 |
| --- | --- | --- | --- |
| `none` | 无认证 | — | — |
| `bearer` | `Authorization: Bearer <token>` | — | `token` |
| `basic` | HTTP Basic Auth | `username` | `password` |
| `header` | 自定义认证头（如 `X-API-Key`） | `header_name` | `header_value` |

### 3.2 API 透明反向代理（`/api/x/{id}/*`）

* **路由挂载**：`connector.Manager` 的 `/x/{id}` 改为通配查表：先查内置 `builtin[id]`，再查动态 `dynamic[id]`。不存在 → `404`；未启用或本机未确认信任 → `409`（带「去扩展中心启用」提示）。
* **转发规则**：
  - `/api/x/{id}/{rest}` → `<effective_base_url><api_prefix>/{rest}`，保留 QueryString、Method、Content-Type 与请求体，流式转发不缓冲。
  - **请求头剥离**：`Cookie`、`Authorization`、`Origin`、`Referer`、`X-Dashbord-*`、`X-Forwarded-*`（由宿主重新设置），然后注入连接器认证头。
  - **响应头剥离**：`Set-Cookie`、`Access-Control-*`。
  - `FlushInterval: -1` 支持 SSE 逐事件推送。
  - 限额：非流式响应体上限 `64 MiB`、请求头超时 `30s`；SSE 与文件下载不设总时长上限但跟随客户端断开取消。
* **WebSocket 透传（Phase 3）**：`Upgrade: websocket` 时建立双向隧道至上游并注入认证头；**必须校验 `Origin` 为本面板来源**以防跨站 WebSocket 劫持（参考 `internal/integrations/proxyd/terminal.go` 现有模式）。
* **SSRF 门控**：每次转发前用与插件 `net.fetch` 相同的地址判定（含 DNS 解析后的 IP），未放开 `CapPrivateNet` 时拒绝私网目标。

### 3.3 ESM 静态资源（`module.RootMounter`）

`connector.Manager` 实现 `MountRoot`，所有资源受面板会话鉴权保护：

* `GET /connectors-ui/{id}/{rev}/*`
  - 校验 `id` 存在、本机已启用且已确认信任；规范化 `*` 防路径穿越后反代至 `<effective_base_url><ui.base_path>/*`。
  - `.js`/`.mjs` 强制 `application/javascript; charset=utf-8`，`.css` 为 `text/css; charset=utf-8`，设置 `X-Content-Type-Options: nosniff`。
  - 非开发模式短缓存；开发模式或 `rev` 变化时 `Cache-Control: no-store`。

### 3.4 iframe 模式（Phase 3，需先解决鉴权）

已知问题与约束，作为实现前置条件：

1. **会话 Cookie 是 `SameSite=Strict`**（`internal/core/auth.go`）。默认 sandbox 不含 `allow-same-origin` 时 iframe 为不透明源，其内部 fetch/XHR 视为跨站、不携带会话 Cookie，上游页面的 API 请求会全部 401。
   - 方案：`/connectors-embed/{id}/` 首次导航时由宿主签发**按路径限定的短期嵌入 Cookie**（`Path=/connectors-embed/{id}/`、`SameSite=None; Secure`、仅对该连接器嵌入路径有效、不具备主会话能力），嵌入反代只认这个 Cookie。
2. **子路径挂载**：多数 SPA 写死绝对路径（`/assets/`、`/api/`），不认 `X-Forwarded-Prefix`。清单必须显式声明 `ui.iframe_base_path_aware: true` 才允许 iframe 模式；否则只提供「经反代在新标签页打开」。不做 HTML 重写。
3. **`allow-same-origin` 等于完全信任**：同源 + 脚本即可操作父页面、调用全部 `/api`。不作为可选开关提供；需要同源特性的上游应改用 ESM。
4. 剥离 `X-Frame-Options` / `frame-ancestors` 仅限嵌入路径。

### 3.5 内置连接器 UI 覆盖（预留接口，不纳入首期验收）

```go
// ExternalUIProvider may be implemented by a builtin Integration whose upstream process
// optionally serves a Dashbord connector manifest and UI bundle.
type ExternalUIProvider interface {
    ExternalUIBaseURL(cfg Config) (baseURL string, manifestPath string, client *HTTPClient, ok bool)
}
```

上游未提供清单、版本不兼容或离线时，前端回退到 `CONNECTOR_MODULES[id]` 的内置 React 组件。

---

## 4. 外部工具的安装与启动

### 4.1 原则

* **Dashbord 不直接托管外部工具进程**（与「停用接入只断开、不停止进程」的既有约定一致）：不做子进程拉起，Dashbord 重启/自更新不影响任何外部工具。
* 所有启停只经 `localsvc`（systemd / launchd / brew / docker），且仅限用户在本机显式绑定的服务。
* **同步永不触发安装或启动**：同步只传「我在用这个工具」的登记信息；任何设备上的安装、服务创建、启动都必须由该设备上的用户点击触发。

### 4.2 三种启动方式（`runtime_mode`，本机字段，不同步）

| 方式 | 适用 | Dashbord 做什么 |
| --- | --- | --- |
| `external`（默认） | 远程/NAS 上的共享实例、用户自己用 docker compose 或其他方式运行 | 只做 HTTP 探活 |
| `service` | 本机已有 systemd / launchd / brew / docker 服务 | 绑定 `ServiceRef`，经 `localsvc` 启动/停止/重启/看日志；清单 `services` 作为默认建议 |
| `service` +「为它创建服务」 | 本机只有一个可执行文件，用户不想手写 unit | 见下文；生成后与上一行完全相同 |

**「为它创建服务」**（受 `CapLocalServices` 门控；服务器模式默认受限）：

1. 用户填写：可执行文件（支持 `~/`）、参数数组（不拼 shell）、工作目录、环境变量、「开机自启」。
2. Dashbord 复用 `internal/autostart` 的单元生成能力写出：
   - Linux：`~/.config/systemd/user/dashbord-connector-<id>.service`，环境变量写入同目录 `0600` 的 `EnvironmentFile`，不写进 unit 正文；开机自启 = `systemctl --user enable`，未开启 linger 时提示（与 Dashbord 自启动的 linger 提示一致）。
   - macOS：`~/Library/LaunchAgents/com.dashbord.connector.<id>.plist`。
   - 其他平台：不提供，仅允许 `external`。
3. 写完即把生成的单元作为 `ServiceRef` 绑定，之后走普通 `service` 流程。进程属于 init 系统，不是 Dashbord 的子进程。
4. 生成参数保存在本机表 `service_spec_json`（便于「编辑后重新生成」），**不同步**（含本机路径）。
5. 删除连接器时，弹窗提供默认不勾选的「同时停止并删除生成的服务单元」；只对 `dashbord-connector-*` 前缀的、由本机生成的单元生效。

### 4.3 安装

* **Phase 1**：只展示清单 `install` 中的提示——文档链接，以及按平台渲染的可复制命令（`docker run ...`、`brew install ...`、Release 下载地址）。
* **Phase 4（可选）一键安装**：仅支持声明式方法，受 `CapLocalInstall` 门控，执行前完整展示将要做的事：
  - `docker`：拉取镜像并创建容器（固定 tag/digest），完成后绑定为 `docker` 服务。
  - `brew`：`brew install <formula>`，完成后绑定 `brew services`。
  - `github_release`：按 `{os}_{arch}` 下载资产，**校验 Release 的 sha256 摘要**，解压到 `~/.dashbord/tools/<id>/`，然后走「为它创建服务」。
  - 不支持任意脚本（`curl | sh`）。

### 4.4 跨设备时的表现

| `scope` | 其他设备收到登记后 |
| --- | --- |
| `shared`（共享实例） | 不需要安装；点「在本机启用」后用同步来的地址探测、核对身份、确认权限即可 |
| `per_device`（每机一份） | 显示「待在本机启用」卡片：安装提示（§4.3）+ 填本机地址（预填同步来的默认值）+ 选择启动方式（§4.2），全部由用户完成 |

---

## 5. 后端数据模型、状态机与接口设计

### 5.1 SQLite 表结构（便携登记 / 本机状态严格分离）

```sql
-- 1. 动态连接器便携登记（参与 connectors 模块多端同步）
CREATE TABLE IF NOT EXISTS dynamic_connectors (
    id                   TEXT PRIMARY KEY,           -- 本地连接器 ID（路由/模块/同步自然键）
    name                 TEXT NOT NULL DEFAULT '',
    scope                TEXT NOT NULL DEFAULT 'shared', -- shared | per_device
    expected_manifest_id TEXT NOT NULL DEFAULT '',   -- 上游清单 id，用于身份核对
    base_url             TEXT NOT NULL DEFAULT '',   -- shared: 有效地址；per_device: 默认地址（仅预填）
    manifest_path        TEXT NOT NULL DEFAULT '/.well-known/dashbord-connector.json',
    auth_type            TEXT NOT NULL DEFAULT 'none',
    auth_settings_json   TEXT NOT NULL DEFAULT '{}', -- 明文：{username, header_name}
    secrets_enc          TEXT NOT NULL DEFAULT '',   -- 加密：{token, password, header_value}
    granted_perms_json   TEXT NOT NULL DEFAULT '[]', -- 排序去重
    granted_hosts_json   TEXT NOT NULL DEFAULT '[]',
    install_hints_json   TEXT NOT NULL DEFAULT '{}', -- 清单 homepage + install 的快照，仅在清单 version 变化时更新
    created_at           DATETIME NOT NULL,
    updated_at           DATETIME NOT NULL
);

-- 2. 本机状态（严禁同步）
CREATE TABLE IF NOT EXISTS dynamic_connector_local (
    connector_id        TEXT PRIMARY KEY,          -- 弱关联，无硬外键
    enabled             INTEGER NOT NULL DEFAULT 0,
    trusted             INTEGER NOT NULL DEFAULT 0, -- 本机信任确认
    trusted_url         TEXT NOT NULL DEFAULT '',   -- 确认时的有效地址；与当前有效地址不一致即失效
    override_base_url   TEXT NOT NULL DEFAULT '',   -- 本机地址（per_device 必填；shared 可选覆盖）
    runtime_mode        TEXT NOT NULL DEFAULT 'external', -- external | service
    service_ref_json    TEXT NOT NULL DEFAULT '',   -- connector.ServiceRef
    service_spec_json   TEXT NOT NULL DEFAULT '',   -- 「为它创建服务」的生成参数（本机路径）
    dev_mode            INTEGER NOT NULL DEFAULT 0,
    cached_manifest_json TEXT NOT NULL DEFAULT '',
    manifest_etag       TEXT NOT NULL DEFAULT '',
    manifest_sig        TEXT NOT NULL DEFAULT '',
    ui_nonce            INTEGER NOT NULL DEFAULT 1,
    pending_perms_json  TEXT NOT NULL DEFAULT '[]', -- 上游升级新增、待审批的权限
    pending_hosts_json  TEXT NOT NULL DEFAULT '[]',
    manifest_fetched_at DATETIME,
    updated_at          DATETIME NOT NULL
);
```

* **有效地址** `effective_base_url = override_base_url != '' ? override_base_url : (scope == 'shared' ? base_url : '')`；`per_device` 未填本机地址时连接器处于「待在本机启用」。
* `scope` 默认推断：`base_url` 主机为 loopback（`127.0.0.0/8`、`::1`、`localhost`）时为 `per_device`，否则 `shared`；添加向导中可改。
* 删除 v1 的 `connector_kv`：业务数据归外部程序，连接器 UI 若需轻量偏好，存到上游或走 `preferences`。

### 5.2 本机状态机

```
            ┌───────────────── 远端新登记 / 本机 local 行不存在 ─────────────────┐
            ▼                                                                   │
   [待在本机启用]  —用户点「在本机启用」→ 探测 effective_base_url               │
            │                         → 核对 manifest.id == expected_manifest_id │
            │                         → 展示权限 → 确认                          │
            ▼                                                                   │
      [已启用·已信任] ── 有效地址变化 / 清单 id 不符 ──→ [待确认]（不加载代码）──┘
            │  ▲
     停用   │  │ 启用（地址未变则无需再确认）
            ▼  │
         [已停用]（只断开接入，不停止进程）
```

* 本机新建的连接器在向导完成时直接写入 `enabled=1, trusted=1, trusted_url=<当前有效地址>`。
* 「待在本机启用」状态下不探活、不拉清单、不加载 ESM——服务器模式下同步记录不会触发任何对内网地址的请求。

### 5.3 清单刷新、热更新与增权

健康检查循环（30 秒，以及保存配置/服务启动/点击「刷新」时）仅对「已启用·已信任」的连接器执行：

1. 请求 `<effective_base_url><health_path>`（未声明时请求 `manifest_path`）更新健康态。
2. 离线转在线、超过拉取间隔或手动刷新时，带 `If-None-Match` 拉取清单：
   - `304`：无变更。
   - `200`：校验；`id` 与 `expected_manifest_id` 不符 → 转「待确认」。
     - **权限未扩容**：更新缓存清单与 `manifest_sig`，`ui_nonce++`，发 `connectors.changed` → 前端热重载。
     - **权限扩容**：差集写入 `pending_*`，**继续使用旧的缓存清单与旧 `rev` 的 UI**（不加载需要新权限的新版代码），通知用户审批；批准后写回 `granted_*`（随同步传播，§7）并重载。若上游不再提供旧 `rev` 资源，则暂停加载 UI 并显示「待审批」占位。
3. `version` 变化时更新便携表 `install_hints_json`（并记同步变更）。
4. **离线降级**：保留 `cached_manifest_json`，前端渲染侧栏入口与离线占位。

### 5.4 后端 HTTP API

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/connectors` | 统一返回内置与动态连接器（新增 `dynamic`、`scope`、`local_state`（`pending_local` / `pending_trust` / `enabled` / `disabled`）、`manifest`、`ui_nonce`、`pending_perms`、`runtime_mode`、`install_hints`、`dev_mode`） |
| `POST /api/connectors/dynamic/probe` | 输入地址/清单路径/认证，试探拉取并校验清单，返回预览（页面/Widget/权限/services/install/推断 scope），不落库 |
| `POST /api/connectors/dynamic` | 新建（便携登记 + 本机状态，视为本机已信任） |
| `PUT /api/connectors/dynamic/{id}` | 更新便携配置 |
| `PUT /api/connectors/dynamic/{id}/local` | 更新本机配置（覆盖地址、启动方式、服务绑定、开发模式、启用/停用） |
| `POST /api/connectors/dynamic/{id}/trust` | 在本机启用/确认信任（探测 + 身份核对 + 返回待批权限，二次提交确认） |
| `DELETE /api/connectors/dynamic/{id}` | 删除登记与本机状态；可选 `?remove_generated_service=1` |
| `POST /api/connectors/dynamic/{id}/refresh` | 立即重拉清单、`ui_nonce++` 并广播重载 |
| `PUT /api/connectors/dynamic/{id}/permissions` | 批准/撤销 `permissions` / `host_permissions` |
| `POST /api/connectors/dynamic/{id}/generate-service` | 「为它创建服务」（§4.2） |
| `POST /api/connectors/{id}/service`、`GET /api/connectors/{id}/runtime` | 复用现有服务控制与运行态接口 |
| `ALL /api/x/{id}/*` | 透明反代到外部程序 API |
| `ALL /api/connector-host/v1/{id}/*` | 连接器 UI 调用宿主能力的权限校验端点（复用 `internal/plugins/host.go` 处理器；不含 KV） |
| `GET /connectors-ui/{id}/{rev}/*` | 会话鉴权的 ESM 静态资源反代 |

---

## 6. 前端统一运行时、SDK 与交互设计

### 6.1 抽取共享 UI 挂载运行时

将 `web/src/plugins/` 运行时（`PluginMount.tsx`、`PluginHost.tsx`、`PluginWidget.tsx`、`runtime.ts`）抽象为「扩展运行时内核」，支持 `kind: 'plugin' | 'connector'`：

* 模块加载源：插件 `/plugins/<id>/<version>/<entry>?v=<nonce>`；连接器 `/connectors-ui/<id>/<ui_nonce>/<entry>`。
* 宿主 API 前缀：插件 `/api/plugin-host/v1/<id>`；连接器 `/api/connector-host/v1/<id>`。
* 复用：Shadow DOM 与 `db-*` 样式变量、`PageKeeper` 保活、`setPageNav` 与 Hash 同步、工作台 Widget（`connector:<id>:<widgetId>`）、`RightDockHost`、⌘K 命令、笔记引用、`runAsLeader`。
* `ctx.storage` 对连接器不提供（或提供仅内存的空实现并在开发模式警告）。

### 6.2 `DashbordConnectorContext`

```ts
export interface ConnectorRuntimeInfo {
  mode: 'external' | 'service'
  state: 'running' | 'stopped' | 'failed' | 'not_installed' | 'unknown'
  services?: { kind: string; scope: string; ref: string; name: string; state: string; message?: string }[]
}

export interface ConnectorStatusInfo {
  state: 'ok' | 'error' | 'unknown' | 'disabled'
  message?: string
  version?: string
  checked_at?: string
}

export interface DashbordConnectorContext extends Omit<DashbordPluginContext, 'storage'> {
  readonly connectorId: string
  connector: {
    /** 经 /api/x/<id>/<path> 透明反代访问外部程序 API（JSON/FormData/SSE/流式响应） */
    fetch(path: string, init?: RequestInit): Promise<Response>
    /** 读取/订阅健康状态 */
    getStatus(): ConnectorStatusInfo
    onStatusChange(cb: (status: ConnectorStatusInfo) => void): CleanupFn
    /** 查询本机绑定服务的运行态 */
    getRuntime(): Promise<ConnectorRuntimeInfo>
    /** 控制本机已绑定的服务（经 localsvc；未绑定时报错） */
    controlService(action: 'start' | 'stop' | 'restart'): Promise<ConnectorRuntimeInfo>
    /** 打开扩展中心并聚焦当前连接器 */
    openSettings(): void
  }
}
```

`wsUrl(path)` 随 Phase 3 WebSocket 透传一并提供。类型生成到 `sdk/dashbord-connector-sdk.d.ts`。

### 6.3 离线 / 待启用占位

由宿主统一渲染，不加载外部 ESM：

* **待在本机启用**（同步来的登记）：侧栏灰色入口；主页面显示「来自其他设备的连接器」卡片——工具名、`scope`、安装提示（`per_device`）、「在本机启用」按钮；工作台 Widget 显示紧凑占位。
* **待确认**（地址变化 / 身份不符）：说明原因、新旧地址对比、「重新确认」。
* **离线**（已信任但不可达）：错误原因、目标地址、上次检查时间；绑定了服务时提供「启动 / 重启」与系统服务日志；「立即重试」「打开配置」。恢复 `ok` 后自动挂载外部 UI。

### 6.4 路由、侧栏与扩展中心

1. **路由（`web/src/shell/hash.ts`）**：`setKnownPluginPages` 扩展为 `setKnownDynamicPages(ids)`，涵盖插件与连接器页面（包括待启用状态的连接器，避免刷新跳回工作台）。
2. **侧栏与工作台**：侧栏顺序与布局 ID 用 `connector:<id>` / `connector:<id>:<widget>`（在 `shell/sidebarOrder.ts` 中与 `plugin:<id>` 平行映射）；`workspace.Service` 新增 `ConnectorWidgets` / `ConnectorPages`。
3. **扩展中心（`web/src/components/ConnectorsModal.tsx`）**：
   - 「＋ 添加外部连接器」向导：地址 + 认证 → 探测 → 预览（名称、版本、页面/Widget、权限、推断的 `scope` 可改）→ 启动方式（自管 / 绑定已有服务 / 为它创建服务）→ 确认。
   - 详情页：便携配置、本机配置（本机地址、启动方式、服务）、权限管理（增权审批条）、开发模式（关闭缓存 + 重载按钮）、删除。
   - 列表中「待在本机启用」的连接器单独分组置顶。

---

## 7. 多端同步与整机备份（遵循 `AGENTS.md` 强制清单）

### 7.1 同步归属决策

**新增独立同步模块 `connectors`**（`store.SyncModConnectors = "connectors"`）。同步的是「我在用哪些外部工具、怎么连」的**登记目录**，不是工具本身，也不是它在每台机器上的接线与启用状态。

* **包含（实体 `connector`，`entity_id = UUIDv5("connector", id)`，`store.ConnectorSyncID(id)`）**，按三个字段组做字段级合并：
  - `base`：`name`、`scope`、`expected_manifest_id`、`base_url`、`manifest_path`、`auth_type`、`auth_settings`、`install_hints`。
  - `secrets`：仅 `opts.IncludeCredentials == true` 时导出；关闭时导出脱敏标记，接收方保留本机已有凭据。
  - `grants`：`granted_perms`、`granted_hosts`（排序去重）。
  - 删除（墓碑）。
* **明确排除（不同步）**：
  - `dynamic_connector_local` 全表：`enabled`（各设备可用性不同，与 tailscale 适配器排除 `enabled` 一致）、本机信任确认、本机地址、启动方式与服务绑定、生成服务的参数（本机路径）、缓存清单、`ui_nonce`、待批权限、开发模式。
  - 健康状态等运行态指标。
  - 外部程序自身的业务数据（归原始程序管理）。
  - 生成的 systemd/launchd 单元文件与安装产物。
* **已由其他模块覆盖**：侧栏顺序与工作台布局中的 `connector:*` ID 随 `preferences` 同步；接收方连接器未启用时渲染占位。

### 7.2 接收方行为

* **新登记**：只写 `dynamic_connectors`，不创建 local 行 → 呈现「待在本机启用」；不探活、不加载代码、不安装、不启动。
* **`base_url` 变更**（`shared` 且本机无覆盖）：有效地址变化 → 本机信任失效 → 「待确认」。
* **`grants` 变更**：撤销立即生效；新增权限在本机「已信任」时直接生效（审批结果跨设备共享），未信任时在确认环节展示。
* **远端删除**：删除登记与本机 local 行；**不停止任何进程、不删除生成的服务单元**（本机单元可在本机「本机服务」中自行处理）。

### 7.3 8 项检查清单落实

1. **Outbox 写入钩子一致**：本地对 `dynamic_connectors` 的新建/修改/删除/权限批准与撤销/`install_hints` 更新均调用 `s.RecordSyncChange(SyncModConnectors, "connector", store.ConnectorSyncID(id), deleted)`，与 `ExportAll` 使用同一 ID。对 `dynamic_connector_local` 的任何写入**不**记同步变更。
2. **防回环**：`SyncUpsertDynamicConnector` / `SyncDeleteDynamicConnector` 不调用 `RecordSyncChange`；导出对集合排序，剔除时间戳；`install_hints` 仅在清单 `version` 变化时改写，保证收敛后二次同步 0 字节。
3. **弱引用与级联安全**：local 表无硬外键；远端删除仅按 §7.2 清理；笔记引用 `data-connector-block` 按快照降级容忍悬空。
4. **凭据与本机路径隔离**：`secrets` 受 `IncludeCredentials` 控制且关闭时不清空接收方；本机地址、服务绑定、生成参数全部在 local 表；不读取或上传任何磁盘文件。
5. **离线并发与确定性收敛**：
   - 实体级 `base.LocalDirty` 时按字段组比较 `FieldHLCs`，不盲目覆盖未推送的本地改动。
   - 两台设备离线各自新建同一 `id`：落到同一实体，按字段组合并；`per_device` 地址本就在本机表，无冲突；`shared` 地址取 HLC 较新者，另一台设备因有效地址变化自动转「待确认」，**不生成冲突副本**。
   - `grants` 三方合并，任一端的显式撤销保留。
6. **快照与整机备份往返**：`internal/syncer/adapters/connectors.go` 实现 `ExportAll`、`ExportEntity`、`ApplyRemote`、`RestoreSnapshot`；恢复后登记、权限、凭据（若包含）完整还原，本机 local 行保持不变。
7. **SSE 与 UI 文案**：`engine.go` 的 `emitModuleChanged` 增加 `case store.SyncModConnectors:` 发 `connectors.changed` 并调用 `connector.Manager.ReloadFromStore()`；前端刷新连接器列表、侧栏与工作台。`SyncSettingsPanel.tsx` 的 `MODULE_META` 写明：「同步：外部连接器登记、地址（共享实例）、认证方式、已批准权限、凭据（需开启同步凭据）。不同步：每台设备的启用状态与信任确认、本机地址、服务绑定、工具本身及其数据。」同时在 `store/sync.go` 的 `AllSyncModules`、`cmd/dashbord/main.go` 登记。
8. **回归测试** `internal/syncer/adapters/connectors_test.go`：
   - 双向增删改；
   - 接收方新登记呈「待在本机启用」，不探活、不建 local 行；
   - `shared` 地址变更使接收方信任失效，`per_device` 地址变更不影响；
   - 无凭据同步保留本机密钥；
   - `enabled`/local 表不受远端影响；
   - 离线同 ID 并发新建收敛、权限撤销三方合并；
   - 二次同步 0 字节；
   - 快照/整机备份恢复往返。

---

## 8. 官方示例外部连接器（`examples/connectors/task-shelf`）

零外部依赖（Go 标准库 + 原生 ESM）的示例程序（轻量书签/片段库）：

* **自主存储**：数据存在示例程序自己目录下的 JSON/SQLite 文件中。
* **认证**：`--token <secret>` 开启 Bearer 鉴权，验证反代注入凭据且浏览器侧无泄露。
* **协议暴露**：
  - `GET /.well-known/dashbord-connector.json`（含 `install` 提示示例）
  - `GET /healthz`
  - `GET/POST/DELETE /api/items` + `GET /api/events`（SSE）
  - `GET /dashbord-ui/*`（演示 `registerPage`、`setPageNav`、`registerWidget`、`registerCommands`、`ctx.connector.fetch`、`notify`）
* **配套文档**：`docs/connectors.md` 开发者指南（对标 `docs/plugins.md`），包含清单规范、`scope` 选择建议、如何写一个能被「为它创建服务」托管的程序（前台运行、监听地址参数化、优雅处理 SIGTERM）。

---

## 9. 分阶段实施计划与验收

### Phase 1：最小可用闭环（ESM + 本机）
- 共享清单类型与连接器清单校验（含 `install`、`expected_manifest_id`）。
- 迁移 `dynamic_connectors`、`dynamic_connector_local` 与 store CRUD。
- `internal/connector/dynamic.go`：动态查表路由、HTTP + SSE 反代（头剥离、限额、SSRF 门控）、探活、清单刷新、身份核对、本机信任状态机。
- `MountRoot`：`/connectors-ui/*`；`/api/connector-host/v1/{id}/*` 复用插件宿主处理器。
- 启动方式：`external` 与绑定已有服务（`localsvc`）；安装仅展示提示。
- 前端：运行时内核抽取、`ctx.connector`、路由/侧栏/工作台接入、添加向导、离线与待启用占位。
- `examples/connectors/task-shelf` 与 `docs/connectors.md` 初版。
- 验收：启动示例 → 探测接入 → 页面/二级侧栏/Widget 渲染并写入持久化 → 停掉示例看离线占位 → 经绑定服务一键重启恢复 → `?safe_mode=1`。

### Phase 2：多端同步、增权审批与开发模式
- `connectors` 同步模块全量接入（§7）及测试套件。
- 增权审批（沿用旧版 UI）、开发模式热重载。
- 「为它创建服务」（systemd user / launchd agent，复用 `internal/autostart`）。
- 验收：双设备模拟——A 新建 → B 呈待启用 → B 在本机启用（`shared` / `per_device` 两种）→ A 改地址使 B 转待确认 → A 撤销权限 B 立即生效 → 二次同步 0 字节。

### Phase 3：WebSocket 与 iframe
- WebSocket 透传（含 `Origin` 校验）与 `ctx.connector.wsUrl`。
- iframe 模式：路径限定嵌入 Cookie、`iframe_base_path_aware` 前置条件、「在新标签页打开」兜底。

### Phase 4（可选）
- 声明式一键安装（docker / brew / github_release + sha256 校验）。
- 内置连接器 `ExternalUIProvider` 覆盖试点。

---

## 10. 实施进度与偏差记录（2026-12-09）

**已完成（Phase 1 全部 + Phase 2 的同步与增权审批）**：
- 后端
  - `internal/extconn`：清单校验、状态机、探活、清单刷新（ETag）、身份核对、HTTP/SSE 反代、`/connectors-ui/{id}/{nonce}/*` 资源、两步信任确认、服务绑定（经 `localsvc`），测试见 `extconn_test.go`。
  - `internal/plugins/connector_host.go`：复用插件宿主 API。
  - `internal/store/dynamic_connectors.go`：两张表。
- 同步：`connectors` 模块（`internal/syncer/adapters/connectors.go`）。
  - 字段组为 base、secrets、grants，按组合并。凭据受 `sync_credentials` 控制。
  - 快照恢复和整机恢复都不触碰本机状态。
  - 双设备测试 5 项。
  - SSE 刷新事件为 `connectors.changed`。
  - 同步设置面板已登记该模块，默认关闭。
- 前端
  - 连接器以 `kind: 'connector'` 伪插件的形式并入插件运行时。
  - 布局 ID 为 `connector:<id>[:<widget>]`。
  - 页面、二级侧栏、工作台组件、右侧面板、命令面板、侧栏排序均已接入。
  - 待启用、待确认、离线三种占位（`plugins/ConnectorPlaceholder.tsx`）。
  - 扩展中心 › 外部程序：添加向导、详情、信任流程、权限、服务控制（`components/DynamicConnectors.tsx`）。
  - 小屏下使用横向滚动列表和单列表单。
- 示例与文档
  - `examples/connectors/task-shelf`（标准库 + SSE + Bearer）。
  - `docs/connectors.md`。
  - `sdk/dashbord-connector-sdk.d.ts`。
- 端到端已验证：探测（含 401 提示）→ 添加 → 代理注入 Token → 资源 → SSE 逐事件刷新 → 组件自动加入工作台 → 停用后代理返回 409 → 删除后程序仍在运行。

**与方案的偏差**：
1. **接口**：动态连接器使用独立的 `/api/connectors/dynamic` 列表，没有合并进 `GET /api/connectors`。服务和运行态接口挂在 `/connectors/dynamic/{id}/service|runtime` 下。服务控制的能力门控为 `CapLocalInstall`。
2. **增权**：新版本请求新权限时，没有沿用旧版 UI，而是直接加载新版本，新增能力在批准前由服务端拒绝（宿主身份只携带「已批准 ∩ 清单仍声明」的权限）。这样不需要缓存旧版资源。
3. **授权合并**：`grants` 按字段组「最后写入者胜」合并，没有做三方集合合并。撤销与新增并发时以较新的一方为准。
4. **存储**：`ctx.storage` 是内存实现，`getSettings()` 返回 `{}`，连接器权限列表里也去掉了 `storage` 和 `settings`。
5. **尚未实现**：
   - 内置连接器 `ExternalUIProvider` 覆盖试点（Phase 4 可选项，需要 proxyd 等上游先提供清单）。

**Phase 2 补完（2026-12-09）**：
- 「为它创建服务」：实现在 `internal/extconn/servicegen.go`。
  - 接口：`GET /connectors/dynamic/service-unit` 查询本机是否支持；`PUT` / `DELETE /connectors/dynamic/{id}/service-unit` 生成或删除，门控为 `CapLocalServices`。
  - 删除连接器时带 `?remove_service=1` 可同时删除生成的服务，同样需要该能力。
  - 只生成用户级服务。Dashbord 以 root 运行时不提供。
  - 生成参数保存在本机字段 `service_spec`，不同步。
  - 偏差：可以在「待在本机启用」状态下生成服务。这时只创建一个未信任的本机行（`TrustedURL` 为空，状态仍是待在本机启用），不会探测地址，也不会加载界面，以解决「每机一份」程序要先跑起来才能确认信任的问题。
- 开发模式热重载：实现在 `internal/extconn/devwatch.go`。每 2 秒检查一次清单（借助 ETag）和本机已加载过的界面文件（最多 64 个）的内容哈希，有变化就把 `ui_nonce` 加 1，前端随之自动重载。
- 示例程序新增 `--ui-dir` 参数，可以直接从磁盘提供界面文件。

**Phase 3（2026-12-09）**：
- WebSocket 透传：`/api/x/{id}/*` 收到 `Upgrade: websocket` 时，经同一个反代建立隧道，处理方式与 HTTP 代理相同（剥离浏览器身份、注入凭据）。浏览器握手的 `Origin` 必须是面板自己的地址（全局 origin 守卫和代理各检查一次）。前端提供 `ctx.connector.wsUrl(path)`。
- iframe 模式：实现在 `internal/extconn/embed.go`，前端为 `web/src/plugins/ConnectorFrame.tsx`。
  - 清单可以写 `ui.mode: "iframe"`，配合 `iframe_path` 和 `iframe_base_path_aware`。iframe 模式只能提供一个页面，权限会被清空。
  - **偏差：鉴权改用路径令牌，而不是路径限定的嵌入 Cookie。** 原因是 `SameSite=None; Secure` 的 Cookie 在纯 HTTP 的局域网地址上会被浏览器拒收。令牌的签发接口是 `POST /api/connectors/dynamic/{id}/embed`，需要面板会话。令牌只在内存里，闲置 4 小时或累计 24 小时后失效。修改本机配置或删除连接器时会作废。响应一律加 `Referrer-Policy: no-referrer`，防止令牌经 Referer 泄露。
  - 隔离方式：iframe 的 `sandbox` 属性加上响应头 `CSP: sandbox`，都不含 `allow-same-origin`。所以在新标签页里打开也是不透明源。
  - 全局 origin 守卫放行 `/connectors-embed/`，因为沙箱页面的请求带 `Origin: null`。这条路径不认面板 Cookie，所以不存在 CSRF 问题。由于同样的原因，嵌入路径回应 CORS 时允许任意来源（`*`），并自行处理预检。
  - 只去掉嵌入路径上的 `X-Frame-Options` 和 CSP 里的 `frame-ancestors` / `sandbox`，再加上 `frame-ancestors 'self'`。重定向如果指向上游自身，会挪到前缀下。
  - 未声明 `iframe_base_path_aware` 的程序，只提供「直接打开」原地址，不经反代在新标签页打开（因为照样会因绝对路径出错）。
  - 页面保活：插件页移动时优先用 `Element.moveBefore`，并改在 layout effect 里移出，避免 iframe 在模块切换时被卸载、重载。
  - Service Worker 不再接管 `/connectors-ui/` 和 `/connectors-embed/`，避免把嵌入页面缓存成面板的离线外壳。
- 示例：`examples/connectors/live-board`，iframe 模式，用 WebSocket 实时刷新。
- 多端同步：这一期没有新增持久化数据。嵌入令牌只在内存里，属于本机运行态，不同步。`ui.mode` 等字段随清单缓存在本机表里，各设备自己拉取清单。
- 验证：
  - 单元测试覆盖 WS 隧道与 Origin 拒绝、嵌入页的头部、重定向、CORS 预检、令牌过期与撤销、origin 守卫豁免。
  - 用无头 Chrome 实测：页面内 `origin` 为 `"null"`，访问 `/api` 被拦截，localStorage 抛出 SecurityError；POST（带预检）和 WS 实时刷新正常；切换模块后 WS 不重连。

**Phase 4（2026-12-09）**：一键安装
- 后端：`internal/extconn/install.go`。
  - 接口：`GET` / `POST /connectors/dynamic/{id}/install`，分别是预览（可用的方式及确切步骤）和在后台执行，执行进度可以在任务托盘里看到。`POST` 受 `CapLocalInstall` 门控。
  - 安装来源是登记里同步来的 `install_hints`。在本机执行前会重新校验，所以「待在本机启用」的每机一份连接器也能直接安装，这正是 §4.4 的场景。
- 三种方式：
  - docker：创建 `dashbord-connector-<id>` 容器并绑定。同名容器若由 Dashbord 创建（以标签判断）就沿用，否则不动它。
  - brew：先 `brew install`；只有 formula 提供服务时才启动并绑定。
  - github_release：选择附件 → 强制 sha256 校验（来源依次为 GitHub `digest`、`<附件>.sha256`、checksums 文件，都没有就拒绝）→ 解压到 `<数据目录>/tools/<id>/` 并原子替换 → 复用「为它创建服务」。
- GitHub 访问：复用插件模块的 GitHub 客户端（`plugins.Module.GitHubRelease` / `GitHubAsset`），包括已保存的 Token 和经 proxyd 的回退。
- 安装完成只绑定服务，不改变信任状态。
- 多端同步：没有新增同步数据。下载的可执行文件、生成的服务和绑定都属于本机，已有的本机表本来就不同步。
- 前端：`web/src/components/ConnectorInstaller.tsx`。「安装提示」里每种方式旁有「一键安装」按钮，点开后显示步骤确认；github_release 方式可以选版本和开机自启。之后显示实时日志。
- 测试：`install_test.go`。
  - docker：创建、外来容器、沿用已有容器。
  - brew：有服务和无服务两种情况。
  - github_release：自动选附件、摘要错误和缺失时拒绝安装、使用附件摘要、生成单元并启动。
  - 附件匹配和 checksums 文件解析。
- 未做：内置连接器 `ExternalUIProvider` 覆盖试点。上游 proxyd / tailscale 目前不提供连接器清单，接口先不引入。
