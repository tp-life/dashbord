// 系统设计自练采用六个可自由切换的阶段。新推演与复制方案始终生成独立编号，暂存内容仅在本页，主动确认后进入敏感面试历史。
import { useEffect, useRef, useState } from 'react'
import { api, Card, Notice, Page, PageHeader } from './runtime'
import { newID, errText } from './shared'
import type { PracticeInterview } from './api'
import type { JobAccess } from './jobModel'
import { keys, parameters, questions, readPlan, valid, type DesignPlan, type Key, type Note } from './designModel'
import { DesignCapacity } from './DesignCapacity'
import { DiagramPreview } from './DiagramPreview'
import { DesignGraph, DesignRisks, sampleDiagram } from './DesignGraph'

const phases = ['需求澄清', '容量估算', 'API 与数据', '总体架构', '核心深挖', '总结复盘']
type Props = {
  seed?: PracticeInterview; topics: { title: string }[]
  saved: (iv: PracticeInterview) => void; back: () => void
}

/** DesignStudy 接收可选原方案、预设题目和导航回调，返回编辑页。工作区切换关闭页面，保存失败保留输入和重试编号。 */
export function DesignStudy({ seed, topics, saved, back }: Props) {
  const [id] = useState(newID)
  const [topic, title] = useState(seed?.topic || '')
  const [plan, setPlan] = useState<DesignPlan>(() => readPlan(seed?.report || '') ||
    { version: 1, inputs: {}, notes: {}, diagram: '', positions: {} })
  const [raw, numbers] = useState<Partial<Record<Key, string>>>(() =>
    Object.fromEntries(Object.entries(plan.inputs).map(([k, v]) => [k, String(v)])))
  const [step, go] = useState(0)
  const [access, grant] = useState<JobAccess>()
  const [revision, refresh] = useState(0)
  const [busy, wait] = useState(false)
  const [error, fail] = useState('')
  const scope = useRef('')
  const request = useRef<AbortController | null>(null)
  const invalid = keys.filter(k => raw[k]?.trim() && !valid(k, plan.inputs[k]))
  const ready = !!topic.trim() && !!plan.notes.scope?.trim() && !invalid.length && !!access
  useEffect(() => {
    const ctl = new AbortController()
    fail(''); grant(undefined)
    api<JobAccess>('/api/practice/interviews/review-access', { cache: 'no-store', signal: ctl.signal }).then(value => {
      if (ctl.signal.aborted) return
      if (scope.current && scope.current !== value.scope) { back(); return }
      scope.current = value.scope
      grant(value)
    }).catch(e => { if (!ctl.signal.aborted) fail(errText(e, '无法核对面试授权')) })
    return () => ctl.abort()
  }, [revision])
  useEffect(() => () => request.current?.abort(), [])

  /** input 接收估算项和文本，无返回值。清空或非法输入要立即撤掉旧数值，避免图表继续引用已失效的假设。 */
  function input(key: Key, value: string) {
    numbers({ ...raw, [key]: value })
    const inputs = { ...plan.inputs }
    const n = Number(value)
    if (/^(?:\d+\.?\d*|\.\d+)$/.test(value.trim()) && valid(key, n)) inputs[key] = n
    else delete inputs[key]
    setPlan({ ...plan, inputs })
  }

  /** note 接收阶段字段名，返回可编辑的纯文本笔记。未填项目允许以后在新版本补齐，工作区不会自动上传。 */
  function note(key: Note) {
    const [label, hint] = questions[key]
    return <label className="block space-y-1">{label}
      <textarea aria-label={label} autoComplete="off" spellCheck={false} className="ui-textarea w-full" rows={4}
        placeholder={hint} value={plan.notes[key] || ''} maxLength={2000}
        onChange={e => setPlan({ ...plan, notes: { ...plan.notes, [key]: e.target.value } })} />
    </label>
  }

  /** save 无参数，异步保存本次确认的方案，无业务返回值。防止重复点击，授权不一致时禁止后台自动重试。 */
  async function save() {
    if (!ready || !access || request.current) return
    const ctl = request.current = new AbortController()
    wait(true); fail('')
    try {
      const next = await api<PracticeInterview>('/api/practice/interviews/design-review', {
        method: 'POST', signal: ctl.signal, timeoutMs: 15000, headers: { 'X-Practice-Scope': access.scope },
        body: JSON.stringify({ id, topic: topic.trim(), plan, sync: access.sync, backup: access.backup }),
      })
      if (!ctl.signal.aborted) saved(next)
    } catch (e) { if (!ctl.signal.aborted) fail(errText(e, '系统设计保存失败')) }
    finally { request.current = null; wait(false) }
  }
  return <Page>
    <PageHeader title="系统设计自练" description="先写约束，再核算容量与故障影响。草稿仅留在本页，保存后可复制出新方案。" actions={
      <button className="ui-btn" disabled={busy} onClick={() => { if (window.confirm('离开将丢弃本页未保存的推演，确认返回？')) back() }}>返回模拟面试</button>
    } />
    <fieldset disabled={busy} className="min-w-0 space-y-4 text-sm">
      <div className="flex flex-wrap gap-2">
        {phases.map((name, index) => <button className={'ui-btn ui-btn-sm ' + (index === step ? 'ui-btn-primary' : '')}
          aria-current={index === step ? 'step' : undefined} key={name} onClick={() => go(index)}>{index + 1} · {name}</button>)}
      </div>
      {error && <Notice tone="error">{error}</Notice>}
      <Card title={phases[step]} description={topic || '选择一道系统设计题，或自拟主题'}>
        <div className="min-w-0 space-y-4">
          {step === 0 && <>
            <label className="block">设计题目<input className="ui-input w-full" aria-label="设计题目" list="design-topics" maxLength={100}
              autoComplete="off" value={topic} onChange={e => title(e.target.value)} placeholder="例如，设计一个订单查询系统" /></label>
            <datalist id="design-topics">{topics.map(t => <option key={t.title} value={t.title} />)}</datalist>
            {note('scope')}
          </>}
          {step === 1 && <>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
              {keys.map(k => {
                const [label, unit, min, max, whole] = parameters[k]
                return <label key={k} className="block">{label} · {unit}
                  <input aria-label={label} className="ui-input w-full" inputMode={whole ? 'numeric' : 'decimal'} maxLength={22}
                    value={raw[k] || ''} placeholder="待补" autoComplete="off" onChange={e => input(k, e.target.value)} />
                  {invalid.includes(k) && <span className="text-tone-error">{min} 至 {max}{whole ? ' 之间的整数' : ' 之间的数值'}</span>}
                </label>
              })}
            </div>
            {note('source')}
            <DesignCapacity input={plan.inputs} />
          </>}
          {step === 2 && <>{note('api')}{note('domain')}{note('aggregate')}{note('events')}</>}
          {step === 3 && <>
            <p>时序、类、状态、实体关系和架构等图可按需打开本机 Mermaid 预览。拖拽和自动单点分析适用于基础流程图 · 首行 flowchart LR 或 TD，每行可写一个节点或连续箭头，例如 A[网关] --&gt;|下单| B[服务] --&gt; C[数据库]。支持 16 个节点与 32 条边。可拖动节点或聚焦后用方向键移动。</p>
            <textarea aria-label="Mermaid 架构图" className="ui-textarea w-full font-mono" rows={6} maxLength={4000}
              value={plan.diagram} spellCheck={false} placeholder={sampleDiagram} onChange={e => setPlan({ ...plan, diagram: e.target.value })} />
            <div className="flex flex-wrap gap-2">
              {!plan.diagram.trim() && <button className="ui-btn" onClick={() => setPlan({ ...plan, diagram: sampleDiagram, positions: {} })}>插入订单系统示例</button>}
              <button className="ui-btn" onClick={() => setPlan({ ...plan, positions: {} })}>重置布局</button>
            </div>
            {!!plan.diagram.trim() && <DiagramPreview key={plan.diagram} source={plan.diagram} />}
            <DesignGraph plan={plan} move={positions => setPlan({ ...plan, positions })} />
          </>}
          {step === 4 && <>
            <DesignCapacity input={plan.inputs} />
            <DesignRisks plan={plan} />
            {note('risk')}{note('surge')}{note('outage')}
          </>}
          {step === 5 && <>
            {note('decision')}
            <DesignSummary plan={plan} />
            {!topic.trim() || !plan.notes.scope?.trim() ? <Notice tone="warn">请先填写设计题目和需求范围。</Notice> : null}
            {!!invalid.length && <Notice tone="warn">请先更正容量估算中的标红参数。</Notice>}
            <p>确认后将题目、各阶段笔记、估算假设、图文与布局保存到面试历史。请先移除真实业务机密。不会发送给模型或作为成绩。</p>
            <div className="flex flex-wrap items-center gap-2">
              {access && <span>面试同步{access.sync ? '已开启' : '已关闭'} · 备份{access.backup ? '已开启' : '已关闭'}</span>}
              <button className="ui-btn ui-btn-sm" onClick={() => refresh(revision + 1)}>刷新授权</button>
            </div>
            <button disabled={!ready} className="ui-btn ui-btn-primary" onClick={save}>确认保存设计推演</button>
          </>}
          <div className="flex flex-wrap gap-2">
            {step > 0 && <button className="ui-btn" onClick={() => go(step - 1)}>上一步</button>}
            {step < 5 && <button className="ui-btn ui-btn-primary" onClick={() => go(step + 1)}>下一步</button>}
          </div>
        </div>
      </Card>
    </fieldset>
  </Page>
}

/** DesignSummary 接收当前及可选参照方案，返回带原始假设、公式、图文和故障预案的对比视图，缺项直接标记待补。 */
function DesignSummary({ plan, other }: { plan: DesignPlan; other?: DesignPlan }) {
  return <div className="min-w-0 space-y-3">
    <DesignCapacity input={plan.inputs} other={other?.inputs} />
    <div className={'grid min-w-0 gap-4 ' + (other ? 'xl:grid-cols-2' : 'grid-cols-1')}>
      {(other ? [plan, other] : [plan]).map((p, i) => <div key={i} className="min-w-0 space-y-3">
        {other && <strong>{i ? '对照方案' : '当前方案'}</strong>}
        <dl className="grid grid-cols-2 gap-2 text-xs">
          {keys.map(k => <div key={k}><dt className="text-muted">{parameters[k][0]}</dt>
            <dd className="break-words">{p.inputs[k] ?? '待补'} {parameters[k][1]}</dd></div>)}
        </dl>
        {p.inputs.price !== undefined && !p.notes.source?.trim() && <Notice tone="warn">价格来源待补，费用仅供试算。</Notice>}
        {!!p.diagram.trim() && <DiagramPreview key={p.diagram} source={p.diagram} />}
        <DesignGraph plan={p} />
        <DesignRisks plan={p} />
        {!!p.diagram && <details><summary>Mermaid 原文</summary><pre className="whitespace-pre-wrap break-all">{p.diagram}</pre></details>}
        {(Object.keys(questions) as Note[]).map(k => <div key={k} className="text-sm">
          <strong>{questions[k][0]}</strong><p className="whitespace-pre-wrap break-words">{p.notes[k]?.trim() || '待补'}</p>
        </div>)}
      </div>)}
    </div>
  </div>
}

/** DesignHistory 接收当前历史、同工作区列表和复制回调，返回只读方案。无法识别的历史格式降级为纯文本，不能通过页面触发脚本或模型。 */
export function DesignHistory({ active, list, copy }: { active: PracticeInterview; list: PracticeInterview[]; copy?: () => void }) {
  const [target, select] = useState('')
  const plan = readPlan(active.report)
  const options = list.filter(iv => iv.kind === 'architecture' && iv.id !== active.id)
  const other = options.find(iv => iv.id === target)
  const reference = other && readPlan(other.report)
  return <Card title={active.topic} description="系统设计自练 · 已保存的推演">
    {plan ? <div className="min-w-0 space-y-4 text-sm">
      {copy && <button className="ui-btn" onClick={copy}>基于此方案重新推演</button>}
      {!!options.length && <label className="block">对照方案
        <select aria-label="对照方案" value={other?.id || ''} className="ui-select w-full" onChange={e => select(e.target.value)}>
          <option value="">不对比</option>
          {options.map(iv => <option value={iv.id} key={iv.id}>{iv.topic} · {new Date(iv.started_at).toLocaleString()}</option>)}
        </select>
      </label>}
      {other && !reference && <Notice tone="warn">对照记录版本不兼容，请单独打开核对。</Notice>}
      <DesignSummary plan={plan} other={reference} />
    </div> : <div className="whitespace-pre-wrap break-all">当前版本无法解析，保留原文供核对。{active.report}</div>}
  </Card>
}
