# 机器快捷操作管理、组件状态感知与「机器工作台」

> 状态：方案已确认，待实施 · 2026-12-03  
> 排期：第 3 期

## 1. 目标与已确认决策

解决当前「机器」页（`HostsPage.tsx`）行菜单硬编码 Tailscale / Headscale / frps / frpc / 自建代理、无法感知组件已安装状态、且缺少高频运维工具的问题：

1. **双层快捷操作管理（解决菜单固定与冗余）**：
   - **精简行菜单**：默认只保留高频基础操作（Web 终端、测试连接、进入机器工作台、复制 SSH 命令、编辑/删除）+ 用户钉选（Pin）的快捷操作 + 一个「工具与扩展…」入口。
   - **快捷操作管理器**：支持开关与排序内置扩展能力（Tailscale / Headscale / frps / frpc / 自建代理节点等），且与系统「连接器（`connectors`）」启用状态联动——未启用对应连接器时默认折叠/关闭，但用户随时可在设置中手动覆盖开启。
2. **组件状态驱动交互（解决已安装仍提示安装）**：
   - 扩展主机巡检探针（`probe_script.go`），同时探测 `headscale`、`frps`、`frpc`、`xray`（自建代理节点）的安装与运行状态（区分未安装 / 已安装停止 / 运行中，及是否 Dashbord 托管）。
   - 已安装的组件**不再在快捷菜单中提示「安装」**，改为在机器行展示简洁的状态标签（如 `Tailscale`、`Headscale`、`frps`、`代理节点`）；点击标签或进入「工具与扩展」面板即可执行「查看状态 / 重新配置 / 启停 / 卸载」。
3. **统一「机器工作台」容器 + 高频运维扩展**：
   - 点击机器行（或通过菜单直达）打开统一的「机器工作台」大抽屉/详情视图，整合四个核心 Tab：
     - **运维速览**：监听端口、资源 Top 进程、Docker 容器列表、systemd/launchd 服务状态（支持看日志与启停/重启）。
     - **文件（SFTP）**：轻量远程文件管理器（浏览目录、上传、下载、新建目录/重命名/删除、在线查看与编辑小文本配置）。
     - **工具与扩展**：状态化的能力卡片（Tailscale / Headscale / frps / frpc / 自建代理节点 + 新机初始化），清晰区分「已安装（管理/重配/启停/卸载）」与「未安装（一键安装）」。
     - **快捷与日志**：自定义快捷命令 & 钉选初始化脚本（支持一键后台跑或直接发往 Web 终端）、SSH 免密与连接助手（一键分发托管公钥、一键复制带 ProxyJump 的 `ssh` 命令）、系统级快捷指令（安全重启机器、一键清理 Docker 无用镜像/系统日志、查看 `journalctl` 系统日志）。

---

## 2. 数据模型（SQLite）

### 2.1 扩展主机组件状态（`internal/store/models.go`）

在 `InstalledTools`（或新增 `HostServices` JSON 字段，向后兼容旧数据）中补充精细服务状态：

```go
type ComponentStatus struct {
    Installed bool   `json:"installed"`
    Running   bool   `json:"running"`
    Managed   bool   `json:"managed,omitempty"` // 是否由 Dashbord 安装托管
    Version   string `json:"version,omitempty"`
    Summary   string `json:"summary,omitempty"` // 如监听端口或单元名
}

type HostComponents struct {
    Tailscale ComponentStatus `json:"tailscale"`
    Headscale ComponentStatus `json:"headscale"`
    Frps      ComponentStatus `json:"frps"`
    Frpc      ComponentStatus `json:"frpc"`
    ProxyNode ComponentStatus `json:"proxynode"` // Xray VLESS+Reality (/usr/local/etc/xray/config.json)
}
```

### 2.2 快捷操作配置与自定义快捷命令（`app_settings` + `host_quick_actions`）

1. **内置快捷操作可见性配置**（存 `app_settings`，key `host_actions_prefs`）：
   ```json
   {
     "extensions": {
       "tailscale": "auto",   // auto(跟随连接器) | show | hide
       "headscale": "auto",
       "frps": "auto",
       "frpc": "auto",
       "proxynode": "auto"
     },
     "pinned_builtin": ["workbench.ops", "workbench.sftp", "ssh.copy"]
   }
   ```
2. **自定义快捷命令 / 钉选脚本**：
   - `init_scripts` 表新增列 `pinned_to_host_menu INTEGER NOT NULL DEFAULT 0`、`exec_mode TEXT NOT NULL DEFAULT 'task'`（`task` 后台流式任务 | `terminal` 直接发往 Web 终端）、`sort_order INTEGER NOT NULL DEFAULT 0`。
   - 这样用户的「初始化脚本」与「自定义机器快捷命令」统一维护、无需重复造两套脚本库。

---

## 3. 后端设计

### 3.1 巡检探针升级（`internal/monitor/probe_script.go` & `monitor.go`）

在 `hostProbeScript` 末尾追加轻量级无侵入探测（不依赖 sudo、执行耗时 < 50ms）：
- `headscale`：检测 `command -v headscale` + `systemctl is-active headscale` + 配置文件标记。
- `frps` / `frpc`：检测二进制 + `systemctl is-active`（Linux）或 `launchctl list`（macOS）+ `pgrep -x`。
- `proxynode`：检测 `/usr/local/etc/xray/config.json`（含 `dashbord-managed` 标记）与 `systemctl is-active xray`。
- 解析写入 `hosts.components_json`（新增列，旧行自动兼容）。

### 3.2 组件生命周期管理接口（`internal/modules/deploy`）

对已安装的 `headscale / frps / frpc / proxynode / tailscale` 补充统一管理操作（复用现有安装/探测逻辑）：

| 接口 | 说明 |
|---|---|
| `GET /api/hosts/{id}/components` | 实时拉取该机各组件详细状态（版本、服务名、运行态、配置摘要） |
| `POST /api/hosts/{id}/components/{name}/control` | `{action: "start" \| "stop" \| "restart" \| "uninstall"}`，卸载带明确确认并清理托管服务 |
| `GET·PUT /api/settings/host-actions` | 读写快捷操作显隐策略与钉选配置 |

### 3.3 运维速览 & 系统指令接口（`internal/modules/deploy/ops.go`）

| 接口 | 说明 |
|---|---|
| `GET /api/hosts/{id}/ops/snapshot` | 一次 SSH 拉取：监听端口（`ss -tulpn` / `lsof`）、CPU/内存 Top 进程、Docker 容器列表、核心 systemd/launchd 服务列表 |
| `POST /api/hosts/{id}/ops/service` | 对指定 systemd 服务或 Docker 容器执行 `start / stop / restart` |
| `GET /api/hosts/{id}/ops/logs` | 读取指定 systemd 单元、Docker 容器或 `journalctl` 最近 N 行日志 |
| `POST /api/hosts/{id}/ops/action` | 受控内置系统指令：`reboot`（需确认）、`docker_prune`、`journal_vacuum` |
| `POST /api/hosts/{id}/ssh/push-key` | 将指定「托管 SSH 密钥」公钥安全追加至目标机 `~/.ssh/authorized_keys`（去重 + 校验 0700/0600 权限） |

### 3.4 轻量 SFTP 文件管理接口（`internal/modules/deploy/sftp.go`）

复用 `sshkit` 已有 SFTP 能力：

| 接口 | 说明 |
|---|---|
| `GET /api/hosts/{id}/sftp/list?path=` | 列出目录条目（文件名、大小、权限、修改时间、类型；默认家目录） |
| `GET /api/hosts/{id}/sftp/download?path=` | 流式下载单个文件 |
| `GET /api/hosts/{id}/sftp/read?path=` | 读取小文本文件（上限 2 MB，自动检测二进制拒绝编辑） |
| `PUT /api/hosts/{id}/sftp/write` | 保存文本文件（原权限保留，可选自动备份 `.bak`） |
| `POST /api/hosts/{id}/sftp/upload` | multipart 上传文件到指定目录 |
| `POST /api/hosts/{id}/sftp/mkdir` · `rename` · `delete` | 目录创建、重命名、删除（删除防 `/` 与 `$HOME` 误删保护） |

---

## 4. 前端设计（`web/src/modules/deploy`）

1. **精简 `HostsPage.tsx` 表格与菜单**：
   - 机器行连接/能力区展示动态探测出的已安装组件胶囊（如 `Tailscale`、`Headscale`、`frps`、`代理节点`，运行态绿点/停止态灰点），点击胶囊直达该机器工作台的「工具与扩展」对应卡片。
   - 行尾操作：主按钮 `[工作台]`、`[终端]`、`[测试连接]` + 精简 `RowMenu`（按用户钉选配置动态渲染：钉选的自定义脚本/快捷命令、复制 SSH 命令、直达 SFTP / 运维速览 / 工具与扩展、编辑、删除）。
   - 页头新增「快捷操作管理」按钮：弹窗勾选内置扩展显隐（自动跟随连接器 / 始终显示 / 隐藏）与管理已钉选的脚本/快捷项。
2. **新增 `HostWorkbenchDrawer.tsx`（统一机器工作台）**：
   - 右侧宽抽屉（或全高模态工作区），顶部展示主机状态、OS/资源摘要与快捷「打开终端 / 刷新探测」按钮。
   - **Tab 1 运维速览**：子区切换「端口监听 / 进程 Top / Docker 容器 / 系统服务」，支持搜索、启停与内联日志查看。
   - **Tab 2 文件（SFTP）**：面包屑路径栏、文件列表、拖拽上传、下载、新建文件夹、点击小文本文件侧栏/弹窗编辑保存。
   - **Tab 3 工具与扩展**：分「已安装组件」和「可安装扩展」两区（受快捷操作显隐规则过滤，支持一键展开全部隐藏扩展）；已装组件直接提供「重配 / 重启 / 停止 / 卸载」按钮，复用现有 `HeadscaleModal` / `FrpInstallModal` / `ProxyNodeModal` / `TailnetJoinModal`。
   - **Tab 4 快捷与维护**：
     - 快捷命令卡片（列出已钉选与全部初始化脚本，支持一键后台执行或发往 Web 终端、直接切换是否钉选到行菜单）。
     - SSH 连接助手（复制完整含 `-J` 跳板机与端口的 `ssh` 命令、一键推送托管 SSH 公钥实现免密）。
     - 系统维护区（查看系统日志、清理 Docker 缓存、清理系统日志、安全重启机器）。
3. **联动 `InitScriptsPage.tsx`**：脚本编辑弹窗增加「钉选到机器快捷菜单」开关与「执行方式（后台任务 / 发送至终端）」选项。

---

## 5. 验证清单

- 后端单测：`probe_script.go` 输出解析（Linux/macOS + 各组件安装/运行/停止/未装组合）、快捷操作偏好合并逻辑（`auto` 跟随连接器 vs 手动覆写）、SFTP 路径边界保护与文本/二进制嗅探、SSH 公钥去重追加逻辑。
- 前端与集成：`pnpm build` 通过；实测关闭/开启连接器时扩展默认显隐变化、探测到已装组件后菜单不再提示安装且展示状态标签、机器工作台 4 个 Tab 联调（运维速览、SFTP 上传下载编辑、组件启停重配、自定义脚本钉选与终端发送）。
