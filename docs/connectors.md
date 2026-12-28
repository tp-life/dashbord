# Dashbord 外部连接器开发指南

外部连接器是一个**独立运行的程序**，它自己托管数据和配置，并提供一份清单和一套原生 ES 模块界面。Dashbord 在你确认后，把这套界面注入到面板里，作为页面、工作台组件、右侧面板或命令使用。

- 类型声明：`sdk/dashbord-connector-sdk.d.ts`，由 `scripts/gen-plugin-sdk.sh` 生成。
- 完整示例：`examples/connectors/task-shelf`，一个书签架，只用 Go 标准库，带 Bearer 认证和 SSE 实时刷新。
- iframe 模式示例：`examples/connectors/live-board`，一个留言板，嵌入它自己的页面，用 WebSocket 实时刷新（§7）。

连接器有两种运行方式：

- **外部型**：程序由你自己运行（docker compose、NAS、systemd 等），Dashbord 通过地址接入它；
- **托管型**（`workbench-managed-v1`，§8）：程序打成一个包，在扩展中心从 GitHub Release 或本地压缩包安装，由 Dashbord 主进程负责启动、停止、崩溃重启和随面板退出。

```
go run ./examples/connectors/task-shelf --addr 127.0.0.1:9090 --token secret
```

接入（外部型）：扩展中心 › 外部连接器 › 添加外部连接器 › 接入远程地址，填地址 `http://127.0.0.1:9090`，认证方式选 Bearer，Token 填 `secret`。托管型示例：`examples/connectors/task-shelf/pack.sh` 打包后，选「导入本地压缩包」上传 `dist/task-shelf_<版本>_<os>_<arch>.tar.gz`。

> 与前端插件的区别：插件是装进 Dashbord 的一个 zip 包，数据存在 Dashbord（`ctx.storage` / 设置）。连接器的数据和配置都在它自己的程序里，Dashbord 只负责代理、注入界面和同步「登记」。
>
> 信任模型与插件相同：界面代码与面板同源运行，只接入你自己运行或信任的程序。

## 1. 程序需要提供什么

| 路径 | 说明 |
| --- | --- |
| `GET /.well-known/dashbord-connector.json` | 清单。路径可以在添加时改成别的 |
| `GET <health_path>` | 探活。返回 2xx 即视为在线，可选返回 `{"version": "…"}`。省略时用清单地址探活 |
| `<api_prefix>/*` | 程序自己的 API，界面通过 `ctx.connector.fetch` 访问 |
| `<ui.base_path>/<entry>` 等 | 界面资源：入口 JS、样式和图标 |

如果程序设置了认证，上面这些路径都会带同一份凭据访问。

## 2. 清单

清单格式与插件清单相同，`contributes`、`permissions`、`host_permissions` 的含义见 `docs/plugins.md` §2。下面只列连接器特有或有区别的字段：

| 字段 | 说明 |
| --- | --- |
| `id` | 2–48 位小写字母、数字或 `-`。添加时默认用作本地 ID。同一程序接入多个实例时，用户可以改用别名，如 `task-shelf-nas`。之后每次拉取清单，都会核对 `id` 是否与添加时一致 |
| `health_path` / `api_prefix` | 以 `/` 开头，不允许出现 `..`。`api_prefix` 默认为空，即代理到程序根路径 |
| `ui.mode` | `"esm"`（默认）或 `"iframe"`（§7） |
| `ui.iframe_path` / `ui.iframe_base_path_aware` | 仅 iframe 模式使用，见 §7 |
| `ui.base_path` | 界面资源的根路径，默认 `/dashbord-ui` |
| `ui.entry` / `ui.style` / `ui.icon` | 相对 `base_path` 的路径。`icon` 也可以是 lucide 图标名 |
| `ui.revision` | 可选。改变它（或 `version`）后，各设备会重新加载界面 |
| `services[]` | 建议绑定的本机系统服务 `{kind: systemd/launchd/brew/docker, scope: user/system, ref, name}`。只作为添加时的候选项，由用户确认后才会绑定 |
| `install` | 安装提示 `{docs, methods: [docker / brew / github_release]}`。`docker.image` 必须写明 tag 或 digest，不允许 `latest`。这些命令只展示给用户复制，Dashbord 不会自动执行 |
| `permissions` | 与插件相同，但没有 `storage` 和 `settings`（连接器的数据在它自己的程序里） |

`settings_schema` 不适用：连接器的配置由它自己的界面通过 `ctx.connector.fetch` 读写。

## 3. 界面：`activate(ctx)`

入口模块导出 `activate(ctx)`，它的用法与插件相同（`registerPage`、`registerWidget`、`registerRightDock`、`registerCommands`、`setPageNav`、`navigate`、`notify`、`tasks` 等，见 `docs/plugins.md`）。另外，`ctx.connector` 提供以下方法：

```js
/** @param {import('./dashbord-connector-sdk').DashbordConnectorContext} ctx */
export function activate(ctx) {
  // 请求 Dashbord 的 /api/x/<id>/items，由它代理到 <程序地址><api_prefix>/items
  const res = await ctx.connector.fetch('items', { method: 'POST', body: JSON.stringify({ title }) })
  ctx.connector.getStatus()           // { state: 'ok' | 'error' | 'unknown', message, version, checked_at }
  ctx.connector.onStatusChange(fn)    // 在线 / 离线变化时调用，返回取消订阅函数
  await ctx.connector.getRuntime()    // 本机绑定的系统服务状态（没有绑定时为 null）
  await ctx.connector.controlService('restart')  // start / stop / restart，需要本机开启「本机安装」能力
  ctx.connector.openSettings()        // 打开扩展中心里这个连接器的配置
}
```

- 代理会去掉请求里的 Cookie、Authorization、Origin、Referer、`X-Dashbord-*` 和 `X-Forwarded-*`，然后注入添加时配置的凭据。凭据加密保存在后端，浏览器和界面代码都拿不到明文。
- 代理会去掉响应里的 `Set-Cookie` 和 `Access-Control-*`。程序不需要配置 CORS，也不需要开放公网。
- SSE 和其他流式响应会逐块转发，可以用 `fetch` 加 `ReadableStream` 实现实时刷新（示例里的 `listen()`）。
- WebSocket：`new WebSocket(ctx.connector.wsUrl('events'))` 连到 `/api/x/<id>/events`，由 Dashbord 建立到 `<程序地址><api_prefix>/events` 的隧道，同样去掉浏览器身份、注入凭据。浏览器发起的握手必须来自面板自己的地址，否则返回 403（防跨站 WebSocket 劫持）。程序看到的握手没有 `Origin` 头，按「非浏览器客户端」处理即可（gorilla/websocket 的默认检查就会放行）。
- `ctx.storage` 只保存在内存里，`getSettings()` 返回 `{}`。需要持久化的数据请存在程序里。
- 程序离线、在本机待启用或待重新确认时，Dashbord 不会加载界面，而是显示占位页（提供重试、启动服务、去确认等入口）。程序恢复在线后会自动挂载界面。

## 4. 地址与多端同步

添加时要选择这个连接器在多台设备之间怎么同步：

- **共享实例**（`shared`）：所有设备访问同一个地址，比如 NAS 或远程服务器上的程序。
- **每机一份**（`per_device`）：每台设备各自运行一个实例。填 `127.0.0.1` 或 `localhost` 地址时默认选这一项。

同步只同步连接器的**登记**：名称、地址、认证方式、已批准的权限和安装提示。凭据是否同步取决于「同步凭据」开关。

其他设备收到登记后，状态为**待在本机启用**。在那台设备上确认地址，并核对程序身份（清单 `id`）后，才会访问这个地址、加载界面。以下情况会让连接器进入**待重新确认**，暂停加载界面：

- 共享地址被修改；
- 本机地址被修改；
- 清单 `id` 与添加时不一致。

新版本的清单请求了新权限时，界面会照常更新，但新增的能力要等用户批准后才生效。宿主 API 按「已批准且清单仍声明」的权限在服务端判定。

## 5. 安装与启动

外部型连接器（本节）由 Dashbord 以外的进程管理器运行；要让 Dashbord 自己运行程序，用托管型（§8）。对外部型，Dashbord **不托管外部程序的进程**：

- 停用或删除连接器，只会断开它与 Dashbord 的连接，不会停止或卸载程序。
- 程序可以由用户自己管理（docker compose、NAS 等），也可以在本机绑定一个现成的 systemd、launchd、brew 或 docker 服务。绑定后，可以在面板里启动、停止或重启它。
- 本机只有可执行文件时，可以选「为它创建服务」：填写可执行文件、参数（每行一个，不经过 shell）、工作目录和环境变量，Dashbord 生成服务并自动绑定：
  - Linux：生成 systemd 用户服务 `~/.config/systemd/user/dashbord-connector-<id>.service`。环境变量写在同目录权限为 0600 的 `.env` 文件里，不写进 unit 正文。勾选开机自启且账户没有开启 linger 时，会提示执行 `loginctl enable-linger`。
  - macOS：生成 LaunchAgent `~/Library/LaunchAgents/com.dashbord.connector.<id>.plist`。
  - 进程归 systemd / launchd 管理，不是 Dashbord 的子进程。生成参数只保存在这台设备，不同步。需要「本机服务」能力，服务器模式下默认关闭。以 root 运行 Dashbord 时不提供此功能。
  - 对于来自其他设备的「每机一份」连接器，可以在启用之前先创建服务，把程序跑起来，再探测并确认。
  - 删除连接器时，可以勾选「同时停止并删除这台设备上生成的服务」（默认不勾选）。只会删除 Dashbord 生成的、带 `dashbord-connector` 前缀的服务。
- 程序应该在前台运行，收到 SIGTERM 时正常退出，以便由服务管理器托管。
- 服务器模式下，默认不允许访问 127.0.0.1 和局域网地址（需要开启内网访问能力）。

### 一键安装

清单 `install.methods` 里的声明式安装方式，在连接器详情、启用流程和占位页的「安装提示」里都有「一键安装」按钮。点击后先列出将要执行的每一步，确认后才在这台设备上执行。安装在后台运行，并显示实时日志。同步和清单刷新永远不会触发安装。需要开启「在本机安装外部工具」能力。

| 方式 | 做什么 |
| --- | --- |
| `docker` `{image, ports, args}` | 先 `docker pull`（没有 docker 时用 podman），再用 `run -d` 创建容器 `dashbord-connector-<id>`：设置 `--restart unless-stopped`，带上声明的端口，并打标签 `dashbord.connector=<id>`。创建后绑定为 docker 服务。同名容器如果是 Dashbord 创建的，就沿用它，不会重建，数据保留；如果不是，就不动它并报错 |
| `brew` `{formula}` | 执行 `brew install`。formula 提供服务时，会执行 `brew services start` 并绑定；不提供时，提示改用「为它创建服务」 |
| `github_release` `{repo, asset, bin, args}` | 按 `asset` 模板选择附件。模板支持 `{os}`、`{arch}`、`{version}`、`{tag}`；省略时按系统和架构名自动匹配。附件格式支持 `.tar.gz`、`.zip`、`.gz` 和单个可执行文件。**下载后必须校验 sha256**，摘要来源是 GitHub 的附件摘要、`<附件>.sha256` 或 Release 里的 checksums 文件，三者都没有时拒绝安装。从附件中取出 `bin`（默认为仓库名），保存到 `~/.dashbord/tools/<id>/`，然后自动「为它创建服务」，参数取自 `args` |

- 安装完成只会绑定服务，不会自动信任：来自其他设备、还待启用的连接器，仍需在本机确认地址和身份。
- 可以指定 Release 版本（默认最新）。重新安装会原子替换可执行文件，并重启服务。
- 不支持任意脚本（`curl | sh`）。

## 6. 开发调试

- 打开扩展中心 › 连接器 › 本机 › **开发模式** 后，界面资源不再缓存。Dashbord 每 2 秒检查一次清单，以及这台设备已加载过的界面文件。任何一个有变化，打开着的页面都会自动重新加载连接器界面。不改文件时，也可以点「刷新清单」强制重载。
- 示例程序支持 `--ui-dir ./ui`，直接从磁盘提供界面文件，方便边改边看：`go run ./examples/connectors/task-shelf --ui-dir examples/connectors/task-shelf/ui`。
- 在地址后加上 `?safe_mode=1` 打开面板，不会加载任何插件或连接器。

## 7. iframe 模式：嵌入程序自己的页面

已经有完整网页界面的程序，不必重写成 ES 模块，可以把它自己的页面嵌进面板：

```json
"ui": { "mode": "iframe", "iframe_path": "/", "iframe_base_path_aware": true },
"contributes": { "page": { "title": "留言板", "icon": "radio" } }
```

- 只提供一个页面。工作台组件、右侧面板和笔记引用需要 esm 模式。普通 iframe 忽略宿主权限。显式启用 `ui.bridge` 后可通过第 9 节的受控桥接请求能力。
- 页面经 `/connectors-embed/<id>/<令牌>/` 代理。令牌在每次打开页面时由面板签发，只能访问这个连接器的嵌入路径。闲置 4 小时或累计 24 小时后失效，Dashbord 重启后也会失效，点工具栏的「重新加载」即可。程序看到的请求和 API 代理一样：带着注入的凭据，没有浏览器的 Cookie。
- **子路径**：页面不在根路径下，所以清单必须声明 `iframe_base_path_aware: true`，表示页面里的地址都是相对路径（`app.js`、`api/messages`、`new URL('api/ws', location.href)`），或者按每个请求带的 `X-Forwarded-Prefix` 头拼前缀。Dashbord 不改写 HTML，只把指回程序自己的重定向挪到前缀下。没有声明的程序，面板只提供「直接打开」它自己的地址。
- **沙箱**：iframe 和每个响应头里的 `Content-Security-Policy: sandbox` 都不含 `allow-same-origin`，所以页面是不透明源（`origin` 为 `"null"`），访问不到面板的接口、登录状态和本地数据。代价是页面里 **Cookie、localStorage、IndexedDB 都不可用**，需要保存的状态请存在程序里。用工具栏的「新标签页」单独打开时也一样隔离。
- 页面自己的 `fetch` 属于跨源请求，嵌入路径会自动回应 CORS 预检，程序不需要额外配置。程序原有的 `X-Frame-Options` 和 CSP 里的 `frame-ancestors` / `sandbox` 只在嵌入路径上去掉，其余 CSP 保留。
- 切换到别的模块时页面保持运行（浏览器支持 `moveBefore` 时连 WebSocket 都不会断开；其他浏览器切回来时会重新加载页面）。

```
go run ./examples/connectors/live-board --addr 127.0.0.1:9091 --token secret
```

## 8. 托管型连接器（workbench-managed-v1）

托管型连接器的程序由 Dashbord 主进程直接运行：安装、启动、崩溃重启、停止都在面板里完成，面板退出时程序一并退出。需要开启「在本机安装外部工具」能力（服务器模式下默认关闭）。

### 8.1 包格式

一个 `.tar.gz` 或 `.zip`，根目录（允许外面再包一层目录）是：

```
workbench-connector.json        离线清单：§2 的清单 + runtime 段（兼容旧名 dashbord-connector.json）
bin/<os>_<arch>/<bin>           可执行文件；也可以是 bin/<os>-<arch>/<bin>、<bin> 或 bin/<bin>（Windows 加 .exe）
ui/ …                           可选：界面资源仍由程序自己按 ui.base_path 提供
```

清单的 `runtime` 段：

```json
"runtime": {
  "protocol": "workbench-managed-v1",
  "repo": "owner/name",                          // 「从 GitHub 安装」与升级的来源，可选
  "asset": "task-shelf_{version}_{os}_{arch}.tar.gz", // Release 附件模板：{os} {arch} {version} {tag}
  "bin": "task-shelf",
  "args": [],                                    // 额外参数，不经过 shell
  "transports": ["unix", "tcp"],                 // 程序支持的监听方式，默认 ["tcp"]
  "preferred_transport": "unix",
  "graceful_timeout_sec": 10,                    // 收到 SIGTERM 后多久强制结束（1–120）
  "ready_timeout_sec": 20                        // 启动后多久内必须就绪（1–300）
}
```

安装时的检查：拒绝绝对路径、`..`、反斜杠、符号链接 / 硬链接 / 设备文件和重复条目（防 Zip Slip），单包最多 4096 个文件，解压后总大小有上限；必须找到当前平台的可执行文件。没有 `runtime` 段的包不能作为托管型安装。

### 8.2 启动约定

Dashbord 启动程序时**只传以下环境变量**（外加 PATH、HOME、LANG 等少量基础变量，面板自己的环境不会泄漏给程序）：

| 变量 | 说明 |
| --- | --- |
| `WORKBENCH_PROTOCOL` | `workbench-managed-v1`。程序据此判断自己是被托管启动的 |
| `WORKBENCH_TRANSPORT` | `unix` 或 `tcp` |
| `WORKBENCH_LISTEN_UNIX` | `unix` 时要监听的 Socket 路径（Dashbord 建好目录，就绪后把 Socket 权限收紧为 0600） |
| `WORKBENCH_LISTEN_ADDR` | `tcp` 时要监听的 `127.0.0.1:<端口>` |
| `WORKBENCH_AUTH_TOKEN` | 每次启动随机生成的令牌，只在内存中，不落盘、不同步。程序应要求所有请求带 `Authorization: Bearer <令牌>` |
| `WORKBENCH_DATA_DIR` | 程序专属的数据目录 `<数据目录>/connectors-data/<id>/`，升级不会清空 |
| `WORKBENCH_PARENT_PID` | 面板进程 PID。平台没有父进程退出信号时，程序可以据此自行退出 |
| `WORKBENCH_CONNECTOR_ID` | 连接器在本机的 ID |

- **就绪**：清单有 `health_path` 时，以它返回 < 500 为就绪；没有时以能连上监听地址为就绪。程序也可以在标准输出打印一行 `{"ready":true,"addr":"127.0.0.1:<端口>"}`，自己选端口（只接受回环地址）。超过 `ready_timeout_sec` 未就绪视为启动失败。
- **停止**：先向整个进程组发 SIGTERM，`graceful_timeout_sec` 后仍未退出再 SIGKILL。Linux 上还设置了父进程退出信号，面板崩溃时程序也会收到 SIGTERM，不会留下孤儿进程。
- **崩溃**：退出后按 1s、2s、5s、15s 退避重启；60 秒内崩溃 5 次即**熔断**，不再重启，并在活动流里提醒。在扩展中心点「启动」可以恢复。
- **日志**：标准输出和标准错误写入 `<数据目录>/logs/connectors/<id>.log`，超过 5 MiB 轮转一次。扩展中心的「本机托管」区块实时显示最近的日志。

浏览器始终只访问同源代理 `/api/x/<id>/…`。代理通过 Unix Socket 或回环端口转发给程序，并在服务端注入运行时令牌，浏览器拿不到令牌。

### 8.3 安装、升级与卸载

扩展中心 › 添加外部连接器 有三个入口：**从 GitHub 安装**、**导入本地压缩包**、**接入远程地址**（外部型）。

1. 选择来源后，Dashbord 先把包下载或上传到暂存区并解压校验，**不会运行任何东西**。然后显示预览：清单、版本、来源与完整性校验、平台、监听方式、请求的权限（可逐项取消）和将要执行的步骤。
2. 从 GitHub 安装时，必须能校验 sha256：摘要来源是 GitHub 附件摘要、`<附件>.sha256` 或 Release 里的 checksums 文件，三者都没有时拒绝安装。本地压缩包显示文件的 sha256 供核对。
3. 确认后，包原子地移动到 `<数据目录>/tools/<id>/<版本>/`，连接器登记为托管型并直接受信任（地址由面板生成），然后启动。暂存超过 30 分钟未确认会自动清理。
4. **升级**：在「本机托管」区块选择新版本或新压缩包。新版本未能在就绪超时内启动时，自动回滚到上一个版本并报告原因。本机保留当前和上一个版本。
5. **卸载**：删除连接器时停止进程、删除程序文件；勾选「同时删除程序数据」时才会删除 `connectors-data/<id>/`（默认保留）。
6. **停用**：在这台设备停用会停止进程，启用会再次启动。面板重启后，已启用的托管型连接器自动启动。

### 8.4 多端同步

托管型连接器的登记照常同步，另外带上安装来源（GitHub 仓库 / 本地压缩包）和已安装版本。程序文件、Socket / 端口、运行时令牌、PID、日志和数据目录都不同步。

其他设备收到登记后显示**待在本机安装**：来源是 GitHub 时可以一键安装（同样先预览再确认），来源是本地压缩包时提示导入同一个包。一台设备升级不会让其他设备自动升级，它们在「本机托管」区块里看到新版本后自行选择。

### 8.5 示例：task-shelf

`examples/connectors/task-shelf` 同时支持两种方式：检测到 `WORKBENCH_PROTOCOL` 时按上面的约定监听、校验令牌、把数据写到 `WORKBENCH_DATA_DIR`，并在父进程消失时退出；否则按 `--addr` / `--token` 作为外部型运行。

```
examples/connectors/task-shelf/pack.sh                 # 本机平台
ALL=1 examples/connectors/task-shelf/pack.sh           # linux/darwin × amd64/arm64
```

输出在 `dist/`：每个平台一个 `task-shelf_<版本>_<os>_<arch>.tar.gz`、一个包含全部平台的 zip、单独的 `workbench-connector.json` 和 `checksums.txt`。发布 GitHub Release 时，上传清单、各平台压缩包和 `checksums.txt` 即可支持「从 GitHub 安装」。`go run ./examples/connectors/task-shelf --print-manifest` 可以打印离线清单。

`make e2e-managed` 用真实的面板和浏览器验证：导入、预览、安装、界面挂载、代理、崩溃熔断与恢复、停用、面板退出或崩溃后不留进程。

## 9. 通过 embed-sdk 接入宿主

在已有连接器清单中加入以下字段。页面路径必须可在代理子目录中工作。只声明实际用到的权限。

```json
{
  "manifest_version": 2,
  "id": "live-board",
  "name": "看板",
  "version": "1.0.0",
  "permissions": ["notify"],
  "ui": {
    "mode": "iframe",
    "iframe_path": "/",
    "iframe_base_path_aware": true,
    "bridge": true
  }
}
```

嵌入页加载 `/sdk/dashbord-embed-sdk.js`。独立运行时也可随程序提供[同版脚本](../sdk/dashbord-embed-sdk.js)。按[类型声明](../sdk/dashbord-embed-sdk.d.ts)调用 `await window.DashbordEmbed.connect()`。

- 桥接通过父窗口握手并使用每个 iframe 独立的通道标识。保留沙箱隔离。不要把面板令牌放入 URL，也不要向页面下发宿主 Cookie。
- 检查 `bridge.embedded` 和 `bridge.grantedPermissions`。独立打开或握手超时时使用页面自己的交互。连接后默认同步主题，可通过 `getTheme()`、`getTokens()` 和 `onThemeChange` 读取变化。
- `getRoute()`、`pushRoute(subRoute)` 和 `onRouteChange` 维护连接器内部路由。宿主交互包括 `ui.toast`、`ui.confirm`、`notify` 和 `capabilities.call`。权限不足时处理拒绝，销毁页面时调用 `destroy()`。

## 10. Tier 3 外部数据同步

独立数据库的连接器可在清单顶层声明 `"sync_path": "/dashbord-sync/v1"`。宿主访问连接器的实际服务地址并注入已有认证信息。外部程序无需持有同步存储桶的凭据或宿主主密钥。

| 方法与路径 | 请求与响应 |
| --- | --- |
| `GET /dashbord-sync/v1/export?include_credentials=0` | 返回 `{"items":[{"key":"cards/42","data":{"title":"发布检查"}}]}`。开关为 `1` 时可附加独立的 `secrets` 字符串映射。 |
| `POST /dashbord-sync/v1/apply` | 接收单个 `key`、`deleted`、`hlc`、`secrets_redacted`，未删除时还会有 `data` 和可选 `secrets`。成功返回 2xx。重复请求应幂等，禁止将远端合入再次记为本地改动。 |
| `POST /dashbord-sync/v1/restore` | 接收 `{"items":[{"key":"cards/42","data":{"title":"发布检查"},"secrets_redacted":true}]}`。用于快照或备份批量恢复。先校验整批，再在事务中处理父子数据，失败时回滚。 |

`key` 须匹配 `^[a-zA-Z0-9][a-zA-Z0-9_.:/@-]{0,191}$`。宿主根据连接器 ID 与稳定键派生同步 ID。导出上限为 16 MiB，请求超时为 15 秒。无法完整读取时返回错误，避免把故障解释为空集合。

`secrets_redacted: true` 表示保留已有本机凭据。导出时排除路径覆盖、进程状态、临时缓存，并为集合指定稳定顺序。用两台设备验证双向修改、删除、离线冲突、重复同步零新增上传和恢复往返。健康检查沿用连接器自身的声明。
