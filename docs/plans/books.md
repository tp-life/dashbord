# 阅读 · 本地书架（EPUB / PDF）· 设计方案

> 状态：🚧 实现中（2026-12-15，分支 `feat/books`，基于 `feat/clipper`）
> 形态：「阅读」（`rss`）模块内的书架；后端独立包 `internal/modules/books`；独立同步模块 `books`。

## 背景
「阅读」模块（`rss`）目前只有 RSS、推送、视频和播客。用户想在这里加上本地书籍：读 EPUB/PDF，记阅读进度，加划线、选词笔记和多色高亮，并接上 AI、笔记、统计和首页。

已确认的决策（2026-12-15）：
- **书籍文件**：上传到同步 S3 桶里的独立目录 `blobs/books/<sha256>`，用同步密钥加密。在「同步」那里显示文件概览。其他设备**不自动下载**，由用户手动选择下载。
- **标注**存在书籍自己的表里，不写进收藏。可以一键「送到收藏 / 今日笔记」。
- **导入来源**：上传/拖入文件、监听本机书库目录、从收藏文件转入、浏览器扩展发送。
- **首期一起做**：AI 伴读和选词翻译、笔记联动与导出、阅读统计和首页组件、书内搜索、书签和目录。


## 同步归属（AGENTS.md 1.1）
**新增一个独立的同步模块 `books`**，属于第 2 种情况。UI 仍放在「阅读」里，功能开关跟随 `rss`。
- 同步：书籍元数据（含小封面）、各设备的阅读进度、标注、书签、每日阅读统计、书籍文件（走独立的 blob 通道）。
- 不同步，并在代码注释里写明原因：本机文件状态（`book_files.local/remote/local_path`）、监听目录路径（本机路径）、目录和全文检索缓存（可以重新生成）、阅读器排版偏好。排版偏好作为本机设置保存，也可以考虑放进 `preferences`。
- 需要登记的地方：`internal/store/sync.go`（`SyncModBooks`、`AllSyncModules`）、`internal/syncer/adapters/books.go`、`cmd/dashbord/main.go`、`web/src/components/SyncSettingsPanel.tsx` 里的 `MODULE_META`，以及 `engine.go` 里 `emitModuleChanged` 发出的 `books` 刷新事件。

## 数据模型（dashbord.db，新文件 `internal/store/books.go`）
- `books`：id(UUID)、file_sha256、format(epub|pdf)、title、author、language、publisher、size、pages、cover（WebP，≤48KB，同步，这样其他设备不下载文件也能显示封面）、status(want|reading|finished)、tags、rating、origin_device、added_at、finished_at、updated_at。如果导入的文件 sha256 已经存在，就关联到原来那本书，不重复建。
- `book_progress`：**每台设备一行**，entity ID 用 `SyncDeterministicUUID5("books","progress",bookID,deviceID)`，所以多台设备不会互相冲突。字段：locator（EPUB 用 CFI；PDF 用 `{page, y}`）、percent、chapter、updated_at。打开书时，如果其他设备读得更靠后，就提示「在 X 上读到 第N章，跳转？」。
- `book_annotations`：id、book_id、kind(highlight|note|bookmark)、style(highlight|underline|squiggly)、color（复用 `store.HighlightColors`，再加一个 red）、locator（EPUB 用 CFI 范围；PDF 用 `{page, rects:[归一化 0–1 坐标]}`）、exact/prefix/suffix（文本引用，用于兜底重新定位，规范化方式和 `normalizeCollectHighlight` 一样）、note（Markdown）、chapter、page_label、created/updated。
- `book_reading_days`：(date, device_id, book_id) → seconds、pages。entity ID 用 UUIDv5，多台设备的数据直接相加，不会冲突。
- 只存本机、不同步：`book_files`(sha, local, remote, local_path, source)，`book_local` 设置（监听目录、自动上传开关）。

## 后端（新包 `internal/modules/books`，路由 `/api/books/*`）
- **文件存储**：参照 `internal/modules/collect/blobs.go`，本机放在 `<data>/books/files/<sha[:2]>/<sha>`。监听目录里的书只登记 `local_path`，不复制。远端复用 `syncer.Engine.BlobChannel` 和 `Seal`（AAD 用对象 key），前缀是 `blobs/books/`。后台任务自动**上传**（有开关）。**下载只能手动触发**：`POST /api/books/{id}/download`。
- **文件概览**：`GET /api/books/files` 返回每本书的状态（本机 / 云端 / 仅云端）、大小和总量。远端清理沿用收藏的保守规则：书在整个数据集里都删除了，并且超过 30 天，才删远端对象。
- **导入**：multipart 上传；`POST /from-collect/{itemId}`（硬链接或复制收藏里的 blob，sha 相同）；`POST /import-url`（扩展使用，服务端下载，有大小上限）。服务端用 Go 解析元数据：EPUB 读 OPF 的标题、作者、封面；PDF 读页数和 Info 字典。解析不到的字段，由前端第一次打开时用 pdf.js 补上。
- **目录监听**：定期扫描，计算 sha256 后入架；文件被删掉时只改本机状态，不删除这本书。
- 标注、进度、书签、统计的 CRUD：用户发起的每次写入都调用 `RecordSyncChange(SyncModBooks, …)`；`Sync*` 方法里不调用。
- 扩展：新增 scope `books:write`（`internal/store/api_tokens.go` 的 `ExtensionScopes`），在 PDF 页面的弹窗里加「发送到书架」。

## 前端（`web/src/modules/rss/books/`）
- 依赖：**foliate-js**（MIT，作为 ESM vendor 进来；负责 EPUB 分页和滚动、CFI、标注 overlayer、书内搜索、目录）和 **pdfjs-dist**（Apache-2.0；canvas 加文本层，用来选择文字；高亮作为 overlay 矩形叠加）。两者都通过 `import()` 懒加载，不增加主包体积。
- 入口：`FeedPanel` 左栏加一个「书架」智能分组。书架视图用封面网格，带状态和标签筛选，云端独有的书显示角标和「下载」按钮。
- 阅读器 `BookReader.tsx`：
  - 目录、书签、标注列表放在侧栏，可以按颜色和类型筛选；书内搜索。
  - 排版设置：字号、行距、主题（浅色 / 护眼 / 深色）、分页或滚动；PDF 支持适合宽度和缩放。
  - 选中文字弹出工具条：4–5 种颜色高亮、下划线或波浪线、写笔记、复制、翻译 / 解释（AI）、引用到今日笔记、送到收藏、生成卡片（复用 `GenerateCardsModal`）。工具条的交互参照 `collect/SnapshotReader.tsx`。
  - 点击已有标注可以改颜色、改样式、编辑笔记或删除。
  - 进度：翻页时防抖保存（约 2 秒），离开时立即保存。
  - 阅读计时：页面可见、并且最近 2 分钟有翻页或滚动时，才累计时长。
- AI：复用 `rss/Companion.tsx`，传入当前章节或当前几页的文本作为上下文；后端用 `internal/ai`。
- 笔记：「导出标注」按章节分组，每条带颜色和笔记，生成一篇 Markdown 笔记；可以再导出一次，更新同一篇笔记。引用到今日笔记时复用 `store.DailyNoteID`。
- 统计：书架顶部显示今日时长、连续天数和近 30 天热力条。
- 首页组件 `books-reading`（在读）：显示封面、进度条和「继续阅读」。需要同时登记 `HomeModule.tsx` 的 `blocks` 和 `buildDefaultOrder`，以及 `main.go` 的 `defaultHomeOrder` 和 `defaultBlockFeature`（rss）。
- 同步面板：在 `SyncSettingsPanel` 的 books 条目下加「书籍文件」概览：数量、总大小、每本书的状态，可以勾选后批量下载。

## 分批
1. 后端：表、文件存储、各种导入、API、同步适配器和 blob 通道，加上测试。
2. 阅读器：书架、EPUB 和 PDF 阅读、进度、目录、搜索、书签、多色标注和笔记、标注侧栏。
3. 联动：AI、笔记导出和引用、卡片、统计、首页组件、目录监听、扩展、同步面板的文件概览。

## 验证
- `go test ./internal/store/... ./internal/syncer/adapters/... ./internal/modules/books/...`：在 `books_test.go` 里模拟两台设备同步，覆盖以下情况：
  - 双向增删改
  - 进度按设备分开、互不覆盖
  - 离线时双方都改了同一条标注
  - 第二次同步上传 0 字节
  - 快照和整机备份的恢复往返
  - 凭据和本机路径不会上传
- blob 通道：上传后，另一台设备上显示「仅云端」，手动下载后 sha256 一致；没有手动操作时不会下载任何东西。
- 端到端：先跑 `make web`，再 `go build`，在隔离端口上启动。导入一个 EPUB 和一个 PDF，做以下检查：
  - 划线、多色和笔记保存后刷新，位置能正确恢复
  - 进度能恢复
  - 书内搜索可用
  - 导出标注成笔记
  - 首页组件的拖动、侧栏、宽度、隐藏都能保存，刷新后保持
- `cd web && npm run build` 通过类型检查。

## 实现状态（2026-12-15）
- 第一批（后端、同步模块 books、加密文件通道）：050f1a4。
- 第二批（书架、EPUB/PDF 阅读器、多色划线与笔记、进度、书内搜索、AI 伴读接口）：f5dc907。
- 第三批（首页「在读」组件、本机书库目录与上传设置、同步面板「书籍文件」概览与手动下载、收藏文件「在书架中阅读」、扩展 1.5.0「发送到书架」、引用追加到今日笔记）：见本批提交。
- 安全：EPUB 资源在 foliate 加载前清洗脚本/事件属性并注入 CSP；服务器模式下（无本机文件浏览能力）不能设置书库目录。
- `books.changed` 为纯实时事件，不写入最近活动。
- 已在隔离端口用无头 Chrome 跑通：导入、划线/笔记/书签、刷新后进度恢复、搜索、目录跳转、导出、首页组件侧栏/宽度/隐藏保存后刷新保持、书库目录扫描、收藏转书架（按 sha256 去重）、今日笔记引用。
- 未做端到端验证：AI 伴读（需要配置模型）、跨设备文件上传/下载（需要真实同步存储；有单元测试覆盖）、扩展弹窗（需要在 Chrome 里手动加载）。
