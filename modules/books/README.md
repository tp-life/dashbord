# 书架（books）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`books` · **分组**：`knowledge` · **同步模块**：`books`（默认开启，含 Blob 通道）
- **描述**：本地 EPUB/PDF 电子书阅读、多端进度与划线笔记

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `books.list.v1` | 查询书架书籍与阅读时长 | `read` | `public` | 按阅读状态、关键词或标签检索书架电子书元数据、本机/云端文件状态与累计阅读秒数（隐藏本机绝对路径） |
| `books.export_annotations.v1` | 导出书籍划线与批注 Markdown | `read` | `public` | 按书籍 ID 与可选高亮颜色过滤，导出按章节聚合的完整读书笔记 Markdown |
| `books.highlights.v1` | 列出书架划线 | `read` | `public` | 按颜色或关键词（划线原文、批注、书名）列出书中的划线，最新在前，供阅读的划线回顾使用 |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `notes.create.v1` | `notes` | `backend` | 是 | 禁用将读书划线与批注一键导出为新笔记 |
| `collect.get_item.v1` | `collect` | `backend` | 是 | 无法从收藏条目直接导入电子书 |
| `collect.local_file.v1` | `collect` | `backend` | 是 | 无法读取收藏中缓存的本地电子书文件 |
| `rss.get_chat.v1` | `rss` | `backend` | 是 | 无法读取保存的书籍 AI 伴读对话历史 |
| `rss.save_chat.v1` | `rss` | `backend` | 是 | 无法保存书籍 AI 伴读对话历史 |
| `rss.http_client.v1` | `rss` | `backend` | 是 | 通过 URL 导入电子书时直连，不复用阅读代理分流 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `ai` | AI 服务 | 是 | 关闭书籍 AI 伴读对话与章节摘要功能 |
| `service` | `blob_channel` | 加密同步文件通道 | 是 | 仅在本地保存电子书文件，不进行多端加密书库同步 |
| `capability` | `net.private` | 内网地址访问 | 是 | 通过 URL 导入电子书时拦截内网地址以防 SSRF |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/books/*`（共 26 条）
- **首页块（HomeBlocks）**：`books-reading`
- **主库数据表**：`book_annotations`, `book_files`, `book_progress`, `book_reading_days`, `books`
- **缓存库数据表**：无
<!-- END GENERATED:MODULE_MANIFEST -->
