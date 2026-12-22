# module_data 统一为单实现（内核 v0.3.0）

> 状态：已确认（2026-12-22，用户选定：以旗舰格式为准；PR #1 合并后从内核 `main` 拉 `feat/v0.3-module-data`；不做内核旧 `body` 载荷解码兼容）。取代 `flagship-on-workbench-app.md` §0.9 的「长期双实现」决策。

## 0. 结论先行

- **以旗舰格式为准，统一进内核**：内核 `store/records.go` + `syncer.RecordsAdapter` + `moduledata` 换成旗舰实现（线协议、表结构、HTTP 形状都按旗舰），旗舰删除自己的 `internal/moduledata`、`internal/store/module_records.go`、`internal/syncer/adapters/module_records.go` 与 `pluginhost` 的 db/blobs 路由，去掉 `WithoutKernelRecords`。
- **为什么是现在**：本机 `~/.dashbord/dashbord.db` 尚无 `module_records` 表，`sync_state`/`sync_outbox` 中 `module_data` 为 0 行（2026-12-22 只读核查），统一不需要迁移任何用户数据。
- **为什么以旗舰为准**（而不是内核）：
  1. 旗舰实现更完整：`DecideEntity` 三方判定 + 冲突中心记录、顶层字段三方合并（`h:` 字段哈希）、`__meta`（索引列）与 `__secrets` 分组合并、`PATCH`、`total` 计数、`limit/offset`、`num_1_min/max`、`created_desc` 排序、键名校验、按模块清空、Blob 删除/HEAD、Blob 经同步引擎 `ModuleBlobChannel` 加密上云、`module_data.changed` SSE。
  2. **内核自身已不一致**：共用的插件前端运行时 `@workbench/shell`（`plugins/runtime.ts`、`PluginRecord`）按旗舰形状调用（`id`/`data`、`PATCH`、`total`），而内核 `extensions/host.go` 的 `/db` 路由返回 `record_id`/`body`、无 `PATCH`——内核发行版上插件的 `ctx.db` 现在就是坏的。
  3. 旗舰线协议不变 ⇒ 老版本旗舰二进制与新版互同步仍可用（见 §4）。
- **顺带修掉的问题**：
  - 旗舰 `web/src/shell/workbenchContext.tsx` 的 `ctx.collection()` / `ctx.blobs` 调 `/api/collections/v1/*`、`/api/blobs/v1/*`，但旗舰开着 `WithoutKernelRecords`，这两组路由不存在（404；目前没有调用方所以没暴露）。
  - **（U0 已确认）redacted 乒乓**：旗舰导出只在「有密钥且凭据关闭」时标 `redacted_secrets`。双设备、凭据关闭、A 有密钥 / B 无时，收敛后第二轮仍上传 2182 字节。改为「凭据关闭恒标 `redacted_secrets`」后收敛到 0 字节，原合规测试不受影响。统一实现采用该修正。
  - **（U0 新发现）现有旗舰 `module_data` 实际不可写**：旗舰启动时 `main.go` 调 `WorkbenchStore()`，内核 `migrateKernel` 会在还没有 `module_records` 的库上先按内核布局（`record_id`/`body_json`/`field_hlcs`）建表。旗舰 `EnsureModuleRecordsSchema` 的 `CREATE TABLE IF NOT EXISTS` 随之变成空操作，`PutModuleRecord` 报 `no such column: id`。插件 `ctx.db` 与设置中心「模块数据」的写入在新库上都会失败。旧库若已有旗舰布局的表则不受影响，内核按列名探测兼容。本机库尚无该表，所以没有数据受损。统一后该问题自然消失；U1 迁移须覆盖「内核布局空表」这一情况。

## 1. 同步归属（AGENTS.md §1.1）

不变：仍为现有独立模块 `module_data`（`flagshipModules` 已登记）。

| 数据 | 归属 |
| --- | --- |
| `module_records`（`local_only = 0`） | 同步，EntityType `record`，EntityID `ModuleRecordSyncID(module, collection, id)`（UUIDv5，两边本来就相同） |
| `module_records`（`local_only = 1`） | 排除：本机缓存/草稿 |
| `module_records_fts` | 排除：可再生索引 |
| `module_blobs` 元数据 | 排除：本机缓存索引；Blob 本体经 `blobs/module_data/<sha256>` 加密通道传输 |
| `_module_schema_versions` | 排除：本机迁移账本 |

## 2. 统一后的形态

### 2.1 表结构（规范 = 旗舰 DDL）

`module_records(module_id, collection, id, data_json, sealed_secret, idx_str_1, idx_str_2, idx_num_1, search_text, local_only, field_hlcs_json, created_at, updated_at)`，FTS5 `module_records_fts(module_id, collection, record_id, search_body)`，`module_blobs(sha256, module_id, size, mime, synced, created_at)`。

- 内核建表 DDL 改为上述形状；删除 `store.Store` 的列名间接层（`recIDCol`/`recBodyCol`/`recHLCCol`/`ftsBodyCol`/`blobSizeCol`/`blobMimeCol`）。
- **一次性迁移**内核旧布局（v0.1/v0.2 内核发行版，如 `dashbord-next`、starter-app 的数据目录）：`ALTER TABLE … RENAME COLUMN record_id→id, body_json→data_json, field_hlcs→field_hlcs_json`、`module_blobs size_bytes→size, mime_type→mime`；`field_hlcs` 中 `del:<k>` 键丢弃（新协议用 `h:` 字段哈希表达删除）；FTS5 不能改列名，直接 `DROP` 后按 `search_text`/`data_json` 重建。迁移幂等，以 `_module_schema_versions('kernel.module_records') = 2` 记账。

### 2.2 Go API（内核 `store`，破坏性 ⇒ v0.3.0）

沿用旗舰签名：`ModuleRecord{ID, Data json.RawMessage, Secrets, SecretsSet, …, FieldHLCs}`、`ModuleRecordInput`、`ModuleRecordPatch`、`ModuleRecordQuery{…, Reveal}`、`PutModuleRecord`、`PatchModuleRecord`、`GetModuleRecord(…, reveal)`、`DeleteModuleRecord`、`QueryModuleRecords → (items, total)`、`PurgeModuleRecords`、`ModuleRecordsStats`、`SyncUpsertModuleRecord`/`SyncDeleteModuleRecord`、`Upsert/Get/DeleteModuleBlobMeta`、`ListSyncedModuleRecords`、`FindModuleRecordBySyncID`。HLC 统一走内核 `NextSyncHLC`。

内核调用方随之改写：`extensions/host.go`、`core/server.go`、`examples/starter-app/modules/pomodoro`、`synctest`。

### 2.3 同步线协议（规范 = 旗舰 `moduleRecordPayload`）

`{module_id, collection, id, data, secrets?, redacted_secrets?, idx_str_1?, idx_str_2?, idx_num_1?, search_text?, created_at(毫秒截断)}`；FieldHLCs 含 `<field>`、`h:<field>`、`__meta`、`__secrets`。唯一改动：凭据关闭时恒标 `redacted_secrets`（待 U0 测试确认）。

### 2.4 HTTP（内核 `moduledata` 一处实现，同一 JSON 形状）

| 路由 | 用途 | 来源 |
| --- | --- | --- |
| `/api/module-data/v1/{stats,records,blobs}` | 设置中心「模块数据」浏览器（跨模块管理） | 旗舰 `internal/moduledata` 原样下沉 |
| `/api/collections/v1/{moduleID}/{collection}[/{id}]`、`/api/collections/v1/stats` | 已编译模块 UI 的 `ctx.collection()` | 内核保留路径，改用统一 store 与旗舰 JSON 形状 |
| `/api/blobs/v1/{moduleID}[/{sha}]` | 已编译模块 UI 的 `ctx.blobs` | 内核保留路径，走统一 Blob 服务（含加密上云） |
| 插件/连接器 `/db/{collection}[/{id}]`（GET/PUT/PATCH/DELETE）、`/blobs[/{sha}]`（POST/GET/HEAD/DELETE） | `ctx.db.collection()`、插件 Blob | 旗舰 `pluginhost` 下沉到 `extensions` |

`moduledata.RemoteBlobStore` 接口删除（改为旗舰的 `BlobChannelProvider`，由同步引擎提供）。

### 2.5 前端包（`@workbench/sdk` / `@workbench/shell` 0.3.0）

- SDK `CollectionRecord` 改为与 `PluginRecord` 一致：`{id, module_id, collection, data, secrets_set?, idx_*?, search_text?, local_only?, created_at, updated_at}`；`CollectionClient` 增加 `patch`，`list` 返回 `{items, total}` 或保持数组（实现时按现有调用方最小改动定）。
- `ShellApp.createCollectionClient`、`ModuleDataPane`（改读 `/api/module-data/v1/stats`）随之更新。
- 旗舰 `ModuleDataExplorer` 保留在旗舰（不在本方案范围）。

## 3. 批次

每批两仓各自本地提交；内核在新分支 `feat/v0.3-module-data`（从合并 PR #1 后的 `main` 940df86 拉出）。

| 批次 | 仓库 | 内容 | 验收 |
| --- | --- | --- | --- |
| **U0** 测试先行 ✅ | workbench | 把旗舰 `adapters/module_records_test.go` 的双设备用例搬进内核 `synctest`（先对着旗舰适配器跑，作为行为基线）；补「A 有密钥 / B 无、凭据关闭」二次同步 0 字节用例，确认 redacted 乒乓是否存在 | 基线用例全绿；乒乓用例结论写回本文 §0 |
| **U1** store ✅ | workbench | 旗舰 `module_records.go` 下沉为内核 `store/records.go`；规范 DDL；旧布局一次性迁移；删列名间接层；改写内核调用方 | `go test ./...` 绿；旧布局库（v0.2.0 生成的样本）打开后迁移、读写、FTS 搜索正确，二次打开无操作 |
| **U2** 适配器 ✅ | workbench | 旗舰 `ModuleDataAdapter` 下沉为 `syncer.RecordsAdapter`（含 U0 确认的 redacted 修正） | AGENTS.md §1.2 第 8 项全覆盖：双向增删改、离线并发同字段/异字段、`__meta`/`__secrets` 合并、凭据开/关、`local_only` 不出设备、二次同步 0 字节、快照/整机恢复往返 |
| **U3** 服务与路由 ✅ | workbench | 旗舰 `internal/moduledata` 下沉为内核 `moduledata`（Blob 经 `ModuleBlobChannel`、SSE）；`/collections/v1`、`/blobs/v1` 改用统一实现；`extensions` 的插件 `/db`、`/blobs` 换成旗舰 `pluginhost` 版本 | 路由测试；`examples/starter-app` 冒烟；插件 `ctx.db` 在内核发行版可用 |
| **U4** 前端包 ✅ | workbench | SDK/shell 0.3.0（§2.5） | `pnpm -r build`、类型检查通过 |
| **U5** 旗舰切换 ✅ | dashbord | 删 `internal/moduledata`、`internal/store/module_records.go`、`internal/syncer/adapters/module_records.go`、`pluginhost` db/blobs 路由；去 `WithoutKernelRecords`；`main.go` 注册内核 `RecordsAdapter`；`flagship.go` 的 `publishModuleChanged` 保持 `module_data` 刷新；`SyncSettingsPanel` `MODULE_META` 文案核对；改 §0.9 | `go test ./...`、`make build`、`make check-kernel-boundary`、`make e2e-plugins` 不低于 42/44；旧版旗舰二进制 ↔ 新版二进制 `module_data` 互同步、二次 0 字节；`ctx.collection()`/`ctx.blobs` 在旗舰可用 |
| **U6** 发布与锁定 ✅ | 两仓 | 打 `v0.3.0`、发 Release（三个前端包）、旗舰及 19 个模块与示例锁定 `v0.3.0`，复跑 M6 全套验收（GOWORK=off） | 同 M6 验收 |

U0–U5 期间用仓外 `GOWORK`（`$SP/gowork/go.work`）联调，不改仓内文件；U6 发布前须另行确认。

### 3.1 实施记录（2026-12-22）

- **内核 `feat/v0.3-module-data`**：cb0376e（U1–U3：`store/records.go` + `records_schema.go` 旧布局一次性迁移、`syncer.RecordsAdapter` 含 redacted 修正、`moduledata.Service` 统一处理器 + `extensions.DataRoutes`）、7ed4eb0（U4：SDK/shell/ui 0.3.0，`CollectionRecord` 与 `PluginRecord` 同形，`list` 返回 `{items,total}`，新增 `patch`）、d68163a（`workbench.WithModuleData`：宿主传入接好自家同步引擎的服务，内核挂载路由）、cb8b748（`/module-data/v1` 单条 GET 保持旗舰原契约 `{record}`/404，`/collections/v1` 与插件 `/db` 为 `{exists, record}`）。内核 `go test ./...` 159 项通过。
- **旗舰 U5**：删 `internal/moduledata`、`internal/store/module_records.go`、`internal/syncer/adapters/module_records{,_test}.go` 与 `pluginhost` 自有 db/blobs 处理器（改挂 `extensions.DataRoutes`，`OnPurgeData` 走内核 store）；`apphost` 去 `WithoutKernelRecords`、改 `WithModuleData`；`main.go` 注册 `wbsyncer.NewRecordsAdapter(wbStore)`，`moduledata.Service.Blobs = syncMod`；`newWorkbenchStore` 加 `WithSyncTables(s.SyncTables)`（内核写入的 HLC 用旗舰同步时钟）；`_module_schema_versions` 的 `kernel.module_records` 行改由内核写（版本 2）；`workbenchContext.tsx` 的 `ctx.collection`/`ctx.blobs` 改统一形状；`SyncSettingsPanel` 文案补 `ctx.collection()`。`module-data` 不再出现在 `/api/modules`（系统模块、无 UI，壳层本就不显示）。
- **验证**（仓外 GOWORK + `web/node_modules/@workbench/*` 临时换成本地 0.3.0 构建）：旗舰 `go test ./...` 全绿（含 `TestSchemaFingerprint`）；`tsc -b && vite build` 通过；`check-kernel-boundary` 通过；`e2e-plugins` 42/44（两项既有前端失败不变）。
- **老 ↔ 新二进制互同步**（`$SP/interop/run.mjs`；老二进制 = 50ec9d6、v0.2.0 内核，库先由新二进制建出旗舰布局，否则老二进制因 U0 问题根本写不进）：读写、带密钥记录（凭据关闭时被遮蔽）、Blob 远端回退互通；全部升级为新二进制后二次同步 0 推 / 0 拉，记录与本机密钥保留。**但混跑期间不可靠**：老设备对无密钥记录不标 `redacted_secrets`、新设备恒标，双方都把对方载荷当成本地脏，每轮各推 2 条，并且吞掉了真实的并发字段修改与删除（删除被复活）。对照：老 ↔ 老在凭据关闭时对「有密钥」的记录本来就有同样的丢改/复活，连本机密钥都会被清掉（这正是 U0 确认的乒乓的后果）；新 ↔ 新同样用例全部通过。

- **U6 发布与锁定**：内核 PR #2 以 merge commit 合入 `main`（8d98985），在该提交上打 `v0.3.0` 并发布 Release（`workbench-{sdk,ui,shell}-0.3.0.tgz`，从该提交 `build-workbench-packages.mjs` + `npm pack` 生成）；`ai/anthropic` 仍为 `v0.2.0`（`ai` 包未变，可与 v0.3.0 共用）。旗舰、19 个 `modules/*` 与 `examples/schedule-workbench` 锁定 `v0.3.0`（`go.mod` 只改这一行），`web/package.json` 指向 v0.3.0 tarball。
- **U6 验收**（`GOWORK=off`）：旗舰 `go vet`、`go test ./...` 全绿；19 个模块全绿（`deploy` 3 个需免密 sudo 的用例本机失败，v0.2.0 上相同）；`make build`、`make build-next`、`check-kernel-boundary` 通过；`e2e-plugins` 42/44（首轮 41/44 多一项拖宽侧栏偶发，复跑两次均 42/44）；桌面端 `make desktop-backend` + `pnpm tauri build --no-bundle` 通过、`cargo test` 10 项通过；老 ↔ 新二进制互同步结果同 U5；真实 `dashbord.db` 拷贝在断网命名空间（独立 HOME / XDG_RUNTIME_DIR）中启动零报错，24 个接口状态码与老二进制一致（仅 `/api/collections/v1/stats` 由 404 变 200），`module_records` 按统一布局建表、`kernel.module_records` = 2。

## 4. 兼容性

| 组合 | 结果 |
| --- | --- |
| 新旗舰 ↔ 老旗舰（v0.2.0 及更早） | 线协议、EntityID、Blob 键都没变，能读到彼此的数据。但凭据关闭时老设备对无密钥记录不标 `redacted_secrets`、新设备恒标：**混跑期间每条记录都会反复推送，并发修改与删除可能丢失**（实测，见 §3.1）。所有设备升级后收敛。应一起升级所有设备，或先在未升级设备上关掉 `module_data` 同步。当前 `module_data` 无数据，实际影响为零 |
| 新内核发行版 ↔ v0.2.0 内核发行版（`dashbord-next`） | 不兼容（旧载荷是 `body`）。不做解码兼容：升级后该设备按新格式全量重导出覆盖远端 |
| 本地库 | 旗舰库零迁移；内核旧布局库一次性改列名（§2.1） |

## 5. 风险

- **单连接死锁**：内核 store 可能单连接运行，旗舰代码中「边遍历 rows 边查询」的写法（如 `FindModuleRecordBySyncID`）下沉时要先收集键再关闭 rows（参见 `ListSyncedModuleRecords` 现有写法）。
- **schema 指纹**：旗舰 `TestSchemaFingerprint` 依赖 `module_records` 为懒建；内核若在 `WithHostSchema` 下仍建表，需保持懒建或同步更新指纹。
- **破坏性 API**：内核 `store.ModuleRecord` 字段、SDK `CollectionRecord` 形状变化 ⇒ 内核与前端包均升 0.3.0；外部使用者目前只有本仓库与示例。
