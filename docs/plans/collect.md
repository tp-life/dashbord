# 收藏 · 设计方案

> 状态：✅ 一期与二期 PWA 分享入口已在 `feat/collect` 分支实现（2026-12-09，未提交）；浏览器扩展视情况再做。
> 形态：原生模块，模块 ID `collect`，界面名「收藏」，侧栏分组「效率」，新模块默认关闭。
> 关联：[笔记](notes-schedule.md)、[笔记增强](notes-history.md)、[阅读](rss.md)、[视频笔记](video-notes.md)、[警示](warnings.md)（引用块写法）、[功能模块开关](module-switch.md)。

用来管理书签类内容：收藏链接、文字摘抄、视频、音频、文件，可以打标签、写简短备注，按类型、标签、来源快速找回。

## 0. 已确认的决策

| 问题 | 决策 |
|---|---|
| 形态 | **原生模块**。不做插件（KV 配额与同步粒度不够，无法在阅读、播放条、笔记等原生界面加收藏入口），不做外部连接器（核心个人数据，不应依赖外部进程）。想直接用 Linkding / Karakeep 这类现成服务时另走连接器，与本模块无关 |
| 与「稍后查看」 | 稍后查看**保持不变**，仍是看完即清的临时队列；收藏是长期归档 |
| 与阅读的「收藏文章」 | 阅读的星标**改为写入收藏模块**（`source = rss:<文章自然键>`），旧数据做一次幂等迁移；阅读的「收藏」标签页改为收藏模块按 `source=rss` 的筛选视图 |
| 文件内容 | 元数据**一定同步**；文件内容**可选同步**（默认关闭），打开后按 sha256 寻址存到同步后端；单文件上限默认 100 MB，超过只同步元数据 |
| 快速收藏 | 一期：应用内按钮 + 快速收藏弹窗（全局快捷键）+ 书签小工具（bookmarklet）；二期：PWA 分享入口（Web Share Target）、浏览器扩展视情况 |
| 标签 | 收藏**单独一套标签表**，命名规则与笔记一致，按全局标签的结构设计，以后可以升级为共用 |
| 与笔记的边界 | **分开**：笔记存自己写的内容，收藏存别处来的东西和一句评价。两者用「转为笔记」和「笔记中引用收藏」互通（§7） |
| 同步归属 | **新增独立同步模块 `collect`**（AGENTS.md 1.1 第 2 种） |

## 1. 定位与边界

### 1.1 收藏 vs 笔记

| | 笔记 | 收藏 |
|---|---|---|
| 内容 | 自己写的长文 | 链接、视频、音频、文件、别人的摘抄 |
| 自己写的部分 | 内容本身 | 一两句备注 |
| 组织方式 | 页面树、层级 | 平铺，按标签、类型、来源筛选 |
| 主要操作 | 编辑、发布、加密、历史版本 | 快速存、筛选、找回、预览或播放 |
| 数量级 | 几十到几百 | 可能上千 |

判断办法：**原始来源没了，这条内容还有没有意义？** 有意义的是笔记，没有意义的是收藏。

为了不让收藏慢慢长成第二个笔记：

- 「文字」类型**必须带出处**（URL、书名、文章 ID 或手填的来源说明），存的是原文摘抄。
- 备注 `note` 是**纯文本，上限 500 字**；编辑时接近上限会提示「内容较多，转为笔记？」。
- 没有出处的灵感、想法放笔记（笔记以后的「收件箱」快速记录属于笔记这边）。

### 1.2 收藏 vs 稍后查看

稍后查看（`rss_articles.later`）不动。稍后查看里的条目可以一键「收藏」，收藏后是否移出稍后查看由用户在弹窗里勾选（默认不移出）。

## 2. 数据模型（`dashbord.db`）

```sql
CREATE TABLE IF NOT EXISTS collect_items (
  id          TEXT PRIMARY KEY,           -- UUID；来自其他模块的收藏用 UUIDv5(source) 保证跨设备一致
  kind        TEXT NOT NULL,              -- link | text | video | audio | file
  title       TEXT NOT NULL DEFAULT '',
  url         TEXT NOT NULL DEFAULT '',   -- link/video/audio 的地址；text 的出处链接
  url_norm    TEXT NOT NULL DEFAULT '',   -- 规范化 URL（去 utm_* 等跟踪参数、去尾斜杠、host 小写），用于查重
  content     TEXT NOT NULL DEFAULT '',   -- text：摘抄原文；link：页面摘要（可选）
  note        TEXT NOT NULL DEFAULT '',   -- 简短备注，纯文本 ≤ 500 字
  source      TEXT NOT NULL DEFAULT '',   -- manual | rss:<RSSArticleSyncID> | note:<note_id> | share | bookmarklet …
  source_label TEXT NOT NULL DEFAULT '',  -- 出处的人类可读说明（书名、站点名、订阅源名）
  meta        TEXT NOT NULL DEFAULT '{}', -- JSON：站点名、作者、封面 URL、时长、平台+视频 ID、发布时间等（按 kind 不同）
  file_sha256 TEXT NOT NULL DEFAULT '',   -- kind=file/audio/video（本地文件）时指向 collect_blobs
  pinned      INTEGER NOT NULL DEFAULT 0,
  archived    INTEGER NOT NULL DEFAULT 0,
  created_at  DATETIME NOT NULL,
  updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_collect_items_kind ON collect_items(kind, created_at);
CREATE INDEX IF NOT EXISTS idx_collect_items_url ON collect_items(url_norm);
CREATE INDEX IF NOT EXISTS idx_collect_items_source ON collect_items(source);

CREATE TABLE IF NOT EXISTS collect_tags (
  id         TEXT PRIMARY KEY,            -- UUIDv5(规范化名称)：离线两端各建同名标签会自然合并
  name       TEXT NOT NULL,               -- 显示名（保留用户输入的大小写）
  color      TEXT NOT NULL DEFAULT '',
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS collect_item_tags (
  item_id TEXT NOT NULL,
  tag_id  TEXT NOT NULL,
  PRIMARY KEY (item_id, tag_id)
);
CREATE INDEX IF NOT EXISTS idx_collect_item_tags_tag ON collect_item_tags(tag_id);

-- 文章/网页快照（阅读迁移过来的正文、链接收藏时可选保存的正文）
CREATE TABLE IF NOT EXISTS collect_snapshots (
  item_id    TEXT PRIMARY KEY,
  content_gz BLOB NOT NULL DEFAULT x'',   -- gzip 的 HTML
  size       INTEGER NOT NULL DEFAULT 0,
  updated_at DATETIME NOT NULL
);

-- 文件内容登记（按内容寻址，多条收藏可以指向同一个文件）
CREATE TABLE IF NOT EXISTS collect_blobs (
  sha256      TEXT PRIMARY KEY,
  name        TEXT NOT NULL DEFAULT '',   -- 原始文件名
  mime        TEXT NOT NULL DEFAULT '',
  size        INTEGER NOT NULL,
  local       INTEGER NOT NULL DEFAULT 0, -- 本机是否有内容（本机状态，不同步）
  remote      INTEGER NOT NULL DEFAULT 0, -- 同步后端是否已有内容（本机观察到的状态，不同步）
  created_at  DATETIME NOT NULL
);

-- 收藏 ↔ 笔记 弱引用（§7）
CREATE TABLE IF NOT EXISTS collect_note_links (
  item_id    TEXT NOT NULL,
  note_id    TEXT NOT NULL,
  kind       TEXT NOT NULL,               -- derived（由收藏转成的笔记）| embed（笔记中引用了这条收藏，可再生索引）
  created_at DATETIME NOT NULL,
  PRIMARY KEY (item_id, note_id, kind)
);

-- 全文搜索（可再生，不同步）
CREATE VIRTUAL TABLE IF NOT EXISTS collect_fts USING fts5(
  title, content, note, url, source_label, tags,
  content='', tokenize='trigram'          -- trigram 支持中文子串搜索
);
```

说明：

- 不建跨表硬外键，不用 `ON DELETE CASCADE`；删除条目时由 store 层同一事务删除它的标签关联、快照和 `derived` 链接。
- `collect_blobs` 不随条目删除，而是在后台做引用计数回收：没有任何条目引用、且超过 7 天的 blob 删除本机文件（同步后端上的副本由同一规则清理，见 §4.4）。
- `meta` 只存可移植信息，不存本机路径。

## 3. 条目类型

| kind | 必填 | 展示 | 打开方式 |
|---|---|---|---|
| link | url | 网站图标、标题、站点名、摘要、封面 | 新标签页打开；有快照时可以「阅读快照」 |
| text | content + 出处（url 或 source_label 至少一个） | 引用块样式，下面是出处 | 展开全文，复制 |
| video | url（YouTube / B站 / 直链）或本地文件 | 封面 + 时长 | 复用 `shell/video` 播放器（画中画、浮窗） |
| audio | url（播客单集 / 直链）或本地文件 | 封面 + 时长 | 复用 `AudioDock` 播放 |
| file | 本地文件 | 文件图标、名称、大小、类型 | 图片/PDF 内置预览，其他类型下载；本机没有内容时显示「仅元数据 · 点击下载」 |

**类型自动识别**（快速收藏时）：

- 粘贴 URL：按域名和路径识别 YouTube / B站 → video，播客 enclosure / `.mp3` `.m4a` → audio，其余 → link。识别结果只是默认值，用户可以改。
- 粘贴大段非 URL 文本 → text（要求补出处）。
- 拖入或选择文件：按 MIME 判断 audio / video / file（图片、PDF 也归 file）。

**链接元数据抓取**：后端 `GET` 目标页（复用现有 `httpx` 客户端、超时 10 秒、只读前 1 MB），解析 `<title>`、Open Graph、`og:image`、`og:site_name`、favicon。B站和 YouTube 复用阅读模块里已有的元数据获取逻辑。抓取失败不影响保存，可以稍后点「重新获取」。封面只存 URL，不下载图片。

**保存网页快照**（可选，默认关闭）：收藏链接时勾选「保存正文」，复用阅读模块的正文提取逻辑，结果 gzip 后存入 `collect_snapshots`。单条快照上限 2 MB。

## 4. 文件存储

### 4.1 本机存储

- 目录：`<数据目录>/collect/blobs/<sha256 前 2 位>/<sha256>`；数据目录跟随现有配置（Linux 默认 `~/.local/share/dashbord`）。
- 上传接口边写边算 sha256，写入临时文件后再原子改名；同一个 sha256 已经存在时直接复用。
- 单文件上传上限：默认 **1 GB**（本机），可以在设置里调整。

### 4.2 内容同步（可选）

- 设置项 `collect_sync_files`（**本机偏好，不同步**，默认关闭）和 `collect_sync_file_max_mb`（默认 100）。只有配置了同步后端时才能打开。
- 同步后端本身就是 S3 兼容存储（`internal/syncer/backend.go`），文件内容存到同一个桶里的 `blobs/collect/<sha256>`，**用现有的同步加密密钥加密**（`syncer.Seal`，对象 key 作为 AAD），和其他同步数据一样端到端加密。
- 上传：后台任务扫描 `local=1 AND remote=0 AND size <= 上限` 的 blob，逐个上传，成功后标记 `remote=1`。上传前先 HEAD 检查，已存在就跳过。
- 下载：**按需**。另一台设备打开、预览或播放时才下载；也可以在条目上「保存到本机」，或者在设置里打开「自动下载 ≤ N MB 的文件」。
- 文件内容**不进 outbox，也不进快照**；同步记录里只有元数据。sha256 是内容的哈希，内容不可变，所以不存在冲突。

### 4.3 未开启内容同步时

另一台设备上只显示元数据和「此文件只在 <来源设备名> 上」。来源设备名取 blob 首次登记时同步过来的 `origin_device`（存在条目的 `meta` 里，属于可移植信息）。

### 4.4 回收

- 本机：没有条目引用且超过 7 天的 blob 删除本机文件。
- 同步后端：由**最后一个删除引用的设备**负责删除远端对象有竞争风险，所以采用保守策略：远端 blob 只在「整个同步数据集里都没有条目引用它」且超过 30 天时，由打开了文件同步的设备在定期维护中删除。宁可多留，不误删。

## 5. 快速收藏入口

### 5.1 一期

1. **收藏模块内**：顶部「+」按钮，粘贴区（直接 Ctrl+V 链接、文本或图片），拖放文件区域。
2. **快速收藏弹窗**：全局快捷键（默认 `Ctrl/⌘+Shift+S`，可以改）在任意页面打开。读取剪贴板做类型识别，显示标题、类型、标签（输入时自动补全）、备注，回车保存。
3. **其他模块的收藏按钮**：
   - 阅读：文章列表、阅读器、稍后查看抽屉（替换原星标）。
   - 音频播放条 `AudioDock`、视频播放器：收藏当前单集或视频。
   - 笔记：选中文字后右键「收藏为摘抄」（出处自动设为 `note:<note_id>`，标题取笔记标题）。
   - 收藏后按钮变为已收藏状态，再点打开该条收藏的编辑面板（不直接取消，避免误删备注）。
4. **书签小工具**：设置页提供一个可拖到书签栏的链接，执行
   `window.open('<dashbord 地址>/#collect/new?url=…&title=…&text=<选中文字>', …)`，在小窗里打开快速收藏表单。有选中文字时默认类型为 text，出处为当前页面。

### 5.2 二期

- **PWA 分享入口**：在 `web/public/manifest.webmanifest` 中加 `share_target`（POST + multipart，支持 url、text、files）。由 Service Worker 接收请求，转给 `/#collect/new`。手机通过 server 模式安装 PWA 后，系统「分享」菜单就能直接收藏。
- **浏览器扩展**（已实现，2026-12-14）：`extension/`（Chrome / Edge MV3，纯 JS 无构建），面板「收藏 › 设置 › 浏览器扩展」提供下载（`/api/collect/extension.zip`）和扩展令牌。
  - 鉴权：接入令牌 `dbt_…`，权限 `collect:write`（新建、修改、快照、查重、标签）+ `rss:subscribe`（订阅页面上的 RSS）；只开放 `internal/core/token_scopes.go` 白名单里的路由，令牌仅本机有效、不同步。来自扩展源（`chrome-extension://` 等）的请求必须带令牌，不认 Cookie。
  - 功能：弹窗（标题/备注/标签、整页或选中文字、已收藏时改为更新备注和标签、发现 RSS 一键订阅）、右键菜单（此页/选中文字/链接）、`Alt+Shift+D` 不弹窗直接收藏、可选的「已收藏」图标角标（需要额外的 tabs 权限）。
  - 快照：扩展把当前页面 HTML 随请求发送（`page_html`），服务端用它提取正文，登录后可见的页面也能保存；超过约 5 MB 时退回服务端下载。
  - 摘抄保留格式：扩展同时发送选区 HTML（`content_html`），服务端过滤后转成 Markdown 存入 `content`，`meta.format = "markdown"`，界面按 Markdown 渲染；纯文本作为回退。摘抄里的图片仍是原站地址。
  - 快照图片本地化（收藏设置「快照保存图片」，默认开）：快照保存后在后台下载正文图片（Referer 为原网页，单张 ≤ 5 MB、每篇 ≤ 30 MB、不收 SVG），存入收藏文件存储，`<img>` 改为 `/api/collect/blobs/<sha>`，原地址留在 `data-orig-src`。引用通过 `collect_snapshot_refs`（本机缓存，按快照 `updated_at` 增量重算）和笔记正文里的同类链接计入 GC；开启文件同步时图片随之同步。查看快照时本机缺图会先尝试从同步存储拉取，失败则回退到原地址。快照改为同源内联渲染（DOMPurify），不再用沙箱 iframe，否则无法加载本地图片。
  - 收藏转笔记：有快照时把正文转成 Markdown 追加到笔记（「## 正文」），图片仍指向本地文件。
  - 完整存档（SingleFile 式，内联 CSS 和图片）：占用空间大，暂不做。

### 5.3 重复检测

保存时按 `url_norm` 查重；已有同链接时提示「已收藏于 <日期>」，可以选择「打开已有」「仍然新建」「合并备注和标签到已有」。来自其他模块的收藏因为 ID 是确定的，重复点击只会打开已有条目。

## 6. 界面

- **主视图**：左侧筛选栏（全部 / 置顶 / 各类型 / 标签列表带计数 / 来源 / 已归档），右侧列表。列表有两种视图：**卡片**（带封面，适合链接和视频）和**紧凑列表**（适合大量文字和文件）。视图选择存为本机偏好。
- **顶部**：搜索框（全文 + `tag:` `kind:` `site:` 前缀语法）、排序（收藏时间 / 更新时间 / 标题）、多选后批量打标签、归档、删除。
- **详情面板**（右侧抽屉）：按类型的预览或播放器、可编辑的标题、标签、备注，出处链接，关联笔记列表，「转为笔记」按钮。
- **工作台组件**：「最近收藏」（span 4，显示最近 8 条）和「随机回顾」（每天随机展示一条较早的收藏，帮助重新看到旧收藏，可在组件设置里关闭）。
- **路由**：`#collect`、`#collect/item/<id>`、`#collect/tag/<tag_id>`、`#collect/new?…`（快速收藏表单）。

## 7. 与笔记互通

1. **转为笔记**：根据收藏生成一篇新笔记，正文模板如下：
   ```markdown
   > 摘抄或摘要
   来源：[标题](url)
   <div data-collect="<item_id>"></div>

   备注内容……
   ```
   新笔记的位置默认是笔记根目录（可选择父页面）。同时写入 `collect_note_links(kind=derived)`。原收藏保留，详情里显示「已有笔记」并可跳转。
2. **笔记中引用收藏**：Tiptap 节点 `collectBlock`，写法参照 `warningBlock` / `marketBlock`。
   - 斜杠命令 `/收藏`：搜索并选择一条收藏插入。
   - Markdown 存储为 `<div data-collect="<item_id>"></div>`，**笔记正文只保存 ID**。
   - 渲染：链接显示为卡片，视频和音频显示为可播放的卡片，文件显示文件卡片，文字显示为引用块。
   - 收藏不存在时（被删除或尚未同步过来）显示「已失效的收藏」+「移除块」按钮，不报错。
   - 笔记保存时后端解析 `data-collect`，维护 `collect_note_links(kind=embed)`（可再生索引，不同步）。
   - 加密笔记中**允许**插入（只存 ID，不泄露收藏内容，渲染在解锁后进行）。
   - 发布笔记：块渲染为静态卡片（标题、链接、备注），不嵌入文件内容和播放器。
3. **笔记被删除**：`derived` 链接由 store 层删除，不影响收藏本身。
4. **标签**：两边都按规范化名称（去首尾空格、全角转半角、英文小写）比较。全局搜索里 `tag:xxx` 同时查笔记和收藏。

## 8. 从阅读迁移

阅读模块现在的收藏：`rss_articles.starred` + `rss_starred_snapshots`，在 `rss` 同步模块中按字段 HLC 同步。

**迁移（启动时执行，幂等）**：

1. 对每篇 `starred=1` 的文章，计算 `item_id = UUIDv5(ns, "rss:" + RSSArticleSyncID(kind, feedURL, guid))`。
2. 本机不存在该条目时创建：`kind` 按文章判断（视频 → video，播客 → audio，其他 → link），标题、链接、`source_label`=订阅源名、`meta` 带文章发布时间和作者，`created_at` = 原收藏时间（没有就用文章时间）。快照复制到 `collect_snapshots`。
3. 迁移是**本地派生**：创建条目时调用 `RecordSyncChange`，两台设备各自迁移出来的是同一个 ID，内容相同，同步时自然合并。
4. 迁移完成后在 `app_settings` 记 `collect_rss_migrated=1`（本机标记，不同步）。

**迁移后的阅读模块**：

- 星标按钮改为「收藏」按钮，写入收藏模块（同样用确定性 ID）；按钮状态 = 该 ID 的收藏是否存在。
- 阅读的「收藏」标签页改为收藏模块 `source LIKE 'rss:%'` 的筛选视图。
- 文章清理规则从「保留 starred 文章」改为「保留 starred 或被收藏引用的文章」，正文快照以收藏模块为准。
- `starred` 字段**保留但不再写入**，`rss` 适配器继续同步它以兼容尚未升级的设备；后续版本再移除。
- 风险：另一台设备还是旧版本时，在旧版点的星标不会出现在新版的收藏里，直到旧设备升级后迁移。可以接受，在发布说明里写明。

收藏模块被关闭（功能开关）时，阅读里的收藏按钮隐藏，已收藏的数据不受影响。

## 9. 标签

- 标签 ID = `UUIDv5(ns, 规范化名称)`，规范化规则同 §7.4。两台设备离线各建同名标签会得到同一个 ID。
- 重命名：只改显示名 `name`；如果新名字规范化后和另一个已有标签相同，提示「合并到已有标签」，合并时改写关联后删除旧标签。
- 删除标签：只删除标签和关联，不删除条目。
- 条目上的标签按**集合**同步与合并（§10.5）。
- 颜色、排序是标签自身的字段，可以在筛选栏拖动排序。

## 10. 多端同步（AGENTS.md 1.2 检查清单）

**归属：新增独立同步模块 `collect`。**需要登记的位置：`internal/store/sync.go`（`SyncModCollect` 常量 + 开关字段）、`internal/syncer/adapters/collect.go`、`cmd/dashbord/main.go`、`web/src/components/SyncSettingsPanel.tsx`。

| 同步 | 不同步（原因） |
|---|---|
| 条目（含标签 ID 集合）、标签、快照、`derived` 笔记链接、文件元数据（sha256、名称、MIME、大小、来源设备） | 文件内容（走 §4.2 的独立通道）、`collect_blobs.local/remote`（本机状态）、FTS 索引与 `embed` 链接（可再生）、`collect_sync_files` 等本机偏好、视图选择、迁移标记 |

1. **Outbox 写入钩子**：所有用户发起的写操作（新建、编辑、删除、置顶、归档、打标签、批量操作、标签增删改、排序）都调用 `RecordSyncChange("collect", entityType, id, deleted)`。实体类型：`item`、`tag`。`entityID` 与 `ExportAll` 使用的 ID 完全一致：条目用 `collect_items.id`（来自其他模块的是确定性 UUIDv5），标签用名称派生的 UUIDv5。快照和标签关联**不是独立实体**，随所属条目导出。
2. **防回环**：`SyncUpsertCollectItem` / `SyncDeleteCollectItem` / `SyncUpsertCollectTag` / `SyncDeleteCollectTag` 不调用 `RecordSyncChange`。导出 payload 做规范化：标签 ID 排序、`meta` 按 key 排序序列化、去掉本机字段（`local`、`remote`、FTS）、快照 gzip 使用固定压缩级别且不写 mtime（保证同内容同字节）。二次同步上传 0 字节。
3. **跨模块弱引用**：`source`（`rss:` / `note:`）、`collect_note_links.note_id`、笔记中的 `data-collect` 都是弱引用，没有硬外键。远端同步来的条目引用本机尚不存在的文章或笔记时照常显示，出处显示为不可跳转的文字。业务层只在新建或修改引用目标时校验（`old == nil || newSource != old.Source`）。不使用 `ON DELETE CASCADE`，不会误删其他模块的数据。
4. **凭据与本机路径**：收藏模块没有凭据字段。文件只同步内容哈希和元数据，**不同步本机路径**；本机路径由 sha256 推导。不读取用户磁盘上的任意文件（只处理用户主动上传或拖入的文件）。
5. **离线并发与确定性收敛**：
   - 条目使用**字段级合并**（复用 rss 适配器的 `FieldHLCs` 做法）：`title`、`note`、`content`、`url`、`kind`、`meta`、`pinned`、`archived` 各自记 HLC；`base.LocalDirty` 时，某个字段本地未推送的修改不会被远端较新的 `base.BaseHLC` 覆盖，只有远端该字段 HLC 更大时才采用远端值。
   - **标签集合**按增删合并：保存 base 时的集合，本地和远端分别和 base 比较算出增加和删除，合并结果 = base + 双方增加 − 双方删除。
   - 来自其他模块的收藏、阅读迁移、标签都使用确定性 ID，两端离线重复生成会自然合并。
   - 一端删除、另一端离线修改：沿用引擎现有的冲突副本机制（`sync_conflicts`），保留修改后的版本并提示。
6. **快照与整机备份往返**：`ExportAll`、`ExportEntity`、`ApplyRemote`、`RestoreSnapshot` 都要覆盖条目、标签、标签关联、网页快照和 `derived` 链接。`RestoreSnapshot` 后重建 FTS 和 `embed` 索引。文件内容不在快照中；恢复后 blob 状态按本机文件和远端是否存在重新探测。
7. **实时刷新与界面文案**：`engine.go` 的 `emitModuleChanged` 为 `collect` 发出刷新事件，收藏模块、工作台组件和阅读的收藏视图都监听刷新。`SyncSettingsPanel.tsx` 的 `MODULE_META` 新增：
   - 包含：收藏条目（链接/文字/视频/音频/文件元数据）、标签、网页快照、收藏转笔记的关联
   - 排除：文件内容（在收藏设置中单独开启）、全文索引、本机文件状态、视图偏好
   - 同时更新 `rss` 一项的文案：「收藏文章」改为「收藏文章（已迁移到收藏模块，旧字段兼容同步）」。
8. **同步回归测试**：见 §12。

## 11. 接口（`/api/collect`）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/items?kind=&tag=&source=&q=&archived=&cursor=&limit=` | 列表与搜索（游标分页） |
| POST | `/items` | 新建（JSON；带 `source` 时服务端计算确定性 ID，已存在返回已有条目和 `existed: true`） |
| GET / PATCH / DELETE | `/items/{id}` | 读取、修改、删除 |
| POST | `/items/batch` | 批量打标签、去标签、归档、删除 |
| POST | `/items/{id}/refresh-meta` | 重新抓取链接元数据 |
| POST | `/items/{id}/snapshot` | 保存或更新网页快照 |
| POST | `/items/{id}/to-note` | 转为笔记 |
| GET | `/lookup?url=` / `/lookup?source=` | 查重、查询其他模块的收藏状态（批量：`POST /lookup`） |
| GET / POST / PATCH / DELETE | `/tags`、`/tags/{id}` | 标签管理（重命名冲突时返回 409 + 合并建议） |
| POST | `/tags/{id}/merge` | 合并标签 |
| POST | `/blobs` | 上传文件（multipart 流式），返回 sha256 和元数据 |
| GET | `/blobs/{sha256}` | 下载或预览（支持 Range，供音视频拖动进度）；本机没有时触发从同步后端拉取 |
| POST | `/fetch-meta` | 快速收藏弹窗里预览 URL 元数据（不保存） |

server 模式下：上传、下载接口受现有登录鉴权保护；URL 元数据抓取复用 `internal/httpx/netguard.go` 的 SSRF 防护（禁止访问内网地址）。

## 12. 测试

**store 层**：URL 规范化与查重；标签名规范化与确定性 ID；删除条目时清理关联；blob 引用计数回收；FTS 中文子串搜索。

**同步适配器**（`internal/syncer/adapters/collect_test.go`，双设备模拟）：

- 双向增删改：条目、标签、快照、标签关联；
- 字段级并发：A 改备注、B 改标题 → 都保留；A、B 同时改备注 → HLC 大的胜出；
- 标签集合并发：A 加 x、B 加 y、B 删 z → 合并为 base + x + y − z；
- 离线各自从阅读收藏同一篇文章、各自建同名标签 → 合并为一条或一个，不产生冲突副本；
- 一端删除、一端修改 → 生成冲突副本；
- 跨模块弱引用：条目的 `source` 指向不存在的文章或笔记、笔记中的 `data-collect` 指向不存在的条目 → 正常导入、正常显示；
- 二次同步 0 字节；
- 快照回滚与整机按模块恢复往返，FTS 重建后可搜索；
- 阅读迁移：两台设备各自迁移后同步，条目数等于去重后的收藏数；迁移重复执行无变化。

**文件同步**：上传后另一端按需拉取、内容哈希校验；超过上限的只同步元数据；加密后的对象不能被直接读取；远端回收不删除仍被引用的 blob。

**前端**：类型自动识别；快速收藏弹窗；书签小工具参数解析；`collectBlock` 渲染与失效状态。

## 13. 实施步骤（`feat/collect`）

1. **后端基础**：数据表、store 层、`/api/collect` 条目与标签接口、URL 元数据抓取、FTS。
2. **同步**：`collect` 同步模块与适配器、字段级合并、测试（§12 同步部分）。
3. **前端主界面**：模块注册（侧栏「效率」分组、功能开关默认关闭）、列表与筛选、详情抽屉、标签管理、搜索。
4. **文件**：本机 blob 存储、上传和预览、音视频复用现有播放器；然后是可选的内容同步与回收。
5. **入口**：快速收藏弹窗与快捷键、阅读/播放条/笔记中的收藏按钮、书签小工具。
6. **阅读迁移**：迁移逻辑、阅读收藏视图改造、清理规则调整、`SyncSettingsPanel` 文案。
7. **笔记互通**：转为笔记、`collectBlock`、`embed` 索引、发布渲染。
8. **工作台组件**：最近收藏、随机回顾。
9. **二期**：PWA 分享入口；浏览器扩展视情况。

每一步结束时跑完整同步测试，第 2 步之后的每一步都要保证二次同步 0 字节。

## 14. 待定

- 快速收藏的默认快捷键是否会与现有快捷键冲突（实现时核对 `shell` 中的快捷键注册）。
- 「随机回顾」组件是否需要，还是并入每周回顾。
- 文件同步是否需要按标签或类型选择性同步（一期不做）。
