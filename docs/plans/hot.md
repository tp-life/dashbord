# 热点雷达 · 设计方案

> 状态：✅ 已完成（2026-12-07）。原讨论稿 2026-12-04。前置：[功能模块开关](module-switch.md)。
> 模块 ID `hot`，侧栏名「热点」，分组「信息」，默认停用。

## 1. 目标

在一个地方快速扫完技术圈和综合热点，并且比「看热榜」多回答三个问题：
**哪些在上升？哪些是多平台都在讨论的？它为什么火？**

## 2. 已确认的决策

| 问题 | 决策 |
|---|---|
| 取数方式 | Go 内置抓取为主；可选填一个自部署的 DailyHotApi 地址作为补充 |
| 知乎、微博 | 包含 |
| 关键词命中 | **只高亮**，不发通知 |
| 形态 | 内置模块（需要 7×24 后台采样、7 天时间序列，插件无法满足） |

## 3. 数据源

| 分组 | 源 ID | 名称 | 接口（实施时逐个验证） | 默认间隔 | 默认启用 |
|---|---|---|---|---|---|
| 技术 · 国际 | `hackernews` | Hacker News | 官方 Firebase API：`topstories.json` + `item/{id}.json` | 10 分钟 | ✅ |
| | `lobsters` | Lobsters | `lobste.rs/hottest.json` | 15 分钟 | ✅ |
| | `github` | GitHub Trending | 复用 `internal/workspace/trending.go` 的解析器 | 60 分钟 | ✅ |
| | `reddit:<sub>` | Reddit | `reddit.com/r/<sub>/hot.json`，失败退回 `.rss` | 15 分钟 | ✅（programming、ExperiencedDevs、systemdesign） |
| 技术 · 国内 | `v2ex` | V2EX 热门 | `v2ex.com/api/topics/hot.json` | 15 分钟 | ✅ |
| | `juejin` | 掘金热榜 | 掘金文章排行接口 | 15 分钟 | ✅ |
| | `sspai` | 少数派 | RSS | 30 分钟 | ✅ |
| 综合 | `zhihu` | 知乎热榜 | 知乎热榜接口 | 10 分钟 | ✅ |
| | `weibo` | 微博热搜 | `weibo.com/ajax/side/hotSearch` | 10 分钟 | ✅ |
| | `bilibili` | B站热门 | `api.bilibili.com/x/web-interface/popular` | 15 分钟 | ✅ |
| | `36kr` | 36氪 | 36氪热榜接口 | 15 分钟 | ✅ |
| | `douyin` | 抖音热点 | 抖音热搜接口（可能需要 Cookie，最不稳定） | 15 分钟 | ❌ |
| 扩展 | `dailyhot:<route>` | DailyHotApi | `<base>/<route>`，通用格式 `{data:[{title,url,hot}]}` | 15 分钟 | 用户添加 |

### 3.1 抓取规则

- 每个源实现统一接口：

  ```go
  type Source interface {
      ID() string
      Fetch(ctx context.Context) ([]RawItem, error) // 按榜单顺序返回
  }
  type RawItem struct {
      Title, URL, Desc string
      Heat  float64        // 平台自己的热度值（分数、热度、播放量……）
      Extra map[string]any // 评论数、作者、HN item id、封面……
  }
  ```

- 国际源在 proxyd 已接入时走代理（复用行情的 `ProxyResolver` 做法）。
- 熔断：把行情的 `hostBreaker` 抽到 `internal/httpx` 共用，按源熔断；连续失败退避（最长 6 小时），界面上该源显示「暂时不可用 · 上次成功 N 分钟前」。
- 设置合理的 UA，单源低频（≥ 10 分钟）、并发 ≤ 4；只供个人使用。
- 知乎 / 微博 / 抖音如后续需要 Cookie：作为可选的源凭据，加密保存，受 `sync_credentials` 控制（v1 不做）。

## 4. 采样、趋势与排序

### 4.1 采样循环

- 与阅读模块相同的结构：每分钟一次 tick，挑出到期的源交给 4 个 worker；首次启动延迟 20 秒；可手动「立即刷新」。
- 每次抓取：更新条目（标题、热度、最近排名），并为本次在榜的条目各写一条采样。
- 清理：每小时删除 7 天前的采样，以及 7 天未在榜的条目。

### 4.2 趋势指标

| 指标 | 计算 |
|---|---|
| 源内归一化分 | `s = 1 - (rank - 1) / N`（不同平台的热度值不可比，只比排名） |
| 上升 | 与 1 小时前相比排名提升 ≥ 5 位，或热度增速位于该源前 20% |
| 新上榜 | 首次出现不超过 30 分钟 |
| 持续霸榜 | 连续在榜超过 24 小时 |
| 跨平台热议 | 同一聚类出现在 ≥ 2 个平台 |

### 4.3 聚合视图排序

```
score = max(各平台 s) × (1 + 0.5 × (平台数 − 1)) + 上升加分 + 新上榜加分
```

权重先这样定，实施后用真实数据调整；排序逻辑写成纯函数并配测试。

## 5. 跨平台合并（聚类）

1. **链接相同**：规范化 URL（去掉 `utm_*`、移动版域名、末尾斜杠）。例如 HN 指向某个 GitHub 仓库，与 GitHub Trending 的同一仓库合并。
2. **标题相似**：去标点、表情、`#话题#`，小写；中文按字的二元组、英文按词计算 Jaccard 相似度，≥ 0.6 且出现时间相差 48 小时以内即合并。用真实的知乎 / 微博 / V2EX 标题做测试样例来调阈值。
3. **AI 合并（后续可选）**：点击「AI 合并相似热点」，把当前前 100 条标题交给 AI 分组，解决中英跨语言的情况；结果缓存。

v1 不提供手动拆分 / 合并。

## 6. AI 解读（复用 `internal/ai`）

都是**点击才生成**，不批量调用，以控制成本。

| 功能 | 输入 | 输出 | 缓存 |
|---|---|---|---|
| 为什么火 | 标题、平台、描述、原文摘录（复用阅读的正文提取） | 2–3 句话：发生了什么、为什么引起讨论 | 按聚类，24 小时 |
| HN 评论总结 | 前 60 条评论（深度 ≤ 2） | 主要观点、争议点、值得看的补充链接 | 6 小时（评论在变） |

前端以流式显示，交互与阅读模块的伴读一致。

## 7. 关键词

- **盯梢词**：命中的条目高亮（底色 + 关键词标签），筛选栏提供「只看命中」。
- **屏蔽词**：命中即隐藏。
- 匹配：标题，不区分大小写；中文按子串匹配。
- 另有分类筛选：全部 / 技术 / 综合。

## 8. 界面

二级导航：**聚合 · 分源 · 设置**。

### 8.1 聚合（默认）

```
[全部|技术|综合]  [只看上升] [只看命中]                 更新于 3 分钟前 ⟳
──────────────────────────────────────────────────────────────────
 1  ↑12  某开源数据库发布 2.0，存储引擎重写      HN  V2EX  掘金   ▁▃▆█
 2  新    某大厂宕机复盘                         微博  知乎       ▁▁▅█
 3   —    …
```

点开一条，在右侧打开详情面板：
- 各平台的原始条目（排名、热度、链接）；
- 24 小时排名曲线；
- 「为什么火」；HN 条目另有「评论总结」；
- 操作：**存为笔记**、**加入待办（稍后读）**（在日程中建一条带链接的待办）、在原站打开、复制链接。笔记或日程模块停用时隐藏对应按钮。

### 8.2 分源

- 每个源一张卡片（类似今日热榜的网格），显示前 20 条；可拖拽排序、隐藏、单独刷新。
- 卡片右上角显示源的状态（正常 / 熔断中）。

### 8.3 设置

源的启用、间隔、Reddit 子版块、DailyHotApi 地址与路由；盯梢词 / 屏蔽词；默认视图。

### 8.4 工作台

- 组件 `hot-rising`（默认 span 6）：「正在上升」前 8 条，支持「全部 / 技术」切换。
- 模块 Summary：`N 条上升中 · M 条命中关键词`。
- 与现有 GitHub Trending 组件的关系：两者共用解析器包；现有组件保持不变，不受热点模块开关影响。

## 9. 数据模型

### 9.1 `dashbord.db`（同步）

```sql
CREATE TABLE hot_sources (
  id          TEXT PRIMARY KEY,  -- 自然键："hackernews"、"reddit:programming"、"dailyhot:ithome"
  enabled     INTEGER NOT NULL,
  sort        INTEGER NOT NULL,
  interval_s  INTEGER,           -- NULL = 使用默认间隔
  options     TEXT,              -- JSON：源特定选项
  updated_at  INTEGER NOT NULL
);

CREATE TABLE hot_keywords (
  id          TEXT PRIMARY KEY,  -- UUIDv5("hot-keyword", kind, lower(word))
  word        TEXT NOT NULL,
  kind        TEXT NOT NULL,     -- watch | block
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);
```

`app_settings` 键 `hot`：默认视图、默认分类、DailyHotApi 地址、保留天数。

### 9.2 `cache.db`（不同步，可再生）

```sql
hot_items    (id, source, title, url, canonical_url, desc, extra,
              first_seen, last_seen, last_rank, last_heat, cluster_id)
              -- id = sha1(source | canonical_url)，无链接时 sha1(source | 规范化标题)
hot_samples  (item_id, ts, rank, heat)    -- 保留 7 天
hot_clusters (id, rep_item_id, title, platforms, first_seen, last_seen)
hot_ai       (target_id, kind, content, model, created_at)  -- kind: why | comments
hot_seen     (item_id, seen_at)           -- 已读，仅本机
```

## 10. 多端同步（AGENTS.md）

**归属：新增独立同步模块 `hot`。**

| 内容 | 处理 | 原因 |
|---|---|---|
| `hot_sources`、`hot_keywords`、`app_settings.hot` | 同步 | 便携的用户配置 |
| 采样、条目、聚类、AI 缓存、已读 | **排除** | `cache.db` 可再生缓存 / 运行态 |
| 源凭据（v2） | 受 `sync_credentials` 控制 | 凭据 |

逐项落实 1.2 检查清单：

1. **Outbox**：源的增删 / 排序 / 开关、关键词增删、设置保存都调用 `RecordSyncChange("hot", ...)`。实体 ID 一律用自然键（源 ID、关键词的 UUIDv5），与 `ExportAll` 完全一致。
2. **防回环**：`SyncUpsertHot*` / `SyncDeleteHot*` 不调用 `RecordSyncChange`；导出时剔除运行态字段（熔断状态、上次成功时间），保证二次同步 0 字节。
3. **跨模块弱引用**：无硬外键。「存为笔记」和「加入待办」只是一次性创建，不保留引用。
4. **凭据与本机路径**：v1 没有凭据。DailyHotApi 地址是普通 URL，照常同步。
5. **离线并发**：源按字段合并（`enabled`、`sort`、`interval`、`options` 各自比较 HLC）；关键词用确定性 ID，两台设备离线添加同一个词不会重复。
6. **快照 / 备份**：完善 `ExportAll`、`ExportEntity`、`ApplyRemote`、`RestoreSnapshot`。
7. **SSE 与文案**：新增 `hot.changed` 事件，在 `emitModuleChanged` 中发出，前端收到后刷新；同步设置的 `MODULE_META` 增加「热点：数据源与关键词；不含热榜快照与 AI 缓存」。
8. **测试**：`internal/syncer/adapters/hot_test.go` 做双设备模拟，覆盖：增删改双向同步、离线同时改同一个源的不同字段、同一关键词并发添加、二次同步 0 字节、快照恢复往返。

## 11. 测试

- 每个源一份真实响应样例（`testdata/`），测试解析；源接口变更时只需更新样例。
- 纯函数测试：URL 规范化、标题相似度（中英文样例）、趋势与排序打分。
- 采样循环：到期调度、熔断与退避、清理。
- 路由：模块停用返回 409。

## 12. 实施步骤

1. **骨架**：模块注册与开关接入、数据表、源接口、5 个核心源（HN、V2EX、知乎、微博、GitHub）、采样循环、接口。
2. **界面**：聚合视图（先按单源排名合并）、分源视图、工作台组件。
3. **其余源**：Lobsters、Reddit、掘金、少数派、B站、36氪、抖音、DailyHotApi；熔断状态展示。
4. **趋势与聚类**：采样曲线、上升 / 新上榜、跨平台合并、聚合打分。
5. **AI 与动作**：为什么火、HN 评论总结、存为笔记、加入待办。
6. **同步**：`hot` 同步模块与双设备测试（数据表在第 1 步落地时就加上写入钩子）。

## 13. 风险

- **接口变化 / 反爬**：最大的风险。每个源独立熔断、样例测试、DailyHotApi 兜底。
- **标题聚类误合并**：阈值偏保守，宁可不合并也不错合并。
- **AI 成本**：只在点击时生成，并做缓存。
