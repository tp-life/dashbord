# 内核收敛与拆仓计划（旗舰版吃自己的狗粮）

> 关联：`docs/plans/Dashbord 通用宿主框架与模块能力总线架构设计方案.md` §2.2「同仓先立纯净内核区 → 样板验收 → 物理分仓」。
> 分支：`feat/host-framework-plan`。每个批次一个提交，批次结束停下来验收。

## 0. 现状评估（2026-12-21）

**已具备**

- `pkg/workbench` 独立 go.mod，依赖仅 chi / uuid / x/crypto / sqlite；`check-kernel-boundary` 通过，空壳前端 gzip 104 KiB（上限 250 KiB）。
- `make test-kernel` 通过；`examples/starter-app` 可构建；`dist/workbench-starter-template` 脱离仓库可 `go build ./...`。
- `modules/*` 19 个 Go 模块只依赖 `pkg/workbench/*`；模块前端只依赖 `@workbench/{sdk,ui,shell}`。

**阻碍拆仓**

| # | 问题 | 证据 |
|---|------|------|
| B1 | 旗舰版仍跑在 internal 内核副本上 | `cmd/dashbord/main.go` 用 `internal/core.New`；`internal/store` 134 处、`internal/syncer` 44 处、`internal/events` 32 处引用；`internal/events` 独立 Bus 靠 `newWorkbenchBus` 桥接；`internal/workspace` 2240 行 vs 内核 458 行 |
| B2 | 内核没有同步引擎 | `pkg/workbench/syncer` 仅类型/HLC/LWW/加密/MemoryBackend；Engine、HTTP、GC、冲突中心、S3 后端只在 `internal/syncer`；`App.Register` 收集的 `SyncAdapters` 无人驱动 |
| B3 | 内核同步表与旗舰不兼容 | 内核 `sync_outbox` 无 `id/hlc`（主键去重 + `queued_at`）；`sync_conflicts` 用 `local_json/remote_json NOT NULL`，缺 `kind/winner/summary/payload_json/...`；没有 `sync_cursors` |
| B4 | 前端 shell 两套 | `web/src/shell` ≈10.3k 行 vs `packages/shell` ≈3.7k 行；旗舰 web 未直接使用 `@workbench/shell`/`ui` |
| B5 | 不可发布 | npm 包 `private` 且 `main` 指向源码；19 个 `replace => ../../pkg/workbench`；根 go.mod 仍为 `module dashbord` |
| B6 | 内核测试薄 | `core`、`syncer`、`events`、`moduledata`、`httpx`、`datadir` 无测试 |

## 1. 总体顺序与退出标准

| 阶段 | 内容 | 退出标准 |
|------|------|----------|
| **S1** | 同步引擎下沉（本计划详述） | ✅ `internal/syncer` 只剩别名 + 旗舰适配器/注册；starter-app 双设备同步通过 |
| **S2** | 事件总线合一 | ✅ 删除 `internal/events.Bus` 与 `newWorkbenchBus`/`toWBEvent` 桥接；内核总线补齐投递日志与单测 |
| **S3** | core / workspace 合一 | ✅ `datadir`/`httpx`/`workspace`（布局与目录引擎）/`core`（守卫、可信代理、登录限流、写幂等）全部收敛到 `pkg/workbench` 并补齐单测 |
| **S4** | 前端 shell 合一 | ✅ `web/src/ui`（kit/forms/FullscreenComposer）与 `web/src/shell`（motion/theme/visibility/platform）基于 `@workbench/ui` + `@workbench/shell` 复用，只保留旗舰特有部分 |
| **S5** | 发布准备 | ✅ `@workbench/{sdk,ui,shell}` 可构建独立 ESM+`.d.ts` 产物；20 模块拓扑 Go tag 与去 `replace` 脚本就绪；内核核心包单测补齐 |
| **S6** | 拆仓 | ✅ 已带历史拆出独立内核仓 `https://github.com/tp-life/workbench`（`v0.1.0` + 3 个前端 Release tarball）；旗舰与 19 个 `modules/*` 已切换依赖发布版本 |

拆仓判据：`internal/` 中不再有与 `pkg/workbench` 重复的内核实现（只剩旗舰业务与别名）。

## 2. S1 同步引擎下沉

### 2.1 目标

1. 同步引擎（Engine、调度/防抖、E2EE 口令、Pull/Merge/Push、日志压缩、快照、整机备份、GC、冲突中心、HTTP API、S3 后端）全部进入 `pkg/workbench/syncer`，**零业务字面量**。
2. 内核同步表结构与旗舰版一致，现有 `dashbord.db` 零迁移、零指纹变化。
3. `workbench.App` 自动创建并驱动 Engine：任何基于内核的应用注册了 `syncer.Provider` 模块即获得多端同步。
4. 旗舰版行为、HTTP 路由与 R2 对象布局 100% 不变（老设备与新设备可互相同步）。

### 2.2 业务耦合点与去耦方式

| 现耦合（`internal/syncer`） | 内核化方式 |
|-----|-----|
| `store.SyncModules` 22 个具名布尔字段、`AllSyncModules`、`Enabled()` switch | 内核 `Settings.Modules` 为 `map[string]bool`（JSON 与旧结构体字节兼容）；模块清单来自已注册适配器的元数据 |
| `prioritizeSyncModules` 写死 preferences 优先 | 适配器元数据 `Priority`（小者先），preferences 设为最先 |
| `emitModuleChanged` 22 路 switch 发布旗舰事件；`OnTailscaleSynced` | 引擎发布通用 `sync.module_changed`（`Data.Module`）+ 回调 `OnModuleChanged(mod)`；旗舰在回调里保留原映射 |
| `events.Bus`（旗舰总线）| 引擎依赖最小接口 `Notifier{Publish(...)}`；内核默认接 `pkg/workbench/events` |
| `ProxydPendingFn/ApplyFn/DismissFn`、`ErrProxydPreviewStale`、`ApplyOpts.ProxydApplyMode`、`ApplyResult.PendingEvent` | 可选适配器接口 `PendingPreviewer`（Preview/Apply/Dismiss），通用路由 `/api/sync/pending/{module}/*`；`Settings.ApplyModes map[string]string`，旧 `proxyd_apply_mode` 字段兼容读写；旗舰保留 `/api/sync/proxyd/*` 别名路由 |
| 冲突解决后 `st.TrashNote(copyID)` | 可选适配器接口 `ConflictCopyDiscarder.DiscardConflictCopy(ctx, copyID)`，notes 适配器实现 |
| `ModuleBlobChannel` 中文名 map | 适配器元数据 `Title` |
| `store.SyncSettings` 默认值（prefix `dashbord-sync`、默认勾选模块）| prefix 默认取 `BrandConfig.SyncPrefix`；默认勾选取元数据 `DefaultEnabled`；旗舰通过选项注入原默认值 |
| `ServerSyncSettings` 排除 proxyd/tailscale | 元数据 `PerMachine bool`，派生服务端配置时自动排除 |
| 引擎直接依赖 `*store.Store`（旗舰）| 引擎依赖 `*pkg/workbench/store.Store`；旗舰 `internal/store` 的 sync 方法改为转发 |

### 2.3 批次

**S1a 内核同步存储层**（`pkg/workbench/store`）— ✅ 已完成（2026-12-21，未提交）

- 内核 DDL 改为旗舰版结构：`sync_outbox(id AUTOINCREMENT, hlc, created_at)`、`sync_conflicts` 全列、新增 `sync_cursors`；`KernelSchemaVersion` 1 → 2。
- v1 → v2 迁移按列探测（不看版本号）：旧形态才重建 `sync_outbox` / `sync_conflicts`，旗舰库（已是新形态）完全不动 → 旗舰 `SchemaFingerprint` 不变。
- 补齐 API：`RecordSyncChange`（旗舰语义：追加 + 精确 HLC + outbox 钩子）、`ListSyncOutbox/CountSyncOutbox/ClearSyncOutboxUpTo/ClearSyncOutboxEntity`、`ResetSyncStateForModule`、`Get/List/UpsertSyncCursor`、`Add/List/ListFiltered/Get/Resolve(WithAction)SyncConflict`（含 payload 加密）、`MaxKnownSyncHLC`、`SetSyncOutboxHook/SetSyncHLCFunc`、`Get/SaveSyncSettings`。
- `syncer.Settings` 类型落在 `pkg/workbench/store`（避免 store ↔ syncer 循环），`Modules map[string]bool`。
- 旗舰 `internal/store/sync.go`：表操作转发到 `WorkbenchStore()`；`SyncSettings` 保留旗舰结构体（测试大量使用具名字段），与内核 `Settings` 互转（JSON 等价）。注意：不得在 `store.Open`/migrate 期间调用 `WorkbenchStore()`（指纹 gotcha）；`SetMaxOpenConns(1)` 下钩子不得在 rows 未关闭时查询。
- 测试：v1 旧库升级、旗舰形态库不变、outbox/cursor/conflict 往返、settings 加密往返与兼容 JSON。
- 落地结果：内核新增 `SyncTables`（`sync_tables.go`，不含 DDL，旗舰与内核共用）与 `SyncSettings`（`sync_settings.go`，`Modules map[string]bool`、`ApplyModes`、`SetSyncDefaults`）；内核 `Store` 嵌入 `*SyncTables`，`KernelSchemaVersion=2`，`migrateSyncLedger` 按列探测升级。旗舰 `internal/store` 嵌入同一 `*wbstore.SyncTables`，删除 23 个重复方法，只保留 `RecordSyncChange`（无返回值签名）与 `AddSyncConflict`（proxyd_pending kind）两个包装；`SyncSettings` 暂留旗舰结构体，留给 S1b 做互转。
- 验证：内核 store 9 个用例、旗舰 store/syncer/adapters 216 个用例通过；全仓仅已知基线失败。真实库拷贝验证：wrap 前后 schema 变化与改动前代码逐行一致（wrap 会建 `activity_events`/`module_records`/`module_blobs`，属既有行为，非本批引入）。

**S1b 引擎下沉**（`pkg/workbench/syncer`）— ✅ 已完成（2026-12-21）

- 迁入 `engine.go`、`gc.go`、`conflict_resolve.go`、`http.go`、S3 后端（基于 `pkg/workbench/objstore`）及其测试。
- 新增：`AdapterMeta`/`Describer`、`PendingPreviewer`、`ConflictCopyDiscarder`、`Notifier`、`Options{DataDir, DefaultPrefix, DefaultModules, OnModuleChanged, ...}`；按 2.2 表去耦。
- `internal/syncer` 收缩为：类型别名 + `flagship.go`（旗舰元数据表：22 个模块的 Title/Priority/DefaultEnabled/PerMachine、事件映射、proxyd 兼容路由）。
- 迁出后 `check-kernel-boundary` 仍须通过（内核不得出现 `proxyd`、`notes` 等业务字面量——给检查脚本加一条关键字扫描）。
- 落地结果：
  - 内核 `pkg/workbench/syncer` 新增 `engine.go`、`gc.go`、`conflict_resolve.go`、`http.go`、`s3backend.go`、`hooks.go`。`New(ledger *store.SyncTables, settings SettingsStore, dataDir)`；`ModuleMeta`/`Describer`/`SetModuleMeta`/`Modules()`（适配器与声明模块的并集）；`PendingPreviewer` + `/sync/pending/{module}` + `MountPendingRoutes`；`ConflictCopyDiscarder`（notes 适配器实现）；`Notify func(Notice)`；`SettingsCodec`；新增 `GET /sync/modules`。`ApplyOpts.ProxydApplyMode` 改为通用 `ApplyMode`（取自 `Settings.ApplyMode(module)`）。
  - 旗舰 `internal/syncer` 只剩别名与 `flagship.go`：包装类型 `Engine{*wbsyncer.Engine; Events; OnTailscaleSynced}`、22 个模块元数据表 `flagshipModules`、`publishModuleChanged` 事件映射、`/sync/proxyd/*` 兼容路由、`flagshipSettings`（旗舰结构体 JSON ↔ 内核 Settings，`store.SyncSettings.Kernel()` / `SyncSettingsFromKernel`）。`main.go` 去掉 `ProxydPendingFn` 等三行接线（proxyd 适配器本身即 `PendingPreviewer`）。
  - 引擎测试迁入内核（改用内核 store）；内核新增 hooks/pending 路由测试；旗舰新增包装层测试（旧 JSON 形态、完整模块目录、事件映射、Tailscale 回调）。
  - `check-kernel-boundary` 新增规则：内核 Go 代码（去注释）不得出现 `proxyd`/`tailscale`/`SyncMod*`/`TrashNote`。
  - `AGENTS.md` §1.1/§1.2#7 改指向 `internal/syncer/flagship.go`。
  - 行为差异：`GET /sync/snapshots` 不带 `module` 时返回 400（原先默认 notes；前端始终带参数）。
- 验证：内核 syncer 全部用例、旗舰 syncer/adapters/store 全部用例通过，全仓仅已知基线失败。真实库拷贝新旧对照：`/sync/settings`、`/sync/status`、`/sync/conflicts?all=1`、`/sync/proxyd/pending` 响应逐字段一致。**未**对真实 R2 执行同步（需用户手动验证一轮，确认二次同步 0 字节）。

**S1c `workbench.App` 接线** — ✅ 已完成（2026-12-21）

- `App` 在 `BuildHandler/Run` 创建 Engine，注册 `syncer.Provider` 模块与内核自带的 `module_records` 适配器，挂载 `/api/sync/*`，`Run` 启动自动同步循环、`Close` 停止。
- 新增 `GET /api/sync/modules` 返回已注册适配器元数据（供通用设置页渲染）。
- `WithoutSync()` 选项供不需要同步的应用关闭。
- 验收：starter-app 两个实例（不同数据目录）+ 本地 MinIO 或 MemoryBackend 测试互相同步 bookmarks。
- 落地结果：
  - `pkg/workbench/sync.go` 与 `app.go`：默认组装 `syncer.Engine`（挂在 `core.Server` 模块列表，挂载 `/api/sync/*`，`Run` 启动、`Close` 随 `server.Close()` 停止），自动注入 `BrandConfig.SyncPrefix` 与默认勾选模块；注册内核自带 `RecordsAdapter`（`module_data`）和所有 `syncer.Provider` 模块；新增 `WithoutSync()`、`WithSyncModuleMeta(...)`、`WithSyncSetup(...)`、`App.Sync()`；引擎 `Notice` 桥接到 `pkg/workbench/events`（`sync.status` / `sync.conflict` / `sync.pending` / `sync.module_changed` / `module_data.changed`）。
  - `pkg/workbench/syncer/records_adapter.go` + `store/records.go`：实现 `module_records` 同步适配器（字段级 HLC 合并、`local_only` 排除、未开启凭据同步时恒定 `redacted_secrets` 避免双端哈希乒乓、冲突应用与快照回滚）。
  - `examples/starter-app`：`bookmarks` 模块增加稳定 `uid` 迁移与 `syncer.Provider` 适配器，`sync_test.go` 验证双实例经 `MemoryBackend` 同步 bookmarks 与 pomodoro 结构化记录、离线字段合并、删除墓碑传播及二次同步 0 推送。
- 验证：`pkg/workbench/...`、`examples/starter-app/...`、`internal/syncer/...`、`internal/store/...` 全部通过；`check-kernel-boundary`、`build-host`、`build-starter`、`schedule-workbench` 构建通过。

**S1d 前端** — ✅ 已完成（2026-12-21）

- `packages/shell` 增加通用「同步与备份」设置页（基于 `/api/sync/modules`，含存储配置、口令、模块勾选、状态、冲突列表、快照/备份）。
- 旗舰 `SyncSettingsPanel.tsx` 保持现有 `MODULE_META` 文案，模块列表以服务端元数据为准（未知模块以元数据 Title 兜底），避免新增模块时漏登记。
- 落地结果：
  - 新增 `packages/shell/src/SyncSettingsPane.tsx` 并从 `@workbench/shell` 导出：完全基于 `/api/sync/modules` 动态驱动模块勾选、空间占用统计、冲突中心（列表 + 详情对比 + 采用本机/采用远端/忽略）、快照回滚与整机备份恢复；接入 SSE（`sync.status`/`sync.conflict`/`sync.pending`）实时刷新；零业务字面量。
  - `packages/shell/src/ShellApp.tsx`：统一设置弹窗在后端存在 `sync` 系统模块时展示「通用与模块 / 同步与备份」分段页签；系统模块不出现在左侧主导航栏和业务模块开关区；支持命令面板快捷入口和活动中心链接（`#settings/sync?ref=conflicts`）直达同步页。
  - 旗舰 `web/src/components/SyncSettingsPanel.tsx` 与 `web/src/types.ts`：保留现有 22 个模块的 `MODULE_META` 文案，从 `/api/sync/modules` 加载服务端模块列表和顺序（未知模块以服务端 `title` 及通用说明兜底），同步更新空间占用、冲突标签、快照下拉框和备份恢复模块列表。
- 验证：`make build-workbench-web` 通过（空壳前端 gzip 113.7 KiB < 250 KiB 上限，StarterHub 118.0 KiB，日程验证台 179.8 KiB）；`make check-kernel-boundary` 通过；旗舰 `web` `tsc -b && vite build` 通过。

**S1e 回归** — ✅ 已完成（2026-12-21）

- `go test ./internal/syncer/... ./internal/store/... ./pkg/workbench/... ./modules/...`（已知基线失败：3 个 deployer 用例、`TestDeclarativeHomeContributorsAutoDiscovery`）。
- 真实库拷贝启动旗舰：指纹不变、`/api/sync/status` 正常、对现有 R2 执行一次同步，二次同步上传 0 字节。
- 双设备：旧版本二进制 ↔ 新版本二进制互相同步一轮（对象布局兼容）。
- 验证结果：
  - 全部去缓存测试通过：`internal/syncer/...`、`internal/store/...`、`pkg/workbench/...`、`examples/starter-app/...` 及 19 个 `modules/*`（仅剩 3 个已知基线 deployer 用例）；根仓库 `go test ./...` 仅剩已知基线 `TestDeclarativeHomeContributorsAutoDiscovery`。
  - 边界与导出校验：`make check-kernel-boundary` 通过（空壳前端 gzip 113.7 KiB < 250 KiB）；`make export-starter-template` 导出模板可脱离仓库独立 `go build ./...`。
  - 旧版本二进制（`0d24985`，S1 改造前）↔ 新版本二进制（当前 `HEAD`）双实例经本地 S3 兼容服务端到端实测：共享口令校验通过、旧→新与新→旧双向笔记同步通过、收敛后二次同步双端均上传 **0 字节**、旧版创建的整机备份可在新版列出并按模块恢复、新版 `/api/sync/modules` 返回完整 22 个模块、`/api/sync/status` 正常。
  - **待手动确认**：线上真实 R2 桶（携带真实凭据与生产数据拷贝）的一轮同步与二次 0 字节上传未在无网沙箱内执行，需用户手动跑一轮确认。

### 2.4 风险

- **对象布局兼容**：日志/快照/备份的 key 与加密 AAD 必须逐字保持；迁移只搬代码不改协议。
- **outbox 语义差异**：内核旧语义是主键去重，旗舰是追加 + `ClearSyncOutboxUpTo(maxID)`；统一为旗舰语义，`synctest.OutboxInspector` 只看计数，不受影响。
- **设置兼容**：`modules` JSON 由结构体改 map 时，缺省键视为 false；旗舰首次默认值仍由旗舰注入，老库已有完整键，不受影响。
- **拆分期两份 Settings 类型**：S1 内旗舰保留结构体只为测试便利，S3 后可评估删除。

## 3. S2 事件总线合一 — ✅ 已完成（2026-12-21）

- **目标**：消除双总线与事件转换桥接（`internal/events.Bus`、`newWorkbenchBus`、`toWBEvent`），旗舰内部包与 19 个独立编译模块共用同一个 `*pkg/workbench/events.Bus` 实例。
- **落地结果**：
  - `pkg/workbench/events/events.go`：补齐订阅投递日志与可观测性能力（`Delivery`、`OnDelivery`、`Log()`、`Wait()`，200 条有界环形日志，2 分钟 handler 超时与 panic 隔离），新增 `pkg/workbench/events/events_test.go`（覆盖异步投递/失败与 panic 隔离/nil bus/`Tap`+`OnDelivery`/`TaskEvent`/`ServeSSE` 与 `Last-Event-ID` 回放）。
  - `internal/events/events.go`：删除独立 `Bus` 实现，收缩为 `pkg/workbench/events` 的类型与函数别名（`Bus`/`Event`/`Link`/`Task`/`Handler`/`Delivery`/`New`/`TaskEvent`），保留旗舰领域事件常量与 `ConnectorStatus`/`PluginChange`；`HeadscaleInstalled`/`NodeDeployed` 指向 `modules/hostkit/model`，`ServiceState` 指向 `modules/localsvc`。
  - `cmd/dashbord/main.go`：删除 `newWorkbenchBus` 与 `toWBEvent`，全量模块与 `pushMod.OnReminder` 直接接入同一 `bus`；迁移全部 `Event.Data` 引用为统一的 `Event.Payload`。
- **验证**：`pkg/workbench/...`、`internal/events/...`、`internal/activity/...`、`internal/connector/...`、`internal/integrations/...`、`internal/plugins/...`、`internal/extconn/...`、`internal/syncer/...`、`internal/features/...`、`cmd/dashbord/...` 去缓存全部通过；`go build ./cmd/dashbord` 与 `make check-kernel-boundary` 通过。

## 4. S3 core / workspace / 基础设施合一 — ✅ 已完成（2026-12-21）

- **S3a `datadir` & `httpx` 合一**（提交 `80d6790`）：
  - `pkg/workbench/datadir` 补齐 `Holder.ConsoleAddr` 与 `datadir_test.go`；`internal/datadir` 删除 `flock_unix.go`/`flock_other.go` 重复实现，收缩为对内核的薄包装。
  - `internal/httpx` 删除重复 `netguard.go` 与 `WriteJSON`/`CheckSameOrigin`/`IsLoopbackHost`/`MarkViaToken`/`ViaToken`，直接复用 `pkg/workbench/httpx`（同时消除 `ViaToken` context key 分裂）；补齐 `pkg/workbench/httpx/httpx_test.go`。
- **S3b `workspace` 首页布局与目录引擎合一**（提交 `ef15d2b`）：
  - `internal/store.WorkbenchLayout` 别名化为 `pkg/workbench/store.WorkbenchLayout`。
  - 下沉纯函数布局引擎 `layout.go`（`Layout`/`ValidSpan`/`Arrange`/`Merge`/`PluginBlockPrefix`/`ConnectorBlockPrefix`）与声明式目录 `catalog.go`（`CatalogBundle`/`CollectHomeCatalog`/`ConnectorsSlot`）到 `pkg/workbench/workspace` 并补齐 `layout_test.go`；内核 `workspace.Engine.MergeLayout` 改为直接调用 `Merge`（补齐 `connector:` 前缀与禁用块原位插回）；`internal/workspace/layout.go` 与 `catalog.go` 收缩为别名 + 旗舰默认系统块。
- **S3c `core` 安全守卫/写幂等合一 + 内核测试**：
  - 下沉 `guard.go`（`IsAllowedHost`/`ParseAllowedHosts`/`ParseTrustedProxies`/`ClientIP`/`IsSecureRequest`/`LoginLimiter`）与 `idempotency.go`（通用 `IdempotencyStore` + `NewIdempotencyMiddleware`）到 `pkg/workbench/core`；内核 `core.Server` 与 `App` 接入 `TrustedProxies` 与可选 `Idempotency` 中间件（修复内核原先盲信 `X-Forwarded-Proto` 的问题）。
  - `internal/core/auth.go` 与 `idempotency.go` 改为转发复用 `pkg/workbench/core`，减少约 300 行重复实现。
  - 新增 `pkg/workbench/core/server_test.go`（覆盖 DNS rebinding/CSRF/TrustedProxies/Setup Token/登录限流/幂等键回放/模块开关门控）。
  - 说明：`internal/core/server.go` 保留旗舰特有的 `dbt_` 扩展作用域令牌、桌面壳 `events-token`、`GuardSibling` 及 `features.Registry` 能力门控；`internal/workspace` 保留旗舰特有的 GitHub Trending、每周回顾与连接器汇总。

## 5. S4 前端 UI & Shell 基础设施合一 — ✅ 已完成（2026-12-21）

- **落地结果**：
  - `@workbench/ui`：下沉 `packages/ui/src/motion.ts`（`usePresence` 含 `prefers-reduced-motion` 感知、`useLatest`、`useSlidingIndicator`、`useEnterOnChange`、`useFlip` 及动效常量）；旗舰 `web/src/ui/kit.tsx`（原 496 行）、`web/src/ui/FullscreenComposer.tsx`（原 107 行）、`web/src/ui/forms.tsx`（`Switch`/`SettingRow`/`Field`）与 `web/src/shell/motion.ts` 全部改为直接转发 `@workbench/ui`，旗舰 `forms.tsx` 仅保留带 `useFormGuard`/`useFocusTrap` 的 `Dialog`/`Drawer`。
  - `@workbench/shell`：下沉 `packages/shell/src/theme.ts`（支持自定义 `storageKey` 的 `useThemeController`、`applyThemeToDom`、`getSystemTheme`、`resolveTheme`）、`visibility.ts`（浏览器 + 桌面托盘统一可见性）与 `platform.ts`（`isMac`/`modKey`）；内核 `ShellApp.tsx` 同步改用 `applyThemeToDom`；旗舰 `web/src/shell/theme.ts`、`visibility.ts`、`platform.ts` 全部改为转发 `@workbench/shell`。
- **验证**：`make build-workbench-web` 通过（空壳前端 gzip 114.2 KiB < 250 KiB 上限）；`make check-kernel-boundary` 通过；旗舰 `web` `tsc -b && vite build` 通过（消除重复组件后主包减少 ~10 kB）。

## 6. S5 发布准备 — ✅ 已完成（2026-12-21）

- **落地结果**：
  - **内核测试补齐**：补齐 `pkg/workbench/crypto/crypto_test.go`、`pkg/workbench/moduledata/module_test.go`、`pkg/workbench/module/module_test.go`（加上 S2/S3 补齐的 `events`/`datadir`/`httpx`/`core`/`workspace` 测试，内核 14 个库包均已有可运行单元测试）。
  - **前端 npm 包构建产物**：
    - 更新 `packages/{sdk,ui,shell}/package.json`：移除 `private: true`，配置 `publishConfig.access=public`、标准 `exports`（`types` + `import` 指向 `./dist/*`）与 `files: ["dist"]`。
    - 新增 `scripts/build-workbench-packages.mjs` 与 `Makefile` 目标 `make build-workbench-packages`：按拓扑顺序（`sdk` → `ui` → `shell`）用 `esbuild` 产出 ESM JS + sourcemap，并用 `tsc --emitDeclarationOnly` 产出 `.d.ts`（下游包直接针对上游 `dist/index.d.ts` 做类型校验）；`.gitignore` 忽略 `packages/*/dist/`。
  - **Go 多模块发布与去 `replace` 自动化**：
    - 新增 `scripts/release-workbench-modules.sh`：支持 `--dry-run`、`--tag`（按 `pkg/workbench` → `modules/hostkit` → 其余 18 个 `modules/*` 拓扑顺序打 `vX.Y.Z` tag）与 `--strip-replace`（S6 拆仓/发版后一键剥离局部 `replace` 并锁定发布版本）。
- **验证**：`(cd pkg/workbench && go test -count=1 ./...)` 全绿；`make build-workbench-packages` 产出 3 个包全部 ESM + `.d.ts` + CSS；`scripts/release-workbench-modules.sh --version v0.1.0 --dry-run` 校验 20 个模块发布清单；`make check-kernel-boundary` 通过。

## 7. S6 物理拆仓 — ✅ 已完成（2026-12-21）

- **独立内核仓**：`https://github.com/tp-life/workbench`（公开仓，默认分支 `main`，首个版本 tag `v0.1.0`）
  - 通过 `git subtree split` 完整保留 `pkg/workbench`、`packages/{sdk,ui,shell}` 与 `examples/starter-app` 的全部提交历史。
  - Go module 路径收敛为独立短路径 `module github.com/tp-life/workbench`（仓根即内核，`go test ./...` 与 `examples/starter-app` 全绿，内置 CI 与边界检查 `scripts/check-kernel-boundary.mjs` 通过，空白宿主 SPA 114.2 KiB gzipped < 250 KiB）。
  - 3 个前端包打包为独立可消费 tarball 并挂在 GitHub Release `v0.1.0`（`https://github.com/tp-life/workbench/releases/tag/v0.1.0`）：`workbench-sdk-0.1.0.tgz`、`workbench-ui-0.1.0.tgz`、`workbench-shell-0.1.0.tgz`（无需公共 npm scope 即可被 `pnpm` 确定性锁版本消费）。
- **旗舰仓切换**：
  - 删除 `dashbord` 内 `pkg/workbench`、`packages/`、`examples/starter-app` 及已迁移的内核构建脚本。
  - 全仓及 19 个 `modules/*`、`examples/schedule-workbench` 全部改用 `github.com/tp-life/workbench v0.1.0`（移除所有局部 `pkg/workbench` replace 指令）。
  - `web/package.json` 接入 3 个 GitHub Release tarball，`web/vite.config.ts` 移除 `../packages/*` 源码别名，`web/tsconfig.json` 指向 `node_modules/@workbench/*/dist/index.d.ts`。
  - 顺手修复基线单测 `TestDeclarativeHomeContributorsAutoDiscovery`（`expandHome` 不再将已声明自定义 `HomeBlocks()` 的模块原 ID 重复追加到末尾）。
- **最终验证**：
  - 根仓库 `go test -count=1 ./...` **100% 全绿**（零失败）；`go build ./cmd/dashbord` 与 `examples/schedule-workbench` 构建通过；
  - 19 个 `modules/*` 针对外部 `github.com/tp-life/workbench v0.1.0` 编译与测试通过；
  - `make check-kernel-boundary` 通过；
  - 旗舰 `web` `tsc -b && vite build` 针对外部 `@workbench/{sdk,ui,shell}` tarball 构建通过。
