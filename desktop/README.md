# Dashbord 桌面端

Tauri v2 外壳，承载现有 Go 后端（方案见 [docs/plans/desktop-app.md](../docs/plans/desktop-app.md)）。

## 安装

从 GitHub Releases 下载对应安装包：

| 平台 | 安装包 |
| --- | --- |
| macOS 11+（Apple 芯片 / Intel 通用） | `Dashbord_<版本>_universal.dmg` |
| Debian / Ubuntu（x64 / arm64） | `Dashbord_<版本>_amd64.deb` / `_arm64.deb` |
| Fedora / openSUSE | `Dashbord-<版本>-1.x86_64.rpm` / `.aarch64.rpm` |
| 其他 Linux | `Dashbord_<版本>_<arch>.AppImage` |
| Arch Linux | `desktop/packaging/arch/PKGBUILD`（重新打包 `.deb`：改 `pkgver` 后 `updpkgsums && makepkg -si`） |

macOS 包为 ad-hoc 签名、未公证：首次打开请在 Finder 中右键 → 打开，或执行
`xattr -dr com.apple.quarantine /Applications/Dashbord.app`。

已经在用命令行版 `dashbord`（含 launchd / systemd 常驻服务）不需要迁移：桌面端会自动附着到同一数据目录的运行中服务。
桌面端每天检查一次新版本，可在「设置 → 桌面端」关闭。托盘提示新版本时，普通构建打开发布页，内置更新公钥的构建会请求确认，验证签名后才安装。

## 快速捕手和独立窗口

开启全局快捷键后，按 macOS 的 `⌘⇧I` 或 Linux 的 `Ctrl+Shift+I` 打开快速捕手。可写闪记、添加待办或收藏网址。快捷键冲突或系统未授权时，从托盘打开。托盘还提供独立的笔记、行情和终端窗口。终端先打开主机选择页，由你指定连接目标。

## 开发

依赖：Go、Node + pnpm、Rust（stable），Linux 另需 `webkit2gtk-4.1`、`libsoup3`、`libayatana-appindicator`、`libdbus-1`。

```sh
make dev-desktop     # 构建前端与 Go 后端（放到 src-tauri/binaries/dashbord-backend-<triple>），然后 tauri dev
make build-desktop   # 打本机安装包；带 tag 时版本号取自 VERSION（v1.2.3 → 1.2.3）
make build-desktop-macos-universal   # macOS 通用包（lipo 合并 Go 后端）
make test-desktop    # Rust 单元测试
```

调试时可用 `DASHBORD_DATA_DIR=/tmp/x` 指向独立数据目录、`DASHBORD_ADDR=127.0.0.1:19811` 指定端口，避免附着到本机正在用的服务；
`DASHBORD_DESKTOP_BACKEND=/path/to/dashbord` 可替换内置后端程序，`DASHBORD_DESKTOP_DEBUG=1` 打印事件流与通知判断日志。

钥匙串端到端测试会读写真实的系统钥匙串（条目随测试删除），默认跳过：

```sh
DASHBORD_DESKTOP_BACKEND=$PWD/src-tauri/binaries/dashbord-backend-<triple> \
  cargo test --manifest-path src-tauri/Cargo.toml -- --ignored keychain_roundtrip
```

## 后端怎么来

1. 数据目录锁 `dashbord.lock` 的持有者若是同一数据目录的 Dashbord，直接附着；
2. 否则探测 `DASHBORD_ADDR` → 上次托管用的端口（`desktop.json`）→ `127.0.0.1:9527`：同一数据目录的实例则附着，被别的程序占用则换端口；
3. 都没有就以 `--parent-pid` 拉起内置后端（日志在 `~/.dashbord/logs/desktop-sidecar.log`），桌面壳退出或崩溃时它会自行退出。

托管后端意外退出后，桌面端依次等待 1、2、4 秒尝试恢复，一分钟内最多重启三次。超过上限会提示检查日志。

附着模式下桌面端退出不会停止外部服务；外部服务中断超过 30 秒时页面顶部提供「由桌面端接管启动」。

托管模式下主密钥（钥匙串模式）与事件流令牌经继承的管道（fd 3 / fd 4）传给后端，不出现在命令行或环境变量里。
附着模式下桌面端用 `POST /api/auth/events-token`（仅回环、非服务器模式）换取只读事件流令牌；
面板设了访问口令时，由页面登录后把令牌交给桌面端。

## 可选的签名更新

默认从托盘打开发布页手动下载。已有安装若未内置更新公钥，需要手动安装首个带公钥的版本。此后用户在托盘确认更新，客户端会核对确认的版本、下载包签名和签名中的版本，全部一致才会安装。更新包签名与 macOS 应用签名及公证分别处理。

### 启用 GitHub Actions 签名发布

在仓库的 Actions 配置中先设置两个 Secret，再添加公钥变量。请将私钥和密码保存在密钥管理系统中，避免写进仓库、命令行或日志。

| 类型 | 名称 | 内容 |
| --- | --- | --- |
| Secret | `TAURI_SIGNING_PRIVATE_KEY` | Tauri 更新签名私钥文件的内容 |
| Secret | `TAURI_SIGNING_PRIVATE_KEY_PASSWORD` | 私钥密码，无密码时留空 |
| Variable | `DASHBORD_UPDATER_PUBKEY` | 配对的公钥文件内容，保留原始 Base64 文本。留空即关闭签名发布 |

[发布工作流](../.github/workflows/release.yml)在稳定版标签（如 `v1.2.3`）构建时嵌入公钥，只有签名步骤读取私钥。macOS 使用通用的 `Dashbord.app.tar.gz`，Linux 的 x86_64 和 aarch64 各提供 AppImage、deb、rpm。每个任务用 Tauri 更新器验签，三个任务都上传成功后再合并 8 个目标并上传 `latest.json`。带连字符的预发布标签跳过签名与清单上传。

若签名或合并失败，基础发布页可能已经生成。检查三个任务的日志后重新运行失败的任务，核对 [latest.json](https://github.com/tp-life/dashbord/releases/latest/download/latest.json) 的版本和下载地址。手动签名时同样需要带上版本，例如 `pnpm tauri signer sign --app-version 1.2.3 /path/to/Dashbord.app.tar.gz`，其中版本号不带 `v`。

### 本地验证

在仓库根目录执行以下命令。演练使用一次性密钥和模拟安装包，覆盖签名、验签、清单合并、错误版本及缺少平台的情况。它不会安装或发布任何更新。

```sh
make desktop-backend
(cd desktop && pnpm install --frozen-lockfile)
cargo test --locked --manifest-path desktop/src-tauri/Cargo.toml --test updates
bash scripts/test-desktop-updates.sh
```

## 命令行与深链

```sh
dashbord-desktop --toggle          # 显示 / 隐藏主窗口（转发给运行中的实例）
dashbord-desktop --command         # 显示主窗口并打开命令面板
dashbord-desktop --hidden          # 静默启动到托盘（开机自启使用）
dashbord-desktop dashbord://open/schedule        # 打开某个模块（可带 /<tab>）
dashbord-desktop dashbord://open/settings/desktop
```

## 排障

- **全局快捷键无效（Wayland）**：桌面端经 xdg-desktop-portal 的 GlobalShortcuts 注册（需要 portal 后端支持，例如 Hyprland、KDE、GNOME 48+），
  会在 `~/.local/share/applications/com.dashbord.desktop.desktop` 写入一个隐藏条目作为 app id（安装包自带）。
  不支持时在窗口管理器里绑定命令，例如 Hyprland：`bind = SUPER SHIFT, SPACE, exec, dashbord-desktop --toggle`。
  当前状态见 设置 → 桌面端 → 全局快捷键。
- **窗口白屏或闪烁（Linux / NVIDIA）**：设置 → 桌面端 → 打开「关闭 WebKitGTK DMA-BUF 渲染」，或以
  `WEBKIT_DISABLE_DMABUF_RENDERER=1 dashbord-desktop` 启动。
- **没有托盘图标（GNOME）**：安装并启用 AppIndicator 扩展；关闭窗口时仍可用快捷键或 `dashbord-desktop --toggle` 找回。
- **启动页显示错误**：点「打开日志」查看 `~/.dashbord/logs/desktop-sidecar.log`。退出码 75 表示数据目录被别的进程占用，
  76 表示数据库来自更新的版本（请升级桌面端）。
- **改用钥匙串后命令行版无法启动**：主密钥已不在 `master.key` 中，后端会拒绝生成新密钥以免数据无法解密；
  在桌面端 设置 → 桌面端 → 主密钥存储 改回「文件」即可恢复 `master.key`。
- **从文件管理器拖入文件没反应（Linux）**：WebKitGTK 2.52 起不再把其他应用拖入的文件交给网页，桌面端会自行接管本地文件拖入（单个文件上限 1 GiB）；
  若仍无反应，请改用页面上的「上传」「选择文件」按钮，并附上 `DASHBORD_DESKTOP_DEBUG=1 dashbord-desktop` 的输出反馈。
- **系统通知不出现**：确认 设置 → 桌面端 → 系统通知 已开启；窗口在前台时默认不弹；超过 15 分钟的旧事件不会补弹。
