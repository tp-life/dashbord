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
新版本由桌面端每天检查一次（设置 → 桌面端可关闭），有新版本时托盘菜单出现「发现新版本…前往下载」。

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

附着模式下桌面端退出不会停止外部服务；外部服务中断超过 30 秒时页面顶部提供「由桌面端接管启动」。

托管模式下主密钥（钥匙串模式）与事件流令牌经继承的管道（fd 3 / fd 4）传给后端，不出现在命令行或环境变量里。
附着模式下桌面端用 `POST /api/auth/events-token`（仅回环、非服务器模式）换取只读事件流令牌；
面板设了访问口令时，由页面登录后把令牌交给桌面端。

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
