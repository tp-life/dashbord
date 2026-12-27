# 行情（market）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`market` · **分组**：`-` · **同步模块**：`market`（默认开启）
- **描述**：A 股、港股、美股与加密货币行情

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `market.note_snapshot.v1` | 获取标的实时报价与趋势快照 | `read` | `public` | 按市场代码与周期返回最新价格、涨跌幅与分时/K 线序列（供笔记嵌入卡片与分析扩展使用） |
| `market.watchlist.v1` | 读取自选标的观察列表 | `read` | `public` | 按市场板块（cn / hk / us / crypto 或全部）返回用户自选标的代码与排序列表 |

### 发出的事件（Emits）
| 事件类型 | 标题 | 说明 |
| --- | --- | --- |
| `market.alert` | 行情价格提醒触发 | 监控标的触发价格上下限或涨跌幅提醒时发出 |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `notes.create.v1` | `notes` | `backend` | 是 | 禁用在行情详情中新建关联笔记 |
| `notes.append.v1` | `notes` | `backend` | 是 | 禁用向关联笔记追加行情记录 |
| `notes.search.v1` | `notes` | `backend` | 是 | 禁用按关键词搜索可关联的笔记 |
| `notes.meta.v1` | `notes` | `backend` | 是 | 标的详情不显示已关联笔记的标题 |
| `rss.list_articles.v1` | `rss` | `backend` | 是 | 标的资讯页不聚合阅读模块的相关文章 |
| `notes.open.v1` | `notes` | `frontend` | 是 | 点击已关联笔记无法跳转打开对应笔记 |

### 后端扩展点贡献（Contributes Extensions）
| 目标扩展点 | 是否可选 | 说明 |
| --- | --- | --- |
| `schedule.calendar_items.v1` | 是 | 向日程日历贡献自选 A 股除权除息、财报等公司事件 |

### 挂载的前端槽位贡献（Contributes）
| 目标插槽 | 贡献 ID | 类型 | 标题 |
| --- | --- | --- | --- |
| `notes.content.block` | `market.note-block` | `block` | 行情卡片 |
| `notes.editor.slash` | `market.embed` | `slash-command` | 行情走势 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `ai` | AI 服务 | 是 | 关闭标的 AI 解读功能 |
| `service` | `proxy` | 出站代理路由 | 是 | 加密货币交易所请求直连，不经代理分流 |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/market/*`（共 26 条）
- **首页块（HomeBlocks）**：`market-cn`, `market-crypto`, `market-hk`, `market-us`
- **主库数据表**：`market_alerts`, `market_note_links`, `market_watchlist`
- **缓存库数据表**：`market_ai_cache`
<!-- END GENERATED:MODULE_MANIFEST -->
