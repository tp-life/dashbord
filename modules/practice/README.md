# practice（practice）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`practice` · **分组**：`learning` · **同步模块**：`practice`（默认关闭）
- **描述**：算法刷题、本地 Go 运行器、多策略知识卡片复习与模拟面试

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `practice.today.v1` | 获取今日算法与知识卡复习计划 | `read` | `public` | 返回多端确定性的今日题目清单、待复习算法题数、待复习卡片数与连续打卡天数 |
| `practice.create_card.v1` | 新建间隔重复知识卡片 | `write` | `public` | 向指定牌组新增问答或填空知识卡（禁止覆盖既有卡片 ID），支持记录跨模块来源引用 |
| `practice.due_summary.v1` | 今日待学习与待复习摘要 | `read` | `public` | 供今日规划读取当天未完成的题目、到期复习的题目（最多 5 道）与剩余待复习卡片数 |
| `practice.resolve_problems.v1` | 解析题目引用 | `read` | `public` | 按 slug 批量查询题目信息，或从待办与今日规划文本中识别提及的一道或多道题目及今日完成状态 |

### 前端能力（Frontend Capabilities）
| 能力 ID | 标题 | 说明 |
| --- | --- | --- |
| `practice.generate_cards.v1` | 生成知识卡片 | 打开 AI 知识卡片生成弹窗，将文本提炼为复习卡片 |

### 开放前端插槽（Slots）
| 插槽 ID | 类型 | 标题 | 说明 |
| --- | --- | --- | --- |
| `practice.codelab.views` | `panel` | 源码视图 | 学习 › 源码中由源码阅读模块提供的仓库、推荐与阅读视图 |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `schedule.preview_ref.v1` | `schedule` | `backend` | 是 | 仅在学习内安排任务，停用日程空档预览 |
| `schedule.plan_ref.v1` | `schedule` | `backend` | 是 | 保留学习计划，无法确认日程时间块 |
| `notes.create.v1` | `notes` | `backend` | 是 | 禁用将题解、知识卡或面试复盘保存为笔记 |
| `codelab.activity.v1` | `codelab` | `backend` | 是 | 学习打卡与热力图不计入源码阅读完成步骤 |
| `codelab.list_repos.v1` | `codelab` | `frontend` | 是 | 学习首页不展示源码阅读继续阅读列表 |

### 后端扩展点贡献（Contributes Extensions）
| 目标扩展点 | 是否可选 | 说明 |
| --- | --- | --- |
| `schedule.calendar_items.v1` | 是 | 向日程日历贡献今日学习计划与待复习题目 |

### 挂载的前端槽位贡献（Contributes）
| 目标插槽 | 贡献 ID | 类型 | 标题 |
| --- | --- | --- | --- |
| `notes.editor.slash` | `practice.cards` | `slash-command` | 生成知识卡片 |
| `notes.page.menu` | `practice.cards` | `action` | 生成知识卡片 |
| `hot.item.actions` | `practice.hot-cards` | `action` | 生成卡片 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `ai` | AI 服务 | 是 | 关闭 AI 题解辅导、知识卡片生成与模拟面试 |
| `capability` | `practice.run` | practice.run | 是 | 服务端无代码执行权限时禁用本地 Go 代码运行器 |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/practice/*`（共 75 条）
- **首页块（HomeBlocks）**：`practice-today`, `practice-quick-review`。可选 `practice-advice`、`practice-goals`、`practice-daily`、`practice-knowledge`、`practice-heatmap`、`practice-reports`
- **主库数据表**：`practice_advice_grant`, `practice_advice_log`, `practice_advice_rules`, `practice_answers`, `practice_attempts`, `practice_card_reviews`, `practice_cards`, `practice_decks`, `practice_device_keys`, `practice_drafts`, `practice_drills`, `practice_evidence`, `practice_goals`, `practice_interview_messages`, `practice_interviews`, `practice_lists`, `practice_memories`, `practice_memory_access`, `practice_memory_uses`, `practice_pending`, `practice_preferences`, `practice_problem_flags`, `practice_problems`, `practice_relearn`, `practice_report_edits`, `practice_reports`, `practice_review_breaks`, `practice_review_peers`, `practice_review_policies`, `practice_review_voids`, `practice_study_events`, `practice_tutor_calls`
- **缓存库数据表**：`practice_content`, `practice_daily`, `practice_runs`, `practice_solutions`
<!-- END GENERATED:MODULE_MANIFEST -->
