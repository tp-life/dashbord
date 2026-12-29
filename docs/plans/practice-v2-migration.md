# 学习 V2 现状审计、旧版兼容与恢复

[决策索引](./practice-v2-overview.md) · Q53、Q54、Q57、Q58、Q61、Q62。本页为 2026-12-29 的代码静态核对与升级设计。风险需在 Phase 0 使用隔离数据复现，未声称已修复或已通过运行验证。

## 先建立基线

| 位置 | 观察到的行为 | 先写的反例或保护 |
|---|---|---|
| [今日选题](../../modules/practice/module.go)、[默认设置](../../modules/practice/store.go) | 默认两题，先每日一题，再至多一道到期题，自选和弱项在后 | 每天一题且有重要弱项时不应永久被每日题占满。切换设备后保留已采纳项 |
| [学习首页](../../modules/practice/web/src/ProblemsViews.tsx)、[复习页](../../modules/practice/web/src/CardsViews.tsx) | 两种待复习入口可能落到同一队列，临时重练与撤销状态驻留页面 | 分别验证筛选、重载与设备接续 |
| [解题页](../../modules/practice/web/src/ProblemSolver.tsx) | 草稿延迟约 800 毫秒提交，失败未可靠告知。编辑后需防止沿用旧运行结果 | 断网编辑立即退出、重开、重连，与旧运行结果迟到交错 |
| [写入包装](../../modules/practice/store_base.go) | `recordSyncChange` 忽略底层登记错误 | 在业务写入与登记之间注入失败，验证可补偿且不重复 |
| [同步适配器](../../modules/practice/sync_adapter.go) | 草稿、设置有整体覆盖风险。旧事件精度为秒。未知类型可直接返回空结果 | 两端不同设置字段、冲突代码、同秒评分、未知实体必须有明确处理结果 |
| [快照导出与恢复](../../modules/practice/sync_adapter.go) | 全量读取失败可能遗漏类别，恢复先清理后逐条合入，错误可计入 Skipped | 模拟某类读取失败和第 N 条写入失败，核对原数据逐项未变 |
| [整机归档入口](../../internal/syncer/archive.go)、[同步说明](../../web/src/components/settings/SyncPane.tsx) | 同步开关与整机归档独立，当前学习导出包含练习代码、面试消息等 | 同步关闭、普通数据备份开启、面试未授权，检查原文及派生摘要均未泄露 |
| [训练评分](../../modules/practice/sm2.go)、[面试](../../modules/practice/web/src/InterviewView.tsx) | 已有事件重放、辅助评分上限和面试记录 | 先固定历史排期、评级、报告、消息排序和深链，再引入新版 |

## 双向依赖整改清单

| 访问方向 | 当前文件 | 替代方式 |
|---|---|---|
| practice → codelab 后端 | [manifest.go](../../modules/practice/manifest.go)、[register.go](../../modules/practice/register.go)、[contract_provide.go](../../modules/practice/contract_provide.go) | 消费方本地活动查询端口、消息和版本化适配器 |
| practice → codelab、hot 前端 | [runtime.tsx](../../modules/practice/web/src/runtime.tsx)、[setup.tsx](../../modules/practice/web/src/setup.tsx) | 清除类型导入与转导，使用本地仓库摘要、热点操作载荷 |
| codelab → practice | [源码装配](../../modules/codelab/web/src/setup.tsx)、[源码运行时](../../modules/codelab/web/src/runtime.tsx) | 在源码侧描述所需插槽载荷和制卡消息 |
| rss、collect → practice | [阅读运行时](../../modules/rss/web/src/runtime.tsx)、[收藏运行时](../../modules/collect/web/src/runtime.tsx) | 各消费方分别声明最小制卡端口，按版本交换数据 |
| collect → hot | [收藏装配](../../modules/collect/web/src/setup.tsx) | 同一接缝涉及的存量热点类型引用，改为收藏本地操作载荷 |

先保存无执行逻辑的请求与响应金样，再替换消费者，删除跨模块契约依赖。前后端双向扫描源码、测试、动态加载、配置、别名、包清单、生成脚本及间接转导。不能以宿主转发类型或共享可执行包规避。已有[边界脚本](../../scripts/check-kernel-boundary.mjs)通过也要独立核查上述范围。分别以仅启用学习、仅源码、组合启用、来源停用和缺权限验收。其他无关模块的全面审计另计，本表不声称覆盖全仓。

## 数据迁移顺序

1. **冻结旧样本**。准备空库、已有完整练习记录、只用过卡片、只用过源码、存在未推送修改、失效来源、同秒评分和损坏附件等隔离副本。记录主库与缓存库版本、逐类数量、原 ID、内容摘要、设置、路由、复习结果以及基线同步状态。禁止用生产原件做破坏性演练。
2. **预检与保护**。核对客户端与协议版本、磁盘空间、未提交操作、正在运行的恢复或同步任务。暂停冲突写入，先验证本机保护快照可读取。受限资料未授权上传时保留本地加密保护。无法保护时不执行覆盖。已有用户直接延续旧入口，无强制重新引导。
3. **增量建表**。当前 [Migrations()](../../modules/practice/migrations.go) 为 v1。按发版时下一个未使用版本追加，当前从 v2 起。第一批承载身份、修订、保护和目标，后续按阶段追加规划、评估、导师与专业实体。只改模块迁移，不改已发布 v1、旧宿主 DDL、`store.SchemaVersion` 或既有模块基线名单。再生缓存用可重复的 `CacheUpSQL`，同时覆盖独立缓存库和单库宿主。
4. **保留旧身份**。保留 `practice_problems`、`practice_attempts`、`practice_drafts`、`practice_answers`、`practice_problem_flags`、`practice_lists`、`practice_interviews`、`practice_interview_messages`、`practice_decks`、`practice_cards`、`practice_card_reviews` 的旧键、关联和自定义内容。保留默认牌组、内置题单、原有 AI 点评、已验证答案、学习设置及本机路径隔离。题面、每日题、社区题解与运行缓存可重建，重建失败不能删本机仍可用的离线内容。
5. **分批回填**。用旧实体类型与 ID 生成稳定映射，不变更旧同步键，不为每条旧记录重复写入一份新成绩。每批使用短事务、唯一约束与检查点。失败回滚该批，重启按检查点恢复。SQLite 写竞争用版本复核与有界重试，长耗时解析和网络调用不占锁。核查模块内所有删除与子项，跨模块不建硬外键。
6. **并行比对**。旧 SM-2 结果、历史打卡、热力图、草稿内容和面试顺序逐项比较。旧精度不足时保持既有排序，无法证明的辅助情况标为未知。旧用户仅在确认后将历史关联新目标或切换 FSRS。新空档案与旧端尚未同步完成的空设备必须区分，后者等待配置基线。
7. **开放写入**。先读旧版，再启用兼容写入，最后开放新实体。切换前后至少验证同类数据二次同步零上传。提供差异清单、重试与恢复入口。恢复保护完成前不能删除旧字段和索引。

## 多版本协作

| 场景 | 兼容处理 |
|---|---|
| 新客户端读旧数据 | 旧路由与 API 继续工作，缺失新字段按保守默认读取 |
| 新旧客户端都能理解的旧实体 | 只允许经过往返验证且不丢扩展字段的写入，保持未知字段和删除语义 |
| 旧端无法理解新实体、排期或隐私规则 | 先验证能否由宿主或同步协议强制隔离。无法保障时不向混用数据集发布不兼容变更，提示升级，保留本机工作与待提交记录 |
| 回到旧程序 | 先停新写入，导出新增成果，在隔离副本还原升级前快照并核对。不得让旧程序直接打开已升级的唯一数据库 |

旧链接覆盖 `#practice/today`、`review`、`problems`、`lists`、`interview`、`cards`、`stats`、`settings`、`repos`、`recommended`、`problem:<slug>` 和 `repo:<id>` 等原有路由，以及 [旧源码入口](../../web/src/shell/routing.ts)。保留工作台组件 `practice-today` 与既有协议。旧版恢复后切断与不兼容远端的自动写入，待新版本可安全重放新增成果后再接回。

## 删除、修订与回退

回收站默认保留 30 天，用户可调整。软删除保存原归属、删除批次和到期时间，先检查共享引用。目标、卡片和关联子项恢复时核对父项、重名、并发修订及权限。回收期不等于同步墓碑保留期，清理后不能被离线旧副本复活。明确永久删除范围和相关备份限制。

路线、代码草稿、知识合并、AI 批次生成、资料导入和算法切换提供前后版本比较。只撤销该操作造成的更改，后续编辑作为冲突分支保留。导入和算法迁移前创建保护点。模块快照与整机按模块还原执行[同步恢复规程](./practice-v2-sync.md)。任一必要检查失败时保持现有库可用，给出失败实体、可重试步骤和恢复路径。
