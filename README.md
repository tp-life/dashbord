# Dashbord — 本地无 Agent 可视化部署与远程运维面板

运行在你本机（macOS / Linux）的单文件可视化部署与服务器运维工具，无需在目标机器安装任何 Agent，直接通过 SSH + Sudo 自动提权完成新机初始化、本地构建打包、增量压缩发布、单机配置隔离、Systemd 自启托管、Caddy 可视化编排、实时日志追踪与免密提权 Web SSH 终端。

## 模块

面板由两个顶层模块组成，侧边栏左上角可切换（地址栏 `#deploy/...` / `#local/...`），⌘K 可跨模块搜索：

- **远程部署**：原有的 SSH 无 Agent 部署运维功能（机器、产物库、部署实例、初始化脚本、Cloudflare）。
- **本机服务**：管理运行 dashbord 这台机器上的服务与进程。只有手动纳管的服务才会显示和操作。
  - 支持的类型：systemd（Linux，system / `--user`）、launchd（macOS）、brew services、Docker / Podman 容器、由面板托管的自定义进程、按 PID / 进程名 / 端口 / 命令行绑定的已运行进程
  - 启动 / 停止 / 重启 / 开机自启，实时日志（journalctl / docker logs / tail -F），进程树与端口，对进程发送信号
  - CPU / 内存采样与最近 1 小时曲线，主机 CPU / 内存 / 磁盘 / 负载
  - 配置文件编辑：只允许编辑自动识别或手动登记的文件，保存前备份为 `<file>.dashbord.bak.<时间>`（保留 5 份），带修改冲突检测；编辑 systemd unit 后自动 `daemon-reload`
  - ⌘K 输入服务名可直接搜索本机已安装但未纳管的服务，回车即可纳管
  - system 级服务与 root 拥有的文件需要提权：为当前用户配置免密 sudo，或在「本机服务 · 设置」中保存 sudo 密码（加密存储）
  - 自定义进程在独立进程组中运行，日志写入 `~/.dashbord/local/logs/`；面板重启后通过 `~/.dashbord/local/run/` 中的 pidfile 自动重新接管
- **外部工具**（模块切换菜单 →「外部工具…」）：把独立运行的本机工具接入面板，工具本身照常单独运行。启用后才会出现在模块切换菜单中。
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
make build
```

## 数据与产物存放路径
- 数据库与主密钥：`~/.dashbord/dashbord.db`、`~/.dashbord/master.key`（SSH/Sudo 密码使用 AES-256-GCM 加密存储）
- 本地版本化产物库：`~/.dashbord/artifacts/<project_id>/`
- 本机服务模块：托管进程日志 `~/.dashbord/local/logs/`、pidfile `~/.dashbord/local/run/`
- 环境变量自定义：`DASHBORD_ADDR`（默认 `127.0.0.1:9527`）、`DASHBORD_DATA_DIR`（默认 `~/.dashbord`）
- `DASHBORD_ALLOWED_HOSTS`：逗号分隔的额外域名白名单。为防御 DNS rebinding，面板只接受 Host 为 IP 地址或 `localhost` 的请求；若通过自定义域名（如反向代理）访问面板，需要把该域名加入此变量
- 本地构建命令使用 `$SHELL`（zsh/bash/sh 兼容时），否则依次回退到 zsh、bash、sh，macOS 与 Linux 均可用
