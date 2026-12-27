# 收藏（collect）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`collect` · **分组**：`knowledge` · **同步模块**：`collect`（默认开启，含 Blob 通道）
- **描述**：链接、摘抄、视频、音频与文件收藏

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `collect.quick_save.v1` | 完整写入收藏与网页快照 | `write` | `public` | 支持链接/摘录/订阅文章幂等收藏、网页正文快照提取与图片本地化、格式化摘抄转 Markdown 及元数据补全 |
| `collect.lookup_sources.v1` | 查询收藏夹去重与已收藏状态 | `read` | `public` | 按跨模块确定性来源键、本地订阅文章 ID 或标准化 URL 批量查询已收藏条目 ID |
| `collect.get_card.v1` | 读取收藏条目渲染卡片 | `read` | `public` | 按收藏 ID 返回标题、链接、备注与摘要供笔记静态发布或跨模块引用使用 |
| `collect.search.v1` | 检索与筛选收藏夹条目 | `read` | `public` | 支持按关键词与语法（tag: / kind: / site: / source:）、置顶、归档、类型及标签分页查询收藏条目 |
| `collect.local_file.v1` | 定位本机已缓存收藏媒体文件 | `read` | `compiled_only` | 供阅读、书架与素材中心按 SHA-256 寻址本机收藏音视频或文档文件（仅限编译期模块） |
| `collect.rss_sources.v1` | 列出收藏的阅读文章来源（内部） | `read` | `compiled_only` | 供阅读清理过期文章时保留已收藏的文章：返回未删除收藏的 rss:<文章 ID> 来源 |
| `collect.get_item.v1` | 读取单条收藏元信息（内部） | `read` | `compiled_only` | 供编译期同进程模块（阅读学媒体、书架与素材中心转存）按 ID 读取收藏的标题、链接、来源、元数据与文件信息（不含正文与快照） |

### 前端能力（Frontend Capabilities）
| 能力 ID | 标题 | 说明 |
| --- | --- | --- |
| `collect.open_item.v1` | 打开指定收藏条目 | 跳转到收藏模块并定位到目标条目 |
| `collect.lookup_rss.v1` | 批量查询阅读文章收藏状态 | 返回已收藏阅读文章 ID 到收藏条目 ID 的映射 |
| `collect.toggle_rss_article.v1` | 收藏或打开阅读文章 | 未收藏时收藏该阅读文章，已收藏时直接打开对应条目 |
| `collect.save_excerpt.v1` | 保存摘抄到收藏 | 将文章或外部选中文本保存为带出处的收藏摘抄 |

### 开放前端插槽（Slots）
| 插槽 ID | 类型 | 标题 | 说明 |
| --- | --- | --- | --- |
| `collect.item.actions` | `action` | 收藏条目详情动作槽 | 在收藏详情与批量菜单中注入跨模块或自定义插件动作 |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `notes.create.v1` | `notes` | `backend` | 是 | 无法直接将收藏条目保存为新笔记 |
| `notes.meta.v1` | `notes` | `backend` | 是 | 收藏条目不展示反向引用它的笔记标题 |
| `notes.scan_content.v1` | `notes` | `backend` | 是 | 无法重建收藏在笔记中的内嵌引用索引 |
| `rss.article_ref.v1` | `rss` | `backend` | 是 | 无法从阅读文章直接生成带出处的收藏条目 |
| `rss.find_article.v1` | `rss` | `backend` | 是 | 无法从收藏条目跳回对应的本机阅读文章 |
| `rss.starred_articles.v1` | `rss` | `backend` | 是 | 禁用一键迁入阅读星标文章 |
| `rss.clear_later.v1` | `rss` | `backend` | 是 | 收藏稍后读文章后不自动移出稍后读 |
| `rss.extract_page.v1` | `rss` | `backend` | 是 | 无法抓取网页并生成可读正文快照 |
| `rss.extract_html.v1` | `rss` | `backend` | 是 | 浏览器扩展提交的网页 HTML 不做可读性提取 |
| `rss.html_to_markdown.v1` | `rss` | `backend` | 是 | HTML 摘抄降级为纯文本保存 |
| `rss.sanitize_html.v1` | `rss` | `backend` | 是 | 无法净化扩展提取的 HTML 片段 |
| `rss.http_client.v1` | `rss` | `backend` | 是 | 链接元数据与快照图片抓取直连，不复用阅读代理分流 |
| `notes.pick_and_append.v1` | `notes` | `frontend` | 是 | 隐藏快照阅读器「引用到笔记」入口 |
| `rss.open_article.v1` | `rss` | `frontend` | 是 | 无法从收藏直接跳转回阅读文章 |
| `rss.study_collect_item.v1` | `rss` | `frontend` | 是 | 隐藏视频/音频收藏的「精读」入口 |
| `rss.open_collect_book.v1` | `rss` | `frontend` | 是 | 隐藏电子书收藏的「在书架打开」入口 |
| `rss.reader_prefs.v1` | `rss` | `frontend` | 是 | 快照阅读器使用默认排版字号与宽度 |
| `assets.save_from_collect.v1` | `assets` | `frontend` | 是 | 隐藏「转存到素材中心」入口 |
| `practice.generate_cards.v1` | `practice` | `frontend` | 是 | 隐藏从收藏摘录生成学习记忆卡片入口 |

### 订阅的事件（Subscribes）
- `notes.purged`
- `notes.refs_changed`

### 挂载的前端槽位贡献（Contributes）
| 目标插槽 | 贡献 ID | 类型 | 标题 |
| --- | --- | --- | --- |
| `rss.reader.actions` | `collect.rss-button` | `panel` | 收藏 |
| `rss.article.marks` | `collect.rss-mark` | `panel` | 已收藏 |
| `rss.collected.list` | `collect.rss-list` | `panel` | 收藏 |
| `notes.content.block` | `collect.note-block` | `block` | 收藏引用卡片 |
| `notes.editor.slash` | `collect.embed` | `slash-command` | 收藏 |
| `notes.editor.selection` | `collect.excerpt` | `action` | 收藏为摘抄 |
| `hot.item.actions` | `collect.hot-item` | `action` | 收藏 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `ai` | AI 服务 | 是 | 关闭收藏条目 AI 摘要、自动标签与多条综合整理 |
| `service` | `blob_channel` | 加密同步文件通道 | 是 | 仅在本地保存收藏文件与图片快照，不进行多端加密文件同步 |
| `capability` | `net.private` | 内网地址访问 | 是 | 抓取链接元数据与网页快照时拦截内网地址以防 SSRF |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/collect/*`（共 49 条）
- **首页块（HomeBlocks）**：`collect`, `collect-review`
- **主库数据表**：`collect_blobs`, `collect_item_tags`, `collect_items`, `collect_link_checks`, `collect_note_links`, `collect_snapshot_refs`, `collect_snapshot_text`, `collect_snapshots`, `collect_tags`
- **缓存库数据表**：`collect_ai_cache`
<!-- END GENERATED:MODULE_MANIFEST -->
