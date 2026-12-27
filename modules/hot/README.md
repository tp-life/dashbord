# 热点（hot）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`hot` · **分组**：`-` · **同步模块**：`hot`（默认关闭）
- **描述**：多平台热榜、趋势与 AI 解读

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `hot.clusters.v1` | 查询多平台热点聚合榜 | `read` | `public` | 按分类（tech / general）、上升趋势、关键词命中或未读状态读取跨平台热点聚类列表 |
| `hot.to_note.v1` | 将热点话题存为结构化笔记 | `write` | `public` | 按聚类 ID（自动补全已缓存的 AI 解读与社区讨论总结）或显式字段保存为结构化 Markdown 笔记 |

### 开放前端插槽（Slots）
| 插槽 ID | 类型 | 标题 | 说明 |
| --- | --- | --- | --- |
| `hot.item.actions` | `action` | 热点详情动作 | 热点详情底部由其他模块提供的操作（收藏、生成卡片等） |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `notes.create.v1` | `notes` | `backend` | 是 | 禁用将热点话题及 AI 解读一键存为笔记 |
| `schedule.create_todo.v1` | `schedule` | `backend` | 是 | 禁用将热点话题加入日程稍后读待办 |
| `rss.extract_page.v1` | `rss` | `backend` | 是 | AI 解读不抓取热点链接网页正文，仅基于标题与摘要分析 |
| `rss.html_to_markdown.v1` | `rss` | `backend` | 是 | 无法将抓取的热点正文转换为 Markdown 供 AI 阅读 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `ai` | AI 服务 | 是 | 关闭热点「为什么火」与社区讨论 AI 总结 |
| `service` | `proxy` | 出站代理路由 | 是 | 海外热榜源（如 HN / Reddit）直连抓取，不经代理分流 |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/hot/*`（共 24 条）
- **首页块（HomeBlocks）**：`hot-rising`
- **主库数据表**：`hot_keywords`, `hot_sources`
- **缓存库数据表**：`hot_ai`, `hot_clusters`, `hot_items`, `hot_merges`, `hot_samples`, `hot_seen`, `hot_source_state`
<!-- END GENERATED:MODULE_MANIFEST -->
