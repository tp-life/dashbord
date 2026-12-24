# Dashbord 项目开发规则

## 1. 新增或修改功能必须处理多端同步（强制）

凡是新增功能、修改数据模型（新增/变更 SQLite 表或字段、`app_settings` 键、外部集成配置）或新增持久化用户偏好，**必须在设计与实现阶段同步完成多端同步与备份评估**，不允许事后遗漏。

### 1.1 同步归属决策（三选一，必须显式明确）

1. **纳入现有同步模块**：属于 `notes`、`schedule`、`projects`、`rss`、`market`、`hosts`、`proxyd`、`tailscale`、`preferences` 之一的便携配置或用户数据，直接接入对应适配器。
2. **新增独立同步模块**：属于独立业务域（如 FRP 穿透、部署实例等），需在 `internal/store/sync.go`（`AllSyncModules` 决定展示顺序）、模块自身的 `SyncAdapter()` 与 `syncer.MetaProvider`（`SyncMeta()`：标题、默认勾选、优先级、是否本机专属、Blob 通道；App 注册时自动收集，`main.go` 不再逐个登记；宿主自有模块才写在 `internal/syncer/flagship.go` 的 `hostModules`）、`internal/syncer/adapters/`、`web/src/components/settings/SyncPane.tsx`（`SYNC_MODULE_COPY` 文案；同步设置页本体是内核 `@workbench/shell/settings` 的 `SyncSettingsPane`）同步登记开关与适配器。
3. **明确排除（不同步）**：仅限本机绑定路径、运行态探活指标、可再生缓存（`cache.db` / 内存缓存）、本机服务/进程状态、活动/通知流水、或本机加密密钥与磁盘私钥文件；必须在代码注释或方案文档中注明排除原因。

### 1.2 接入同步的实现检查清单

将新数据纳入同步时，以下 8 项必须逐一落实：

1. **Outbox 写入钩子一致**：所有本地用户发起的写操作（增/改/删/排序/开关/批量修改）均须调用 `s.RecordSyncChange(module, entityType, entityID, deleted)`；且传入的 `entityID` 必须与适配器 `ExportAll` / `sync_state` 使用的 `EntityID` **完全一致**（例如使用自然键 UUIDv5 时必须传同一键，禁止混用本地自增/随机 ID，否则会导致 `local_dirty` 失效或产生幽灵墓碑）。
2. **严格防回环（No Re-Emit）**：供同步引擎调用的 `SyncUpsert*` / `SyncDelete*` / `SyncSave*` 方法**严禁**调用 `RecordSyncChange`；导出 payload 须做规范化并剔除运行态/本机字段，确保同步收敛后二次同步上传 **0 字节**。
3. **跨模块弱引用与级联安全**：不依赖跨模块 SQLite 硬外键；业务层更新校验对跨模块引用仅在新建或变更引用目标时校验（`old == nil || newID != old.ID`），允许保留远端同步过来的悬空 ID；评估 `ON DELETE CASCADE` 是否会误删未同步表的本地数据。
4. **凭据与本机路径隔离**：密码、私钥、API Token 等敏感字段必须受 `opts.IncludeCredentials`（`sync_credentials` 开关）控制，关闭时不得上传敏感字段且远端合入时保留本机已有凭据；涉及本机路径时须做 `~/` 归一化或单独提供不同步的本机覆盖表，严禁自动读取并上传本机 `~/.ssh/` 等磁盘私钥文件。
5. **离线并发与确定性收敛**：`ApplyRemote` 在 `base != nil && base.LocalDirty` 时不得仅凭远端 HLC 大于旧 `base.BaseHLC` 就盲目覆盖较新的未推送本地改动；含子集合或多独立状态字段的实体优先按字段/子项合并，重复生成类实体（如周期任务下一期、冲突副本）须考虑确定性 ID 以防双端离线重复生成。
6. **快照与整机备份往返**：同步完善适配器的 `ExportAll`、`ExportEntity`、`ApplyRemote`、`RestoreSnapshot`，确保模块时间点回滚与整机按模块恢复均可完整还原且不丢子数据。
7. **实时刷新（SSE）与 UI 文案同步**：在模块的 `SyncRefreshEvents()` 声明对应刷新事件（宿主自有模块在 `internal/syncer/flagship.go` 的 `publishModuleChanged`；`cmd/dashbord` 的 `TestSyncCatalogMatchesPreRegistrySnapshot` 比对清单快照，有意变更时同步更新 `testdata/sync_catalog.golden.json`）（同步引擎本体在 `github.com/tp-life/workbench/syncer`，只上报通用 `Notice`，不得写入业务模块名），并在前端模块监听刷新；同步更新 `web/src/components/settings/SyncPane.tsx`（`SYNC_MODULE_COPY` 的包含/排除说明；模块专属的设置项经 `renderModuleExtra` 挂在模块行下）。
8. **同步回归测试**：在 `internal/syncer/adapters/*_test.go` 补充双设备模拟同步测试，至少覆盖：双向增删改同步、跨模块弱引用、离线并发冲突、二次同步 0 字节防回环、以及快照/整机备份恢复往返。

## 2. 新增首页（工作台）组件必须前后端同时登记（强制）

首页布局（排序、拖动、侧栏、宽度、隐藏）由后端 `/api/workspace/layout` 统一合并保存：`Merge` 只保留 `knownHome()` / `visibleHome()` 认识的块 ID，**未登记的 ID 会在保存时被静默丢弃**，表现为该组件在编辑模式下可以拖动，但保存或刷新后又回到默认位置（“今日专注”等多个组件都出现过此问题）。

新增首页组件时，以下各项必须同时落实：

1. **前端注册**：在 `web/src/workbench/homeRegistry.tsx` 的 `BUILTIN_REGISTRATIONS` 中登记（首页本体是内核 `@workbench/shell` 的 `HomeModule`，旗舰只登记块）：`priority` 决定默认顺序，依附模块的块用 `requiresFeature`（或 `requiresSummary`）随功能显隐。开始使用等置顶块在 `web/src/workbench/homeConfig.tsx` 的 `leadBlock`。用 `createWorkbenchApp` 的发行版也可在模块声明的 `homeBlocks` 中登记。
2. **后端登记（最容易遗漏）**：在所属模块的 `HomeBlocks()`（`module.HomeContributor`）或 `cmd/dashbord/home.go` 的 `homeSystemBlocks()` 中加入**完全相同的 `<id>`**：`Priority` 与前端 `priority` 次序一致、`FeatureID` 与前端所属 feature 一致、默认放在右侧栏的设 `DefaultSide`、置顶块设 `Lead`；`cmd/dashbord/main.go` 的 `CollectHomeCatalog` 据此生成 `defaultHomeOrder` / `defaultHomeSide` / `defaultBlockFeature`。`go test ./cmd/dashbord -run TestFrontend` 会核对前后端的块 ID、次序与 feature，必须通过。
3. **验收**：进入首页编辑模式，对新组件分别执行拖动换位、拖入/拖出右侧栏、调整宽度、隐藏再恢复，**保存后刷新页面**确认布局保持；不得只验证编辑态下的拖动效果。
4. **同步**：首页布局随 `preferences` 模块同步，新增块 ID 无需单独接入同步，但须确认第 1 节的归属判断（组件自身的数据按其业务模块处理）。

## 3. 数据库表变更只走模块迁移（强制）

模块的表只有一个来源：模块自己的 `Migrations()`。旗舰把它们交给内核在模块注册时执行；`internal/store` 的旧 DDL（`legacy_schema.go`、`migrate_*`）冻结在 schema 29，只负责把旧库升级上来（`docs/plans/host-assembly.md` B5.1）。

1. **改模块表**：在该模块的 `Migrations()` 追加新版本（v2 起），不要改已发布的版本，也不要再改 `legacy_schema.go` 或升 `store.SchemaVersion`。`SchemaVersion` 和旧 DDL 只用于宿主自有表（`app_settings`、`sync_*`、`plugins` 等）。
2. **缓存表**（可再生、不同步）写在迁移的 `CacheUpSQL`：旗舰会在 `cache.db` 执行，没有缓存库的宿主在主库执行。`CacheUpSQL` 必须可重复执行（`IF NOT EXISTS` / `IF EXISTS`）。
3. **新模块**：模块 ID 加入 `store.BuiltinLegacyModuleIDs` 之前先确认它的 v1 是否已由旧 DDL 建好；全新模块不必加，由内核从 v1 建表。
4. `go test ./cmd/dashbord -run TestModuleMigrationsMatchFlagshipSchema` 核对模块 v1 与旗舰库逐表一致（列、索引、外键，主库和 `cache.db` 分别比较），必须通过；新增宿主自有表要登记到该测试的 `hostMainTables` / `hostCacheTables`。
