// 复习策略独立确认，避免普通偏好表单覆盖刚同步的排期参数。
import { PreviewTasks } from './PreviewQueue'
import { useEffect, useRef, useState } from 'react'
import { Card, Field, Notice, useLiveEvent, useShell } from './runtime'
import { practiceApi, type RetentionAdvice, type PolicyHead, type PolicyPreview, type ReviewPolicy } from './api'
import { errText } from './shared'

const algorithms = { fsrs: 'FSRS', sm2: 'SM-2', fixed: '固定周期' }

/** describe 接收策略 p，返回包含实际参数的名称。旧版只展示 SM-2，无外部错误。 */
function describe(p: ReviewPolicy): string {
  if (p.algorithm === 'fsrs') return 'FSRS · 目标保持率 ' + Math.round((p.retention ?? 0.9) * 100) + '%'
  if (p.algorithm === 'fixed') return '固定周期 · ' + p.days?.join('、') + ' 天 · 忘记后' + (p.failure === 'reset' ? '重置' : '退一档')
  return 'SM-2'
}

/** workload 接收每日数量和日期数组，返回区间总量和首次峰值。空负担不显示虚假的高峰日，无错误。 */
function workload(values: number[], dates: string[]): string {
  const days = values.slice(0, dates.length)
  let sum = 0
  for (const n of days) sum += n
  const peak = Math.max(...days)
  return sum ? sum + ' 次，峰值 ' + peak + ' 次（' + dates[days.indexOf(peak)] + '）' : '无到期复习'
}

/** Comparison 接收预览 v，返回分日负担和到期日清单。切换窗口只截取同一份预测，无请求及写入。 */
function Comparison({ v }: { v: PolicyPreview }) {
  const [window, setWindow] = useState(30)
  const dates = v.dates.slice(0, window)
  return <div className="space-y-3 text-sm">
    <p className="font-medium">{describe(v.head.policy)} → {describe(v.target)}</p>
    <p className="text-muted">按 {v.zone} 自今天起预测 {v.units} 个已评分单元。逾期项今天补齐，之后到期当天均评为“有卡顿”（good），不含新题卡，也不受每日额度限制。</p>
    {v.pending > 0 && <Notice tone="error">{v.pending} 条评分的时间在未来，暂未参与排期。请核对设备时钟。</Notice>}
    <div className="flex flex-wrap gap-2">{[7, 30, 90].map(n =>
      <button type="button" key={n} aria-pressed={window === n} className={'ui-btn ui-btn-sm ' + (window === n ? 'ui-btn-primary' : '')} onClick={() => setWindow(n)}>{n} 天</button>)}</div>
    <div className="space-y-1 tabular-nums">
      <p>当前　{workload(v.before, dates)}</p>
      <p>调整后　{workload(v.after, dates)}</p>
    </div>
    <details>
      <summary className="cursor-pointer">查看逐日负担</summary>
      <div className="mt-2 max-h-56 overflow-auto">
        <table className="w-full text-right tabular-nums">
          <thead><tr><th className="text-left">日期</th><th>当前</th><th>调整后</th><th>增减</th></tr></thead>
          <tbody>{dates.map((d, i) => <tr key={d}><td className="text-left">{d}</td><td>{v.before[i]}</td><td>{v.after[i]}</td><td>{v.after[i] - v.before[i]}</td></tr>)}</tbody>
        </table>
      </div>
    </details>
    <details>
      <summary className="cursor-pointer">下次到期日变化 · 共 {v.changes.length} 项</summary>
      <ul className="mt-2 max-h-56 space-y-2 overflow-auto">
        {v.changes.map(c => <li key={c.key} className="flex flex-wrap justify-between gap-1"><span className="break-all">{c.title}</span><span className="tabular-nums">{c.before} → {c.after}</span></li>)}
      </ul>
    </details>
    <p className="text-muted">确认后立即应用到算法题、卡片和每个挖空。已采纳的今日计划保持原样，回退时也会计入之后的评分。</p>
  </div>
}

/** PolicyHistory 接收当前版本、已保存版本、锁定状态与预览回调，返回可核对的历史列表。缺失的父修订不按时间猜测，提交沿用最新评分重算。 */
function PolicyHistory({ head, history, busy, compare }: {
  head: PolicyHead
  history: PolicyHead[]
  busy: boolean
  compare: (target: ReviewPolicy) => Promise<void>
}) {
  if (history.length < 2) return null
  // 并发切换可出现相同序号，从生效版本沿父编号追溯才能区分历史与其他设备的分支。
  const revisions = new Map(history.map(entry => [entry.id, entry] as const))
  const active = new Set<string>()
  let cursor: PolicyHead | undefined = head
  while (cursor && !active.has(cursor.id)) {
    active.add(cursor.id)
    cursor = cursor.parent ? revisions.get(cursor.parent) : undefined
  }
  return <details className="text-sm">
    <summary className="cursor-pointer">策略修订记录（{history.length}）</summary>
    <p className="mt-2 text-muted">可选择旧参数重新预览，确认后新增修订。切换时的评分数不含面试记录，排期按现在的全部有效评分重算。</p>
    <ol className="max-h-72 divide-y overflow-auto">
      {history.map(entry => <li key={entry.id} className="flex flex-wrap items-center justify-between gap-2 py-3">
        <div className="min-w-0 break-words">
          <p>修订 {entry.seq} · {entry.id === head.id ? '当前生效' : active.has(entry.id) ? '历史' : '其他分支'} · {describe(entry.policy)}</p>
          <p className="text-xs text-muted">{entry.at ? new Date(entry.at * 1000).toLocaleString() : '初始设置'} · {entry.policy.version}
            {entry.range && ` · 当时有 ${entry.range.count} 次评分`}</p>
          {entry.parent && !revisions.has(entry.parent) && <p className="text-xs text-muted">上一修订尚未同步，可使用此版本已保存的参数。</p>}
        </div>
        {entry.id !== head.id && <button type="button" className="ui-btn ui-btn-sm" disabled={busy}
          onClick={() => void compare(entry.policy)}>预览此版本</button>}
      </li>)}
    </ol>
  </details>
}

/** ReviewPolicyCard 无参数，返回独立的策略表单。同步变更使旧预览失效，网络或版本错误保留在本卡内。 */
export function ReviewPolicyCard() {
  const { notify } = useShell()
  const [history, setHistory] = useState<PolicyHead[]>([])
  const [head, setHead] = useState<PolicyHead>()
  const [blocked, setBlocked] = useState(false)
  const [waiting, setWaiting] = useState(false)
  const [algo, setAlgo] = useState<ReviewPolicy['algorithm']>('fsrs')
  const [retention, setRetention] = useState('90')
  const [days, setDays] = useState('1, 3, 7, 14, 30')
  const [failure, setFailure] = useState<'reset' | 'step'>('reset')
  const [advice, setAdvice] = useState<RetentionAdvice>()
  // 工作区仅附在本次候选上，取消或切换策略后立即释放。提交只抽取策略参数和一次预览凭据。
  const [preview, setPreview] = useState<PolicyPreview & { sourceScope?: string }>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const version = useRef(0)

  /** load 无参数，异步读取当前版本。只接受最后一次请求的响应，读取失败保留重试入口。 */
  async function load() {
    const id = ++version.current
    try {
      const result = await practiceApi.reviewPolicy()
      if (id !== version.current) return
      setWaiting(result.waiting)
      setBlocked(result.blocked)
      setHead(result.head)
      setHistory(result.history ?? [])
      if (head?.id !== result.head.id) {
        const p = result.head.policy
        setAlgo(p.algorithm)
        setRetention(String(Math.round((p.retention ?? 0.9) * 100)))
        setDays(p.days?.join(', ') ?? '1, 3, 7, 14, 30')
        setFailure(p.failure ?? 'reset')
        setPreview(undefined)
      }
    } catch (e) {
      if (id === version.current) setError(errText(e, '复习策略操作失败，请重试'))
    }
  }

  useEffect(() => { void load()
    // 卸载后使在途读取失效，避免过期响应干扰下一次打开的设置。
    return () => { version.current++ }
  }, [])
  useLiveEvent(ev => {
    if (ev.type === 'practice.changed' || ev.type === 'reset') {
      setAdvice(undefined)
      setPreview(undefined)
      void load()
    }
  })

  /** calibrate 无参数，按当前目标百分数异步请求只读统计。期间收到新评分或策略变更即忽略过期结果，失败时保留原输入。 */
  async function calibrate() {
    if (busy) return
    const id = version.current
    setBusy(true)
    setError('')
    setAdvice(undefined)
    try {
      const result = await practiceApi.retentionAdvice(Number(retention))
      if (version.current === id) setAdvice(result)
    } catch (e) {
      if (version.current === id) setError(errText(e,'暂时无法计算个人建议'))
    } finally { setBusy(false) }
  }

  // 前台预览与后台重算必须使用完全相同的算法版本和参数，否则确认凭据会指向不同的排期。
  const candidate: ReviewPolicy = algo === 'fsrs'
    ? { algorithm: algo, version: 'go-fsrs-3.3.1/default-long-term', retention: Number(retention) / 100 }
    : algo === 'fixed'
      ? { algorithm: algo, version: '1', days: days.trim().split(/[,，\s]+/).map(Number), failure }
      : { algorithm: algo, version: '1' }

  /** run 接收可选旧策略 restore，异步比较或确认。错误时清空过期凭据，禁止把旧预览重复提交。 */
  async function run(restore?: ReviewPolicy) {
    setBusy(true)
    setError('')
    try {
      if (preview) {
        const saved = await practiceApi.confirmPolicy(preview, preview.sourceScope)
        setPreview(undefined)
        notify('复习策略已更新为 ' + describe(saved.policy))
        await load()
      } else {
        const target = restore ?? candidate
        // 计算建议、预览和确认分开。预览期间若新评分到达，不能继续展示旧的负担和确认凭据。
        const id = version.current
        const result = await practiceApi.previewPolicy(target)
        if (id === version.current) setPreview(result)
        else setError('复习记录已变化，请重新预览。')
      }
    } catch (e) {
      setPreview(undefined)
      setError(errText(e, '复习策略操作失败，请重试'))
      await load()
    } finally { setBusy(false) }
  }

  // 只有当前有效参数完全相同时才禁用预览，不影响用旧参数重新评估回退。
  const unchanged = head?.policy.algorithm === algo && (algo === 'sm2' ||
    (algo === 'fsrs' && Number(retention) / 100 === head.policy.retention) ||
    (algo === 'fixed' && days.trim().split(/[,，\s]+/).map(Number).join() === head.policy.days?.join() && failure === head.policy.failure))
  return <Card title="复习策略" description={head ? '当前使用 ' + describe(head.policy) + ' · 修订 ' + head.seq : '正在读取复习策略…'}>
    <div className="space-y-4">
      {error && <Notice tone="error">{error} <button type="button" className="underline" onClick={() => { setError(''); void load() }}>重新读取</button></Notice>}
      {blocked && <Notice tone="error">检测到不兼容的学习客户端。策略变更暂存本机，请升级旧设备并在该设备保存学习偏好、完成同步。</Notice>}
      {waiting ? <p className="text-sm text-muted">正在等待首次学习同步，暂用 SM-2。同步完成后即可调整策略。</p> : head && <>
        {preview ? <Comparison v={preview} /> : <fieldset disabled={busy} className="grid min-w-0 gap-3 sm:grid-cols-2">
          <Field label="选择策略">
            <select className="ui-select" value={algo} onChange={e => { setAdvice(undefined); setAlgo(e.target.value as ReviewPolicy['algorithm']) }}>
              {Object.entries(algorithms).map(([key, text]) => <option key={key} value={key}>{text}</option>)}
            </select>
          </Field>
          {algo === 'fsrs' && <Field label="目标保持率（%）" hint="可选 70–97，默认 90。使用固定版本的长期记忆参数，目标越高通常复习越频繁。">
            <input type="number" className="ui-input" min={70} max={97} value={retention} onChange={e => { setAdvice(undefined); setRetention(e.target.value) }} />
          </Field>}
          {algo === 'fsrs' && <div className="space-y-2 text-sm sm:col-span-2">
            <button type="button" className="ui-btn ui-btn-sm" disabled={!Number.isInteger(Number(retention)) || Number(retention) < 70 || Number(retention) > 97}
              onClick={() => void calibrate()}>根据历史评分估算保持率</button>
            <p className="text-xs text-muted">仅使用启用的普通题卡，排除面试卡。两次评分至少间隔 24 小时，且预测离填写的目标不超过 10 个百分点。不会自动调整排期。</p>
            {advice && <div role="status" className="space-y-2 rounded-lg border border-hairline p-3">
              <p>{advice.units} 个单元 · {advice.samples} 次有效回忆{advice.verified > 0 && ' · 留出最近 ' + advice.verified + ' 次验证'}</p>
              {advice.samples > 0 && <p>评分前平均预测 {(advice.expected*100).toFixed(1)}% · 实际自评想起 {(advice.observed*100).toFixed(1)}%</p>}
              <p>{advice.reason}</p>
              {advice.suggested && <>
                <p className="font-medium">期望想起 {advice.target}% · 建议将排期目标设为 {advice.suggested}%</p>
                {head.policy.algorithm === 'fsrs' && head.policy.retention === advice.suggested/100 ? <p>当前已采用此设置。</p> :
                  <button type="button" className="ui-btn ui-btn-sm" onClick={() => void run({ algorithm:'fsrs', version:'go-fsrs-3.3.1/default-long-term', retention:advice.suggested! / 100 })}>
                    预览建议的复习负担</button>}
              </>}
            </div>}
          </div>}
          {algo === 'fixed' && <>
            <Field label="间隔天数" hint="填入 1–32 个递增天数，最后一档循环使用。">
              <input className="ui-input" value={days} onChange={e => setDays(e.target.value)} />
            </Field>
            <Field label="忘记后">
              <select className="ui-select" value={failure} onChange={e => setFailure(e.target.value as 'reset' | 'step')}>
                <option value="reset">从头开始</option><option value="step">退一档</option>
              </select>
            </Field>
          </>}
        </fieldset>}
        <div className="flex flex-wrap gap-2">
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy || (!preview && unchanged)} onClick={() => void run()}>{busy ? '处理中…' : preview ? '确认应用策略' : '预览复习负担'}</button>
          {preview ? <button type="button" className="ui-btn" disabled={busy} onClick={() => setPreview(undefined)}>取消</button>
            : head.before && <button type="button" className="ui-btn" disabled={busy} onClick={() => void run(head.before)}>预览回退至 {describe(head.before)}</button>}
        </div>
        {!preview && <PreviewTasks kinds={['policy']} disabled={busy}
          input={unchanged ? undefined : { kind:'policy',target:candidate,head:head.id }}
          deliver={(value,scope) => {
            if (value.kind !== 'policy' || busy || value.data.head.id !== head.id) return false
            setError('')
            setPreview({ ...value.data,sourceScope:scope })
            return true
          }} />}
        {!preview && <PolicyHistory head={head} history={history} busy={busy} compare={run} />}
      </>}
    </div>
  </Card>
}
