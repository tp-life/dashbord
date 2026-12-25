# Dashbord 旗舰版收敛到 `workbench.App` 主框架架构方案（`workbench v0.2`）

> 前置完成：`docs/plans/kernel-convergence.md`（S1–S6 已完成，独立内核仓 `github.com/tp-life/workbench v0.1.0` 已拆仓，外层 A+B 薄包装与 `internal/store` 兼容层已清理）。
> 目标：把 `github.com/tp-life/workbench` 从「被旗舰调用的底层工具库」升级为**旗舰版与所有衍生应用的唯一宿主粘合剂**，同时将**插件能力、统一设置能力、全局 AI 能力**确立为主框架一等平台能力。

---

## 0. 审阅修订（2026-12-22，执行时以本节为准）

1. **Anthropic 走官方 SDK 子模块（由 a 改为 b）**：按 Claude API 约定（有官方 SDK 时不得改写为裸 HTTP），内核 `workbench/ai` 仅含标准库实现（OpenAI 兼容流式、ASR、TTS、设置模型与校验 `PrepareSave`/`PrepareSync`、SSE 辅助、`/api/ai/*` 路由），并提供 `Provider` 扩展点（`Service.Providers`）；Anthropic 实现原样搬入独立 Go 模块 `github.com/tp-life/workbench/ai/anthropic`（`anthropic.Register(svc)`；保留 effort、官方端点 server-side fallback beta、refusal 处理与中文错误映射），内核核心 `go.mod` 不引入 SDK，`check-kernel-boundary` 已禁止核心包导入 `anthropic-sdk-go`。代理报错改为通用“本机代理”措辞。M6 发版时需同时打 `ai/anthropic/v0.2.0` 子模块 tag，并在旗舰 `go.mod` 加 `require github.com/tp-life/workbench/ai/anthropic`；开发态仓外 go.work 需 `use ../workbench/ai/anthropic`。
2. **`module_settings` 为新增同步项**（旗舰 `preferences` 目前未同步 `module_settings_json`）：决定纳入 `preferences`，`module_settings_secrets` 受 `IncludeCredentials` 门控、关闭时保留本机已有密钥。
3. **开发态多仓联调不改仓库文件**：Go 侧用仓外 `go.work`（`GOWORK=<scratch>/go.work`，`use` 旗舰、19 个 `modules/*` 与 `../workbench`），不在各 `go.mod` 加 `replace`；前端联调时临时将 `@workbench/*` 指向 `../workbench/packages/*` 本地构建产物，提交前恢复为 release tarball。
4. **零业务字面量补正**：`/api/plugin-host/v1/{id}/notes/*` 兼容路由由旗舰挂载并转发 Broker，内核不出现 `notes`；`ExternalScheduleItems` 改为通用 `ExternalItems(kind, from, to)`（表名 `plugin_schedule_items` 保持不变以守住 v27 指纹）；`/sdk/dashbord-embed-sdk.js` 改由 Brand 派生路径，旗舰保留旧路径别名。
5. **`PrefEntitySpec` 增加 `EntityType` 与 `Order`**：现 `preferences` 导出三类实体（`ssh_key` → `git_account` → `pref`，存在引用顺序），迁移后 payload 与 `CanonicalHash` 必须逐字节一致。
6. **批次依赖前移**：每个批次自带其所需的 `App` 扩展点（M3 带 `WithAPIMiddleware`/`WithFeatureGate`，M4 带 `DynamicBlocks`）；M6 之前旗舰未运行在 `App` 上，直接构造内核服务（如 `ai.New(...)`），M5 只剩 workspace 与剩余扩展点。
7. **边界门禁在内核仓**：业务词扫描与 250 KiB 包体门禁在 `workbench/scripts/check-kernel-boundary.mjs`；新增内核包须加入扫描，禁用词表补充 `notes`/`schedule`/`rss` 等业务标识符；旗舰仓同名脚本只校验 `modules/*` 隔离。
8. **其余**：`trending`/`weekly` 落在旗舰 `internal/`；M0 替换 `internal/webui` 前须核对内核 `webui.Handler` 的预压缩 gzip 与缓存头行为；`make e2e-plugins` 需本机 headless Chrome。
9. **M1 实测发现：`module_data` 新旧线协议不等价（待决策）**：旗舰 `module_records.go` 载荷为 `data`（原始 JSON）+ `h:`/`__meta`/`__secrets` 字段 HLC + 毫秒时间戳、仅在存在密钥时标 `redacted_secrets`；内核 `RecordsAdapter` 为 `body`（map）+ `del:` 字段 HLC + 秒级时间戳、凭据关闭时恒标 `redacted_secrets`；两侧表结构亦不同（`id`/`size`/`mime` vs `record_id`/`size_bytes`/`mime_type`）。直接切换会破坏与老设备的互同步，故 M1 暂保留旗舰 `internal/moduledata` 与 `module_records.go`，统一需另定「以旗舰格式为准迁移内核库」或「长期双实现」。**决策（2026-12-22，用户确认）：长期双实现**——旗舰保留自身 `internal/moduledata` 线协议与表结构（不迁移、不影响老设备互同步），内核 `RecordsAdapter` 格式只服务基于内核外壳的发行版；旗舰以 `WithoutKernelRecords` 关闭内核实现。**已被取代（2026-12-22）**：数据尚少时改为统一为单实现（以旗舰格式为准，内核 v0.3.0），见 `module-data-unify.md`；U5 起旗舰删除自有实现，改用内核 `moduledata`/`RecordsAdapter`（`WithModuleData`）。
10. **M1 activity 落地方式**：内核 `workbench/activity` 承载完整 Hub（回放/reset/hello/任务托盘/未读），存储走 `activity.Store` 接口——内核默认 `SQLStore` 沿用 `activity_events` 表（内核 schema 不变），旗舰以 `internal/store` 的冻结 `activity` 表直接实现；持久化策略与 SSE 附加字段通过 `Hub.Persist` / `Hub.Decorate` 注入（旗舰策略在 `internal/events/activity.go`）。
11. **发布动作需确认**：推送 `workbench`、打 `v0.2.0` tag、发布 GitHub Release tarball 属对外动作，执行前单独征得同意；在此之前所有提交只在本地。
12. **M2 落地方式**：旗舰 `store.AISettings` 为内核 `ai.Settings` 类型别名，仍存旗舰加密 `app_settings["ai"]`（JSON 字节兼容，无迁移），同步实体保持 `preferences`/`pref`/`ai`；内核独立发行版用 `ai.NewKernelSettings`（sealed setting + 同实体 outbox）。`App` 默认装配 `App.AI()`，`WithoutAI()` 关闭。`main.go` 12 个 AI 适配器收拢为 `cmd/dashbord/ai_adapters.go` 的泛型 `llmBridge`。`@workbench/shell` 新增 `AISettingsPane`（代理开关、试听、共用说明均由宿主 props 注入，内核无业务词）并接入内核设置中心「AI 模型」页签；**旗舰前端仍消费 v0.1.0 tarball，`AISettingsForm` → `AISettingsPane` 薄封装的切换随 M6 升级 `@workbench/*@0.2.0` 一并完成**。内核独立发行版的 `preferences` 同步适配器尚未登记 `"ai"` 偏好项，归入 M3（`PreferencesAdapter` 框架）。
13. **M3 落地方式**：
    - **`workbench/features`**：`Registry` 存储抽象为 `LocalStore`（内核默认 `KernelLocal` 写 `app_settings["features_local"]`，本机专属、不进 outbox）；`Capabilities` 的受限文案由宿主注入（旗舰注入 `DASHBORD_ALLOW_EXEC` 提示）；`CapGate` 规则表由宿主/模块经 `WithCapRules` 或 `CapRuleProvider` 提供，旗舰业务规则表仍在 `internal/core/capgate.go`。`App` 经 `WithFeatures(catalog...)` 启用可选模块开关：目录内模块的生命周期随开关启停，`POST /api/modules/{id}/toggle` 对目录内模块转为 `Features.Set`。
    - **`workbench/apitokens`**：表结构以旗舰为准（`hint` 列；`Migrate` 对 v0.1.0 内核旧表 `ALTER ADD COLUMN` 升级）；前缀可配（旗舰 `dbt_`，内核默认 `wbt_`）；作用域由 `ScopeSpec`（含 `Valid` 族成员校验与 `ExtensionDefault`）+ `ScopeRoute` 声明，模块实现 `ScopeProvider` 自动登记。旗舰作用域与路由表暂集中在 `internal/store/api_tokens.go`/`internal/core/token_scopes.go` 一处声明（按模块下沉留待模块自身迁移，不阻塞 M6）；`/api/token/self` 由内核挂载，旗舰经 `SelfInfo` 补 `extension_version`。
    - **`syncer.PreferencesAdapter`**：内核实现 `PrefEntitySpec`（单例 `ID`+`Export/Apply`，或集合 `List/Upsert/Delete` + `RemoteLabel`），按 `Order` 稳定排序导出与恢复；冲突裁决经 `ApplyConflictPayload` 重新入 outbox；未知单例 ID 记为 skipped（新版本设备写入的偏好不报错）。内核默认登记 `workbench_layout`(70)、`module_settings`(130，新增同步项，密钥受 `IncludeCredentials` 门控)，启用 AI 时登记 `ai`(40，`workbench.AIPrefSpec`)。旗舰 `internal/syncer/adapters/preferences.go` 改为 12 个 spec，**已用临时对照测试验证新旧实现在开/关凭据两种情况下 12 条记录的 payload 字节与 `CanonicalHash` 完全一致**（对照测试验证后删除）。旗舰无 `module_settings` 存储，不登记该项。
    - **`@workbench/shell` 设置中心**：新增「接入令牌」（通用 `APITokensPane`，作用域来自 `/api/api-tokens/scopes`）与「模块数据」（`ModuleDataPane`，内核 `/api/collections/v1/stats` 只读用量）页签，并开放 `extraSettingsTabs` 供宿主追加页签。旗舰 `APITokensPanel`（推送源/扩展专属区块）与 `ModuleDataExplorer`（依赖旗舰 `/api/module-data/v1/*`，受第 9 条线协议决策影响）保留在旗舰，M6 起经 `extraSettingsTabs` 挂入内核设置中心。空白壳 gzip 121.6 KiB。
14. **M4 落地方式（后端）**：
    - **`workbench/extensions/plugins`**：旗舰 `internal/plugins` 全量下沉（安装/升级/GitHub Release/开发链接/KV/设置/fetch/notify/tasks/activity/AI/capabilities/connector host），存储为 `SQLStore`（表名与线格式不变；`ItemsTable` 可配，旗舰沿用 `plugin_schedule_items`，内核默认 `plugin_external_items`；`Migrate` 升级 v0.1.0 内核旧表：`plugin_kv.sealed` NOT NULL 重建、补 `release_tag`）。业务能力不进内核：宿主经 `RegisterPermission`/`ReserveIDs` 登记权限与保留 ID，经 `AddHostRoutes` 追加宿主路由（`PluginsOnly` 区分是否对连接器开放）。旗舰新增 `internal/pluginhost` 登记 schedule/todos/notes 权限、日程投影（`CalendarSource`）、笔记路由与旗舰 `module_data` 的 db/blobs 路由。**偏差说明**：笔记未走 Broker 而走 `HostRoute`——Broker 能力调用不携带调用方插件身份与 `notes:*` 授权语义，且笔记锁定（含加锁祖先，423）检查需在宿主侧完成；`db/blobs` 暂留旗舰 `module_data`（第 9 条线协议决策未定），内核默认以内核 `module_records` 提供 `db` 路由（`collections` 权限，`secrets` 需 `storage:secret`）。
    - **`workbench/extensions/connectors`**：旗舰 `internal/extconn` 全量下沉，本机进程运维经 `Runner` 接口注入（旗舰 `cmd/dashbord/extensions_adapters.go` 适配 `cmdkit`，`ErrSudoRequired` 双向 `errors.Is`），生成服务/容器名前缀由 `connectors.Brand` 决定（旗舰 `dashbord`，内核默认 `workbench`）；清单路径 `/.well-known/dashbord-connector.json`、`/sdk/dashbord-embed-sdk.js` 与清单键 `note_references` 作为既有线协议常量保留。`Migrate` 将 v0.1.0 内核 `dynamic_connectors`（含 `sync_mode`/`enabled`）迁为共享表 + `dynamic_connector_local`。
    - **同步适配器**：`plugins.NewSyncAdapter` / `connectors.NewSyncAdapter` 逐字搬迁（entityType/entityID/JSON 字段/凭据门控不变），旗舰 `adapters/{plugins,connectors}.go` 仅剩构造函数；`App` 默认登记两模块（`前端插件` 默认勾选、`外部连接器登记`），同步刷新事件由 `App.publishSyncNotice` 发出。**新旧二进制互同步**：`scripts/e2e-plugins.mjs` 新增 `--bin-b`，A=新/B=旧与 A=旧/B=新两个方向 §7 全部通过（含二次同步 0 推 0 拉）。
    - **`App`**：默认装配 `extensions.Host`（`WithoutExtensions()` 关闭，且不建表），`App.Extensions()` 在 Run 前可配置；`workspace.Engine.DynamicBlocks` 由 `Host.VisibleWidgets` 提供（插件/连接器组件可拖动、进侧栏、调宽、隐藏并在停用期间保留位置）。内核 `store.go` 删除旧扩展表建表语句，`core` 不再自建扩展宿主，嵌入 SDK 统一由 `connectors.ServeEmbedSDK` 提供。
    - **验证**：内核全量测试 + 边界检查通过；旗舰全量测试通过（`TestNotesSync_DailyNoteDeterministic` 偶发一次二次同步 1039 字节，复跑 4 次通过，与本批无关）；`make e2e-plugins` 42/44，失败的「⌘K 提供插件页」「600px 抽屉占 44px」在 M3 基线（4e840aa）同样失败，属既有前端问题；`examples/connectors/{task-shelf,live-board}` 手工冒烟（Bearer 代理、UI 资源、iframe 嵌入、SDK、首页组件）通过。
    - **②前端运行时下沉拆为 M4b**：旗舰 `ShellBroker` 与内核 `WorkbenchBrokerRuntime` 的插槽契约已分叉（卡片 `mount(props)` vs `mount(shadowRoot, container, payload, ctx)`、Gate 3 授权、调用链环检测、懒唤醒钩子），需先统一内核 broker 再搬运 `web/src/plugins` 通用部分；旗舰前端在 M6 前仍消费 v0.1.0 tarball，M4b 不阻塞 M5。
    - **M4b 落地方式（内核前端）**：旗舰 `web/src/plugins` 通用部分搬入 `@workbench/shell` 的 `src/plugins/`，宿主差异全部收敛到 `host.ts` 的 `configurePluginHost` 服务缝（api、broker、确认/提示、媒体、路由、实时事件、命令面板、存储键前缀 `keyPrefix`）；插件 SDK 卡片契约经 `brokerPort.ts` 适配内核 broker（ShadowRoot 挂载），内核 `broker.ts` 增补 `callAs`（深度/环检测、惰性唤醒、`cap:*` 闸门）、`provideAs`、可用性订阅。内核 `ShellApp` 在 `/api/host` 返回 `extensions: true` 时挂载运行时、右侧面板（`--right-dock-w` 让位）、插件页、侧栏入口、`plugin:`/`connector:` 首页卡片与「扩展」设置页签。构建修正：Tailwind 候选提取保留含 `calc()`/`env()` 的任意值类；入口产物改为带哈希文件名（`/assets/*` 为 immutable 缓存，代码拆分后旧 `app.js` 会引用已不存在的 chunk），`webui/dist` 取消忽略以提交懒加载 chunk。空白壳 gzip 174.6 KiB；空白宿主无头 Chrome 验证插件安装、页面、首页卡片、右侧面板与扩展中心。旗舰前端仍待 M6 切换（`keyPrefix: 'dashbord'`）。
15. **M5 落地方式**：
    - **`workbench/workspace.Home`**：旗舰 `internal/workspace` 引擎原样下沉为内核 `Home`（显式目录 `AssembleHome`/`SetHomeOrder`、`SetLeadBlocks`、`SetDefaultSide`、`BlockFeature`+`FeatureEnabled`、5 秒汇总缓存与 `Invalidate`、旧布局升级、`/workspace/sidebar`）；业务差异改为扩展缝：`ExtraSource`（内置集成的 manifest 与汇总，即计划中的 `ExtraSummaries`）、`ExtraStates`（汇总的 `connectors` 字段）、`DynamicBlocks`/`DynamicPages`、`LegacyFixedBlocks`（旗舰为 `schedule`/`notes`/`rss`）。存储为 `LayoutStore` 接口（内核 store 新增 `GetSidebarOrder`/`SaveSidebarOrder`，`sidebar_order` 进内核 `preferences`，Order 80 与旗舰一致）。内核默认 `Engine` 同步补齐侧栏路由。`App` 新增 `WithWorkspace(factory)`，`core.Server.Workspace` 改为 `module.Module`。旗舰删除 `internal/workspace`，`cmd/dashbord/home.go` 仅余系统块与连接器胶水，原测试迁至 `cmd/dashbord/home*_test.go` 与内核 `workspace/home_layout_test.go`。**等价性**：HEAD 与 M5 两个二进制在全新数据目录上回放同一组布局/侧栏编辑，`layout`/`sidebar`/`summary`/`health`/`auth/status` 除实时数值（CPU、行情）外逐字节一致。
    - **宿主扩展点**：`core.AuthProvider`（`MountPublic`/`Mount`/`Admit`/`Authenticated`/`Deny`/`PrepareSetup`，内核仍在 `Admit` 之后校验作用域令牌）、`OriginGuard`、`HealthExtender`、`NoRecords`；核心对模块调用 `APIHandlerAware`、`/api/modules` 展开 `ManifestProvider`、`/api/host` 增加 `secure`/`local_client`。`App` 选项：`WithExistingStore`（宿主自持目录锁、主密钥与 schema 检查，App 不关闭该 store；**取代计划中的 `WithSchemaVersion`**，schema 版本经 `WithHealthExtender` 上报）、`WithBus`、`WithCapabilities`、`WithActivityStore`、`WithAIService`、`WithFeatureRegistry`（即 `WithFeatureGate`）、`WithBroker`、`WithAuthProvider`、`WithOriginPolicy`、`WithHealthExtender`、`WithIdempotencyStore`、`WithoutKernelRecords`、`App.Bus()`。**偏差**：`WithSyncSettingsStore` 未实现——旗舰同步模块（具名 `SyncSettings` 与旗舰模块元数据）在 M6 以 `WithoutSync()` + 注册自身 `syncer` 模块接入，避免过渡期双形态；插件/连接器同理以 `WithoutExtensions()` + 普通模块接入（核心已调用其 `APIHandlerAware`/`RootMounter`）。
    - **旗舰 `internal/panel`**：面板口令/会话、`DASHBORD_TOKEN`/初始化令牌、桌面壳 events-token、Host/Origin 守卫（连接器 embed、扩展 CORS）、`GuardSibling` 与 `/api/health` 字段（`Health.Extend` 把内核 health 改写为旗舰形态，单测保证与原 body 一致）从 `internal/core` 抽出并实现 `core.AuthProvider`；M5 期间 `internal/core` 委托给它（配置在构建路由时读取，`events_token_test` 相应在改 `Profile` 后重建路由），M6 删除 `internal/core` 后直接交给 `App`。
    - **验证**：内核全量测试 + `starter-app` + 边界检查（134 文件）通过；`examples/schedule-workbench`（旗舰仓）对新内核编译并冒烟通过；旗舰全量测试（含 `internal/core` 桌面壳握手、events-token、embed origin、server mode 专项，`-race`）与 19 个模块测试通过（`modules/deploy` 3 个 sudo 环境用例与基线相同）；plan-check 通过。
16. **M6① 落地方式（后端切换）**：
    - **`internal/apphost`**：取代 `internal/core`（已删除）。`apphost.Server` 保留旗舰装配面（main 与测试设置的字段：`Profile`/`RequireAuth`/`TrustedProxies`/`EventsToken`/`ConsoleAddr`…），`Router()`/`Run(ctx)` 内部 `workbench.New(...) → app.Register(...) → app.BuildHandler()/app.Run(ctx)`；`Modules` 中的内核服务按类型交给 App（`*features.Registry` → `WithFeatureRegistry`、`*activity.Hub` → `WithActivityHub`、`*ai.Service` → `WithAIService`、旗舰 broker → `WithBroker`、ID 为 `workspace` 的首页 → `WithWorkspace`），其余作为普通模块注册。`capRules`、`scopedRoutes`（`WithTokenService`）、idempotency 适配器、`panel.Auth`（`WithAuthProvider`/`WithOriginPolicy`/`WithHealthExtender`）随之迁入。原 `internal/core` 测试迁入 `internal/apphost`；`TestEventsTokenScope` 的服务器画像分支改为新建 Server（App 只构建一次）。
    - **M6 新增内核选项**：`WithHostLifecycle`（模块 `Lifecycle`、特性绑定与活动中心的启停留给宿主，旗舰 main 自行 `Start`/`Bind`/`StartEnabled`）、`WithHostSchema`（`Register` 不跑模块迁移：旗舰模块表由 `dashbord.db` 自身迁移与 `SyncLegacyModuleSchemaBaseline` 管理）、`WithTokenService`、`WithActivityHub`、`WithStartupLogger`、`WithBrandOverrides`（地址、数据目录、画像、执行开关、可信代理以旗舰 `config` 为准，不再二次读环境）、`WithoutKernelSettings`（不挂内核 `/api/settings` 与 `/api/modules/{id}/toggle`：旗舰设置与功能开关自有，避免出现无 UI、未做同步归属判断的可写入口）。内核同时调整：`/api` 中间件顺序改为宿主中间件（能力闸门）先于幂等层，被拒请求不会被记录为重放响应；模块停用 409 响应体补 `module` 字段（与特性闸门一致）；`moduledata` 的 `module-blobs` 目录改为首次写入时创建；`App.Close` 幂等；核心在模块自带连接器宿主时不重复挂嵌入 SDK 路由。
    - **对外差异（已核对、可接受）**：`/api/host` 增加 `app_id`/`app_name`/`allow_exec`/`arch`/`extensions`（旗舰为 `false`，插件/连接器以旗舰模块接入，旗舰前端不读此字段）；新增公开 `/api/brand`（应用名、Cookie 名、存储前缀、版本，与公开 health 同级信息）；`/api/modules` 不再把 `features`/`broker`/`workspace`/`activity` 列为普通模块（`ai` 排到首位），前端只读其中的连接器清单；`schedule` 清单声明的两个未使用插槽现由 `Register` 登记到 broker。
    - **验证**：M5 与 M6 二进制在全新数据目录上对 33 个端点（健康、鉴权、主机、模块、特性、能力、活动、令牌、broker、AI、首页布局/侧栏/汇总、插件、连接器、面板设置、特性开关 409/恢复、Origin/Host 守卫、扩展 CORS、嵌入 SDK、SPA）逐一比对，除上列新增字段/路由与随机 ID 外一致；服务器画像下未登录访问的状态码、health 字段与启动日志一致；两者生成的 `dashbord.db` schema、`_module_schema_versions` 与数据目录文件树完全一致。旗舰全量测试、`internal/apphost`/`internal/panel` `-race`、19 个模块测试（`deploy` 3 个 sudo 用例与基线相同）、内核全量测试与新增 `TestAppHostOwnedLifecycleSchemaAndBrand`、`starter-app`、`ai/anthropic`、边界检查与 `schedule-workbench` 编译通过；`e2e-plugins`（A=M6、B=M5，含双端同步）42/44，失败的 2 项（⌘K 插件页、600px 抽屉）与 M3 基线相同。
    - **发布与锁定**：已完成，见第 17 条「发布」「锁定与验收」。
17. **M6 前端切换（`@workbench/*@0.2.0`）**：
    - **插件运行时**：删除旗舰 `web/src/plugins/`（12 个文件，与内核副本只差服务缝），改用 `@workbench/shell` 导出；`web/src/shell/pluginHost.tsx` 以旗舰服务调用 `configurePluginHost`（`keyPrefix: 'dashbord'`，本地存储键、Web Lock 名与窗口事件与切换前逐一相同；插件页框架沿用旗舰 `ShellLayout` + `SidebarNav`；broker 直接传旗舰 `shellBroker`，类型兼容）。旗舰品牌化的 `components/DynamicConnectors.tsx`/`ConnectorInstaller.tsx` 保留；内核占位页懒加载的是内核副本（措辞中性化：「面板」「组网 VPN」）。内核 shell 补齐导出（`putConnector`、快照函数、`SnapshotCard`、连接器/笔记引用类型、`PluginsPanelLazy`）。
    - **AI 设置**：`AISettingsForm` 改为内核 `AISettingsPane` 的薄封装（代理说明、共用说明、转写/朗读说明由旗舰传入，内核新增 `labels`），旗舰 `modules/ai/api.ts` 删去仅表单使用的模型/声音预设；截图核对与切换前逐字一致，保存走旗舰提示。
    - **`extraSettingsTabs` 未采用（偏差）**：它是内核 `ShellApp` 的参数，旗舰有自己的外壳与 `PanelSettingsModal`（SSH 密钥、Git、Cloudflare、接入令牌、结构化数据底座等页签保持原位），采用需整体换成内核外壳，不在本计划范围；`extraSettingsTabs` 服务内核外壳发行版。
    - **体积与样式回归修正**：① 对 `@workbench/shell` 的动态 `import()` 会保留整个包命名空间（主包 +56 KiB gzip，把内核 `ShellApp` 也打了进来），改为静态命名导入 + 内核导出 `PluginsPanelLazy`；② 内核包构建开启 esbuild `splitting`，包内 `import()` 边界成为独立 chunk、`index`/`standalone` 入口共享代码；旗舰主包 gzip 243.8 KiB（切换前 240.0 KiB）。③ 旗舰 `index.css` 的 `@source` 仍指向仓库拆分前的 `../../packages/*/src`（已不存在），运行时迁出后其 Tailwind 类不再生成（右侧面板拖宽失效）；改为扫描 `node_modules/@workbench/{ui,shell}/dist/**/*.js`，样式表类集合为切换前的超集、体积持平。
    - **工具**：`scripts/gen-plugin-sdk.sh` 从内核 `packages/shell/src/plugins/types.ts`（`WORKBENCH_DIR`，默认同级 `../workbench`）生成 `sdk/*.d.ts`，产物仅头注释变化；`plan-check` 的 `files` 支持 `workbench/…` 路径，覆盖表三处文件引用改指内核源码。
    - **验证**：`tsc -b` 与 `vite build` 通过；`e2e-plugins`（A=新前端+M6 后端，B=M5）42/44，失败 2 项与基线相同；首页、扩展中心、AI 设置截图与切换前一致；内核空白壳/starter-app gzip 174.6/178.5 KiB，边界检查通过。
    - **桌面端**：以 M6 后端作 sidecar，`pnpm tauri build --no-bundle` 编译通过、`cargo test` 10 项通过；按 `sidecar.rs` 的启动方式回放握手（`--parent-pid`、主密钥与 events-token 经继承管道 fd 3/4 传入）：health 正常、主密钥不落盘、设置口令后 events-token 只能打开 `/api/events/stream`（其余 API 401）、壳进程退出后后端自行关闭。`make build-desktop` 本身需在 `go.mod` 锁定 v0.2.0 后（`GOWORK=off`）再跑一次。
    - **锁文件与发布**：`web/package.json` 指向 `releases/download/v0.2.0/workbench-{sdk,ui,shell}-0.2.0.tgz`，`pnpm-lock.yaml` 的 integrity 取自内核提交 67a19de 构建并 `npm pack` 的 tarball（该构建可逐字节复现，重建后 integrity 不变）；`pnpm install --frozen-lockfile` 判定锁文件最新。
    - **发布（2026-12-22，用户授权）**：内核 `ai/anthropic/go.mod` 改为依赖 `workbench v0.2.0`（仓内 `replace ../..` 保留供本仓开发/CI）后于 8da6fc0 打 `v0.2.0` 与 `ai/anthropic/v0.2.0`，推送 `feat/v0.2-app-host`，创建 GitHub Release `v0.2.0` 并上传 3 个 tarball；在 8da6fc0 重建的 tarball 与锁文件 integrity 逐字节一致，Release 下载件亦一致，Go 模块代理可解析 v0.2.0。
    - **锁定与验收**：旗舰、19 个 `modules/*` 与 `examples/schedule-workbench` 的 `go.mod` 锁定 `github.com/tp-life/workbench v0.2.0`（旗舰另加 `ai/anthropic v0.2.0`）；以下全部在 `GOWORK=off` 下完成——`go vet ./...`、旗舰 `go test ./...`、19 个模块测试（仅 `deploy` 3 项需免密 sudo 的用例因环境失败，同基线）、`make build`（`pnpm install --frozen-lockfile` 从 Release 下载 0.2.0 包并校验 integrity）、`make build-next`、`make build-desktop`（deb/rpm/AppImage/pacman 4 个包）、`make check-kernel-boundary`；`e2e-plugins` 以 Release 构建为 A、M5 或 Release 构建为 B 均 42/44，失败 2 项同基线。仓内现有 `replace` 均为 `modules/*` 本地路径接线，无内核临时 `replace` 需移除。

---

## 1. 问题诊断与核心定位升级

### 1.1 现状问题
在完成 S1–S6 和 A+B 清理后，`dashbord` 与 `github.com/tp-life/workbench` 之间仍存在两类未收口的问题：

1. **宿主骨架双头并存**：[cmd/dashbord/main.go](file:///home/tp/Work/dashbord/cmd/dashbord/main.go) 仍自建 `internal/core.Server`、`internal/workspace`、`internal/activity`、`internal/moduledata`、`internal/syncer.Engine`，没有跑在 `workbench.App` 之上。
2. **主框架缺少真正有价值的平台底座能力**：如果一个工作台主框架只提供“空路由 + 认证 + 静态托管”，它对业务模块的价值非常有限。真正让主框架成为**可复用工作台平台**的三大核心能力目前仍散落在旗舰仓里：
   - **全局 AI 能力**：[internal/ai](file:///home/tp/Work/dashbord/internal/ai/ai.go)（LLM / 视觉 / ASR / TTS）在旗舰仓，导致 12 个独立 `modules/*` 各自声明私有接口，[cmd/dashbord/main.go](file:///home/tp/Work/dashbord/cmd/dashbord/main.go) 被迫手写 ~250 行重复的 `*AIAdapter`。
   - **统一设置与特性控制能力**：内核仅有极简 `/api/settings` 与 `disabled_modules`，旗舰仓另维护 `internal/features`、`internal/core/api_tokens.go`、`internal/core/capgate.go`、`internal/syncer/adapters/preferences.go` 和 [PanelSettingsModal.tsx](file:///home/tp/Work/dashbord/web/src/components/PanelSettingsModal.tsx)。
   - **插件与外部连接器能力**：内核虽有雏形 `workbench/extensions`（877 行），但完整包生命周期、权限审批、开发态加载、代理 Fetch、动态连接器代理与多端同步仍在 `internal/plugins`（3,803 行）与 `internal/extconn`（4,694 行）。

### 1.2 主框架 `workbench v0.2` 的能力边界
主框架严格遵守**「平台机制进内核、业务域留模块、零业务字面量」**原则，提供完整的七大通用平台能力：

```mermaid
flowchart TB
    subgraph Flagship["Dashbord 旗舰宿主 (dashbord 仓)"]
        Main["cmd/dashbord/main.go (纯装配入口)"]
        LegacyStore["internal/store (冻结 v27 老库 DDL + 旗舰专有表 + 跨模块桥接)"]
        FlagshipMods["旗舰独有业务模块: proxyd / tailscale / connector / autostart / trending / weekly"]
        FlagshipShell["web/src (旗舰工作台/移动端/媒体浮窗 + Desktop/Extension)"]
    end

    subgraph Modules["可插拔业务模块 (modules/* × 19)"]
        BizMods["notes / schedule / projects / rss / books / collect / assets / market / hot / practice / codelab / devtools / github / deploy / frp / localsvc / warnings / push / hostkit"]
    end

    subgraph Kernel["通用工作台主框架 (github.com/tp-life/workbench v0.2)"]
        App["workbench.App (唯一粘合剂: 锁/密钥/迁移/生命周期/优雅停机)"]
        Core["core (HTTP 壳 / 安全守卫 / 认证扩展 / 幂等 / 能力门控)"]
        Settings["settings + features + apitokens (统一设置 / 模块开关 / 作用域令牌)"]
        AI["ai (全局 LLM 流式 + 视觉 + ASR + TTS)"]
        Ext["extensions (ESM 插件宿主 + 动态外部连接器 + 权限网关)"]
        Live["events + activity + broker + workspace (事件/活动中心/任务托盘/能力总线/首页引擎)"]
        Data["store + moduledata + syncer (SQLite/FTS5/加密 Blob/E2EE 多端同步)"]
        WebPkg["@workbench/{sdk,ui,shell} (设置中心/AI配置/扩展中心/插件运行时/同步面板)"]
    end

    Main --> App
    Main --> LegacyStore
    Main --> FlagshipMods
    Main --> BizMods
    BizMods --> Kernel
    FlagshipMods --> Kernel
    FlagshipShell --> WebPkg
```

---

## 2. 三大平台能力下沉设计

### 2.1 全局 AI 能力（`workbench/ai` + `@workbench/shell`）

**现状盘点**：
- [internal/ai](file:///home/tp/Work/dashbord/internal/ai/ai.go)（1,018 行：`ai.go`、`asr.go`、`tts.go`、`lru.go`）与 [internal/store/ai_settings.go](file:///home/tp/Work/dashbord/internal/store/ai_settings.go)（245 行）**几乎零业务耦合**——仅在报错文案里出现 `"proxyd"` 字样，改为通用 `"代理服务"` 即可 100% 通过 `check-kernel-boundary`。

**下沉设计**：
1. **Go 包 `github.com/tp-life/workbench/ai`**：
   - 数据模型与持久化：`AISettings` 迁入 `workbench/ai`（或 `workbench/store`），继续使用 `app_settings["ai"]` 加密行（与旗舰现有数据库字节兼容，零迁移）。
   - 核心服务 `ai.Service`：
     - 统一方法：`Configured() bool`、`Stream(ctx, Request, onDelta) (Result, error)`、`Complete(ctx, Request) (Result, error)`（同步便捷封装）、`Transcribe(ctx, audio, filename, lang) (string, error)`、`Synthesize(ctx, text, opts) ([]byte, string, error)`。
     - 可选代理钩子：`ProxyResolver func(ctx context.Context) (string, error)`（旗舰在 `main.go` 注入 `proxyd` 解析器；其他应用不注入时按普通直连工作）。
     - 路由挂载：`/api/ai/settings`（GET/PUT，密钥严格不下发，仅返回 `has_key`/`has_asr_key`/`has_tts_key`）、`/api/ai/test`、`/api/ai/speech`。
   - **内核轻量化关键决策（依赖控制）**：
     - 当前 `internal/ai/ai.go` 引入了 `github.com/anthropics/anthropic-sdk-go/v2`（带来 `tidwall/*`、`jsonschema`、`otel` 等一串间接依赖）。
     - OpenAI 兼容端点、ASR、TTS 已全部基于纯 Go 标准库 `net/http` SSE 实现；Anthropic Messages Streaming API 协议本身非常简单（约 90 行标准库 HTTP + SSE 解析）。
     - **建议**：在迁入 `workbench/ai` 时改用纯标准库调用 Anthropic `/v1/messages`（保持 `effort`/thinking 与多模态 `image` block 100% 等价），使 `workbench` 保持极简第三方依赖树。
2. **接入 `workbench.App`**：
   - `workbench.App` 默认初始化 `app.AI() *ai.Service`（可通过 `WithoutAI()` 关闭），自动挂载 `/api/ai/*`、自动对接 `extensions` 插件宿主（`ctx.ai.generate`），并向 `Preferences` 同步适配器注册 `"ai"` 偏好项（见 §4.1）。
   - 12 个 `modules/*` 可逐步直接使用 `workbench/ai` 标准接口（过渡期兼容现有本地接口），[cmd/dashbord/main.go](file:///home/tp/Work/dashbord/cmd/dashbord/main.go) 中 ~250 行重复的 `*AIAdapter` 得以大幅消除。
3. **前端 `@workbench/shell`**：
   - 将 [AISettingsForm.tsx](file:///home/tp/Work/dashbord/web/src/modules/ai/AISettingsForm.tsx) 与 `web/src/modules/ai/api.ts` 下沉为 `@workbench/shell` 的 `AISettingsPane`（代理开关 `via_proxy` 仅在宿主声明支持代理时显示），自动接入统一设置中心。

---

### 2.2 统一设置、特性开关与作用域令牌（`workbench/settings` + `workbench/features` + `workbench/apitokens`）

**现状盘点**：
- 内核 `core/server.go` 已有 `/api/settings`（模块 `SettingsSchema` + 加密掩码）与极简 `/api/modules/{id}/toggle`（`disabled_modules`）。
- 旗舰侧还有：
  - [internal/features](file:///home/tp/Work/dashbord/internal/features/features.go)：设备级模块开关（`features_local`）、父子模块依赖绑定（如 `books` 跟随 `rss`）、`Lifecycle` 自动启停、`Capabilities` 本机能力探测（`desktop` vs `server` 画像、`allow_exec`）。
  - [internal/core/capgate.go](file:///home/tp/Work/dashbord/internal/core/capgate.go)：按路由表拦截缺失本机能力的请求。
  - [internal/core/api_tokens.go](file:///home/tp/Work/dashbord/internal/core/api_tokens.go) + [internal/store/api_tokens.go](file:///home/tp/Work/dashbord/internal/store/api_tokens.go)：作用域接入令牌（SHA-256 哈希存储、明文仅显示一次、作用域校验）。
  - [internal/syncer/adapters/preferences.go](file:///home/tp/Work/dashbord/internal/syncer/adapters/preferences.go)：集中同步 10 个偏好项。

**下沉设计**：
1. **`workbench/features`（模块开关与运行环境能力）**：
   - `Registry`：统一管理每设备模块开关（支持默认开关、父子绑定 `Bind(featureID, lifecycle)`、状态变更发布 `features.changed`、路由拦截 `ModuleGate`）；兼容读取旗舰既有 `app_settings["features_local"]`（与内核 `disabled_modules` 平滑兼容）。
   - `Capabilities` + `CapGate`：内核定义通用运行画像（`desktop`/`server`）与通用能力探测框架（宿主/模块可注册能力项及路由保护规则，内核不硬编码 `frpc`/`proxyd` 等业务词）。
   - 路由：统一提供 `/api/features`、`/api/modules/{id}/toggle`（别名兼容）与 `/api/capabilities`。
2. **`workbench/apitokens`（可扩展作用域接入令牌）**：
   - 下沉 `api_tokens` 表管理、令牌生成（默认前缀可配置，旗舰为 `dbt_`）、哈希校验、创建/列表/吊销路由（`/api/api-tokens`、`/api/token/self`）与鉴权中间件。
   - **零业务耦合机制**：内核不写死 `collect:write`、`rss:subscribe` 等作用域，改由注册的模块通过 `ScopeProvider` 接口声明可授予作用域（`ScopeSpec{ID, Title, Description, ExtensionDefault}`）及路由匹配规则。
   - 浏览器扩展 CORS 放行（`chrome-extension://`、`moz-extension://`）作为内核内置可选能力（仅在携带有效作用域令牌时放行，绝不依赖 Cookie）。
3. **统一设置引擎（`workbench/core` / `workbench/settings`）**：
   - 整合安全口令、声明式模块 `SettingsSchema`（明文 + 加密掩码 `••••••••`）、面板通用参数，同时提供 `WithLegacyPanelSettingsCompat(...)` 钩子以兼容旗舰 `/api/settings/panel` 与 `OnAutoInspectMinutes` 回调。
   - **可扩展 `Preferences` 同步框架**：在 `workbench/syncer` 提供 `PreferencesAdapter` 骨架，允许内核自身与宿主按 `PrefEntitySpec{ID, Label, HasSecrets, Export, Apply}` 注册偏好项：
     - 内核默认注册：`workbench_layout`、`sidebar_order`、`ai`、`module_settings`。
     - 旗舰追加注册：`cloudflare`、`github`、`notes_image_store`、`weekly_review`、`schedule_settings`、`planner_settings`、`ai_user_profile`、`ssh_keys`、`git_accounts`。
4. **前端 `@workbench/shell` 可插拔设置中心**：
   - 将 `ShellApp.tsx` 的设置弹窗升级为可扩展「设置中心」：
     - 内置标准页签：**通用与安全**、**模块与功能**、**AI 模型**（`AISettingsPane`）、**插件与扩展**、**同步与备份**（已有 `SyncSettingsPane`）、**接入令牌**（下沉 [APITokensPanel.tsx](file:///home/tp/Work/dashbord/web/src/components/settings/APITokensPanel.tsx)）、**模块数据底座**（下沉 [ModuleDataExplorer.tsx](file:///home/tp/Work/dashbord/web/src/components/settings/ModuleDataExplorer.tsx)）。
     - 宿主通过 `extraSettingsTabs` 注入旗舰专有页签（桌面端、SSH 密钥、Git 账号、Cloudflare DNS、本机 sudo）。

---

### 2.3 插件与外部连接器能力（`workbench/extensions` 完整化 + `@workbench/shell` 插件运行时）

**现状盘点**：
- `workbench@v0.1.0/extensions/runtime.go`（877 行）已具备 `plugins`、`plugin_kv`、`dynamic_connectors` 基础模型与 `granted_caps` 能力网关。
- 旗舰 [internal/plugins](file:///home/tp/Work/dashbord/internal/plugins/module.go)（3,803 行）与 [internal/extconn](file:///home/tp/Work/dashbord/internal/extconn/module.go)（4,694 行）是生产级完整实现，且业务耦合点非常集中。

**解耦对照表（消除所有业务硬编码）**：

| 现耦合点（`internal/plugins` / `internal/extconn`） | 内核化去耦方式（零业务字面量） |
|---|---|
| `plugins.NotesAPI`（`hostNotesSearch`/`Create`/`Append` 硬编码 `modnotes` 与加密锁检测） | 笔记模块向 `CapabilityBroker` 注册 `notes.search.v1` / `notes.create.v1` / `notes.append.v1`；插件宿主统一走 Broker 门控调用（保留 `/api/plugin-host/v1/{id}/notes/*` 兼容路由转发到 Broker，供老插件无缝运行） |
| `plugins.AIService`（依赖 `internal/ai`） | 直接对接内核 `workbench/ai.Service` |
| `plugins.CalendarSource`（`plugin_schedule_items` 推给 `modules/schedule`） | 在 `workbench/extensions` 保留通用 `ExternalItems` 存储与只读查询接口 `ExternalScheduleItems(from, to)`，由 `modules/schedule` 作为消费者注入，内核零引用 `schedule` |
| `plugins` 读取 `GitHubSettings` 用于 GitHub Release 安装限流 | 通过可选回调 `GitHubToken func() string` 注入 |
| `extconn` 依赖 `localsvc` / `cmdkit`（`Probe`/`Control`/`ServiceGen`/`LocalServicesAllowed`/`InstallAllowed`） | 在 `workbench/extensions` 定义通用可选接口 `LocalServiceManager` / `BinaryInstaller`；旗舰注入 `localsvc` + `cmdkit` 实现，未注入时自动退化为纯远程 HTTP 连接器 |
| `internal/syncer/adapters/{plugins,connectors}.go` | 随宿主一起下沉到 `workbench/extensions` 作为内置 `syncer.Provider`（对象格式、实体 ID 与现有 R2 数据 100% 兼容） |

**完整下沉内容**：
1. **后端 `workbench/extensions`**：
   - ESM 插件全生命周期：ZIP 校验与安装、GitHub Release 安装/升级检查、开发目录热载（`dev`）、Manifest v1/v2 解析、权限审批（`granted_perms`/`granted_hosts`/`granted_caps`）、KV 存储配额与同步、受控代理 Fetch（域名白名单 + SSRF 防护）、静态资源托管 `/plugins/{id}/*`。
   - 动态外部连接器：外部进程登记、健康探测、开发态 watch、敏感配置掩码代理、iframe opaque-origin 嵌入令牌（`/connectors-embed/` + `/sdk/dashbord-embed-sdk.js`）、Tier 3 同步代理（`sync_proxy.go`）。
   - 向 `workbench.App` 注册为默认系统模块（支持 `WithoutExtensions()` 关闭），向 `workspace` 提供动态小组件与页面列表。
2. **前端 `@workbench/shell`**：
   - 下沉 [web/src/plugins/](file:///home/tp/Work/dashbord/web/src/plugins/runtime.ts) 的通用运行时（`runtime.ts`、`PluginHost.tsx`、`PluginMount.tsx`、`PluginWidget.tsx`、`ConnectorFrame.tsx`、`SnapshotCard.tsx`）及插件/连接器管理面板。
   - **包体控制**：管理面板（`PluginsPanel`、`DynamicConnectors`）必须按路由/弹窗 `React.lazy` 懒加载，确保空白宿主首屏 gzip 包体仍严格 **< 250 KiB**（当前 114.2 KiB）。

---

## 3. 宿主底座合一（消灭剩余 4 个双头骨架）

在三大平台能力下沉的同时，补齐 `workbench` 其余 4 处宿主缺口，使旗舰彻底切到 `workbench.App`：

1. **`workbench/activity`（消灭 `internal/activity`）**：
   - 将 [internal/activity](file:///home/tp/Work/dashbord/internal/activity/hub.go)（547 行，零业务词）迁入 `workbench/activity`，替换 `app.go` 当前简陋的 `bus.Tap` + `Bus.ServeSSE`。
   - 完整保留 `hello`/`reset`/`summary.invalidate` SSE 帧、`Last-Event-ID` 回放、后台任务托盘 `/api/tasks`、未读计数与清空接口。
2. **`workbench/moduledata`（消灭 `internal/moduledata` + `adapters/module_records.go`）**：
   - 在内核 `moduledata.Service` 补齐：`BindSyncEngine`（直连 `ModuleBlobChannel`）、`PutBlobBase64`、命名空间隔离方法（供 `extensions` 调用）、`module_data.changed` SSE 广播，并兼容挂载 `/api/module-data/v1/{stats,records,blobs}`。
   - 端到端校验 `workbench/syncer.NewRecordsAdapter` 与 [module_records.go](file:///home/tp/Work/dashbord/internal/syncer/adapters/module_records.go) 线协议完全等价后，删除旗舰侧重复实现。
3. **`workbench/workspace`（消灭 `internal/workspace`）**：
   - [trending.go](file:///home/tp/Work/dashbord/internal/workspace/trending.go) 与 [weekly.go](file:///home/tp/Work/dashbord/internal/workspace/weekly.go) 拆为旗舰独立注册模块。
   - 内核 `workspace.Engine` 补齐：`DynamicBlocks func() []string`（由 `extensions` 提供）、`ExtraSummaries`（供 `connectors` 接入）、`SetLeadBlocks` 与侧栏排序 `/api/workspace/sidebar`。
4. **`workbench/core` 与 `workbench.App` 扩展点（消灭 `internal/core`）**：
   - `WithExistingStore(st *wbstore.Store)` + `WithSchemaVersion(v int)`：允许旗舰复用 [internal/store/store.go](file:///home/tp/Work/dashbord/internal/store/store.go) 打开的 `SchemaVersion=27` 数据库，保持 `schema_fingerprint.txt` 100% 不变。
   - `WithHealthExtender`：注入桌面壳需要的 `console_addr` 等字段。
   - `WithOriginPolicy`：支持连接器 embed 与浏览器扩展 CORS 策略。
   - `WithAuthProvider`：接入内核 `apitokens`、桌面壳 `events-token`（`/api/auth/events-token` + loopback SSE bearer）及旗舰旧版 `panel_settings` 密码校验。
   - `WithAPIMiddleware`：接入 `CapGate` 能力门控。
   - `WithSyncSettingsStore`：过渡期兼容旗舰具名 `SyncSettings` JSON 形态；后续前端 `SyncSettingsPanel` 切为消费内核通用 `map[string]bool` 后可移除。
     - ✅ 已收尾（2026-12-22）：旗舰 `store.SyncSettings` 改为内核 `wbstore.SyncSettings` 的类型别名（`Modules map[string]bool`、`ApplyModes`），删除 `SyncModules` 结构体与 `Kernel()`/`SyncSettingsFromKernel` 互转；`store.DecodeSyncSettings` 读取旧版 `proxyd_apply_mode` 并在下次保存时迁为 `apply_modes.proxyd`；前端 `SyncSettingsPanel` 改读写 `apply_modes`。设置仅本机保存、不参与同步，线上数据无影响；降级到旧二进制时 proxyd 应用方式回落为「预览确认」。

---

## 4. 多端同步与首页组件专项评估（`AGENTS.md` 强制检查）

### 4.1 多端同步归属与防回环检查（`AGENTS.md §1`）

| 数据实体 | 同步归属（三选一） | 凭据隔离（`IncludeCredentials`） | 迁移与兼容注意事项 |
|---|---|---|---|
| `app_settings["ai"]`（LLM/ASR/TTS） | 纳入现有 `preferences` 模块（由内核 `PreferencesAdapter` 托管） | `api_key` / `asr_api_key` / `tts_api_key` 受 `IncludeCredentials` 严格门控，关闭时不上传且合入时保留本机已有 key | 实体 ID 保持 `"pref"/"ai"`，JSON 字段与现有 R2 数据逐字兼容 |
| `plugins` + `plugin_kv`（非 local） | 纳入现有 `plugins` 模块（适配器随 `workbench/extensions` 下沉） | 插件加密配置受 `IncludeCredentials` 门控 | 保持 UUIDv5 / 插件 ID 一致，剔除本机 `dev` 路径与安装状态；二次同步 0 字节 |
| `dynamic_connectors` + Tier 3 代理数据 | 纳入现有 `connectors` 模块（适配器随 `workbench/extensions` 下沉） | 加密设置字段受 `IncludeCredentials` 门控 | 保留 `base_url` / 托管状态本机隔离；不上传本机进程 PID/服务路径 |
| `module_records` + `module_blobs` | 纳入现有 `module_data` 模块（切换至内核 `syncer.NewRecordsAdapter`） | `secrets` 字段关闭时恒定输出 `redacted_secrets` 防止哈希乒乓 | 必须通过旧版 `module_records.go` ↔ 内核 `RecordsAdapter` 双实例互同步与快照往返测试 |
| `workbench_layout` / `sidebar_order` / `module_settings` | 纳入现有 `preferences` 模块 | `module_settings_secrets` 受 `IncludeCredentials` 门控 | 与既有 `workbench_layout`、`sidebar_order` JSON 键名完全一致 |
| `api_tokens`（作用域接入令牌） | **明确排除（不同步）** | 本机专属凭据 | 每台设备独立签发/吊销，防止单机泄露扩散，绝不写 outbox |
| `features_local` / `disabled_modules` | **明确排除（不同步）** | 本机设备偏好 | 不同设备（桌面 vs 服务器）启用模块集合不同，绝不写 outbox |
| `activity_events` / `plugin_schedule_items` | **明确排除（不同步）** | 运行态流水/可再生状态 | 不写 outbox，保留在本地 SQLite |

### 4.2 首页工作台组件登记检查（`AGENTS.md §2`）
- 将 `trending`（块 ID `github-trending`）与 `weekly`（块 ID `weekly-review`）从 `internal/workspace` 拆为独立模块后（两块声明 `FeatureID: "-"`，不受功能开关门控，优先级 80/50 与原 `DefaultSystemBlocks` 一致）：
  - 各自实现 `module.HomeContributor`，返回与现有 [HomeModule.tsx](file:///home/tp/Work/dashbord/web/src/workbench/HomeModule.tsx) 完全一致的块 ID、`DefaultSide` 与 `FeatureID`；
  - `workbench/workspace.Engine` 自动收集并纳入 `knownHome()` / `visibleHome()`，不丢失老用户已保存的 `workbench_layout` 顺序；
  - 验收时必须进入首页编辑模式实测拖动换位、移入/移出侧栏、改宽、隐藏再恢复并**保存后刷新页面**确认。

---

## 5. 分阶段实施路线图（M0 – M6）

> 协作前提：先将 `github.com/tp-life/workbench` clone 至 `/home/tp/Work/workbench`，开发期在 `dashbord/go.mod` 临时配置 `replace github.com/tp-life/workbench => ../workbench`；每批次独立提交并停下来验收。

| 批次 | 改动仓 | 核心内容 | 退出标准（全部满足才进下一批） |
|---|---|---|---|
| **M0** | `dashbord` | ① `internal/webui` 改用内核 `wbwebui.Handler`（缩至 ~15 行）；② 将 `trending.go`、`weekly.go` 从 `internal/workspace` 拆为独立 `module.Module` | `go test -count=1 ./...` 全绿；首页 `github-trending`/`weekly-review` 编辑保存刷新正常；`SchemaVersion=27` 指纹不变 |
| **M1** | `workbench` + `dashbord` | ① 下沉 `internal/activity` → `workbench/activity` 并接入 `App`；② 补齐 `workbench/moduledata`（Blob 同步通道 + 兼容路由）并验证 `RecordsAdapter` 线协议等价后删 `internal/moduledata` 与 `module_records.go` | 两仓测试全绿；`module_data` 新旧双实例互同步二次上传 0 字节；SSE 断线重连/`hello`/`tasks` 回归通过；`check-kernel-boundary` 通过 |
| **M2** | `workbench` + `dashbord` | ① `internal/ai` + `ai_settings` 下沉至 `workbench/ai`（纯标准库实现 Anthropic/OpenAI/ASR/TTS，零重依赖），接入 `App.AI()`；② `@workbench/shell` 新增 `AISettingsPane`；③ `dashbord` 删除 `internal/ai` 与 `ai_settings.go`，收拢 `main.go` 重复 AI 适配器 | `workbench/ai` 单元与流式/TTS/ASR 测试全绿；旗舰 AI 问答/朗读/转写正常；`preferences` 同步 `"ai"` 项含凭据开关测试通过；`starter-app` 可直接调用 `app.AI()` |
| **M3** | `workbench` + `dashbord` | ① 下沉 `workbench/features`（开关 + 能力探测 + `CapGate`）；② 下沉 `workbench/apitokens`（可扩展作用域 + 扩展 CORS）；③ 内核 `PreferencesAdapter` 扩展框架；④ `@workbench/shell` 升级为可插拔分段设置中心（含 `APITokensPanel`/`ModuleDataExplorer`） | `api_tokens` 作用域/CORS 回归通过；`features` 开关与生命周期启停通过；`preferences` 全量双端同步回归通过；空白壳前端 gzip < 250 KiB |
| **M4** | `workbench` + `dashbord` | ① 将 `internal/plugins` + `internal/extconn` 完整宿主能力与同步适配器合入 `workbench/extensions`（Notes 走 Broker、AI 走 `app.AI()`、本机进程运维走接口注入）；② 通用前端插件运行时下沉 `@workbench/shell`；③ 删除 `internal/plugins`、`internal/extconn`、`adapters/{plugins,connectors}.go` | 现有插件 E2E（`make e2e-plugins`）、`examples/plugins/pomodoro-player`、`examples/connectors/*`、`plugins`/`connectors` 双端同步与快照恢复全部通过；`check-kernel-boundary` 零业务词 |
| **M5** | `workbench` + `dashbord` | ① 补齐 `workbench/workspace`（动态块、侧栏排序、`ExtraSummaries`、`SetLeadBlocks`），删除 `internal/workspace`；② 补齐 `workbench/core` 与 `workbench.App` 全部宿主扩展点（`WithExistingStore`、`WithAuthProvider`、`WithHealthExtender`、`WithOriginPolicy`、`WithAPIMiddleware`、`WithFeatureGate`、`WithSyncSettingsStore`） | `workbench` 全套单测 + `examples/schedule-workbench` + `starter-app` 全绿；桌面壳握手与 `events-token` 专项测试通过 |
| **M6** | `workbench` + `dashbord` | ① [cmd/dashbord/main.go](file:///home/tp/Work/dashbord/cmd/dashbord/main.go) 正式切换为 `workbench.New(...) → app.Register(...) → app.Run(ctx)`，删除 `internal/core`；② `workbench` 构建 3 个前端 tarball 并发布 `v0.2.0`；③ `dashbord` 及 19 个 `modules/*` 移除临时 `replace` 并锁定 `v0.2.0` | 全仓 `go test -count=1 ./...` 100% 全绿；19 个 `modules/*` 测试全绿；`make build`、`make build-next`、桌面端构建、`web` 构建、`make check-kernel-boundary` 全部通过；旧版二进制 ↔ 新版二进制双端同步二次 0 字节；真实 `dashbord.db` 拷贝启动零报错 |

---

## 6. 迁移完成后的 `dashbord/internal/` 最终形态

完成后，`dashbord/internal/` 中**不再存在任何与 `workbench` 重合的宿主骨架包**，只剩以下职责清晰的旗舰专有代码：

- `internal/store`：冻结的 `SchemaVersion = 27` 老库 DDL（`legacy_schema.go`）、模块 Store 工厂与跨模块弱引用桥接（`module_stores.go`）、旗舰专有表（`git_accounts`、`ssh_keys`、`host_actions`、`reading_chats`、`github_settings`、`connectors`）。
- `internal/integrations/{proxyd,tailscale}` + `internal/connector` + `internal/autostart`：旗舰本机运维与代理/组网集成。
- `internal/trending` + `internal/weekly`：旗舰专有工作台业务模块。
- `internal/broker` + `internal/events` + `internal/httpx`：极薄的旗舰强类型跨模块适配器、业务事件常量与 WebSocket 辅助。
- `internal/syncer`：旗舰 22 模块元数据与事件映射钩子 + 仅剩 3 个旗舰专属同步适配器（`hosts`、`proxyd`、`tailscale`）+ 旗舰 `Preferences` 扩展登记。
- `internal/webui`（~15 行）+ `internal/config`：旗舰前端嵌入与 `dashbord-next` 双开构建配置。

---

## 7. 主要风险与缓解措施

| 风险 | 影响 | 缓解措施 |
|---|---|---|
| 空白宿主前端包体膨胀（上限 250 KiB gzipped） | 插件管理 UI、设置中心、AI 表单全部进 `@workbench/shell` 可能撑大首屏 | 所有设置页签、扩展中心管理面板、插件运行时模块均采用动态 `import()` 懒加载，每次改动后由 `check-kernel-boundary` 自动门禁校验首屏包体 |
| 内核 Go 依赖膨胀或泄漏业务词 | 引入 `anthropic-sdk-go` 或遗留 `proxyd`/`notes`/`schedule` 字面量破坏内核纯净度 | `workbench/ai` 改用纯标准库调用 Anthropic/OpenAI；继续由 `scripts/check-kernel-boundary.mjs` 强制扫描 |
| 老库 `dashbord.db`（v27）与新库（`workbench.New`）表结构差异 | 旗舰切 `workbench.App` 后破坏已有用户数据库或指纹测试 | 通过 `WithExistingStore(wbStore)` 让旗舰继续由 `internal/store.Open()` 管理老库升级，`TestSchemaFingerprint` 作为每个批次的必跑红线 |
| `plugins`/`connectors`/`module_data`/`ai` 同步线协议偏差 | 造成双端循环推送或无法解密老设备 R2 数据 | 迁移只搬代码不改 entityType/entityID/JSON 字段名/加密 AAD；M1/M2/M4 每批均跑旧版二进制 ↔ 新版二进制互同步与二次 0 字节校验 |
| 桌面壳与浏览器扩展回归 | Tauri 启动握手失败或扩展剪藏报 403/CORS | 在 M3/M5 保留现有 `health_test.go`、`events_token_test.go`、`embed_origin_test.go` 与 `api_tokens` 作用域测试，全部迁入回归门禁 |
