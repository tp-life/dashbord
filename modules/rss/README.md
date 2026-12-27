# 阅读（rss）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`rss` · **分组**：`knowledge` · **同步模块**：`rss`（默认开启）
- **描述**：RSS 订阅、乔木精选、视频/播客精读、伴读与划线高亮

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `rss.extract_page.v1` | 抓取网页并提取可读正文 | `read` | `public` | 通过代理感知的阅读器抓取网页并净化提取主文章 HTML（供收藏快照与热点全文摘要复用） |
| `rss.extract_html.v1` | 从原始 HTML 提取可读正文 | `read` | `public` | 对浏览器扩展捕获的页面 HTML 运行可读性提取与安全净化 |
| `rss.html_to_markdown.v1` | 净化 HTML 并转换为 Markdown | `read` | `public` | 补全相对链接、清洗危险标签并将 HTML 片段转换为干净的 Markdown |
| `rss.sanitize_html.v1` | 安全净化 HTML 阅读片段 | `read` | `public` | 清洗 HTML 中的脚本与不安全属性并标准化图片懒加载地址 |
| `rss.article_markdown.v1` | 导出阅读文章完整 Markdown | `read` | `public` | 按文章 ID 与指定版本（原文/译文/改写或视频 AI 章节摘要）导出带来源链接头的完整高质量 Markdown |
| `rss.list_articles.v1` | 查询订阅源与文章列表 | `read` | `public` | 按订阅源、分组、视图（unread / starred / later / all）或搜索词分页读取文章摘要，可选附带订阅源目录 |
| `rss.http_client.v1` | 获取代理路由感知的 HTTP 客户端 | `read` | `compiled_only` | 供编译期模块（收藏、书架）复用阅读器的域名分流与 proxyd 代理客户端 |
| `rss.article_ref.v1` | 读取阅读文章收藏信息（内部） | `read` | `compiled_only` | 供收藏按文章 ID 读取标题、来源订阅、跨设备自然 ID 与正文，用于收藏文章或摘抄 |
| `rss.find_article.v1` | 按跨设备自然 ID 查找本机文章（内部） | `read` | `compiled_only` | 供收藏把「阅读」来源的收藏条目定位回本机文章 |
| `rss.starred_articles.v1` | 列出阅读星标文章（内部） | `read` | `compiled_only` | 供收藏一次性把阅读星标文章及其星标快照迁入收藏 |
| `rss.clear_later.v1` | 移出稍后读（内部） | `write` | `compiled_only` | 收藏「稍后读」文章后把它移出阅读的稍后读列表 |
| `rss.get_chat.v1` | 读取伴读对话 | `read` | `compiled_only` | 按主题读取本机保存的 AI 伴读对话（书架、文章共用，仅本机） |
| `rss.save_chat.v1` | 保存伴读对话 | `write` | `compiled_only` | 按主题覆盖本机保存的 AI 伴读对话，空对话即删除（仅本机，不同步） |

### 前端能力（Frontend Capabilities）
| 能力 ID | 标题 | 说明 |
| --- | --- | --- |
| `rss.open_article.v1` | 打开指定文章 | 在阅读模块中打开指定 ID 的文章 |
| `rss.study_collect_item.v1` | 精读收藏视频 | 将收藏条目转为阅读视频精读任务并返回文章 ID |
| `rss.open_collect_book.v1` | 打开收藏电子书 | 从收藏条目打开或导入本地书架电子书 |
| `rss.reader_prefs.v1` | 读取阅读排版偏好 | 返回阅读器字号与版面宽度设置供其他阅读视图复用 |

### 开放前端插槽（Slots）
| 插槽 ID | 类型 | 标题 | 说明 |
| --- | --- | --- | --- |
| `rss.reader.actions` | `panel` | 阅读器按钮 | 文章 / 视频阅读器工具栏里由其他模块提供的按钮（如收藏） |
| `rss.article.marks` | `panel` | 文章标记 | 文章列表每篇文章后的小标记（如已收藏） |
| `rss.collected.list` | `panel` | 收藏列表 | 阅读 › 收藏视图的列表栏；没有提供方时列出加星文章 |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `notes.create.v1` | `notes` | `backend` | 是 | 文章无法直接一键导出为新笔记 |
| `collect.get_item.v1` | `collect` | `backend` | 是 | 无法从收藏条目直接打开精读视频 |
| `collect.local_file.v1` | `collect` | `backend` | 是 | 无法直接读取收藏中的本地音视频文件 |
| `collect.rss_sources.v1` | `collect` | `backend` | 是 | 自动清理旧文章时不豁免已收藏来源 |
| `books.highlights.v1` | `books` | `backend` | 是 | 划线汇总视图不合并本地书籍划线 |
| `notes.pick_and_append.v1` | `notes` | `frontend` | 是 | 隐藏「引用到笔记」与伴读摘录写入入口 |
| `notes.open.v1` | `notes` | `frontend` | 是 | 隐藏跳转到已关联笔记的入口 |
| `collect.open_item.v1` | `collect` | `frontend` | 是 | 无法从阅读跳转打开对应收藏条目 |
| `collect.toggle_rss_article.v1` | `collect` | `frontend` | 是 | 隐藏文章收藏切换按钮 |
| `collect.save_excerpt.v1` | `collect` | `frontend` | 是 | 隐藏划线摘抄保存到收藏入口 |
| `collect.lookup_rss.v1` | `collect` | `frontend` | 是 | 文章列表不显示已收藏状态标记 |
| `practice.generate_cards.v1` | `practice` | `frontend` | 是 | 隐藏从文章/划线生成学习记忆卡片入口 |

### 挂载的前端槽位贡献（Contributes）
| 目标插槽 | 贡献 ID | 类型 | 标题 |
| --- | --- | --- | --- |
| `notes.editor.slash` | `rss.article-ref` | `slash-command` | 引用文章 |
| `notes.editor.slash` | `rss.ai-summary` | `slash-command` | AI 摘要 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `ai` | AI 服务 | 是 | 关闭文章摘要、双语翻译、精读伴读与 AI 章节分析 |
| `service` | `ai.asr` | 语音转写（ASR） | 是 | 关闭视频与播客本地音频转写字幕功能 |
| `service` | `tokens` | API Token 验权 | 是 | 外部入站推送接口不校验作用域 API Token |
| `service` | `proxy` | 出站代理路由 | 是 | 订阅抓取与全文提取直连，不经代理分流 |
| `capability` | `net.private` | 内网地址访问 | 是 | 抓取订阅源与网页正文时拦截内网地址以防 SSRF |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/inbound/*`, `/api/rss/*`（共 57 条）
- **首页块（HomeBlocks）**：`rss`, `highlights-review`
- **主库数据表**：`rss_annotations`, `rss_articles`, `rss_chats`, `rss_feeds`, `rss_push_bodies`, `rss_rules`, `rss_starred_snapshots`
- **缓存库数据表**：`rss_article_ai`, `rss_article_bodies`, `rss_article_fts_ids`, `rss_digests`, `rss_video_ai_summaries`, `rss_video_subtitle_translations`, `rss_video_subtitles`
<!-- END GENERATED:MODULE_MANIFEST -->
