# 工作台改造方案

> 状态：已确认 · 2026-11-30

## 1. 背景与目标

dashbord 已从「无 Agent 部署面板」演变为本机工作台：远程部署、本机服务，加上通过本地 API 接入的 proxyd、Tailscale，以后还会接入更多工具。现在的组织方式仍然是「多个独立应用 + 下拉切换」，主要有这些问题：

- 没有全局视图，要逐个模块查看状态；
- 模块藏在下拉菜单里，每次只能看到一个；
- 状态靠各模块各自轮询，事件总线（`internal/events`）的信息只能在「联动记录」里查看；
- 后台任务（构建 / 部署 / 初始化 / 安装）的进度只在发起它的模块里可见；
- 外部工具「停用」的含义不清楚，用户容易误以为工具已经停止。

**目标**

1. 新增工作台首页：一屏看到所有模块的健康状况、告警、运行中的任务和最近活动。
2. 新的外壳：所有模块平铺在一级导航里，加上全局顶栏（搜索、任务托盘、通知中心）。
3. 一条全局实时通道，由外壳统一接收状态和事件，减少各模块分散轮询。
4. 明确外部工具的「接入状态」和「运行状态」是两件事，并让停用时的交互与此一致。

**不做的事**

- 不合并外部工具的进程，不改变方案 B（工具独立运行，dashbord 只通过本地 API 接入）。
- 不重写各模块内部的页面，业务页面原样保留，只替换外壳和导航。
- 实体关联（同一台机器跨模块识别）放到后续阶段，本次只预留接口。

## 2. 核心语义：接入状态 × 运行状态

| 维度 | 取值 | 来源 |
|---|---|---|
| 接入状态 | `enabled` / `disabled` | `connector.Manager`（用户是否启用） |
| 连接健康 | `ok` / `error` / `unknown` | 现有的 30 秒健康检测（仅在已接入时检测） |
| 运行状态 | `running` / `stopped` / `failed` / `not_installed` / `unknown` | 通过 `Spec.Services` 中声明的服务向本机服务模块查询（**不要求已纳管**） |

规则：

- **停用接入永远不影响工具进程**，dashbord 重启或崩溃也不影响。
- 停止或启动工具只能通过本机服务能力执行，连接器本身不直接管理进程。
- 已接入的工具在界面上始终同时展示两个维度，例如「已接入 · 服务已停止」。
- 未接入的工具不出现在侧边栏和首页，只在「外部工具」设置中列出，并在那里显示运行状态（例如「未接入 · 仍在运行」）。

## 3. 后端改造

### 3.1 模块摘要契约（`internal/module`）

```go
type Tone string // ok | warn | error | info | muted

type Metric struct {
    Key, Label, Value, Unit string
    Tone Tone
}

type Link struct { Module, Tab, Ref string } // 前端据此跳转到 #module/tab?ref=

type Alert struct {
    ID       string // 稳定 ID，用于去重和已读状态
    Severity Tone   // warn | error
    Title    string
    Detail   string
    Link     *Link
}

type Summary struct {
    ModuleID  string
    State     Tone      // 模块整体状态
    Headline  string    // 一句话，例如「3 台机器 · 1 个实例已停止」
    Metrics   []Metric  // 首页卡片上展示，最多 4 个
    Alerts    []Alert
    UpdatedAt time.Time
}

// 可选接口；未实现的模块在首页只显示名称和入口。
type Summarizer interface {
    Summary(ctx context.Context) (Summary, error)
}
```

- 连接器在 `connector.Integration` 上实现同名的可选接口，由 `Manager` 汇总；未接入的工具不调用 `Summary`，只返回接入状态和运行状态。
- 各模块的实现直接复用现有的概览数据：
  - deploy：`handleOverview` 中的机器数、已停止实例、运行中的任务数；
  - local：异常服务数、主机 CPU、内存、磁盘；
  - proxyd：代理模式、当前出口、实时速率、订阅错误；
  - tailscale：`backend_state`、在线节点数、出口节点、是否需要登录。

### 3.2 聚合接口

`GET /api/workspace/summary` → `{ summaries: Summary[], connectors: ConnectorState[] }`

- 各模块**并发**调用，每个模块 3 秒超时。超时或出错的模块返回 `state=unknown` 和错误信息，不影响其他模块。
- 结果缓存 5 秒，避免多个标签页同时打开时重复探测。
- `ConnectorState = { id, title, enabled, health, runtime, services[] }`，覆盖第 2 节的三个维度。

### 3.3 运行状态查询（`internal/modules/localsvc`）

- 新增 `StatusOfRef(ctx, ServiceRef) RuntimeState`：已纳管的服务直接读采样快照；未纳管的服务调用对应 provider 做只读探测（systemd 用 `systemctl show`，launchd 用 `launchctl print`），不需要 sudo。
- 通过函数注入给 `connector.Manager`（`SetRuntimeProbe`），两个包之间不直接依赖。

### 3.4 按声明控制服务

停用时提供「同时停止服务」，而该服务可能并未纳管，因此新增：

`POST /api/connectors/{id}/service` `{ ref, action: start|stop|restart }`

- **只允许**操作该连接器 `Spec.Services` 中声明过的 ref，不接受任意 unit 名称，以免变成任意 systemctl 的入口。
- 实际执行复用 localsvc 的 provider 和 sudo 机制；需要提权但没有凭据时，返回明确提示。
- 每次执行都发布事件 `connector.service`，记入联动和活动日志。

### 3.5 全局事件流

`GET /api/events/stream`（SSE）

- 鉴权：沿用 `apiAuthMiddleware` 和 Origin 校验；`EventSource` 在同源请求中会自动携带会话 cookie。
- `events.Bus` 新增：
  - `Tap(func(Event))`：旁路监听所有事件，供事件流使用；
  - 投递结果回调：每条联动投递记录也推送出去；
  - 用 `activity.seq` 作为事件 ID，支持 `Last-Event-ID` 断线续传（见 3.6）；如果要补发的记录已经被清理，就让前端全量刷新摘要。
- 新增的事件类型：

| 类型 | 发布方 | 用途 |
|---|---|---|
| `task.started` / `task.progress` / `task.finished` | DeployManager、InitManager、构建、连接器安装 | 任务托盘 |
| `local.service.state` | localsvc 采样循环（只在状态**变化**时发布） | 首页、通知 |
| `connector.status`（已有） | connector.Manager | 侧边栏状态点、首页 |
| `connector.service` | 3.4 | 活动日志 |
| `link.delivery` | Bus 投递回调 | 活动日志（替代单独查看联动记录） |
| `summary.invalidate` | 任何模块 | 通知前端重新拉取 `/api/workspace/summary` |

- `task.progress` 限流：每个任务每秒最多推送 1 条，只带阶段和百分比，**不带日志**。日志仍走现有的各任务 WebSocket。
- 心跳：每 25 秒发送一次注释行，防止被代理断开连接。

### 3.6 活动与通知存储（SQLite）

数据库沿用现有的 `~/.dashbord/dashbord.db`（`modernc.org/sqlite`），在 `store.migrate()` 中新增表：

```sql
CREATE TABLE IF NOT EXISTS activity (
  seq        INTEGER PRIMARY KEY AUTOINCREMENT, -- 同时作为 SSE 事件 ID
  at         DATETIME NOT NULL,
  type       TEXT NOT NULL,      -- task.finished / local.service.state / link.delivery ...
  module     TEXT NOT NULL,
  severity   TEXT NOT NULL,      -- info | ok | warn | error
  title      TEXT NOT NULL,
  detail     TEXT NOT NULL DEFAULT '',
  link       TEXT NOT NULL DEFAULT '', -- JSON 格式的 Link
  read_at    DATETIME            -- NULL 表示未读
);
CREATE INDEX IF NOT EXISTS idx_activity_at ON activity(at);
```

- **哪些事件写入数据库**：值得回看的事件，包括任务结束、服务状态变化、连接器状态变化、联动投递结果、服务启停操作。`task.started` 和 `task.progress` 这类过程性事件只推送，不写入数据库。
- **SSE 续传**：直接用 `seq` 作为事件 ID，按 `Last-Event-ID` 从数据库补发，不再需要内存环形缓冲。只推送不写库的过程性事件不支持续传，前端重连后会重新拉取任务列表。
- **已读状态**存在数据库里（`read_at`），多个浏览器或标签页之间保持一致。
- **保留策略**：保留 30 天，最多 5000 条，取先到者。启动时和之后每小时清理一次。
- **接口**：
  - `GET /api/activity?before=<seq>&limit=50&module=&severity=`：分页查询；
  - `GET /api/activity/unread-count`；
  - `POST /api/activity/read`，参数为 `{ upto: seq }` 或 `{ ids: [] }`；
  - `DELETE /api/activity`：清空。
- **脱敏**：写入前就做好脱敏，`detail` 中不能出现凭据（例如 `NodeDeployed.ShareLink`），与现有 `json:"-"` 的约定一致。

## 4. 前端改造

### 4.1 外壳布局

```
┌────────────┬──────────────────────────────────────────────────┐
│ ◧ Dashbord │ 远程部署 / 机器管理           ⌘K  ⟳2  🔔3  ⚙ 🔒 │ ← 顶栏
│            ├──────────────────────────────────────────────────┤
│ ⌂ 工作台    │                                                  │
│ ▾ 远程部署  │                                                  │
│    概览     │              模块页面（原样保留）                  │
│    机器     │                                                  │
│    …       │                                                  │
│ ▸ 本机服务 ●│                                                  │
│ ▸ proxyd  ●│                                                  │
│ ▸ Tailscale│                                                  │
│ ＋ 接入工具 │                                                  │
└────────────┴──────────────────────────────────────────────────┘
```

- **侧边栏**：一级列出 工作台 / 内置模块 / 已接入的连接器，当前模块展开显示二级页面；其他模块折叠，只显示状态点和告警数。收起时变成图标栏，悬停时弹出二级菜单。
- **顶栏**：面包屑、⌘K、任务托盘、通知中心、面板设置和锁屏（从侧边栏底部移过来）。
- 模块继续采用「首次访问时挂载，之后保持挂载」的方式，切换模块不丢失状态。
- 接口改造：各模块现在调用 `ShellLayout({actions, nav, sidebarExtra, footer})`，改为向外壳**注册**：

```ts
useRegisterModuleNav(moduleId, { items: NavItem[], active, onSelect, actions? })
```

  外壳统一渲染；`sidebarExtra`（例如初始化任务指示）去掉，改由任务托盘显示。
- 路由：新增 `#home`，作为默认首页；旧的 hash 继续兼容。

### 4.2 工作台首页（`web/src/workbench/`）

自上而下：

1. **告警条**：汇总所有模块的 `alerts`，按严重程度排序，点击跳到对应位置；没有告警时显示一行「一切正常」。
2. **模块卡片网格**：每个模块一张卡片，包含状态、标题行和最多 4 个指标，点击进入模块。外部工具卡片额外显示「接入 · 运行」两个维度。**未接入的工具不出现在首页**，启用后自动加入。
3. **运行中的任务**：与任务托盘使用同一份数据。
4. **最近活动**：读取 `activity` 表，显示最新的 10 条，并提供「查看全部」打开通知中心。

**卡片排序与隐藏**

- 点击「编辑布局」进入编辑模式，卡片可以拖拽排序，也可以隐藏；隐藏的卡片收在底部的「已隐藏」区域，可以恢复。退出编辑模式后自动保存。不引入拖拽库，用原生 HTML5 拖放实现；同时提供键盘操作（选中后用 ↑ ↓ 移动）。
- 布局存在 SQLite 中（`app_settings` 表新增 `workbench_layout` 键，值为 JSON：`{ order: string[], hidden: string[] }`），通过 `GET/PUT /api/workspace/layout` 读写，换浏览器也保持一致。
- 合并规则：
  - 新启用的工具不在 `order` 中，追加到末尾；
  - 停用的工具不显示，但**保留它在 `order` 中的位置**，再次启用时回到原来的位置；
  - `order` 中已经不存在的模块 ID 在读取时忽略。

### 4.3 实时数据层（`web/src/shell/live.ts`）

- 外壳只维护**一个** `EventSource`，断线后指数退避重连，并带上 `Last-Event-ID`。
- 提供 `useLiveEvent(type, handler)`、`useWorkspaceSummary()`、`useTasks()`、`useActivity()` 等 hook。
- 收到 `summary.invalidate` 或 `connector.status` 后，防抖 500ms 再重新拉取摘要。
- `/api/modules` 的 30 秒轮询改为 SSE 驱动，并以 120 秒轮询作为兜底。
- 各模块内部已有的轮询**这次先不改**，以后按需改为订阅事件。

### 4.4 任务托盘与通知中心

- **任务托盘**：顶栏图标显示运行中的任务数，弹层列出任务的名称、模块、阶段和进度；点击打开现有的任务日志视图（`InitTaskStream`、`DeployModal` 等）。任务结束后保留 10 分钟。
- **通知中心**：显示活动流和未读数，可以按模块筛选；`error` 类事件同时弹出 toast。

### 4.5 停用的交互

在 `ConnectorsModal` 中点击「停用」时：

```
停用 proxyd 接入？
面板将不再显示和控制 proxyd，proxyd 本身会继续运行。
当前：proxyd.service 运行中

☐ 同时停止 proxyd.service
  ⚠ proxyd 开启了 TUN / 系统代理，停止后本机网络可能中断   ← 仅在可以确认时显示

                                   [取消] [停用]
```

- 默认不勾选；只有声明了服务且服务正在运行时，才显示这个选项。
- 启用一个服务已停止的工具时，相应地提示「启动 proxyd.service」。
- 连接器列表和首页卡片都改为显示两个维度的状态标签。

## 5. 设计规范

- 重写 `DESIGN.md`，从「营销站分析」改为「工作台规范」：信息密度、状态色（ok / warn / error / info / muted）、卡片、指标块、表格、侧边栏和顶栏、空状态与降级状态。
- 引入语义化的 token 类名（`bg-canvas`、`bg-surface`、`text-ink`、`text-muted`、`border-hairline`、`tone-*`）。**这次新写的外壳和首页只用语义类名**；旧页面里约 1000 处 `slate-*` 先保留现在的反转映射，以后改到哪个文件就迁移哪个，等全部迁移完再删除映射。
- 更新 README 中的定位描述和模块说明，并写明外部工具停用的语义。

## 6. 实施顺序

在 `feat/workbench` 分支上按以下顺序提交，每一步都可以单独运行和验证：

| 步骤 | 内容 | 验证 |
|---|---|---|
| 1 | 后端契约：`Summarizer`、`/api/workspace/summary`、`StatusOfRef`、各模块的摘要实现、布局接口 | Go 单测：超时降级、未接入连接器不调用、运行状态探测（fake runner）、布局合并规则 |
| 2 | 事件流：Bus Tap、`activity` 表与保留策略、活动接口、SSE、任务和服务状态事件 | Go 单测：续传、清理、已读、脱敏、限流、鉴权；用 curl 手动订阅 |
| 3 | 按声明控制服务的接口 | 单测：未声明的 ref 被拒绝、需要提权时的提示 |
| 4 | 前端外壳：新布局、导航注册、顶栏、`live.ts` | `tsc` 和构建；四个模块的页面全部可以正常进入 |
| 5 | 工作台首页、任务托盘、通知中心 | 实际运行：触发部署或初始化任务，在首页和托盘看到进度；停止一个本机服务后收到通知 |
| 6 | 停用和启用的交互，双维度状态展示 | 实际运行：停用 proxyd，确认它仍在运行；勾选停止后服务确实停止 |
| 7 | DESIGN.md、README | 人工评审 |

## 7. 风险与对策

- **探测拖慢首页**：并发调用加超时加缓存；首页先显示骨架，收到摘要后再逐个填充。
- **SSE 推送过多**：只推送状态变化，进度限流，日志不走 SSE。
- **误停网络工具**：停止服务默认不勾选，有 TUN 风险时明确提示；接口只允许操作声明过的服务。
- **外壳改动波及所有模块**：模块页面不动，只改导航的注册方式；每个模块迁移后单独验证。

## 8. 已确认的决定（2026-11-30）

1. 活动和通知需要持久化，存入 SQLite（3.6）。项目中需要数据库的地方，统一使用 SQLite。
2. 首页卡片支持拖拽排序和隐藏，布局存入 SQLite（4.2）。
3. 未接入的工具不在首页和侧边栏显示，启用之后才显示（第 2 节、4.2）。

## 9. 后续阶段（不在本次范围内）

- **实体关联**：按 IP、主机名、Tailscale 地址识别同一台机器，在机器详情中汇总 Tailscale 状态、自建节点和部署实例；⌘K 按实体给出结果。为此预留：`Alert.Link.Ref` 和 `Summary` 中的实体引用字段。
- 各模块内部的轮询逐步改为订阅事件。
- 旧页面全部迁移到语义化 token。

## 10. 实施记录（2026-11-30）

七个步骤已在 `feat/workbench` 分支完成。与方案不同的地方：

- **页面导航**（4.1）：没有改成向外壳注册（`useRegisterModuleNav`），各模块仍通过 `ShellLayout` 的属性传入导航，外壳内部改为新布局。效果相同，四个模块的代码几乎不用改。
- **侧边栏收起时**，悬停在未打开的模块上不会弹出页面菜单（模块的页面列表只在它打开时存在），点击图标直接进入模块。
- **布局合并**（4.2）：停用后重新启用的工具，回到它在 `order` 中前一个模块之后的位置。
- **启用时「同时启动」默认勾选**（4.5）：启动没有风险，且不启动的话接入后的连接检测会失败；「同时停止」仍默认不勾选。
- **停止风险提示**：新增可选接口 `StopRisker` 和 `GET /api/connectors/{id}/runtime`。proxyd 在开启 TUN / 系统代理时提示可能断网，Tailscale 在已连接时提示会断开 tailnet；查询超过 3 秒或失败时不显示提示，不阻塞确认框。
