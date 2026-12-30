/** 学习报告任务中心。只提交确认范围和控制版本，实际执行由工作台服务负责，离开页面不会产生额外请求。 */
import { PreviewTasks } from './PreviewQueue'
import { useEffect, useRef, useState } from 'react'
import { api, Card, Field, Notice } from './runtime'
import { errText, newID } from './shared'
import { TutorTasks } from './TutorLedger'
import { ChapterTasks } from './ChapterTasks'
import type { Day } from './study'

const path = '/api/practice/reports?jobs=1'
const names = { daily: '日报', weekly: '周报', monthly: '月报' }
const states = { queued: '排队中', running: '运行中', waiting: '等待核对', paused: '已暂停', failed: '执行失败', cancelled: '已取消', done: '已完成' }
type Kind = keyof typeof names
/** 控制版本只在人工操作后变化，进度不会让暂停或取消指令因轮询延迟失效。 */
type Job = { id: string; anchor: Day; kind: Kind; total: number; priority: boolean; control: number; state: keyof typeof states
  reason?: string; done: number; saved: number; existing: number }
type List = { jobs: Job[] | null }

/** range 接收规划日期、周期类型和期数，返回已闭合期间的首尾日期。用 UTC 做纯日历运算，避免浏览器时区和夏令时改变日期。 */
function range(day: Day, kind: Kind, total: number) {
  const start = new Date(day.date + 'T00:00:00Z')
  if (kind === 'weekly') start.setUTCDate(start.getUTCDate() - (start.getUTCDay() + 6) % 7)
  if (kind === 'monthly') start.setUTCDate(1)
  const last = new Date(start.getTime() - 86400000)
  if (kind === 'monthly') start.setUTCMonth(start.getUTCMonth() - total)
  else start.setUTCDate(start.getUTCDate() - total * (kind === 'weekly' ? 7 : 1))
  return start.toISOString().slice(0, 10) + ' 至 ' + last.toISOString().slice(0, 10) + ' · ' + day.zone
}

/** ReportBatches 接收服务端规划日 day，返回本机队列、日期预览和控制区。读写失败时保留当前任务，不自动重放用户命令。 */
export function ReportBatches({ day }: { day: Day }) {
  const [kind, setKind] = useState<Kind>('daily')
  const [total, setTotal] = useState('7')
  const [jobs, setJobs] = useState<Job[]>([])
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [refresh, setRefresh] = useState(0)
  const [cancel, setCancel] = useState('')
  const lock = useRef(false)
  const attempt = useRef({ scope: '', id: '' })
  const count = Number(total)
  const valid = Number.isInteger(count) && count >= 1 && count <= 31

  // 写入期间淘汰旧读取。仅有排队或执行中的任务才连续轮询，页面关闭会清理计时器，不影响后台工作。
  useEffect(() => {
    if (busy) return
    let stale = false
    let timer: number | undefined
    /** read 无参数，返回本次读取的异步结果。请求串行执行，失败后等待手动刷新，不在离线时高频重试。 */
    async function read() {
      try {
        const list = await api<List>(path)
        if (stale || lock.current) return
        const rows = list.jobs ?? []
        setJobs(rows)
        if (rows.some(j => j.state === 'running' || j.state === 'queued')) timer = window.setTimeout(read, 850)
      } catch (e) { if (!stale) setError(errText(e, '无法读取任务进度')) }
    }
    void read()
    return () => { stale = true; window.clearTimeout(timer) }
  }, [busy, refresh])

  /** act 接收控制动作及已有任务，返回请求结果。新任务使用稳定操作号处理回执丢失，旧任务携带所见版本防止并发覆盖。 */
  async function act(action: string, job?: Job) {
    if (lock.current || (!job && !valid)) return
    lock.current = true
    setBusy(true)
    setError('')
    try {
      const scope = { anchor: day, kind, total: count }
      const key = JSON.stringify(scope)
      if (!job && key !== attempt.current.scope) attempt.current = { scope: key, id: newID() }
      const body = job ? { id: job.id, control: job.control, priority: !job.priority } : { id: attempt.current.id, ...scope }
      const list = await api<List>(path, { method: 'POST', body: JSON.stringify({ ...body, action, confirm: true }) })
      if (!job) attempt.current.scope = ''
      setJobs(list.jobs ?? [])
      setCancel('')
    } catch (e) { setError(errText(e, '请刷新核对本机任务')) }
    finally { lock.current = false; setBusy(false); setRefresh(v => v + 1) }
  }

  return <Card title="后台任务中心" description="按最近的完整周期补齐学习报告。只使用本地统计，模型费用为零。离开页面后继续执行，重启工作台后从未完成的周期接续。">
    <fieldset className="min-w-0 space-y-3 text-sm" disabled={busy}>
      <div className="flex flex-wrap items-end gap-3">
        <Field label="补齐类型"><select aria-label="补齐类型" className="ui-select" value={kind} onChange={e => setKind(e.target.value as Kind)}>
          {Object.entries(names).map(([k, label]) => <option value={k} key={k}>{label}</option>)}
        </select></Field>
        <Field label="最近几期"><input aria-label="补齐期数" className="ui-input w-24" type="number" min={1} max={31} value={total} onChange={e => setTotal(e.target.value)} /></Field>
        <button type="button" className="ui-btn" disabled={!valid} onClick={() => act('start')}>确认补齐报告</button>
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => { setError(''); setRefresh(v => v + 1) }}>刷新任务</button>
      </div>
      <p>{valid ? range(day, kind, count) : '请输入 1 到 31 之间的整数'}</p>
      <p className="text-xs text-muted">跳过空周期和已有完整报告的周期，包括已回收的报告。进度只留在本机，新增报告随学习同步与备份。</p>
      {error && <Notice tone="error">{error}</Notice>}
      <div className="max-h-96 divide-y divide-hairline overflow-y-auto">{jobs.map(j => {
        const active = j.state === 'running' || j.state === 'queued'
        const ended = j.state === 'done' || j.state === 'cancelled'
        return <section className="space-y-2 py-3" key={j.id}>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <strong>{names[j.kind]} · {states[j.state]} · {j.done} / {j.total}</strong>
            <span className="text-xs text-muted">{j.priority ? '优先' : '普通'} · {range(j.anchor, j.kind, j.total)}</span>
          </div>
          <progress className="block h-2 w-full" aria-label={names[j.kind] + '补齐进度'} value={j.done} max={j.total} />
          <p>新增 {j.saved} 期 · 已有 {j.existing} 期 · 空周期 {j.done - j.saved - j.existing} 期</p>
          {j.reason && <p className="text-muted">{j.reason}</p>}
          {!ended && <div className="flex flex-wrap items-center gap-2">
            <button className="ui-btn ui-btn-sm" onClick={() => act(active ? 'pause' : 'resume', j)}>{active ? '暂停任务' : j.state === 'failed' ? '重试未完成部分' : '继续任务'}</button>
            <button className="ui-btn ui-btn-sm" onClick={() => act('priority', j)}>{j.priority ? '恢复普通优先级' : '优先处理'}</button>
            {cancel === j.id ? <>
              <span>已保存的报告会保留。</span>
              <button className="ui-btn ui-btn-sm" onClick={() => act('cancel', j)}>确认取消任务</button>
              <button className="ui-btn ui-btn-sm" onClick={() => setCancel('')}>暂不取消</button>
            </> : <button className="ui-btn ui-btn-sm" onClick={() => setCancel(j.id)}>取消任务</button>}
          </div>}
        </section>
      })}</div>
    </fieldset>
    <PreviewTasks />
    <ChapterTasks />
    <TutorTasks />
  </Card>
}
