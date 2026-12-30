/** 掌握度页面只显示服务端重算结果。未确认的输入暂存在表单，刷新投影不能替换已打开的复核基线。 */
import { ObjectiveFeedback, trainingGrades, type ObjectiveCheck } from './ObjectiveFeedback'
import { TutorFeedback } from './TutorFeedback'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api, Card, Field, Notice, Page, PageHeader } from './runtime'
import { errText, GRADE_LABEL, newID } from './shared'

const levels = ['未评估', 'L1 接触', 'L2 理解', 'L3 应用', 'L4 熟练', 'L5 精通']
const kinds = { quiz: '客观题作答', retell: '简答与费曼讲解', read: '阅读记录', recall: '卡片回忆', code: '算法题作答', explain: '独立讲解', project: '项目实践' }
const actions = { review: '人工复核', appeal: '申诉', withdraw: '撤回证据' }
const criteria = ['原理', '完整性', '边界', '表达', '性能', '可行性']
const prompts = ['能否说明因果关系', '是否覆盖关键步骤', '是否考虑反例与失败路径', '能否清晰传达结论', '能否解释资源开销', '是否给出可验证的落地方案']
const labels = { strength: '正确处', gap: '遗漏或限制', question: '进一步问题', answer: '参考答案', next: '下一步' }
const scores = ['遗漏', '部分正确', '通过']
type Kind = keyof typeof kinds
type Action = keyof typeof actions
type Rubric = { reviewer: string; reference: string; scores: number[]; feedback: Record<string, string>[] }
type Entry = { id: string; concept: string; scene: string; kind: Kind; at: number; body?: string; tradeoff?: string; assisted?: boolean; novel?: boolean; shared?: boolean; ref?: string }
type Revision = { id: string; seq: number; kind: Action; at: number; body?: string; rubric?: Rubric }
type Evidence = { check?: ObjectiveCheck; resolved?: boolean; entry: Entry; history: Revision[]; heads: string[]; status: string; reason: string; verified?: number; retry_original?: boolean; slug?: string; version?: string; at: number }
type Dimension = { passed: number; failed: number; last: number }
type Source = { id: string; kind: Kind; title: string; at: number; grade: string; first: boolean; independent: boolean }
// 逐级解释引用服务端重放后的根记录号。兼容尚未提供逐级明细的版本，旧响应仍显示原有摘要。
type Step = { level: number; earned: boolean; reason: string; roots: string[]; missing: string[] }
type Report = {
  steps?: Step[]
  targets: { id: string; name: string; available: boolean; scenes: string[] }[]
  concept: string; scene: string; sources: Source[]
  result: { level: number; reasons: string[]; alerts: string[]; next: string; last: number; cases: Evidence[]; memory: Dimension; understanding: Dimension; application: Dimension }
}
type Props = {
  rev: number; concept?: string; scene?: string; select: (id: string, scene?: string) => void
  train: (concept: string, scene: string, weakID?: string) => void
  goals: () => void; reload: () => void; retest: (slug: string) => void
}

/** sourceGrade 接收候选来源，按卡片、算法题和专项训练各自的评分含义返回标签，未知等级保留原值，无外部错误。 */
function sourceGrade(source: Source): string {
  const labels = source.kind === 'quiz' || source.kind === 'retell' ? trainingGrades : GRADE_LABEL
  return labels[source.grade] || source.grade
}

/** when 接收 UTC 秒，返回设备本地的短时间文本。缺少验证时间时明确显示待验证，无请求错误。 */
function when(at: number): string {
  return at ? new Date(at * 1000).toLocaleString('zh-CN', { dateStyle: 'medium', timeStyle: 'short' }) : '待验证'
}

/** RubricInputs 接收量表维度数，返回必填的评分与逐项依据。没有默认得分，避免误认通过，无外部错误。 */
function RubricInputs({ count }: { count: number }) {
  return <>
    <p className="text-xs text-muted">请如实转录人工意见。复核人由你填写，系统不验证身份。所有项目通过且未用辅助，才计入对应维度。</p>
    <Field label="复核人"><input required name="reviewer" className="ui-input" maxLength={60} /></Field>
    <Field label="复核依据（资料、验证步骤或项目版本）"><textarea required name="reference" className="ui-textarea" /></Field>
    {criteria.slice(0, count).map((name, i) => <fieldset key={name} className="grid min-w-0 gap-2 rounded-lg border border-hairline p-3 sm:grid-cols-2">
      <legend className="px-1 font-medium">{name} · {prompts[i]}</legend>
      <Field label="结论"><select className="ui-select" name={'score' + i} defaultValue="" required>
        <option value="" disabled>请判断</option>{scores.map((text, v) => <option key={text} value={v}>{text}</option>)}
      </select></Field>
      {Object.entries(labels).map(([key, title]) => <Field key={key} label={title}><textarea rows={2} required name={key + i} className="ui-textarea" /></Field>)}
    </fieldset>)}
  </>
}

/** EvidenceForm 接收当前报告、可选的预选来源类型和固定分支和操作、完成及取消回调，返回提交表单。网络失败保留正文和原操作号。 */
function EvidenceForm({ report, initialKind = 'read', change, done, cancel }: {
  initialKind?: Kind
  report: Report; change?: { item: Evidence; action: Action }; done: () => void; cancel: () => void
}) {
  const [kind, setKind] = useState<Kind>(initialKind)
  const [ref, setRef] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const retry = useRef({ content: '', id: '' })
  const action = change?.action
  const root = change?.item.entry
  const count = root?.kind === 'project' ? 6 : 4
  const source = report.sources.find(s => s.id === ref && s.kind === kind)
  /** submit 接收表单事件，异步保存证据并刷新页面。两次内容相同的提交复用标识，版本冲突保留原文供人工核对。 */
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    const data = new FormData(event.currentTarget)
    /** value 接收表单字段名，返回去除首尾空格的字符串，未填写时返回空串，无异常。 */
    const value = (key: string) => String(data.get(key) ?? '').trim()
    const payload: Record<string, unknown> = { concept: report.concept, scene: root?.scene ?? report.scene, kind: action ?? kind }
    if (change) {
      payload.root = root!.id
      payload.parents = change.item.heads
    }
    if (action === 'review') {
      const feedback = []
      const points = []
      for (let i = 0; i < count; i++) {
        points.push(Number(value('score' + i)))
        feedback.push(Object.fromEntries(Object.keys(labels).map(k => [k, value(k + i)])))
      }
      payload.rubric = { reviewer: value('reviewer'), reference: value('reference'), scores: points, feedback }
    } else if (!action && (kind === 'code' || kind === 'recall' || kind === 'quiz' || kind === 'retell')) {
      payload.ref = value('ref')
      if (source?.first && data.has('novel')) payload.novel = true
    } else {
      payload.body = value('body')
      if (data.has('tradeoff')) payload.tradeoff = value('tradeoff')
      if (data.has('assisted')) payload.assisted = true
      if (data.has('shared')) payload.shared = true
    }
    setBusy(true)
    try {
      const content = JSON.stringify(payload)
      if (content !== retry.current.content) retry.current = { content, id: newID() }
      const id = retry.current.id
      await api('/api/practice/mastery', { method: 'POST', body: JSON.stringify({ id, root: id, ...payload }) })
      done()
    } catch (e) { setError(errText(e, '保存失败，请检查记录后重试')) }
    finally { setBusy(false) }
  }
  return <form className="mt-3" onSubmit={submit}>
    <fieldset className="min-w-0 space-y-3 text-sm" disabled={busy}>
      <p className="text-xs text-muted">保存后随学习数据同步和备份。请勿填写面试原文、凭据或私有代码。</p>
      {!action && <Field label="证据来源"><select className="ui-select" value={kind} onChange={e => { setKind(e.target.value as Kind); setRef('') }}>
        {Object.entries(kinds).map(([id, text]) => <option key={id} value={id}>{text}</option>)}
      </select></Field>}
      {action === 'review' ? <RubricInputs count={count} /> : action ? <>
        {action === 'withdraw' && <p>撤回后保留历史，永久停止计分。需要更正时请另行提交。</p>}
        <Field label={actions[action] + '理由'}><textarea name="body" required className="ui-textarea" /></Field>
      </> : kind === 'code' || kind === 'recall' || kind === 'quiz' || kind === 'retell' ? <>
        <Field label="关联已保存的记录"><select className="ui-select w-full" name="ref" required value={source?.id ?? ''} onChange={e => setRef(e.target.value)}>
          <option value="">请选择原始记录</option>
          {report.sources.filter(s => s.kind === kind).map(s => <option key={s.id} value={s.id}>{s.title} · {when(s.at)} · {sourceGrade(s)}{s.independent && ' · 独立通过'}</option>)}
        </select></Field>
        {!report.sources.some(s => s.kind === kind) && <p>暂无可关联的记录。请先完成{kind === 'code' ? '一次算法题练习' : kind === 'recall' ? '一次普通卡片回忆' : '一次未关联目标的专项训练'}。</p>}
        {kind === 'code' && source?.first && <label key={ref} className="flex gap-2"><input type="checkbox" name="novel" />我确认首次作答前未见过这道变式</label>}
      </> : <div key={kind} className="space-y-3">
        <Field label={kind === 'read' ? '读了什么' : kind === 'explain' ? '合上资料后，用自己的话解释原理与边界' : '项目交付物、版本与验收结果'}><textarea required rows={4} name="body" className="ui-textarea" /></Field>
        {kind === 'project' && <Field label="候选方案与取舍"><textarea required name="tradeoff" className="ui-textarea" /></Field>}
        {kind !== 'read' && <label className="flex gap-2"><input type="checkbox" name="assisted" />使用过提示、资料或 AI 辅助</label>}
        {kind === 'explain' && <label className="flex gap-2"><input name="shared" type="checkbox" />同一知识点的所有场景共用这次定义讲解</label>}
      </div>}
      {error && <Notice tone="error">{error}</Notice>}
      <div className="flex gap-2"><button className="ui-btn ui-btn-primary" type="submit">{busy ? '保存中…' : action ? '确认' + actions[action] : '保存证据'}</button>
        <button type="button" className="ui-btn" onClick={cancel}>取消</button></div>
    </fieldset>
  </form>
}

/** RevisionDetails 接收复核修订及是否仍是当前意见，返回逐项得分和反馈。申诉和撤回只展示理由，无外部错误。 */
function RevisionDetails({ row, current }: { row: Revision; current: boolean }) {
  const rubric = row.rubric
  return <details className="rounded-lg border border-hairline p-2">
    <summary className="cursor-pointer">第 {row.seq} 版 · {actions[row.kind]} · {when(row.at)} {current && ' · 当前'} {rubric && ' · ' + rubric.reviewer + ' · ' + rubric.scores.filter(v => v === 2).length + '/' + rubric.scores.length + ' 项通过'}</summary>
    {row.body && <p className="whitespace-pre-wrap">{row.body}</p>}
    {rubric && <>
      <p className="my-2 whitespace-pre-wrap">复核依据 · {rubric.reference}</p>
      {rubric.feedback.map((item, i) => <section key={i} className="border-t border-hairline py-2">
        <h4 className="font-medium">{criteria[i]} · {scores[rubric.scores[i]]}</h4>
        {Object.entries(labels).map(([key, label]) => <p key={key} className="whitespace-pre-wrap"><span className="text-muted">{label} · </span>{item[key]}</p>)}
      </section>)}
    </>}
  </details>
}

/** EvidenceRow 接收单次提交、所属报告及刷新、复测回调，返回原始记录和修订历史。操作时冻结父版本，冲突需重新核对。 */
function EvidenceRow({ item, report, reload, retest, train }: Pick<Props, 'reload' | 'retest' | 'train'> & { item: Evidence; report: Report }) {
  const [change, setChange] = useState<{ item: Evidence; action: Action }>()
  const e = item.entry
  const manual = e.kind === 'retell' || e.kind === 'explain' || e.kind === 'project'
  const source = report.sources.find(s => s.kind === e.kind && s.id === e.ref)
  const locked = item.status === 'withdrawn' || item.status === 'incomplete'
  return <article id={'practice-evidence-' + e.id} tabIndex={-1} className="min-w-0 scroll-mt-20 space-y-2 break-words rounded-lg px-1 py-4 text-sm focus:outline focus:outline-2 focus:outline-accent">
    <div className="flex flex-wrap items-center justify-between gap-1">
      <h3 className="font-medium">{kinds[e.kind]} · {item.reason}</h3>
      <span className="text-xs text-muted">{when(item.at)} · {e.scene}{e.shared && ' · 跨场景共享'}</span>
    </div>
    {item.verified && ['passed', 'failed'].includes(item.status) && <p className="text-xs text-muted">验证时间 · {when(item.verified)}</p>}
    {source && <p>{source.title} · {sourceGrade(source)}{e.novel && ' · 自报陌生变式'}{item.version && ' · 题目版本 ' + item.version.slice(0, 10)}</p>}
    {e.body && <p className="whitespace-pre-wrap">{e.body}</p>}
    {item.check && <ObjectiveFeedback check={item.check} />}
    {item.resolved && <p className="text-xs text-muted">已通过独立复测，保留这次原始结果。</p>}
    {e.tradeoff && <p className="whitespace-pre-wrap">方案取舍 · {e.tradeoff}</p>}
    {e.assisted && <p className="text-muted">使用过辅助，需另做一次独立提交。</p>}
    {[...item.history].reverse().map(row => <RevisionDetails key={row.id} row={row} current={item.heads.includes(row.id)} />)}
    {change ? <EvidenceForm report={report} change={change} cancel={() => setChange(undefined)} done={() => { setChange(undefined); reload() }} /> : !locked && <div className="flex flex-wrap gap-2">
      {(e.kind === 'explain' || e.kind === 'project') && <TutorFeedback source={{ kind: e.kind, id: e.id, heads: item.heads }}
        excerpt={e.scene + '\n' + (e.body ?? '') + (e.tradeoff ? '\n方案取舍 · ' + e.tradeoff : '')} />}
      {manual && <button className="ui-btn ui-btn-sm" onClick={() => setChange({ item, action: 'review' })}>{item.heads.length > 1 ? '合并意见并复核' : item.history.length ? '重新评分' : '人工复核'}</button>}
      {manual && item.history.length > 0 && item.status !== 'appeal' && <button className="ui-btn ui-btn-sm" onClick={() => setChange({ item, action: 'appeal' })}>申诉</button>}
      {(e.kind === 'quiz' || e.kind === 'retell') && report.targets.some(t => t.id === report.concept && t.available) &&
        <button className="ui-btn ui-btn-sm" onClick={() => train(report.concept, report.scene, item.retry_original ? e.ref : undefined)}>
          {item.retry_original ? '原题复测' : '同场景训练'}
        </button>}
      {item.slug && <button className="ui-btn ui-btn-sm" onClick={() => retest(item.slug!)}>独立复测</button>}
      <button className="ui-btn ui-btn-ghost ui-btn-sm" onClick={() => setChange({ item, action: 'withdraw' })}>撤回证据</button>
    </div>}
  </article>
}

const filters = ['全部', '记忆', '理解', '应用', '待复核', '需复测', '暂未计入'] as const
type Filter = typeof filters[number]

/** matches 接收一条证据和筛选名称，返回是否展示，无外部错误。维度保留失败记录，待复核只列可人工处理的主观题。 */
function matches(item: Evidence, filter: Filter): boolean {
  const kind = item.entry.kind
  switch (filter) {
    case '全部': return true
    case '记忆': return kind === 'quiz' || kind === 'recall'
    case '理解': return kind === 'explain' || kind === 'retell'
    case '应用': return kind === 'code' || kind === 'project'
    case '待复核': return ['explain', 'retell', 'project'].includes(kind) && ['pending', 'appeal', 'conflict'].includes(item.status)
    case '需复测': return !item.resolved && ['failed', 'assisted'].includes(item.status)
    case '暂未计入': return ['withdrawn', 'missing', 'future', 'incomplete', 'duplicate'].includes(item.status) || (kind === 'code' && item.status === 'pending')
  }
}

/** MasterySteps 接收五级解释、当前证据、定位回调及可选补录入口，返回逐级依据和剩余条件。
 * 展示当前仍然有效的原始提交与核对时间。缺失的引用不猜测替代来源，提示刷新。 */
function MasterySteps({ steps, report, locate, add }: {
  steps: Step[]; report: Report; locate: (id: string) => void; add?: (kind: Kind) => void
}) {
  const [selected, choose] = useState<number>()
  const current = steps.find(step => step.level === (selected ?? report.result.level)) ?? steps[0]
  const cases = new Map(report.result.cases.map(item => [item.entry.id, item]))
  // L5 可能只缺讲解。先补未满足的前提，避免把早于熟练的项目误当成升级证据。
  const action = current.level === 5 && !steps.find(s => s.level === 4)?.earned ? 4
    : current.level === 5 && !steps.find(s => s.level === 2)?.earned ? 2 : current.level
  const kind: Kind = action === 1 ? 'read' : action === 2 ? 'explain' : action === 5 ? 'project' : 'code'
  return <section aria-label="逐级判定依据" className="space-y-3">
    <div className="grid grid-cols-3 gap-1.5 sm:grid-cols-5">
      {steps.map(step => <button key={step.level} aria-pressed={current.level === step.level}
        onClick={() => choose(step.level)} className={'rounded-lg border px-1 py-2 text-sm ' +
          (current.level === step.level ? 'border-accent bg-accent/10 text-accent' : 'border-hairline')}>
        <span className="block font-medium">{levels[step.level]}</span>
        <span className="text-xs">{step.earned ? '已满足' : '待验证'}</span>
      </button>)}
    </div>
    <div className="space-y-2 break-words rounded-lg border border-hairline p-3 text-sm" aria-live="polite">
      <h3 className="font-medium">{levels[current.level]} · {current.earned ? '已满足' : '待验证'}</h3>
      {current.earned && <p>{current.reason}</p>}
      {current.roots.map(id => {
        const item = cases.get(id)
        if (!item) return <p key={id}>引用记录暂不可用，请刷新后核对。</p>
        const e = item.entry
        // L4 跨日判定使用 UTC，另列日期供本地时间恰好跨日的用户核对。L1 不把活动时间解释为验证时间。
        return <button className="block w-full rounded-md border border-hairline p-2 text-left" key={id} onClick={() => locate(id)}>
          <span className="text-accent">查看{kinds[e.kind]}{item.slug && ' · ' + item.slug} →</span>
          <span className="block text-xs text-muted">{e.scene}{e.shared && ' · 共享讲解'} · {current.level === 1 ? '活动 ' + when(item.at) : '验证 ' + when(item.verified ?? 0)}
            {e.kind === 'code' && current.level >= 4 && ' · 作答日 ' + new Date(item.at * 1000).toISOString().slice(0, 10) + ' UTC'}</span>
        </button>
      })}
      {current.missing.length > 0 && <ul className="list-inside list-disc">{current.missing.map(gap => <li key={gap}>{gap}</li>)}</ul>}
      {add && !current.earned && <button className="ui-btn ui-btn-sm" onClick={() => add(kind)}>{kind === 'code' ? '关联算法题作答' : '添加' + kinds[kind]}</button>}
    </div>
    <p className="text-xs text-muted">只共享明确标记的讲解。每个来源只计一次，辅助与待审记录不计入通过数。</p>
  </section>
}

/** ApplicationRate 接收本场景的服务端应用维度、完整证据和原提交定位回调，返回独立完成率及排除明细。
 * 这里只解释已重放的结果，不使用当前筛选列表重新评分。无有效分母时显示待验证，旧客户端未知状态也可核对原始原因。 */
function ApplicationRate({ dimension, cases, locate }: {
  dimension: Dimension; cases: Evidence[]; locate: (id: string) => void
}) {
  const entries = cases.filter(item => matches(item, '应用'))
  const verified = dimension.passed + dimension.failed
  const excluded = entries.filter(item => item.status !== 'passed' && item.status !== 'failed')
  const reasons = new Map<string, Evidence[]>()
  for (const item of excluded) {
    const label = item.reason || '尚未取得有效验证'
    const group = reasons.get(label) ?? []
    group.push(item)
    reasons.set(label, group)
  }
  // 只对通过或失败已有明确结论的独立尝试计算比例。保留分子和分母，防止舍入后的百分比掩盖极小样本。
  const rate = verified ? (100 * dimension.passed / verified).toLocaleString('zh-CN', { maximumFractionDigits: 1 }) + '%' : '待验证'
  return <details className="mb-4 rounded-lg border border-hairline p-3 text-sm">
    <summary className="cursor-pointer font-medium">应用独立完成率 · {rate} · 已核实 {verified} 次 · 排除 {excluded.length} 条</summary>
    <div className="mt-2 space-y-2">
      <p>本知识点在当前场景共关联 {entries.length} 条算法作答与项目证据。独立通过 {dimension.passed} 次，验证未通过 {dimension.failed} 次。每次独立复测单独计算，同一次作答重复关联只计一次。</p>
      {!verified && <p className="text-muted">暂无独立验证结果。请关联已运行用例的作答，或提交项目并完成人工复核。</p>}
      {[...reasons].map(([reason, group]) => <details key={reason}>
        <summary className="cursor-pointer break-words">{reason} · {group.length} 条</summary>
        {group.map(item => <button key={item.entry.id} type="button" className="block w-full break-words py-1 text-left text-accent"
          onClick={() => locate(item.entry.id)}>查看{kinds[item.entry.kind]} {item.slug} · {when(item.at)}</button>)}
      </details>)}
    </div>
  </details>
}

/** MasteryReport 接收已选报告与导航、重读回调，返回按使用场景独立的维度与提交列表。切换场景前不会持久化空白场景。 */
function MasteryReport({ report, select, reload, retest, train }: Pick<Props, 'select' | 'reload' | 'retest' | 'train'> & { report: Report }) {
  const [adding, setAdding] = useState<Kind>()
  const [filter, setFilter] = useState<Filter>('全部')
  const [focus, locate] = useState<string>()
  // 先解除筛选，再在提交到页面后定位，避免焦点落入隐藏区域。切换筛选时保留已打开的复核草稿和原父版本。
  useEffect(() => {
    if (!focus) return
    const element = focus === 'form' ? document.querySelector<HTMLElement>('#practice-add-evidence select') : document.getElementById('practice-evidence-' + focus)
    element?.focus({ preventScroll: true })
    element?.scrollIntoView({ block: 'center' })
    locate(undefined)
  }, [focus])
  const [scene, setScene] = useState('')
  const m = report.result
  const target = report.targets.find(t => t.id === report.concept)!
  const dimensions: [string, Dimension][] = [['记忆 · 卡片与客观题', m.memory], ['理解 · 讲解复核', m.understanding], ['应用 · 作答与项目', m.application]]
  return <>
    <Card title={levels[m.level] + ' · ' + target.name} description={'最近验证 · ' + when(m.last)}>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="知识点"><select className="ui-select max-w-full" value={report.concept} onChange={e => select(e.target.value)}>
          {report.targets.map(t => <option key={t.id} value={t.id}>{t.name} · {t.id.slice(0, 8)}</option>)}
        </select></Field>
        <Field label="使用场景"><select className="ui-select" value={report.scene} onChange={e => select(report.concept, e.target.value)}>
          {target.scenes.map(s => <option key={s}>{s}</option>)}
        </select></Field>
      </div>
      {target.available && <form className="mt-2 flex gap-2" onSubmit={e => { e.preventDefault(); if (scene.trim()) select(report.concept, scene.trim()) }}>
        <input className="ui-input min-w-0 flex-1" maxLength={80} aria-label="新使用场景" placeholder="例如，后端服务排障" value={scene} onChange={e => setScene(e.target.value)} />
        <button className="ui-btn" disabled={!scene.trim()}>切换到新场景</button>
      </form>}
      <div className="my-4 grid gap-2 sm:grid-cols-3">
        {dimensions.map(([name, d]) => <div key={name} className="rounded-lg border border-hairline p-3">
          <p className="text-xs text-muted">{name}</p>
          <p className="my-1 text-sm font-medium">{d.passed + d.failed ? '通过 ' + d.passed + ' · 未通过 ' + d.failed : '待验证'}</p>
          {d.last > 0 && <p className="text-xs text-muted">{when(d.last)}</p>}
        </div>)}
      </div>
      <ApplicationRate dimension={m.application} cases={m.cases} locate={id => { setFilter('全部'); locate(id) }} />
      {report.steps?.length ? <MasterySteps steps={report.steps} report={report}
        locate={id => { setFilter('全部'); locate(id) }}
        add={target.available && !adding ? kind => { setAdding(kind); locate('form') } : undefined} /> :
        <ul className="list-inside list-disc text-sm">{m.reasons.map(reason => <li key={reason}>{reason}</li>)}</ul>}
      {m.alerts.map(text => <Notice key={text}>{text}</Notice>)}
      <p className="mt-3 text-sm font-medium">{target.available ? '下一步 · ' + m.next : '目标已移除，保留历史与复核入口。'}</p>
      {target.available && <button className="ui-btn ui-btn-sm mt-2" onClick={() => train(report.concept, report.scene)}>在此场景训练</button>}
    </Card>
    <Card title={'证据与复核 · ' + m.cases.length} description="按原始学习时间排序。复核、申诉和撤回均保留旧版。">
      {target.available && (adding ? <div id="practice-add-evidence"><EvidenceForm initialKind={adding} report={report} done={() => { setAdding(undefined); setFilter('全部'); reload() }} cancel={() => setAdding(undefined)} /></div> :
        <button className="ui-btn ui-btn-primary" onClick={() => setAdding('read')}>添加学习证据</button>)}
      <div role="group" aria-label="证据筛选" className="mt-3 flex flex-wrap gap-1">
        {filters.map(name => <button key={name} className={'ui-btn ui-btn-sm ' + (name === filter ? 'ui-btn-primary' : '')}
          aria-pressed={filter === name} onClick={() => setFilter(name)}>{name} · {m.cases.filter(item => matches(item, name)).length}</button>)}
      </div>
      {!m.cases.some(item => matches(item, filter)) && <p className="mt-3 text-sm text-muted">{filter === '全部' ? '当前场景暂无学习证据。' : '当前筛选没有对应记录。'}</p>}
      <div className="divide-y divide-hairline">{m.cases.map(item => <div key={item.entry.id} hidden={!matches(item, filter)}>
        <EvidenceRow item={item} report={report} reload={reload} retest={retest} train={train} />
      </div>)}</div>
    </Card>
  </>
}

/** MasteryView 接收刷新序号、目标场景及导航回调，返回只读投影与录入入口。迟到的旧请求被忽略，读取失败可重试。 */
export function MasteryView({ rev, concept, scene, select, reload, retest, train, goals }: Props) {
  const [loaded, setLoaded] = useState<{ key: string; report: Report }>()
  const [error, setError] = useState('')
  const key = new URLSearchParams({ concept: concept || '', scene: scene || '' }).toString()
  const report = loaded?.key === key ? loaded.report : undefined
  useEffect(() => {
    let stale = false
    setError('')
    api<Report>('/api/practice/mastery?' + key).then(data => {
      if (stale) return
      if (!concept && data.concept) select(data.concept, data.scene)
      else setLoaded({ key, report: data })
    }).catch(e => { if (!stale) setError(errText(e, '读取掌握度失败')) })
    return () => { stale = true }
  }, [key, rev, concept, select])
  return <Page>
    <PageHeader title="知识点掌握度" description="按实际证据分开查看记忆、理解与应用。路线完成度和学习时长不参与评级。" />
    {error && <Notice tone="error">{error} <button className="underline" onClick={reload}>重试</button> <button className="underline" onClick={() => select('')}>重选知识点</button></Notice>}
    {!report && !error && <div className="ui-skeleton h-40 rounded-xl" />}
    {report && (report.concept ? <MasteryReport key={report.concept + '/' + report.scene} report={report} train={train} select={select} reload={reload} retest={retest} /> :
      <Card title="先给路线步骤添加知识点" description="可复制目标模板，或编辑现有路线，填写知识点并保存。">
        <button className="ui-btn ui-btn-primary" onClick={goals}>打开学习目标</button>
      </Card>)}
  </Page>
}
