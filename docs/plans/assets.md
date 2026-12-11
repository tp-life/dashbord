# 素材中心 · 设计方案

> 状态：📝 方案评审中（2026-12-11，待确认后按期在 `feat/assets` 分支实现）
> 形态：原生模块，模块 ID `assets`，界面名「素材中心」（侧栏简称「素材」），侧栏分组「效率」，新模块默认关闭。
> 关联：[笔记](notes-history.md)、[收藏](collect.md)、[功能模块开关](module-switch.md)、[桌面端](desktop-app.md)、[服务端模式](server-mode.md)。

用来统一管理分散在多个 OSS 桶与本机目录中的创作素材（图片、视频片段、音频/BGM/音效及通用创作文件），提供多维度标签、项目素材包、音视频快速预览与打点、版权追踪、剪辑目录一键落地、以及面向多端同步的元数据管理。

---

## 0. 已确认的决策

| 问题 | 决策 |
|---|---|
| 定位与素材类型 | **统一多媒体素材库**：首期重点支持图片（image）+ 视频（video）+ 音频（audio），底层预留通用创作文件（file：字幕、字体、LUT、工程模板），统一打标签与按项目打包 |
| 存储接入模式 | **多 OSS 双向管理 + 可选本机目录挂载**：支持多 S3 兼容桶（阿里云 OSS / 腾讯云 COS / Cloudflare R2 / 七牛 Kodo / AWS S3 / MinIO / 自定义），支持上传、按前缀增量扫描纳管存量文件、跨桶复制与安全删除；同时支持挂载本机目录（只建索引不强制上传，大体积视频原片可留本地，常用素材放 OSS） |
| 标签与组织 | **分组标签 + 多对多素材集/项目包 + 智能筛选 + 桶目录视图**：标签支持维度分组（用途/情绪/风格/版权等）与自由标签；素材可加入多个项目包；支持按画幅/时长/主色调/未打标等智能筛选，并可随时切回 OSS 桶前缀目录树浏览 |
| 视频制作能力 | 全部纳入（分期落地）：音视频元信息自动提取 + 悬停帧雪碧图/音频波形预览（复用 `VideoDock`/`AudioDock`）；S3 Multipart 分片上传 + 私有桶预签名 Range 流式播放；项目素材包一键落地到本机剪辑目录；版权/授权与一键导出署名清单；时间码片段打点与备注检索 |
| 图片与增值能力 | 全部纳入（分期落地）：一键多格式复制 + 桶级 CDN 处理模板；与笔记/图床/收藏联动；上传前轻压缩/转 WebP/去 EXIF/封面画幅裁剪；复用 `internal/ai` 手动触发视觉打标与自然语言检索；SHA-256 去重与多桶存储看板 |
| OSS 安全与删除 | **桶级权限 + 安全删除**：每个桶可配置「前缀白名单」和「只读/读写」开关；删除素材默认仅移出素材库索引（保留 OSS 原文件），真正删除远端对象需显式勾选并经过 `ConfirmModal` 二次确认 |
| 存量扫描与流量 | **秒级扫描入库 + 懒提取**：扫描仅跑 `ListObjectsV2` 秒建索引；上传新文件时本地直接计算哈希/元数据/缩略图；存量 OSS 图片优先走桶 CDN 缩略图模板或按需缓存，存量音视频在查看预览或手动点「批量补全元信息」时通过预签名 Range 流按需提取，防误刷下行流量 |
| 侧栏位置与开关 | 原生内置模块，归入侧栏「**效率**」分组（紧邻日程、笔记、收藏），接入模块开关且**默认关闭** |
| 多端同步归属 | **新增独立同步模块 `assets`**（`AGENTS.md` 1.1 第 2 种）：同步 OSS 桶配置（密钥受 `sync_credentials` 开关控制）、素材元数据、分组标签、素材集、版权信息与时间码打点；本机目录按「逻辑卷名 + 相对路径」同步元数据，各设备单独绑定本机绝对路径；二进制原文件留在 OSS，缩略图与波形只存本机可再生缓存 |

---

## 1. 定位与边界

### 1.1 素材中心 vs 收藏 vs 笔记

| 维度 | 笔记 (`notes`) | 收藏 (`collect`) | 素材中心 (`assets`) |
|---|---|---|---|
| 核心对象 | 自己撰写的长文与知识沉淀 | 别人的网页链接、摘抄、临时归档文件 | 供写作与视频制作反复调用的**创作资产**（图片、B-roll、BGM、音效、字体/LUT） |
| 存储位置 | SQLite + 单图床 | SQLite + 本地/同步小文件 blob | **多 OSS 桶（主）+ 本机大素材卷（辅）** |
| 组织方式 | 页面树 + 标签 | 平铺列表 + 扁平标签 | 视觉瀑布/网格 + **分组标签 + 项目素材包 + 桶目录树** |
| 核心操作 | 编写、发布、加密、版本 | 快速收集、阅读/摘抄、找回 | 视觉挑片、画幅/时长/主色调筛选、时间码打点、复制 CDN 链、一键落地剪辑目录 |
| 数量与体积 | 百级文档 | 千级轻量条目 | 千～万级多媒资产，单文件可达数 GB |

边界原则：**「收藏」存外部信息消费的留存，「素材中心」管创作生产用的资产。** 两者通过「从收藏一键转存为素材」单向流转，互不侵入数据模型；「笔记」通过复用素材中心的 OSS 桶作为图床 + 编辑器 `/素材` 选择器实现联动。

### 1.2 支持的素材类型（`kind`）

- `image`：PNG / JPEG / WebP / GIF / AVIF / HEIC / SVG（注：SVG 预览在沙箱 `<img>` 中渲染，不直接 inline 执行脚本）
- `video`：MP4 / MOV / MKV / WebM / M4V
- `audio`：MP3 / WAV / FLAC / M4A / OGG / AAC
- `file`：SRT / ASS / VTT（字幕）、CUBE / 3DL（LUT）、TTF / OTF / WOFF2（字体）、PSD / AI / PRPROJ / DRP 等通用创作文件

---

## 2. 数据模型

### 2.1 `dashbord.db`（持久化业务表，参与多端同步）

```sql
-- 1. 存储源：多个 S3/OSS 桶 + 本机逻辑素材卷
CREATE TABLE IF NOT EXISTS asset_sources (
  id                TEXT PRIMARY KEY,              -- UUID
  name              TEXT NOT NULL,                 -- 显示名，如「阿里云图床」「R2 视频库」「NAS 剪辑盘」
  kind              TEXT NOT NULL,                 -- s3 | local
  provider          TEXT NOT NULL DEFAULT '',      -- aws | r2 | cos | oss | kodo | minio | custom | local
  endpoint          TEXT NOT NULL DEFAULT '',
  region            TEXT NOT NULL DEFAULT '',
  bucket            TEXT NOT NULL DEFAULT '',
  access_key        TEXT NOT NULL DEFAULT '',
  secret_key_enc    TEXT NOT NULL DEFAULT '',      -- s.cipher 加密；受 sync_credentials 控制
  path_style        INTEGER NOT NULL DEFAULT 0,
  public_acl        INTEGER NOT NULL DEFAULT 0,
  public_base       TEXT NOT NULL DEFAULT '',      -- CDN / 自定义域名
  allowed_prefixes  TEXT NOT NULL DEFAULT '[]',    -- JSON 数组，空数组表示全桶，如 ["assets/", "covers/"]
  upload_prefix     TEXT NOT NULL DEFAULT 'assets/{yyyy}/{mm}/',
  read_only         INTEGER NOT NULL DEFAULT 0,    -- 1 = 只读纳管，禁止上传与删除远端对象
  cdn_presets_json  TEXT NOT NULL DEFAULT '[]',    -- JSON: [{id, name, suffix, kind_filter, is_thumb}]
  is_default        INTEGER NOT NULL DEFAULT 0,    -- 默认上传源
  sort_order        INTEGER NOT NULL DEFAULT 0,
  created_at        DATETIME NOT NULL,
  updated_at        DATETIME NOT NULL
);

-- 2. 素材主表（元数据）
CREATE TABLE IF NOT EXISTS assets (
  id                  TEXT PRIMARY KEY,            -- 确定性 UUIDv5("asset", source_id, object_key)
  source_id           TEXT NOT NULL,               -- 弱引用 asset_sources.id（无硬外键）
  object_key          TEXT NOT NULL,               -- OSS key 或本机逻辑卷下以 "/" 分隔的规范化相对路径
  kind                TEXT NOT NULL,               -- image | video | audio | file
  title               TEXT NOT NULL DEFAULT '',    -- 可编辑标题，默认文件名去后缀
  filename            TEXT NOT NULL DEFAULT '',
  mime_type           TEXT NOT NULL DEFAULT '',
  size_bytes          INTEGER NOT NULL DEFAULT 0,
  sha256              TEXT NOT NULL DEFAULT '',    -- 内容哈希（上传/本地扫描直接算；远端存量按需算）
  etag                TEXT NOT NULL DEFAULT '',
  remote_modified_at  DATETIME,
  width               INTEGER NOT NULL DEFAULT 0,
  height              INTEGER NOT NULL DEFAULT 0,
  aspect_ratio        TEXT NOT NULL DEFAULT '',    -- 16:9 | 9:16 | 1:1 | 4:3 | 3:4 | 21:9 | other
  duration_ms         INTEGER NOT NULL DEFAULT 0,  -- 音视频时长（毫秒）
  fps                 REAL NOT NULL DEFAULT 0,     -- 视频帧率
  video_codec         TEXT NOT NULL DEFAULT '',
  audio_codec         TEXT NOT NULL DEFAULT '',
  bitrate             INTEGER NOT NULL DEFAULT 0,
  dominant_color      TEXT NOT NULL DEFAULT '',    -- 主色调 #rrggbb（图片/视频封面）
  meta_status         TEXT NOT NULL DEFAULT 'pending', -- pending | ready | failed
  meta_json           TEXT NOT NULL DEFAULT '{}',  -- EXIF / 采样率 / 声道 / 颜色组等扩展 JSON
  ai_summary          TEXT NOT NULL DEFAULT '',    -- AI 视觉描述（三期）
  ai_ocr              TEXT NOT NULL DEFAULT '',    -- AI 提取画面文字（三期）
  license_type        TEXT NOT NULL DEFAULT 'unknown', -- owned | cc0 | commercial | attribution | personal | unknown
  license_source_url  TEXT NOT NULL DEFAULT '',
  license_source_name TEXT NOT NULL DEFAULT '',    -- 平台/作者名，如「Artlist」「Unsplash · John」
  attribution_text    TEXT NOT NULL DEFAULT '',    -- 视频简介署名文案
  note                TEXT NOT NULL DEFAULT '',    -- 使用备注
  rating              INTEGER NOT NULL DEFAULT 0,  -- 0..5
  favorite            INTEGER NOT NULL DEFAULT 0,
  origin              TEXT NOT NULL DEFAULT 'upload', -- upload | scan | notes | collect:<id>
  trashed_at          DATETIME,                    -- 非空表示在索引回收站中
  created_at          DATETIME NOT NULL,
  updated_at          DATETIME NOT NULL,
  field_hlcs_json     TEXT NOT NULL DEFAULT '{}',  -- 供同步字段级合并使用的 HLC 记录
  UNIQUE(source_id, object_key)
);

CREATE INDEX IF NOT EXISTS idx_assets_source ON assets(source_id, trashed_at);
CREATE INDEX IF NOT EXISTS idx_assets_kind ON assets(kind, trashed_at, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_assets_sha256 ON assets(sha256) WHERE sha256 != '';
CREATE INDEX IF NOT EXISTS idx_assets_aspect ON assets(aspect_ratio) WHERE aspect_ratio != '';

-- 3. 标签分组（维度：用途 / 情绪 / 风格 / 版权 / 场景等）
CREATE TABLE IF NOT EXISTS asset_tag_groups (
  id          TEXT PRIMARY KEY,                    -- UUIDv5("asset-tag-group", norm(name))
  name        TEXT NOT NULL,
  color       TEXT NOT NULL DEFAULT '',
  sort_order  INTEGER NOT NULL DEFAULT 0,
  created_at  DATETIME NOT NULL,
  updated_at  DATETIME NOT NULL
);

-- 4. 标签
CREATE TABLE IF NOT EXISTS asset_tags (
  id          TEXT PRIMARY KEY,                    -- UUIDv5("asset-tag", norm(name))
  group_id    TEXT NOT NULL DEFAULT '',            -- 弱引用 asset_tag_groups.id，空=未分组自由标签
  name        TEXT NOT NULL,
  color       TEXT NOT NULL DEFAULT '',
  sort_order  INTEGER NOT NULL DEFAULT 0,
  created_at  DATETIME NOT NULL,
  updated_at  DATETIME NOT NULL
);

-- 5. 素材-标签关联（随 asset 实体以 tag_ids 集合形式同步）
CREATE TABLE IF NOT EXISTS asset_item_tags (
  asset_id TEXT NOT NULL,
  tag_id   TEXT NOT NULL,
  PRIMARY KEY (asset_id, tag_id)
);
CREATE INDEX IF NOT EXISTS idx_asset_item_tags_tag ON asset_item_tags(tag_id);

-- 6. 素材集 / 项目素材包（多对多）
CREATE TABLE IF NOT EXISTS asset_collections (
  id                  TEXT PRIMARY KEY,            -- UUID
  name                TEXT NOT NULL,
  description         TEXT NOT NULL DEFAULT '',
  cover_asset_id      TEXT NOT NULL DEFAULT '',    -- 弱引用 assets.id
  project_id          TEXT NOT NULL DEFAULT '',    -- 可选弱引用 projects.id
  export_profile_json TEXT NOT NULL DEFAULT '{}',  -- 导出子目录映射配置
  pinned              INTEGER NOT NULL DEFAULT 0,
  archived            INTEGER NOT NULL DEFAULT 0,
  sort_order          INTEGER NOT NULL DEFAULT 0,
  created_at          DATETIME NOT NULL,
  updated_at          DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS asset_collection_items (
  collection_id TEXT NOT NULL,
  asset_id      TEXT NOT NULL,
  sort_order    INTEGER NOT NULL DEFAULT 0,
  note          TEXT NOT NULL DEFAULT '',          -- 该素材在本项目包里的用途说明（如「片头 0:05 镜头」）
  added_at      DATETIME NOT NULL,
  PRIMARY KEY (collection_id, asset_id)
);

-- 7. 音视频时间码打点（独立同步实体，防双端并发打点覆盖）
CREATE TABLE IF NOT EXISTS asset_markers (
  id          TEXT PRIMARY KEY,                    -- UUID
  asset_id    TEXT NOT NULL,                       -- 弱引用 assets.id
  start_ms    INTEGER NOT NULL,
  end_ms      INTEGER NOT NULL DEFAULT 0,          -- 0 = 单点标记；> start_ms = In/Out 片段区间
  label       TEXT NOT NULL DEFAULT '',
  color       TEXT NOT NULL DEFAULT '',
  note        TEXT NOT NULL DEFAULT '',
  created_at  DATETIME NOT NULL,
  updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_asset_markers_asset ON asset_markers(asset_id, start_ms);

-- 8. 智能筛选视图（保存常用复合筛选条件）
CREATE TABLE IF NOT EXISTS asset_saved_filters (
  id          TEXT PRIMARY KEY,                    -- UUID
  name        TEXT NOT NULL,
  icon        TEXT NOT NULL DEFAULT '',
  query_json  TEXT NOT NULL DEFAULT '{}',          -- {kind, aspect_ratio, tag_ids, license_types, duration_min/max, untagged...}
  sort_order  INTEGER NOT NULL DEFAULT 0,
  created_at  DATETIME NOT NULL,
  updated_at  DATETIME NOT NULL
);
```

### 2.2 本机专属表与可再生缓存（**不同步**）

```sql
-- 放在 dashbord.db，但明确排除同步：每台设备对本地逻辑卷的绝对路径绑定与扫描状态
CREATE TABLE IF NOT EXISTS asset_local_bindings (
  source_id           TEXT PRIMARY KEY,
  local_root_path     TEXT NOT NULL DEFAULT '',    -- 支持 ~/ 展开；本机绝对路径
  default_export_dir  TEXT NOT NULL DEFAULT '',    -- 剪辑落地默认目录
  last_scan_at        DATETIME,
  last_scan_summary   TEXT NOT NULL DEFAULT '{}',  -- JSON: {added, updated, missing}
  updated_at          DATETIME NOT NULL
);

-- 本机探活/失效状态（不污染主表、不触发同步）
CREATE TABLE IF NOT EXISTS asset_local_status (
  asset_id       TEXT PRIMARY KEY,
  remote_missing INTEGER NOT NULL DEFAULT 0,       -- 1 = 最近一次扫描/校验发现远端或本地文件已缺失
  checked_at     DATETIME NOT NULL
);

-- 全文检索（FTS5，可再生，不同步）
CREATE VIRTUAL TABLE IF NOT EXISTS assets_fts USING fts5(
  asset_id UNINDEXED,
  title,
  filename,
  note,
  ai_summary,
  ai_ocr,
  license_source_name,
  attribution_text,
  markers_text,
  tokenize='unicode61'
);
```

**可再生缩略图/雪碧图/波形缓存**（放在 `cache.db` + `<dataDir>/cache/assets/`，不参与同步）：
- `cache.db` 建 `asset_media_cache(asset_id TEXT PRIMARY KEY, fingerprint TEXT, thumb_rel TEXT, sprite_rel TEXT, sprite_meta_json TEXT, waveform_json TEXT, byte_size INTEGER, last_accessed_at DATETIME)`。
- `fingerprint` = `etag`（OSS）或 `size:mtime`（本地），源文件变化自动失效重建。
- 默认磁盘上限 **2 GB**（可在素材中心设置调整），后台定期按 `last_accessed_at` 执行 LRU 清理。

---

## 3. 底层 `internal/objstore` 升级（向后兼容）

现有 `internal/objstore/s3.go` 仅含 `Put / PutPrivate / Get / Head / List / Delete`。为支撑素材中心的大视频与私有桶浏览，对 `objstore` 做以下增量扩展（不破坏 `notes` 与 `syncer` 现有调用）：

1. **AWS SigV4 预签名 URL**：
   - `PresignGet(key string, expires time.Duration, responseDisposition string) (string, error)`
   - `PresignPut(key string, contentType string, expires time.Duration) (string, error)`
   - 用于：① 私有桶图片/视频/音频浏览器直连预览与 Range 拖动播放；② `ffprobe` / `ffmpeg` 直接通过 HTTP Range 探测远端大视频头帧；③ 一键生成 1h / 24h / 7d 临时分享链接。
2. **S3 Multipart 分片上传**：
   - `CreateMultipartUpload` / `UploadPart` / `CompleteMultipartUpload` / `AbortMultipartUpload`
   - 前端大文件（> 16 MB）按 8～16 MB 分片经后端流式转发（或配置 CORS 后直传），支持实时进度、取消上传与自动 Abort 清理残留分片。
3. **流式上传与对象复制**：
   - `PutStream(ctx, key, body io.ReadSeeker, size int64, contentType string)`（避免大文件全量读入内存）
   - `CopyObject(ctx, srcBucket, srcKey, dstKey string)`（同桶移动/重命名/归档免下行流量；跨桶复制支持流式管线）。
4. **目录分隔列表（`ListDelimited`）**：
   - 支持 `ListObjectsV2` 的 `delimiter=/`，返回 `CommonPrefixes` + `Contents`，支撑「OSS 桶目录树视角」的高效按层展开。
5. **连接与权限探测（`TestConnection`）**：
   - 只读桶仅校验 `ListObjectsV2(max-keys=1)`；读写桶额外可选执行一次 `.dashbord-probe` 写入并立即删除，精准反馈 AK/SK、Endpoint、PathStyle、CORS 或权限问题。

---

## 4. 存储源管理、安全边界与媒体处理管线

### 4.1 桶级权限与前缀白名单

- **`allowed_prefixes`**：例如一个公用阿里云 OSS 桶里既有线上业务代码也有素材目录，配置 `["assets/", "video-raw/"]` 后，扫描器**只列举**白名单前缀，上传/删除/复制接口强制校验目标 `object_key` 必须落在白名单内，越界一律返回 `403`。
- **`read_only`**：开启后，所有上传、覆盖、删远端对象请求均被服务端拒绝；仍允许在素材中心内自由打标签、写备注、打时间码、加入素材集。
- **安全删除流程**：
  1. 常规删除 = 软删移入「素材回收站」（`trashed_at = now`），不动 OSS 原文件，随时可还原；
  2. 彻底清理 = 移出索引（默认**不删** OSS 原文件）；
  3. 仅当用户手动勾选「同时删除 OSS 远端原文件」（只读源置灰不可选）并通过 `ConfirmModal`（`scene: "assets_delete_remote"`，清晰展示桶名与对象 Key）确认后，才调用 `objstore.Delete`。本地卷永远不允许通过 Web 界面直接 `os.Remove` 用户的原片文件（仅移出索引，防止误删剪辑工程原片）。

### 4.2 扫描与增量索引

- **OSS 增量扫描**：按 `allowed_prefixes` 分页跑 `ListObjectsV2`，依据后缀推断 `kind`（忽略 0 字节目录占位对象），计算确定性 ID `UUIDv5("asset", source_id, object_key)`：
  - 新增对象：`INSERT`，`meta_status = 'pending'`，秒级完成；
  - 已有对象：仅当 `etag` 或 `size_bytes` 变化时更新并将 `meta_status` 重置为 `pending`；
  - 本次未出现的已有对象：标记 `asset_local_status.remote_missing = 1`，**绝不自动删除**用户的标签、备注与时间码打点，在界面提示「远端已缺失」由用户决定清理或重新关联。
- **本机目录扫描**：仅当本机在 `asset_local_bindings` 绑定了有效目录时可用。递归遍历（自动忽略隐藏文件、`.git`、`node_modules`、剪辑缓存目录如 `CacheClip` / `Render Files`），统一转为 POSIX 相对路径存入 `object_key`，计算确定性 ID；扫描时直接顺带做轻量元信息提取（图片读 header 拿宽高、音视频跑 `ffprobe`，大文件 SHA-256 放低优先级后台队列以免卡 I/O）。

### 4.3 缩略图、雪碧图与音频波形管线（懒提取 + 省流量）

- **工具检测**：启动时探测 `ffmpeg` 与 `ffprobe` 路径（通过 `/api/assets/capabilities` 暴露给前端）。本机可用时优先走后端提取；若在无 `ffmpeg` 环境（如精简容器），自动降级为前端 `<video>`/`AudioContext` 提取基础元信息并回传 `PATCH /api/assets/{id}/probe-client`。
- **上传新文件**：文件已在本地，上传完成后异步立刻执行一次完整提取（零额外 OSS 下行流量）：
  - **图片**：生成 480px WebP 缩略图、提取宽高、画幅归类（`16:9`/`9:16`/`1:1`/`4:3`/`3:4`/`21:9`/`other`）、主色调 HEX、EXIF（相机/焦段/拍摄时间，默认不含敏感 GPS 或单独折叠）；
  - **视频**：`ffprobe` 提取分辨率/FPS/时长/编码/码率；`ffmpeg` 截 1 张封面图（默认 15% 处避开黑场）+ 1 张 **4×3（12 帧）悬停预览雪碧图**（总宽约 1280px WebP，约 60～120 KB）；
  - **音频**：`ffprobe` 提取时长/采样率/声道/码率；`ffmpeg` 抽 120 段 RMS 峰值数组存 `waveform_json`（约 1 KB）。
- **扫描纳管的存量 OSS 文件（省流量模式）**：
  - 图片：若桶配置了 `is_thumb=true` 的 CDN 预设（如阿里云 `?x-oss-process=image/resize,w_480/format,webp`），网格列表直接走 CDN 缩略图 URL，不经 Dashbord 中转；私有桶或无 CDN 规则时，仅在进入视口时按需拉取并缓存在 `<dataDir>/cache/assets/`。
  - 音视频：入库时仅存索引；当用户点开详情/点击「提取预览」，或对整个桶/选中项点击「批量补全元信息」（后台限速队列，并发度 2，可随时暂停）时，后端签发短时效 `PresignGet` URL 交给 `ffprobe` / `ffmpeg -ss` 通过 HTTP Range 只拉少量必要字节生成封面、雪碧图与波形。

---

## 5. 视频制作工作流专章

### 5.1 视觉挑片与悬浮播放

- **卡片信息密度**：视频卡片左上角显示画幅徽标（`16:9` 横 / `9:16` 竖），右下角显示时长与帧率（如 `00:18 · 60fps`）；鼠标悬停卡片横向移动时，前端根据鼠标 X 比例实时切换 12 帧雪碧图偏移，实现「类剪映/Eagle 无感扫片」。
- **音频卡片**：直接渲染紧凑波形条，点击播放按钮即可在列表内试听，或点击「浮窗播放」交由 Dashbord 现有 `AudioDock` / `VideoDock` 持续播放（切换页面也不中断）。
- **私有桶流式播放**：详情抽屉与 `VideoDock` 播放私有 OSS 视频时，调用 `POST /api/assets/{id}/play-url` 获取 30 分钟有效的预签名 URL，浏览器原生 `<video>` 直接发 HTTP Range 请求，拖拽进度条秒响应。

### 5.2 时间码片段打点（Markers）

- 详情抽屉的音视频播放器下方内嵌时间轴打点条：
  - 支持快捷键：`I` 设入点、`O` 设出点、`M` 立即打点、`Space` 播放/暂停、`J/K/L` 慢放/暂停/快放。
  - 每个打点记录 `start_ms`、`end_ms`、`label`（如「航拍推进」「鼓点卡点」「人声爆音避开」）、颜色、备注。
  - 点击任意打点立刻跳转播放器到对应时间点（区间打点支持循环预览该区间）。
  - 所有打点文本同步写入 `assets_fts.markers_text`，搜索「卡点」「航拍」可直接命中有该打点的视频并定位到具体时间戳。

### 5.3 版权、来源与项目署名清单

- 素材支持设置 `license_type`：
  - `owned`（原创自有）
  - `cc0`（CC0 无版权）
  - `commercial`（已购可商用）
  - `attribution`（需署名，卡片角标轻提示）
  - `personal`（仅个人学习/非商用，加入商用项目包时顶部温柔提醒）
  - `unknown`（待核实）
- 在任意「素材集/项目包」页面提供 **「导出署名清单」**：一键聚合包内所有 `attribution` / `commercial` 素材的 `attribution_text` 与出处链接，生成可直接粘贴到 YouTube / B站 / 抖音简介的纯文本或 Markdown 鸣谢列表。

### 5.4 项目素材包一键落地到本机剪辑目录

- 在「素材集/项目包」页点击 **「落地到本机剪辑目录」**（仅桌面/本机模式可用；server 模式下提供「导出 ZIP / 链接清单」替代）：
  1. 选择目标目录（如 `~/Videos/2026-12-AI测评/assets/`）；
  2. 勾选目录组织方式（默认按类型分 `01_video/`、`02_audio/`、`03_image/`、`04_files/`，或按素材集排序加前缀 `01_xxx.mp4`）；
  3. 执行策略：
     - **本机卷素材**：默认创建软链接（`os.Symlink`，秒级零空间占用，可选改为复制）；
     - **OSS 素材**：并发下载到目标目录（支持断点/跳过同名同大小文件，SSE 推送进度条）；
  4. 自动在根目录生成 `MANIFEST.md`：包含每个素材的标签、项目内用途备注、时间码打点表、以及汇总的版权署名清单，方便在剪映 / DaVinci / Premiere 旁对照使用。

---

## 6. 图片轻处理、复制模板、AI 视觉与资产洞察

### 6.1 一键多格式复制 & 桶级 CDN 处理预设

- 每个 OSS 桶可配置多条 `cdn_presets`（预置主流云厂商模板供一键选用）：
  - 阿里云 OSS：`?x-oss-process=image/format,webp`、`?x-oss-process=image/resize,w_480/format,webp`（标为缩略图预设）
  - 腾讯云 COS：`?imageMogr2/format/webp`、`?imageMogr2/thumbnail/480x/format/webp`
  - Cloudflare R2 / 自定义域名：支持自定义前后缀模板（如 `https://img.example.com/cdn-cgi/image/width=480,format=auto/{key}`）
- 悬停图片卡片或详情页提供一键复制条：
  - `URL` / `Markdown` / `HTML` / `CDN 预设链` / `临时签名链（1h / 24h / 7d，私有桶可用）`。

### 6.2 上传前图片轻处理（三期）

上传弹窗内置可选「上传前处理」开关（默认关闭，保持原图无损；用户按需勾选并记住本机偏好）：
- 自动压缩与格式转换（WebP / JPEG，质量滑块 60–95，预览压缩前后体积对比）；
- 自动抹除 EXIF 敏感信息（GPS 定位、设备序列号）；
- 常用封面画幅裁剪器（`16:9` 视频横封面、`9:16` 竖封面、`3:4` 小红书、`1:1` 头像/方图、自由裁剪）；
- 可选角标/文字水印预设。

### 6.3 AI 视觉辅助打标与自然语言检索（三期）

遵循 Dashbord 约定：一律复用 `internal/ai`，**严格由用户手动点击触发，不自动全量后台刷 token**。
- **底座升级**：在 `internal/ai` 扩展多模态请求支持（`ContentPart{Type: "text" | "image_base64", ...}`），同时兼容 Anthropic Claude Vision 与 OpenAI-compatible Vision（如 GPT-4o / Gemini / Qwen-VL）。
- **单张 / 批量识别**：
  - 发送压缩后的缩略图/视频关键帧（最长边 ≤ 1024px）+ 当前已有标签列表给模型；
  - 模型返回结构化 JSON：`{suggested_existing_tags, suggested_new_tags, summary, ocr_text, mood, scene}`；
  - 识别结果先展示在确认条/审核队列中，用户一键「全部采纳」或勾选采纳；
  - `ai_summary` 与 `ai_ocr` 写入 `assets_fts`，从此支持直接搜「霓虹 雨夜 赛博 街景」「包含订阅按钮的截图」。

### 6.4 去重与多桶存储看板（三期）

- **精确去重**：基于 `sha256` 聚合展示「跨桶重复」与「同桶重复」组；提供「保留一份并合并所有标签/素材集/打点到主条目，其余移出索引或删除」的安全合并向导。
- **多桶存储看板**：展示各存储源的素材总数、按类型（图/视/音/文件）占比体积、未打标占比、缺失远端对象数量，并支持一键发起「缺失对象巡检」和「补全缺失 SHA-256」。

---

## 7. 与 Dashbord 现有模块联动

> 遵循 `roadmap.md` 约定：目标模块被功能开关停用时，所有跨模块入口自动隐藏，不报错、不丢引用数据。

1. **笔记（`notes`）**：
   - **图床复用素材中心 OSS 桶**：在 `NotesSettings.ImageStore` 新增 `Type = "asset_source"` 与 `AssetSourceID` 字段。笔记内粘贴/拖入图片时，直接上传到所选素材源的 OSS 桶，同时自动在 `assets` 表登记一条 `origin = 'notes'` 的记录（可选自动打上「笔记配图」标签），彻底免去同一套 OSS 密钥配置两遍。
   - **笔记中插入素材**：Tiptap 编辑器新增斜杠命令 `/素材`，弹出轻量素材选择器（支持搜索、按标签/类型筛选、选 CDN 预设），一键插入 Markdown 图片或视频/文件链接。
2. **收藏（`collect`）**：
   - 在收藏模块的图片链接、视频、音频、文件条目详情页增加「转存到素材中心」按钮：弹窗选择目标 OSS 桶与标签，将文件拉取/上传至素材中心，并记录 `origin = 'collect:<collect_item_id>'`（弱引用）。
3. **悬浮播放器（`VideoDock` / `AudioDock`）**：
   - 直接复用现有播放条能力，支持从素材列表/详情一键送入悬浮播放。
4. **项目（`projects`）**：
   - 「素材集/项目包」可选绑定一个 `project_id`（弱引用），在项目详情页展示关联素材包快捷入口。

---

## 8. 界面与交互设计

### 8.1 布局结构（三栏自适应）

- **左栏（导航与筛选树，可折叠）**：
  - 顶部主视图切换：**逻辑视角** | **存储源视角**
  - 逻辑视角：全部素材、星标、未打标（收件箱计数）、按类型（图片/视频/音频/文件）、智能筛选视图、素材集/项目包、分组标签树（按维度折叠，带颜色与计数）、回收站
  - 存储源视角：各 OSS 桶（显示只读/读写徽章、占用与计数）及可展开的前缀目录树、各本机素材卷（未绑定本机路径时显示「绑定本机路径」按钮）
- **中栏（顶部工具条 + 视觉素材画布）**：
  - 工具条：全文搜索框（支持 `tag:` `kind:` `source:` `ratio:` `license:` 语法）、快速筛选胶囊（画幅、主色调色板、时长区间、授权类型）、排序（上传/修改时间、体积、时长、评分）、视图切换（自适应瀑布流 / 统一网格 / 紧凑列表）、**上传按钮**（也支持全屏拖拽上传 & `Ctrl/Cmd+V` 剪贴板粘贴图片直接上传）。
  - 多选批量浮条：选中多张素材后底部弹出批量操作栏——批量打/去标签、加入素材集、批量设置版权、批量跨桶复制、批量补全元信息、批量 AI 打标、批量安全删除。
- **右栏（详情与编辑抽屉）**：
  - 顶部大图/视频播放器（带时间码打点条）/音频波形播放器；
  - 快捷复制栏（URL / Markdown / CDN 模板 / 临时签名链）；
  - 分组标签选择器（支持搜索和现场新建标签）、所属素材集、版权与署名字段、星标与评分、备注；
  - 可折叠技术参数区（存储源、Object Key、分辨率/画幅/FPS/编码、大小、SHA-256、EXIF/AI 描述）。

### 8.2 路由、命令面板与工作台组件

- **路由**：`#assets`、`#assets/collection/<id>`、`#assets/source/<id>`、`#assets/item/<id>`
- **命令面板关键词**：`['assets', 'media', 'oss', 's3', 'sucai', 'tuchuang', '素材', '素材中心', '图床', '图片', '视频素材', '音效', 'B-roll']`
- **工作台组件**：
  - `assets-recent`（最近素材，span 4）：展示最近上传/纳管的 8 个素材缩略图与快捷复制入口；
  - `assets-overview`（素材存储概览，span 4，三期）：展示各 OSS 桶占用、待整理素材数。

---

## 9. 多端同步与安全（`AGENTS.md` 强制检查清单）

### 9.1 同步归属（`AGENTS.md` 1.1 第 2 种）

**新增独立同步模块 `assets`（`store.SyncModAssets = "assets"`）**。
需同步登记的位置：
- `internal/store/sync.go`（`SyncModAssets` 常量、`AllSyncModules`、`SyncModules.Assets`）
- `internal/syncer/adapters/assets.go`（新适配器）
- `internal/syncer/engine.go`（`emitModuleChanged` 增加 `SyncModAssets`）
- `cmd/dashbord/main.go`（注册适配器）
- `web/src/components/SyncSettingsPanel.tsx`（`MODULE_META` 文案）

| 同步内容 | 明确排除（不同步原因） |
|---|---|
| `asset_sources`（OSS 桶配置与本地卷逻辑定义；`secret_key_enc` 受 `sync_credentials` 控制）、`assets`（元数据 + 标签 ID 集合）、`asset_tag_groups`、`asset_tags`、`asset_collections`（含成员列表）、`asset_markers`、`asset_saved_filters` | 二进制原文件（已在 OSS 桶或本机卷中，不重复占用同步通道）；`asset_local_bindings`（各设备本机绝对路径与导出目录、扫描游标）；`asset_local_status`（本机探活/缺失状态）；`assets_fts`（可再生全文索引）；`cache.db` 与 `<dataDir>/cache/assets/` 缩略图/雪碧图/波形（可再生本机缓存）；前端视图与压缩偏好 |

### 9.2 8 项实现检查清单（`AGENTS.md` 1.2）

1. **Outbox 写入钩子一致**：
   - 所有本地用户发起的写操作（存储源增改删排序、素材上传/扫描入库/编辑/打标/收藏/评分/移入还原回收站/批量操作、标签组与标签增改删排序合并、素材集增改删及成员变动、时间码打点增改删、智能筛选增改删）一律调用 `s.RecordSyncChange(store.SyncModAssets, entityType, entityID, deleted)`。
   - 7 类实体与 `entityID` 严格对齐 `ExportAll`：
     - `source` -> `asset_sources.id`
     - `asset` -> `assets.id`（确定性 `UUIDv5("asset", source_id, object_key)`）
     - `tag_group` -> `asset_tag_groups.id`（`UUIDv5("asset-tag-group", norm(name))`）
     - `tag` -> `asset_tags.id`（`UUIDv5("asset-tag", norm(name))`）
     - `collection` -> `asset_collections.id`
     - `marker` -> `asset_markers.id`
     - `saved_filter` -> `asset_saved_filters.id`
   - `asset_item_tags` 作为有序 `tag_ids` 集合内嵌于 `asset` 实体导出；`asset_collection_items` 作为按 `asset_id` 键控的子集合内嵌于 `collection` 实体导出。
2. **严格防回环（No Re-Emit）**：
   - 所有供适配器调用的 `SyncUpsertAsset*` / `SyncDeleteAsset*` 方法**严禁**调用 `RecordSyncChange`。
   - 导出 payload 做确定性规范化：`tag_ids` 字典序排列、`allowed_prefixes` 与 `cdn_presets_json` / `meta_json` / `export_profile_json` 规范化序列化、`collection.items` 按 `asset_id` 排序、不带任何本机字段（`local_root_path`、`remote_missing`、缓存路径、FTS），保证同步收敛后二次同步上传 **0 字节**。
3. **跨模块弱引用与级联安全**：
   - 不使用任何跨模块 SQLite 硬外键：`assets.source_id`、`assets.origin`（`collect:<id>`）、`asset_collections.project_id`、`asset_collections.cover_asset_id`、`asset_markers.asset_id`、`NotesSettings.ImageStore.AssetSourceID` 全部为弱引用。
   - 业务层校验遵循 `old == nil || newRef != old.Ref`，允许保留远端同步过来的悬空引用（例如另一台设备删了对应项目或笔记，素材与素材集照常显示）。
   - 严禁对未同步表（`asset_local_bindings`、`asset_local_status`）使用可能因远端同步重建导致的误删级联；删除 `asset_sources` 时保留其他表的安全清理逻辑。
4. **凭据与本机路径隔离**：
   - `asset_sources.secret_key_enc` 严格受 `opts.IncludeCredentials`（`sync_credentials` 开关）控制：关闭时导出置空 `secret_key`，远端合入时保留本机已有 `secret_key_enc`；开启时经同步端到端加密通道传输并在落库前用本机 `s.cipher` 重新加密。
   - 本机素材卷的绝对路径只存于未同步表 `asset_local_bindings`，绝不写入 `asset_sources` 导出载荷；绝不扫描或上传用户绑定目录之外的磁盘文件（如 `~/.ssh/`）。
5. **离线并发与确定性收敛**：
   - **扫描去重**：两台设备离线分别扫描同一个 OSS 桶的同一前缀，因 `assets.id = UUIDv5("asset", source_id, object_key)`，同步时天然合并为同一实体，不产生双份重复素材。
   - **字段级 HLC 合并**：`asset` 的 `title`、`note`、`rating`、`favorite`、`license_*`、`attribution_text`、`ai_summary`、`ai_ocr`、`trashed_at`、`meta_*` 维护 `field_hlcs_json`；当 `base != nil && base.LocalDirty` 时逐字段比较 HLC，绝不因为远端总 HLC 大于旧 `base.BaseHLC` 就盲目覆盖未推送的本机修改。
   - **集合差集合并**：`asset.tag_ids` 与 `collection.items` 均基于 `base` 快照计算双端增删集（`base + localAdd + remoteAdd - localDel - remoteDel`）；`asset_markers` 为独立实体，双端对同一视频分别打点互不覆盖。
   - **标签确定性 ID**：双端离线建同名标签/标签组自动收敛到同一 UUIDv5。
6. **快照与整机备份往返**：
   - 完整实现 `ExportAll`、`ExportEntity`、`ApplyRemote`、`RestoreSnapshot`，覆盖全部 7 类实体及其子关联。
   - `RestoreSnapshot` 后自动重建 `assets_fts`，同时**保留**本机 `asset_local_bindings`（避免恢复快照后丢失本机挂载路径），缩略图缓存按需复用/重建。
7. **实时刷新（SSE）与 UI 文案同步**：
   - `internal/syncer/engine.go` 的 `emitModuleChanged` 为 `SyncModAssets` 发出 `assets:changed` SSE 事件；前端素材中心主视图、笔记素材选择器与工作台组件监听刷新。
   - `web/src/components/SyncSettingsPanel.tsx` 的 `MODULE_META` 新增 `assets` 条目：
     - **包含**：OSS 存储源配置（密钥受「同步敏感凭据」开关控制）、素材元数据、分组标签、素材集/项目包、版权信息、音视频时间码打点与智能筛选视图
     - **排除**：图片/音视频原始大文件（保存在各自 OSS 桶或本机目录中）、本机素材目录路径绑定、缩略图/雪碧图/音频波形缓存、全文搜索索引与本机界面偏好
8. **同步回归测试**：
   - 新增 `internal/syncer/adapters/assets_test.go`，覆盖双设备模拟双向增删改、凭据开关开/关往返、`local` 源路径保留、双端离线扫描同 OSS 对象确定性合并、字段级与标签/素材集并发合并、双端并发视频打点、跨模块弱引用、二次同步 0 字节防回环、以及快照/整机恢复往返与 FTS 重建。

---

## 10. 接口设计（`/api/assets`）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/capabilities` | 返回运行能力（`ffmpeg`/`ffprobe` 可用性、是否支持本机目录挂载与剪辑落地、当前缓存占用） |
| GET / POST | `/sources` | 列出/新增存储源（OSS 桶或本机逻辑卷；返回隐藏 `secret_key` 仅带 `has_secret`） |
| PATCH / DELETE | `/sources/{id}` | 修改/删除存储源（删除默认仅移除配置与索引，不删远端桶数据） |
| POST | `/sources/{id}/test` | 测试存储源连通性与读写权限 |
| PUT | `/sources/{id}/local-binding` | 设置本机目录路径与默认剪辑导出目录（仅写本机表，不触发同步） |
| POST | `/sources/{id}/scan` | 触发全量/指定前缀增量扫描（SSE 推送进度） |
| GET | `/sources/{id}/browse?prefix=` | OSS 桶目录视角按前缀列举子目录与素材 |
| GET | `/items?q=&kind=&source_id=&prefix=&tag_ids=&collection_id=&aspect=&color=&license=&dur_min=&dur_max=&untagged=&trashed=&cursor=&limit=` | 复合检索与游标分页列表 |
| GET / PATCH / DELETE | `/items/{id}` | 素材详情、编辑元数据/标签/版权、软删/彻底删除（`?delete_remote=true` 需校验权限与显式确认） |
| POST | `/items/batch` | 批量打标、去标、加入/移出素材集、设版权、跨桶复制、安全删除 |
| POST | `/items/upload` | 小文件单次流式上传（≤ 16 MB，支持上传后即时提取元信息） |
| POST | `/uploads/multipart/init` | 初始化大文件分片上传，返回 `upload_id` 与分片大小 |
| PUT | `/uploads/multipart/{uploadId}/part/{partNum}` | 上传单个分片 |
| POST | `/uploads/multipart/{uploadId}/complete` | 合并分片、写入素材索引并异步触发元数据/雪碧图提取 |
| DELETE | `/uploads/multipart/{uploadId}` | 取消并 Abort 远端未完成分片 |
| POST | `/items/{id}/play-url` | 签发短时效预签名播放/分享 URL（支持自定义过期时间与下载文件名） |
| GET | `/items/{id}/stream` | 本机卷文件流式读取（支持 HTTP Range，校验路径位于绑定根目录内防穿越） |
| GET | `/items/{id}/thumb` / `/sprite` / `/waveform` | 获取缩略图、悬停雪碧图、音频波形 JSON（懒生成 + 本机缓存） |
| POST | `/items/{id}/probe` | 单个或批量补全远端存量素材的 `ffprobe`/缩略图/SHA-256 |
| PATCH | `/items/{id}/probe-client` | 无 `ffmpeg` 时接收前端提取的分辨率/时长回写 |
| GET / POST / PATCH / DELETE | `/items/{id}/markers`、`/markers/{markerId}` | 音视频时间码打点 CRUD |
| GET / POST / PATCH / DELETE | `/tag-groups`、`/tag-groups/{id}` | 标签分组管理 |
| GET / POST / PATCH / DELETE | `/tags`、`/tags/{id}`、`/tags/{id}/merge` | 标签管理与重命名冲突合并 |
| GET / POST / PATCH / DELETE | `/collections`、`/collections/{id}` | 素材集/项目包 CRUD 与成员调整 |
| GET | `/collections/{id}/credits` | 生成并导出素材集版权署名清单（Markdown / 纯文本） |
| POST | `/collections/{id}/export-local` | 一键落地到本机剪辑目录（SSE 进度 + 生成 `MANIFEST.md`） |
| GET / POST / PATCH / DELETE | `/saved-filters`、`/saved-filters/{id}` | 智能筛选视图管理 |
| POST | `/items/{id}/ai-tag`、`/items/batch-ai-tag` | 手动触发 AI 视觉打标与描述（三期） |
| GET | `/analytics/storage`、`/analytics/duplicates` | 多桶存储统计看板与 SHA-256 重复文件分组（三期） |
| POST | `/from-collect/{collectItemId}` | 从收藏模块一键转存为素材（二期） |

安全保护：
- Server 模式下全部路由受现有登录鉴权中间件保护；
- 本机卷 `/stream` 与 `/export-local` 严格做 `filepath.Clean` + `filepath.EvalSymlinks` 边界校验，杜绝路径穿越；
- `allowed_prefixes` 与 `read_only` 在后端接口层强制校验，不依赖前端隐藏按钮；
- 私有桶临时分享链默认仅本机登录态生成，不暴露 `AccessKey`/`SecretKey`。

---

## 11. 测试计划

1. **`internal/objstore` 单测**：AWS SigV4 预签名 URL 签名验证、Multipart 分片上传全流程、Abort 清理、CopyObject、`ListDelimited` 分页。
2. **`internal/store` 单测**：存储源加密存储、前缀白名单校验、确定性 ID 生成与扫描幂等、分组标签规范化与合并、多维筛选与 FTS 中文搜索、时间码打点检索。
3. **媒体处理单测**：`ffmpeg`/`ffprobe` 输出解析、画幅归类逻辑、雪碧图/波形生成与 LRU 缓存淘汰、无 `ffmpeg` 优雅降级。
4. **同步回归测试（`internal/syncer/adapters/assets_test.go`）**：覆盖 §9.2 第 8 项全部双设备场景与二次同步 0 字节断言。
5. **前端验证**：多视图切换、悬停雪碧图预览、音频波形试听、快捷键打点、多选批量工具栏、安全删除确认弹窗、模块停用时跨模块入口隐藏。

---

## 12. 实施路线图（`feat/assets` 分三期）

### 一期：核心可用闭环（多 OSS + 本地卷 + 标签/素材集 + 音视频预览 + 多端同步）
1. 扩展 `internal/objstore`：新增 `PresignGet/Put`、Multipart 分片上传、`PutStream`、`CopyObject`、`ListDelimited`、`TestConnection` 与单测。
2. 搭建 `internal/store/assets*.go`：建表、CRUD、加密密钥、前缀白名单与只读校验、确定性 UUIDv5、FTS5、`cache.db` 缓存表。
3. 接入独立同步模块 `assets`：`internal/store/sync.go`、`internal/syncer/adapters/assets.go`、`engine.go`、`cmd/dashbord/main.go`、`SyncSettingsPanel.tsx` 与双设备回归测试（保证二次同步 0 字节）。
4. 搭建 `internal/modules/assets/`：存储源管理、OSS/本地增量扫描、小文件+分片上传、`ffmpeg/ffprobe` 懒提取（封面/12 帧雪碧图/音频波形）、私有桶预签名播放与安全删除。
5. 搭建前端 `web/src/modules/assets/`：注册至侧栏「效率」分组（默认关闭），实现三栏主界面、逻辑/桶目录双视角、瀑布流/网格/列表、悬停雪碧图与音频波形试听（接入 `VideoDock`/`AudioDock`）、多格式一键复制与 CDN 模板、分组标签/素材集/智能筛选、详情抽屉与拖拽/剪贴板上传。

### 二期：视频制作工作流深化 + Dashbord 生态联动
6. 音视频时间码打点（播放器快捷键 `I/O/M`、时间轴标记、打点全文检索与同步）。
7. 版权/授权管理与素材集「一键导出署名清单」。
8. 项目素材包「一键落地到本机剪辑目录」（OSS 并发下载 + 本地软链 + 自动生成 `MANIFEST.md`）。
9. 生态联动：笔记图床支持绑定素材中心 OSS 源、笔记 Tiptap `/素材` 选择器、收藏模块「转存到素材中心」、项目关联素材集、工作台「最近素材」组件。

### 三期：图片轻处理 + AI 视觉 + 资产洞察
10. 上传前图片轻处理工作台（压缩/转 WebP、抹除 EXIF、封面画幅裁剪 `16:9`/`9:16`/`3:4`、水印）。
11. 扩展 `internal/ai` 多模态视觉能力，接入素材中心手动单张/批量 AI 识别打标与自然语言搜图。
12. SHA-256 跨桶/同桶去重合并向导、多桶存储看板、远端失效对象巡检与工作台「素材存储概览」组件。

---

## 13. 实现前可顺手确认的小细节

- 默认预置的标签分组建议为：`用途`、`情绪`、`风格`、`场景`（用户可自由增删改色，版权信息走结构化字段避免重复维护）。
- 本机缩略图/雪碧图缓存上限默认 `2 GB`（可在素材中心设置里调整并支持一键清空）。
- 上传前压缩/转 WebP 默认关闭（保留原图质量），由用户在上传弹窗按需开启。
