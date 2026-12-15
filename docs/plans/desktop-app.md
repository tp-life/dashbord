# macOS 与 Linux 桌面端 · 设计方案

> 状态：📝 方案已确认，待实施（2026-12-07）；2026-12-09 对照代码评审修订（数据目录锁、固定端口、子进程托管、通知去重、事件流令牌、拖放/下载、IPC 路径收窄等）。
> 架构：Tauri v2 + 现有 Go 单二进制（Sidecar / 附着复用）。

## 1. 背景与目标

Dashbord 当前以纯 Go 单二进制（`CGO_ENABLED=0`）内嵌 React 19 / Vite 前端运行，默认监听 `127.0.0.1:9527`（另含 `9528` 的 `proxyd` 控制台单点登录代理），通过 `internal/autostart` 支持 macOS `launchd` 与 Linux `systemd` 后台常驻。

桌面端的目标是在**完全不破坏现有纯 Go CLI、无头常驻服务与浏览器访问体验**的前提下，提供本机开箱即用的原生桌面形态：

1. **独立应用体验**：独立窗口与 Dock / 任务栏图标、系统托盘常驻、关闭主窗口隐藏到后台。
2. **系统级能力集成**：原生系统通知（日程提醒、任务失败/错误告警）、全局快捷键呼出（含聚焦 `⌘K`）、深浅色跟随系统。
3. **零配置开箱即用**：双击 `.app` / `.dmg` / `AppImage` 或系统包安装即用，无需手配终端命令或记忆 `127.0.0.1:9527`。
4. **深度原生能力**：原生文件/目录选择器、系统钥匙串（macOS Keychain / Linux Secret Service）托管主密钥、`dashbord://` URL Scheme 深链。

**非目标**：
- 不做「连远程/局域网其他机器 Dashbord」的纯客户端模式（桌面端聚焦本机工作台）；远程访问与手机端见 [服务器部署](../server-deploy.md)；
- 不重写或拆分现有 Go 后端业务逻辑，不引入 CGO 破坏纯 Go 交叉编译；
- 第一阶段不强依赖付费 Apple Developer ID 证书与自动热更新服务器（但预留接入点）。

## 2. 已确认的决策总览

| 维度 | 决策 |
|---|---|
| 技术选型 | **Tauri v2 + 现有 Go 单二进制（Sidecar）**（包体小、内存低、纯 Go 后端零侵入） |
| 仓库组织 | **Monorepo 同仓 `desktop/` 目录** + `web/src/shell/desktop.ts` 薄封装 |
| 后端生命周期 | **附着优先 + 自动拉起 Sidecar**（检测到已运行本机服务则复用，否则托管内置 Go 进程）；Go 侧以**数据目录 `flock`** 兜底保证单写入实例 |
| 端口策略 | 首次分配后**固定端口写入 `desktop.json`**，仅冲突时更换（localStorage / IndexedDB / Service Worker 按 origin 含端口隔离） |
| WebView 加载方式 | **直接加载 Go 的 `http://127.0.0.1:<port>`** + 最小权限白名单 Tauri IPC |
| 窗口与标题栏 | **单主窗口**；macOS `Overlay` 沉浸式标题栏、Linux 保留系统/WM 原生边框 |
| 外链与次级页面 | 普通外链调用系统默认浏览器；**`proxyd` 9528 控制台用次级 Tauri WebView 窗口打开** |
| 托盘隐藏策略 | **隐藏保活 WebView**（`window.hide()`）+ **Rust 侧订阅 SSE 驱动通知与托盘状态** |
| 全局快捷键 | macOS / Linux X11 直接注册；**Linux Wayland 采用 Portal + 单实例 CLI/深链双轨兜底** |
| 系统钥匙串 | **可选迁移 + 匿名管道 FD 传参 + 自动降级**（默认兼容 `~/.dashbord/master.key`） |
| 签名与更新 | 暂不依赖付费 Apple 证书（无签名/ad-hoc + 应用内新版本提示），预留签名公证钩子 |
| 分发覆盖 | macOS `.dmg`（arm64/Intel）、Linux `.deb`/`.rpm`/`AppImage`（x86_64/arm64）、Arch `PKGBUILD` |
| 多端同步归属 | **明确排除同步**，全部桌面偏好仅本机存储（`~/.dashbord/desktop.json`） |

## 3. 整体架构

```mermaid
flowchart LR
    subgraph Desktop["Tauri v2 桌面壳 (Rust)"]
        SingleInst["单实例锁 + dashbord:// 深链 + --toggle"]
        Supervisor["后端探测 / Sidecar 托管"]
        Keychain["系统钥匙串 (可选)"]
        Tray["系统托盘 + 原生通知 + 全局快捷键"]
        SSEClient["Rust SSE 订阅器"]
        MainWin["主 WebView (http://127.0.0.1:port)"]
        SubWin["次级 WebView (proxyd :9528)"]
    end

    subgraph Backend["现有 Go 后端 (CGO_ENABLED=0)"]
        API["HTTP / API / SSE / WS / 内嵌前端"]
        Crypto["AES-256-GCM 主密钥加载"]
        Store["~/.dashbord/dashbord.db"]
    end

    SingleInst --> MainWin
    Supervisor -->|健康探测 / 拉起或附着| API
    Keychain -->|--master-key-fd 匿名管道| Crypto
    SSEClient -->|/api/events/stream| API
    SSEClient --> Tray
    MainWin -->|同源 HTTP/SSE/WS/插件| API
    MainWin -.->|最小白名单 IPC| Desktop
    SubWin -->|复用 Session Cookie| API
    API --> Store
```

### 3.1 仓库目录规划

```text
dashbord/
├── cmd/dashbord/              # 现有纯 Go 后端入口（新增数据目录锁、--parent-pid、--master-key-fd、--events-token-fd、健康接口字段）
├── internal/                  # 现有 Go 模块（不引入 CGO 依赖）
├── web/src/shell/desktop.ts   # 前端桌面能力薄封装（浏览器环境安全降级）
├── desktop/                   # Tauri v2 桌面端目录
│   ├── splash/                # 极轻本地启动页（等待 Go 就绪期间展示，跟随系统深浅色）
│   ├── src-tauri/
│   │   ├── Cargo.toml
│   │   ├── tauri.conf.json
│   │   ├── capabilities/      # 最小权限白名单 IPC 声明
│   │   ├── icons/             # 基于 docs/assets/logo.svg 生成的各平台图标与托盘模板图
│   │   ├── binaries/          # 构建期放入的 Go Sidecar（gitignored，命名遵循 target-triple）
│   │   └── src/
│   │       ├── main.rs / lib.rs
│   │       ├── sidecar.rs     # 附着探测、Sidecar 拉起/端口回退、优雅退出
│   │       ├── keychain.rs    # macOS Keychain / Linux Secret Service 读写与管道传递
│   │       ├── tray.rs        # 系统托盘菜单与状态刷新
│   │       ├── sse.rs         # Rust 侧 SSE 订阅与原生系统通知派发
│   │       ├── shortcut.rs    # 全局快捷键 + Wayland Portal / CLI 兜底
│   │       ├── config.rs      # ~/.dashbord/desktop.json 本机偏好读写
│   │       └── commands.rs    # 暴露给主窗口白名单的 Tauri IPC 命令
│   └── packaging/
│       └── arch/PKGBUILD      # Arch Linux 动态链接系统 webkit2gtk-4.1 的打包脚本
└── .github/workflows/release.yml
```

## 4. 后端生命周期与附着机制

Dashbord 使用单文件 SQLite（`~/.dashbord/dashbord.db`），同一数据目录不能同时存在两个写入实例。

### 4.0 数据目录锁（Go 侧兜底，必须）

现状：Go 打开 `dashbord.db` 时**没有任何进程级互斥**。仅靠桌面端「先探测再拉起」存在竞态（例如桌面端已拉起 Sidecar 后，开机 `systemd`/`launchd` 服务才启动；或探测恰好落在外部服务重启间隙），会导致两个进程同时写同一库。

- Go 启动时对 `<data_dir>/dashbord.lock` 加 `flock(LOCK_EX|LOCK_NB)`（纯 Go `syscall.Flock`，不引入 CGO），持有至进程退出；
- 拿不到锁时以专用退出码（如 `75`）退出，并在 stderr 输出持锁进程的 `pid` 与监听地址（锁文件内容写入 `pid` + `addr`）；
- 桌面端收到该退出码时，读取锁文件中的地址转入**附着模式**；CLI / `systemd` 下则给出明确报错而不是静默双写。

### 4.1 扩展 `/api/health` 身份响应

目前 `GET /api/health`（位于 `internal/core/server.go`）已返回 `{"ok": true, "app": "dashbord"}`，且在 `apiAuthMiddleware` 中免鉴权。扩展为（保持向后兼容）：

```json
{
  "ok": true,
  "app": "dashbord",
  "version": "v1.x.x",
  "schema_version": 42,
  "data_dir_id": "sha256(data_dir) 前 16 位",
  "console_addr": "127.0.0.1:9528"
}
```

- 该接口免鉴权，服务器模式下不得泄露服务器路径：**只返回 `data_dir` 的哈希 `data_dir_id`**，桌面端用同样算法比对；明文 `data_dir`、`console_addr` 仅在回环监听（非服务器模式）时返回。
- `schema_version` 供桌面端判断版本兼容（见 4.3）。

### 4.2 启动与退出决策流程

1. **读取目标地址**：优先读取 `DASHBORD_ADDR`（默认 `127.0.0.1:9527`）与 `DASHBORD_DATA_DIR`（默认 `~/.dashbord`）。
2. **附着探测（Attach-First）**：
   - 向 `http://<addr>/api/health` 发起短超时请求（如 300ms）。
   - 若返回 `ok == true && app == "dashbord"` 且 `data_dir_id` 一致：进入 **附着模式（`attached`）**，直接复用该实例，**不启动 Sidecar**。
   - 若返回的是 Dashbord 但 `data_dir_id` 不一致（另一套数据目录的实例占用了端口）：视同端口冲突处理，不附着。
   - 若返回的是**不带任何身份字段的旧版 Dashbord**（早于本方案，也没有数据目录锁）：按附着处理。误附着最多显示另一份数据，而另起后端可能与之双写同一数据库。
   - 若端口被非 Dashbord 进程占用（连接被拒以外的响应或健康校验不匹配）：为 Sidecar 另选空闲端口（同理为 `proxyd` 控制台代理传入 `DASHBORD_PROXYD_CONSOLE_ADDR` 空闲端口）。
   - **端口固定**：localStorage / IndexedDB / Service Worker 均按 origin（含端口）隔离，前端有大量偏好存在 localStorage。因此首次选定的端口写入 `desktop.json`（`managed_addr` / `managed_console_addr`），之后每次启动优先复用；仅在被占用时才换端口，并在设置页提示「端口已变更，本机界面偏好可能重置」。
3. **内置 Sidecar 拉起（`managed`）**：
   - **不使用 `tauri-plugin-shell` 的 Sidecar API 拉起**：它既不支持向子进程传递额外文件描述符（`--master-key-fd` / `--events-token-fd` 需要），其 `CommandChild::kill()` 也只发 `SIGKILL`。改为 Rust `std::process::Command`（配合 `command-fds` 等 crate 传 FD），二进制仍按 Tauri `externalBin` 规则打包与定位。
   - 启动参数：`--parent-pid=<桌面壳 pid>`（Go 每秒检查父进程存活，Linux 另设 `PR_SET_PDEATHSIG` 等价语义可选），父进程消失则自行优雅退出，**避免桌面壳崩溃后 Sidecar 变成孤儿、下次启动又被误当作外部服务附着且永不回收**。
   - 等待 `/api/health` 返回就绪（轮询间隔 50ms，超时 10s 报错并允许查看日志）；若 Sidecar 以「数据目录已被锁定」退出码退出，转入附着流程（见 4.0）。
   - **日志**：Sidecar 的 stdout/stderr 写入 `~/.dashbord/logs/desktop-sidecar.log`（按大小轮转，保留 3 份），设置页与启动失败页提供「打开日志」。
   - 同时把运行模式（`managed` vs `attached`）通过 IPC 暴露给设置页，明确提示用户当前是「桌面端内置托管」还是「已附着本机常驻服务（systemd / launchd）」，避免开机自启开关语义混淆。
4. **退出清理**：
   - 关闭主窗口仅执行 `window.hide()`，后端继续运行；
   - 通过托盘「退出」或 `Cmd+Q` 彻底退出时：
     - `managed` 模式：按 pid 向 Sidecar 发送 `SIGTERM`（`nix::sys::signal::kill`），等待最多 5 秒优雅退出（配合 `cmd/dashbord/main.go` 现有的 `signal.NotifyContext` 回收 SSE/SQLite），超时再 `SIGKILL`；
     - `attached` 模式：直接退出桌面壳，**不终止外部常驻服务**。

### 4.3 版本兼容与附着服务中断

- **版本兼容**：桌面端内置的 Go 与用户另装的 CLI/常驻服务版本可能不同。旧二进制打开已被新版迁移过的数据库会出错甚至损坏数据：
  - 现状：`internal/store/store.go` 仅做增量加列迁移，**没有记录 schema 版本**。需新增 `PRAGMA user_version`（或 `app_settings` 本机键，排除同步）记录迁移版本；Go 启动时若发现库内版本高于自身支持版本，拒绝启动并以专用退出码退出（与桌面端无关，CLI 同样受益）；
  - 附着时比较 `/api/health.version`，若外部服务明显旧于桌面端，在设置页提示升级外部服务（前端来自被附着的后端，界面以其版本为准）。
- **附着服务中断**：附着模式下若外部服务停止/重启（如升级），桌面端事件流断线后进入重连并在窗口显示「后端已断开，正在重连…」；连续 30 秒未恢复时提供「由桌面端接管启动」按钮（走 managed 流程，由数据目录锁保证不会与恢复中的外部服务双写），**不自动接管**，避免与 systemd 的自动重启抢跑。

## 5. WebView 加载与安全边界

### 5.1 同源直连 Go 页面

- 主窗口创建时先加载打包在 Tauri 内的轻量 `splash/index.html`（无白屏闪烁，内联读取系统深浅色）。
- 后端就绪后，主窗口导航至 `http://127.0.0.1:<port>/`（若启动带有深链，则直达 `http://127.0.0.1:<port>/#<route>`）。
- 收益：
  - `originGuardMiddleware`、`dashbord_session` Cookie、SSE、WebSSH WebSocket、笔记图片附件及原生 ES Module 插件无需任何跨域改造；
  - 前端代码仍只打包在 Go 二进制内一份，消除前后端版本错配。

### 5.2 最小权限 IPC 白名单（针对前端 JS 插件的安全隔离）

由于前端已安装的 JS 插件以同源 ES Module 方式运行在主窗口上下文中，Tauri v2 开放给 `http://127.0.0.1:*/*` 的 `capabilities` 必须遵循**最小权限原则**：

- **允许开放给主窗口的自定义 Rust 命令（白名单）**：
  - `desktop_get_info`：返回运行模式（`managed`/`attached`）、平台、版本、快捷键/钥匙串能力状态；
  - `desktop_pick_path`：调起原生文件/目录选择框（仅返回路径字符串，不读写文件内容）；
  - `desktop_open_external`：仅允许 `http://` / `https://` / `mailto:` 协议用系统默认浏览器打开；
  - `desktop_open_proxyd_console`：打开/聚焦次级 WebView 窗口加载当前 `console_addr`（限制仅指向本机 `127.0.0.1`）；
  - `desktop_get_settings` / `desktop_save_settings`：读写 `~/.dashbord/desktop.json` 桌面偏好；
  - `desktop_keychain_status` / `desktop_keychain_migrate` / `desktop_keychain_revert`：主密钥迁移状态查询与显式用户触发的迁移操作（**严禁提供读取明文密钥的 IPC 命令**）；
  - `desktop_set_auth_token`（附着且开启面板口令时）：将前端已验证的会话状态同步给 Rust SSE 订阅器。
- **明确禁止向 WebView 暴露**：`tauri-plugin-shell` 任意命令执行、`tauri-plugin-fs` 任意文件读写、`process` 任意环境变量读取。
- **收窄 `remote.urls` 路径**：外部连接器的页面与主窗口同源——`/connectors-ui/{id}/{rev}/*`（UI 资源）、`/connectors-embed/{id}/{token}/*`（iframe 嵌入页）、`/x/{id}/*`（连接器 HTTP 反向代理）。若按 `http://127.0.0.1:*/*` 整体放行，第三方连接器页面也能调用桌面 IPC。capability 须使用 URLPattern 仅放行面板自身页面，并显式排除上述三类路径；`desktop_open_external` 等命令在 Rust 侧再校验调用方 frame URL 作为第二道防线。

### 5.3 前端薄封装（`web/src/shell/desktop.ts`）

- 统一封装 `isDesktop()`、`pickDirectory()`、`pickFile()`、`openExternal(url)`、`openProxydConsole()`、`getDesktopInfo()` 等方法；
- 浏览器访问时全部平滑退化为现有行为（普通输入框、`window.open` 等），核心业务组件不直接 `import @tauri-apps/*` 硬依赖。

## 6. 窗口、托盘、通知、快捷键与深链

### 6.1 窗口策略与标题栏

- **单主窗口**：支持记忆窗口尺寸、位置与最大化状态（写入 `desktop.json`，下次启动恢复并做多屏越界修正）。
- **分平台标题栏**：
  - **macOS**：`titleBarStyle: "Overlay"`，隐藏原生标题文字，左上角留出交通灯安全区（`web` 侧在 `isDesktop() && isMac()` 时给侧栏顶部加 `pt-8` 与 `data-tauri-drag-region` 拖拽区）。
  - **Linux**：`decorations: true`，完整保留系统或平铺 WM（Hyprland / Sway / GNOME / KDE）的原生窗口管理行为。
- **外链拦截**：监听 WebView `on_navigation` / `on_new_window`，凡是目标 `origin` 不等于本机面板地址的外部链接统一交由系统默认浏览器打开；点击「proxyd 完整控制台」则打开复用 Cookie 存储的次级 WebView 窗口。
- **文件拖放**：Tauri 默认接管窗口级文件拖放（`dragDropEnabled: true`），会让前端现有的 HTML5 拖放上传（笔记图片、收藏文件、导入等）失效。主窗口须设 `dragDropEnabled: false`，交还给网页处理。
- **下载**：备份导出、文件浏览器下载、`<a download>` 等在 WebView 中默认无处理（macOS WKWebView 点击无反应）。通过 Tauri `on_download` 钩子接管：默认存入系统「下载」目录（可在设置中改为每次询问），完成后发系统通知并支持「在文件夹中显示」。`blob:` / `data:` 下载需一并验证。

### 6.2 托盘常驻与 Rust 侧 SSE 通知

- **关闭窗口行为**：拦截主窗口 `CloseRequested` 事件，默认执行 `window.hide()`（macOS 同步可配是否保留 Dock 图标），保活 WebSSH 终端、Tiptap 编辑态和前端插件运行时（如番茄钟计时与音频播放）。
- **Rust 侧 SSE 订阅器（`sse.rs`）**：
  - 独立维护到 `/api/events/stream` 的断线重连连接（含 `Last-Event-ID` 断点续传，与前端一致）；
  - **鉴权方案**：
    - `managed` 模式：Tauri 启动 Sidecar 时通过匿名管道 `--events-token-fd=<N>` 向 Go 注入一次性随机令牌。Go 侧新增独立的**事件流只读令牌**校验：仅允许回环来源访问 `GET /api/events/stream` 与少量只读状态端点，不签发会话 Cookie、不参与 `isRequestAuthenticated` 的全量放行。即使面板开启了访问口令，Rust 也能在静默启动到托盘时立即接收日程提醒与告警；
      - **不能复用 `DASHBORD_TOKEN`**：它在 `internal/core/auth.go` 中是整个面板的访问口令（设置后对所有 API 放行、可换取会话 Cookie），且经环境变量传递会出现在 `/proc/<pid>/environ`；
    - `attached` 模式：未开面板口令时直接订阅；若开启了口令，在 WebView 完成登录后由 `desktop_set_auth_token` 激活订阅。
  - **通知派发与去重**：
    - 现状：日程/待办提醒由后端 `CheckReminders` 以 `schedule.reminder` 事件经事件流下发（`internal/modules/schedule/module.go`），前端 `ScheduleReminders` 收到后**已自行调用 `new Notification(...)`**（`web/src/modules/schedule/ScheduleModule.tsx`）。窗口隐藏时前端仍在运行，若 Rust 再弹一次就会重复；且 macOS WKWebView 没有 `Notification` 接口，WebKitGTK 下权限行为也不可控。
    - 决策：**桌面环境下系统通知统一由 Rust 侧派发**。前端在 `isDesktop()` 时跳过 `new Notification` 与 `askNotificationPermission()`，只保留页面内 Toast；Rust 以事件 `seq` 做去重（内存保留最近 N 条），避免断线续传重放时重复弹窗。
    - 按桌面偏好过滤级别（默认推送日程到点提醒、任务失败与 `error` 告警、插件主动通知）；当主窗口当前处于前台聚焦状态时静默跳过系统弹窗避免和页面 Toast 重复；点击系统通知时拉起并聚焦主窗口，导航到事件携带的 `link`（如 `#schedule/...`、`#projects/...`）。
  - **Service Worker 与 Web Push**：`web/src/main.tsx` 在安全上下文会注册 `/sw.js`，手机端推送（`internal/webpush`、`web/src/mobile/push.ts`）在 WKWebView / WebKitGTK 中不可用。桌面环境下隐藏推送订阅入口，避免用户订阅后永远收不到。
- **托盘菜单项**：
  - 显示 / 隐藏主窗口
  - 快捷跳转：工作台 / 日程 / 笔记 / 项目
  - 运行态只读摘要（如当前模式、proxyd/后台任务状态）
  - 在浏览器中打开面板（`http://127.0.0.1:<port>`）
  - 开机自动启动（复选开关）
  - 退出 Dashbord
- **两套开机自启的边界**：Go 自带 `internal/autostart`（`launchd` / `systemd` 常驻**后端**）与 Tauri autostart 插件（登录时启动**桌面壳**）语义不同：
  - 托盘/设置中的「开机自动启动」只控制桌面壳（静默启动到托盘）；
  - 若检测到已启用 Go 常驻服务，则开关旁提示「后端已由系统服务常驻，桌面端将附着复用」，二者可共存（数据目录锁保证不会双写）；
  - 桌面端不提供管理 Go 常驻服务的入口，仍由现有设置页/CLI 负责，避免两处控制同一份 unit/plist。

### 6.3 全局快捷键与 `dashbord://` 深链

- **macOS & Linux X11**：通过 `tauri-plugin-global-shortcut` 注册可自定义快捷键（默认如 `CmdOrCtrl+Shift+Space`），触发后显示并聚焦主窗口，同时向前端派发自定义事件直接打开 `⌘K` 命令面板。
- **Linux Wayland 双轨兜底**：
  - Wayland 禁止普通客户端全局截获键盘，优先尝试 `xdg-desktop-portal` 的 `GlobalShortcuts` 接口；
  - 同时提供**单实例 CLI 参数与深链**（`dashbord-desktop --toggle`、`dashbord-desktop --command`、`dashbord://open/notes`、`dashbord://command`），在设置页直接给出 Hyprland / Sway / KDE / GNOME 的快捷键绑定示例，用户可一键复制配置到 WM。
- **深链路由映射**：
  - `dashbord://open/<module>/<tab>` → 聚焦主窗口并将 `window.location.hash` 置为 `#<module>/<tab>`（完全复用 `web/src/shell/hash.ts` 路由规则）；
  - `dashbord://command` → 聚焦主窗口并打开 `⌘K` 命令面板。

## 7. 系统钥匙串与 `master.key` 兼容设计

### 7.1 兼容原则与安全传递

现有主密钥在 `internal/crypto/crypto.go` 中以 32 字节原始字节存于 `~/.dashbord/master.key`（权限 `0600`）。

- **默认模式（`file`）**：保持读写 `~/.dashbord/master.key` 不变，确保纯 Go CLI 与无头 `systemd`/`launchd` 零影响。
- **钥匙串模式（`keychain`，可选迁移）**：
  - 使用 Rust `keyring` crate（macOS Keychain / Linux D-Bus Secret Service，service=`com.dashbord.panel`，account=`master-key`）。
  - **安全传递机制**：Go 后端新增 `--master-key-fd=<N>` 参数，Tauri 启动 Sidecar 时创建匿名管道，将 32 字节密钥写入管道后立即关闭写端，Go 启动时读取后擦除缓冲。**严禁通过环境变量或命令行参数明文传递主密钥**（防止 Linux `/proc/<pid>/environ` 或 `ps` 泄漏）。FD 传递依赖 4.2 中改用 `std::process::Command` 拉起 Sidecar（`tauri-plugin-shell` 不支持额外 FD）。
  - **迁移后的影响（须在迁移确认弹窗中写明）**：磁盘 `master.key` 删除后，① 直接运行 `dashbord` CLI 子命令、`systemd`/`launchd` 无头服务将无法解密凭据；② 整机备份若依赖 `master.key` 文件恢复加密字段，需改为先「导出回退」再备份，或在备份流程中提示密钥在钥匙串内；③ 换机/重装系统需要同时迁移系统钥匙串条目。
- **一键迁移与回退流程**：
  1. 迁移前校验：① 系统钥匙串读写自检通过；② 当前处于 `managed` 模式（若检测到启用了无头 `systemd linger` 或 `launchd` 服务，明确提示两者互斥并提供先关闭无头服务的引导）。
  2. 读取现有 `master.key` → 写入系统钥匙串 → 回读比对 SHA-256 一致 → 重启 Sidecar 验证以 `--master-key-fd` 正常解密数据库 → 成功后安全删除磁盘 `master.key`。
  3. 同样支持「导出回退到 `master.key` 文件」，方便日后切回无头服务器或极简 Linux 环境。
- **已知平台注意点**：
  - Linux 若缺少或未解锁 `gnome-keyring` / `kwallet` / `keepassxc` Secret Service，自动禁用迁移入口并显示原因，启动时回退文件或弹窗等待解锁；
  - macOS 在暂未接入付费 Developer ID 签名（ad-hoc 签名）阶段，更新 `.app` 二进制后 macOS Keychain ACL 可能会重新弹窗确认一次授权，需在 UI 文案中提前说明。

## 8. 多端同步边界（遵循 `AGENTS.md`）

按照 [AGENTS.md](../../AGENTS.md) §1 要求，对桌面端新增的持久化数据做显式同步归属判定：

- **同步归属决策：3. 明确排除（不同步）**。
- **存储位置**：独立本机配置文件 `~/.dashbord/desktop.json`（不写入 `dashbord.db` 的同步表，也不占用需同步的 `app_settings` 键）。
- **排除清单与原因**：
  - 窗口尺寸、坐标、最大化状态：绑定本机显示器分辨率与多屏布局；
  - 托管模式固定端口（`managed_addr` / `managed_console_addr`）与下载目录：本机端口占用与文件系统路径；
  - schema 版本记录（若使用 `app_settings` 键而非 `PRAGMA user_version`）：描述本机数据库迁移状态，必须标记为本机键不进入 outbox；
  - 托盘行为、开机登录静默启动：绑定本机桌面环境与是否启用无头后台服务；
  - 全局快捷键组合：macOS（`Cmd`）与 Linux（`Ctrl`/`Super`/WM 绑定）按键语义天然不同；
  - 主密钥存储模式（`file` vs `keychain`）：绑定本机密钥环可用性，且 `AGENTS.md` 明确禁止同步本机加密密钥与私钥文件；
  - 原生系统通知开关与本地过滤偏好：每台设备提醒打扰策略独立；
  - 事件流只读令牌（`EventsToken` / 铸造的令牌）：仅存于进程内存，不落盘。
  - 钥匙串标记文件 `master.key.keychain`：描述本机密钥存放位置，随本机密钥一并排除。

> 上述排除理由须在 `desktop/src-tauri/src/config.rs` 文件头注释中同步注明。

## 9. 打包、签名、分发与 CI 矩阵

### 9.1 保留与增量构建

- 原有 `make build` / `make release` 与纯 Go `.tar.gz` 产物（`linux/darwin × amd64/arm64`）**保持完全不变**。
- 在 `.github/workflows/release.yml` 中增加独立的桌面端构建 job（仅在 `v*` tag 或手动触发时执行，与纯 Go job 并行）：

| Runner | 目标平台与架构 | 产出安装包 | 说明 |
|---|---|---|---|
| `macos-latest` | macOS **Universal**（`aarch64` + `x86_64`） | `.dmg` / `.app.tar.gz` | `tauri build --target universal-apple-darwin`；Go 两架构交叉编译后 `lipo` 合并为 Universal Sidecar；ad-hoc 签名（Sidecar 同样须签名，Apple Silicon 拒绝运行未签名二进制）；预留 `APPLE_SIGNING_IDENTITY` / 公证 secrets |
| `ubuntu-22.04` | Linux `x86_64` | `.deb`、`.rpm`、`.AppImage` | 在较旧基线构建以降低 glibc 要求（24.04 产物需 glibc 2.39，旧发行版无法安装）；同步上传至 GitHub Release |
| `ubuntu-22.04-arm` | Linux `aarch64` | `.deb`、`.rpm`、`.AppImage` | 覆盖 ARM Linux 桌面设备 |
| 仓库随附脚本 | Arch Linux (`x86_64` / `aarch64`) | `desktop/packaging/arch/PKGBUILD` | 动态链接系统 `webkit2gtk-4.1`，含 `.desktop`、图标与 `dashbord://` MIME 注册 |

### 9.2 更新提示与未来证书接入

- **一期（无付费证书）**：桌面端启动后静默比对 GitHub Latest Release 版本号（可关闭），发现新版时在设置页/托盘提示，并提供跳转 Release 页面或升级指引（macOS 首次打开无签名包在文档中给出 `xattr -cr` / Homebrew Cask 说明）。
- **后续平滑升级**：接入 Apple Developer ID 证书后，仅需在 CI 填入签名与公证环境变量并开启 `tauri-plugin-updater`，无需改架构。

## 10. Linux WebKitGTK 专项风险与验证清单

Tauri v2 在 Linux 上依赖系统 WebKitGTK（`webkit2gtk-4.1`），一期搭建原型后须优先在 Linux（含 Wayland + 平铺 WM / X11）逐项实机验证：

1. **硬件加速与白屏兜底**：验证 Wayland + NVIDIA / AMD / Intel 显卡下的渲染表现；若特定组合出现白屏/闪烁，在启动入口记录环境并支持用户通过 `desktop.json` 或环境变量切换 `WEBKIT_DISABLE_DMABUF_RENDERER=1`。
2. **现代 CSS 与主题**：验证 Tailwind CSS v4（`@theme`、颜色混合、滚动条、阴影）在 WebKitGTK 与 WKWebView 下表现一致。
3. **重交互前端组件**：
   - Tiptap 富文本编辑器：中文输入法（fcitx5 / ibus）组合上屏、粘贴图片；
   - xterm.js WebSSH：剪贴板复制粘贴、快捷键（`Ctrl+C`/`Ctrl+Shift+C`）、字体渲染与 resize；
   - lightweight-charts 行情图表的缩放与交互；
   - 前端 ES Module 插件加载、`Web Locks` 选主与右侧 Dock 挂载。
4. **系统托盘兼容性**：验证 `libayatana-appindicator` / `StatusNotifierItem` 在 GNOME（AppIndicator 扩展）、KDE、Waybar/Omarchy 等状态栏下的图标与右键菜单表现。
5. **拖放、下载与剪贴板**：`dragDropEnabled: false` 后笔记/收藏拖放上传正常；`on_download` 覆盖 `<a download>`、`blob:`、后端 `Content-Disposition` 三种下载；xterm/Tiptap 读写剪贴板权限。
6. **生命周期故障注入**：`kill -9` 桌面壳后 Sidecar 自行退出；Sidecar 运行中启动 `systemd` 服务被数据目录锁拒绝；附着模式下重启外部服务后自动重连；端口被占用后换端口的提示。

## 11. 分期实施路线图

### Phase 1 — 可用原型（MVP）
实施进度（2026-12-09，分支 `feat/desktop-app`）：前五项已完成；macOS Overlay 标题栏需要前端配合留出交通灯安全区，随 `desktop.ts` 移到 Phase 2，一期 macOS 先用系统标题栏。Phase 1 不向面板 origin 开放任何 IPC（仅本地 splash 页可调用 `splash_*` 命令），因此「排除连接器路径」在一期自然满足，Phase 2 开放白名单命令时再按 §5.2 收窄。

- [x] Go 后端：数据目录 `flock` + 专用退出码；`/api/health` 扩展（`version`、`schema_version`、`data_dir_id`，明文路径仅回环）；schema 版本记录与「库比二进制新」拒绝启动；`--parent-pid` 父进程退出自停；确保 `SIGTERM` 优雅回收。
- [x] 初始化 `desktop/` Tauri v2 工程、`Makefile` 桌面端开发/构建目标（`make dev-desktop` / `make build-desktop`）。
- [x] 实现附着优先 + 自动拉起 Sidecar（`std::process::Command` 托管、固定端口写入 `desktop.json`、端口冲突回退、日志落盘轮转、本地 Splash 页）。
- [x] 配置单主窗口（~~macOS Overlay 标题栏~~ 移至 Phase 2、Linux 原生边框、`dragDropEnabled: false`、`on_download` 下载处理）、系统托盘（关闭隐藏保活 + 基础菜单）、单实例锁。
- [x] 实现外链跳系统默认浏览器 + `proxyd` 9528 次级 WebView 窗口；capability `remote.urls` 排除连接器路径。
- [ ] 完成 Linux（Wayland/X11）与 macOS 实机冒烟，过完第 10 节 WebKitGTK 验证清单。（已过：Linux Wayland/Hyprland arm64 上面板渲染、关闭即隐藏、强杀壳后后端自停、重启复用固定端口、附着外部服务且退出不影响它、端口被占时换端口。X11（Xwayland，`GDK_BACKEND=x11`）下面板渲染与 X11 全局快捷键（XTest 注入，窗口隐藏时仍可唤出）；托盘菜单经 dbusmenu 触发模块跳转与「登录时启动」开关（写入/删除 `~/.config/autostart/Dashbord.desktop`，带 `--hidden`）。下载（链接下载 OPML 与 blob 下载 `.md` 均落入设置的下载目录、文件名正确）、proxyd 控制台次级窗口（新增托盘入口「proxyd 完整控制台」，此前页面无入口）、拖放（见下）。待测：原生 X11 会话（已用 Xwayland 覆盖）、macOS（无设备；Go 后端已交叉编译 darwin/arm64、amd64 并通过 vet，Rust 外壳在 Linux 上无法对 macOS 目标检查——`mac-notification-sys` 等依赖需要 macOS SDK，须在 Mac 或 CI `macos-latest` 上首次验证）。）
  - 拖放：WebKitGTK 2.52+ 回归（WebKit bug 323277 / 320301：非 Cocoa 平台 `DataTransfer::allowsFileAccess()` 恒为 false），从其他应用拖入时 `dataTransfer.files` 为空，纯 MiniBrowser 同样复现。Linux 上由 `filedrop.rs` 接管：仅当拖入数据全部是本机已存在文件时拦截 GTK drop，壳保存路径并通知页面，`DesktopBridge` 经 `desktop_read_drop`（仅本次拖入、每个文件只读一次、上限 1 GiB）读回内容后在落点派发带真实 `File` 的合成 drop；文本、链接与页内拖拽仍交给 WebKit。已实测拖入收藏页上传，内容 SHA-256 与源文件一致。
  - 启动深链竞态：后端早于页面就绪时路由会投递进加载中的页面而丢失，改为页面开始加载即清除 `bridge_ready`，由 `desktop_bridge_ready` 取走排队路由。

### Phase 2 — 深度原生能力
- [x] 前端新增 `web/src/shell/desktop.ts` 与「桌面端设置」面板（仅本机 `desktop.json`）。
- [x] Go 新增 `--events-token-fd` 事件流只读令牌（仅回环、仅事件流与只读状态端点）。
- [x] Rust 侧 SSE 订阅器 + 原生系统通知（含开机静默启动到托盘与点击跳路由、按 `seq` 去重）；前端在 `isDesktop()` 时关闭 `new Notification` 与 Web Push 订阅入口。
- [x] 附着服务断线重连提示与「由桌面端接管启动」入口；开机自启仅控制桌面壳并与 Go 常驻服务共存提示。
- [x] 原生文件/目录选择器接入项目本地路径、部署产物、导入导出等高频入口。
- [x] 注册 `dashbord://` URL Scheme 深链、单实例 `--toggle` / `--command` CLI 参数与全局快捷键（含 Wayland 双轨兜底）。
- [x] Go 新增 `--master-key-fd`，完成系统钥匙串可选迁移与回退流程。

Phase 2 实施备注（feat/desktop-app）：
- 内置后端改名 `dashbord-backend`（与壳 `dashbord-desktop` 区分），bundle identifier 为 `com.dashbord.desktop`。
- 事件流令牌：托管模式经 fd 4 传入；附着模式由壳调用新增的 `POST /api/auth/events-token`（仅回环、非服务器模式，保留最近 8 个）换取；面板设了口令时由页面登录后交给壳。令牌只放行 `GET /api/events/stream`。
- 钥匙串模式写入标记文件 `master.key.keychain`，Go 见到标记时拒绝生成新 `master.key`（防止无头启动静默换钥导致旧数据无法解密）；钥匙串条目 `com.dashbord.panel` / `master-key`（非默认数据目录追加 `data_dir_id`）。
- 深链与通知点击统一走页面 `openLink`（可打开设置面板等非 hash 路由）；启动时携带的路由由页面 `DesktopBridge` 挂载后调用 `desktop_bridge_ready` 取走。
- Wayland 全局快捷键走 xdg-desktop-portal GlobalShortcuts，非沙箱应用需先 `register_host_app("com.dashbord.desktop")`，portal 依赖同名 `.desktop` 文件：安装包自带隐藏条目，开发构建/AppImage 写入 `~/.local/share/applications`。
- 「前台时不弹通知」以 `WindowEvent::Focused` 跟踪焦点（Wayland 下隐藏后 `is_focused()` 不可靠）。
- 已实测（Linux Wayland/Hyprland arm64）：日程提醒经 Rust 订阅器弹出系统通知（含「打开」动作）、`--toggle`/`--command`、启动与转发深链、设置面板 IPC、portal 全局快捷键切换、钥匙串迁移→无头拒启→回退往返（`keychain_roundtrip` 测试）。

### Phase 3 — 打包、分发与文档完善
- [x] 扩展 `.github/workflows/release.yml` 跨平台桌面构建矩阵（macOS `.dmg`、Linux `.deb`/`.rpm`/`AppImage` x64+arm64）。
- [x] 编写 `desktop/packaging/arch/PKGBUILD`（重新打包 Release 的 `.deb`，含 `.desktop`、图标与协议注册）。（已实测：用本地构建的 `Dashbord_0.1.0_arm64.deb` 放入源目录跑 `makepkg`，产出包含两个程序、两个 `.desktop` 与图标，依赖均为官方仓库包；解包后运行能拉起内置后端、退出时后端自停。线上下载地址待首个正式 Release 确认文件名。）
- [x] 实现应用内新版本检测与升级提示，完善 README 桌面端安装与排障文档（`desktop/README.md`）。

Phase 3 实施备注：版本号由 tag 经 `make build-desktop VERSION=vX.Y.Z` 注入（`--config '{"version":…}'`）；macOS 用 `make build-desktop-macos-universal`（Go 双架构 `lipo` 后以 `universal-apple-darwin` 打包）；CI 的 `desktop` 任务在 `release` 任务建好 Release 后上传 `.dmg`/`.deb`/`.rpm`/`.AppImage`。Linux arm64 一路已在本机 podman `ubuntu:22.04` 容器中按该任务步骤完整模拟（装依赖 → `make build-desktop VERSION=v0.1.0-rc.1` → `make test-desktop`），产出 `.deb`/`.rpm`/`.AppImage`（版本 `0.1.0-rc.1`），AppImage 在宿主机上能启动并拉起内置后端；x64 尝试用 qemu 模拟的 amd64 容器验证：系统依赖与 pnpm 安装通过、Go 后端可交叉编译，但 qemu 下 `rustc` 自身段错误，无法在本机完成 x64 外壳编译；x64 与 macOS（`lipo` 通用包）需在首次打 tag 的 CI 上验证。
