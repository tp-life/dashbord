# Projects V2 领域模型与模块边界

[返回总览](./projects-v2-overview.md) · [现状审计](./projects-v2-audit.md) · [同步设计](./projects-v2-sync.md)

覆盖 Q1–Q7、Q13–Q26、Q35、Q40、Q53、Q59、Q71–Q75。以下为目标职责。先沿现有用例提取规则，保持模块对外身份与旧数据可读。

## 限界上下文与所有权

| 所有者 | 唯一负责 | 协作方能保存或请求什么 |
|---|---|---|
| projects | 项目组、项目、需求、任务、里程碑、迭代、仓库关联、运行定义、版本计划 | 公开摘要、稳定 ID、带版本条件的项目命令、跳转目标 |
| schedule | 个人待办、目标、今日计划、执行时间块、排程规则 | 项目提供任务引用和约束，日程返回安排结果，完成命令回到任务所有者 |
| notes | 资料正文、笔记树、知识模板、ADR、确认的报告及访问策略 | 项目只保存引用和关系类别，标题与摘要按当前授权解析 |
| deploy | 环境、部署实例、配置版本、发布执行、产物与监控 | 项目提交发布意图，读取已授权的执行回执与健康摘要 |
| localsvc | 长驻进程、启停、探活与本机服务日志 | 项目用运行配置请求启动，保存关联标识，不能接管进程状态 |
| 账号、主机及宿主偏好所有者 | 账户凭据、设备连接档案、通用偏好 | 项目仅选取稳定引用，认证材料由受权适配器在使用时解析 |
| 素材、源码阅读、Git 平台等扩展 | 各自资源、索引与展示 | 使用公开能力或插槽，不互借代码和私有路由 |
| 宿主组合根 | 发现、注册、装配、导航 | 周报和检索消费各来源提供的结果，业务筛选、去重依据和计算规则由来源提供 |

项目首页是一个读视图。可选来源缺席时展示其余区块，不能通过宿主拼接私表补齐。一个远端仓库的不同工作树属于同一项目。项目组只表达归类，解散时解除成员关系，不删除项目。发现重复仓库先提供已有项目和重新绑定选项，既有重复记录不自动合并。

### 项目组与成员归属

项目组拥有名称和解散、恢复批次，项目持有唯一的原组标识。分配时需要项目版本、原组标识及目标组版本。没有仓库或目录也可加入，归档项目保留分组。解散后按未分组展示原成员，保留原标识作为恢复依据。主动解除时清空该标识，移入另一组时替换该标识。恢复只改变组自身的状态，不写项目或重放旧成员名单。

`GET /api/projects-hub/groups` 在同一快照返回组目录和可见项目的归属版本。`POST /api/projects-hub/groups` 接受单项 `create`、`rename`、`assign`、`dissolve`、`restore`。版本失效返回 409，已落库但出站登记失败返回 202 并保留补登记标记。接口不调用 Git、不读仓库配置或文件。

## projects 内部模型

| 聚合根 | 实体或值对象 | 业务约束与领域服务 |
|---|---|---|
| ProjectGroup、Project | ProjectID、GroupID、阶段、仓库身份、标签、外部引用 | 组与项目独立保存。可无组、无目录、无 Git。阶段转换保留暂停前阶段，移入回收站单独记录 |
| Requirement | 验收条件、设计说明、任务引用 | 关联已有工作时校验项目与重复项，确认拆解时按来源项去重 |
| Board、Task | 稳定列 ID、语义、编号、父任务 ID、检查项、依赖边、排序位置、计划区间 | 列迁移需有目标。子任务有独立身份，禁止更深嵌套。依赖检查与进度服务按项目授权读取必要节点 |
| Milestone、Iteration | 目标、权重、日期区间、结转决定 | 交付验收与时间盒关闭分别执行，任务引用两者均可为空 |
| RepositoryBinding | 平台、实例、仓库标识、默认分支、提交标识、外部议题身份 | 解析显式任务引用并核验目标分支。路径、工作树和当前 HEAD 属于设备绑定与观测结果 |
| RunProfile、Workflow | 参数、环境引用、步骤、依赖图、失败策略 | 领域服务拒绝环路和无效依赖，执行前按设备解析变量、校验本次授权 |
| ReleasePlan | 目标提交、版本号、环境引用、预检摘要、步骤回执引用 | 版本与 SHA 一致后才可继续。实例激活、恢复策略和实际版本由 deploy 决定 |
| ProjectLink | 来源、目标稳定 ID、关系类别 | 只管理项目一侧的链接。引用失效允许修复或解除，不复制目标内容 |

领域层只处理值、状态转换与规则。仓储接口按用例放在 domain 或 application，领域服务通过传入的事实判断。application 编排鉴权、版本检查、事务、端口调用、取消和结果汇总。infrastructure 负责 SQLite、Git、平台客户端、文件系统、同步及协议适配。interfaces 转换 HTTP、事件和能力请求。React 负责交互和状态投影。禁止让框架、数据库、网络客户端或平台 SDK 进入领域层。

建议逐步提取 `domain/{project,requirement,planning,repository,development,execution,delivery,knowledge}`，按需建立 `application/{commands,queries,ports}`、`infrastructure/{persistence,git,providers,integrations,sync}`、`interfaces/{http,capabilities,events}`。先迁移一个有回归测试的用例再推广。单纯转发的目录不用预建。

## 协作协议

[现有能力表](../../modules/projects/README.md)记录了 `projects.list.v1`、`projects.get_task.v1`、`projects.update_task.v1`、`projects.nav.sections` 和 `projects.detail.cards` 等入口。兼容的变更沿用旧接口，破坏性变更新开版本。以下表中带“拟”的名称是待设计的协议，不可当作现有接口调用。

| 交互 | 最少消息与响应 | 失败处理 |
|---|---|---|
| 任务摘要与更新 | 旧版查询继续服务。拟 `projects.patch_task.v2` 接收 project_id、task_id、expected_revision、operation_id 及字段补丁，返回新版本和已应用字段 | 版本不符返回冲突及允许查看的现值。未修改字段不清空 |
| 加入今日 | 拟 `schedule.plan_ref.v1` 接收来源、稳定任务引用、估算、起止限制、操作 ID，返回规划日和时间块 ID | 没有排程能力时保留项目数据，显示接入提示。不能私建日程记录 |
| 项目生命周期 | 拟 `projects.lifecycle.v2` 带 event_id、project_id、revision、变更类别和来源，区分归档、回收、恢复、永久移除 | 消费者去重、拒绝过期事件，缺序重新查询。未升级的删除订阅方先隔离 |
| 部署模板编辑 | 前端 `projects.list_deployment_configs.v1` 返回表单数组，`projects.save_deployment_config.v1` 接收 operation（create 或 update）与 draft，返回已提交版本 | 仅接受宿主标识为 deploy 的调用。更新必须带原项目 ID 和 updated_at，缺版本、冲突均保留草稿 |
| 发布读取 | 进程内 `projects.deployment.v1` 接收 JSON 消息，op 为 count、summary 或 get，后两者要求 id。仅 get 返回发布所需的完整配置，已回收项目同时返回 recycled=true，允许管理已有实例并拒绝新建关联 | 仅授权内置 deploy。提供者缺失时保留历史，禁用依赖配置的发布。未找到记录时返回空项目 |
| 本机服务影响 | 仅内置 projects 通过 `CallLocal` 向 `local.project_impact.v1` 发送单个 `project_id`，响应回显该标识及总数、运行数、未知数、重建数。重建与运行可以重叠 | 不采样、不返回服务明细。缺席、未授权、标识错配或计数不合法时显示未核实。服务独立管理，软回收和恢复不发控制命令 |
| 本机服务项目关联 | 仅内置 local 经 `projects.local_binding.v1` 传入单个 `project_id`，只返回原标识和 `available`。已回收或缺失的目标不可新绑 | 新建或改绑时核对，保留原引用和解绑不要求目标在线。更新时同时匹配原关联和服务版本，拒绝覆盖并发修改。两个方向均为可选原生消息，不在处理器内反向调用 |
| 本机托管进程 | 内置 deploy 通过 `CallLocal` 调用 `local.deployment_process.v1`。请求携带 op、project_id 和已绑定的 service_id。仅 prepare 发送命令、环境与本机路径，logs 返回调用方负责关闭的日志流 | 仅限宿主授权本机执行的内置部署模块。发布、回滚前校验能力和已有绑定，执行时复核进程类型与项目。停用时状态未知，停止清理，不影响远端部署 |
| 远端主机预检与安装 | 内置 frp 用 `deploy.host_target.v1` 查询 id 对应的主机摘要，或只检查 DNS 账号。用 `deploy.host_job.v1` 传递主机标识、任务名和进程内执行回调，返回原任务快照 | 两项都只接受原生调用。仅 found 为假时允许修复悬空主机。已停用、越权、格式错误或超时不改变已有记录。提交失败不自动重试 |
| 远端机器与组网节点 | 内置 connectors 通过 `deploy.host_links.v1` 读取标识、名称、地址与组网 IP。用 `deploy.connector_target.v1` 核对命令目标和连接版本，经 `deploy.host_dial.v1` 借用已认证会话 | 缺席时保留节点，停用远端执行。连接池按宿主实例隔离，空闲 45 秒回收，执行前重新查询授权 |
| 远程访问身份 | 仅内置 remote_access 通过 `deploy.ssh_target.v1` 传主机标识与检查模式。检查只返回布尔值，拨号时经原生端口接收临时连接参数 | 拒绝本机和外部调用。拨号参数禁止 JSON 序列化，不能进入事件、备份、同步或日志，缺席时保留原弱引用 |
| 穿透巡检 | 内置 deploy 经 `frp.host_probe.v1` 传入已授权的远端 SSH 连接，FRP 返回服务端与客户端状态、版本和摘要 | 无有效的双端回执时只写入其他组件。写入时由 SQLite 保留最新穿透状态，避免并发覆盖。明确返回未安装才清除旧状态 |
| 穿透组件 | 内置 deploy 用 `frp.host_component.v1` 请求 describe 或 control。控制消息附当前 SSH 会话、组件名、动作与卸载确认。使用后由部署归还连接 | 未启用时只显示巡检事实。穿透模块验证目标、平台、确认和客户端引用，执行和删除记录均由穿透模块负责 |
| 主笔记目录 | 内置 projects 通过 `CallLocal` 调用 `notes.subtree.v1`。请求包含 `id` 和 `tree`。默认只核对目标，详情页显式请求根节点及最多六层目录 | 笔记模块核对调用身份、完整祖先链、继承锁及回收状态。响应回显标识和 `available`、`denied` 或 `missing`。拒绝时无目录、计数和标题。缺席、停用或协议异常保留项目关联，允许主动解除 |
| 笔记选择 | 前端调用 `notes.search.v1`，携带 `linkable_only=true` 和可选标题关键词，响应必须确认该筛选项 | 选择器只展示可关联的目录项。旧提供者未确认过滤时不展示结果。选择完成后项目提交仍按单个标识重新授权 |
| 双向关联查询 | 内置 refs 通过 `CallLocal` 向 `schedule.references.v1`、`assets.references.v1`、`deploy.references.v1`、`local.references.v1` 发送 `kind` 与 `id`。按 project 反查来源，按 event、todo、collection、deployment、service 查自身，日程支持按 note 反查，部署支持按 service 反查 | 各所有者最多返回 100 条摘要，只读名称、标识与必要关联。反查必须回显目标，单查必须匹配类型和标识。根对象不可见时隐藏双向结果，单一来源失败仅省略该来源。笔记继续沿用祖先保护与工具授权 |
| 素材关联名称 | 内置 assets 调用进程内 `projects.names.v1`，每次传 1 到 256 个 ids，返回标识到名称的映射 | 缺席、停用、无权或失效时保留原标识。禁止返回目录、账号和脚本 |
| 源码阅读导入 | 内置 codelab 通过 `CallLocal` 调用 `projects.local_refs.v1`。传 `choices_only=true` 列出已绑定目录的项目选项，提交时仅传 id 获取本机目录 | 选择器只显示标识和名称。目录不存在或提供者停用时拒绝导入，保留远端地址入口 |
| 本机运行 | 前端 `projects.list_scripts.v1` 由宿主标明 local 调用方，仅返回运行建议和所需脚本字段 | 不传环境变量值和执行历史。关闭弹窗或切换项目后忽略旧响应，用户已输入的命令不能被覆盖 |
| 发布意图 | 拟 `deploy.submit_release.v1` 携带计划 ID、受权目标、产物摘要、预检版本和幂等键 | 未授权拒绝，超时按键查询状态。禁用时保留草稿 |
| 搜索与周报 | 来源按关键词、范围、时间窗、游标提供脱敏结果或统计，附稳定来源 ID、时间和导航引用 | 单一来源超时返回部分结果及缺失提示，不能将未知结果记为零 |

消费方自定义本地端口和最小消息结构，适配器根据协议构造请求。提供方校验调用主体、范围、目标及版本，不能信任请求体中的授权声明。只共享协议说明与无可执行代码的测试样本，生产者、消费者分别验证。跨模块只存稳定 ID，禁止跨表查询、硬外键、级联与调用私有 HTTP 路由。

新建或更换外部引用时才解析并校验目标。保留原引用编辑其它字段时，允许目标暂不可用。模块缺失或停用时保留引用并说明原因，无权限时不显示名称、数量和摘要，明确删除时可重新绑定。发生跨模块部分成功时保存可重试回执，禁止长事务等待网络。

## 存量整改范围

1. **双向类型引用**。移除 [projects → deploy](../../modules/projects/web/src/hostLinks.tsx#L3) 及 [deploy → projects](../../modules/deploy/register.go#L10) 的 Go、TS 契约依赖。包括导航、运行时、概览、能力清单、注册和事件订阅。将旧部署路由承担的项目删除迁回项目模块，旧 URL 仅保留经授权的兼容入口。
2. **其他消费者**。[素材](../../modules/assets/project_names.go)、[源码阅读](../../modules/codelab/project_import.go)、[本机服务](../../modules/localsvc/web/src/projectPorts.ts)、[GitHub](../../modules/github/web/src/StarsView.tsx) 和 [FRP](../../modules/frp/register.go) 已移除对项目或部署契约源码的引用。FRP 用[本地消息](../../modules/frp/local_port.go)请求本机服务。删除订阅按事件来源过滤，接收者只处理自己拥有的数据。来源字段用于避免误投，发布授权仍由宿主负责。
3. **公共业务模型和私表**。[Project](../../modules/projects/project.go) 已由项目模块定义。[部署实例、产物与发布记录](../../modules/deploy/model/deployment.go)及系统服务和站点执行器已迁回部署模块。[穿透配置](../../modules/frp/model/records.go)、安装与控制脚本已迁入 FRP，原生能力由两端独立声明。[主机档案与菜单](../../modules/deploy/model/host.go)已归部署，[穿透巡检](../../modules/frp/host_probe.go)由 FRP 提供。旧版项目环境与脚本密文、部署实例密文已分别交回所有者修复。项目账号列由项目 v1 迁移补齐。后续复核旗舰存储桥接与剩余公共业务代码。用账号变更事件与项目本地处理替代宿主解绑 SQL，用来源贡献替代检索和周报 SQL。通用库只保留无业务依赖的基础能力。
4. **隔离与验证**。静态检查覆盖双向及传递路径、类型导入、动态加载、匿名导入、工作区依赖、测试工具、脚本、生成代码和二次导出。旧白名单仅用于定位欠账。分阶段收紧至零违规，并用缺席、停用、无权、失效和重复事件的独立装配测试验证。

旧的 `DeploymentSyncBridge` 已替换为项目侧 `DeploymentSyncV1` 端口和部署侧所有者适配器，双方仅交换内核同步记录和回执。详见[同步通道兼容设计](./projects-v2-sync.md)。
