# 服务器模式（远程部署 + 浏览器访问，含手机端）· 设计方案

> 状态：🚧 Phase 1 已实现（2026-12-09，分支 `feat/server-mode`）；Phase 2 已实现（2026-12-09，分支 `feat/server-mode-p2`）；Phase 3 待实施。
> 关联：[桌面端](desktop-app.md)、[功能模块开关](module-switch.md)。部署步骤见 [../server-deploy.md](../server-deploy.md)。

## 1. 背景与目标

手机上要能写笔记、看日程、读 RSS 和行情。桌面端方案（[desktop-app.md](desktop-app.md)）只管本机，所以另外在一台常驻在线的服务器上部署 Dashbord，任何设备都通过浏览器访问。

**非目标**：
- 不做原生手机 App；
- 不让手机直接成为 R2 同步设备；
- 不把桌面端变成连接服务器的纯客户端。

## 2. 已确认的决策

| 维度 | 决策 |
|---|---|
| 拓扑 | 服务器是 R2 同步的**独立节点**。笔记、日程、RSS、行情和桌面互通；本机仓库、本机服务、proxyd 仍由桌面管理 |
| 访问方式 | **域名 + Caddy HTTPS**。不走公网明文 HTTP：口令和会话会裸传，而且浏览器只在安全上下文里开放剪贴板、通知和 PWA |
| 高危能力 | 本机服务、sudo、项目脚本、代码运行、文件浏览、本机终端这些能力**默认关闭**。只能在服务器上设置 `DASHBORD_ALLOW_EXEC=1` 显式开启 |
| 画像来源 | 只认环境变量 `DASHBORD_PROFILE=server`，不写数据库，不同步 |

## 3. 实现（Phase 1）

### 3.1 运行画像（`internal/config/config.go`）
- `Profile`：`desktop`（默认）或 `server`。
- `AllowExec`：读取 `DASHBORD_ALLOW_EXEC`。
- `RequireAuth()`：server 画像下，或者监听地址不是回环地址时，返回 true。
- server 画像下的默认值：
  - proxyd 控制台代理（9528）关闭；
  - `DASHBORD_TRUSTED_PROXIES` 默认为 `127.0.0.1,::1`。

### 3.2 安全底线（`internal/core/auth.go`）
- **必须鉴权**：`RequireAuth` 时，就算口令和 `DASHBORD_TOKEN` 都没设，API 也不会开放。
- **初始化令牌**：启动时生成一次性**初始化令牌**（setup token），打印到日志，只存在内存里。
  - 设好第一个口令后，令牌立即失效；
  - 每次启动都会重新生成，直到设置了口令为止。
- **口令不能清除**：服务器模式下不允许清除口令，`password_mandatory` 字段告诉前端隐藏「清除口令」按钮。
- **可信代理**：
  - 只有直连地址在可信列表里时，才读取 `X-Forwarded-For` 和 `X-Forwarded-Proto`；
  - 客户端 IP 取 XFF 里最右侧那个不可信的地址，登录限流按这个真实 IP 计算；
  - 请求是 HTTPS（直连 TLS，或可信代理传来 `https`）时，Cookie 加 `Secure`。
- **`/api/host`**（需要登录）：返回画像、主机名、时区、`secure`、`local_client`。`/api/health` 只多返回一个 `app` 字段，不泄露主机名。

### 3.3 主机能力（`internal/features/capabilities.go`）
- 状态有三种：`available`、`unavailable`（主机做不到）、`restricted`（策略禁止）。
- 属于 `exec` 组的能力在 server 画像下都是 `restricted`，除非设置了 `DASHBORD_ALLOW_EXEC=1`。
- 和功能开关（409 `module_disabled`）是两套独立机制。能力不满足时返回 **403 `capability_unavailable`**，前端显示「在此主机不可用」，没有「启用」按钮。
- **路由拦截表**在 `internal/core/capgate.go`。`TestCapRulesMatchRoutes` 会遍历真实路由，防止表和路由对不上。
- **模块内也有检查**，作为兜底：
  - `deployer.Engine.BuildGuard`：只要涉及本地构建，任何入口都要过这一关；
  - `practice.RunGuard`：编译和运行代码前检查；
  - `devtools.Module.PublicOnly`：HTTP 调试只允许请求公网地址，连接时检查解析后的 IP，防 DNS rebinding 和跳转到内网；
  - `frp.Module.LocalAllowed`：前端靠已有的 `local_unsupported` 字段隐藏本机 frpc。

| 能力 | 范围 | server 画像 |
|---|---|---|
| `local.services` | 整个本机服务模块（`/api/local/*`） | exec |
| `projects.scripts` | 脚本运行、发布、写 CI 文件 | exec |
| `deploy.build` | 本地构建（路由和 Engine 都检查） | exec |
| `deploy.fs` | 文件浏览、`~/.ssh` 扫描、本机密钥路径、导入本地产物 | exec |
| `practice.run` | 代码运行 | exec |
| `terminal.local` | proxyd 本机终端 | exec |
| `connectors.install` | 在本机安装外部工具、控制它们的服务 | exec |
| `net.private` | HTTP 调试访问回环、私网、元数据地址 | exec |
| `autostart` | 修改面板自身的服务单元 | exec |
| `tools.binary` | yt-dlp、go 路径与更新，插件 dev-link | exec |
| `frp.local` | 本机 frpc | unavailable |

笔记、日程、RSS、行情、热点、AI、插件、源码、学习（卡片和面试），以及部署的远程操作（SSH、Caddy、DNS、frps、WebSSH）在服务器上都正常可用。

### 3.4 前端
- `shell/features.tsx` 新增 `useCapability`、`useHostInfo`、`useHostLabel`。
- `components/CapabilityUnavailable.tsx`：用作整页占位，以及单个操作的提示条。
- 接入了能力判断的地方：
  - 本机服务（侧栏改名为「服务器本机」，不再发起轮询）；
  - sudo 设置；
  - 开机自启；
  - 代码运行按钮；
  - 项目脚本运行按钮；
  - proxyd 端口页上的主机名；
  - 登录页的初始化令牌流程，登录后直接跳到设置口令；
  - 时区不一致提示（不新增任何持久化数据）。
- `ui/clipboard.ts` 的 `copyText`：在纯 HTTP 下回退到 `execCommand`。全仓库已经没有直接调用 `navigator.clipboard` 的地方。

## 4. 多端同步归属（AGENTS.md §1）

**决策：明确排除。** 画像、能力探测结果、`DASHBORD_ALLOW_EXEC`、可信代理、初始化令牌都只存在于环境变量或运行时，不写 `dashbord.db`，也不进入 outbox、快照或整机备份。原因写在 `capabilities.go` 文件头注释里。

服务器加入同步不需要新适配器：在服务器上新建实例，填同一组 R2 配置和同步口令即可，它会作为一个新设备加入。**不要复制桌面的 `dashbord.db` 或 `master.key`**，否则两边会是同一个设备 ID，同步游标和自我识别都会出错。在 `SyncSettingsPanel` 里给 proxyd 补了一条说明：服务器节点建议不勾选。

## 5. 分期
- **Phase 1（已完成）**：画像、安全底线、能力注册表、前端不可用状态、剪贴板、时区提示、手动部署文档。
- **Phase 2（已完成）**：
  - 一键部署向导：入口在「机器工作台 › 工具与扩展 › Dashbord 服务器」。
    - 后端：`internal/dashbordserver`（渲染 systemd 单元、Caddy 站点和各段脚本）和 `deploy/dashbord_server.go`（`POST /api/hosts/{id}/dashbord-server`，走 InitTask 后台任务；`POST /api/dashbord-server/preview`）。
    - 程序来源：本机与目标同为 linux 且架构相同时上传本机程序，否则在目标机器上下载最新 Release，也可以填自定义地址。
    - 步骤：Cloudflare DNS（可选）→ 写 systemd 单元，创建 `dashbord` 用户，数据放在 `/var/lib/dashbord/.dashbord`，等待 `/api/health` → `EnsureCaddy`，再用 `caddy.ApplySite` 写 `dashbord-panel.caddy`（校验失败自动回滚）。
    - 首次登录：从 journal 读出初始化令牌，先下发同步配置（可选），再设置访问口令。设好口令后令牌即失效。令牌放在 stdin 的请求头里，请求体放在 0600 临时文件中，都不会出现在命令行上。重新安装时如果已经设过口令，这一步跳过，不改动口令和同步配置。
    - 下发的同步配置：沿用本机的存储和同步口令；`device_id` 留空，由服务器自己生成；不勾选 proxyd 和 tailscale。
    - 同步归属：向导的输入不写入数据库，口令只经 SSH 发给新实例，属于明确排除。
  - 手机端第一批：
    - PWA：`web/public/manifest.webmanifest`、`sw.js` 和图标。导航请求网络优先、`/assets/` 缓存优先，`/api/` 和 `/plugins/` 一律不缓存。`webui` 为不同资源设置 Cache-Control。
    - 移动外壳 `#m`（`web/src/mobile/`），包含「记录」和「笔记」两个 Tab。以独立应用方式打开，或者在触屏窄屏上打开时，自动进入移动外壳；底栏「桌面版」按钮可以切回桌面版。
    - 笔记编辑：防抖保存。未保存的改动会备份到 localStorage；重新打开时，如果服务器上的 `updated_at` 没变，就重新提交这些改动，否则另存为「手机未保存副本」。
- **Phase 3**：
  - 手机端离线暂存：IndexedDB 里的 outbox，加上 `Idempotency-Key` 防重复。`idempotency_keys` 表只在本机使用，排除同步；
  - 笔记更新带 `base_updated_at`，不一致时返回 409 并生成冲突副本；
  - 「日程」「阅读」两个 Tab；
  - 用 Web Push 推送日程提醒。
