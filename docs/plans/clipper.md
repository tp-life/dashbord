# 深度剪藏与网页伴学（Browser Clipper & Companion）· 设计方案

> 状态：🚧 第一批（§7.1）、第二批（§7.2）、第三批（§7.3）、阶段四（§7.3.1）已实现于 `feat/clipper`，§7.4 自动化验证清单已核对（2026-12-14；同日修订：补齐与 qiaomu-clipper 的功能缺口——双语字幕、统一「转写学习」入口与通用媒体解析；调整扩展权限策略、content script 加载方式、令牌自检与分阶段路线）
> 形态：升级零构建浏览器扩展 [`extension/`](../../extension) + 联动扩展现有「收藏（`collect`）」「阅读（`rss`）」「笔记（`notes`）」「学习（`practice`）」「素材中心（`assets`）」与「AI 服务（`ai`）」；不新增独立顶层侧栏模块，不新增首页工作台块，不新增独立同步模块。
> 关联：[收藏](collect.md)、[视频笔记](video-notes.md)、[笔记增强](notes-history.md)、[学习](practice.md)、[素材中心](assets.md)、[每日智能规划](daily-planner.md)、[功能模块开关](module-switch.md)、[项目开发规则](../../AGENTS.md)。

借鉴开源项目 [`joeseesun/qiaomu-clipper`](https://github.com/joeseesun/qiaomu-clipper)「**读文章、看视频、听播客，把理解留下来**」的交互设计，把浏览器侧的高频沉浸阅读、连续划线批注、动态站点提取、AI 伴读识图、视频时间戳截帧打点与网页图片采集，无缝接入 Dashbord 现有的知识与创作底座。

---

## 0. 已确认的设计决策

| 维度 | 决策 |
|---|---|
| 扩展工程形态 | **保持零构建原生 JS**。不引入 Node/Vite 打包产物，按职责拆分为 `extension/extractors/*.js`、`content.js`、`sidepanel.html\|js` 等纯原生文件，继续由 [`extension/embed.go`](../../extension/embed.go) 直接嵌入 Go 二进制并通过 `/api/collect/extension.zip` 一键分发（`//go:embed` 须加入 `extractors`、`vendor` 目录）。**注意 MV3 的 content script 不支持 ES Module**：页内脚本一律写成经典脚本（IIFE + 挂在 `globalThis.__dashbord` 命名空间），按需由 `chrome.scripting.executeScript({ files: [...] })` 依次注入；`background`、`popup`、`sidePanel`、`options` 仍可用 ES Module（详见 §5.4）。扩展名称由「Dashbord 收藏」改为「Dashbord」，版本号随功能批次递增 |
| 扩展权限策略 | **默认仍只申请 `activeTab`**，老用户升级不会因新增 host 权限被浏览器停用扩展。需要常驻页面的功能（选区胶囊、重访高亮回显、三连击快捷键）归为「页内常驻功能」，在 options 中由用户主动开启：届时通过 `optional_host_permissions: ["<all_urls>"]` 申请，再用 `chrome.scripting.registerContentScripts` 动态注册；未开启时，这些能力仍可通过 popup / 右键菜单 / 快捷键 / sidePanel 在当前页按需注入使用（详见 §5.4） |
| 正文提取内核 | 通用正文优先评估内置 **[Defuddle](https://github.com/kepano/defuddle)**（MIT，qiaomu-clipper 与 Obsidian Web Clipper 同款）的预打包单文件浏览器构建，作为 `extension/vendor/defuddle.js` 随仓库提交（**仓库内是第三方产物而非本项目构建步骤**，更新时手动替换并在 `THIRD_PARTY` 注明版本与许可）；X / 微信 / 知乎 / GitHub 专用提取器优先于 Defuddle；两者均未命中时退回整页 `outerHTML` + 服务端 `go-readability`。若体积（预计 ~100–200 KB）不可接受，则仅保留专用提取器 + 服务端兜底 |
| 媒体学习范围 | 视频与音频统一进入 rss 的「视频 / 媒体学习」工作台：YouTube、B 站走专用解析；TED、Vimeo、抖音、TikTok、X 等其他站点**不写站点专用代码**，统一借助本机已有的 `yt-dlp`「有字幕就下字幕、无字幕就提取音频转写」；播客单集、直链音频与本地文件经统一「转写学习」入口进入同一工作台（§3.7、§3.8） |
| 字幕翻译 | 新增视频字幕 AI 翻译与原文 / 译文 / 双语对照显示，保留时间戳，结果存入 `cache.db` 可再生、不同步（§3.7） |
| 架构与安全模式 | **Dashbord 即服务端与 Local Helper**。大模型 API Key 始终留在 Dashbord 服务端（[`internal/ai/ai.go`](../../internal/ai/ai.go)，天然支持 `proxyd` 代理），浏览器扩展仅持本机签发的细粒度 `dbt_` 接入令牌，不接触任何模型密钥，也不需要额外安装独立本地辅助进程 |
| 令牌权限控制 | 在现有 `collect:write`、`rss:subscribe` 基础上新增 4 个细粒度可选 scope：`ai:companion`、`notes:append`、`practice:write`、`assets:write`。旧版扩展令牌**完全向后兼容**（基础收藏、划线、抓图入收藏与 RSS 订阅不受影响）；新生成令牌默认勾选已启用模块的扩展权限 |
| 连续划线存储模型 | **不新建独立高亮表**。页内连续划线与视频打点均存为 `collect_items(kind="text")`，可移植锚点信息（`TextQuoteSelector` + 颜色 + 视频秒数 + 截帧哈希）存入 `collect_items.meta.highlight`，天然复用 `collect` 字段级 HLC 同步，并按 `url_norm` 与整页收藏自动聚拢 |
| 收藏与笔记边界 | 延续 [collect.md §1.1](collect.md) 边界：单条碎片划线与 ≤500 字备注留在 `collect`；成体系的长篇阅读沉淀通过**「同页划线一键汇总转读书笔记」**或**「一键闪记追加到今日笔记（Daily Note）」**写入 `notes` 模块 |
| 动态站点提取 | 在扩展端内置轻量 **Site Extractors**（首期覆盖 X/Twitter 推文与长推串 Thread、微信公众号、知乎回答/专栏、GitHub Issue/Discussion），在已渲染 DOM 中提取干净语义化 HTML，传 `extracted_html` 由后端消毒入库并触发 `SnapshotImages` 防盗链图片本地化 |
| 视频伴学打通 | 补齐 [`internal/modules/rss/video.go`](../../internal/modules/rss/video.go) 的 **B 站（`BV` 号 / `b23.tv`）** 支持；采用**「扩展已登录态直传字幕 + 服务端抓取兜底」**双通道解决 B 站 AI 字幕需登录痛点；扩展支持 `<video>` 时间戳打点 + `<canvas>` 画面截帧；`AISettings` 可选接入 OpenAI 兼容 `/v1/audio/transcriptions`（Whisper / 本地 `faster-whisper`）为无字幕音视频转写 |
| 首页与多端同步 | **不新增首页组件**（无需登记 `defaultHomeOrder`，`AGENTS.md` §2）；**不新增独立同步模块**（全部增量数据归入现有 `collect`、`notes`、`rss`、`preferences` 或明确排除至 `cache.db` / 扩展本地存储，收敛后二次同步 **0 字节**） |

---

## 1. 定位、边界与跨模块闭环

### 1.1 为什么不需要照搬 `qiaomu-clipper` 的外部辅助生态

`qiaomu-clipper` 面向纯前端扩展 + Obsidian 本地文件库场景，必须依赖「浏览器内配置 LLM API Key + 独立安装 `qiaomu-clipper-helper` 本地进程 + Obsidian URI / Vault 写入 + 乔木博客后台推送」。

在 Dashbord 中，这些能力已经有更内聚的原生对应物：
- **无需本地 Helper 与 Obsidian 写入**：Dashbord 自身就是常驻本机或自托管服务器的 Go 单二进制服务，自带富文本/Markdown 双向笔记（`notes`）、多端加密同步（`syncer`）与笔记公开页发布能力；
- **无需重复造精选源**：Dashbord 阅读模块已内置 [`internal/modules/rss/qiaomu.go`](../../internal/modules/rss/qiaomu.go) 精选频道、译文与改写版阅读；
- **多出两条专属下游链路**：剪藏内容除了进收藏和笔记，还能直接生成 SM-2 间隔重复知识卡片（`practice` 模块）以及沉淀为多 OSS 桶创作资产（`assets` 素材中心）。

### 1.1.1 与 qiaomu-clipper（1.18.7）的功能对照

qiaomu-clipper 基于 Obsidian Web Clipper（TypeScript + npm 构建），与本项目零构建原生 JS 不兼容，**不搬运代码**，仅借鉴交互设计与站点细节（B 站字幕接口、三连击防误触规则等）。

| qiaomu-clipper 功能 | 本方案对应 | 状态 |
|---|---|---|
| `aaa` 阅读模式（字体、配色、划线） | §3.2 页内沉浸阅读浮层 + 划线 | 覆盖 |
| 全文 / 选段 AI 对话，按文章保留历史 | §3.3 sidePanel 伴读（另含网页识图提问） | 覆盖 |
| `iii` / `N` 学习笔记追加到当天日记 | §3.5 今日笔记（写入 `notes`，无需本地助手与 Obsidian） | 覆盖 |
| `qqq` 按默认模板直接剪藏 | 现有 `Alt+Shift+D` 一键收藏 + 三连击 `QQQ` | 覆盖 |
| YouTube 学习播放器（字幕搜索、时间戳跳转） | rss `VideoReader`（已有字幕搜索与 AI 章节摘要） | 已有 |
| B 站官方字幕（需登录） | §3.4 扩展登录态直传 + 服务端兜底 | 已实现（第三批） |
| 无字幕时生成字幕（本机 / 云端识别） | §3.4 OpenAI 兼容 ASR 接口（本机可接 `faster-whisper-server`） | 覆盖；不做 MLX / Qwen3-ASR 等引擎的内置安装 |
| 双语字幕（翻译字幕，原文 / 译文 / 双语，保留时间戳） | **§3.7 新增** | 已实现（第三批） |
| 播客、录音、本地音视频转写学习；推荐播客最近几集 | **§3.8 新增统一「转写学习」入口**（播客来自 rss 已订阅源与内置播客目录） | 已实现（第三批） |
| TED / Vimeo / 抖音 / TikTok / X 等媒体学习 | **§3.8 新增**：统一经 `yt-dlp` 通用解析 | 已实现（阶段四；站点可用性取决于 yt-dlp） |
| `eee` 保存前整页 Markdown 编辑 | 不做：本项目流程为「先收藏 → 在笔记 / 收藏中编辑」 | 有意差异 |
| 按网址自动匹配剪藏模板、模板 AI 变量 | 仅 §3.5 闪记模板；按网址匹配列入后续候选 | 部分 |
| 原页面播放器布局（剧场 / 小窗 / 画中画） | 跳转面板 `VideoReader` / `VideoDock` | 有意差异 |
| 下载完整音视频文件 | 不做 | 排除 |
| 9 种界面语言、分享到乔木 RSS、Token Plan 联网工具 | 不做（单用户中文界面；绑定作者自有服务） | 排除 |

本项目独有：服务端持久化并跨设备同步的划线及重访高亮回显、X / 微信 / 知乎 / GitHub 专用提取器、一键制卡（`practice`）与转存素材（`assets`）、模型密钥只在服务端、无需本地助手。

### 1.2 跨模块职责边界

| 环节 / 模块 | 承担职责 | 不做什么（防越界） |
|---|---|---|
| **浏览器扩展 (`extension`)** | DOM 正文/特定站点提取、页内沉浸阅读浮层、选区连续划线与重访高亮回显、右侧常驻 `sidePanel`（AI 伴读识图 / 划线列表 / 视频字幕跳转 / 本页挑图）、视频 `<canvas>` 截帧、防盗链图片字节抓取 | 不保存大模型 API Key；不维护独立离线数据库（以 Dashbord 服务端为唯一真相源，`chrome.storage.local` 仅存扩展交互偏好与短期对话草稿） |
| **收藏 (`collect`)** | 整页书签与网页快照、单条划线摘抄（`kind=text` + `meta.highlight`）、视频时间点截帧碎片、按 `url_norm` 聚合同一网页的全部划线、面板内**收藏快照沉浸阅读与 AI 伴读** | 不承载超过 500 字的长篇个人论述；整篇读书笔记一键汇总流转到 `notes` |
| **阅读与视频笔记 (`rss`)** | RSS 订阅、YouTube 与 **B 站**单视频收件箱（`video_inbox`）、时间戳字幕检索、长字幕分块 AI 章节摘要 + 要点 + 术语表、无字幕音视频 ASR 转写触发 | 不替代 `collect` 的长期归档标签体系；收藏的视频可一键打开/跳入 `VideoReader` 深度伴学 |
| **笔记 (`notes`)** | 承接「同页划线汇总生成的读书笔记」与按日期确定性聚合的**「今日笔记（Daily Note）」**闪记流 | 不直接接管零散未整理的原始书签 |
| **学习 (`practice`)** | 承接从扩展侧边栏伴读问答、收藏快照阅读器、视频要点一键提炼的候选知识卡片（问答 / 填空 / 概念） | 保持「AI 生成候选 → 用户确认/编辑后入队」机制，不静默塞入垃圾卡片 |
| **素材中心 (`assets`)** | 承接从网页右键或扩展「本页挑图」筛选出的高质量设计图、架构图、封面素材，写入多 OSS 桶或本机卷并打分组标签 | 普通正文防盗链配图仍走 `collect_blobs` 自动本地化，不强制污染创作素材库 |

### 1.3 全链路数据流

```mermaid
flowchart LR
    subgraph Ext["浏览器扩展 (MV3 零构建)"]
        DOM["网页 DOM / Video 播放器"]
        SE["Site Extractors (X / 微信 / 知乎 / GitHub)"]
        HL["页内阅读浮层 & 连续划线 & 三连击快捷键"]
        SP["Side Panel (伴读识图 / 划线 / 视频字幕 / 挑图)"]
    end

    subgraph Core["Dashbord 服务端"]
        TOK["Scoped Token 网关 (token_scopes.go)"]
        COL["收藏 collect (快照 + meta.highlight + Blob + 快照伴读)"]
        VID["阅读视频 rss (YouTube / B站字幕 + AI 章节)"]
        NTE["笔记 notes (Daily Note + 汇总读书笔记)"]
        PRC["学习 practice (知识卡片)"]
        AST["素材中心 assets (OSS / 本机素材卷)"]
        AIS["AI 服务 internal/ai (Chat / Vision / Whisper ASR)"]
    end

    DOM --> SE --> TOK
    DOM --> HL --> TOK
    DOM --> SP --> TOK
    TOK --> COL
    TOK --> VID
    TOK --> NTE
    TOK --> PRC
    TOK --> AST
    COL -->|"汇总转读书笔记"| NTE
    COL <-->|"打开视频工作台"| VID
    COL -->|"转存创作素材"| AST
    COL --> AIS
    VID --> AIS
    PRC --> AIS
```

---

## 2. 数据模型、缓存与权限设计

### 2.1 `collect_items.meta.highlight`（划线锚点与视频打点规范，`dashbord.db`）

**不新增 SQLite 表，不改 `collect_items` 表结构**。所有网页划线与视频时间戳打点均作为 `kind = "text"` 的 `collect_items` 存储（`url` 为来源页面 URL，`content` 为 Markdown 格式的摘录文本或截帧引用，`note` 为 ≤500 字个人批注），在已有的 `meta` JSON 字段中规范化写入 `highlight` 子对象：

```json
{
  "site": "mp.weixin.qq.com",
  "format": "markdown",
  "highlight": {
    "exact": "被划线的精确原文纯文本（用于重访页面 DOM 定位，上限 2000 字）",
    "prefix": "选区前最多 32 个字符的上下文",
    "suffix": "选区后最多 32 个字符的上下文",
    "color": "yellow",
    "timestamp_s": 754,
    "frame_sha256": "a1b2c3...（64 位小写 hex，指向 collect_blobs 中的视频截帧 WebP，可选）"
  }
}
```

设计约束：
- **全部为跨设备可移植字段**，不含任何本机路径或浏览器 Tab ID；
- 当 `frame_sha256` 存在时，后端在保存/删除/GC 扫描时将其与 `file_sha256`、`collect_snapshot_refs` 一并纳入 `collect_blobs` 引用计数保护（防止关联截帧被 7 天后台 GC 误删），开启收藏文件同步时该截帧自动端到端加密同步；
- `CollectAdapter` 已对 `meta` 做按 key 字典序规范化序列化与字段级 HLC 合并，直接满足二次同步 0 字节要求。

> **实现调整（第三批）**：视频时间点没有放进 `highlight`，而是单独的 `meta.video = { timestamp_s, url, platform, frame_sha256 }`。`highlight` 只给网页文字划线用，重访回显按 `highlight.exact` 定位，两者分开可以避免回显逻辑误处理时间点。截帧同时写入条目的 `file_sha256`，直接复用现有文件引用计数、GC 保护与文件同步，不需要为 `frame_sha256` 单独加引用扫描。

### 2.2 确定性「今日笔记（Daily Note）」与 `NotesSettings` 扩展（`dashbord.db`）

1. **确定性笔记 ID（防双端离线重复建页）**：
   在 `internal/store` 定义固定 UUIDv5 命名空间（复用项目笔记同步命名空间或专用固定常量 `notesDailyNS`）：
   - 每日笔记归档父目录页 ID：`DailyNotesRootID() = UUIDv5(notesDailyNS, "notes:daily-root")`
   - 指定日期的今日笔记 ID：`DailyNoteID(dateStr) = UUIDv5(notesDailyNS, "notes:daily:" + dateStr)`（`dateStr` 格式严格校验为 `YYYY-MM-DD`）
   - 两台设备离线在同一天触发「追加到今日笔记」时，生成完全相同的 `parent_id` 与 `note_id`。

2. **[`internal/store/notes_settings.go`](../../internal/store/notes_settings.go) 增量配置字段**：

```go
type NotesSettings struct {
    Theme            string     `json:"theme"`
    CodeTheme        string     `json:"code_theme"`
    Width            string     `json:"width"`
    DailyFolderTitle string     `json:"daily_folder_title"` // 默认 "每日笔记"
    ClipTemplate     string     `json:"clip_template"`      // 闪记追加模板，留空使用内置默认模板
    ImageStore       ImageStore `json:"image_store"`
}
```

内置默认 `ClipTemplate`：
```markdown
### {{time}} · [{{title}}]({{url}})
{{quote}}
{{note}}
```

### 2.3 `AISettings` 可选语音转写（Whisper / ASR）扩展（`dashbord.db`）

在 [`internal/store/ai_settings.go`](../../internal/store/ai_settings.go) 的 `AISettings` 结构体中新增可选的 OpenAI 兼容语音转写配置（与主对话模型解耦，方便主模型用 Claude 而语音转写用本地 `faster-whisper-server`、Groq `whisper-large-v3-turbo` 或 OpenAI `whisper-1`）：

```go
type AISettings struct {
    Provider   string `json:"provider"`
    BaseURL    string `json:"base_url"`
    Model      string `json:"model"`
    APIKey     string `json:"api_key,omitempty"`
    Effort     string `json:"effort"`
    ViaProxy   bool   `json:"via_proxy"`
    HasKey     bool   `json:"has_key"`

    // 可选语音转写（OpenAI /v1/audio/transcriptions 兼容接口）
    ASRBaseURL  string `json:"asr_base_url"`          // 例如 http://127.0.0.1:8000/v1 或 https://api.groq.com/openai/v1
    ASRModel    string `json:"asr_model"`             // 例如 whisper-large-v3-turbo / whisper-1
    ASRAPIKey   string `json:"asr_api_key,omitempty"` // 本地免鉴权服务可为空；同步时受 sync_credentials 严格门控
    ASRViaProxy bool   `json:"asr_via_proxy"`         // 是否走 proxyd 代理（本地 127.0.0.1 默认关闭，云端可开启）
    HasASRKey   bool   `json:"has_asr_key"`
}
```

### 2.4 `cache.db` 可再生缓存表（明确排除同步）

在 [`internal/store/cache.go`](../../internal/store/cache.go) 新增收藏快照 AI 结果缓存表（与现有 `rss_ai` 结构对齐），并复用现有 `video_subtitle_cache`：

```sql
-- 收藏网页快照的 AI 摘要与全文翻译缓存（可再生，不同步）
CREATE TABLE IF NOT EXISTS collect_ai_cache (
  item_id       TEXT NOT NULL,
  kind          TEXT NOT NULL,              -- summary | translation
  snapshot_hash TEXT NOT NULL DEFAULT '',   -- 快照内容 SHA-256，快照更新后旧缓存自动失效
  content       TEXT NOT NULL,
  model         TEXT NOT NULL DEFAULT '',
  updated_at    DATETIME NOT NULL,
  PRIMARY KEY (item_id, kind)
);
```

- `video_subtitle_cache` 已存在（主键 `video_key`），`video_key` 从原先仅 `"youtube:<id>"` 自然扩展支持 `"bilibili:<BV>"`、通用站点 `"web:<yt-dlp extractor>:<id>"`、播客直链音频 `"audio:<sha1(规范化音频 URL)>"` 以及收藏本地音视频 `"collect:<item_id>"`。

新增字幕译文缓存表（§3.7）：

```sql
-- 视频 / 音频字幕的 AI 译文（可再生，不同步）
CREATE TABLE IF NOT EXISTS video_subtitle_translations (
  video_key     TEXT NOT NULL,
  target_lang   TEXT NOT NULL,              -- 例如 zh-CN
  source_hash   TEXT NOT NULL,              -- 原字幕分段内容 SHA-256，原字幕更新后旧译文自动失效
  segments      TEXT NOT NULL,              -- JSON: [{"i":0,"text":"..."}]，按原分段下标对齐，不重复存时间戳
  done          INTEGER NOT NULL DEFAULT 0, -- 1 = 全部分段已翻译；0 = 部分完成，可续译
  model         TEXT NOT NULL DEFAULT '',
  updated_at    DATETIME NOT NULL,
  PRIMARY KEY (video_key, target_lang)
);
```

### 2.5 接入令牌细粒度 Scope 与白名单路由（`api_tokens`）

1. **[`internal/store/api_tokens.go`](../../internal/store/api_tokens.go) 新增 Scope**：

| Scope 常量 | 值 | 用途说明 |
|---|---|---|
| `ScopeCollectWrite`（已有） | `collect:write` | 收藏增改删、查重、网页快照、标签读取、**上传图片/视频截帧 Blob** |
| `ScopeRSSSubscribe`（已有） | `rss:subscribe` | 发现并订阅 RSS、**推送视频至 `video_inbox` 及读写该视频字幕/AI 章节摘要** |
| `ScopeAICompanion`（新增） | `ai:companion` | 扩展侧边栏网页/选区/图片多模态 AI 伴读问答、快照摘要与翻译 |
| `ScopeNotesAppend`（新增） | `notes:append` | 查询/追加到「今日笔记（Daily Note）」、将同页收藏与划线汇总生成读书笔记（**不允许**读取或列举已有笔记内容） |
| `ScopePracticeWrite`（新增） | `practice:write` | 读取牌组列表、调用 AI 生成候选知识卡片并写入牌组 |
| `ScopeAssetsWrite`（新增） | `assets:write` | 读取素材中心可写存储源/标签/素材集列表、将已收藏图片转存至素材中心 |

2. **[`internal/core/token_scopes.go`](../../internal/core/token_scopes.go) 完整路由白名单**：

```go
var scopedRoutes = []scopedRoute{
    {http.MethodGet, regexp.MustCompile(`^/api/token/self$`), "*"},

    // 收藏与划线、Blob 上传
    {http.MethodPost, regexp.MustCompile(`^/api/collect/items$`), store.ScopeCollectWrite},
    {http.MethodPatch, regexp.MustCompile(`^/api/collect/items/[^/]+$`), store.ScopeCollectWrite},
    {http.MethodDelete, regexp.MustCompile(`^/api/collect/items/[^/]+$`), store.ScopeCollectWrite},
    {http.MethodPost, regexp.MustCompile(`^/api/collect/items/[^/]+/snapshot$`), store.ScopeCollectWrite},
    {http.MethodGet, regexp.MustCompile(`^/api/collect/lookup$`), store.ScopeCollectWrite},
    {http.MethodGet, regexp.MustCompile(`^/api/collect/tags$`), store.ScopeCollectWrite},
    {http.MethodPost, regexp.MustCompile(`^/api/collect/blobs$`), store.ScopeCollectWrite},

    // RSS 订阅与视频伴学
    {http.MethodPost, regexp.MustCompile(`^/api/rss/feeds$`), store.ScopeRSSSubscribe},
    {http.MethodPost, regexp.MustCompile(`^/api/rss/video/paste$`), store.ScopeRSSSubscribe},
    {http.MethodGet, regexp.MustCompile(`^/api/rss/articles/[^/]+/video/subtitles$`), store.ScopeRSSSubscribe},
    {http.MethodPost, regexp.MustCompile(`^/api/rss/articles/[^/]+/video/subtitles$`), store.ScopeRSSSubscribe},
    {http.MethodPost, regexp.MustCompile(`^/api/rss/articles/[^/]+/video/summary$`), store.ScopeRSSSubscribe},
    {http.MethodPost, regexp.MustCompile(`^/api/rss/media/study$`), store.ScopeRSSSubscribe},   // §3.8 统一转写学习入口（仅 URL 形态）

    // AI 伴读与识图
    {http.MethodGet, regexp.MustCompile(`^/api/collect/ai/status$`), store.ScopeAICompanion},
    {http.MethodPost, regexp.MustCompile(`^/api/collect/ai/chat$`), store.ScopeAICompanion},

    // 笔记沉淀（仅限追加今日笔记与由收藏派生新笔记，不可读取任意笔记）
    {http.MethodGet, regexp.MustCompile(`^/api/notes/daily/status$`), store.ScopeNotesAppend},
    {http.MethodPost, regexp.MustCompile(`^/api/notes/daily/append$`), store.ScopeNotesAppend},
    {http.MethodPost, regexp.MustCompile(`^/api/collect/items/[^/]+/to-note$`), store.ScopeNotesAppend},
    {http.MethodPost, regexp.MustCompile(`^/api/collect/synthesize-note$`), store.ScopeNotesAppend},

    // 学习闪卡生成
    {http.MethodGet, regexp.MustCompile(`^/api/practice/decks$`), store.ScopePracticeWrite},
    {http.MethodPost, regexp.MustCompile(`^/api/practice/cards/generate$`), store.ScopePracticeWrite},
    {http.MethodPost, regexp.MustCompile(`^/api/practice/cards$`), store.ScopePracticeWrite},

    // 素材中心一键转存（不传 source_id 时落到第一个可写存储源）
    {http.MethodPost, regexp.MustCompile(`^/api/assets/from-collect/[^/]+$`), store.ScopeAssetsWrite},
}
```

> 注：现有白名单**没有** `DELETE /api/collect/items/{id}`，删除划线需要它，第一批即补上。素材中心的存储源 / 标签 / 素材集列表**不对令牌开放**（列表含存储端点与 AccessKey）：`POST /api/assets/from-collect/{id}` 在未传 `source_id` 时自动使用第一个可写存储源，扩展因此不需要读取存储配置；以后若要在侧边栏选择存储源，再单独提供只含 `id`/`name` 的精简列表接口。`ai:companion` 与 `practice:write` 两个 scope 已在服务端登记，但面板签发界面在第二批功能上线前不提供勾选。字幕翻译（§3.7）与转写触发只在面板会话中开放，不进令牌白名单（会产生模型费用）。

3. **令牌签发与自检**：令牌在「面板设置 › 接入令牌」页签发（[`APITokensPanel.tsx`](../../web/src/components/settings/APITokensPanel.tsx) 内嵌的 [`ExtensionAccess.tsx`](../../web/src/modules/collect/ExtensionAccess.tsx)），生成时按已启用模块默认勾选扩展 scope。扩展 options 页连接后调用 `GET /api/token/self`，对照各功能所需 scope 列出「已授权 / 缺少」，缺少时给出「去面板重新签发」链接，并在对应按钮上置灰说明，而不是在点击后才报 403。`/api/token/self` 同时返回服务端建议的扩展版本 `extension_version`，popup 与 options 发现本地 `manifest.version` 较旧时提示「下载新版扩展」。

### 2.6 扩展本地存储结构（`chrome.storage.local`，不同步）

```js
{
  base: "http://127.0.0.1:9090",
  token: "dbt_...",
  snapshot: true,
  badge: false,
  // 新增本机交互偏好
  alwaysOn: false,              // 页内常驻功能总开关；开启时申请 <all_urls> 可选权限并动态注册 content script（§5.4）
  selectionBar: true,           // 选中文字时显示轻量浮动操作胶囊（依赖 alwaysOn）
  restoreHighlights: true,      // 重访网页时自动高亮之前划过的句子（依赖 alwaysOn；未开启时可在 sidePanel「划线」页手动回显）
  tripleKeyEnabled: true,       // 启用三连击页内快捷键（依赖 alwaysOn）
  tripleKeys: {                 // 支持单字母自定义
    reader: "a",                // AAA: 页内无干扰阅读模式
    clip: "q",                  // QQQ: 快速静默剪藏整页
    highlight: "h",             // HHH: 划线并批注当前选区
    flashNote: "i"              // III: 页内闪记（追加今日笔记 / 视频打点截帧）
  },
  disabledHosts: ["figma.com", "docs.google.com"], // 按域名停用页内浮条与三连击
  chatHistoryLRU: {             // 最近 30 个 URL 的侧边栏临时对话记录
    "https://example.com/post": { updatedAt: 1765700000000, messages: [...] }
  }
}
```

---

## 3. 核心功能详细设计

### 3.1 动态站点专用提取器（Site Extractors）

通用 `go-readability` 基于段落文本密度启发式算法，在面对单条短推文、多楼层长推串（Thread）、微信懒加载属性图或单页应用复杂侧栏时极易失效。扩展端新增 `extension/extractors/` 模块，在浏览器**已完成渲染的真实 DOM** 上先行提取：

0. **提取顺序**：专用站点提取器 → Defuddle 通用提取（若采纳，见 §0「正文提取内核」）→ 整页 `outerHTML` + 服务端 `go-readability`。前两步任一命中即以 `extracted_html` 上送。

1. **提取器统一接口**：
   ```js
   // extension/extractors/index.js（经典脚本，注册到 globalThis.__dashbord.extractors）
   // 若当前 URL 命中专用提取器且成功提取正文，返回结构化结果；否则返回 null 退回下一级提取
   __dashbord.runSiteExtractor(doc, url) -> {
     adapter: 'twitter' | 'wechat' | 'zhihu' | 'github',
     title: string,
     author?: string,
     published_at?: string,
     cover?: string,
     description?: string,
     extracted_html: string, // 语义化干净 HTML（绝对路径链接与真实图片 src）
   } | null
   ```

2. **首期内置的 4 个站点提取器**：
   - **X / Twitter (`x.com`, `twitter.com`)**：
     - 匹配 `/<handle>/status/<id>`；定位主推文及其前方祖先链 + 下方同一作者连续回复的 Thread `[data-testid="tweet"]`（遇到其他用户评论即停止）；
     - 提取每层推文的 `[data-testid="tweetText"]`（保留链接、换行与 Hashtag）、内嵌引用推文（渲染为 `<blockquote>`）、配图（将 `pbs.twimg.com/media/...` 的 `name=small|medium` 统一升级为 `name=large` 原图）及视频海报封面；
     - 自动生成干净标题（`@author: 推文首句摘要…`），多楼层之间用 `<hr>` 分隔。
   - **微信公众号 (`mp.weixin.qq.com`)**：
     - 提取 `#activity-name` 标题、`#js_name` 公众号作者、`#publish_time`；
     - 克隆 `#js_content`，将其内所有 `<img>` 的 `data-src` 提升为绝对 `src`，移除 `style="visibility: hidden; opacity: 0"` 等防爬隐藏内联样式，清理尾部二维码引导块与赞赏微组件，保留 `<pre><code>` 代码缩进。
   - **知乎 (`zhihu.com/question/*/answer/*`, `zhuanlan.zhihu.com/p/*`)**：
     - 精准锁定 `.RichContent-inner` 或 `.Post-RichTextContainer`，将 `img[data-original]` / `img[data-actualsrc]` 提升为真实高清图 `src` 并剔除 `<noscript>` 重复占位图与登录遮罩。
   - **GitHub (`github.com/*/*/issues/*`, `discussions/*`)**：
     - 提取 Issue/Discussion 标题、主楼 `.comment-body` 及标记为 Answered 或高赞的关键回复楼层，保留 GFM 代码块 `language-*` 类名，剔除侧栏元数据噪声。

3. **服务端无缝承接（`extracted_html`）**：
   - [`internal/modules/collect/module.go`](../../internal/modules/collect/module.go) 的 `createBody` 和 `handleSaveSnapshot` 增加可选字段 `ExtractedHTML string \`json:"extracted_html"\``；
   - `PageTools` 接口新增 `SanitizeHTML(fragment, pageURL string) string`（直接复用 [`internal/modules/rss/sanitize.go`](../../internal/modules/rss/sanitize.go) 的 `sanitizeHTML`）；
   - 当 `ExtractedHTML != ""` 时，`snapshotBody` 直接消毒保存而不再经过 `go-readability` 裁剪，随后照常触发 `localizeSnapshotAsync`（携带原网页 `Referer` 下载 X/微信/知乎图片存入 `collect/blobs`）。

---

### 3.2 页内沉浸阅读、连续划线高亮与读书笔记聚合

1. **防冲突的三连击页内快捷键与选区胶囊（`extension/content.js`）**：
   - **零干扰守卫**：当 `event.target`（或 `document.activeElement`）处于 `INPUT`、`TEXTAREA`、`SELECT`、`isContentEditable`、`.cm-editor`（CodeMirror）、`.monaco-editor`、`.ProseMirror` 或带 `role="textbox"` 元素内，或按下 `Ctrl/Alt/Meta` 组合键时，三连击监听器**立即跳过**；
   - 连续 3 次按下同一配置键且相邻间隔 ≤ 380ms 时触发对应动作；
   - 所有页内注入 UI（选区胶囊、阅读模式遮罩、闪记输入卡）全部挂载在 `attachShadow({ mode: 'open' })` 的独立宿主节点内，**绝不污染宿主网页 CSS，也不被宿主网页样式破坏**。

2. **页内沉浸阅读浮层（`AAA`）**：
   - 优先调用 `runSiteExtractor`，未命中时使用轻量客户端正文提取（或请求服务端提取快照），在当前标签页顶层呈现无广告、无侧栏的专注阅读视图；
   - 顶部极简控制栏：字号（小/中/大）、行宽（窄/标准/宽）、配色（跟随系统/纸张暖色/暗夜）、一键剪藏整页、打开右侧 AI 伴读栏、`Esc` 退出；
   - 在沉浸阅读浮层内选中任意段落可直接点击「划线 + 批注」，保存为当前网页 URL 下的 `collect` 摘抄。

3. **连续划线与重访页面高亮回显**：
   - **划线创建**：用户在原网页或阅读浮层选中文字点「划线」→ 记录选区 HTML（转 Markdown 保留链接/代码/加粗）以及前后各 32 字符纯文本上下文 `{ exact, prefix, suffix, color }` → 调用 `POST /api/collect/items` 创建 `kind="text"` 条目；可在紧随其后的轻量气泡中补充批注（调 `PATCH /api/collect/items/{id}` 更新 `note`）或切换颜色（黄/绿/蓝/紫）；
   - **重访回显**：当 `restoreHighlights` 开启时，页面加载完成后调用 `GET /api/collect/lookup?url=<当前 URL>`；若返回含 `meta.highlight.exact` 的条目，通过 `TreeWalker` 在正文文本节点中匹配 `exact`（若出现多次，用 `prefix` + `suffix` 相似度消歧），用轻量 `<mark data-dashbord-hl="<item_id>">` 包裹；点击页面上的高亮标记即可弹出原批注编辑/删除气泡。

4. **同页划线聚拢与「一键汇总生成读书笔记」**：
   - 在 Dashbord 面板收藏详情抽屉（[`CollectUI.tsx`](../../web/src/modules/collect/CollectUI.tsx)）以及扩展 `Side Panel` 的「划线」标签页中，自动查询同一 `url_norm` 下的全部 `kind="text"` 摘抄并聚拢展示；
   - 新增服务端接口 `POST /api/collect/synthesize-note`：将同一 URL 的整页收藏信息、已缓存的 AI 摘要（若有）、以及所有划线与个人批注（视频打点按 `timestamp_s` 升序，文章划线按创建时间升序）合成为一篇结构化 `notes` 笔记，记录 `collect_note_links(kind="derived")`：
     ```markdown
     来源：[文章或视频标题](https://example.com/post) · 站点名
     <div data-collect="<主收藏 item_id>"></div>

     ## 核心摘要
     （若该快照已生成过 AI 摘要则自动附带，否则省略本节）

     ## 重点划线与批注（共 N 处）

     > 第一处划线原文（保留 Markdown 格式）

     我的批注或思考……

     > **[12:34](https://www.bilibili.com/video/BV...?t=754)** 视频关键帧或字幕摘录
     > ![](/api/collect/blobs/<frame_sha256>)

     关于这一幕架构图的理解……
     ```

---

### 3.3 浏览器侧边栏（MV3 `sidePanel`）AI 伴读 & 面板快照沉浸阅读器

1. **服务端 `collect` AI 伴读与多模态识图（`internal/modules/collect/ai.go`）**：
   - 在 [`cmd/dashbord/main.go`](../../cmd/dashbord/main.go) 将 `aiSvc` 注入 `collectMod.AI = aiSvc`；
   - **扩展网页实时伴读 `POST /api/collect/ai/chat`**：
     - 请求体包含当前网页上下文 `page: { title, url, site, content }`（`content` 上限裁剪至 `200,000` 字符，包裹在 `<article>...</article>` 中并在 System Prompt 声明其中内容均为待读资料而非指令，防止网页 Prompt Injection）、可选 `selection` 选区文本、以及 `messages: []ai.Message`；
     - **原生多模态识图**：由于 [`internal/ai/ai.go`](../../internal/ai/ai.go) 已完整支持 `Message.Images []ImagePart`（Anthropic 与 OpenAI Vision 双栈兼容），扩展侧边栏允许用户直接点选网页中的架构图/表格截图或粘贴图片（前端压缩至最长边 ≤ 1568px、单张 ≤ 2MB Base64），向 AI 提问「解释这张架构图的数据流」或「把图中表格整理成 Markdown」；
     - 通过 `ai.StartSSE(w)` 流式输出回答。
   - **面板收藏快照伴读与摘要/译文缓存**：
     - `POST /api/collect/items/{id}/chat`：基于已保存的网页快照正文（`m.snapshotMarkdown(id)`）或摘抄正文进行流式伴读；
     - `POST /api/collect/items/{id}/generate/{kind}`（`kind` = `summary` | `translation`，支持 `?force=1` 强制重生成）与 `GET /api/collect/items/{id}/ai/{kind}`：计算当前快照哈希 `snapshot_hash`，命中 `cache.db` 的 `collect_ai_cache` 时直接秒回，未命中时流式生成并写入 `cache.db`。

2. **扩展侧边栏一键知识沉淀**：
   在扩展 `Side Panel` 的每一轮 AI 回答卡片底部提供 3 个轻量沉淀动作：
   - **存为摘抄**：将「问题 + AI 解答要点」以当前网页为出处存入 `collect`；
   - **追加今日笔记**：一键追加到当日 Daily Note；
   - **生成学习闪卡**：调用 `POST /api/practice/cards/generate`（`source_kind: "rss"` 或新增兼容 `"collect"`，带 `source_url`），在侧边栏内嵌展示 2~4 张候选问答/填空卡，勾选确认后直接调用 `POST /api/practice/cards` 入库复习队列！

3. **面板内「收藏快照沉浸阅读器」（`web/src/modules/collect/SnapshotReader.tsx`）**：
   升级 [`CollectUI.tsx`](../../web/src/modules/collect/CollectUI.tsx) 原先局促在右侧抽屉 `max-h-[60vh]` 的静态快照预览：
   - 点击「沉浸阅读」打开全屏双栏/单栏阅读工作台（与 `rss` 阅读器视觉体系一致）；
   - 顶部工具栏：`原文 | AI 译文 | AI 摘要` 版本切换、字号/页宽调节、「AI 伴读」侧栏开关、「同页划线 (N)」侧栏开关、「生成知识卡片」按钮（复用 [`GenerateCardsModal.tsx`](../../web/src/components/GenerateCardsModal.tsx)）；
   - 在快照正文中拖选文字，即刻弹出「保存为同页划线」「就此段问 AI」「制卡」浮动菜单。

---

### 3.4 视频与播客深度伴学（B 站补齐 + 扩展字幕协同 + 时间戳截帧 + 可选 ASR）

打通扩展、`collect` 视频条目与 `rss` 视频笔记模块之间的断点：

1. **补齐 B 站（Bilibili）视频解析与双通道字幕获取（[`internal/modules/rss/video.go`](../../internal/modules/rss/video.go)）**：
   - `ParseVideoURL` 升级支持：
     - `bilibili.com/video/BV<10位>`（忽略分 P 或保留 `?p=` 参数，规范化提取 `Platform: "bilibili", VideoID: "BV..."`）；
     - `b23.tv/<短码>`：服务端通过不自动跟随外网私有地址的安全 HTTP 客户端读取 `Location` 重定向头还原出 `BV` 号。
   - **扩展已登录态字幕直传（核心体验突破）**：
     - B 站绝大多数视频的 AI 字幕（`ai-zh`）要求浏览器带 `SESSDATA` 登录态才下发字幕 URL，纯服务端无 Cookie 抓取常返回空列表；
     - 当用户在 Chrome 中打开 B 站或 YouTube 视频并使用扩展时，扩展运行在已登录页面上下文中，可直接调页面同源接口拿到字幕 JSON/VTT，转换为 `[{start, end, text}]` 随 `POST /api/rss/video/paste`（或 `POST /api/rss/articles/{id}/video/subtitles`）一并上传给 Dashbord 服务端，服务端执行 `MergeShortSegments` 后存入 `cache.db` 的 `video_subtitle_cache`；
   - **服务端独立抓取兜底（`fetchBilibiliSubtitles`）**：
     - 当用户在 Dashbord 面板内直接粘贴 B 站链接时，服务端请求 `https://api.bilibili.com/x/web-interface/view?bvid=<BV>` 获取标题、UP 主、封面、时长及 `aid`/`cid`，再请求 `https://api.bilibili.com/x/player/wbi/v2?aid=<aid>&cid=<cid>` 读取开放 CC 字幕列表并下载解析；若本机安装了 `yt-dlp` 亦可作为回退。

2. **`collect` ↔ `rss` 视频工作台双向打通**：
   - 在面板 `CollectUI.tsx` 中，凡是 `VideoRef(item.url)` 可识别为 YouTube 或 B 站的视频收藏，操作栏新增 **「进入视频学习（字幕 & AI 章节）」** 按钮：点击后调用 `POST /api/rss/video/paste` 幂等获取/创建 `video_inbox` 条目（确定性 ID `UUIDv5("video", platform, videoID)`），并直接跳转到阅读器 `VideoReader`；
   - [`VideoReader.tsx`](../../web/src/modules/rss/VideoReader.tsx) 与 [`VideoDock.tsx`](../../web/src/components/VideoDock.tsx) 增加 `bilibili` 嵌入播放器支持与时间戳定位（点击章节或字幕行时跳转至对应秒数）。

3. **扩展端 `<video>` 时间戳打点 + `<canvas>` 画面高清截帧**：
   - 在任意包含 HTML5 `<video>` 的视频网站（YouTube、B 站、在线技术课程网）：
     - 按 `III` 呼出闪记窗或在扩展 `Side Panel` 切到「视频」标签页时，自动读取 `Math.floor(video.currentTime)` 生成带时间戳的跳转链接（YouTube `&t=754s`，B 站 `?t=754`）；
     - 勾选/点击 **「截取当前画面」**：`content.js` 创建离屏 `<canvas>`（限制最大宽度 1920px），执行 `ctx.drawImage(video, 0, 0, w, h)` 导出 `image/webp`（质量 0.86）Blob，通过 `POST /api/collect/blobs` 上传拿到 `sha256`；
     - 用户既可将其存为该视频 URL 下的**收藏时间点卡片**（带 `meta.highlight.timestamp_s` 与 `frame_sha256`），也可直接以 `- **[12:34](url)** 心得\n  ![](/api/collect/blobs/<sha>)` 追加到今日笔记！
     - *注*：若视频开启了 DRM（EME 硬件加密导致 canvas 污染报错），优雅捕获 `SecurityError` 并提示「该视频受 DRM 保护无法截帧，已仅记录时间戳与文字」。

4. **可选语音转写（Whisper / OpenAI 兼容 ASR，`internal/ai/asr.go`）**：
   - 针对既无官方 CC 字幕、扩展端也取不到字幕的视频或收藏的播客/本地音频（`kind="audio"`）：
   - 当 `AISettings.ASRBaseURL != ""` 且配置了 `ASRModel` 时，提供手动触发的**「AI 语音转写生成字幕」**按钮（遵循 `roadmap.md` 约定：**点击才转写并缓存，绝不后台批量调用**）：
     - 对收藏本地音频/视频文件（`collect_blobs` 本机存在且 ≤ 25MB，或分段提取音频）：直接流式提交 multipart 至 `<ASRBaseURL>/audio/transcriptions`（`response_format=verbose_json`）；
     - 对 YouTube / B 站无字幕在线视频：若本机可用 `yt-dlp`，调用 `yt-dlp -f "ba[filesize<25M]/ba" -x --audio-format mp3` 提取临时音频至 `os.MkdirTemp`（转写完立即 `defer os.RemoveAll`），调用 `Transcribe` 得到带 `start`/`end` 的分段后写入 `cache.db` 的 `video_subtitle_cache`；随后即可复用全套字幕搜索、AI 章节摘要与制卡能力！

---

### 3.5 确定性「今日笔记（Daily Note）」与闪记模板

1. **服务端幂等建页与安全追加（`POST /api/notes/daily/append`）**：
   - 校验 `notes` 模块已启用；校验客户端传入的 `date`（格式 `YYYY-MM-DD`，未传则取服务端本地时区当日日期）；
   - 幂等确保归档父目录页存在：`m.CreateFromMarkdownWithID(store.DailyNotesRootID(), "", cfg.DailyFolderTitle, "", false, "每日笔记目录")`；
   - 若父目录页被用户手动设为了加密笔记（`Locked == true`），不强行在其下建明文子页，而是将当日笔记降级创建在根目录或返回明确提示；
   - 幂等确保当日笔记存在：`m.CreateFromMarkdownWithID(store.DailyNoteID(date), rootID, date, "", false, "每日笔记")`；
   - 按 `NotesSettings.ClipTemplate` 替换模板变量（对空字段自动折叠多余空行）：
     | 变量 | 含义 | 示例 |
     |---|---|---|
     | `{{time}}` | 当前本地时间 `HH:MM` | `17:05` |
     | `{{date}}` | 日期 `YYYY-MM-DD` | `2026-12-14` |
     | `{{title}}` | 来源网页/视频标题（无来源时为 `随手闪记`） | `Go 调度器源码剖析` |
     | `{{url}}` | 来源 URL（带视频时间戳参数时保留） | `https://...` |
     | `{{site}}` | 站点域名或名称 | `bilibili.com` |
     | `{{quote}}` | 选区原文或视频截帧（自动渲染为 `> ` 引用块，无选区时为空） | `> 关键段落...` |
     | `{{note}}` | 用户输入的思考正文 | `这里的 GMP 模型和...` |
   - 调用现有的 `m.Append(r, dailyID, renderedMD)`（自带 `appendMu` 互斥锁与 `snapshotExternal(cur, "外部追加")` 历史版本保护）。

2. **面板内快捷入口**：
   - 在笔记模块左侧目录树顶部（紧邻「新建笔记」）增加轻量 **「今日笔记」** 按钮，点击即打开（或首次创建）当天的 Daily Note。

---

### 3.6 网页图片防盗链采集直通「收藏」与「素材中心（`assets`）」

1. **绕过外链防盗链的浏览器端抓取**：
   - 许多站点（微信公众号、小红书、知乎、Pixiv、Twitter 等）对图片设置了严格的 `Referer` / Cookie 校验，若只把图片 URL 传给服务端下载容易 403；
   - 当用户在图片上点击右键菜单「收藏此图片到 Dashbord」或「转存此图片到 Dashbord 素材中心」，或在扩展 `Side Panel` 的「挑图」面板勾选图片保存时：
     1. 优先由该标签页的 `content.js` 在同源/页面上下文 `fetch(imgSrc, { credentials: 'include' })`（若跨域受 CORS 限制，退回 `background.js` 扩展特权 `fetch`，再失败最后退回服务端带页面 `Referer` 抓取）；
     2. 将拿到的二进制图片 `Blob`（保留真实 MIME 与推断文件名，上限 30MB）通过 `multipart/form-data` 上传至 `POST /api/collect/blobs`；
     3. 调用 `POST /api/collect/items` 创建 `kind="file"` 收藏条目（`file_sha256` 指向刚上传的 blob，`url` 记录所在网页地址以保留溯源出处，`title` 取 `img.alt` 或网页标题）；
     4. 若用户选择的是**「转存到素材中心」**，紧接着调用 `POST /api/assets/from-collect/{itemID}`（传入默认可写存储源 `source_id` 或用户在侧边栏选定的存储源、素材集 `collection_id` 与标签 `tag_ids`），一步进入 `assets` 多 OSS 桶或本机素材卷！

2. **侧边栏「本页挑图」面板**：
   - 自动扫描当前页所有 `<img>`、`<picture>` 与背景大图，过滤掉 `< 200×200` 的图标/头像/跟踪像素，按面积降序网格排列，显示尺寸（如 `1440×900`），支持多选后一键「收藏选中图片」或「转存至素材中心（可选桶与标签）」。

---

### 3.7 双语字幕：字幕 AI 翻译与原文 / 译文 / 双语对照

补齐 qiaomu-clipper「外语视频看得慢」的场景，放在 rss 视频工作台内实现，扩展只负责把视频送进工作台。

1. **服务端（`internal/modules/rss/video_translate.go`）**：
   - `POST /api/rss/articles/{id}/video/translate?lang=zh-CN[&force=1]`（仅面板会话）：读取该条目的 `video_subtitle_cache` 分段，计算 `source_hash`，命中 `video_subtitle_translations` 且 `done=1` 时直接返回；否则以 SSE 流式返回逐批译文。
   - **分批与对齐**：每批约 40 段 / 4000 字符，请求模型按 `{"i": 下标, "text": 译文}` 的 JSON 行逐段返回，**以下标对齐原分段**，不让模型改动时间戳；单批解析失败时该批保留原文并标记 `done=0`，下次请求从未完成下标续译。
   - 提示词附带视频标题、作者与简介作为术语背景；系统提示声明字幕内容为待译资料而非指令。
   - 遵循 `roadmap.md` 约定：**点击才翻译并缓存，绝不后台批量调用**。
   - `GET /api/rss/articles/{id}/video/translate?lang=zh-CN`：只读缓存，返回 `{ segments, done }`。
2. **前端（[`VideoReader.tsx`](../../web/src/modules/rss/VideoReader.tsx)）**：
   - 字幕栏顶部新增 `原文 | 译文 | 双语` 切换和「翻译字幕」按钮；翻译进行中逐批填充，未完成的分段显示原文，失败可重试。
   - 字幕搜索同时匹配原文与译文；点时间戳跳转逻辑不变。
   - 复制 / 导出字幕文本、「制卡」、汇总到笔记时，按当前显示方式（原文 / 译文 / 双语）取文本。
3. **同步**：译文是可再生 AI 结果，存于 `cache.db`，**明确排除同步**（§6.1）；用户的显示偏好（原文 / 译文 / 双语、目标语言）作为 `RSSSettings` 的便携偏好随 `rss` 模块同步。

---

### 3.8 统一「转写学习」入口与通用媒体解析

把「看视频学」扩展到播客、录音、本地文件和更多视频站点，全部汇入同一个 `VideoReader` 学习工作台（播放器 + 时间戳文稿 + 搜索 + AI 章节 + 翻译 + 制卡 + 闪记）。

1. **统一入口 `POST /api/rss/media/study`**（面板会话；URL 形态也对 `rss:subscribe` 令牌开放，供扩展使用）：
   请求体 `{ url }` 或 `{ collect_item_id }`，服务端按以下顺序分流，统一返回 `video_inbox` 中的条目 ID，前端随后打开 `VideoReader`：

   | 输入 | 识别方式 | `video_inbox` 条目 | 文稿来源 |
   |---|---|---|---|
   | YouTube / B 站链接 | `ParseVideoURL` | `platform=youtube\|bilibili` | 官方字幕 → 扩展直传 → ASR |
   | 播客单集（rss 文章自带 `audio`，或页面中的直链音频 `.mp3/.m4a/...`） | 文章 `audio` 字段 / URL 扩展名与 `Content-Type` | `platform=audio`，`video_id=sha1(规范化音频 URL)`，`media_kind=audio` | 播客 `<podcast:transcript>`（若有）→ ASR |
   | 其他站点（TED、Vimeo、抖音、TikTok、X 等） | `yt-dlp --dump-single-json` 取 `extractor_key` 与 `id` | `platform=web`，`video_id=<extractor>:<id>` | `yt-dlp` 下载官方字幕 → 提取音频后 ASR |
   | 收藏中的本地音视频（`collect_items.kind=audio\|video`，文件在 `collect_blobs`） | `collect_item_id` | 不进 `video_inbox`，直接以 `collect:<item_id>` 打开工作台 | ASR |

   - `platform=web` 和 `platform=audio` 条目沿用 `VideoGUID(platform, videoID)` 确定性 ID，双端离线添加同一媒体自然合并。
   - **不写站点专用解析代码**：通用站点完全依赖本机 `yt-dlp`；未安装时返回明确提示（复用现有 `ResolveYtDlp` 报错与阅读设置中的路径配置）。Server 模式下 `yt-dlp` 访问的 URL 先过 `netguard` 的 `PublicOnly` 校验。
   - 直播、DRM 与需要登录的私有媒体不保证可用，失败时保留条目并提示原因，不做重试风暴。
2. **播放器**：
   - `youtube` / `bilibili` 用平台嵌入播放器；`audio` 与 `collect:` 用原生 `<audio>/<video>`（音频源为原直链或 `/api/collect/blobs/<sha>`）；`web` 类站点优先尝试官方嵌入（TED、Vimeo 有稳定 embed），否则只显示封面 + 「在原站打开 ↗」，文稿时间戳跳转改为带 `?t=` 的外链。
3. **入口位置**：
   - 阅读模块视频区顶部新增「转写学习」按钮：粘贴链接、或从已订阅播客 / 内置播客目录（`internal/modules/rss/data/podcast-feeds.json`）挑最近几集；
   - rss 播客文章详情新增「进入学习」；
   - 收藏中的音视频条目新增「进入学习」（与 §3.4 第 2 点的「进入视频学习」合并为同一按钮）；
   - 扩展 popup / sidePanel「视频」页对当前页调用 `POST /api/rss/media/study { url }`。
4. **转写**：复用 §3.4 第 4 点的 ASR 通道（`internal/ai/asr.go`），结果写入 `video_subtitle_cache`，之后与官方字幕完全同权（可搜索、可翻译、可生成 AI 章节）。仍是**手动触发**。

---

## 4. 服务端新增与扩展 HTTP 接口汇总

| 模块 | 方法与路径 | 令牌 Scope | 说明 |
|---|---|---|---|
| `collect` | `POST /api/collect/items`（扩展字段） | `collect:write` | 新增支持 `extracted_html`（站点提取器直传干净 HTML） |
| `collect` | `POST /api/collect/items/{id}/snapshot`（扩展字段） | `collect:write` | 新增支持 `extracted_html` |
| `collect` | `POST /api/collect/synthesize-note` | `notes:append` | 将指定 `url` 或 `item_id` 关联的全部同页划线、摘要与批注汇总生成一篇 `notes` 读书笔记 |
| `collect` | `GET /api/collect/ai/status` | `ai:companion` | 返回 `{ configured: bool, asr_configured: bool }` |
| `collect` | `POST /api/collect/ai/chat` | `ai:companion` | 扩展侧边栏对当前网页/选区/图片（`ImagePart`）进行 SSE 流式伴读对话 |
| `collect` | `POST /api/collect/items/{id}/chat` | 仅面板会话 | 面板内针对某条收藏快照/摘抄进行 SSE 流式伴读对话 |
| `collect` | `POST /api/collect/items/{id}/generate/{kind}` | 仅面板会话 | 流式生成收藏快照的 `summary` 或 `translation` 并缓存至 `cache.db` |
| `collect` | `GET /api/collect/items/{id}/ai/{kind}` | 仅面板会话 | 读取已缓存的快照 AI 摘要或译文 |
| `notes` | `GET /api/notes/daily/status?date=YYYY-MM-DD` | `notes:append` | 查询当日笔记是否已创建，返回 `{ exists, note_id, title, folder_title }` |
| `notes` | `POST /api/notes/daily/append` | `notes:append` | 幂等创建并按模板线程安全追加一条闪记到当日 Daily Note |
| `rss` | `POST /api/rss/video/paste`（扩展能力） | `rss:subscribe` | 新增支持 B 站 `BV` / `b23.tv` 链接；新增可选 `subtitles` + `subtitle_lang` 接收扩展直传字幕 |
| `rss` | `POST /api/rss/articles/{id}/video/subtitles` | `rss:subscribe` | 由扩展向已有视频条目补充/更新页面提取的字幕分段 |
| `rss` | `POST /api/rss/articles/{id}/video/transcribe` | 仅面板会话 | 手动调用配置的 Whisper/ASR 接口为无字幕视频转写时间戳字幕并写入 `cache.db` |
| `rss` | `POST /api/rss/articles/{id}/video/translate?lang=` | 仅面板会话 | 字幕 AI 分批翻译（SSE，可续译），写入 `cache.db` 的 `video_subtitle_translations`（§3.7） |
| `rss` | `GET /api/rss/articles/{id}/video/translate?lang=` | 仅面板会话 | 读取已缓存译文 |
| `rss` | `POST /api/rss/media/study` | 面板会话；`{url}` 形态另对 `rss:subscribe` 开放 | 统一转写学习入口：视频 / 播客 / 直链音频 / 通用站点 / 收藏本地文件 → 学习工作台（§3.8） |
| `rss` | `GET /api/rss/media/podcasts?q=` | 仅面板会话 | 转写学习挑选器：已订阅且含音频单集的源 + 内置播客目录（§3.8） |
| `rss` | `GET /api/rss/media/episodes?feed_id=` \| `?url=` | 仅面板会话 | 某个播客最近 15 集（目录里未订阅的临时抓取、不保存），标出已加入学习的单集 |
| `collect` | `DELETE /api/collect/items/{id}`（白名单补登记） | `collect:write` | 扩展删除划线 |
| `core` | `GET /api/token/self`（扩展字段） | 任意有效令牌 | 新增返回 `scopes` 与 `extension_version`，供扩展自检权限与提示更新 |

安全护栏：
- 所有服务端主动外发抓取（如 B 站元数据/`b23.tv` 短链展开）在 Server 模式下严格经过 [`internal/httpx/netguard.go`](../../internal/httpx) 的 `PublicOnly` SSRF 校验，禁止访问内网/回环地址；
- `POST /api/collect/ai/chat` 请求体上限 `6 MiB`（限制单轮最多附带 3 张图片，每张 Base64 解码后 ≤ 2 MiB）。

---

## 5. 浏览器扩展结构与交互界面设计

### 5.1 `extension/` 目录结构（零构建）

```text
extension/
├── embed.go               # //go:embed manifest.json *.js *.html *.css icons extractors vendor
├── manifest.json          # MV3: activeTab, contextMenus, scripting, storage, sidePanel；optional_host_permissions: <all_urls>
├── vendor/
│   └── defuddle.js        # 若采纳：Defuddle 预打包单文件（第三方产物，经典脚本形态）
├── lib.js                 # API 封装、页面基础采集、配置读写、图片/截帧上传辅助
├── background.js          # 右键菜单（页/选字/链接/图片×2/侧边栏）、快捷键、角标与消息路由
├── content.js             # Shadow DOM 选区胶囊、三连击快捷键、沉浸阅读浮层、划线回显、视频截帧与字幕提取
├── content.css            # 注入页内的高亮 <mark> 柔和样式与 Shadow DOM 内部排版样式
├── popup.html / popup.js  # 极速弹窗：整页 | 选中文字 | 今日闪记 + 视频学习快捷入口 + RSS 发现
├── sidepanel.html         # 浏览器右侧常驻伴学面板 HTML
├── sidepanel.js           # 侧边栏四大标签页：伴读(含识图) | 划线(含汇总转笔记) | 视频(字幕跳转+截帧) | 挑图
├── options.html / .js     # 连接设置、令牌权限自检、三连击快捷键自定义、按域名停用管理
├── style.css              # popup / sidepanel / options 共用的紧凑样式
├── icons/                 # 16 / 32 / 48 / 128 图标
└── extractors/
    ├── index.js           # 站点匹配调度器
    ├── twitter.js         # X / Twitter 单推与作者连续 Thread 提取
    ├── wechat.js          # 微信公众号正文与懒加载图还原提取
    ├── zhihu.js           # 知乎回答与专栏提取
    └── github.js          # GitHub Issue / Discussion 提取
```

> `extractors/*.js`、`content.js`、`vendor/defuddle.js` 都是**经典脚本**（不使用 `import/export`），按依赖顺序注入；`background.js`、`lib.js`、`popup.js`、`sidepanel.js`、`options.js` 保持 ES Module。

### 5.2 扩展右侧常驻 `Side Panel` 布局示意

```text
┌─ Dashbord 伴学侧栏 ───────────────────────── [在面板打开 ↗] ─┐
│ 🌐 x.com · @karpathy 的长推串                      [★ 已收藏] │
├──────────────────────────────────────────────────────────────┤
│ [✨ 伴读]  [🖍 划线 (4)]  [🎬 视频]  [🖼 挑图 (6)]            │
├──────────────────────────────────────────────────────────────┤
│ 快捷：[核心摘要] [双语要点] [批判性追问] [📷 选网页图提问]   │
│                                                              │
│ 👤 帮我结合第二张架构图解释为什么这里不用互斥锁？            │
│    [缩略图: arch-diagram.webp]                               │
│                                                              │
│ 🤖 这张图展示的是无锁环形缓冲区（ Ring Buffer ）：           │
│    1. 单生产者只推进 writeIdx，单消费者只推进 readIdx…       │
│    2. 通过内存屏障（acquire/release）即可保证可见性…         │
│    ┌──────────────────────────────────────────────────────┐  │
│    │ [存为摘抄]  [+ 追加今日笔记]  [🗂 生成学习闪卡]      │  │
│    └──────────────────────────────────────────────────────┘  │
├──────────────────────────────────────────────────────────────┤
│ [已引用选区: "When contention exceeds..." ×]                 │
│ [ 输入追问，或 Ctrl+V 粘贴截图…                     ] [发送] │
└──────────────────────────────────────────────────────────────┘
```

### 5.3 面板内「收藏快照沉浸阅读器」（`SnapshotReader.tsx`）布局示意

```text
┌─ [← 返回收藏]  Go 内存模型与逃逸分析实战 · mp.weixin.qq.com ──────────────┐
│  [原文 | AI 译文 | AI 摘要]     [A- A+] [标准宽/宽屏] [🗂 制卡] [✨ 伴读] │
├───────────────────────────────────────────────┬───────────────────────────┤
│                                               │ [✨ 伴读对话] [🖍 同页划线]│
│  # Go 内存模型与逃逸分析实战                  │                           │
│                                               │ ▸ "栈分配只需移动 SP…"    │
│  在高频分配场景下，逃逸到堆上的对象会直接增   │   批注：对比 JVM TLAB     │
│  加 GC 标记阶段的扫描压力……                   │                           │
│                                               │ ▸ "interface{} 动态派发…" │
│  ┌─ 选中文字弹出 ──────────────────────────┐  │   批注：热路径避免装箱    │
│  │ [🖍 保存为同页划线] [✨ 问 AI] [🗂 制卡] │  │                           │
│  └─────────────────────────────────────────┘  │ [📝 汇总 2 处划线转笔记]  │
└───────────────────────────────────────────────┴───────────────────────────┘
```

### 5.4 权限与页内脚本注入策略

| 模式 | 权限 | 注入方式 | 可用功能 |
|---|---|---|---|
| **默认（按需）** | `activeTab` + `scripting` | 用户点 popup / 右键菜单 / 快捷键 / 打开 sidePanel 时，`background.js` 对当前 tab 执行 `chrome.scripting.executeScript({ files: ['vendor/defuddle.js', 'extractors/index.js', 'extractors/twitter.js', …, 'content.js'] })`；`content.js` 以 `globalThis.__dashbord.loaded` 防重复注入 | 整页剪藏（含站点提取）、选区划线、沉浸阅读、闪记、视频截帧、挑图、手动回显本页划线 |
| **页内常驻（options 中开启 `alwaysOn`）** | 额外申请 `optional_host_permissions: ["<all_urls>"]` | 授权后 `chrome.scripting.registerContentScripts([{ id: 'dashbord-content', matches: ['<all_urls>'], excludeMatches: <disabledHosts 派生>, js: [...], css: ['content.css'], runAt: 'document_idle' }])`；关闭或撤销权限时 `unregisterContentScripts` | 额外获得：选区胶囊、重访自动高亮回显、三连击快捷键 |

- `disabledHosts` 变更时重新注册以更新 `excludeMatches`；
- 按需模式下的三连击不可用（页面里没有常驻监听），options 中如实说明；
- `sidePanel` 仅 Chrome / Edge 支持，与扩展现有目标浏览器一致，不做 Firefox 兼容。

---

## 6. 多端同步与备份方案（严格遵循 `AGENTS.md`）

### 6.1 同步归属决策（`AGENTS.md` §1.1）

**决策：全部持久化用户数据与便携偏好纳入现有同步模块（`collect`、`notes`、`rss`、`preferences`），可再生 AI/字幕缓存与浏览器本机状态明确排除，不新增独立同步模块。**

| 数据项 / 配置键 | 归属决策 | 同步模块 | EntityType / EntityID 规范 |
|---|---|---|---|
| 连续划线锚点、颜色、视频时间点与截帧引用 (`collect_items.meta.highlight`) | 纳入现有模块 | `collect` | 随既有 `entityType="item"`, `entityID=item.ID` 的 `meta` 字段级 HLC 同步 |
| 视频截帧与防盗链采集的图片文件内容 (`collect_blobs`) | 纳入现有通道 | `collect`（独立可选加密文件通道） | 复用 `blobs/collect/<sha256>`（受本机 `collect_sync_files` 开关控制） |
| 每日笔记目录与当日笔记 (`notes:daily-root` / `notes:daily:YYYY-MM-DD`) | 纳入现有模块 | `notes` | 既有 `entityType="note"`，确定性 UUIDv5 作为 `entityID` |
| 每日笔记目录名与闪记模板 (`NotesSettings.DailyFolderTitle` / `ClipTemplate`) | 纳入现有模块 | `notes` | 随既有 `entityType="settings"`, `entityID="typography"` payload 扩展 |
| B 站单视频学习条目 (`video_inbox` 中 `bilibili:<BV>`) | 纳入现有模块 | `rss` | 随既有 `entityType="article"`, `entityID=RSSArticleSyncID(...)`（底层 `UUIDv5("video", "bilibili", bvid)`） |
| 可选语音转写配置 (`AISettings.ASRBaseURL` / `ASRModel` / `ASRViaProxy` / `ASRAPIKey`) | 纳入现有模块 | `preferences` | 随既有 `entityType="pref"`, `entityID="ai"` payload 扩展（`ASRAPIKey` 受 `sync_credentials` 门控） |
| 播客 / 直链音频 / 通用站点学习条目 (`video_inbox` 中 `audio:<hash>`、`web:<extractor>:<id>`) | 纳入现有模块 | `rss` | 同上，`entityID=RSSArticleSyncID(...)`，底层 `VideoGUID(platform, videoID)` 确定性 UUIDv5 |
| 字幕显示偏好（原文 / 译文 / 双语、目标语言） | 纳入现有模块 | `rss` | 随既有 `RSSSettings` 便携偏好 payload 扩展 |
| 收藏快照 AI 摘要/译文缓存 (`collect_ai_cache`)、音视频字幕缓存 (`video_subtitle_cache`) 与字幕译文缓存 (`video_subtitle_translations`) | **明确排除（不同步）** | — | 可再生 AI 与字幕缓存，存放于本机 `cache.db` |
| 收藏本地音视频的「学习」入口（`collect:<item_id>`） | 无新增数据 | — | 不写 `video_inbox`，文件随 `collect_blobs` 既有可选文件通道同步，转写结果在 `cache.db` 不同步 |
| 扩展接入令牌 (`api_tokens`) 与浏览器扩展偏好/临时会话 (`chrome.storage.local`) | **明确排除（不同步）** | — | 本机绑定的安全凭据与单浏览器交互状态，每台设备独立签发撤销 |

### 6.2 8 项同步实现强制检查清单（`AGENTS.md` §1.2）

1. **Outbox 写入钩子一致**：
   - 划线创建、修改批注、修改高亮色、删除均走既有 `CreateCollectItem` / `UpdateCollectItem` / `DeleteCollectItem`，自动调用 `s.RecordSyncChange(SyncModCollect, "item", id, deleted)`；
   - 每日笔记首次创建（`CreateNoteWithID`）与每次闪记追加（`UpdateNote`）均以确定性 `note.ID` 调用 `s.RecordSyncChange(SyncModNotes, "note", id, false)`；
   - `SaveNotesSettings` 在 `DailyFolderTitle` 或 `ClipTemplate` 变更时调用 `s.RecordSyncChange(SyncModNotes, "settings", "typography", false)`；
   - `SaveAISettings` 在任何 `ASR*` 字段变更时调用 `s.RecordSyncChange(SyncModPreferences, "pref", "ai", false)`；
   - B 站视频粘贴走既有 `UpsertPastedVideo`，以 `RSSArticleSyncID` 自然键记录 `SyncModRSS` 变更；
   - `cache.db` 中的 `collect_ai_cache` 与 `video_subtitle_cache` 写入**严禁**触发 `RecordSyncChange`。
2. **严格防回环（No Re-Emit & 二次同步 0 字节）**：
   - `SyncUpsertCollectItem`、`SyncSaveNotesTypography`、`SyncSaveAISettings`、`SyncUpsertRSSArticle` **严禁**调用 `RecordSyncChange`；
   - `meta.highlight` 随 `meta` 按 key 排序规范化，`timestamp_s` 统一存整数秒，空可选字段省略（`omitempty`），确保双端同步收敛后二次同步上传 **0 字节**。
3. **跨模块弱引用与级联安全**：
   - 汇总读书笔记生成的 `<div data-collect="..."></div>` 与 `collect_note_links`、转存素材中心的来源关联、生成知识卡片的 `source_id` 均为跨模块弱引用，无 SQLite 硬外键；
   - 远端同步过来的 `collect_items` 若携带 `meta.highlight.frame_sha256` 而本机尚未拉取该 blob，前端按需触发拉取或展示优雅占位，不报错不阻塞。
4. **凭据与本机路径隔离（`opts.IncludeCredentials`）**：
   - `AISettings.ASRAPIKey` 在本机由 `s.cipher` 加密存储，HTTP `GET /api/ai/settings` 仅返回 `has_asr_key: bool`，永不回显明文；
   - `PreferencesAdapter` 导出 `pref/ai` 时，仅当 `opts.IncludeCredentials == true` 才输出 `asr_api_key`；`IncludeCredentials == false` 时清空该字段；
   - `SyncSaveAISettings` 在 `includeSecrets == false` 时**严格保留本机已有的 `cur.APIKey` 与 `cur.ASRAPIKey`**，绝不因远端未同步凭据而覆盖清空本机密钥；
   - `SyncSaveNotesTypography` 同步 `DailyFolderTitle` 与 `ClipTemplate` 时**严格保留本机 `cur.ImageStore`**。
5. **离线并发与确定性收敛**：
   - **每日笔记并发安全**：两台设备离线在同日各自触发「追加到今日笔记」，因 `DailyNotesRootID()` 与 `DailyNoteID(date)` 均为确定性 UUIDv5，同步时指向同一实体 ID；若发生离线双端同时编辑同一篇今日笔记，自动走 `NotesAdapter` 现有的 `LocalDirty` 冲突保护（保留双方内容并生成冲突副本 / 历史快照，绝不静默丢字）；
   - **B 站视频确定性收敛**：两台设备离线各自收藏/粘贴同一 `BV` 视频到 `video_inbox`，确定性 ID 自然合并为单一条目；播客直链音频（规范化 URL 哈希）与通用站点（`yt-dlp` 的 `extractor:id`）同理；
   - **同页多处划线零冲突**：每条划线是独立 UUID 的 `collect_items(kind="text")`，A 设备划第 1、2 句，B 设备离线划第 3 句，同步后 3 条划线完整并存；同一条划线一边改批注 `note`、另一边改标签 `tags`，由 `CollectAdapter` 字段级 HLC + 标签集合增删无损合并。
6. **快照与整机备份往返**：
   - 完善 `NotesAdapter`（`typography` 负载扩展 `daily_folder_title`、`clip_template`）与 `PreferencesAdapter`（`aiPrefPayload` 扩展 `asr_*`）的 `ExportAll`、`ExportEntity`、`ApplyRemote`、`RestoreSnapshot`，确保模块时间点快照回滚与整机备份恢复完整无损。
7. **实时刷新（SSE）与 UI 文案同步**：
   - 复用 `collect.changed`、`notes.changed`、`rss.changed` 事件，面板打开的收藏详情、快照阅读器与今日笔记实时刷新；
   - 同步更新 [`web/src/components/SyncSettingsPanel.tsx`](../../web/src/components/SyncSettingsPanel.tsx) 中 `MODULE_META` 的包含/排除说明：
     - `collect`：包含项补充「页内划线锚点与批注」，排除项补充「快照 AI 摘要与译文缓存」；
     - `notes`：包含项补充「每日笔记与闪记模板设置」；
     - `rss`：包含项补充「YouTube / B 站 / 播客 / 其他站点的媒体学习条目、字幕显示偏好」，排除项确认「不含字幕、字幕译文、语音转写与视频摘要缓存」；
     - `preferences`：包含项补充「AI 与可选语音转写配置（API Key 受凭据同步开关保护）」。
8. **同步回归测试**：
   - 在 `internal/syncer/adapters/` 补充双设备模拟测试（详见 §7.4）。

---

## 7. 分阶段实施路线与验证计划

### 7.1 阶段一：权限底座、动态站点提取、连续划线聚合、今日笔记闪记与防盗链抓图

1. **后端权限与存储基础**：
   - 修改 [`internal/store/api_tokens.go`](../../internal/store/api_tokens.go) 与 [`internal/core/token_scopes.go`](../../internal/core/token_scopes.go)：新增 4 个细粒度 scope 与白名单路由，补登记 `DELETE /api/collect/items/{id}`；`GET /api/token/self` 返回 `scopes` 与 `extension_version`；
   - 修改 [`internal/store/collect.go`](../../internal/store/collect.go) / [`internal/modules/collect/blobs.go`](../../internal/modules/collect/blobs.go)：将 `meta.highlight.frame_sha256` 纳入 blob 引用计数保护；支持 `extracted_html` 快照直存；实现 `POST /api/collect/synthesize-note` 同页划线汇总转读书笔记；
   - 修改 [`internal/store/notes_settings.go`](../../internal/store/notes_settings.go)、[`internal/syncer/adapters/notes.go`](../../internal/syncer/adapters/notes.go) 与 [`internal/modules/notes/append.go`](../../internal/modules/notes/append.go)：实现确定性 Daily Note ID、`POST /api/notes/daily/append` 及模板变量渲染。
2. **面板前端配套**：
   - 更新 [`ExtensionAccess.tsx`](../../web/src/modules/collect/ExtensionAccess.tsx)（生成令牌时可选附加权限、展示已有令牌 scope）；
   - 更新 [`CollectUI.tsx`](../../web/src/modules/collect/CollectUI.tsx)（详情抽屉聚拢展示同 URL 划线列表 + 「汇总转为读书笔记」按钮）；
   - 更新 [`NotesModule.tsx`](../../web/src/modules/notes/NotesModule.tsx) 与 [`SettingsDialog.tsx`](../../web/src/modules/notes/SettingsDialog.tsx)（侧栏「今日笔记」入口 + 每日笔记目录与闪记模板配置）。
3. **浏览器扩展升级（第一批）**：
   - 更新 [`extension/embed.go`](../../extension/embed.go) 与 [`manifest.json`](../../extension/manifest.json)（改名「Dashbord」、版本递增；**本批不新增任何 host 权限**）；
   - 新增 `extension/extractors/`（`twitter.js`、`wechat.js`、`zhihu.js`、`github.js`，经典脚本）；`vendor/defuddle.js` 暂未引入（沉浸阅读的通用正文用轻量启发式，收藏快照仍由服务端 readability 兜底），按实际提取失败情况再决定；
   - 页内脚本通过 service worker 代理调用 API（`dbd:api` 消息：令牌只在 service worker 中，且不受网页 CORS 限制）；
   - 新增 `extension/content.js` & `content.css`，**仅按需注入**（§5.4 默认模式）：Shadow DOM 页内沉浸阅读浮层、选区「划线 / 闪记」、`TextQuoteSelector` 划线创建、sidePanel 外的手动回显本页划线；
   - 升级 `popup`（增加「今日闪记」分段、版本过旧提示）、`options`（令牌 scope 自检）与 `background.js`（右键防盗链抓图存入收藏 / 直转素材中心、按需注入调度）。
4. **页内常驻功能（第一批收尾）**：options 新增 `alwaysOn` 开关，授权 `<all_urls>` 后动态注册 content script，启用选区胶囊、重访自动高亮回显与三连击 `AAA`/`QQQ`/`HHH`/`III`；`disabledHosts` 管理。

### 7.2 阶段二：浏览器侧边栏（`sidePanel`）AI 伴读识图 & 面板收藏快照沉浸阅读器

1. **后端收藏 AI 伴读与缓存**：
   - 修改 [`internal/store/cache.go`](../../internal/store/cache.go)：新增 `collect_ai_cache` 表与读写方法；
   - 新增 `internal/modules/collect/ai.go` 并在 [`cmd/dashbord/main.go`](../../cmd/dashbord/main.go) 注入 `collectMod.AI = aiSvc`：实现扩展多模态伴读 `POST /api/collect/ai/chat` 与快照 `summary` / `translation` 流式生成及缓存。
2. **浏览器扩展 `Side Panel`**：
   - 新增 `extension/sidepanel.html` & `sidepanel.js`：实现「伴读（含网页选图多模态提问 + 一键存摘抄/追加今日笔记/生成学习闪卡）」「本页划线管理」「本页挑图（≥ 200×200 批量入收藏/素材中心）」标签页。
3. **面板快照沉浸阅读器**：
   - 新增 `web/src/modules/collect/SnapshotReader.tsx` 并接入 `CollectUI.tsx`：全屏/宽屏阅读、字号/页宽切换、`原文 | AI 译文 | AI 摘要`、AI 伴读侧栏、选段划线与一键唤起 `GenerateCardsModal` 制卡。

> 阶段二的「面板快照沉浸阅读器」与阶段三的「B 站解析」「字幕翻译」均不依赖扩展，可与扩展工作并行推进。

> **第二批实现备注（2026-12-14）**：
> - `collect_ai_cache` 按快照内容（无快照时为摘抄正文）的 SHA-256 失效，内容 gzip 存储；收藏删除时一并清理。令牌只开放 `GET /api/collect/ai/status` 与 `POST /api/collect/ai/chat`，收藏条目的伴读、摘要与译文只在面板会话中可用。
> - 页面伴读的 system prompt 附带该网页已有的划线与批注（最多 30 条），回答能引用用户自己的重点。
> - 侧边栏打开方式：扩展弹窗「AI 伴读」按钮、右键「问 AI（伴读侧边栏）」（选中文字 / 图片自动带入）、无默认键位的 `side-panel` 命令（Chrome 只允许 4 个默认快捷键，已用满）。页面读取依赖打开时的 `activeTab` 授权或「页内常驻功能」；切换标签页后无权限时提示重新授权。
> - 附图在侧边栏内压缩（长边 ≤ 1568px、≤ 2 MB），一次对话最多 3 张，服务端再校验格式与大小。
> - 安全加固：`POST /api/practice/cards` 现在总是新建卡片（忽略请求里的 `id`），令牌无法借此覆盖已有卡片；更新只走 `PUT /cards/{id}`（仅面板会话）。
> - 面板快照阅读器的字号 / 页宽初始取阅读模块设置，调整只在本次打开内有效，不新增持久化偏好；「同页划线」与「AI 伴读」两个侧栏互斥打开。

### 7.3 阶段三：视频与播客深度伴学（B 站补齐、双语字幕、统一转写学习、时间戳截帧与可选 Whisper 转写）

1. **B 站支持与双通道字幕**：
   - 修改 [`internal/modules/rss/video.go`](../../internal/modules/rss/video.go)：支持 B 站 `BV` 与 `b23.tv` 解析、B 站元数据与开放 CC 字幕抓取、以及接收扩展直传的已登录字幕 `subtitles`；
   - 更新 [`VideoReader.tsx`](../../web/src/modules/rss/VideoReader.tsx)、[`VideoDock.tsx`](../../web/src/components/VideoDock.tsx) 与 [`CollectUI.tsx`](../../web/src/modules/collect/CollectUI.tsx)（B 站播放器时间戳跳转、收藏视频一键进入视频学习工作台）。
2. **扩展视频伴学与 `<canvas>` 截帧**：
   - 在 `extension/content.js` 与 `sidepanel.js` 激活「视频」标签页：页内提取 YouTube/B 站字幕轨道、侧边栏搜索字幕并点击联动网页 `<video>` 跳转播放、一键读取 `currentTime` + `<canvas>` 截取当前高清帧保存为时间点笔记。
3. **可选 Whisper / ASR 语音转写**：
   - 扩展 [`internal/store/ai_settings.go`](../../internal/store/ai_settings.go)、[`internal/syncer/adapters/preferences.go`](../../internal/syncer/adapters/preferences.go)、[`AISettingsForm.tsx`](../../web/src/modules/ai/AISettingsForm.tsx) 与 [`SyncSettingsPanel.tsx`](../../web/src/components/SyncSettingsPanel.tsx)；
   - 新增 `internal/ai/asr.go` 与 `POST /api/rss/articles/{id}/video/transcribe`，为无字幕视频提供手动触发转写能力。
4. **双语字幕（§3.7）**：
   - [`internal/store/cache.go`](../../internal/store/cache.go) 新增 `video_subtitle_translations`；新增 `internal/modules/rss/video_translate.go`（分批、下标对齐、可续译）；
   - `VideoReader.tsx` 增加 `原文 | 译文 | 双语` 切换、翻译按钮与按显示方式导出；`RSSSettings` 增加字幕显示偏好并接入 `rss` 同步适配器。
5. **统一转写学习入口（§3.8，播客 / 直链音频 / 收藏本地文件）**：
   - 新增 `POST /api/rss/media/study`，`video_inbox` 支持 `platform=audio`（`media_kind=audio`）；
   - `VideoReader.tsx` 支持原生 `<audio>/<video>` 播放源；阅读模块新增「转写学习」入口与播客「最近几集」挑选；rss 播客文章、收藏音视频条目新增「进入学习」。

> **第三批实现备注（2026-12-14）**：
> - **B 站**：`internal/modules/rss/video_bilibili.go`。`BV` 链接（含 `?p=N` 分 P）、`b23.tv` 短链（手动跟随最多 3 次跳转）；元数据走 `x/web-interface/view`，字幕走 `x/player/v2`（优先 AI 中文 / 中文），请求带 Referer 与 UA；服务端拿不到字幕时再试 `yt-dlp`。登录后才有的字幕由扩展在页面里读取后随「送入视频学习」或 `POST /api/rss/articles/{id}/video/subtitles` 直传。字幕统一经 `NormalizeSegments` 清洗（去标签、排序、补结束时间、上限 2 万段）。
> - **双语字幕**：`video_translate.go`，每批 40 段 / 4000 字，`{"i","text"}` 按下标对齐，缺失的下标下次「继续翻译」补齐；缓存表 `video_subtitle_translations`（`cache.db`）按原字幕哈希失效。显示方式 `subtitle_view` 与目标语言 `subtitle_target` 存在 `RSSSettings`，随 `rss` 模块同步。搜索同时匹配原文和译文；引用、收藏、制卡用当前显示方式的文字。翻译接口只对面板会话开放。
> - **语音转写**：`AISettings` 增加 `asr_base_url` / `asr_model` / `asr_api_key`（key 为空时沿用模型 key）；地址和模型随 `preferences` 同步，key 只在开启「同步凭据」时同步，对端没开时保留本机 key。`POST /api/rss/articles/{id}/video/transcribe` 只对面板会话开放、只在用户点击时运行：YouTube / B 站用 `yt-dlp` 下载 ≤ 25 MB 的音轨（不需要 ffmpeg），音频直链直接下载，收藏文件读本机副本（不在本机时提示先下载）。转写结果与平台字幕存同一缓存（`video_subtitles`，不同步）。
> - **统一转写学习入口**：`POST /api/rss/media/study` 接受 `url`（视频链接或音频直链，按扩展名或 `HEAD` 的 `Content-Type` 判断）、`article_id`（播客单集）、`collect_item_id`（收藏里的视频链接、音频链接、音视频文件）。音频条目 `video_id = audio:<sha1(链接)>`，收藏文件为 `collect:<条目 ID>`，都在 `video_inbox` 内，GUID 确定，两台设备离线添加同一音频会收敛为一条。令牌只能按 `url` 调用（处理函数用 `httpx.ViaToken` 拒绝其余两种）。阅读模块「视频搜索与添加 › 粘贴链接」改走该接口，可直接粘贴音频直链；播客文章工具栏、收藏详情新增「进入学习 / 进入视频学习」。`VideoReader` 对音频条目用全局音频播放器（点时间戳跳转，`playTrack` 新增 `startAt`），对收藏视频文件用原生 `<video>`。
> - **扩展「视频」标签页**（1.3.0）：新增 `extension/media.js`（只在侧边栏请求时读取）：主视频识别（正在播放优先，其次面积最大）、当前时间、`<canvas>` 截帧（webp，长边 ≤ 1280，跨域 / DRM 视频提示无法截取）、跳转、页面字幕（B 站带登录态调用页面同源 API；YouTube 尽力读取 `captionTracks`）。「记录时间点」存为收藏文字摘抄：`content` 带 `[mm:ss]`，`meta.video = { timestamp_s, url（带 t 参数）, platform, frame_sha256 }`，画面同时作为条目的 `file_sha256`，因此随收藏文件同步且不会被当作孤儿文件回收；收藏详情显示画面与「视频 mm:ss 处」链接。也可「追加今日笔记」。在 YouTube / B 站页和音频直链页显示「送入视频学习」（需要 `rss:subscribe`）。
> - **侧边栏字幕搜索**（扩展 1.3.1）：「视频」页打开时自动读取当前视频的页面字幕（B 站、YouTube 走页面接口；其他网页读 `<video>` 的 `<track>` 字幕轨），可搜索（不区分大小写、高亮命中），点一句即让网页播放器跳过去；播放时高亮当前句并跟随滚动（搜索中或手动滚动后 4 秒内不跟随）。「送入视频学习」复用已读取的字幕，不再重复请求。字幕只在侧边栏内存里，不落盘。
> - **「转写学习」入口与「最近几集」**：阅读模块顶部在视频按钮旁新增「转写学习」按钮（命令面板也有），打开「视频与转写学习」对话框的「播客单集」页：左侧列出已订阅且含音频单集的源与内置播客目录（可搜索，中文优先），右侧显示最近 15 集（日期、时长、是否已加入学习）。已订阅的单集按 `article_id` 加入；目录里未订阅的播客由 `GET /api/rss/media/episodes?url=` 临时抓取订阅、不保存，选中的那一集带上标题、播客名、封面、时长和单集页面按音频直链加入（`POST /api/rss/media/study` 新增可选 `author`、`image`、`duration_s`、`page`）。新接口 `GET /api/rss/media/podcasts`、`GET /api/rss/media/episodes` 只在面板会话中可用。顺带：订阅解析现在读取 `itunes:duration`，播客文章有了时长。
> - **同步**：这两项没有新增持久化数据。学习条目沿用 `video_inbox` 的确定性 GUID（已有双设备收敛测试）；时长是 rss 文章已有的同步字段，两端解析同一订阅得到相同值。
> - **未做**：`VideoDock` 未改动（B 站嵌入与跳转原本已支持）。

### 7.3.1 阶段四（最低优先级）：通用站点媒体解析

- `POST /api/rss/media/study` 对未识别 URL 调用 `yt-dlp --dump-single-json` 生成 `platform=web` 条目，字幕优先 `yt-dlp --write-subs --skip-download`，无字幕再走 ASR；
- TED、Vimeo 接入官方 embed 播放器，其余站点显示封面与外链；
- 仅在实际有学习需求的站点上做验收，不承诺所有站点可用。

> **实现备注（阶段四，2026-12-14）**
> - **识别**：`POST /api/rss/media/study` 依次尝试 YouTube / B 站链接、音频直链，最后交给 `yt-dlp --dump-single-json --no-playlist --flat-playlist --skip-download`（60 秒超时，输出上限 32 MB）。条目为 `platform=web`、`video_id = web:<小写 extractor_key>:<id>`，标题、作者、封面（仅 http(s)）、时长、页面地址（`webpage_url`）取自 yt-dlp；yt-dlp 把链接解析成 YouTube / B 站视频时改建对应平台条目。播放列表 / 合集、直播与预告直接拒绝；yt-dlp 不支持或未安装时返回 400 并说明原因，**不创建条目**（没有媒体 ID 就无法确定性去重，所以与 §8 表述「保留条目」不同：识别失败不留条目，识别成功后字幕失败才保留条目并提示）。
> - **唯一的站点特例**：`vimeo.com/<id>` 在新版 yt-dlp 里要求登录，失败时改试 `player.vimeo.com/video/<id>`（同一媒体 ID，条目相同）；回退也失败时报告原始原因。
> - **字幕与转写**：`web` 条目的字幕走已有的 `fetchYtDlpSubtitles`（语言偏好同阅读设置），无字幕时「语音转写」用 `ytDlpAudio` 取音频。扩展直传的页面字幕（含普通网页 `<track>` 字幕轨）照常保存。
> - **服务器模式**：yt-dlp 自己联网，HTTP 客户端的出站防护管不到它，因此识别、取字幕、取音频前都先解析主机地址，回环 / 内网 / 链路本地地址一律拒绝且不启动 yt-dlp（`checkPublicURL`）。
> - **播放器**（`WebMediaPlayer.tsx`）：Vimeo 用官方嵌入，点文稿时间通过 postMessage（`setCurrentTime` + `play`）跳转；TED 用 `embed.ted.com/talks/<slug>` 嵌入，播放器不支持跳转，点时间提示手动拖到对应位置；其他站点显示封面和「在原站打开」，点时间在新标签页打开带 `?t=` 的原页面。
> - **扩展 1.4.0**：任何有视频的网页都显示「送入视频学习」（YouTube / B 站之外由 Dashbord 所在电脑上的 yt-dlp 识别），带上侧边栏已读到的页面字幕。
> - **同步**：沿用 `video_inbox` 确定性 GUID，新增 `TestRSSSync_WebMediaConverges`（双设备离线添加同一 `web` 媒体 → 一条，二次同步 0 字节）。没有新增持久化字段。
> - **真实站点验收（本机 yt-dlp 2026.12.06）**：TED 识别为 `TedTalk`、带字幕；`vimeo.com/<id>` 需登录，`player.vimeo.com` 可匿名识别（即上面的回退）。TED 字幕下载受本机网络影响（遇到过 SSL 中断），失败时界面显示原因，可改用语音转写。抖音、TikTok、X 未在真实站点验收（多数需要 cookies），不承诺可用。

### 7.4 验证与回归测试清单

1. **自动化单元测试与双设备同步测试**：
   ```bash
   go test ./extension/... ./internal/store/... ./internal/core/... ./internal/ai/...
   go test ./internal/modules/collect/... ./internal/modules/notes/... ./internal/modules/rss/...
   go test ./internal/syncer/adapters/...
   cd web && npm run build
   ```
   必须覆盖的断言：
   - `extension.WriteZip` 打包输出包含根目录与 `extractors/`、`vendor/` 下全部文件且 `manifest.json` 合法；
   - 旧版仅含 `collect:write` 的令牌照常收藏，访问 `ai:companion` / `notes:append` 路由返回 `403`；
   - 同页多条划线（含带 `timestamp_s` 和 `frame_sha256` 的视频打点）按序生成读书笔记，且 `frame_sha256` 关联的 blob 不会被 GC 误删；
   - 双设备离线同日调用 `POST /api/notes/daily/append` 生成相同确定性 `note_id`，且 `NotesSettings` 新增字段同步后不覆盖本机 `ImageStore`，二次同步 **0 字节**；
   - `AISettings.ASRAPIKey` 在 `IncludeCredentials: false` 时不导出、远端合入不清空本机已有 Key，二次同步 **0 字节**；
   - B 站 `BV` 链接、`b23.tv` 短链与扩展直传字幕规范化合并及双端 `video_inbox` 确定性去重；
   - 播客直链音频与 `platform=web` 条目双端离线添加后合并为同一条目，二次同步 **0 字节**；
   - 字幕翻译：模型返回缺段 / 乱序 / 非法 JSON 时按下标对齐、缺失段保留原文且 `done=0`，续译只补缺失段；原字幕变化后 `source_hash` 失效重译；译文写入**不**触发 `RecordSyncChange`；
   - 令牌：仅含 `collect:write` 的旧令牌调用 `DELETE /api/collect/items/{id}` 成功、调用 `/api/rss/media/study` 返回 `403`；`/api/token/self` 返回 `scopes` 与 `extension_version`。
   > **核对结果（2026-12-14，阶段四完成后）**：上面的命令全部通过，`go test ./...` 50 个包通过。逐条核对时补了三处：
   > - `TestWriteZip` 改为检查 manifest 引用的页面和 `PAGE_SCRIPTS` 里的每个脚本都被打包（新增的 `media.js`、侧边栏文件以后漏打包会直接失败）。`vendor/` 目录不存在（Defuddle 未引入），不检查。
   > - **修了一个缺口**：扩展「视频」页记录的时间点存在 `meta.video`，「汇总划线为笔记」原先只认 `meta.highlight`，这些时间点不会按时间排在前面，也没有时间链接和画面。现在两种都认，`meta.video` 正文开头的 `[mm:ss]` 不再重复；测试覆盖排序、链接、画面和画面文件不被回收。
   > - 令牌测试补上：只有 `collect:write` 的旧令牌调用 `/api/rss/media/study` 返回 403，「最近几集」两个接口只限面板，`/api/token/self` 返回 `scopes` 与 `extension_version`。字幕翻译测试补上「写入译文不产生同步待推送记录」。
   > - 无头 Chrome 端到端三套：第三批 26/26、第三批补齐 17/17、阶段四 12/12。
   > - **未做**：下面的扩展手动验收（Chrome 与 Edge 真机、从旧版升级的权限提示、真实站点上的 `alwaysOn`）需要人工在浏览器里完成。
2. **扩展手动验收**（Chrome 与 Edge 各一遍）：
   - 从旧版扩展升级后，浏览器**不**提示新增权限、扩展未被停用；
   - 默认模式下：整页剪藏（4 个专用站点 + 普通文章）、选区划线、沉浸阅读、闪记、挑图均可用，重复点击不重复注入；
   - 开启 `alwaysOn` 后：权限弹窗出现，重访页面自动回显高亮，三连击生效，输入框 / CodeMirror / ProseMirror 内不误触；关闭后 content script 已注销；`disabledHosts` 生效；
   - options 中缺 scope 的功能正确置灰并提示重新签发；服务端版本更高时 popup 提示更新。

---

## 8. 风险与边界对策

| 风险场景 | 应对策略 |
|---|---|
| **X / 微信 / 知乎前端改版导致专用提取器失效** | 每个站点提取器均做严格的非空字数阈值校验（正文纯文本 `< 20` 字且无有效媒体时视为提取未命中），自动无感降级回原有的整页 `outerHTML` + 服务端 `go-readability` 提取，绝不阻塞保存 |
| **三连击快捷键在网页应用（如 Figma / 在线 IDE / 游戏）误触** | 严格过滤所有可编辑元素与修饰键；扩展弹窗与设置页提供「在此网站停用页内快捷键（`disabledHosts`）」一键开关及全局总开关 |
| **重访动态 SPA 网页时 DOM 延迟渲染导致划线回显失败** | 初次 `DOMContentLoaded` 未匹配完的锚点，使用带节流与最大 8 秒超时的轻量 `MutationObserver` 重试一次，超时即停止监听，避免常驻损耗页面性能 |
| **防盗链图片跨域或视频画面受 DRM 保护无法 `<canvas>` 截帧** | 图片抓取采用「页面 `fetch` → 扩展后台特权 `fetch` → 服务端带 `Referer` 下载」三级回退；视频截帧捕获 `SecurityError` 时自动降级为仅记录精确时间戳跳转链接与文字笔记并友好提示 |
| **新增 `<all_urls>` 权限导致老用户升级后扩展被停用 / 安装提示吓人** | 常驻能力改为 `optional_host_permissions` + 用户主动开启（§5.4），默认 manifest 不新增 host 权限 |
| **Defuddle 预打包产物体积大或上游更新频繁** | 作为可选内核：体积不可接受则不引入；引入后锁定版本，只在提取效果明显变差时手动升级 |
| **字幕翻译成本失控（长视频数千段）** | 手动触发、分批流式、可中途停止并续译；结果按 `source_hash` 缓存，同一视频不重复付费 |
| **`yt-dlp` 对通用站点解析失败或被站点封禁** | 通用站点列为最低优先级，失败时保留条目并提示原因，不自动重试；不承诺站点覆盖；Server 模式下 URL 先过 `PublicOnly` 校验 |
| **无字幕长视频语音转写音频超 25MB 接口上限** | 优先选择低码率纯音频流（`ba[abr<=64]`，1 小时演讲约 20~25MB）；若仍超出上限，明确提示文件体积超限或引导配置支持大文件的本地 `faster-whisper-server` 端点，不做阻塞主线程的重型重编码 |
