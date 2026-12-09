# macOS 与 Linux 桌面端 · 设计方案

> 状态：📝 方案已确认，待实施（2026-12-07）。
> 架构：Tauri v2 + 现有 Go 单二进制（Sidecar / 附着复用）。

## 1. 背景与目标

Dashbord 当前以纯 Go 单二进制（`CGO_ENABLED=0`）内嵌 React 19 / Vite 前端运行，默认监听 `127.0.0.1:9527`（另含 `9528` 的 `proxyd` 控制台单点登录代理），通过 `internal/autostart` 支持 macOS `launchd` 与 Linux `systemd` 后台常驻。

桌面端的目标是在**完全不破坏现有纯 Go CLI、无头常驻服务与浏览器访问体验**的前提下，提供本机开箱即用的原生桌面形态：

1. **独立应用体验**：独立窗口与 Dock / 任务栏图标、系统托盘常驻、关闭主窗口隐藏到后台。
2. **系统级能力集成**：原生系统通知（日程提醒、任务失败/错误告警）、全局快捷键呼出（含聚焦 `⌘K`）、深浅色跟随系统。
3. **零配置开箱即用**：双击 `.app` / `.dmg` / `AppImage` 或系统包安装即用，无需手配终端命令或记忆 `127.0.0.1:9527`。
4. **深度原生能力**：原生文件/目录选择器、系统钥匙串（macOS Keychain / Linux Secret Service）托管主密钥、`dashbord://` URL Scheme 深链。

**非目标**：
- 不做「连远程/局域网其他机器 Dashbord」的纯客户端模式（桌面端聚焦本机工作台）；远程访问与手机端见 [服务器模式](server-mode.md)；
- 不重写或拆分现有 Go 后端业务逻辑，不引入 CGO 破坏纯 Go 交叉编译；
- 第一阶段不强依赖付费 Apple Developer ID 证书与自动热更新服务器（但预留接入点）。

## 2. 已确认的决策总览

| 维度 | 决策 |
|---|---|
| 技术选型 | **Tauri v2 + 现有 Go 单二进制（Sidecar）**（包体小、内存低、纯 Go 后端零侵入） |
| 仓库组织 | **Monorepo 同仓 `desktop/` 目录** + `web/src/shell/desktop.ts` 薄封装 |
| 后端生命周期 | **附着优先 + 自动拉起 Sidecar**（检测到已运行本机服务则复用，否则托管内置 Go 进程） |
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
├── cmd/dashbord/              # 现有纯 Go 后端入口（新增 --master-key-fd、健康接口标识）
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

### 4.1 扩展 `/api/health` 身份响应

目前 `GET /api/health`（位于 `internal/core/server.go`）返回 `{"ok": true}`。扩展为（保持向后兼容）：

```json
{
  "ok": true,
  "app": "dashbord",
  "version": "v1.x.x",
  "data_dir": "/home/user/.dashbord",
  "console_addr": "127.0.0.1:9528"
}
```

### 4.2 启动与退出决策流程

1. **读取目标地址**：优先读取 `DASHBORD_ADDR`（默认 `127.0.0.1:9527`）与 `DASHBORD_DATA_DIR`（默认 `~/.dashbord`）。
2. **附着探测（Attach-First）**：
   - 向 `http://<addr>/api/health` 发起短超时请求（如 300ms）。
   - 若返回 `ok == true && app == "dashbord"` 且 `data_dir` 一致：进入 **附着模式（`attached`）**，直接复用该实例，**不启动 Sidecar**。
   - 若端口被非 Dashbord 进程占用（连接被拒以外的响应或健康校验不匹配）：自动在 `127.0.0.1:0` 分配可用空闲端口给即将拉起的 Sidecar（同理为 `proxyd` 控制台代理传入 `DASHBORD_PROXYD_CONSOLE_ADDR` 空闲端口）。
3. **内置 Sidecar 拉起（`managed`）**：
   - 使用 Tauri Sidecar 拉起打包在内的纯 Go `dashbord` 二进制，等待 `/api/health` 返回就绪（轮询间隔 50ms，超时 10s 报错并允许查看日志）。
   - 同时把运行模式（`managed` vs `attached`）通过 IPC 暴露给设置页，明确提示用户当前是「桌面端内置托管」还是「已附着本机常驻服务（systemd / launchd）」，避免开机自启开关语义混淆。
4. **退出清理**：
   - 关闭主窗口仅执行 `window.hide()`，后端继续运行；
   - 通过托盘「退出」或 `Cmd+Q` 彻底退出时：
     - `managed` 模式：向 Sidecar 发送 `SIGTERM`，等待最多 5 秒优雅退出（配合 Go 现有的 `signal.NotifyContext` 回收 SSE/SQLite），超时再强制终止；
     - `attached` 模式：直接退出桌面壳，**不终止外部常驻服务**。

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

### 6.2 托盘常驻与 Rust 侧 SSE 通知

- **关闭窗口行为**：拦截主窗口 `CloseRequested` 事件，默认执行 `window.hide()`（macOS 同步可配是否保留 Dock 图标），保活 WebSSH 终端、Tiptap 编辑态和前端插件运行时（如番茄钟计时与音频播放）。
- **Rust 侧 SSE 订阅器（`sse.rs`）**：
  - 独立维护到 `/api/events/stream` 的断线重连连接（含 `Last-Event-ID` 断点续传，与前端一致）；
  - **鉴权方案**：
    - `managed` 模式：Tauri 启动 Sidecar 时可通过内部管道向 Go 注入一次性本机 IPC 令牌（仅限 `127.0.0.1` 的只读 `/api/events/stream` 与状态端点），即使面板开启了访问口令，Rust 也能在静默启动到托盘时立即接收日程提醒与告警；
    - `attached` 模式：未开面板口令时直接订阅；若开启了口令，在 WebView 完成登录后激活订阅。
  - **通知派发与去重**：按桌面偏好过滤级别（默认推送日程到点提醒、任务失败与 `error` 告警、插件主动通知）；当主窗口当前处于前台聚焦状态时可静默跳过系统弹窗避免和页面 Toast 重复；点击系统通知时拉起并聚焦主窗口，导航到事件携带的 `link`（如 `#schedule/...`、`#projects/...`）。
- **托盘菜单项**：
  - 显示 / 隐藏主窗口
  - 快捷跳转：工作台 / 日程 / 笔记 / 项目
  - 运行态只读摘要（如当前模式、proxyd/后台任务状态）
  - 在浏览器中打开面板（`http://127.0.0.1:<port>`）
  - 开机自动启动（复选开关）
  - 退出 Dashbord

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
  - **安全传递机制**：Go 后端新增 `--master-key-fd=<N>` 参数，Tauri 启动 Sidecar 时创建匿名管道，将 32 字节密钥写入管道后立即关闭写端，Go 启动时读取后擦除缓冲。**严禁通过环境变量或命令行参数明文传递主密钥**（防止 Linux `/proc/<pid>/environ` 或 `ps` 泄漏）。
- **一键迁移与回退流程**：
  1. 迁移前校验：① 系统钥匙串读写自检通过；② 当前处于 `managed` 模式（若检测到启用了无头 `systemd linger` 或 `launchd` 服务，明确提示两者互斥并提供先关闭无头服务的引导）。
  2. 读取现有 `master.key` → 写入系统钥匙串 → 回读比对 SHA-256 一致 → 重启 Sidecar 验证以 `--master-key-fd` 正常解密数据库 → 成功后安全删除磁盘 `master.key`。
  3. 同样支持「导出回退到 `master.key` 文件」，方便日后切回无头服务器或极简 Linux 环境。
- **已知平台注意点**：
  - Linux 若缺少或未解锁 `gnome-keyring` / `kwallet` / `keepassxc` Secret Service，自动禁用迁移入口并显示原因，启动时回退文件或弹窗等待解锁；
  - macOS 在暂未接入付费 Developer ID 签名（ad-hoc 签名）阶段，更新 `.app` 二进制后 macOS Keychain ACL 可能会重新弹窗确认一次授权，需在 UI 文案中提前说明。

## 8. 多端同步边界（遵循 `AGENTS.md`）

按照 [AGENTS.md](file:///home/tp/Work/dashbord/AGENTS.md) §1 要求，对桌面端新增的持久化数据做显式同步归属判定：

- **同步归属决策：3. 明确排除（不同步）**。
- **存储位置**：独立本机配置文件 `~/.dashbord/desktop.json`（不写入 `dashbord.db` 的同步表，也不占用需同步的 `app_settings` 键）。
- **排除清单与原因**：
  - 窗口尺寸、坐标、最大化状态：绑定本机显示器分辨率与多屏布局；
  - 托盘行为、开机登录静默启动：绑定本机桌面环境与是否启用无头后台服务；
  - 全局快捷键组合：macOS（`Cmd`）与 Linux（`Ctrl`/`Super`/WM 绑定）按键语义天然不同；
  - 主密钥存储模式（`file` vs `keychain`）：绑定本机密钥环可用性，且 `AGENTS.md` 明确禁止同步本机加密密钥与私钥文件；
  - 原生系统通知开关与本地过滤偏好：每台设备提醒打扰策略独立。

> 上述排除理由须在 `desktop/src-tauri/src/config.rs` 文件头注释中同步注明。

## 9. 打包、签名、分发与 CI 矩阵

### 9.1 保留与增量构建

- 原有 `make build` / `make release` 与纯 Go `.tar.gz` 产物（`linux/darwin × amd64/arm64`）**保持完全不变**。
- 在 `.github/workflows/release.yml` 中增加独立的桌面端构建 job（仅在 `v*` tag 或手动触发时执行，与纯 Go job 并行）：

| Runner | 目标平台与架构 | 产出安装包 | 说明 |
|---|---|---|---|
| `macos-latest` | macOS `aarch64` (Apple Silicon) | `.dmg` / `.app.tar.gz` | ad-hoc 签名；预留 `APPLE_SIGNING_IDENTITY` / 公证 secrets |
| `macos-15-intel`（或 universal） | macOS `x86_64` (Intel) | `.dmg` / `.app.tar.gz` | 可评估合成 Universal `.dmg` 减少用户选择成本 |
| `ubuntu-24.04` | Linux `x86_64` | `.deb`、`.rpm`、`.AppImage` | 同步上传至 GitHub Release |
| `ubuntu-24.04-arm` | Linux `aarch64` | `.deb`、`.rpm`、`.AppImage` | 覆盖 ARM Linux 桌面设备 |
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

## 11. 分期实施路线图

### Phase 1 — 可用原型（MVP）
- [ ] Go 后端扩展 `/api/health` 身份字段，确保 `SIGTERM` 优雅回收。
- [ ] 初始化 `desktop/` Tauri v2 工程、`Makefile` 桌面端开发/构建目标（`make dev-desktop` / `make build-desktop`）。
- [ ] 实现附着优先 + 自动拉起 Sidecar（含端口冲突回退与本地 Splash 页）。
- [ ] 配置单主窗口（macOS Overlay 标题栏、Linux 原生边框）、系统托盘（关闭隐藏保活 + 基础菜单）、单实例锁。
- [ ] 实现外链跳系统默认浏览器 + `proxyd` 9528 次级 WebView 窗口。
- [ ] 完成 Linux（Wayland/X11）与 macOS 实机冒烟，过完第 10 节 WebKitGTK 验证清单。

### Phase 2 — 深度原生能力
- [ ] 前端新增 `web/src/shell/desktop.ts` 与「桌面端设置」面板（仅本机 `desktop.json`）。
- [ ] Rust 侧 SSE 订阅器 + 原生系统通知（含开机静默启动到托盘与点击跳路由）。
- [ ] 原生文件/目录选择器接入项目本地路径、部署产物、导入导出等高频入口。
- [ ] 注册 `dashbord://` URL Scheme 深链、单实例 `--toggle` / `--command` CLI 参数与全局快捷键（含 Wayland 双轨兜底）。
- [ ] Go 新增 `--master-key-fd`，完成系统钥匙串可选迁移与回退流程。

### Phase 3 — 打包、分发与文档完善
- [ ] 扩展 `.github/workflows/release.yml` 跨平台桌面构建矩阵（macOS `.dmg`、Linux `.deb`/`.rpm`/`AppImage` x64+arm64）。
- [ ] 编写并实测 `desktop/packaging/arch/PKGBUILD`（含 `.desktop`、图标与协议注册）。
- [ ] 实现应用内新版本检测与升级提示，完善 README 桌面端安装与排障文档。
