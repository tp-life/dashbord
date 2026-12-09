# Dashbord 外部连接器开发指南

外部连接器是一个**独立运行的程序**，它自己托管数据和配置，并提供一份清单和一套原生 ES 模块界面。Dashbord 在你确认后，把这套界面注入到面板里，作为页面、工作台组件、右侧面板或命令使用。

- 设计方案：`docs/plans/external-connector-ui.md`。
- 类型声明：`sdk/dashbord-connector-sdk.d.ts`，由 `scripts/gen-plugin-sdk.sh` 生成。
- 完整示例：`examples/connectors/task-shelf`，一个书签架，只用 Go 标准库，带 Bearer 认证和 SSE 实时刷新。

```
go run ./examples/connectors/task-shelf --addr 127.0.0.1:9090 --token secret
```

接入：扩展中心 › 外部连接器 › 添加外部连接器，填地址 `http://127.0.0.1:9090`，认证方式选 Bearer，Token 填 `secret`。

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
| `ui.mode` | 目前只支持 `"esm"` |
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
- SSE 和其他流式响应会逐块转发，可以用 `fetch` 加 `ReadableStream` 实现实时刷新（示例里的 `listen()`）。WebSocket 目前不支持，会返回 501。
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

Dashbord **不托管外部程序的进程**：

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

## 6. 开发调试

- 打开扩展中心 › 连接器 › 本机 › **开发模式** 后，界面资源不再缓存。Dashbord 每 2 秒检查一次清单，以及这台设备已加载过的界面文件。任何一个有变化，打开着的页面都会自动重新加载连接器界面。不改文件时，也可以点「刷新清单」强制重载。
- 示例程序支持 `--ui-dir ./ui`，直接从磁盘提供界面文件，方便边改边看：`go run ./examples/connectors/task-shelf --ui-dir examples/connectors/task-shelf/ui`。
- 在地址后加上 `?safe_mode=1` 打开面板，不会加载任何插件或连接器。
