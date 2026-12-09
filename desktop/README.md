# Dashbord 桌面端

Tauri v2 外壳，承载现有 Go 后端（方案见 [docs/plans/desktop-app.md](../docs/plans/desktop-app.md)）。

## 开发

依赖：Go、Node + pnpm、Rust（stable），Linux 另需 `webkit2gtk-4.1`、`libsoup3`、`libayatana-appindicator`。

```sh
make dev-desktop     # 构建前端与 Go 后端（放到 src-tauri/binaries/），然后 tauri dev
make build-desktop   # 打安装包
make test-desktop    # Rust 单元测试
```

调试时可用 `DASHBORD_DATA_DIR=/tmp/x` 指向独立数据目录，避免影响 `~/.dashbord`；
`DASHBORD_DESKTOP_BACKEND=/path/to/dashbord` 可替换内置后端程序。

## 后端怎么来

1. 数据目录锁 `dashbord.lock` 的持有者若是同一数据目录的 Dashbord，直接附着；
2. 否则探测 `DASHBORD_ADDR` → 上次托管用的端口（`desktop.json`）→ `127.0.0.1:9527`：同一数据目录的实例则附着，被别的程序占用则换端口；
3. 都没有就以 `--parent-pid` 拉起内置后端（日志在 `~/.dashbord/logs/desktop-sidecar.log`），桌面壳退出或崩溃时它会自行退出。

附着模式下桌面端退出不会停止外部服务。
