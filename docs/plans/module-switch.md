# 功能模块开关与侧栏分组 · 设计方案

> 状态：✅ 已完成（2026-12-07）。原讨论稿 2026-12-04。
> 关联：[热点雷达](hot.md)、[学习](practice.md)、[源码](source-reading.md)、[开发](devtools.md)。总体顺序见 [路线图](roadmap.md)。

## 1. 背景与目标

现状三类模块中只有两类可停用：

| 类型 | 例子 | 现状 |
|---|---|---|
| 接入（connector） | proxyd、组网 | ✅ `connector.Manager` 管理启用状态，停用后侧栏隐藏 |
| 前端插件 | 番茄钟、活动轨迹 | ✅ 扩展中心启用 / 停用 |
| **内置模块** | 项目、日程、笔记、阅读、行情 | ❌ 前端写死（`shell/Layout.tsx` 的 `BUILTIN_META`、`shell/hash.ts`、`App.tsx`），后端在 `cmd/dashbord/main.go` 无条件 `Start()` |

即将新增「热点」「学习」「源码」「开发」等模块，侧栏会继续变长。目标：

1. 内置模块可以按设备独立启用 / 停用；
2. 停用即「隐藏 + 停止后台任务 + 保留数据」；
3. 侧栏按「工作 / 效率 / 信息 / 学习 / 扩展」分组；
4. 新模块从第一天起就接入开关。

**非目标**：不改动接入（connector）和插件已有的启停机制与语义；不做「卸载模块并删除数据」。

## 2. 已确认的决策

| 问题 | 决策 |
|---|---|
| 开关状态是否多端同步 | **不同步**，每台设备独立 |
| 哪些模块可以关 | 只有 **工作台** 和 **设置** 始终开启，其余内置模块都能关 |
| 侧栏分组 | 工作 / 效率 / 信息 / 学习（另加「扩展」放插件页面） |
| 新模块默认状态 | 热点、学习、源码、开发默认 **停用**，在「设置 › 功能模块」里打开 |

## 3. 模块清单与分组

| 分组 | 模块 ID | 名称 | 可关闭 | 默认 | 停用时停止的后台任务 |
|---|---|---|---|---|---|
| — | `home` | 工作台 | ❌ | 开 | — |
| 工作 | `projects` | 项目（含部署、机器、本机） | ✅ | 开 | 项目仓库扫描、部署巡检 |
| 工作 | connector：`proxyd`、`tailscale` | proxyd、组网 | 沿用接入开关 | — | 沿用现有语义 |
| 工作 | `devtools` | 开发（HTTP 调试、GitHub 动态） | ✅ | **关** | GitHub 动态轮询 |
| 效率 | `schedule` | 日程 | ✅ | 开 | 到点提醒循环 |
| 效率 | `notes` | 笔记 | ✅ | 开 | （无常驻任务） |
| 信息 | `rss` | 阅读 | ✅ | 开 | 订阅抓取、清理 |
| 信息 | `market` | 行情 | ✅ | 开 | 行情轮询、价格预警 |
| 信息 | `hot` | 热点 | ✅ | **关** | 热榜采样 |
| 学习 | `practice` | 学习（刷题、知识卡片、模拟面试） | ✅ | **关** | （无常驻任务） |
| 学习 | `codelab` | 源码 | ✅ | **关** | 仓库静态分析任务 |
| 扩展 | 插件页面 | — | 沿用扩展中心 | — | — |

始终运行、不在开关列表中：AI 服务、同步引擎、活动流、插件宿主、`localsvc`、`deploy` 的机器数据接口（被组网 / frp 引用）。 每周回顾属于工作台功能，不单独开关，在它自己的设置里关闭自动生成。警示（[warnings.md](warnings.md)）同样属于工作台能力，始终可用。

## 4. 停用语义

与「停用接入」保持一致：**停用只是脱离，不删除任何东西**。

1. **界面**：隐藏侧栏入口、工作台组件、命令面板条目、日历上的外部条目、通知中心的模块筛选项。
2. **后台**：调用模块的 `Stop()`，停止抓取 / 轮询 / 提醒；重新启用时 `Start()`。
3. **接口**：模块自有路由返回 `409 {"error":"module_disabled","module":"rss"}`。
4. **数据**：完整保留；重新启用后一切照旧。
5. **同步**：与功能开关互不影响。同步引擎仍按「同步设置」里的模块开关收发数据，即使本机停用了阅读，远端的订阅变更也会合入本机数据库，重新启用时就是最新的。
6. **直接访问**：通过地址栏 / 通知链接 / `HostLink` 进入已停用模块时，显示占位页「该模块已在本机停用」+「启用」按钮，而不是空白或报错。

### 4.1 模块间依赖

| 被停用 | 受影响的地方 | 处理 |
|---|---|---|
| 笔记 | 阅读 / 行情 / 热点 / 学习 / 源码的「存为笔记」、每周回顾的周报、编辑器的引用、插件 `notes:*` 权限 | 按钮隐藏；后端 `NoteSink` 返回 `ErrModuleDisabled`；插件宿主接口返回 409 |
| 日程 | 项目 / 行情 / 插件的日历条目、热点「加入待办」、插件 `schedule:*` `todos:*` | 入口隐藏；外部来源不再参与提醒 |
| 项目 | 组网 / frp 里的机器链接（`HostLink`）、部署巡检通知 | 机器数据接口保留；链接跳转到占位页；停用时弹窗提示 |
| 行情 / 项目 / 插件 | 日程里来自它们的日历条目 | `schedule.Sources` 按开关过滤 |
| 学习 | 笔记 / 阅读 / 热点 / 视频 / 源码里的「生成卡片」「存为卡片」 | 入口隐藏 |
| 阅读 | 视频笔记（属于阅读的一部分） | 随阅读一起停用 |
| 任意模块 | 每周回顾 | 停用的模块不参与统计 |
| 笔记 | 笔记中的警示块与 `/警示` 命令 | 入口随笔记隐藏；警示本身照常显示在首页 |
| 部署 / 项目 / 行情 | 绑定了 `deploy`、`git_push`、`host_danger`、`market_open` 场景的警示 | 场景在编辑表单中变灰，警示照常显示在首页 |
| 项目 | 源码模块的「从项目导入」；开发模块不受影响（GitHub 客户端已抽成共享包） | 导入入口隐藏，已导入的仓库照常使用 |

停用对话框列出「会受影响的功能」，确认后生效；不级联停用其他模块。

## 5. 后端设计

### 5.1 功能注册表 `internal/features`

```go
type Feature struct {
    ID, Title, Group, Desc string
    Locked         bool     // home：不可关闭
    DefaultEnabled bool
    Affects        []string // 停用时提示受影响的功能（仅文案）
}

type Registry struct { /* features、当前状态、生命周期钩子 */ }

func (r *Registry) Enabled(id string) bool
func (r *Registry) Set(id string, on bool) error        // 持久化 → Start/Stop → 发事件
func (r *Registry) Bind(id string, lc module.Lifecycle)  // 关联模块的启停
func (r *Registry) Gate(id string) func(http.Handler) http.Handler
```

- `internal/module` 新增可选接口：

  ```go
  // Lifecycle is implemented by modules with background work that can be paused and resumed.
  type Lifecycle interface { Start(); Stop() }
  ```

  要求 `Start` / `Stop` **幂等且可重复调用**。阅读的 `Start/Close` 已经是可重启的（每次新建 `stop/done` 通道），其他模块逐个核对改造：

  | 模块 | 现有后台 | 改造 |
  |---|---|---|
  | rss | 抓取循环 | 把 `Close` 拆成 `Stop`（可重启）+ `Close`（进程退出） |
  | market | 轮询、预警 | 同上 |
  | schedule | 提醒循环 | 同上 |
  | projects | 仓库扫描 | 同上 |
  | deploy | 巡检 | 只停巡检，保留机器接口 |
  | notes | 无常驻 | 只做路由拦截 |

- 启动流程：`main.go` 照常构造所有模块，但只对已启用的调用 `Start()`。

### 5.2 持久化（本机独占，不同步）

- `app_settings` 新键 **`features_local`**：`{"rss": true, "hot": false, ...}`。只存用户显式设置过的值，缺失时使用 `DefaultEnabled`，因此以后新增模块也有确定的默认值。
- **同步归属：明确排除**（AGENTS.md 1.1-3，用户决定按设备独立）。在以下三处注明排除原因：
  - `internal/features` 包注释；
  - `PreferencesAdapter` 的类型注释（machine-local 清单）；
  - `SyncSettingsPanel.tsx` 中 `preferences` 的 `MODULE_META` 排除说明，补一句「功能模块开关（按设备独立）」。
- 不进入模块快照与整机备份（备份恢复到新设备时使用默认值）。

### 5.3 路由拦截

`internal/core` 挂载模块时，对可关闭模块包一层分组中间件：

```go
r.Group(func(r chi.Router) {
    r.Use(features.Gate(m.ID()))
    m.Mount(r)
})
```

- 例外：`deploy` 的机器读接口、各模块被同步引擎调用的内部方法（不走 HTTP）不受拦截。
- 插件宿主接口会转发到内置路由（`APIHandlerAware`），所以天然继承拦截，插件收到 409。

### 5.4 接口与事件

| 接口 | 说明 |
|---|---|
| `GET /api/features` | `[{id, title, group, desc, enabled, locked, default_enabled, affects}]` |
| `PUT /api/features/{id}` | `{enabled: bool}`；`locked` 模块返回 400 |

- 新事件 `features.changed`（`events.TypeFeaturesChanged`），本机所有标签页通过 SSE 刷新外壳。
- `GET /api/modules` 的内置模块 `Enabled` 字段改为读取注册表，前端旧逻辑自然兼容。

### 5.5 其他后端联动

- `workspace`：`Summary` 聚合时跳过停用模块；布局保留其位置（沿用 `TestMergeKeepsDisabledToolPosition` 对停用接入的处理）。
- `schedule.Sources`：每个外部来源带上所属模块 ID，查询和提醒时过滤停用来源。
- `activity`：历史记录保留；停用模块不再产生新事件（后台已停），通知中心照常显示历史。

## 6. 前端设计

### 6.1 数据源

- 新增 `FeaturesProvider` / `useFeatures()`：加载 `/api/features`，监听 SSE `features.changed`。
- 模块元数据集中到一个注册表 `shell/builtinModules.ts`（`id、label、sub、icon、group、widgets[]`），替换 `Layout.tsx` 的 `BUILTIN_META`、`hash.ts` 的 `BUILTIN_MODULES` 和 `App.tsx` 里的硬编码列表。

### 6.2 侧栏分组

- 分组顺序固定：工作 → 效率 → 信息 → 学习 → 扩展；导航项类型里已有的 `section` 字段用于显示组标题。
- 接入（proxyd、组网）归「工作」组，插件页面归「扩展」组。
- 拖拽排序只在组内进行；保存格式仍是现有的扁平列表（`sidebar_order`），渲染时先按组、再按保存的顺序排列，与已有数据兼容。
- 分组为空（全部停用）时不显示组标题。

### 6.3 设置 › 功能模块

```
功能模块                            这些开关只影响本机
───────────────────────────────────────────────
工作   项目   代码仓库、部署实例、机器与本机服务      [●]
       开发   HTTP 调试与 GitHub 动态          新     [ ]
效率   日程   GTD 待办、日程与到点提醒               [●]
       笔记   Markdown 笔记本                       [●]
信息   阅读   RSS 订阅与乔木精选                     [●]
       行情   A 股与加密货币行情                     [●]
       热点   多平台热榜、趋势与 AI 解读       新     [ ]
学习   学习   刷题、知识卡片、复习与模拟面试    新     [ ]
       源码   开源项目源码导读                 新     [ ]
───────────────────────────────────────────────
接入的外部工具在「接入」中管理 · 插件在「扩展中心」中管理
```

- 停用确认框：说明「数据保留、可随时重新启用」，并列出 `affects`。
- 启用后，若该模块有工作台组件，提示「已添加到工作台」。

### 6.4 其他前端联动

- 工作台组件按所属模块过滤（布局中仍保留位置）。
- 命令面板（`CommandPalette.tsx`）过滤停用模块的条目。
- 各模块里跨模块的按钮（存为笔记、加入待办……）通过 `useFeatures().enabled('notes')` 判断是否显示。
- 停用模块的占位页 `ModuleDisabled`。

## 7. 测试

- **Go**：
  - 注册表的默认值与持久化；`locked` 模块不能关；
  - 路由拦截返回 409，例外路由不受影响；
  - 各模块 `Start → Stop → Start` 可重复，无 goroutine 泄漏；
  - `schedule.Sources` 过滤；`workspace` 跳过停用模块的 Summary；
  - 同步：`features_local` 不出现在 `preferences` 导出中，二次同步 0 字节。
- **前端 / e2e**：停用阅读后侧栏、工作台组件、命令面板都消失；直接访问 `#rss` 显示占位页；重新启用后恢复。

## 8. 实施步骤

1. 后端：`internal/features` 注册表、`features_local` 持久化、接口与事件、路由拦截。
2. 后端：各模块 `Lifecycle` 改造，`main.go` 按开关启动；`schedule` / `workspace` 联动。
3. 前端：模块注册表与 `useFeatures`，侧栏分组，占位页。
4. 前端：设置 › 功能模块页面，工作台组件、命令面板和跨模块按钮的过滤。
5. 测试与文档（同步面板说明）。
