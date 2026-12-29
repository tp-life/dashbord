# Schedule V2 存量审计与回归依据

[设计总览](./schedule-v2-overview.md) · [整改顺序](./schedule-v2-implementation.md) · [迁移保护](./schedule-v2-sync.md)

**审计基线**　2026-12-29，经两轮实现与审计收口，A1–A14 与 B1–B4 工程缺陷已全部闭环并有自动化测试证据：
- **A1–A14 全部已修复并有自动化测试/构建验证**：A1（全量预检单事务恢复）、A2（固定周期原期锚点收敛与双机双顺序 0 字节验证）、A3（`ErrNoFreeSlot` 禁跨午夜）、A4（按来源独立扫描水位与稍后先核验后出队）、A5（转化前保存草稿）、A6（请求序号防乱序与切换清选）、A7（确定性采纳/排程 ID 与事务写入）、A8（`NeedsRebuild` 剥离、加锁授权与运行期 `SourceGrant` 阻断，并经虚拟 LLM 接收器验证零泄漏）、A9（采纳不补截止、独立时间块、日历拖待办默认建块/全天仅改计划日且可撤销）、A10（区间并集与调休可用性）、A11（后端 4 模式进度与幂等拆解 + `GoalsView.tsx` 4 模式表单、风险徽标、100% 验收按钮与 `decompose-apply`）、A12（`QuickCapture.tsx` + `offlineQueue.ts` + `QuickAdd.tsx` 统一接入 `POST /schedule/quick-parse` 预览与 `#清单/#标签` 消歧）、A13（游标分页搜索、30 天回收站与长按触摸拖拽）、A14（周报活动数排除待办 + `workspace.weekly_latest.v1` 生产采集与虚拟 LLM 验证）。
- **B1–B4 全部清零**：B1（日程去 `projects`/`practice` 契约）、B2（五模块去 `schedule/contract` 及 `projects/web` 依赖）、B3（`notes_digests` v9 单向所有权交接、`notes.{list_digests,upsert_digest,delete_digests}.v1` 公开能力、`notes.digests_changed` 事件与移除 `flagshipDigestBridge`）、B4（`internal/weekly` 移除 `ScheduleStore()` 回退），`node scripts/check-kernel-boundary.mjs` 0 违规通过。
- **剩余待实测项（非代码缺陷）**：50k/20k 全量性能压测、60 FPS 帧率测量、旧客户端写隔离代际机制、真机/浏览器手工 E2E 验收。

## 可重复的隔离实验

三个场景使用临时库或内存同步后端，通过 Go 测试覆盖文件运行，未将探针提交到仓库。下面保留输入、观察值和应补断言。不得对用户数据库或真实同步空间执行破坏性恢复实验。

### A1 · P0 · 损坏待办载荷被跳过后，原待办被清理

- **入口**　[RestoreSnapshot](../../modules/schedule/sync_adapter.go#L1187) 对读取失败或写入失败的条目累计 `Skipped`，仅成功项进入保留集合。后续[全量清理](../../modules/schedule/sync_adapter.go#L1277)按保留集合删除本地多余项，部分错误被忽略。
- **步骤**　用 [openTestScheduleStore](../../modules/schedule/sync_adapter_test.go#L14) 建临时库，创建一条带子项的待办。直接向适配器传入仅含一条记录的快照，类型为 `todo`，ID 与原待办一致，载荷为 `{"title":[]}`。JSON 结构可解析，但标题字段的值为数组，预期类型为字符串。
- **观察**　适配器返回错误为空，跳过 1 条，本地待办数由 1 变为 0。仅验证了适配器这条调用路径，未验证完整备份入口能否把这种输入传到该层。
- **退出条件**　全部预检通过后才能写入或删除。把本例固化为回归测试，断言返回错误、主项和子项均不变、没有误发墓碑。追加未知类型、空集合、写入中断、删除失败与选择恢复。作为 Phase 1 优先修复，Phase 2 升级前复验。

### A2 · P0 · 同一周期离线完成，发生两条后继链

- **入口**　[既有双机测试](../../internal/syncer/adapters/personal_test.go#L503) 两端只相差一分钟。当前[下一期计算](../../modules/schedule/store_todos.go#L842)跳过早于完成时刻的候选，[派生标识](../../modules/schedule/store_todos.go#L951)包含下一截止秒。[撤销查询](../../modules/schedule/store_todos.go#L991)只取一条。
- **步骤**　原周任务截止 2026-12-05 09:00 UTC，含一个子任务。A、B 同步初始记录后断开。A 当天 10:00 完成，B 七天后 10:00 完成同一原任务。保留两端不同后继继续按 A、B、A 顺序同步。
- **观察**　两端各 3 条，一条已完成，另两条同源且分别截止 12 月 12 日和 19 日。原有测试的「总数为 2」断言在跨期变体中失败。
- **退出条件**　固定周期保留 12 日为唯一有效下一期。互换同步顺序、重复投递、撤销以及后继已编辑都要检查，不能丢失子任务或已修改的后续事实。收敛后两端再同步上传 0 字节。

### A3 · P0 · 今日自动排程跨过午夜

- **入口**　[findNextFreeSlot](../../modules/schedule/planner_engine.go#L1007) 中 22 点仅控制遍历退出，最后直接返回光标加时长。[排入日历](../../modules/schedule/planner_engine.go#L981)使用返回区间创建事件。
- **步骤与观察**　固定 UTC+8，当前时间 2026-12-05 23:40，空日历，查询本日 30 分钟时段。函数返回 12 月 5 日 23:45 至 12 月 6 日 00:15。
- **退出条件**　当天没有合法区间时返回未安排原因，不写事件。补测当日占满、结束恰好在边界、下午新增会议、查询失败、跨夜已有事件与夏令时。手动创建跨夜日程仍可用。

## 静态路径与待验证场景

以下结论来自代码阅读，尚未逐项运行故障注入、浏览器或真机测试。

| 编号 | 证据与用户影响 | 整改验收 |
|---|---|---|
| A4 · P0 | [外部来源失败](../../modules/schedule/external.go#L139)后[统一扫描时间](../../modules/schedule/module.go#L325)仍前进。[稍后队列](../../modules/schedule/store_events.go#L475)在[解析来源](../../modules/schedule/snooze.go#L157)前删除记录 | 单一来源超时后恢复，仅补发一次。其他来源照常，确认失效才取消 |
| A5 · P0 | [转为项目任务](../../modules/schedule/web/src/TodoDialog.tsx#L317)先关闭编辑器并传入旧对象，[提交](../../modules/schedule/web/src/TodoDialog.tsx#L743)按原 ID 读取，未保存标题可能丢失 | 输入新标题后转化、取消、保存失败和重复点击均保留输入，成功仅有一个项目任务 |
| A6 · P0 | [加载清单](../../modules/schedule/web/src/ScheduleModule.tsx#L225)未按请求版本绑定结果。切换后旧数据可能留在新标题下，旧响应也可能覆盖新清单 | 人为延迟 A，B 先返回，A 后返回或失败，屏幕和批量操作仅含 B |
| A7 · P0 | [采纳建议](../../modules/schedule/planner_engine.go#L830)创建[随机 ID 待办](../../modules/schedule/store_todos.go#L678)，[每日计划合并](../../modules/schedule/sync_adapter.go#L368)每项仅持有一个待办 ID。事件创建和计划保存也是[两次写入](../../modules/schedule/planner_engine.go#L984) | 双端采纳同一建议、超时重试和第二次写入失败均无重复、无孤立事件 |
| A8 · P0 | [摘要输入](../../modules/schedule/planner_memory.go#L440)可能包含笔记正文。[规划读取](../../modules/schedule/planner_collector.go#L338)未先排除待重建画像，[偏好导出](../../modules/schedule/prefs.go#L72)需核查混合画像的敏感来源 | 使用虚拟模型接收器验证撤销、换模型、仅摘要、加锁、凭据关闭和历史恢复后无越权片段 |
| A9 · P1 | [采纳时补截止](../../modules/schedule/planner_engine.go#L775)、[日历默认占用 30 分钟](../../modules/schedule/todos.go#L86)、[拖动待办](../../modules/schedule/web/src/ScheduleModule.tsx#L345)直接改截止 | 计划、截止与执行块分别更新。历史日期不自动重解释 |
| A10 · P1 | [可用分钟估算](../../modules/schedule/planner_collector.go#L257)只扣已约时长的一半，最少保留 45 分钟，周末与调休口径不一致 | 忙碌区间合并，允许额度为 0。关闭 AI 日程来源也要在本地避让冲突 |
| A11 · P1 | [目标计算](../../modules/schedule/store_planner.go#L437)有子目标时可能以阶段均值覆盖直属任务进度。[采纳拆解](../../modules/schedule/planner_handlers.go#L155)和[前端计数](../../modules/schedule/web/src/GoalsView.tsx#L532)需核对实际成功项 | 直属任务及阶段任务去重，列表详情一致，部分失败可见且可重试 |
| A12 · P1 | [快速添加反馈](../../modules/schedule/web/src/QuickAdd.tsx#L227)按是否有日期提示收集箱。[全局捕手](../../web/src/components/QuickCapture.tsx#L83)与模块解析行为不同 | 自建清单、同名标签、跨午夜离线提交均以预览目的地为准 |
| A13 · P1 | [搜索](../../modules/schedule/todo_batch.go#L90)每类最多 30 条，[批量删除](../../modules/schedule/web/src/BatchBar.tsx#L143)提示无法恢复。[拖动](../../modules/schedule/web/src/drag.ts#L19)忽略触摸 | 验证分页完整、回收站与多端恢复、手机手势及非手势替代 |
| A14 · P1 | [周报建议](../../modules/schedule/planner_collector.go#L649)存在消费路径，当前未找到生产采集路径填充 `WeeklyNextSteps`。[周度统计](../../modules/schedule/module.go#L578)中的活动数包含带日期待办 | 用真实公开能力联验，来源缺失时禁用。按计划分布、完成结果和用户反思汇总 |

## 双向依赖与数据所有权整改

| 编号 | 当前范围 | 交付边界 |
|---|---|---|
| B1 · 日程向外 | [弱引用](../../modules/schedule/weak_refs.go#L9)、[清单声明](../../modules/schedule/manifest.go#L6)引用项目契约。[采集](../../modules/schedule/planner_collector.go#L10)、[目标解析](../../modules/schedule/planner_targets.go#L11)引用刷题契约。[项目面板](../../modules/schedule/web/src/ProjectPanels.tsx#L6)和[注册](../../modules/schedule/web/src/setup.tsx#L7)直接导入项目类型 | 日程自有端口、消息和适配器，保留版本化能力 ID 与公开插槽 |
| B2 · 其他模块向日程 | [项目](../../modules/projects/calendar.go#L13)、[行情](../../modules/market/calendar_contrib.go#L8)、[热点](../../modules/hot/module.go#L28)、[刷题](../../modules/practice/contract_provide.go#L11)、[推送](../../modules/push/module.go#L28)及相关 manifest 导入日程契约。[项目前端](../../modules/projects/web/src/reminders.ts#L3)及[依赖清单](../../modules/projects/web/package.json#L26)直接依赖日程 | 逐消费方替换，删除工作区依赖、类型转导与测试复用。各端用相同纯数据样本独立验证 |
| B3 · 笔记摘要 | [日程摘要写入](../../modules/schedule/store_planner.go#L1001)使用 notes 同步标识，[存储桥](../../internal/store/module_stores.go#L256)在两方结构间转换，[笔记适配器](../../modules/notes/sync_adapter.go#L638)负责导出 | 由旧所有者通过受控导出交接，新所有者经自身迁移接收。按笔记 ID、来源版本、权限与摘要校验，一次切换写入权。日程通过获授权的公开能力消费，旧表退出前保留回退点 |
| B4 · 宿主 | [每周回顾](../../internal/weekly/weekly.go#L156)优先收集模块统计，仍有[直接读日程存储的回退](../../internal/weekly/weekly.go#L413)。另需检查[工具注册](../../internal/toolregistry/builtin.go#L15)和[插件宿主](../../internal/pluginhost/pluginhost.go#L25)的契约耦合 | 宿主只装配和路由，移除私有读写与业务换算。禁用来源时显示不可用或缺项，不改走私有接口 |

扫描需覆盖 Go、前端、测试、生成代码、脚本、别名、动态导入、聚合转导和依赖清单。[现有边界脚本](../../scripts/check-kernel-boundary.mjs)及[基线](../../scripts/module-boundary-baseline.json)仅作线索，已有白名单不构成豁免。

## 已跑基线与证据边界

在本次工作区运行以下命令，均退出成功。日程模块全包、同步与恢复专项、首页块、模块表和同步目录均通过。日程契约子包无独立测试。它们不覆盖上述所有故障场景。

```sh
go test -count=1 ./modules/schedule/... ./internal/syncer/adapters -run 'Schedule|Todo|DailyPlan|GoalsPlanner|RuleFallback|Repeat|Recur'
go test -count=1 ./modules/schedule/...
go test -count=1 ./internal/syncer/adapters -run 'Schedule|Todo|RestoreModuleSnapshot|FullDeviceBackup'
go test -count=1 ./cmd/dashbord -run 'TestFrontend|TestModuleMigrationsMatchFlagshipSchema|TestSyncCatalogMatchesPreRegistrySnapshot'
```

尚未执行 V2 性能基准、混合版本写入隔离、真机操作或全量恢复演练。首轮实现前把 A1–A3 固化成可重复的失败测试，后续按[发布矩阵](./schedule-v2-implementation.md)保留修复前后的记录。
