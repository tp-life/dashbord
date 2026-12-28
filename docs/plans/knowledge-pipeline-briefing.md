# F4：知识沉淀流水线、AI 今日规划补全、全模块周报与有声晨间简报专项设计方案

> 状态：已定稿（2026-12-28）—— 对应 [v4-feature-roadmap.md](./v4-feature-roadmap.md) `F4`（P1），把阅读/源码/书籍的输入消费沉淀为长期记忆与每日复盘闭环。

---

## 1. 目标与四大子能力

本方向不新增孤立业务模块，而是打通现有 `books`、`codelab`、`rss`、`practice`、`schedule`、`warnings`、`github`、`weekly`、`ai (TTS)` 与三轨媒体中心：

1. **知识沉淀流水线（阅读/源码/书籍 → SM-2 闪卡）**：共享「转复习卡」弹窗，支持 **AI 提炼候选卡**与**直转单卡**双模式，自动写入来源溯源并被 F2 反向引用图谱回链。
2. **AI 今日规划上下文补全**：`planner_collector.go` 增补 `github` 与 `books` 数据源，并将 `warnings` 活跃警示注入 `focus_note` 提示上下文。
3. **全模块周报接口化 + 月度/季度汇总**：彻底迁移 `internal/weekly/weekly.go` 硬编码逻辑到 `module.WeeklyReporter(ctx, from, to)`，补齐全部 13+ 业务维度，并直接复用该接口实时聚合月度/季度汇总。
4. **有声晨间简报**：聚合今日关键状态生成 600–900 字播报稿（单次 TTS `< 1500` 字上限，约 3 分钟），直推三轨媒体中心 `playMain()`，集成进首页「今日」卡片与日程「今日」页（不新增独立首页块）。

---

## 2. 子能力一：阅读 / 源码 / 书籍 → SM-2 闪卡流水线

### 2.1 复用既有契约与数据字段

- `PracticeCard` 已有且已同步的字段：`SourceKind`、`SourceID`、`SourceURL`（无需新增表列）；
- 在 `modules/practice` 中补齐 `"book"` 至合法 `SourceKind` 枚举（`manual | note | rss | hot | video | codelab | interview | collect | book`），并补齐点击溯源标签跳转到对应书籍/划线位置的 `openLink` 映射；
- 写入统一走既有 `public` 能力 `practice.create_card.v1`（批量写入走 `POST /api/practice/cards/batch` 或多次幂等写入）。

### 2.2 四类入口与统一「转复习卡」弹窗

| 触发入口 | 来源参数 | 直转单卡默认预填 | AI 提炼上下文 |
| --- | --- | --- | --- |
| `books` 书摘/划线条目 | `source_kind="book"`, `source_id=bookID` | 正面：划线原文；背面：个人批注（+ 章节/书名） | 书名 + 章节 + 划线 + 批注（+ 周边段落） |
| `codelab` 路线测验薄弱/错题 | `source_kind="codelab"`, `source_id=repoID` | 正面：测验题干；背面：解析 + 关键代码位置 | 题干 + 选项 + 解析 + 关联符号路径 |
| `rss` 文章划线/摘录 | `source_kind="rss"`, `source_id=articleID`, `source_url=url` | 正面：划线原文；背面：批注/摘要 | 文章标题 + 划线 + 批注 |
| `rss` 视频精读字幕划线 | `source_kind="video"`, `source_id=articleID`, `source_url=url#t=sec` | 正面：字幕片段；背面：笔记/时间戳要点 | 视频标题 + 章节 + 字幕上下文 |

**共享前端组件 `<CreateCardsModal />`**：
- 支持一键切换 **「AI 提炼候选卡（1–5 张）」**（复用后端 AI 生成卡片接口，支持逐张编辑/勾选/删减）与 **「直接生成单卡」**（零 AI 费用、离线可用）；
- 选择目标卡组（记忆上次使用卡组）与标签，提交后触发 `practice.changed` 与 F2 `entity_refs` 增量更新（自动在书籍/仓库/文章详情的 `<RelatedEntities>` 中显示已生成的复习卡）。

---

## 3. 子能力二：AI 今日规划上下文补全

1. **扩展 `PlannerSources`（`modules/schedule/store_planner.go`）**：
   - 在现有 10 个数据源开关基础上新增 `github: bool`（默认 `true`）与 `books: bool`（默认 `true`）；
   - 注意同步兼容：远端旧版本 payload 缺失新字段时，反序列化保留合理默认值（或由 `PlannerSources` 规范化补齐，确保二次同步上传 0 字节）。
2. **扩充采集器（`modules/schedule/planner_collector.go`）**：
   - 通过 Broker 软依赖调用 `github.inbox_summary.v1`（拉取待审 PR、CI 失败、重要通知，控制 Token 摘要上限）；
   - 通过 Broker 软依赖调用 `books.list.v1`（筛选 `status == "reading"` 在读书籍、进度与最近阅读时间）；
   - 通过 Broker 软依赖调用 `warnings.get_summary.v1`（或新增只读 `warnings.list_active.v1` 返回当前激活的高优先级自我警示，不超过 5 条），将其作为显式行为锚点注入今日规划的 `focus_note` 系统提示词上下文（如「今日提醒：避免在主线未闭环前开新坑」）。
3. **Manifest 声明更新**：在 `modules/schedule/manifest.go` 的 `Consumes` 列表登记新增的可选上游能力与降级文案（模块关闭时静默跳过）。

---

## 4. 子能力三：全模块周报接口化 + 月度 / 季度汇总

### 4.1 全面迁至 `module.WeeklyReporter`

当前仅 `schedule` 与 `notes` 实现了 `module.WeeklyReporter`，其余 6 个在 `internal/weekly/weekly.go` 硬编码，另有 7 个模块尚未接入。

1. **迁移既有 6 模块实现 `WeeklyStats(ctx, from, to)`**：`practice`、`codelab`、`rss`、`hot`、`warnings`、`activity`（移除 `weekly.go` 中的硬编码查询）；
2. **补齐 7 个新模块实现 `WeeklyReporter`**：
   - `projects`：周期内新建/完成任务数、里程碑推进、活跃项目列表；
   - `collect`：新增收藏数、按类型/标签分布、衍生笔记数；
   - `books`：累计阅读时长、新增划线批注数、读完书籍（同时修正 `cmd/dashbord/modules.go` 未将 `books` 注入 `reporters` 的遗漏）；
   - `assets`：新增素材数与活跃合集；
   - `market`：周期内预警触发次数与关联复盘笔记数；
   - `github`：新增 Star 数、已处理通知/PR 关注数；
   - `deploy`：周期内成功/失败部署次数统计。
3. **统一注册收集**：在 `cmd/dashbord/modules.go` 自动从全部已注册模块中收集实现了 `module.WeeklyReporter` 的实例传入 `weekly.Service`，彻底消除手工维护列表遗漏。

### 4.2 月度 / 季度汇总视图

- **零重复接口**：直接复用 `WeeklyReporter.WeeklyStats(ctx, from, to)`，新增窗口计算器 `MonthBounds(year, month)` 与 `QuarterBounds(year, quarter)`；
- 新增端点 `GET /api/weekly/rollup?period=month|quarter&key=2026-12|2026-Q4` 与 `POST /api/weekly/rollup/note`（生成 Markdown 归档笔记并调用 `notes.create.v1` 存入用户配置的回顾父目录，随 `notes` 多端同步）；
- 可选调用 AI 生成月度/季度趋势洞察（输入为各模块结构化统计摘要，不读取加密或 `ai_exclude` 笔记）。

---

## 5. 子能力四：有声晨间简报（Morning Briefing）

### 5.1 聚合内容与文稿生成

- **数据源聚合（按用户勾选版块，默认全开）**：
  1. 今日日程与重要/逾期 GTD 待办（`schedule`）；
  2. 今日待复习 SM-2 闪卡与题量（`practice`）；
  3. 活跃自我警示（`warnings`）；
  4. 自选行情关键异动（`market`）；
  5. GitHub 待审 PR / 新 Release（`github`）；
  6. 热点精选 Top 3（`hot`）。
- **文稿约束**：AI Prompt 强制输出结构化 JSON：
  ```json
  {
    "script": "早上好，今天是 12 月 28 日星期一……（600~900 汉字，口语化自然断句，严禁超过 1200 字以确保单次 TTS 稳定输出）",
    "sections": [
      {
        "title": "今日日程与待办",
        "summary": "上午 10:00 有架构评审，3 项今日待办待处理",
        "links": [{ "label": "架构评审", "link": { "module": "schedule", "tab": "agenda", "ref": "e1" } }]
      }
    ]
  }
  ```
- **音频合成**：调用现有 `ai.Service.Speak(ctx, SpeechRequest{ Text: script, Voice: prefs.Voice })`（600–900 字远低于 `MaxSpeechChars = 1500` 上限，单次合成约 2.5–3.5 分钟音频，兼容 OpenAI MP3 与 Gemini WAV）。

### 5.2 本机缓存与播放集成

- **缓存表（`cache.db` 宿主缓存表 `morning_briefings`，明确不同步）**：
  ```sql
  CREATE TABLE IF NOT EXISTS morning_briefings (
      date_key      TEXT PRIMARY KEY, -- 'YYYY-MM-DD'
      script        TEXT NOT NULL,
      sections_json TEXT NOT NULL,
      audio_path    TEXT NOT NULL DEFAULT '', -- 本机 cache 目录下音频文件名
      audio_mime    TEXT NOT NULL DEFAULT '',
      voice         TEXT NOT NULL DEFAULT '',
      generated_at  DATETIME NOT NULL
  );
  ```
  自动清理超过 7 天的旧简报及音频文件。
- **前端播放与入口**：
  - 复用 `@workbench/shell` 三轨媒体中心的 `playMain({ id: "briefing:" + date, src: "/api/briefing/" + date + "/audio", title: "晨间简报 · " + date, subtitle: "约 3 分钟", sourceLink: ... })` 直接推入底部悬浮播放器（自动压低环境音）；
  - 同步弹出/展开简洁文稿抽屉，展示分节大纲与可点击 `UiLink` 实体卡片，底部提供 **「存入今日每日笔记」** 按钮（调用 `notes.append_daily.v1`）；
  - **页面入口（不新增首页块）**：集成到首页现有的**「今日」卡片顶部操作区**与日程模块**「今日」视图顶部工具栏**，一键生成/播放。

### 5.3 按需生成与本机定时预生成

- **按需生成**：点击「听今日简报」时，若当日缓存已存在则秒播；若不存在则流式提示「正在聚合今日数据 → 撰写文稿 → 合成语音」，完成后自动开始播放，并支持「重新生成」。
- **可选定时预生成（严格本机专属）**：
  - 本机配置 `app_settings["briefing_local"] = { "auto_enabled": false, "time": "07:50" }`；
  - 仅在开启该开关的设备上按时后台预生成（防止多台设备每天早上重复调用 LLM + TTS 扣费），若 TTS 不可用则优雅降级为仅生成文字简报。

---

## 6. 多端同步归属与 8 项检查清单（`AGENTS.md §1`）

### 6.1 同步归属决策

| 数据项 | 归属决策 | 理由 |
| --- | --- | --- |
| 转复习卡生成的 `PracticeCard`（含 `SourceKind="book"`） | **纳入现有 `practice` 模块** | 用户知识资产，复用已有同步字段 |
| `PlannerSources` 新增 `github`/`books` 开关 | **纳入现有 `preferences`（`schedule` 贡献的 `planner_settings`）** | 规划偏好跨端一致 |
| 月度/季度归档笔记、简报存入每日笔记 | **纳入现有 `notes` 模块** | 通过标准笔记能力落盘，天然同步 |
| `briefing_prefs`（包含版块、TTS 音色偏好） | **纳入现有 `preferences` 模块** | 轻量内容偏好，无敏感信息 |
| `briefing_local`（后台定时预生成开关与时间） | **明确排除（本机专属）** | 避免多台设备每日重复调 AI/TTS 产生多份费用 |
| `morning_briefings`（每日简报文本与音频文件缓存） | **明确排除（本机 `cache.db` + 缓存目录）** | 每日可再生缓存，高价值内容可手动转存每日笔记 |

### 6.2 8 项检查清单核对

1. **Outbox 一致**：`briefing_prefs` 变更调用 `RecordSyncChange("preferences", "pref", "briefing_prefs", false)`；`planner_settings` 沿用现有钩子；`briefing_local` 与 `morning_briefings` 绝不触发 Outbox。
2. **严格防回环**：`SyncSaveBriefingPrefs` 与 `SyncSavePlannerSettings` 不重发 Outbox；对版块列表去重排序确保二次同步上传 0 字节。
3. **弱引用与级联安全**：闪卡 `SourceID` 为跨模块弱引用，删书/删文章不级联删除复习卡，并在详情中安全降级显示。
4. **凭据隔离**：`briefing_prefs` 无凭据；音频路径仅存本机 `cache.db`，绝不进入同步载荷。
5. **离线并发收敛**：`briefing_prefs` 沿用 `preferences` 单例合并；每日笔记追加复用 `notes.append_daily.v1` 多端自动合并能力。
6. **快照与整机备份往返**：在 `internal/syncer/adapters/preferences.go` 注册 `prefOrderBriefing = 96`，纳入整机快照导出与恢复。
7. **实时刷新与文案**：更新 `SyncPane.tsx` 中 `preferences` 说明（注明含晨间简报内容偏好、排除定时预生成与音频缓存）。
8. **同步回归测试**：在 `preferences_test.go` 与 `practice` 同步测试中补充 `briefing_prefs`、`SourceKind="book"` 及 `PlannerSources` 新字段的双端同步与 0 字节防回环验证。

---

## 7. 首页组件核对（`AGENTS.md §2`）

本功能**不新增**独立首页工作台组件（晨间简报集成在现有首页「今日」卡片与日程「今日」页），无需修改 `homeRegistry.tsx` 与后端 `HomeBlocks()`。

---

## 8. 安全边界与服务器模式策略

- **隐私隔离**：晨间简报与月度/季度 AI 总结绝不读取 `locked` 或 `ai_exclude` 笔记；
- **AI/TTS 降级**：未配置 AI 或 TTS 时，直转单卡、纯数据周报/月报/季报、纯文本晨间简报大纲均正常可用；
- **音频流鉴权**：`/api/briefing/{date}/audio` 走标准面板会话鉴权，绝不暴露公开未鉴权音频链接。

---

## 9. 分阶段实施与验收用例

1. **Phase 1（闪卡 + 今日规划）**：补全 `SourceKind="book"`、实现 `<CreateCardsModal />` 并接入 4 处入口；补全 `planner_collector.go` 的 `github`/`books`/`warnings`。
2. **Phase 2（周报与月/季汇总）**：完成全部 13 个模块 `WeeklyReporter` 迁移与补齐、实现月度/季度实时聚合与归档笔记导出。
3. **Phase 3（有声晨间简报）**：实现聚合器、600–900 字播报稿生成、`ai.Service.Speak` 合成、本机缓存、三轨媒体中心推送与本机定时预生成。

### 关键自动化验收用例

- **闪卡溯源与反向引用**：从书籍划线与视频字幕分别通过直转与 AI 提炼生成闪卡，验证 `SourceKind/SourceID` 同步往返正常，且 F2 `GET /api/refs` 能在书籍/视频侧看到对应闪卡。
- **周报全覆盖**：验证 `weekly.CollectWeeklySections` 中全部 13 个模块均通过 `WeeklyReporter` 产出且无硬编码回退；月度/季度边界（含闰年 2 月与跨年 Q4）统计准确。
- **晨间简报边界**：Mock LLM/TTS 验证文稿超长自动截断至 `< 1500` 字符、单次生成后当日二次请求命中缓存、TTS 失败时降级返回文字大纲；验证 `briefing_local` 与 `morning_briefings` 不参与多端同步；`TestModuleMigrationsMatchFlagshipSchema` 通过。
