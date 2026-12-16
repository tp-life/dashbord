# 素材模块 v2：修复、补齐与新功能

## 进度

恢复方法：读本文件、`git log --oneline main..` 和 `git status`，从第一个未勾选的阶段继续。每段结束更新这里并本地提交；不推送、不合并。

- [x] 0 建分支、写入计划与清单
- [x] 1A 扫描安全（schema 22）
- [x] 1B 忽略名单
- [x] 1C 去重、复制、私有链接、删源同步、标签改名、小问题
- [x] 2A 列表：分页、防抖、筛选、选择
- [x] 2B 批量操作、清空回收站、缺失文件
- [x] 2C 标签、素材集、存储源、智能筛选管理
- [ ] 3A 方向、缓存更新、并发、雪碧图
- [ ] 3B 后台任务
- [ ] 3C 上传
- [ ] 4A 全局搜索、引用反查
- [ ] 4B 相似图片
- [ ] 4C 自动扫描
- [ ] 5 全量测试与实际操作检查

### 阶段记录

**1A（2026-12-16）**

- 已完成：扫描逻辑移到 `internal/modules/assets/scan.go`（`scanSource(ctx, src, prefix)`，3B 改后台任务时直接复用）。
  回收站素材重扫不再还原；内容变化走 `store.ReplaceAssetContent` 清空旧 SHA/尺寸/预览；目录不存在、为空、不可读时报错且不改缺失状态；
  软链接根目录可扫描；本机指纹存 `asset_local_status.local_fp`，不再写入同步的 etag。测试在 `scan_test.go` 和 `adapters/assets_test.go`。
- schema 22 已建好 `asset_ignored_keys` 表（1B 使用）、`auto_scan_minutes` 和 `last_scan_error` 列（4C 使用；`last_scan_error` 已在写入，界面尚未显示）。
- 已知限制：本机文件大小不变、mtime 变了且没有 SHA-256 时，无法判断内容是否真变，只重建预览，不清元信息。
  本机目录被合法清空时也会报错，不会标缺失。
- 测试提示：`/tmp` 空间小，跑全量 `go test ./...` 会写满并报 `disk I/O error (778)`。
  先设 `TMPDIR` 和 `GOTMPDIR` 到 `/home` 下的目录；这时 `localsvc` 的 `TestConfigSniffingFromRunningProcess` 失败过一次，默认目录下单独跑通过。
- 下一步：1B 忽略名单。在 `HardDeleteAsset`（保留原文件时）写入，`UpsertAsset` 非扫描来源时移除，`scan.go` 跳过；新同步实体 `ignored_key`，
  要改 `ExportAll/ExportEntity/ApplyRemote/ApplyConflictPayload/RestoreSnapshot` 和 `SyncClearAssetsForRestore`；存储源设置里提供查看和恢复。

**1B（2026-12-16）**

- 已完成：`HardDeleteAsset(id, ignoreKey)` 在保留原文件时写入 `asset_ignored_keys`；扫描跳过并在结果里计入 `ignored`；上传同路径或在存储源设置里「恢复」时移除；
  删除存储源时一并清除。同步实体 `ignored_key` 已接入导出、合入、冲突处理和快照恢复，内容不含时间，两端同时忽略同一文件不会冲突。
  界面：`IgnoredKeysBox.tsx`（存储源设置里）、删除确认文案、扫描提示、存储源卡片显示 `last_scan_error`。
- 规则：上次扫描已标缺失的素材被删除时不进名单，同路径以后出现的文件按新素材入库。
- 实际操作检查方法：`npm run build` 后把 `web/dist` 按 Makefile 的 `web` 目标复制并压缩到 `internal/webui/dist`，编译后用
  `HOME`、`DASHBORD_DATA_DIR`、`DASHBORD_ADDR` 指向临时目录和空闲端口启动；新数据目录里素材模块默认关闭，先 `PUT /api/features/assets {"enabled":true}`；
  浏览器用无头 Chrome 加 CDP（Node 自带 WebSocket）。
- 下一步：1C。去重删远端（`analytics.go` 的 `handleMergeDuplicates`，注意 `permanent` 合并目前直接删索引、不经过 `HardDeleteAsset`）、跨源复制、
  私有桶链接、删源时打点和素材集的同步、标签改名，以及计划里列的几个小问题。

**1C（2026-12-16）**

- 去重删远端（`analytics.go` `verifyRemoteDuplicates`）：保留项和每个重复项都先用 `checkStored` 核对（S3 用 HEAD 比大小和 ETag，本机比指纹或重算 SHA）；
  保留项核对不过返回 409 且不做任何改动；SHA 不同、同桶同路径的不删。重复项先进回收站，远端删成功才删索引，失败写入返回值 `failed`。
  `MergeDuplicateAssets` 去掉了 `permanent` 参数，迁移过程中的错误不再被忽略。
- 跨源复制（新文件 `copy.go`）：目标文件名带内容哈希，不覆盖同名文件；超过 16 MB 分片流式上传；单项失败不影响其他项，返回 `failed`。界面入口在 2B 做。
- 链接：只有开启 public-read 或填了访问域名的源才返回 `public_url`。前端统一用 `assetEmbedURL`、`assetLink`、`copiedLabel`（`api.ts`）。
- 标签和标签组改名会换成新名字对应的 ID，并迁移素材、标签组归属和智能筛选；目标名已存在时合并，保留目标标签的颜色和分组。2C 的「合并标签」可直接复用。
- 批量操作改为事务并返回真实改动数；`/stream` 对 SVG、HTML 等加 sandbox；文件名按字符截断；服务端模式下不能通过编辑存储源改本机路径；
  保存存储源不再清空 `default_export_dir`（写测试时发现的）。
- 没有复现：「删源清索引后打点和素材集不同步」，双设备测试在旧代码上就通过。仍补上了 outbox 记录和回归测试。
- 遗留：已经写进旧笔记的私有桶直链或过期签名链不会自动替换；一台设备离线给素材打旧标签、另一台同时给该标签改名的情况没有测试，旧标签关联可能丢失（与删除标签相同）。
- 下一步：2A 列表（分页、防抖、存储源视角筛选、颜色筛选、选择）。

**2A（2026-12-16）**

- 后端：`AssetQuery` 增加 `DirectOnly`（接口参数 `direct=1`），前缀按字面匹配并区分大小写，搜索词里的 `%`、`_` 也按字面匹配；
  所有排序以 ID 收尾，翻页不重复不遗漏；每页上限 500，`Limit: store.AllAssets` 表示不限（只给内部用）。
  颜色筛选比对全部候选（`listAssetsNearColor`）。`/sources/{id}/browse` 只返回子目录，文件统一走 `/items`。测试在 `list_test.go`。
- 计划外修复：素材集「落地剪辑目录」和 MANIFEST 以前只包含 60 项（传 500 超过旧上限后退回 60），署名清单只到 200 项，现在都是全部。
- 前端：`useAssetList.ts`（`useAssetList` 分页、防抖后的请求去旧、后台刷新；`useAssetFolders`；`useAssetSelection`）、`LoadMore.tsx`、`hooks/useDebounced.ts`；
  主列表和 `AssetPickerModal` 共用。存储源视角里搜索或筛选时会包含子目录，不筛选时只看当前目录。
  选择只包含屏幕上已加载的素材，切换视图或条件即清空；支持全选已加载、Ctrl+A、Shift 连选、Ctrl 点击、Esc。大图预览打开时推迟列表刷新，翻到末尾自动加载。
- 同步：没有新增持久化数据，不涉及。
- 遗留：颜色筛选按 RGB 距离 72 判断，纯红（#fa0a0a）不算「红」；主色要先生成过缩略图或元信息才有。
  `TestNotesSync_DailyNoteDeterministic` 偶发失败（second sync uploaded N bytes），在 main 上 150 次里也失败 6 次，与素材无关，未处理。
- 下一步：2B 批量操作（`selection.ids` 直接可用）、清空回收站、缺失文件视图；批量 AI 仍有 20 项上限（3B 处理）。

**2B（2026-12-16）**

- 后端（新文件 `purge.go`）：`POST /items/batch` 增加 `action=delete`，参数 `delete_remote`、`only`（`trashed` / `missing`，不在该范围的素材跳过并列入 `failed`）。
  逐项处理，失败的保持原样；本机目录和只读源只移出索引，计入 `kept_files`。`GET /items?missing=1`、`counts.missing`。
- 两个额外保护：移除缺失素材前再核对文件（S3 用 HEAD，本机先确认目录可用且非空），文件回来了就清掉标记；
  同一个桶的同一路径还被其他存储源的素材（不在回收站）使用时，不删远端原文件，单个删除也一样（返回 409）。
- 扫描只改变了缺失标记时也会发 `assets.changed`。
- 计划外修复：上传目录里的中文、空格、括号以前会被去掉，文件落到别的目录；现在只去掉控制字符（`expandUploadPrefix`）。
- 前端：`BatchBar.tsx`（标签增删、素材集、授权、星标、复制到其他桶、还原、彻底删除）、`useBatchRunner.ts`（分批请求、进度、停止、失败明细）。
  清空回收站针对整个回收站，不受当前搜索和筛选影响。
- 同步：没有新增数据；彻底删除沿用 1B 的删除记录和忽略名单。缺失标记是本机状态，不同步。
- 遗留：批量 AI 和补全元信息仍是单次请求，AI 上限 20 项（3B 处理）；彻底删除前的「被哪些笔记引用」提示在 4A 做。
  `TestNotesSync_WeeklyReviewDeterministicNoDuplicate` 也会偶发失败，main 上同样如此，与素材无关。
- 下一步：2C 标签、素材集、存储源、智能筛选的管理界面（标签改名合并的后端在 1C 已做好）。

**2C（2026-12-16）**

- 标签管理窗口（`TagManagerDialog.tsx`）：改名、合并、换组、改色、删除，标签组增删改和排序。改成已有名字按合并处理，先确认；正在用作筛选条件的标签改名后筛选仍有效；删除时列出受影响的智能筛选。
- 素材集（`CollectionDialog.tsx`、`SidebarLists.tsx`）：改名、说明、封面、置顶、归档、删除；侧栏拖动排序（置顶与其他分开排）；集内默认按「素材集内顺序」显示，可拖动（支持多选），触屏用「移到最前 / 最后」。落地剪辑目录的编号与此顺序一致。有搜索或筛选时不能拖动。
- 接口：`POST /collections/{id}/move`、`POST /collections/{id}/items/move`（相对某项移动，列表只加载了一部分也能用）、`PATCH /saved-filters/{id}`、`GET /items?sort=collection`。标签、标签组、素材集的 PATCH 改为只更新传入的字段，以前漏传会清空（素材集的 `export_profile` 就会被清掉）。
- 存储源删除：编辑窗口里，可选同时清除索引；说明原文件不删。保留索引的素材仍可查看、移出素材库（以前没有存储源就无法彻底删除）。
- 智能筛选：保存屏幕上的全部条件（含搜索词、星标、素材集、存储源目录），可改名、用当前条件更新；打开后再设的条件会替换同类条件，标签叠加。
- 视图、排序记在本机浏览器（`dashbord_assets_view`），素材集内的排序单独记；不同步。
- 顺带修正：去重合并掉封面素材时，封面改指向保留项；页面内拖动缩略图不再当成上传文件。`window.prompt/confirm` 已全部换成站内弹窗。
- 同步：沿用 `collection`、`saved_filter`、`tag` 实体，无 schema 变化；新增双设备测试（离线排序与加成员并发、智能筛选修改、快照恢复、二次同步 0 字节）。
- 检查：相关包 310 个测试通过；`npm run build` 通过；隔离实例加模拟桶在浏览器里走过全部入口和手机宽度。未跑完整 `go test ./...`（阶段 5）。
- 已知限制：两台设备离线时各自调整同一素材集的顺序，以较新的一方为准；保留索引后重新添加同一存储源，会作为新素材入库。
- 下一步：3A 图片与视频方向、缓存更新、并发限制、雪碧图。

## Context

素材模块的后端能力已经比较全（多 OSS、本机目录、打点、AI 打标、去重、多端同步），但有几处会丢整理成果或误删文件，而且不少后端能力没有界面入口。你确认四批全做，新功能包括全局搜索、引用反查、相似图片、自动扫描；「移出索引」的素材记入忽略名单。

以下问题都来自读代码，还没有实际运行复现。第一批的每一项都先写失败测试，再修。

## 第一批：数据安全

| 问题 | 位置 | 修法 |
|---|---|---|
| 回收站素材重新扫描后自动还原：扫描只对比未删除的 key，`UpsertAsset` 又会清空 `trashed_at` | `store/assets.go:1791`、`:1187` | 扫描时连同回收站素材一起对比并跳过；只有用户主动上传才清空 `trashed_at` |
| 文件内容变了，旧 SHA-256、尺寸和缩略图还留着；去重时勾选「删远端」可能删掉并不重复的文件 | `store/assets.go:1174` | 扫描发现内容变化时，清空 SHA、尺寸、时长和主色，重置 `meta_status`，并让预览缓存失效 |
| 去重先删索引再删远端，远端删除失败时没有提示 | `assets/analytics.go:127` | 先用 HEAD 核对保留项存在、两边 ETag 和大小与索引一致；重复项先进回收站，远端删除成功后才彻底删索引；返回失败明细 |
| 跨源复制直接用原文件名，会覆盖目标桶里的同名文件 | `assets/module.go:1064` | 目标 key 加短哈希；改为流式复制；逐项返回成功或失败 |
| 本机目录没挂载、为空或本身是软链接时，整个源被标为缺失 | `assets/module.go:664` | 先 `EvalSymlinks` 并检查根目录；目录为空但索引非空时报错，不改状态；读不了的子目录不参与缺失判断 |
| 本机素材用 mtime 当 ETag 并参与同步，两台机器会互相覆盖 | `assets/module.go:691` | 指纹移到不同步的 `asset_local_status`；大小相同而 mtime 变了时，用 SHA 判断内容是否真变 |
| 私有桶素材插入笔记时，写入的是无权访问的对象地址 | `AssetPickerModal.tsx:66`、`objstore/s3.go:113` | 只有公开桶或配置了 CDN 域名时才返回 `public_url`；其他情况插入 `/api/assets/items/{id}/stream`，TIFF/HEIC 用 `/preview`；提示这类图片在外部发布页不可见 |
| 删除存储源并清索引时，打点和素材集的变化没有同步 | `store/assets.go:913` | 补齐 `RecordSyncChange` |
| 标签 ID 由名称生成，改名后再建旧名会把标签改回去 | `store/assets.go:1958` | 改名改为「新建目标标签、迁移关联、删除旧标签」，合并标签共用这段逻辑；标签组同理 |

同时处理几个小问题：

- 中文长文件名按字节截断会产生乱码（`upload.go:80`），改为按字符截断。
- `/stream` 返回 SVG/HTML 时加 `CSP: sandbox`。
- `handleUpdateSource` 写本机路径前检查 `localAllowed()`。
- 批量操作改为事务，并返回真实影响数。

**忽略名单**：新增同步表 `asset_ignored_keys`，ID 用 `AssetSyncID(source, key)`。

- 彻底删除但保留原文件时写入名单；主动上传同一路径，或在存储源设置里点「恢复」时移除。
- 作为 `assets` 模块的新实体 `ignored_key` 接入同步，走 `applyStandardLWW`。

## 第二批：浏览与管理

- **加载更多**：抽出 `useAssetList` hook，每页 120 条，滚动到底自动加载，沿用 `rss/ArticleList.tsx:60` 的写法。搜索防抖 250 ms，丢弃过期响应；实时刷新保留已加载内容和滚动位置，不再整页转圈。
- **存储源视角**：搜索、筛选、排序全部生效。`AssetQuery` 增加「仅当前目录」条件，替换「先取 200 条再过滤」的做法（`module.go:792`）。前缀匹配转义 `_` 和 `%`。
- **颜色筛选**：取消只看前 500 条的限制。
- **选择**：全选已加载项、Shift 连选、Esc 取消；切换视图时清空选择，避免误操作看不见的素材。
- **批量操作**：补上加入/移出素材集、移除标签、改授权、取消星标、复制到其他源、彻底删除，以及「清空回收站」。破坏性操作统一用 `ConfirmModal`。
- **标签管理**：新增管理窗口，支持改名、合并、换组、改色、删除和标签组增删改。
- **素材集**：改名、说明、封面、置顶、归档、删除，以及拖动排序（`sort_order` 已有并已同步）。署名清单去掉 200 条上限。
- **存储源**：增加删除入口，可选是否清索引；同时说明不会删除原文件。
- **其他**：新增「缺失文件」视图；智能筛选保存搜索词并支持改名；视图和排序记在本机浏览器；`window.prompt/confirm` 换成站内弹窗。

`AssetsModule.tsx` 已有 1730 行，新界面拆成独立文件：`useAssetList.ts`、`BatchBar.tsx`、`TagManagerDialog.tsx`、`CollectionDialog.tsx`、`UploadQueue.tsx`。

## 第三批：媒体处理与上传

- **方向**：解析 JPEG 的 EXIF 方向后再生成缩略图和尺寸；视频读取 ffprobe 的旋转信息，竖拍不再算横屏。已有图片的缩略图在下次查看时重新生成。
- **缓存更新**：缩略图 URL 带内容指纹；指纹不一致时重新生成，现在 `Fingerprint` 只写不查。
- **并发**：同一素材的预览生成去重，全局限制并发数，避免打开网格时同时下载上百个文件。
- **雪碧图**：改为按时间点跳转取 12 帧，不再解码整段视频。
- **后台任务**：扫描、批量 AI、批量补元信息、补指纹改为后台任务，用 `events.TaskEvent` 进任务托盘，显示进度并可取消；同一存储源同时只跑一个扫描。批量 AI 取消 20 项上限，AI 返回空摘要时不覆盖已有内容。
- **上传**：
  - 分片会话扩展到本机目录，解决 64 MB 以上文件上传失败的问题。
  - 每片最多重试 3 次，显示真实进度，支持取消和失败重传。
  - 完成前检查分片连续且总大小一致；完成失败时保留会话。
  - 超过 24 小时的会话自动中止并清理。
  - 刷新页面后续传不在本次范围内。

## 第四批：新功能

- **全局搜索**：在 `shell/globalSearch.ts` 的 `FALLBACK_SEARCHES` 增加 `assets`，选中后跳到 `#assets/item/<id>`。
- **引用反查**：`GET /items/{id}/usages` 返回引用它的笔记、素材集和关联项目。笔记按素材 ID 和对象路径匹配；加密笔记无法检查，会明确显示数量。详情抽屉显示结果，彻底删除和删远端前一并提示。
- **相似图片**：由缩略图计算 64 位感知哈希，存入 `cache.db`。「洞察 / 去重」增加「相似图片」页，详情里增加「查找相似」。相似项只能合并到回收站，不提供删除远端。
- **自动扫描**：每个存储源可选关闭、15 分钟、1 小时、6 小时或每天，默认关闭。目录不可用时跳过，并在存储源卡片上显示上次错误。

## 同步归属（AGENTS.md §1）

| 数据 | 归属 |
|---|---|
| `asset_ignored_keys` | 纳入现有 `assets` 模块 |
| 标签、素材集、智能筛选的新操作 | 沿用现有实体，补齐 outbox 调用 |
| `asset_local_status` 的本机指纹、`asset_local_bindings` 的扫描间隔 | 不同步：与本机目录和设备有关，写入代码注释 |
| 感知哈希、缩略图 | 不同步：可再生缓存 |
| 视图与排序偏好、任务进度 | 不同步：本机界面偏好和运行状态 |

`SchemaVersion` 从 21 升到 22，并更新结构指纹测试。没有新增首页组件，§2 不适用。

## 关键文件

- 后端：`internal/modules/assets/`（`module.go`、`media.go`、`upload.go`、`analytics.go`、`ai_tag.go`，新增 `scan.go`、`jobs.go`、`usages.go`、`similar.go`）
- 存储：`internal/store/assets.go`、`assets_sync.go`、`assets_analytics.go`、`schema_version.go`
- 同步：`internal/syncer/adapters/assets.go`（导出、合入、冲突处理、快照恢复都要加 `ignored_key`）
- 前端：`web/src/modules/assets/`、`shell/globalSearch.ts`、`components/SyncSettingsPanel.tsx`（更新包含/排除说明）

## 执行顺序

### 防止进度丢失

1. **先落计划**：批准后第一步是建分支 `feat/assets-v2`，把本计划写入 `docs/plans/assets-v2.md`，附下面的阶段清单，单独提交；同时在项目记忆里加一条指向它的记录。
2. **每段独立可用**：每个阶段都能单独编译、通过测试，不留半成品。
3. **每段结束就存档**：测试通过后勾选清单，写上「已完成、遗留问题、下一步」，连同代码在本地提交一次。**批准本计划即同意这些本地提交**；不推送、不合并到 main。
4. **每段结束停一下**：汇报结果，你说「继续」再做下一段。
5. **中断后恢复**：新会话里说「继续素材 v2」，先读 `docs/plans/assets-v2.md`、`git log` 和 `git status`，从第一个未勾选的阶段接着做。阶段中途中断时，未提交的改动留在工作区，最多重做一个阶段。

### 阶段清单

| 阶段 | 内容 | 依赖 |
|---|---|---|
| 0 | 建分支、写入计划文档与进度清单 | 无 |
| 1A | 扫描安全：回收站不复活、内容变化清旧指纹、目录不可用保护、本机指纹不同步（schema 22，一次建好忽略名单表和扫描间隔字段） | 0 |
| 1B | 忽略名单：写入、恢复、同步与快照 | 1A |
| 1C | 去重、跨源复制、私有桶链接、删源同步、标签改名，以及几个小问题 | 1A |
| 2A | 列表：分页、防抖、存储源视角筛选、颜色筛选、选择 | 1C |
| 2B | 批量操作、清空回收站、缺失文件视图 | 2A |
| 2C | 标签、素材集、存储源、智能筛选的管理界面 | 2A |
| 3A | 图片与视频方向、缓存更新、并发限制、雪碧图 | 1A |
| 3B | 后台任务：扫描、批量 AI、元信息、指纹 | 3A |
| 3C | 上传：本机大文件、重试、取消、会话清理 | 1C |
| 4A | 全局搜索、引用反查 | 2A |
| 4B | 相似图片 | 3A |
| 4C | 自动扫描 | 3B |
| 5 | 全量测试、实际操作检查、更新同步说明文案 | 全部 |

额度紧张时优先做 1A 到 1C，这几段解决的是丢整理成果和误删文件的问题。

## 验证

1. **后端测试**：`go test ./internal/store ./internal/modules/assets ./internal/syncer/... ./cmd/dashbord`。第一批表格逐项有回归测试；另测分片缺片与重试、EXIF 方向、竖拍视频、分页和目录筛选。
2. **同步测试**：在 `adapters/assets_test.go` 用双设备覆盖忽略名单增删、标签改名与离线并发、素材集排序、删源清索引、两端 mtime 不同、二次同步 0 字节、快照往返。
3. **前端构建**：`cd web && npm run build`。
4. **实际操作**：用独立端口、临时数据目录和临时素材目录启动，不碰 `~/.dashbord`。逐项检查：
   - 300 个以上文件的滚动加载，以及各视角的筛选
   - 删除后重扫不复活，卸载目录后不误标缺失
   - 上传 64 MB 以上文件到本机目录，中途断开后重试
   - 私有桶图片插入笔记后能显示（S3 用测试里的模拟服务）
   - 全局搜索跳转、引用提示、相似图片、自动扫描
   - 手机宽度布局
