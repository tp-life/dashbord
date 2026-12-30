/** 岗位训练的本地组卷规则。材料只用于匹配本人可见的预设考点，不引入外部请求、自动摘要或浏览器持久化。 */
export const jobLevels = ['实习', '初级', '中级', '高级', '负责人']
export const jobModes = ['快速专项', '技术', '算法', '项目', '系统设计', '行为', '压力', '完整多轮']
export const dimensions = ['表达结构', '技术深度', '证据与权衡']
export const jobRoles: Record<string, string> = {
  后端: '数据库写入成功但缓存失效失败，怎样保证用户最终能看到新值？',
  前端: '页面搜索请求并发返回，怎样防止旧结果覆盖新输入，又保证键盘操作流畅？',
  全栈: '用户提交订单时网络中断，前后端如何配合恢复状态并避免重复下单？',
  架构: '两个业务域需要独立发布，怎样拆分共享数据并平滑迁移旧接口？',
  运维: '灰度发布后尾延迟上升但平均值稳定，你怎样定位影响范围和决定是否回退？',
  区块链: '链上事件订阅漏报且可能重组，怎样补齐历史并保持业务状态可追溯？',
  数据工程: '实时计算遇到迟到和重复事件，如何确定窗口、重算策略和下游口径？',
  自定义: '选择该岗位最常见的技术问题，说明使用场景、关键约束和最小可行方案。',
}
const signals: [string, RegExp, string][] = [
  ['缓存', /redis|cache|缓存/i, '如果热点键同时过期，怎样控制回源并校验新旧数据的一致性？'],
  ['并发', /goroutine|并发|多线程|协程|channel/i, '一个下游持续阻塞，如何限制并发、传播取消并验证没有资源泄漏？'],
  ['数据库', /mysql|sql|数据库|索引/i, '索引上线后写延迟升高，如何建立基线并比较替代方案？'],
  ['前端性能', /react|vue|浏览器|前端/i, '列表滚动出现长任务，如何拆分渲染工作并验证改动的实际收益？'],
  ['可靠性', /kubernetes|k8s|容灾|高可用|稳定性/i, '服务出现局部故障时，如何避免重试放大并确认恢复成功？'],
  ['数据处理', /kafka|flink|数据流|消息队列/i, '下游消费积压时如何区分流量变化、数据倾斜和外部依赖问题？'],
  ['协作', /团队|管理|沟通|协作/i, '举一个跨团队目标冲突的例子。你做了什么，结果如何验证？'],
]
export type JobQuestion = { topic: string; prompt: string }
export type JobTurn = JobQuestion & { answer: string; seconds: number; voice_only?: boolean }
export type JobConfig = { role: string; level: string; mode: string; style: string; minutes: number; strict: boolean }
export type JobSession = JobConfig & { id: string; questions: JobQuestion[]; began: number }
export type JobAccess = { scope: string; sync: boolean; backup: boolean }

/** matchesFor 接收当前页面明确允许使用的文字，返回命中的固定名称。原文、片段及命中位置不会作为问题或保存参数返回。 */
export function matchesFor(text: string) {
  return signals.filter(([, match]) => match.test(text)).map(([name]) => name)
}

/** questionsFor 接收岗位、类型、已确认考点与指定问题，返回本轮问题。随机只从适用题目中抽取，完整多轮保留各阶段顺序。 */
export function questionsFor(config: JobConfig, interests: string[], specified: string, random: boolean): JobQuestion[] {
  const { mode, role, level, style } = config
  const main = jobRoles[Object.hasOwn(jobRoles, role) ? role : '自定义']
  const technical = [{ topic: '技术', prompt: main }, ...signals.filter(([name]) => interests.includes(name)).map(([topic, , prompt]) => ({ topic, prompt }))]
  const pools: Record<string, JobQuestion[]> = {
    技术: technical,
    算法: [
      { topic: '算法', prompt: '从不断到达的记录里维护前 K 个高频键。先澄清准确性要求，再写出核心步骤和复杂度。' },
      { topic: '算法', prompt: '设计一个能在常数时间读写的 LRU 缓存。更新已存在的键和容量为零时如何处理？' },
    ],
    项目: [
      { topic: '项目', prompt: '选择一次你亲自参与的交付。约束是什么，你解决了哪个具体问题，结果如何核实？' },
      { topic: '项目', prompt: '描述一次交付后的故障。哪些证据帮助你定位根因，哪些预防手段已经得到验证？' },
    ],
    系统设计: [
      { topic: '系统设计', prompt: '设计一个支持重试、去重和查询进度的异步任务系统。先给出容量假设与主要接口。' },
      { topic: '系统设计', prompt: '设计一个跨设备同步的阅读进度服务。两台设备离线修改后如何合并并告知用户？' },
    ],
    行为: [
      { topic: '行为', prompt: '回顾一次你不同意团队方案的经历。你如何收集证据、推动决策并承担结果？' },
      { topic: '行为', prompt: '临近交付才发现需求理解有分歧，你将如何协商取舍并保护用户？' },
    ],
  }
  // choose 接收非空候选数组，返回一题。使用普通随机仅供自练，选中结果固定到当前场次。
  function choose(pool: JobQuestion[]) { return pool[random ? Math.floor(Math.random() * pool.length) : 0] }
  let queue: JobQuestion[]
  if (mode === '完整多轮') queue = [choose(pools.项目), ...technical, choose(pools.算法), choose(pools.系统设计), choose(pools.行为)]
  else if (mode === '快速专项') queue = [choose(technical.length > 1 ? technical.slice(1) : technical)]
  else if (mode === '技术' || mode === '压力') queue = random ? [choose(technical.concat(pools.系统设计))] : technical
  else queue = [choose(pools[mode]), ...technical.slice(1)]
  // 指定题替换首题。保留岗位背景与职级要求，使非技术场次同样能按工作职责回答。
  if (specified.trim()) queue[0] = { topic: '指定题目', prompt: specified.trim() }
  const focus = level === '负责人' ? '补充团队分工、成本与长期治理。' : level === '高级' ? '补充容量边界、可观测性与回退条件。' :
    level === '中级' ? '指出一个具体的实现取舍与验证方法。' : '先把输入、预期行为和边界情况说清楚。'
  queue[0] = { ...queue[0], prompt: '请从' + role + '岗位的角度回答。\n' + queue[0].prompt + '\n' + focus }
  if (mode !== '快速专项') queue.push({ topic: '总结', prompt: '回顾本场回答，哪一个假设最需要验证？给出可执行的下一步，以及会改变你决策的证据。' })
  return queue.map(q => ({ ...q, prompt: style === '压力' ? '先用一句话给出结论，再说明失败边界。\n' + q.prompt : style === '友好' ? '可以先举一个小例子，再展开。\n' + q.prompt : style === '深挖' ? '请同时比较一个备选方案。\n' + q.prompt : q.prompt }))
}

/** followJob 接收刚结束的一轮与所选风格，返回规则追问。仅按本地词项挑选问题，永不把个人回答插入题干或发给模型。 */
export function followJob(turn: JobTurn, style: string): JobQuestion {
  const text = turn.answer
  const prompt = /回滚|回退|降级|熔断/.test(text) ? '你提到了故障保护。谁来触发它，恢复时怎样避免在两种状态间反复切换？' :
    /复杂度|O\(|空间|遍历/.test(text) ? '给一个让这个复杂度达到最坏情况的输入。内存减半时怎么调整？' :
      /缓存|一致性|数据库/.test(text) ? '假设一次写在中途失败，具体列出可能观察到的两种状态和恢复步骤。' :
        /\d/.test(text) ? '你给出了数字。基线、样本规模与观测窗口是什么？怎样排除其他因素？' :
          '请给出一个会推翻刚才结论的反例，并说明怎样在实践中验证。'
  return { topic: '追问 · ' + turn.topic, prompt: style === '压力' ? '资源只剩一半。' + prompt : prompt }
}

/** jobTime 接收非负秒数，返回分秒字符串。只负责显示，不以页面刷新次数累计时长。 */
export function jobTime(seconds: number) {
  return Math.floor(seconds / 60) + '分' + String(seconds % 60).padStart(2, '0') + '秒'
}
