# 在远程服务器上部署 Dashbord

在服务器上跑一份 Dashbord，用浏览器（包括手机）通过 HTTPS 域名访问。它和桌面上的 Dashbord 通过 R2 同步共享笔记、日程、RSS、行情等数据。设计说明见 [plans/server-mode.md](plans/server-mode.md)。

> **一键部署**：如果服务器已经加到桌面 Dashbord 的「机器」里，打开该机器的工作台，进入「工具与扩展」，在「Dashbord 服务器」卡片上点「部署…」。填好域名和访问口令后，第 1～5 步会自动完成：安装程序、配置 systemd、配置 Caddy HTTPS、写入 DNS（可选）、设置口令、加入同步（可选）。下面是手动部署的步骤，也可以对照它理解向导做了什么。

## 1. 安装

```bash
# 以 linux/amd64 为例；从 Release 页下载对应架构的包
sudo install -m 0755 dashbord /usr/local/bin/dashbord
sudo useradd --system --create-home --home-dir /var/lib/dashbord dashbord
```

## 2. systemd 服务

`/etc/systemd/system/dashbord.service`：

```ini
[Unit]
Description=Dashbord (server profile)
After=network-online.target
Wants=network-online.target

[Service]
User=dashbord
ExecStart=/usr/local/bin/dashbord
Environment=DASHBORD_PROFILE=server
# 只监听回环，由 Caddy 对外提供 HTTPS
Environment=DASHBORD_ADDR=127.0.0.1:9527
Environment=DASHBORD_DATA_DIR=/var/lib/dashbord/.dashbord
Environment=DASHBORD_ALLOWED_HOSTS=dash.example.com
# 日程提醒、「今天」、周报按这个时区计算（VPS 默认常为 UTC）
Environment=TZ=Asia/Shanghai
# 可选：Caddy 不在本机时填它的地址；默认信任 127.0.0.1 和 ::1
# Environment=DASHBORD_TRUSTED_PROXIES=10.0.0.2
# 可选：开放本机服务、脚本、代码运行、文件浏览等高危能力（默认关闭）
# Environment=DASHBORD_ALLOW_EXEC=1
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload && sudo systemctl enable --now dashbord
journalctl -u dashbord | grep 初始化令牌   # 首次登录用的一次性令牌
```

## 3. Caddy（HTTPS）

```caddy
dash.example.com {
	encode zstd gzip
	reverse_proxy 127.0.0.1:9527 {
		# SSE（实时事件）不能被缓冲
		flush_interval -1
	}
}
```

Caddy 会自动申请证书，WebSocket（WebSSH、日志）不需要额外配置。DNS 可以在 Cloudflare 上把 `dash.example.com` 指向服务器。如果开了橙色云代理，要确认 SSE 和 WebSocket 能正常工作。

## 4. 首次登录
1. 打开 `https://dash.example.com`，输入日志里的**初始化令牌**。
2. 登录后会自动打开「设置 › 通用」，**设置访问口令**。设置后令牌立即失效。服务器模式下口令不能清除。

## 5. 加入同步
在服务器面板的「设置 › 同步」里填入和桌面相同的 R2 配置和同步口令，然后选择要同步的模块（建议笔记、日程、RSS、行情、偏好）。服务器会作为一个新设备加入。

- **不要**把桌面的 `dashbord.db` 或 `master.key` 复制到服务器，否则两台机器会共用一个设备 ID。
- proxyd 和 tailscale 模块建议不在服务器节点上勾选。

## 6. 在服务器上不可用的功能
本机服务、项目脚本、本地构建、文件浏览、代码运行、本机终端和工具安装都会显示「在此主机不可用」，因为它们会在服务器上执行命令或读写文件。确实需要时，设置 `DASHBORD_ALLOW_EXEC=1` 后重启服务。本机 frpc 请在桌面端管理。

部署、SSH、WebSSH、frps、Caddy、DNS 等远程操作都从服务器发起。要访问家里内网的机器，服务器需要先加入 tailnet（在服务器上手动安装 tailscale 并 `tailscale up`）。
