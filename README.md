# Dashbord — 本地无 Agent 可视化部署与远程运维面板

运行在你 Mac 本机的单文件可视化部署与服务器运维工具，无需在目标机器安装任何 Agent，直接通过 SSH + Sudo 自动提权完成新机初始化、本地构建打包、增量压缩发布、单机配置隔离、Systemd 自启托管、Caddy 可视化编排、实时日志追踪与免密提权 Web SSH 终端。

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
- 环境变量自定义：`DASHBORD_ADDR`（默认 `127.0.0.1:9527`）、`DASHBORD_DATA_DIR`（默认 `~/.dashbord`）
- `DASHBORD_ALLOWED_HOSTS`：逗号分隔的额外域名白名单。为防御 DNS rebinding，面板只接受 Host 为 IP 地址或 `localhost` 的请求；若通过自定义域名（如反向代理）访问面板，需要把该域名加入此变量
- 本地构建命令使用 `$SHELL`（zsh/bash/sh 兼容时），否则依次回退到 zsh、bash、sh，macOS 与 Linux 均可用
