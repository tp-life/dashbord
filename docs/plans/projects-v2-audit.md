# Projects V2 现状审计与待验证风险

[返回总览](./projects-v2-overview.md) · [整改与验收计划](./projects-v2-implementation.md)

2026-12-29 以 `a6a89d1` 为基线。以下为静态走读，链接定位这一版的实现。每行区分已观察的代码路径和待验证的用户后果。P0 优先保护数据、隐私和执行目标，P1 处理可用性和扩展成本。所有复现都用隔离库、临时仓库、假凭据与模拟平台，禁止触达真实生产环境。

## 需要先处理的路径

| 编号 | 代码证据 | 待复现的后果与通过标准 |
|---|---|---|
| A01 · P0 | [读 Git 远端](../../modules/projects/gitkit.go#L625) 会展开地址替换，[刷新](../../modules/projects/module.go#L347) 后[存储](../../modules/projects/store_hub.go#L81)只裁空白，[导出](../../modules/projects/sync_adapter.go#L120)直接带出 RepoRemote | 用带虚构口令的 HTTPS 地址和本地路径分别导入。关闭凭据同步后检查主记录、缓存、快照、搜索、诊断和外发请求。保留规范化仓库身份，移除认证片段、敏感参数及本机路径，历史记录另做清理提示 |
| A02 · P0 | [AI 生成和诊断](../../modules/projects/ai.go#L110) 拼入差异或日志。[工具注册](../../internal/toolregistry/builtin.go#L28)设置内部调用者，[项目详情](../../modules/projects/capabilities.go#L141)按此返回本机目录，检查 [MCP 出口](../../internal/mcp/module.go#L249) | 捕获模拟模型和工具最终响应，验证隐藏文件、令牌、私有路径不会越权流出。内部调用标记不得替代最终用户授权 |
| A03 · P0 | [项目快照恢复](../../modules/projects/sync_adapter.go#L484) 对坏记录只计 Skipped，部署恢复错误被忽略，末尾可返回 nil | 插入损坏任务或让部署适配器失败。验证上层不能将此次恢复判为完整成功、重设基线或广播缺失项删除。[恢复设计](./projects-v2-sync.md)列出 Workbench v0.6.0 安全快照、凭据和基线处理的额外验证条件 |
| A04 · P0 | [移除提示](../../modules/projects/web/src/ProjectDetail.tsx#L235)、[前端请求](../../modules/projects/web/src/api.ts#L198)、[部署路由](../../modules/deploy/server.go#L279)、[收集子项](../../modules/projects/store_projects.go#L120)、[级联外键](../../modules/projects/store_schema.go#L345) | 分别启停部署模块，模拟子项查询失败、归档后移除。项目自己的移除入口独立可用，列明影响数量，子项枚举失败全程中止，不出现无墓碑的级联删除 |
| A05 · P0 | [部署订阅删除事件](../../modules/deploy/register.go#L36)并[删除实例和产物记录](../../modules/deploy/store/deployments.go#L279) | 本地删除、远端合入、恢复、晚到旧事件逐一测试。移入回收站和永久清理项目均不连带清理其他模块记录，运行目标仍能被运维人员找到 |
| A06 · P0 | [提醒切换目标](../../modules/projects/web/src/PlanTab.tsx#L74) 与[弹窗初始状态及保存](../../modules/projects/web/src/PlanDialogs.tsx#L86)使用不同生命周期 | 编辑 A 时打开同项目 B 的提醒，随后保存。A 的草稿不能写入 B，迟到的保存回调也不能清空 B |
| A07 · P0 | [批量操作](../../modules/projects/web/src/ProjectsModule.tsx#L614)与[筛选后列表](../../modules/projects/web/src/ProjectsModule.tsx#L751)分别维护选中集合和显示集合 | 选中两项后筛掉一项，预览、请求目标与可见选择一致。版本变化时阻止过期请求 |
| A08 · P0 | [快速输入捕获错误](../../modules/projects/web/src/PlanTab.tsx#L113)后仍[清空草稿](../../modules/projects/web/src/PlanTab.tsx#L193)、[过滤拖动](../../modules/projects/web/src/PlanTab.tsx#L148)、[逐项采纳](../../modules/projects/web/src/PlanTab.tsx#L579) | 断网保留草稿，过滤后拖动不覆盖隐藏卡的相对顺序，采纳第三项失败时只续办未成功项 |
| A09 · P0 | [提交匹配和关闭](../../modules/projects/plan.go#L420) 接受 fixes #N，[分配编号](../../modules/projects/store_plan.go#L437)与[冲突处理](../../modules/projects/store_plan.go#L653)可能改变编号对应关系 | 切到含旧提交的分支、删除最大编号后新增、双机产生同号。未经核实的历史引用只能提示，不改变任务状态 |
| A10 · P0 | [PR 检出](../../modules/projects/platform.go#L1100)生成固定分支并强制抓取，[议题导入](../../modules/projects/platform.go#L1170)按描述子串判重 | 预置有独立提交的 pr-12，检出后原引用和暂存内容须保留。议题 12 与 123、不同平台同号分别建联 |
| A11 · P0 | [标签存在检查](../../modules/projects/release.go#L311)早于[创建、推送与平台发布](../../modules/projects/release.go#L345) | 模拟建标签后断网、远端成功但响应丢失。按计划核对 SHA 后安全续办，异 SHA 停止，不重复建版本 |
| A12 · P0 | [发布初始记录](../../modules/deploy/deployer/deployer.go#L579)早于选包或构建，[结束记录](../../modules/deploy/store/deployments.go#L491)只更新状态、日志和时间 | 对选包、现构建、纯配置发布重启后回读，检查最终产物 ID、实际目录版本、实例指向和失败阶段一致 |
| A13 · P0 | [激活及 Caddy 失败](../../modules/deploy/deployer/deployer.go#L746)直接返回，[回滚](../../modules/deploy/deployer/deployer.go#L848)忽略部分共享路径错误，[结束写入](../../modules/deploy/deployer/deployer.go#L819)也有忽略错误的路径 | 分别注入切换后激活、代理、健康检查、恢复共享配置及记录写入失败。逐项核对远端状态和记录，无法确认时显示待核实，禁止静默报成功 |
| A14 · P0 | [批量恢复服务](../../modules/deploy/monitor/monitor.go#L518)从非 running 实例筛选候选 | 主动停止、维护、离线或状态未知时观察启动调用次数为零。明确期望运行、满足策略且确认异常后才允许有限恢复 |

## 架构、性能与体验

| 编号 | 已观察路径 | 整改与待测证据 |
|---|---|---|
| A15 · P0 | [前端引用部署契约](../../modules/projects/web/src/hostLinks.tsx#L3)，[部署反向引用](../../modules/deploy/web/src/setup.tsx#L3)，基线共享业务模型 `modules/hostkit/model/project.go`（[已迁回项目](../../modules/projects/project.go)），[边界检查](../../scripts/check-kernel-boundary.mjs#L37)存在放行路径 | 按[双向清单](./projects-v2-domain.md)清理存量，覆盖编译、动态加载、测试和清单。移除任一可选模块后单独构建与启动 |
| A16 · P0 | 宿主[账号解绑](../../internal/store/git_accounts.go#L234)读写项目表，[全局检索](../../internal/search/providers.go#L273)、[周报](../../internal/weekly/rollup.go#L97)直接查询 | 经所有者的查询贡献、事件与授权操作替代，验证停用、无权和数据缺失时仍可显示部分结果 |
| A17 · P1 | [首屏](../../modules/projects/web/src/ProjectsModule.tsx#L155)等待[全量列表](../../modules/projects/store_projects.go#L165)，[刷新](../../modules/projects/module.go#L315)每批最多并发 4 个仓库，[Git 状态](../../modules/projects/gitkit.go#L112)枚举未跟踪文件 | 首屏已有 Git 缓存，不应把所有开销归为实时 Git。分开记录 SQL、反序列化、网络、渲染及慢仓库尾延迟 |
| A18 · P1 | [看板排序](../../modules/projects/web/src/PlanTab.tsx#L379)反复查找下标，[移动任务](../../modules/projects/store_plan.go#L513)逐项更新，[单条导出](../../modules/projects/sync_adapter.go#L271)调用 ExportAll | 记录拖动 1 张卡的 SQL 次数、写行数、出站记录数和序列化实体数，比较不同列长与总库大小 |
| A19 · P1 | [快速捕手队列](../../web/src/shell/offlineQueue.ts#L4)没有项目任务，[服务工作线程](../../web/public/sw.js#L80)不缓存通用 API | 冷启动无缓存显示不可达，不能将加载失败显示成空项目。只允许受控草稿恢复 |
| A20 · P1 | [研发概览](../../modules/projects/web/src/DevOverviewSection.tsx#L109)与[部署概览](../../modules/deploy/web/src/DeployModule.tsx#L638)存在入口耦合 | 有无部署模块都能直达任务、仓库、里程碑，旧书签兼容，不强制切换到部署视图 |

## 回归起点

保留[已有项目同步用例](../../internal/syncer/adapters/projects_test.go)的路径隔离、脚本凭据、离线编号冲突、远端部署和整机恢复覆盖。扩展[浏览器场景](../../scripts/e2e-registry.mjs#L243)中的侧栏、概览、日程插槽与本地导入。现有用例的存在不能证明本轮风险已消除。

Phase 0 为每个编号记录版本、前置数据、操作、期望、实际、影响范围与脱敏证据。不能复现时写明已排除的条件和仍未覆盖的分支。确认问题后先固化失败测试，修复后附通过记录和剩余风险。
