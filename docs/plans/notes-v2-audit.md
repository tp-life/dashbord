# 笔记 V2 验收记录

2026-12-29，基线 `4cd4cb9`。对照[45 项产品决策](./notes-v2-overview.md)、[分阶段退出条件](./notes-v2-implementation.md)、[体验](./notes-v2-experience.md)、[领域模型](./notes-v2-domain.md)和[同步方案](./notes-v2-sync.md)复核。阶段 0 至 8 的主要功能均已接入。以下记录可复现的验证范围，未覆盖的发布条件单列。

## 九个阶段

| 阶段 | 本次补齐的行为 | 验证入口 |
|---|---|---|
| 0　兼容与边界 | 旧路径兼容读取，新格式独立写入，未知类型和高版本拒绝恢复。业务事务内登记待投递键，启动和定时补交，远端合入不回发 | [三设备新旧路径、模块时间点和整机恢复](../../internal/syncer/adapters/notes_archive_sync_test.go) · [中断与重放](../../modules/notes/sync_delivery_test.go) · [旧格式与正文上限](../../modules/notes/phase0_compat_test.go) |
| 1　保存与历史 | 迟到回执保留后续修改，保护稿解锁后恢复，三方逐段选择，过期确认拒绝，历史可逐段恢复或另存副本 | [编辑会话与历史](../../modules/notes/editor_session_test.go) · [双端合并与重启](../../scripts/e2e-notes-reading.mjs) |
| 2　目录与搜索 | 按需读取目录和标题，虚拟列表、全文增量索引、组合筛选、段落定位、跨页替换及撤销，工作台搜索沿用权限规则 | [查询、重建、分页与降级](../../modules/notes/search_index_test.go) · [浏览器实测](./notes-v2-search-performance.md) |
| 3　阅读与视图 | 分设备进度、自己的光标与导航、回访入口、视图恢复、隐私清除。恢复工作区不重复增加访问次数 | [阅读状态同步](../../internal/syncer/adapters/notes_phase3_sync_test.go) · [双浏览器续读](../../scripts/e2e-notes-reading.mjs) |
| 4　闪记与收件箱 | 统一入箱、按捕获记录批量整理、失败重试、重新入箱、手动追加、提取和移动、稳定锚点、静态摘录与实时引用。日程和卡片通过公开能力返回保存情况 | [记录与整理事务](../../modules/notes/capture_integration_test.go) · [双端合并](../../internal/syncer/adapters/notes_phase4_sync_test.go) · [批量整理](../../scripts/e2e-notes-organize.mjs) |
| 5　附件与保护 | 可选隐藏标题图标，当前及历史附件加密，支持迁移、配额预估、分片校验、按需取回、批量固定、补传、下载和核验后释放 | [保护范围与改密](../../modules/notes/phase5_attachments_test.go) · [隐藏元数据](../../modules/notes/private_metadata_test.go) · [传输与回滚](../../modules/notes/blob_transfer_test.go) |
| 6　多端编辑 | 三种模式、临时和固定页签、双栏独立导航和保存、专注模式、大纲、统计、分平台改键与冲突提示、手机优先阅读 | [专注、对照与窄屏](../../scripts/e2e-notes-focus.mjs) · [快捷键与历史](../../scripts/e2e-notes-reading.mjs) |
| 7　离线与迁移 | 按需、目录及全库缓存，离线新建、编辑、搜索、附件暂存和幂等补交。标准 Markdown 相对路径导出，完整知识库包预检、基线核对、保护副本和回退 | [停服冷启动与身份隔离](../../scripts/e2e-notes-offline.mjs) · [迁移包与 Markdown](../../modules/notes/phase7_offline_migration_test.go) · [损坏包、过期确认与回退](../../scripts/e2e-notes-organize.mjs) |
| 8　知识库 AI | 七种范围、可选本地概念检索、发送前预览、一次性授权、来源版本复核、撤权、引用校验、回看、五种写入和有条件撤销 | [范围、并发与撤销](../../modules/notes/phase8_ai_guards_test.go) · [本机模型替身](../../scripts/e2e-notes-ai.mjs) |

## 本次复现并修复的数据丢失问题

在独立临时库中将两篇笔记一起回收，再恢复一份包含正常页面和未来版本页面的快照。旧逻辑跳过第二篇后仍执行清理，第一篇被覆盖，第二篇查询返回 `not found`。现在[恢复入口](../../modules/notes/sync_adapter.go)先检查页面版本和可解析性，遇到过高版本、非法 JSON、空载荷或缺失页面 ID 时，在写入前拒绝整次恢复。[回归测试](../../modules/notes/batch_manage_test.go)核对两篇原文标题和回收批次保持不变。[恢复事务](../../modules/notes/restore_transaction.go)把笔记所属表放进同一事务，提交失败时撤回本次新装的文件，保留同名已有文件。宿主设置和外部摘要独立处理。

边界检查对 notes 的双向导入执行严格限制。本次未引入业务模块互引。仓库其他范围仍有存量跨模块契约导入，例如 [assets 引用 collect](../../modules/assets/collect_import.go)、[schedule 引用 projects](../../modules/schedule/weak_refs.go) 和 [books 引用 rss](../../modules/books/host_bridges.go)。整改需由各消费端改用本地消息结构和公开能力。当前检查放行这些位置不能作为全仓符合规则的依据。

## 新增批量管理

在「笔记 → 全部笔记 → 批量管理」按标题或标签筛选，支持跨筛选保留选择、全选全部匹配项、只看已选和清空。添加或移除标签、置顶或取消置顶只影响选中页。移动与回收包含所有活动子页面，父子同时选择保留层级。回收前列出完整范围，可返回修改。成功后可撤销，或在 30 天内按同一批次恢复。远程已发布文件保持原状。

- [领域规则](../../modules/notes/batch_manage.go)以笔记为聚合，批次只表达本次操作与确认版本。拒绝加密路径、目录环、解除继承的 AI 隐藏和标签超限。加密页以及含加密后代的整树操作需单独处理。
- [事务实现](../../modules/notes/store_batch_manage.go)在一个 SQLite 事务内校验活动子树和所有受影响页面的版本，只写变化字段。冲突后关闭弹窗并重新选择。提交后逐页登记 `notes/note/<页面 ID>`，回收是可恢复的更新。登记失败单独提示。v8 迁移在业务事务内保留待投递记录，进程中断后可以补交。页面刷新复用 `notes.changed`，选择集是临时界面状态。批量选择不增加便携偏好、首页块或同步模块。
- [批量测试](../../modules/notes/batch_manage_test.go)覆盖部分写失败回滚、版本冲突、重复操作、保护、目录层级和独立回收批次。[多设备测试](../../internal/syncer/adapters/notes_batch_sync_test.go)覆盖并发正文、标签、置顶、弱引用、双向回收和恢复、再次同步无推送、快照、独立备份与宿主整机按模块恢复。
- [浏览器脚本](../../scripts/e2e-notes-batch.mjs)使用临时数据目录，覆盖 51 篇跨页全选、增删标签、回收确认与撤销、目录移动保留层级及 390 像素窄屏置顶。生产构建后运行 `node scripts/e2e-notes-batch.mjs`。

## 大稿与断网验证

正式 HTTP 路由验证普通正文和大量 JSON 转义字符恰好 4 MiB 时均可保存，超出一个字节拒绝。浏览器额外输入 1,398,102 个汉字，触发超限后关掉标签页并重新打开，验证恢复全部修改，缩短后确认服务端正文及本机草稿清理。普通大稿和加密后的大稿通过工作区 IndexedDB 独立表存储，事务完成后才替换指针。密文草稿另外验证关闭浏览器、重新解锁与提交。首次测试缩短稿件时误把存储切换当成提交完成，改为同时核对已保存提示、待交键清除和服务端内容后通过。

## 上线与恢复

- 建议先导出完整知识库包，预检原件和外链缺项，再统一升级各设备。旧端读不到新版写入，过渡期避免同时在旧版继续编辑。禁止将已升级的数据目录交给旧客户端直接写入。
- 修订同步和原件同步均可关闭。模块时间点及整机备份仍包含本机已有的修订和可验证原件。未下载文件、无法核实的密文和外链需核对清单。备份无法撤回以前导出、发布或发送给第三方的内容。
- 知识库包确认后会按快照覆盖。预检对比同标识页面及本机独有页面，页、视图或其他受检实体变化后需重新预检。手动导入前只轮换最近一份本机加密保护副本。下载后包含普通明文，妥善保管。512 MiB 是含 Base64 的 HTTP 请求上限，整包在内存中组装。文件系统、笔记数据库和宿主设置没有共用事务，文件安装失败执行补偿，宿主设置等外部写入失败单独报告。
- 离线冷启动及加密待交要求 HTTPS 或 localhost，先联网打开工作区并缓存所需范围。当前宿主为单所有者。受保护内容不提供明文离线缓存，解锁令牌不备份。浏览器拒绝存储或配额耗尽时请保留当前窗口，确认已保存后再关闭。客户端显示本机提交结果，跨端进度由工作台展示。
- 选区提取按完整 Markdown 段落处理，重复内容无法定位时要求重选。扩展未收到回执的请求身份仅在当前运行环境内保存。语义检索使用本机中英文词项和概念组成的稀疏向量。问答回看限当前工作区内存中最近 15 条、最长 30 分钟。主动保存的答案按普通笔记同步。

## 验证与未覆盖范围

在临时目录运行生产前端、独立 Go 二进制与 Chrome。未操作个人知识库、外部对象桶或真实付费模型。首轮专注回归中对照栏斜杠菜单曾超时，补充选区与浏览器帧同步后复跑。初次基准的失败轮次、首次样本、精确词范围和 100 次 P95 见[性能记录](./notes-v2-search-performance.md)。

- `make check-kernel-boundary`、`go test -count=1 ./...`、`go vet ./modules/notes/... ./internal/syncer/...`、笔记和同步专项竞态检测、`git diff --check`。
- `npm --prefix web run build` 包含 TypeScript 检查。Vite 仍提示部分分块超过 520 kB。浏览器端设置 `DASHBORD_BIN` 指向带生产静态资源的程序，分别执行 `node scripts/e2e-notes-名称.mjs`，名称为 `batch`、`focus`、`reading`、`organize`、`offline`、`ai` 和 `search`。仅快速回归时为搜索设置 `NOTES_SMOKE=1`。
- 旧通道使用原始对象后端模拟，尚未运行历代发行版与生产 S3 互联。触屏使用 Chrome 窄视口，原生 iOS、Android、平板输入法及弱网仍需实机验收。跨端故事拆入浏览器和多设备适配器测试，未在两台物理设备上连续演练。未测超大整库备份的峰值内存或真实外部模型的答案质量。
