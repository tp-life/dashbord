# Dashbord 前端插件开发指南

插件是一个原生 ES 模块，运行在 Dashbord 面板页面里，通过宿主提供的 `ctx` 扩展界面、读写数据。
设计方案见 `docs/plans/Dashbord 插件系统架构设计方案.md`；类型声明见 `sdk/dashbord-plugin-sdk.d.ts`；
完整示例见 `examples/plugins/pomodoro-player`（番茄钟 + 白噪音，覆盖全部扩展点）；
`examples/plugins/activity-heatmap`（仿 GitHub 贡献图的每日活跃热力图，演示按设备分键的多端同步数据）。

> 信任模型与 Obsidian 相同：插件与面板运行在同一页面，能做到你授权范围内的一切。只安装可信来源的插件。
> 权限用来约束宿主 API（数据、网络、通知），不是浏览器级沙箱。

在「扩展中心 → 前端插件 → 官方精选」下载活动轨迹或番茄专注的 ZIP，再通过本地 ZIP 安装并核对权限。构建会从同版本的示例目录打包这两个插件，不自动安装或授权。新版上下文接口见[第 9 节](#9-结构化数据与工作台服务)。

## 1. 包结构

```
my-plugin/
├── manifest.json      必需
├── index.js           入口（manifest.entry），ES module，导出 activate(ctx)
├── style.css          可选（manifest.style），注入到插件的 Shadow DOM
└── assets/…           可选，用 ctx.asset('assets/x.png') 取地址
```

打包为 `.zip`：`manifest.json` 可以在压缩包根目录、`dist/`、唯一的顶层目录或其中的 `dist/`。
限制：压缩包 ≤ 20 MB，解压后 ≤ 50 MB、≤ 500 个文件；不允许绝对路径、`..`、符号链接。

## 2. manifest.json

| 字段 | 说明 |
| --- | --- |
| `manifest_version` | 固定 `1` |
| `id` | 2–48 位小写字母、数字、`-`，以字母或数字开头；不能与内置模块重名。也是页面路由（`#<id>/…`） |
| `name` / `version` / `description` / `author` / `homepage` | `version` 为 semver（`1.2.3`） |
| `min_host_version` | 需要的最低宿主版本；正式版低于它会拒绝安装，开发版只警告 |
| `entry` / `style` / `icon` | 包内相对路径；`icon` 也可以是 lucide 图标名（如 `timer`） |
| `shadow_dom` | 默认 `true`（挂载到 Shadow DOM）；`false` 时挂载到普通 DOM，`style` 注入到页面 `<head>` |
| `permissions` | 能力权限，见下表 |
| `host_permissions` | `ctx.net.fetch` / `ctx.fetch` 可访问的地址，如 `https://api.github.com/*`、`https://*.example.com/v1/*`；`<all_urls>`（或 `*://*/*`、`https://*/*`）表示「完全网络访问」，安装时会醒目提示 |
| `settings_schema` | 声明式设置：`text` / `secret` / `number`（`min`/`max`）/ `boolean` / `select`（`options`） |
| `contributes.page` | 侧边栏页面 `{ title, icon, sub }`；可省略，省略后侧边栏不出现入口，适合只提供工作台组件、右侧面板或命令的插件 |
| `contributes.widgets[]` | 工作台组件 `{ id, title, description, default_span: 3/4/6/8/12, allow_side }` |
| `contributes.right_dock` | 右侧面板 `{ title, icon, default_width: 260–480 }` |
| `contributes.note_references[]` | 笔记引用 `{ kind, label, mode: "chip" | "block" }` |

### 权限

| 权限 | 能力 |
| --- | --- |
| `storage` | 插件独立的键值存储：同步键每个值 ≤ 256 KB、共 ≤ 10 MB；`localOnly` 键每个值 ≤ 4 MB、共 ≤ 64 MB（两者分别计算） |
| `storage:secret` | 存加密保存的机密值（`{ secret: true }`） |
| `notify` | 弹出通知（进入通知中心） |
| `tasks` | 在任务托盘显示后台任务进度 |
| `activity` | 写入「最近活动」 |
| `schedule:read` / `schedule:write` | 读日程；创建日程、把插件自己的条目显示在日历上 |
| `todos:read` / `todos:write` | 读写待办 |
| `notes:read` / `notes:write` | 搜索笔记（仅元数据）；新建笔记、向笔记追加内容（加密笔记返回 423） |
| `ai:invoke` | 调用面板配置的 AI 模型 |
| `collections` | 使用结构化集合 |
| `media:main` / `media:ambient` | 控制主音轨或环境音轨 |
| `cap:<完整能力 ID>` | 请求指定的后端能力，最终可用性由宿主决定 |

用户可以随时收回单项权限；升级时新增的权限需要再次确认，已收回的权限保持收回。

## 3. 入口与生命周期

```js
/** @param {import('./dashbord-plugin-sdk').DashbordPluginContext} ctx */
export function activate(ctx) {
  ctx.registerPage(({ container, data }) => {
    container.innerHTML = '<div class="db-card">Hello</div>'
    return () => {} // 卸载时调用
  })
  return () => {} // 插件停用 / 升级 / 重新加载时调用
}
export function deactivate() {}
```

- 所有插件并行加载，单个插件抛错或 10 秒内没完成 `activate` 只影响它自己。
- 地址加 `?safe_mode=1` 打开面板时不加载任何插件，用于排查问题。
- `registerWidget` / `registerNoteReference` 只接受 manifest 里声明过的 id / kind。

## 4. 界面

- `mount({ container, ctx, theme, data })` 返回清理函数。`container` 位于插件自己的 Shadow DOM 中，面板的设计变量（`--color-ink`、`--color-primary`、`--radius-xl`、`--font-sans`…）会继承进来，跟随深浅色主题。
- 宿主预置了一组 `db-*` 样式：`db-card`、`db-btn`、`db-btn-primary`、`db-input`、`db-chip`、`db-title`、`db-muted`、`db-eyebrow`、`db-row`、`db-stack`、`db-mono`、`db-ok`/`db-warn`/`db-error`。
- 页面：占满主内容区（不带宿主的边距与最大宽度，滚动由宿主提供），边距自行设置。`ctx.setPageNav(items, activeId, onSelect)` 把插件页面的子视图放进 Dashbord 的二级侧栏和面包屑；页面切走后保持挂载（状态不丢）。初始子视图来自地址 `#<id>/<tab>`，在 `data.tab` 里；页面打开后地址再变到 `#<id>/<tab>`（前进后退、通知或 ⌘K 链接）时，宿主调用 `setPageNav` 的 `onSelect(tab)` 切换，插件切换的子视图也会写回地址。
- 工作台组件：`data = { span, inSide }`。
- 右侧面板：`data = { width, collapsed }` 是实时对象——拖宽或收起时原地更新并在 `container` 上派发 `db-data-change` 事件，不会重新挂载。一旦打开就保持挂载（收起后音乐等继续播放；manifest 里 `persistent: false` 则收起即卸载）；窗口窄于 1024px 时以悬浮抽屉展开；`ctx.setRightDockBadge({ text, pulse, tone })` 在图标上显示角标。
- 主题：`ctx.getTheme()`、`ctx.onThemeChange(cb)`；容器上也有 `data-theme` 属性。
- 图标名（`page.icon`、`setPageNav` 的 `icon`）支持：activity、bar-chart、bell、book-open、bot、calendar、clock、code、compass、file-text、gamepad、github、globe、headphones、heart、home、image、layout-grid、list、mail、music、puzzle、radio、settings、star、tag、target、terminal、timer、trending-up、wallet、zap；也可以是包内 svg/png 路径。

## 5. 数据与多标签页

- `ctx.storage.get/set/remove/keys`：`set(key, value, { secret, localOnly })`。键名 1–128 位字母、数字或 `._:-`，不能以 `__` 开头。
- `localOnly: true` 的值只留在本机，不参与多端同步（如音量、窗口尺寸、缓存、历史记录），配额也更大（见权限表）。需要多端共享的数据才用同步键，尽量保持精简。
- `ctx.storage.onChange(cb)`：其他标签页写入或多端同步拉取到变化时触发（本标签页自己的写入不触发）。
- `ctx.getSettings()`：读取 `settings_schema` 的当前值（含机密项，只有插件自己能读到明文）。
- `ctx.runAsLeader(key, fn)`：同一浏览器的多个标签页里只有一个会执行 `fn`（定时任务、到点提醒放这里），该标签页关闭后由下一个接手。`ctx.isLeaderTab()` 查询当前标签页是否为主标签页。
- `ctx.onHostEvent(type, cb)`：订阅宿主事件 `schedule.changed`、`schedule.reminder`（需 `schedule:read`）、`todos.changed`（需 `todos:read`）、`notes.changed`、`notes.published`（需 `notes:read`）。

## 6. 网络

页面里的插件和面板同源运行，直接 `fetch` 第三方地址会被浏览器的 CORS 拦截。宿主在服务端代发请求，用法与原生 `fetch` 一致：

```js
const res = await ctx.net.fetch('https://api.github.com/repos/owner/repo', { headers: { Accept: 'application/json' } })
if (!res.ok) throw new Error(`HTTP ${res.status}`)
const repo = await res.json()

// 流式读取（大文件、SSE、长轮询）：body 逐块转发，不经内存缓冲，也没有大小上限
const reader = (await ctx.net.fetch(url, { signal })).body.getReader()
```

- `ctx.net.fetch(input, init)` 返回标准 `Response`：任意 HTTP 状态码都正常返回（与原生一致，`4xx/5xx` 不抛错），`res.url` 为重定向后的最终地址；`init` 额外支持 `timeoutMs`（等待响应头的超时，默认 30 秒、最长 60 秒），响应体本身不限时长，用 `signal` 取消。
- 宿主拒绝请求时 Promise 以 `TypeError` 拒绝（同原生网络错误）：地址不在已授权的 `host_permissions` 内、目标是本机/内网地址、超时、请求体超过 32 MB。
- 只能访问 `host_permissions` 中用户授权的地址；重定向逐跳复查（最多 5 次）。申请 `<all_urls>` 即可访问任意公网地址，但本机与内网地址仍需用户单独开启「允许访问本机与局域网地址」（只对本机生效）。
- 不转发 Cookie、Origin、Referer、Host、Accept-Encoding 等头，丢弃响应中的 `Set-Cookie`；gzip 等压缩由宿主解开。直连失败时自动走面板代理。
- 旧接口 `ctx.fetch(url, { method, headers, body, bodyBase64, responseType: 'text' | 'json' | 'base64', timeoutMs })` 仍可用：返回 `{ status, headers, body, url }` 包装对象，请求体 ≤ 4 MB、响应 ≤ 10 MB、整体超时默认 30 秒（最长 60 秒）。新代码建议用 `ctx.net.fetch`。

## 7. 笔记引用

```js
ctx.registerNoteReference('session', {
  search: async (q) => [{ id: '2026-12-04', title: '今天', subtitle: '4 个番茄' }],
  renderSnapshot: async (ref) => ({ card: { title: '…', metrics: [{ label: '专注', value: '100 分钟' }], sparkline: { points: [1, 3, 2] } } }),
  mount: ({ container, data }) => { /* 插件在线时的实时视图，data = { ref, snapshot } */ },
  toMarkdown: (item) => `**${item.title}**：4 个番茄`, // 可选：「插入为 Markdown 文本」
  onChipClick: (ref) => ctx.navigate({ tab: 'stats' }),
})
```

- `mode: "block"` 的引用在笔记里保存为 `<div data-plugin-block="<id>:<kind>" data-ref="…" data-snapshot="…">`，快照（≤ 16 KB 的 JSON）在插入时、手动刷新时以及发布前更新。插件未安装或停用时编辑器与发布页都用快照渲染静态卡片：所有字段按纯文本转义，折线图只接受数字，`html` 字段经严格白名单过滤。发布为 `.md` 时卡片转成引用块摘要。
- 提供 `toMarkdown` 时，选择器里可以勾选「插入为 Markdown 文本」，插入的是普通笔记文字，不再与插件关联。
- `mode: "chip"` 的引用是行内标签 `<span data-plugin-chip="<id>:<kind>" data-ref="…">文字</span>`。
- ref 只能包含 `A-Za-z0-9._:/@+=%~-`，最长 256。

## 8. 安装与开发

- 扩展中心（侧栏「＋」→ 前端插件）支持：GitHub（优先 Release 里的 `.zip` 资源，没有时用源码包；使用面板设置里的 GitHub Token 和代理）、本地 `.zip`、开发目录。
- 开发目录模式直接从本机目录加载、不缓存，改完点「重新加载」生效；默认获得 manifest 声明的全部权限，不参与多端同步。
- 多端同步（同步设置中的「前端插件」模块）同步已安装插件、启用状态、权限和插件数据；其他设备显示「待下载」，点「下载到本机」从 GitHub 获取同版本安装包（本地 zip 安装的插件需要在每台设备上分别上传）。
- 生成类型声明：`make plugin-sdk`（运行 `scripts/gen-plugin-sdk.sh`）。
- 端到端检查：`make e2e-plugins`（`scripts/e2e-plugins.mjs`，两个同步实例 + 无头 Chrome，44 项，按方案章节标注）。
- 方案追溯：`make plan-check`（每条方案要求 → 通过的测试）；`make plan-check-e2e` 同时跑浏览器套件。

## 9. 结构化数据与工作台服务

运行时入口是命名导出 `activate(ctx)`。以下方法以 [DashbordPluginContext 类型定义](../sdk/dashbord-plugin-sdk.d.ts) 为准。前端插件使用 `manifest_version: 1`，权限放入 `permissions`。给新安装的用户说明每个权限的用途，提供权限撤销和依赖模块停用时的处理方式。

| 接口 | 用法与边界 |
| --- | --- |
| `ctx.db` | `ctx.db.collection("cards")` 返回插件自己的集合。使用 `get`、`put`、`patch`、`delete` 和 `query`，通过 `onChange` 监听本地或同步写入。独立字段更新用 `patch`，避免整条覆盖其他设备的编辑。 |
| `ctx.blobs` | `put(data, { mime, sync })` 返回含 `sha256` 的元信息。将摘要保存到集合记录，用 `url(sha256)` 渲染或 `get(sha256)` 读取。可用 `has` 检查可用性。`delete` 清除本机副本。 |
| `ctx.capabilities` | 先用 `isAvailable(id)` 判断提供方状态，再用 `call(id, input)` 调用。后端能力需有对应的 `cap:` 权限。运行时仍可能拒绝，不能调用 `compiled_only` 的笔记正文读取能力。提供自身能力时先声明 `provides.capabilities`，再用 `provide` 注册。 |
| `ctx.slots` | `contributeAction` 和 `contributeCard` 的 `id`、`target` 必须与清单 `contributes.slots` 对应。卸载时调用返回的清理函数。 |
| `ctx.media` | `playMain(track)`、`playAmbient(track)`、`playSfx(preset)` 分别对应主音轨、环境音、短提示音。播放状态属于本机。 |
| `ctx.ui` | `confirm` 返回确认结果，`openDrawer` 返回关闭函数，`toast` 显示提示。跨模块跳转使用 `ctx.navigate({ module, tab, ref })`。 |

### 数据与恢复

1. 以稳定业务 ID 标识同一条记录。用 `idxStr1`、`idxNum1`、`searchText` 等参数建立查询依据。跨模块关联保存弱引用，目标尚未同步或已删除时允许保留 ID。
2. 便携记录通过集合服务交给同步引擎。只在本机有效的数据用 `put` 的 `localOnly: true` 排除。敏感字段放入 `secrets`，遵循凭据同步开关。不要将凭据写入正文、索引、日志或搜索文本。
3. 需要跨端读取的附件显式指定 `sync: true` 并验证 Blob 通道可用。恢复演练应同时验证记录、附件和关联目标。仅保存摘要无法恢复未上传的原文件。
