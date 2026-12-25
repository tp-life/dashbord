# 服务注册架构升级：执行计划

> 配套设计方案：`docs/plans/service-registry-architecture.md`（§0 为核查结论与决定，文末为实施记录）。
> 本文件是逐阶段执行清单，每阶段结束更新「进度」并停下汇报。

## 进度
- [x] Phase 0 内核原语（内核 e9877e4 后端、bd2627c 前端；记录 594f604）
- [x] Phase 0.5 单一根 go.mod + 包导入隔离门禁（基线 49 项待 Phase 1–3 清零）
- [x] Phase 1 notes ↔ rss 端到端标杆（内核 799cf60 修 broker 早期可用性；基线余 47 项）
- [x] Phase 2A–2D 后端去适配器（2A 已完成：12 个模块自注册、删除 ai_adapters.go 与笔记/待办适配器、schedule 契约包；内核 b381679 修正 FeatureBinder 路由门控。2B 已完成：日历两个扩展点 + 11 个只读契约能力，删除 10 个日历/笔记树/收藏桥适配器与 internal/store 的 rss↔collect 桥，main.go 1298 → 978 行，基线余 45 项。2C 已完成：Blob 通道、上传/机器/卡片/对话等契约能力、push/market 自订阅、15 个模块 `syncer.MetaProvider` 与同步清单快照比对、删除 `internal/broker`，main.go 978 → 346 行；`deploy->host:app_settings` 基线归入 2D。2D 已完成：`Project` 类型移入 hostkit/model，localsvc 契约 + frp 经 broker 调用，deploy 测试夹具去跨模块依赖，宿主迁移旧格式偏好；Go 导入与表访问基线清零并锁定，基线 45 → 40（余前端导入））
- [x] Phase 3A–3D 前端声明式区块与槽位（3A 已完成：markdown/datetime 下沉 `@workbench/ui` 子入口，Mermaid 因内核禁用依赖改走 codelab 接缝，基线 40 → 21。3B 已完成：notes 通用区块工厂 + 无损兜底节点，collect/market/warnings/assets/practice 自注册到 notes 槽位，hot 声明 `hot.item.actions`，删除 `integrations/notes` 与 notes/hot 的 integrations.tsx。3C 已完成：内核新增 `panel` 槽位类型，schedule 提供 8 个前端能力并贡献日历块 / 斜杠项 / 项目面板，notes/projects/market/github 不再导入 schedule、notes/api、projects、codelab，删除 github integrations.tsx，基线 21 → 3（余 deploy/localsvc → projects，3D 清零）。3D 已完成：deploy/localsvc 经 `projects.nav.sections` 反向挂入项目侧栏，assets 挂 `projects.detail.panels`，projects 提供 open_local/list_scripts/open_task_editor，删除 projects/integrations.tsx 与 `web/src/integrations/projects/`，前端跨模块导入基线清零并锁定；内核 fa2a4b2 修正模块弹窗渲染在 LiveProvider 之外（3C 的日程编辑弹窗受影响））
- [x] Phase 4 托管型外部连接器（内核 Supervisor / 包安装 / 托管代理 / 扩展中心三入口；登记字段随 `connectors` 同步，schema 28；task-shelf 托管示例 + pack.sh；`make e2e-managed` 23/23；Blank Host 预算 250 → 260 KiB；JSON Schema 备选暂不做，见实施记录）
- [x] Phase 5 全量回归 + 内核发版（2026-12-24 经确认发版：内核 PR #5 合入 main 20b7464，tag `v0.5.0`，Release 附 sdk/ui/shell 0.5.0 包；旗舰 go.mod 与 web 依赖钉到 v0.5.0，`GOWORK=off` 构建与测试通过）
- [x] Phase 6 收尾：剩余宿主胶水（2026-12-24 – 2026-12-25 全部完成）
  - [x] 已知小问题：阅读文章状态 sort_at 不一致导致无限互推；日程待办冷启动不显示项目任务（bfac953）
  - [x] B1 宿主级联改事件：`internal/store/module_stores.go` 不再替模块跨表删改，也不再写裸 SQL 查别的模块的表。笔记新增 `notes.refs_changed` 事件和 `notes.meta.v1` / `notes.scan_content.v1` 两个能力（compiled_only）。项目、机器删除时分别发 `projects.deleted` / `deploy.host_deleted`。收藏新增 `collect.rss_sources.v1`。日程 / 收藏 / 警示 / 部署 / 本机服务 / frp 各自订阅这些事件，只清理自己的表；行情 / 收藏 / 警示经 broker 读笔记。远端同步来的删除带 `FromSync`，不再写 outbox。笔记关闭时，收藏判定文件「引用未知」，暂不回收；阅读同理暂缓清理过期文章。内核 v0.5.1 拓扑校验不再报告「订阅了本宿主未装配模块的事件」。回归测试见 `internal/contracts/weak_refs_test.go`
  - [x] B4 模块偏好 PrefSpec 贡献接口：内核 v0.5.1 新增 `syncer.PrefProvider` 和 `App.PrefSpecs()`。notes（notes_image_store）和 schedule（schedule_settings / planner_settings / ai_user_profile）自带偏好同步项，宿主的 `NewPreferencesAdapter(st, app.PrefSpecs()...)` 只保留自有项（SSH 密钥、Git 账号、Cloudflare、AI、GitHub、布局、侧栏、每周回顾）。Order 沿用旧值；与旧适配器导出逐字节一致（开 / 关凭据都比对过）；`TestSyncCatalogMatchesPreRegistrySnapshot` 锁定项目次序
  - [x] B3 动态连接器 UI 复用内核：shell 0.5.1 导出 `AddConnectorWizardLazy` / `DynamicConnectorDetailLazy` / `DynamicConnectorListItemLazy`，删除旗舰的 `DynamicConnectors.tsx`（1385 行）和 `ConnectorInstaller.tsx`（157 行）。连接器中心改用内核文案：「Dashbord 经同源代理」改为「面板经同源代理」，「经 Tailscale」改为「经组网 VPN」。Blank Host 仍是 255.8 KiB；e2e-managed 23/23、e2e-shell 104/104、e2e-registry 50/50
  - [x] B2 `web/src/integrations/index.tsx` 的 `configure*Integrations` 改能力 / 槽位（三批完成，`web/src/integrations/` 已删除）
    - [x] 部署 / frp / 本机服务：`projects.mark_deployable.v1`、`deploy.open_hosts.v1`、`frp.quick_expose.v1`
    - [x] 源码 ↔ 学习 / 笔记：`practice.codelab.views` 槽位、`practice.generate_cards.v1`、`codelab.list_repos.v1`、`codelab.diagram.renderers`（笔记贡献 Mermaid）；highlightLines 移入源码
    - [x] 收藏 ↔ 阅读 / 素材 / 学习：划词工具栏与提示词下沉 `@workbench/ui`，AI 伴读面板下沉 `@workbench/shell/reading`（`AICompanionPanel`，存入笔记由调用方经 `notes.pick_and_append.v1` 提供），稍后看经内核 `useHostLater`（宿主 `configureMediaDocks` 的 `useLater`）。收藏提供 `collect.open_item.v1` / `lookup_rss.v1` / `toggle_rss_article.v1` / `save_excerpt.v1`，并向阅读的 `rss.reader.actions` / `rss.article.marks` / `rss.collected.list` 槽位贡献按钮、已收藏标记和收藏列表（StarredList 移入收藏）；阅读提供 `rss.open_article.v1` / `study_collect_item.v1` / `open_collect_book.v1` / `reader_prefs.v1`；素材提供 `assets.save_from_collect.v1`；生成卡片走 `practice.generate_cards.v1`。foliate-js 移入 `modules/rss/web/src/books/vendor/`，扩展令牌 scope 移入收藏（`extensionScopes.ts`）。内核 25d8a2a；e2e-registry 59/59（新增阅读 ↔ 收藏界面往返与伴读面板检查）、e2e-shell 104/104、e2e-managed 23/23；Blank Host 255.9 KiB
  - [x] 内核 v0.5.1 发版（2026-12-24 经确认：内核 PR #6 合入 main e75c7f8，tag `v0.5.1`，Release 附 sdk/ui/shell 0.5.1 包；旗舰 go.mod 与 web 依赖钉到 v0.5.1，`GOWORK=off` 构建、`go test ./...`、e2e-registry 59/59 / e2e-shell 104/104 / e2e-managed 23/23 通过）
  - [x] B5 main.go 装配方式 / 双 schema 路径（见 `docs/plans/host-assembly.md`，三步全部落地）
    - [x] B5.1 schema 单一来源：内核 `feat/v0.5.2`（3df2cb4）新增 `module.Migration.CacheUpSQL`；旗舰（c11ed5f）去掉 `WithHostSchema`，旧 DDL 冻结在 schema 29，修正 `_module_schema_versions` 基线（`local`/`push`），`cache.db` 4 张改名缓存表迁回模块表名（保留旧行），`ErrModuleSchemaTooNew` 按 `datadir.ExitSchemaTooNew` 退出，`/api/health` 补充 `module_schema_versions`，`TestModuleMigrationsMatchFlagshipSchema` / `TestFlagshipRunsModuleMigrationsPastBaseline` / `TestFlagshipRefusesNewerModuleSchema` / `TestCacheTablesRenamedKeepRows` 门禁与 `AGENTS.md` 第 3 条落地
    - [x] B5.2 生命周期交还内核：内核 `feat/v0.5.2`（1f71021）新增 `module.Starter`（`Lifecycle` 嵌入）与 `module.FeatureFollower`（`LifecycleFeatureID()`，生命周期跟随父特性、路由与能力不拦截），`activity.Hub` / `plugins.Module` / `connectors.Module` 的 `Start()` 幂等加固；旗舰（604cdca）去掉 `WithHostLifecycle()`，部署实现 `FeatureFollower`（跟随 `projects`）并修正 `inspectEnabled` 初值，`weekly` 实现 `Starter`，`localsvc` / `connector.Manager` 的 `Start()` 幂等加固，删去 `main.go` 里的 `bindFeatures`、`StartEnabled` 与 7 处手工 `Start()`；新增 `cmd/dashbord/lifecycle_test.go` 验证每模块仅启动一次及开关切换行为
    - [x] B5.3 main.go 声明化：旗舰（b3ab6f3）拆分 `cmd/dashbord/host.go`（宿主服务装配与同步登记）与 `cmd/dashbord/modules.go`（18 个业务模块清单），`cmd/dashbord/main.go` 收敛到 80 行；新增全装配桌面/服务器双画像测试，e2e-registry 59/59、e2e-managed 23/23、e2e-shell 104/104，真实二进制桌面/服务器画像冒烟均通过
  - [x] 内核 v0.5.2 发版（2026-12-25 经确认：内核 PR #7 合入 main `8b386e1`，tag `v0.5.2`，纯 Go 变更，前端包沿用 0.5.1；旗舰 `go.mod` 钉到 `v0.5.2`，`GOWORK=off` 构建、`go test ./...`、门禁、e2e-registry 59/59 / e2e-managed 23/23 / e2e-shell 104/104 全绿）

## 与方案文档不一致的现状（需先修正口径）
- `web/src/shell/notesHost/` 与 16 个 `*Host/` 目录已在壳层收敛 C8 删除；胶水现位于 `web/src/integrations/notes/`（articleRef/collectRef/marketRef/warningRef/pluginRef/editor）与 `web/src/integrations/projects/`（LocalRunCard、ProjectsCapabilityHost），约 1.9k 行。Phase 1/3 的删除目标改为这两个目录。
- 后端内核 Go 仍钉 `workbench v0.3.0`（前端已 0.4.0）；内核没有 `host` 包，`broker` 只有 Provide/DeclareConsumer/RegisterSlot/ContributeSlot，没有 Available/Invoke/扩展点。
- 模块私有 `LLMRequest` 实际 10 处（文档写 12）；`main.go` 1484 行、`ai_adapters.go` 222 行、`internal/broker/adapters*.go` 581 行，数字与文档一致。
- Go 跨业务导入：deploy → frp/localsvc/projects，frp → localsvc（hostkit 保留）。前端跨模块导入 42 处：schedule 24、notes 15、projects 3。
- Phase 4（托管连接器 + 进程托管）推翻此前「外部连接器不做进程托管」的决定（已确认）。

## 执行顺序（每个阶段单独提交，阶段结束停下来汇报）
1. 分支：从 `feat/shell-convergence`（未推送）切出 `feat/service-registry`；内核仓另开 `feat/v0.5-registry`，联调用仓外 GOWORK。
2. Phase 0 内核后端：新增 `host` 包（Context/Registrar）、`module.FeatureBinder`、`broker/invoke.go`（Available/Invoke/InvokeVoid）、`broker/extension.go`（扩展点 + CollectExtensions）、`syncer.MetaProvider`、泛型描述符 `broker.Capability[Req,Res]`；`App.Register` 自动完成注入、收集同步/首页/特性绑定；Manifest 增加事件发布/订阅登记；`moduletest` 提供 fake host；补单测，并把下方「架构补强」的门禁在本阶段全部落地。
3. Phase 0 内核前端：sdk 增加 `HostUIApi.openModal`、slash/block/selection 槽位类型；shell 增加 useSlotSlashItems/useSlotBlocks/useCapabilityAvailable。
4. Phase 0.5：删除 19 个 `modules/*/go.mod/go.sum` 和 `release-workbench-modules.sh`，导入路径改为 `dashbord/modules/<x>`，`examples/schedule-workbench` 改 replace；`check-kernel-boundary.mjs` 改为按包导入做门禁（deploy/frp 先进过渡白名单）。
5. Phase 1 notes ↔ rss：两个模块实现 Registrar、提供 notes.*.v1 能力；rss 改用 Invoke 调用 notes.create.v1；删除 rssNoteSink/rssTokenVerifier/aiNotes/aiRSS；前端声明 4 个 notes 槽位，ArticlePicker 迁入 rss，`NoteTarget`/`BookReader` 去掉对 notesApi 的直接导入。
6. Phase 2A–2D（后端分 4 批）：AI 直连并删除 ai_adapters.go → schedule 日历扩展点和只读能力 → Blob 通道、push 订阅、清空 internal/broker、main.go 降到 ≤350 行、flagship.go 刷新表改为自声明 → 清零 deploy/frp 跨包导入并锁定门禁。
7. Phase 3A–3D（前端分 4 批）：markdown/theme/Mermaid/dates/quickParse 下沉到 @workbench/ui → collect/market/warnings/plugin 区块槽位化，删除 integrations/notes → schedule 编辑弹窗改为能力委托 → projects 槽位反转，删除 integrations/projects，前端跨模块导入锁定为「只允许 `import type` 导入 `@workbench-modules/*/contract`」。
8. Phase 4（已确认，Phase 3 之后）托管连接器 Supervisor；Phase 5 全量回归，内核打 tag 前单独确认。

## 架构补强（已确认，Phase 0 起即为门禁）
- 契约叶子包：每个提供方都有 `modules/<x>/contract`，只放能力 ID 常量、请求/响应结构体、错误码、`broker.Capability[Req,Res]` 描述符；提供方注册和消费方调用都用同一个描述符。
- 契约包导入白名单：只能导入标准库和 `workbench/broker`；不能导入 `dashbord/*`，也不能导入其他契约包；共用类型（如 Link）下沉到内核。
- 业务包只能导入其他模块的 `/contract`（hostkit 例外）；用 go/ast 扫描禁止契约包出现 interface 和非 `Validate()` 的方法。
- 契约版本：`.v1` 只能新增可选字段，不兼容变更走 V2；每个能力配提供方维护的 JSON 金样测试。
- 前端契约：每个模块有 `@workbench-modules/<x>/contract`，只导出类型和 ID 常量；lint 只放行 `import type` 导入 contract。
- 事件登记：Manifest 声明 Emits/Subscribes；拓扑校验门禁拒绝悬空订阅和不合规的事件名。
- 区块无损保留：模块关闭时，未注册的块要原样保留原始属性；必须测试「关闭模块 → 编辑 → 保存 → 重新开启」后字节一致。
- 表访问门禁：模块的 SQL 只能访问自己前缀的表（静态扫描）。
- 本地能力（ProvideWithLocal）传递的 Go 类型只能来自 hostkit 或内核。
- 运行时加固：模块后台 goroutine 统一包 recover；文档表述改为「源码隔离不变，第三方依赖版本统一」。
- 同步清单等价：自动收集得到的同步模块元数据（优先级、默认勾选、本机专属、刷新事件）要与旧版 flagship.go 做快照比对，结果一致。
- 备选（Phase 4 再定）：从契约结构体导出 JSON Schema，供第三方连接器和 TS 生成类型使用。**Phase 4 决定暂不做**：托管连接器只需清单；等出现仓外契约消费方再做。

## 每批的不变量与验收（AGENTS.md）
- 不改表、entityID、payload；同步适配器自动收集后要与原来字节等价，二次同步 0 字节；flagship.go 原 switch 的刷新事件逐项对照迁移。
- 首页块 ID、次序、feature 不变：`go test ./cmd/dashbord -run TestFrontend` 必须通过。
- 门禁：`go vet ./...`、`go test -race ./...`、`make check-kernel-boundary`、`web pnpm run build`，e2e-shell / e2e-plugins 视批次运行。

## 已确认的决定
- 分支：暂不合并，新分支从 feat/shell-convergence 切出，等整体彻底完善后再合入 main。
- 版本：内核 Go 直接升到 v0.5.0，与前端版本号对齐（打 tag 前仍单独确认）。
- Phase 4：做，推翻「不做进程托管」的旧决定，按 Phase 1→4 顺序实施（排在 Phase 3 之后）。
