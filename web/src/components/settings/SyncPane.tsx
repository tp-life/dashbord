/** 宿主同步设置列出各模块实际保存的内容和仅限本机的例外，具体读写由模块适配器负责。 */
import { lazy, Suspense, useCallback, useEffect, useState } from 'react'
import { AlertTriangle, Loader2 } from 'lucide-react'
import { SyncSettingsPane, type SyncModuleCopy, type SyncPaneCopy, type SyncSettings } from '@workbench/shell/settings'
import type { SettingsPaneProps } from '@workbench/shell'
import { api } from '../../api'
import { LocalRestoreCard } from './LocalRestoreCard'
import { RestoreReviewDialog } from './RestoreReviewDialog'
import { restoreCancelled } from '../../shell/restoreReview'
import { Dialog, Notice, Pill, Segmented } from '@workbench/ui'
import { useLiveEvent } from '@workbench/shell'

/** 工作台同步设置页。宿主维护模块说明、文件概览和冲突入口，内核负责通用同步交互。 */
const BookFilesOverviewPanel = lazy(() => import('@workbench-modules/rss/books/Settings').then((m) => ({ default: m.BookFilesOverviewPanel })))

export const SYNC_MODULE_COPY: SyncModuleCopy[] = [
  { key: 'notes', title: '笔记', include: '人工确认保存的项目报告与反思、项目知识模板生成的页面、架构决策草稿与正文内的任务标识、采纳原文及其替代链接、笔记树与页面顺序、标题、标签、置顶（含批量管理的变更）、正文（含受控段落锚点与实时引用，分别合并：一端排序或改标签、另一端改正文不会产生冲突副本）、流程图/架构图/关系图画板（含加密画板密文与内置贴图）、锁定笔记密文、AI 排除标记、单篇笔记增量摘要、排版外观、专注写作选项（宽度、字号、行高、打字机、段落聚焦及统计）、每日笔记目录名与闪记模板（每日笔记按日期固定 ID，多端同日追加合并为同一篇）、回收站（30 天）、分平台笔记快捷键、分端阅读进度与访问统计（含清空代次与隐私开关）、自定义智能视图、统一收件箱条目与整理动作、受管附件元信息、可选的加密原件和历史修订（均默认关闭）', exclude: '决策任务的临时标题和核对版本、外部图床原件、本机离线固定状态、发布目标、双链索引（由正文重建）、附件清理的隔离区与引用登记、未提交的本机草稿及加密草稿密钥、批量管理的临时选择、当前专注窗格、本机精确光标与前进后退导航栈；整机备份独立收录本机原件与修订，缺失原件请核对清单' },
  { key: 'schedule', title: '日程与待办', include: '日程事件（含忙闲、原始时区与多提醒）、待办事项与一级子任务（含计划日、截止、估时、状态、等待跟进、周期模式与目标关联）、独立执行时间块（含锁定、安排模式、外部任务引用、确认时的来源版本、原批次时间块总数和提前释放状态）、清单分组、远期/短期目标（含权重、数值指标与验收标准）、每日计划（含规划时区、首次确认基线、日内变更、锁定重点与收工复盘）、跨端全设备稍后指令、30 天同步回收站与逻辑关联', exclude: '本机提醒弹窗与送达流水、本机稍后队列、单来源提醒扫描水位、节假日与搜索缓存（cache.db）、本机数据源授权票据与未提交草稿' },
  { key: 'projects', title: '项目与计划', include: '项目共享资料标识与逐项解除版本、已保存的交接简报模板及逐项移除版本、项目 AI 使用限制、手动确认的任务分支、完整提交标识、评审与 CI 链接、已采纳的交付请求与目标分支、任务曾用编号和清理后保留的编号、个人待办转入来源、任务排程估算与最早开始、里程碑权重、任务结束原因及结束时刻、项目组（含解散、恢复批次及永久清理后的标识与摘要）、项目元信息（含阶段、暂停前阶段、组归属、仓库标识、置顶、标签、常用链接与关联笔记）、构建/部署模板、自定义脚本（含稳定标识、子目录与置顶，改名后仍按标识保留本机变量，检测到命令正文包含明文凭据时暂停同步与备份）、部署环境（默认项更名、自定义名称与风险）、远端主机部署实例（环境归属、配置草稿、当前版本与产物摘要、最近部署/回滚时间，实例变量和内联文件随凭据开关）、工作流定义及版本（同组配置引用、步骤、依赖、产物相对路径、并发与失败策略、服务就绪时限与清理选择）、运行配置与版本历史（程序、参数、相对目录、变量名及密钥引用名、端口、前置文件、超时、成功退出码与匹配规则，不含变量值）、已确认的版本计划（版本号、提交、更新说明与发布选项）、里程碑、迭代（含周期、逐项结转决定与任务归属）、需求（含方案、验收与任务关联版本）、项目任务看板（含自定义列、列语义、卡片位置、重开去向、任务类型、说明、父子关系、估算点数、验收结果、检查项版本、跨项目依赖、阻塞和等待标记、人工越过记录及原因、已确认的议题来源、逐字段共同版本摘要、本地标签与任务计划起止日期）、已回收的项目、需求、任务、迭代和里程碑、项目回收时的成员与归属、恢复批次、永久清理的项目及成员、单独清理的需求、任务、迭代和里程碑的标识与摘要（随同步和备份保留，不含正文）（开凭据含项目和远端实例的 Docker 构建参数、默认环境变量、脚本环境变量及部署实例的环境变量/配置文件/Caddy BasicAuth 密码）。有共同基线时，项目组、项目资料、需求、任务、迭代和里程碑按字段组合并离线修改。已有基线的记录收到旧端修改时，只有能核对前序且本机未修改的名称、标题和说明会自动合入。其余字段差异可在项目页「同步冲突」中核对，文本可手动合并，项目归属可按组名与状态选择或解除。设备间用加密回执核对回收版本、项目组和成员范围、项目摘要及是否仍有关联部署或运行任务，回执不进备份。永久清理前所有已知设备须升级并重新同步，确认没有影响清理的冲突', exclude: '检索词、翻页游标与时间线视图、本机任务与里程碑变更流水、本机核对证据、未保存的复盘、归档资源统计与资料检索结果、本机风险变化明细、计划对照与来源筛选、验收说明草稿、反思和润色候选、助手选页及资料候选、授权标题、模板输入与采纳确认、助手会话、回答引用与证据缺口、提交文件候选、源码选段、提交差异、预览内容、取材范围摘要与一次性发送和导出许可、未保存的交接模板、手工交接草稿、目标目录与分层规则、授权摘录和回报核对结果、本机和目标机发布回执、目标机逐步登记与核对结果、选包时指定的 CI 运行与核对证据、本机一次性定时授权与等待状态、实例执行锁、人工启停确认与发布影响预览、限时恢复许可与维护窗、本机加密配置历史、仓库地址中的 HTTP 认证信息、密码、查询参数、片段及文件路径（若旧地址曾带凭据，请检查历史备份并轮换凭据）、浏览器未确认的项目资料、笔记关联、需求、任务、迭代、里程碑和看板位置草稿、草稿间的依赖、按本机可见任务计算的进度、依赖判定、排程资格与未确认的时间块预览、甘特图视窗及未批准的顺延预览、本机草稿密钥与拖动回执、本机路径 local_dir（目录或单文件）、本机（__local__）部署实例及其环境归属、local_service_id、部署配置、版本确认与删除的本机补登进度、所有部署实例的运行态（runtime_status/last_status_msg）、本机巡检和探活结果、版本指向核对、近期失败统计与发布日志 releases、Git 状态/工作区/Stash（含自动储藏标记、恢复预览和批准）、选行补丁与批准、临时索引、仓库锁、丢弃文件的本机恢复副本和路径、Git 历史操作批准、Reflog 与本机恢复引用（含原暂存内容）、合并与变基等操作进度、冲突清单及中止或跳过前的本机文件副本、脚本编辑与执行确认值、本机发布请求标识、输入摘要、分步回执、核实时间与授权、发布中心的临时筛选与选择、项目分页游标和目录版本、回收预检摘要、执行状态与登记进度、本地构建产物、底部控制台日志、脚本与本地 CI 时间线摘要、筛选与滚动状态、重新运行和终端批准、工作流执行检查点、进程状态、本机服务登记、实例回执、停止凭证、文件摘要及批准、运行配置的执行批准、程序路径、设备及工作树变量覆盖、临时输入、变量解析结果与运行回执、本机开发环境清单、工具版本、端口探测、虚拟环境与创建授权、本机工作树路径、编辑器选择、工作树 PORT 覆盖、进程占用与操作确认、多仓库操作的工作树预览、仓库分组、命令选择、单次批准、队列与本机回执、提交源码预览、文件历史、逐行来源、比较方向与清单、差异快照、图片及大文件临时内容、编辑器或深读定位、本机议题方向草稿、议题差异预览与平台写回授权、PR/MR 本机加密建单草稿、评论草稿、分支提示、评审差异、文件阅读位置及行定位、平台检查和保护摘要、评审预览、单次确认与平台回执、未确认的交付预览、提交扫描关联缓存、本地 CI 的单次选择、工作树与命令摘要、批准及运行结果、复盘临时样本与未保存草稿、远端 CI 运行、连续失败明细与本机延后提醒、脱敏日志、日志检索位置与诊断版本、产物摘要、比较结果与一次性重试或取消授权、PR/Issue 实时缓存（Git 平台账号已归入全局偏好）' },
  { key: 'collect', title: '收藏', include: '收藏条目（链接/文字/视频/音频/文件元数据）、页内划线锚点与批注、视频时间点、标签、网页快照、回收站、收藏转笔记与划线汇总笔记的关联', exclude: '文件内容与视频截帧图片（在收藏设置中单独开启，加密上传）、全文索引、本机的链接检查结果、本机文件下载状态、视图偏好与快捷键、快照的 AI 摘要与译文缓存（可重新生成）、浏览器扩展的本机设置与接入令牌' },
  { key: 'assets', title: '素材中心', include: 'OSS 存储源配置（开凭据含 SecretKey）、本地逻辑卷定义、素材元数据、分组标签、素材集/项目包、版权信息、时间码打点、智能筛选视图与忽略名单', exclude: '图片/音视频原始文件（保留在各自 OSS 桶或本机目录）、本机目录路径绑定、本机文件指纹与扫描状态/自动扫描间隔、缩略图/雪碧图/音频波形/相似图指纹缓存、全文索引与界面偏好' },
  { key: 'books', title: '书架', include: '阅读 · 书架的书籍信息（标题、作者、小封面、状态、标签、评分）、各设备分别记录的阅读进度、划线 / 高亮 / 划词笔记与书签、每日阅读时长；书籍原文件加密上传到同步存储的独立目录（blobs/books），其他设备在下方「书籍文件」中手动下载', exclude: '本机书库目录路径与本机文件下载状态、书内搜索与目录缓存（可重新生成）、阅读器排版偏好、AI 伴读对话；不会自动下载任何书籍文件' },
  { key: 'rss', title: '阅读', include: '订阅源（含 YouTube 视频订阅、粘贴的单条视频（YouTube / B 站）、转写学习条目（音频链接、播客单集、收藏音视频文件、经 yt-dlp 识别的其他站点视频）与推送源）、推送源文章（含正文）、收藏文章（已迁移到收藏模块，旧字段兼容同步）、稍后查看队列（文章/播客/视频）、近 30 天已读状态、文章划线与批注、订阅规则、阅读设置（含字幕显示方式、翻译目标语言与听书语速）', exclude: '普通文章 HTML 正文与正文搜索索引、AI 翻译缓存、未读简报、AI 伴读对话（体积大且两端同时追加难以合并，需要跨设备时存为笔记）、文章阅读位置（按设备记忆）、听书语音片段缓存、本机选用的浏览器朗读声音、视频字幕 / 语音转写文字稿、字幕译文与视频摘要缓存（可重新生成）、本机 yt-dlp 路径、推送接入令牌（每台设备单独生成）' },

  { key: 'hosts', title: '机器与脚本', include: '主机静态配置、分组、跳板机、主机指纹、托管密钥标识、初始化与快捷脚本（含钉选/执行方式）、机器快捷操作偏好', exclude: '删除机器会保留关联部署、发布历史和其他机器的跳板引用。不同步机器删除的本机补登进度、虚拟本机目标（__local__）及其本地部署实例、CPU/内存探活态、已装组件探测、本机 ~/.ssh/ 磁盘私钥（托管 SSH 密钥库已归入全局偏好）' },
  { key: 'proxyd', title: 'proxyd 代理', include: '订阅源、手动节点、策略组、规则、规则集、去广告、兼容域名', exclude: 'api-secret、TUN、端口、远程隧道 keyfile；服务器节点建议不勾选，以免桌面的代理配置写入服务器上的 proxyd' },
  { key: 'tailscale', title: 'Tailscale / Headscale 控制面', include: '按控制面 URL 合并的共享目录（名称、控制服务器地址、远端 Headscale 主机、默认用户；开凭据含 Headscale API Key）', exclude: '连接器开关、命令路径、sudo 权限、执行位置、本机 headscale_host=local 覆盖、当前激活控制面、节点登录态、出口节点、子网宣告与私钥' },
  { key: 'remote_access', title: '远程访问', include: '设备稳定身份、别名、收藏与排序、设备/命令分组与成员关系、连接档案（用途、协议、端口、用户名、打开方式、tmux 与显示覆盖，开凭据含档案已存密文及敏感命令模板）、每设备各用途默认档案、自定义快捷命令与内置命令改动', exclude: '服务器中转开关与目标/协议授权、本机允许保存凭据/自动剪贴板/麦克风策略、主机与证书指纹信任记录、本机私钥路径覆盖、RDP 网关（guacd）地址与运维状态、连接记录流水、运行态会话/输出缓冲/探测缓存与本机磁盘私钥' },
  { key: 'frp', title: 'FRP 服务端目录', include: '托管、接管与外部 frps 服务端目录与连接配置（开凭据含 Token、管理 API 密码与自定义扩展配置）', exclude: '本机与远端 frpc 客户端及隧道配置（防多机共享同一 frps 时发生远端端口、子域名与客户端名冲突）' },
  {
    key: 'plugins',
    title: '前端插件',
    include: '已安装插件（来源、版本、启用状态、权限授权）与插件存储数据、插件设置（开凭据含插件密钥）；其他设备需在扩展中心「下载到本机」',
    exclude: '插件安装包文件、开发目录链接的插件、标记为仅本机的数据、本机内网访问开关、插件写入日历的条目',
  },
  {
    key: 'module_data',
    title: '结构化模块数据底座',
    include: '已编译模块（ctx.collection() / ctx.blobs）与已授权扩展（ctx.db.collection()）写入的 Tier 2 结构化 JSON 文档（支持顶层字段级 HLC 离线并发无损合并；开启凭据开关时同步加密字段）及内容寻址加密 Blob（blobs/module_data）',
    exclude: '标记为 localOnly 的本机专属集合、本机 FTS5 全文检索索引（各端自动重建）及仅缓存于本机的临时 Blob',
  },
  {
    key: 'connectors',
    title: '外部连接器',
    include: '外部连接器登记：名称、地址（共享实例）或默认地址（每机一份）、清单路径、认证方式、已批准的权限、安装提示（开凭据含 Token / 密码）；托管型连接器的安装来源（GitHub 仓库 / 本地压缩包）与已安装版本。其他设备需在本机确认启用（托管型需在本机安装）后才会加载界面',
    exclude: '每台设备的启用状态与信任确认、本机地址、启动方式与服务绑定、缓存的清单与界面、待批权限、外部程序本身及其数据；托管型连接器的程序文件、Socket / 端口、每次启动生成的运行时令牌、进程 PID、运行日志与专属数据目录',
  },
  { key: 'preferences', title: '全局偏好与集成', include: '项目功能预设与单项显示设置、项目快捷键（含停用设置）、项目列表已保存视图（含阶段与发布筛选、布局、排序与列设置）、AI 模型、语音转写与听书朗读声音接口、本地听书默认音色、GitHub 与 Git 平台账号、SSH 密钥库、Cloudflare DNS、笔记图床、首页工作台布局与侧栏固定/排序、每周回顾设置、日程设置（规划时区、每周可安排窗口与单日覆盖、负载与块约束、提醒投递与免打扰、跨端保存筛选视图、快捷键与显示偏好）、每日规划偏好与个人记忆条目/画像、远程访问终端与桌面全局默认偏好（开凭据含 API Key / Token / 托管私钥 / 加密笔记解锁密码）', exclude: '项目临时搜索词、折叠组、勾选项和返回位置、面板登录密码、本机 sudo 密码、托管密钥删除及 Git 账号解绑的本机补登进度、同步自身配置、功能模块开关（按设备独立）、本地托管 AI 模型（权重、原生运行库、启停与空闲释放策略、音频缓存）、每周回顾/每日规划/晨间简报的本机自动生成开关与简报音频缓存、MCP 本机启用开关/令牌/调用审计日志、推送订阅/Webhook/免打扰、自动化本机开关与执行日志、副驾驶本机对话历史、跨模块引用索引（cache.db 本机自动重建）' },
  { key: 'warnings', title: '自我警示', include: '警示内容、级别、场景绑定、再犯与解除记录及反思', exclude: '笔记引用索引（本机自动重建）' },
  { key: 'hot', title: '热点雷达', include: '数据源启用、排序与间隔，盯梢词/屏蔽词，默认视图与分类等设置', exclude: '热榜与历史、数据源抓取状态、AI 解读、简报与合并结果、已读状态' },
  { key: 'portfolio', title: '投资组合', include: '真实账户、交易及附件、导入冲销记录、估值与核算版本（默认关闭）', exclude: '本机隐私设置、运行状态和可重算投影。整机备份需要单独授权' },
  { key: 'practice', title: '学习', include: '分享包已导入的内容、保护点及撤销记录、成长档案移除标记、每周目标、休息日和激励偏好、学习目标及默认专注方式、路线阶段与章节、路线包导入保护点与撤销记录、资料引用及版本定位、跨来源书目整理与撤销记录、资料包导入保护点与撤销记录、标签、目标关联、普通卡片引用、复习疑问及解决状态、已确认的章节定位、媒体片段与解绑记录、片段自测题及作答、个人续学位置、媒体停点和笔记、已核对的音视频目录与章节时间、同义知识点合并与撤销、知识关系及其适用范围、手填出处、说明与修订历史、步骤与历史记录的关联、步骤归属、依赖与跳过原因、修订及冲突处理记录、每日计划与当日调度授权、专注时段、前台停留、手写批注与停点笔记（含明确加入的资料摘录与导师回答）、做题记录（含验证摘要、多错因及合并历史）、练习与复测代码草稿、参考答案、自建题单、知识卡片、卡包导入保护点与撤销记录、复习评分及更正依据、临时重练进度与撤销记录、复习策略与历次切换参数、休假及分批恢复安排、训练题版本、已开卷的算法专题题目与练习、源码研究任务与版本定位、路径笔记、闭卷复述、实测说明及归档状态、九种实验室语言已保存的题目、源码版本、用例、评阅与验证摘要、缓存项目实战阶段、模式、复盘与关联项目标识、学习内容库的普通条目、版本、学习场次与复述、学科模板版本、标签、收藏、归档及环节分项自评、英语生词与原句出处、释义笔记、归档及练习文字与自评、已确认的导入批次及撤销恢复记录、已发布变式及原作答或资料版本、行号关联、逐题确认的独立命题、抽查题序、已保存作答、分级提示与答案披露记录、多错因修订与复测、掌握度证据与复核申诉、学习报告摘要与批注、回收记录、自动报告周期、导师预算规则与模型计价设置、学习偏好（含导航分组折叠、入口置顶、隐藏与排序、今日页密度、区块顺序与显隐、打卡显示、主动提醒档位、个性化、教学方式、限额与免打扰时段）。模拟面试（含已确认的岗位题目、文字问答、口述标记、用时、自评、面试来源卡片、系统设计推演、内容库的面试与设计条目及复述）和导师长期记忆（含学习依据关联）须分别在学习设置中授权同步或备份', exclude: '分享包文件、预览与临时授权、资料原件、本机音视频、字幕与章节轨文件、试听音频、转写草稿、翻译选文与译文、未确认目录、视频截图、来源访问权限、交换文件及未确认的预览和导出授权、本机分章输入和候选结果、任务检查点及取消回执、内置题单与未开卷题库（随程序提供或可重新拉取）、算法演算输入与播放进度、源码仓库原件、未保存的路径草稿、临时调用候选和对比结果、实验室未保存的输入、SQL 临时练习库、运行日志、运行凭据与镜像环境、临时读取的项目目录、需求、验收标准和读取授权、内容库与模板未确认的草案、导入文件与下载许可、英语取词原图与整篇文章、录音、转写草稿和朗读设置、临时解法对比、每日一题与题面缓存、社区题解、未授权的面试内容、未保存的岗位训练、面试录音与未采用的转写草稿、临时简历与项目经历和招聘描述输入、本机运行结果、浏览器内的离线启动授权、离线路线、复习卡与专项题面下载、当日计划缓存与下载范围、待交专注停点、目标草稿和待交修订、未补交的卡片评分、疑问与重练步骤、专项训练操作与本机草稿副本、未保存的报告预览、本机报告任务与检查点、题包与卡包原件、媒体附件及续存分块、整轨任务草稿和未确认的导入预览、临时变式与试答、独立命题的路线或面试来源关联和出题授权、笔记写入许可、学习通知授权与投递流水、导师设备许可、逐条依据授权和临时统计推断、单次授权、本机记账身份、导师后台队列及检查点、额度占用与调用流水、未授权的导师记忆、未选用的导师提示、未确认的导师输入及结果、密钥与本机 Go 路径' },
  { key: 'codelab', title: '源码阅读', include: '阅读仓库（远程地址与版本）、全局架构导览、讲解式导读路线、进度与心得、代码笔记、AI 领读会话与历史问答、读后检验的题目与回答', exclude: '本机路径、克隆的代码与克隆进度、静态分析与仓库画像缓存、AI 探索过程原文、跳转索引、搜索结果、下载的 TypeScript 程序' },
  { key: 'devtools', title: '开发', include: 'HTTP 与 WebSocket 请求、集合、文件夹、环境与变量（密钥与敏感变量受凭据开关控制）', exclude: '本机请求历史、未保存的标签页草稿与 WebSocket 消息记录' },
  { key: 'github', title: 'GitHub', include: 'Star 仓库的标签、备注与「关注新版本」，以及跟踪的仓库设置', exclude: 'Star 列表与动态缓存（各设备从 GitHub 拉取）、GitHub 令牌（随「全局偏好」同步）' },
]

const FLAGSHIP_SYNC_COPY: Partial<SyncPaneCopy> = {
  spaceLabel: 'R2 空间',
  quotaTitle: 'R2 空间配额与保留策略',
  quotaWarning: (pct) => `云端空间占用已达 ${pct}%，建议点击「清理旧版本」释放旧快照与增量日志，避免触及 R2 10 GB 免费上限。`,
  storageTitle: '独立私有云端存储与端到端加密',
  storageDescription: '与「笔记图床」彻底分离，强制私有桶与独立 API Token，所有同步与备份载荷在本地加密后上传。',
  passphraseNote: '同步口令绝不上传云端，仅用本机 master.key 加密存放；所有设备必须输入相同口令，遗忘将无法恢复云端密文。',
  bucketPlaceholder: 'dashbord-private-sync',
  prefixPlaceholder: 'dashbord-sync',
  modulesTitle: '手动选择要同步的模块',
  credentialsDescription:
    '开启后，机器 SSH 密码、Sudo 密码、粘贴私钥、「SSH 密钥库」托管私钥、远程访问档案凭据与敏感快捷命令模板、Git 账号 PAT、项目默认环境变量与 Docker 构建参数，以及 Cloudflare / AI / GitHub / 图床密钥将经同步口令本地加密后上传；关闭时绝不上传任何密码、私钥或令牌。',
  restoreNeedsSetup: '请先完成上方独立 R2 存储与同步口令配置。',
  snapshotRestoreHint: '单独勾选项目模块可选择一个项目、任务或里程碑。先核对差异，确认后再恢复。恢复前会将所选模块的当前数据（含已有凭据）加密保存到本机数据目录的 pre-restore-backups 文件夹。副本不会上传，保存或校验失败会停止恢复。',
}

const HIDDEN_CONFLICT_TYPES = ['proxyd_pending']

interface ProxydPreviewData {
  digest?: string
  restart_required?: boolean
  counts?: Record<string, { before: number; after: number }> | null
  changed_fields?: string[] | null
  warnings?: string[] | null
  [key: string]: unknown
}

interface ProxydPendingResp {
  pending: boolean
  summary?: string
  count?: number
  updated_at?: string
  items?: { entity_type: string; entity_id: string; action: string; device_name?: string }[]
  preview?: ProxydPreviewData
  preview_error?: string
}

/** Remote proxyd changes wait here for a preview (/api/sync/proxyd/*); focus 'proxyd-preview' opens it. */
function ProxydPendingCard({ open, focusAction, onFocusHandled, onNotify }: Pick<SettingsPaneProps, 'open' | 'focusAction' | 'onFocusHandled' | 'onNotify'>) {
  const [pending, setPending] = useState<ProxydPendingResp | null>(null)
  const [dialogOpen, setDialogOpen] = useState(false)
  const [applying, setApplying] = useState(false)

  const load = useCallback(async () => {
    setPending(await api<ProxydPendingResp>('/api/sync/proxyd/pending').catch(() => ({ pending: false })))
  }, [])

  useEffect(() => {
    if (open) void load()
  }, [open, load])

  useLiveEvent((m) => {
    if (open && (m.type === 'sync.status' || m.type === 'sync.conflict' || m.type === 'sync.proxyd_pending')) void load()
  })

  useEffect(() => {
    if (!open || focusAction !== 'proxyd-preview' || pending === null) return
    if (pending.pending) setDialogOpen(true)
    onFocusHandled?.()
  }, [open, focusAction, pending, onFocusHandled])

  const apply = async () => {
    setApplying(true)
    try {
      const expectedDigest = typeof pending?.preview?.digest === 'string' ? pending.preview.digest : ''
      await api('/api/sync/proxyd/apply', {
        method: 'POST',
        body: JSON.stringify(expectedDigest ? { expected_digest: expectedDigest } : {}),
      })
      onNotify('远端 proxyd 代理配置已安全应用到本机')
      setDialogOpen(false)
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setApplying(false)
      await load()
    }
  }

  const dismiss = async () => {
    try {
      await api('/api/sync/proxyd/dismiss', { method: 'POST' })
      onNotify('已忽略待应用的 proxyd 变更')
      setDialogOpen(false)
      await load()
    } catch (e: any) {
      onNotify(e.message, true)
    }
  }

  return (
    <>
      {pending?.pending && (
        <Notice
          tone="info"
          icon={AlertTriangle}
          action={
            <button type="button" onClick={() => setDialogOpen(true)} className="ui-btn ui-btn-primary shrink-0">
              预览并应用
            </button>
          }
        >
          {pending.summary || '收到远端 proxyd 代理配置变更，等待预览确认'}
        </Notice>
      )}
    <Dialog
      open={dialogOpen}
      wide
      title="预览并应用远端 proxyd 代理变更"
      description="仅合并代理子集（订阅、手动节点、策略组、规则、规则集、去广告、兼容域名），本机 api-secret、TUN、端口与远程隧道配置保持不变。"
      onClose={() => setDialogOpen(false)}
      footer={
        <>
          <button type="button" onClick={() => void dismiss()} className="ui-btn text-muted">
            忽略本次变更
          </button>
          <button type="button" onClick={() => setDialogOpen(false)} className="ui-btn ui-btn-ghost">
            稍后决定
          </button>
          <button type="button" disabled={applying} onClick={() => void apply()} className="ui-btn ui-btn-primary">
            {applying && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            确认应用到本机 proxyd
          </button>
        </>
      }
    >
      {pending?.items && (
        <div className="space-y-3 text-[12px]">
          <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-surface">
            {pending.items.map((it, idx) => (
              <div key={idx} className="flex items-center justify-between px-3 py-2">
                <span className="font-mono text-ink">{it.entity_id}</span>
                <div className="flex items-center gap-2">
                  {it.device_name && <span className="text-muted">来自 {it.device_name}</span>}
                  <Pill tone={it.action === '删除' ? 'warn' : 'info'}>{it.action}</Pill>
                </div>
              </div>
            ))}
          </div>
          {pending.preview && (
            <div className="space-y-2.5">
              {pending.preview.counts && (
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  {Object.entries(pending.preview.counts).map(([k, c]) => (
                    <div key={k} className="flex items-center justify-between rounded-lg border border-hairline-soft bg-surface px-2.5 py-1.5">
                      <span className="text-muted">{k}</span>
                      <span className={`font-mono tabular-nums ${c.before !== c.after ? 'font-medium text-tone-warn' : 'text-body'}`}>
                        {c.before} → {c.after}
                      </span>
                    </div>
                  ))}
                </div>
              )}
              {pending.preview.changed_fields && pending.preview.changed_fields.length > 0 && (
                <div className="text-body">
                  变更字段：<span className="font-mono">{pending.preview.changed_fields.join('、')}</span>
                </div>
              )}
              {pending.preview.warnings && pending.preview.warnings.length > 0 && (
                <div className="space-y-1 text-tone-warn">
                  {pending.preview.warnings.map((w, i) => (
                    <div key={i}>· {w}</div>
                  ))}
                </div>
              )}
              {pending.preview.restart_required && (
                <div className="text-[12px] text-muted">应用后需要重启本机 proxyd 生效（当前配置会自动存入配置历史）。</div>
              )}
              <details className="rounded-lg border border-hairline-soft bg-surface">
                <summary className="cursor-pointer select-none px-3 py-1.5 text-[11px] text-muted hover:text-ink">查看完整预检 JSON</summary>
                <pre className="max-h-48 overflow-auto border-t border-hairline-soft p-3 font-mono text-[11px] text-body">
                  {JSON.stringify(pending.preview, null, 2)}
                </pre>
              </details>
            </div>
          )}
          {pending.preview_error && (
            <Notice tone="warn" icon={AlertTriangle}>
              proxyd 预览返回提示：{pending.preview_error}
            </Notice>
          )}
        </div>
      )}
    </Dialog>
    </>
  )
}

/** 展示笔记同步开关，无参数，返回设置元素。请求失败时保持旧值，不将偏好写入视作原件传输成功。 */
function NotesRevisionsSyncToggle() {
  const [syncRevs, setSyncRevs] = useState(false)
  const [syncAtts, setSyncAtts] = useState(false)
  const [busy, setBusy] = useState(false)
  const [problem,setProblem]=useState('')

  useEffect(() => {
    void api<{ sync_revisions?: boolean; sync_attachments?: boolean }>('/api/notes/settings')
      .then((s) => {
        setSyncRevs(!!s?.sync_revisions)
        setSyncAtts(!!s?.sync_attachments)
      })
      .catch(() => {})
  }, [])

  /** 更新 field（笔记同步配置键）为 next（boolean），返回 Promise<void>。读写失败保留原开关状态。 */
  const updateFlag = async (field: 'sync_revisions' | 'sync_attachments', next: boolean) => {
    setBusy(true)
    try {
      setProblem('')
      if (field === 'sync_attachments' && next) {
        const plan = await api<{count:number;bytes:number;free:number}>('/api/notes/attachments/estimate')
        const estimate = `待上传 ${plan.count} 项，约 ${(plan.bytes / 1048576).toFixed(2)} MB，剩余空间 ${(plan.free / 1048576).toFixed(2)} MB。`
        if (!window.confirm(estimate + (plan.bytes > plan.free ? '空间可能不足，未传完的文件会保留在本机。' : '') + '开启加密原件同步？')) return
      }
      const cur = await api<Record<string, unknown>>('/api/notes/settings')
      await api('/api/notes/settings', {
        method: 'PUT',
        body: JSON.stringify({ ...cur, [field]: next }),
      })
      if (field === 'sync_revisions') setSyncRevs(next)
      else setSyncAtts(next)
    } catch (error) {
      setProblem(error instanceof Error ? error.message : '无法保存笔记同步设置')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="mt-1.5 flex flex-col gap-1 text-[11px] text-muted">
      <label className="inline-flex cursor-pointer items-center gap-1.5">
        <input type="checkbox" checked={syncRevs} disabled={busy} onChange={() => void updateFlag('sync_revisions', !syncRevs)} />
        <span>实时同步历史修订（默认关闭，关闭后整机备份和模块快照仍包含修订）</span>
      </label>
      <label className="inline-flex cursor-pointer items-center gap-1.5">
        <input type="checkbox" checked={syncAtts} disabled={busy} onChange={() => void updateFlag('sync_attachments', !syncAtts)} />
        <span>加密同步附件原件（图片自动下载，其他文件按需下载或离线固定）</span>
      </label>
      {problem && <span role="alert" className="text-tone-warn">{problem}</span>}
    </div>
  )
}

function renderModuleExtra(moduleId: string, { cfg, setCfg }: { cfg: SyncSettings; setCfg: (next: SyncSettings) => void }) {
  if (moduleId === 'notes') {
    return <NotesRevisionsSyncToggle />
  }
  if (moduleId === 'proxyd') {
    return (
      <div className="mt-1.5 flex items-center gap-2">
        <span className="text-[11px] text-muted">收到远端代理变更时：</span>
        <Segmented<'preview' | 'auto'>
          value={cfg.apply_modes?.proxyd === 'auto' ? 'auto' : 'preview'}
          onChange={(v) => setCfg({ ...cfg, apply_modes: { ...cfg.apply_modes, proxyd: v } })}
          options={[
            { value: 'preview', label: '预览确认（推荐）' },
            { value: 'auto', label: '自动应用' },
          ]}
        />
      </div>
    )
  }
  if (moduleId === 'books') {
    return (
      <Suspense fallback={null}>
        <BookFilesOverviewPanel />
      </Suspense>
    )
  }
  return null
}

/** 接收设置页参数（SettingsPaneProps），返回同步面板和当前范围的恢复确认。取消恢复不显示为操作失败。 */
export function SyncPane({ open, focusAction, onFocusHandled, onNotify, onClose }: SettingsPaneProps) {
  // 接收 msg（通知内容）及 isError（错误标记），透传给宿主。取消属于用户操作，保持回调稳定以免面板重复加载。
  const notify = useCallback<SettingsPaneProps['onNotify']>((msg, isError) => {
    onNotify(msg, msg === restoreCancelled ? false : isError)
  }, [onNotify])
  return (
    <>
      <SyncSettingsPane
        open={open}
        focusRef={focusAction || undefined}
        onFocusHandled={onFocusHandled}
        onNotify={notify}
        moduleCopy={SYNC_MODULE_COPY}
        renderModuleExtra={renderModuleExtra}
        alerts={<>
          <LocalRestoreCard open={open} onNotify={onNotify} />
          <ProxydPendingCard open={open} focusAction={focusAction} onFocusHandled={onFocusHandled} onNotify={onNotify} />
        </>}
        hideConflictTypes={HIDDEN_CONFLICT_TYPES}
        onOpenConflictCopy={(copyId) => {
          window.location.hash = `#notes/${copyId}`
          onClose()
        }}
        conflictCopyLabel="查看副本笔记"
        copy={FLAGSHIP_SYNC_COPY}
      />
      <RestoreReviewDialog open={open} />
    </>
  )
}
