# RSS 阅读器（阅读）

> 状态：已完成（4 步均已提交）· 2026-11-30 · 参考 [joeseesun/qiaomu-rss-dsh](https://github.com/joeseesun/qiaomu-rss-dsh)（只参考功能与内容来源，代码自行用 Go / React 实现，不拷贝其 GPL 代码）

## 1. 目标

1. **阅读**模块：三栏布局（订阅 / 文章列表 / 正文），后台定时抓取，未读、收藏、搜索。
2. **内容来源**：个人订阅（RSS 2.0 / RSS 1.0 / Atom，OPML 导入导出）、发现目录（内置中文独立博客清单）、乔木精选（`rss.qiaomu.ai` 公开接口，含现成译文 / 乔木改写）。
3. **全文**：订阅源只给摘要时，抓原网页提取正文（Readability），可按订阅源开关。
4. **AI**：新增通用模型配置（Anthropic / OpenAI 兼容接口）。阅读页右侧伴读对话（带文章上下文）、选段翻译 / 解释 / 概括、生成全文译文。
5. **笔记联动**：选段引用到笔记、整篇存为笔记、笔记编辑器 `/引用文章`（以及 `/AI 摘要`）。
6. **首页小组件**：未读数 + 最新文章。

不做：播客转写、链接收录实验室（依赖乔木私有服务）、新文章推送到通知中心。

## 2. 数据（SQLite，`dashbord.db`）

```sql
rss_feeds(id, kind /* rss|qiaomu */, url /* feed URL；qiaomu 为 source id */, title, site_url, folder,
          full_text /* auto|always|never */, etag, last_modified,
          last_fetched_at, last_error, error_count, sort_order, created_at)
rss_articles(id, feed_id, guid, url, title, title_zh, author, published_at, image, audio,
             summary, content /* 清洗后的 HTML */, full_content /* 抓取的全文，可空 */, full_error,
             read, starred, created_at,
             UNIQUE(feed_id, guid))
rss_article_ai(article_id, kind /* translation|summary */, content, model, created_at,
               PRIMARY KEY(article_id, kind))
-- app_settings: key "ai"（加密，含 API Key）、key "rss"（刷新间隔、保留天数、阅读外观）
```

- 删除订阅时删除其文章（收藏的也删，确认框里写明数量）。
- 保留策略：已读且未收藏、超过 `retention_days`（默认 30 天）的文章每天清理；每个订阅最多保留 500 篇。
- FTS：先用 `LIKE` 搜标题 + 摘要；量大再上 FTS5。

## 3. 后端

### `internal/modules/rss`（模块 ID `rss`，标题「阅读」）

| 接口 | 说明 |
|---|---|
| `GET /api/rss/feeds` | 订阅列表（含未读数、错误状态） |
| `POST /api/rss/feeds` `{url, folder?}` | 订阅；网页地址会自动发现 `<link rel=alternate>`；随即抓一次 |
| `PUT·DELETE /api/rss/feeds/{id}` | 改标题 / 分组 / 全文策略；取消订阅 |
| `POST /api/rss/refresh` `{feed_id?}` | 立即刷新全部或单个 |
| `GET /api/rss/articles?feed=&folder=&view=unread\|starred\|all&q=&before=` | 列表（不含正文），按时间倒序游标分页 |
| `GET /api/rss/articles/{id}` | 正文；`full_text=auto` 且正文过短时按需抓全文并缓存 |
| `PUT /api/rss/articles/{id}` `{read?, starred?}` / `POST /api/rss/mark-read` `{feed?, folder?, before}` | 已读 / 收藏 / 全部标为已读 |
| `GET /api/rss/articles/{id}/versions/{original\|translation\|rewrite}` | 乔木文章取现成译文 / 改写；其他文章的 translation 走 AI 缓存 |
| `POST /api/rss/articles/{id}/to-note` `{parent_id?}` | 整篇转 Markdown 存为新笔记（附原文链接） |
| `GET /api/rss/discover?q=&tag=` / `GET /api/rss/qiaomu/sources` | 发现目录 / 乔木精选频道 |
| `POST /api/rss/opml`（导入） / `GET /api/rss/opml`（导出） | OPML |

- 抓取：每 30 分钟（可配）一轮，并发 4，单个超时 20s，带 ETag / Last-Modified；连续失败指数退避（最长 6 小时）。启动 1 分钟后跑第一轮。
- 解析：`gofeed`；HTML 清洗：`bluemonday`（UGC 策略，相对链接转绝对、图片 `loading=lazy`、`referrerpolicy=no-referrer`）；全文：`go-readability`；HTML→Markdown：`html-to-markdown/v2`。
- 乔木：`kind=qiaomu` 的订阅走 `/api/sources/{id}/entries`；正文 `/api/entry/{id}`；译文 `/api/entry/{id}/translation`、改写 `/api/entry/{id}/rewrite`，404 视为没有该版本。
- 发现目录：`chinese-independent-blogs`（MIT，1342 个）用 `go:embed` 打包，保留许可证文件。
- 事件：`rss.changed`（刷新完成、订阅变化），前端据此刷新列表与首页小组件。
- `Summary`：首页卡片 / 小组件——未读数、订阅数、出错订阅数。

### `internal/ai`（通用，模块 ID `ai`，System 类）

| 接口 | 说明 |
|---|---|
| `GET·PUT /api/ai/settings` | `{provider: anthropic\|openai, base_url, model, api_key}`；Key 加密存储、不回传（只回 `has_key`） |
| `POST /api/ai/test` | 发一条短消息测试连通 |
| `POST /api/rss/articles/{id}/chat` | SSE 流式伴读：`{messages, selection?}`；文章转 Markdown 放进 system（上限 20 万字） |
| `POST /api/rss/articles/{id}/generate/{translation\|summary}` | SSE 流式生成全文译文 / 摘要，完成后存 `rss_article_ai`（`?force=1` 重新生成） |

- 选段的「翻译 / 解释」由前端作为预设问题发到 chat，整篇作为参考。
- Claude 走官方 Go SDK（Beta Messages 流式），官方地址下默认开启服务端 fallback（拒答时由备用模型接手）；自定义中转地址不开。
- 设置里还有「思考力度」（low / medium / high）。
- 对话不落库（关闭面板即清空），后续需要再加历史。
- 默认模型：Anthropic `claude-opus-5-5`；OpenAI 兼容接口由用户填 base_url 与模型名（可接 DeepSeek、通义等）。

## 4. 前端（`web/src/modules/rss`）

```
┌────────────┬──────────────────┬─────────────────────────────┬──────────┐
│ 全部 / 未读 │ 搜索 · 筛选       │ 标题 · 来源 · 时间            │ AI 伴读   │
│ 收藏        │ ─────────────── │ [原文|译文|改写] ☆ ↗ 存笔记 ✨ │（可开关、 │
│ ▸ 乔木精选  │ 文章行：标题      │                             │ 可拖宽）  │
│ ▸ 技术      │  来源 · 摘要 · 时间│ 正文（笔记主题排版）          │          │
│ ▸ 未分组    │ …               │ 选中文字 → 浮条：引用到笔记 /  │          │
│ + 订阅 发现 │                  │   翻译 / 解释 / 问 AI         │          │
└────────────┴──────────────────┴─────────────────────────────┴──────────┘
```

- 第一栏 220px、第二栏 340px，可折叠；窄屏退化为单栏逐级进入。
- 已读规则：打开即已读；列表「全部标为已读」；`m` 切换已读。
- 快捷键：`j/k` 上下篇、`s` 收藏、`o` 打开原文、`r` 刷新、`a` 打开 AI、`/` 搜索。
- 正文复用笔记的排版主题；带音频附件的文章显示 `<audio>` 播放条。
- 订阅管理弹窗：添加地址、发现（标签筛选 + 搜索 + 一键订阅）、乔木精选频道、OPML、每个订阅的分组 / 全文策略 / 错误信息。
- AI 设置放在「阅读 → 设置」，同时在笔记设置里给入口（同一份配置）。

### 笔记联动

- **引用到笔记**：选段浮条 → 弹出笔记选择（搜索 + 「新建笔记」），追加为 `> 引用` + `— [标题](链接)`。后端新增 `POST /api/notes/{id}/append {markdown}`（加密笔记需已解锁）。
- **存为笔记**：`POST /api/rss/articles/{id}/to-note {version, parent_id?}`，按当前阅读版本转 Markdown（没有该版本时退回原文）。另有 `GET /api/rss/articles/{id}/markdown`。
- **编辑器 `/引用文章`**：弹出文章搜索框，选择插入方式：引用卡片（标题链接 + 摘要）/ 全文。
- **编辑器 `/AI 摘要`**：选文章 → 流式生成摘要插入（未配置 AI 时提示去设置）。

### 首页小组件

`WIDGET_MODULES` 加入 `rss`：标题栏显示未读数，列出最新 8 篇未读（来源 · 时间），点击跳到阅读页对应文章。

## 5. 分步

1. store 表 + rss 模块（抓取、解析、清洗、全文、OPML、发现目录）+ 测试
2. 前端三栏阅读页 + 订阅管理 + 首页小组件
3. `internal/ai` + 设置 + 伴读面板 + 选段操作 + 全文译文
4. 笔记联动（append 接口、引用 / 存为笔记、斜杠命令）

## 6. 待定

- 播客推荐清单（73 个）已按用户决定打包进发现目录（来源仓库为 GPL-3.0，只用了订阅地址数据）。
- 后续可做：伴读对话落库、AI 回答一键存笔记、伴读面板可拖宽。
