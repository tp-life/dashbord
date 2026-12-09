<p align="center"><img src="docs/assets/logo.svg" alt="Dashbord" height="64"></p>

# Dashbord — 本机运维工作台

运行在你本机（macOS / Linux）的单文件运维工作台：在一个面板里查看和处理远程服务器、本机服务和本机工具（proxyd、Tailscale 等）的状态。

- **远程部署**无需在目标机器安装任何 Agent，直接通过 SSH + Sudo 自动提权完成新机初始化、本地构建打包、增量压缩发布、单机配置隔离、Systemd 自启托管、Caddy 可视化编排、实时日志追踪与免密提权 Web SSH 终端。
- **外部工具**保持独立运行，dashbord 只通过它们的 API 或命令行接入，不合并、不托管它们的进程。

## 工作台

打开面板默认进入工作台（`#home`）：

- **模块卡片**：每个模块和已接入的工具一张卡片，显示状态、一句话概况和关键指标；点击进入对应模块。可以拖动或用方向键排序、隐藏卡片（「编辑布局」），布局保存在数据库中。
- **告警条**：汇总所有模块的告警，错误在前，点击直接跳到处理的页面。
- **后台任务**：部署、初始化、构建、安装任务的进度，也可在顶栏任务托盘中查看；结束后保留 10 分钟。
- **通知中心**（顶栏铃铛）：任务失败、服务启停、工具接入变化等事件，可按模块和级别筛选、标记已读。记录保存在 `dashbord.db`，保留 30 天（最多 5000 条）；出错时在任意页面弹出提示。

所有状态通过一条事件流（`/api/events/stream`，SSE）实时推送，断线后自动重连并补发错过的事件。

## 模块

左侧模块栏列出所有模块和已接入的外部工具（地址栏 `#deploy/...` / `#local/...` / `#<工具>/...`），旁边的导航面板显示当前模块的状态、主操作和页面导航（可收起），⌘K 可跨模块搜索：

- **远程部署**：原有的 SSH 无 Agent 部署运维功能（机器、产物库、部署实例、初始化脚本、Cloudflare）。
- **本机服务**：管理运行 dashbord 这台机器上的服务与进程。只有手动纳管的服务才会显示和操作。
  - 支持的类型：systemd（Linux，system / `--user`）、launchd（macOS）、brew services、Docker / Podman 容器、由面板托管的自定义进程、按 PID / 进程名 / 端口 / 命令行绑定的已运行进程
  - 启动 / 停止 / 重启 / 开机自启，实时日志（journalctl / docker logs / tail -F），进程树与端口，对进程发送信号
  - CPU / 内存采样与最近 1 小时曲线，主机 CPU / 内存 / 磁盘 / 负载
  - 配置文件编辑：只允许编辑自动识别或手动登记的文件，保存前备份为 `<file>.dashbord.bak.<时间>`（保留 5 份），带修改冲突检测；编辑 systemd unit 后自动 `daemon-reload`
  - ⌘K 输入服务名可直接搜索本机已安装但未纳管的服务，回车即可纳管
  - system 级服务与 root 拥有的文件需要提权：为当前用户配置免密 sudo，或在「本机服务 · 设置」中保存 sudo 密码（加密存储）
  - 自定义进程在独立进程组中运行，日志写入 `~/.dashbord/local/logs/`；面板重启后通过 `~/.dashbord/local/run/` 中的 pidfile 自动重新接管
- **外部工具**（模块栏底部的「＋」）：把独立运行的本机工具接入面板，工具本身照常单独运行。接入后才会出现在模块栏和工作台中。
  - **接入状态与运行状态是两件事**：设置中同时显示两者，例如「已接入 · 运行中」、「未接入 · 仍在运行」
  - **停用接入只是让面板不再显示和控制该工具，工具本身继续运行**，dashbord 退出或崩溃也不影响它。确认框里可以额外勾选「同时停止 xxx.service」（默认不勾选）；若停止可能断网（proxyd 开启了 TUN / 系统代理、Tailscale 已连接）会给出提示。接入一个服务已停止的工具时，可选择同时启动它
  - 只能启停工具声明过的服务（`proxyd.service`、`tailscaled.service`），通过本机服务能力执行
  - 三种接入方式：HTTP API、命令行（本机执行，或经 SSH 在部署模块里的某台机器上执行；只执行固定参数，不经 shell 拼接）、配置文件（预留）
  - 凭据加密存储，接口只返回「是否已填写」；每 30 秒检测一次连接状态
  - **proxyd**：概览、代理模式 / TUN / 系统代理 / DNS 预设开关、默认出口与 select 分组切换、测速、实时流量；「完整控制台」通过单点登录代理打开（默认 `127.0.0.1:9528`，用面板登录态校验后注入 proxyd 的 api-secret；`DASHBORD_PROXYD_CONSOLE_ADDR` 可修改，设为 `off` 关闭）
  - **Tailscale**（命令行）：状态与节点列表、出口节点、接收 / 宣告子网路由、MagicDNS、Tailscale SSH、Ping、netcheck、预授权密钥或浏览器登录、多账号切换。写操作需要 operator 权限：页面上点一次「授权当前用户为 operator」（使用保存的本机 sudo 密码执行 `tailscale set --operator=$USER`），之后不再需要 sudo；也可以改为每次通过 sudo 执行
  - 关联本机服务：工具页面直接显示对应服务（`proxyd.service`、`tailscaled.service`）的状态并可启停，未纳管时可一键纳管
  - 模块联动（「外部工具 · 联动记录」可查看每次联动结果）：
    - 一键安装 Headscale 完成后，域名自动加入 proxyd 的 Tailscale 兼容 control-hosts，服务器地址加入 Tailscale 常用控制服务器
    - 远程部署 → 机器 →「自建节点」：一键安装 VLESS-Reality（Xray-core）节点，完成后自动加入 proxyd 手动节点
    - 机器可勾选「经 proxyd 代理连接」：SSH 第一跳经 proxyd 混合端口（SOCKS5）连接

## 快速启动

### 方式一：直接运行已打包的单二进制文件（推荐日常自用）
```bash
./bin/dashbord
```
启动后浏览器访问：**http://127.0.0.1:9527**

### 方式二：注册为 macOS 开机后台常驻服务
```bash
make install-launchd
```
如需取消开机自启：
```bash
make uninstall-launchd
```

### 方式三：开发热更新模式
```bash
# 终端 1：启动 Go 后端 (127.0.0.1:9527)
make dev-api

# 终端 2：启动 React 前端开发服务 (http://localhost:5173)
make dev-web
```

### 重新打包单二进制
```bash
make build          # 构建前端并编译本机二进制到 bin/dashbord
./bin/dashbord --version
```

### 打包发布
```bash
make release                    # 交叉编译 linux/darwin × amd64/arm64，产物与 checksums.txt 在 dist/
make release VERSION=v1.2.3     # 指定版本号（默认取 git describe）
```
推送 `v*` 标签会触发 GitHub Actions（`.github/workflows/release.yml`）：运行测试、执行 `make release`，并创建 GitHub Release 上传各平台压缩包；带 `-` 的标签（如 `v1.2.0-rc.1`）发布为预发布版本。
一键打标签并发布（需在 main 上、工作区干净且已与远端同步，确认后推送标签触发发版）：
```bash
make tag                    # 在最新 v* 标签上递增补丁号（首次为 v0.1.0）
make tag-minor              # 或 tag-major
make tag TAG=v1.2.3         # 指定标签
make tag BUMP=minor PRE=rc.1  # 预发布 v1.3.0-rc.1
```

## 数据与产物存放路径
- 数据库与主密钥：`~/.dashbord/dashbord.db`、`~/.dashbord/master.key`（SSH/Sudo 密码使用 AES-256-GCM 加密存储）。所有持久化数据（包括通知记录和工作台布局）都存放在这个 SQLite 数据库中
- 本地版本化产物库：`~/.dashbord/artifacts/<project_id>/`
- 本机服务模块：托管进程日志 `~/.dashbord/local/logs/`、pidfile `~/.dashbord/local/run/`
- 环境变量自定义：`DASHBORD_ADDR`（默认 `127.0.0.1:9527`）、`DASHBORD_DATA_DIR`（默认 `~/.dashbord`）
- `DASHBORD_ALLOWED_HOSTS`：逗号分隔的额外域名白名单。为防御 DNS rebinding，面板只接受 Host 为 IP 地址或 `localhost` 的请求；若通过自定义域名（如反向代理）访问面板，需要把该域名加入此变量
- 服务器模式（远程部署、浏览器/手机访问）：`DASHBORD_PROFILE=server`；`DASHBORD_TRUSTED_PROXIES`（可信反向代理，server 默认 `127.0.0.1,::1`）；`DASHBORD_ALLOW_EXEC=1` 开放本机服务、脚本、代码运行等高危能力（server 默认关闭）。监听非回环地址或 server 模式下必须设置访问口令，首次启动会在日志打印一次性初始化令牌。部署步骤见 [docs/server-deploy.md](docs/server-deploy.md)
- 本地构建命令使用 `$SHELL`（zsh/bash/sh 兼容时），否则依次回退到 zsh、bash、sh，macOS 与 Linux 均可用
