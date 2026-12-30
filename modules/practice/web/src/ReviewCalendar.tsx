// 复习日历按服务端规划日显示下一次到期与建议预留量，展开时才加载。日期、筛选和比较状态只用于本次查看。
import { useEffect, useState } from 'react'
import { CalendarDays } from 'lucide-react'
import { api, Notice, Pill } from './runtime'
import type { ReviewPolicy, ScheduleState } from './api'
import type { ReviewFilter } from './PracticeModule'
import { errText } from './shared'

type Count = { cards: number; problems: number }
type CalendarView = { range: number; date: string; balanced: boolean }
type Day = { date: string; due: Count; suggested: Count }
type Move = { from: string; to: string; units: Count }
type Outlook = {
  zone: string; policy: ReviewPolicy; days: Day[]; moves: Move[]; waiting: boolean
  overdue: Count; high: Count; watch: Count; steady: Count; pending: Count
}

const modes = { sm2: 'SM-2', fsrs: 'FSRS', fixed: '固定周期' }
const weekdays = ['一', '二', '三', '四', '五', '六', '日']

/** ReviewRisk 接收可选排期状态，返回同一套风险提示。未评分、模型证据不足或策略不适用时不渲染概率，无外部错误。 */
export function ReviewRisk({ state }: { state?: ScheduleState }) {
  if (state?.pending) return <Pill tone="warn">评分时间待核实</Pill>
  if (state?.risk === 'high') return <Pill tone="warn">遗忘风险较高</Pill>
  if (state?.risk === 'watch') return <Pill tone="info">低于保持目标</Pill>
  if (state?.risk === 'steady') return <Pill tone="neutral">达到保持目标</Pill>
  return null
}

/** shortDate 接收规划日字符串，返回月日文本。日期由服务端校验，直接取字符避免设备换区后错一天。 */
function shortDate(date: string) { return date.slice(5).replace('-', '/') }

/** CalendarBody 接收日历快照、题卡筛选、当前日期范围及修改回调，返回分日对照。只操作页面状态，选择失效时回到今天。 */
function CalendarBody({ data, filter, view, change }: {
  data: Outlook; filter: ReviewFilter; view: CalendarView; change: (next: CalendarView) => void
}) {
  const { range, balanced } = view
  /** count 接收分类计数对象，返回当前选择的单元总数。挖空按独立单元计，不合并为整张卡。 */
  function count(value: Count) { return filter === 'all' ? value.cards + value.problems : value[filter] }
  /** breakdown 接收分类计数对象，返回选定范围的计数文案，不显示被筛掉的类型。 */
  function breakdown(value: Count) {
    const cards = value.cards + ' 个卡片单元', problems = value.problems + ' 道题'
    return filter === 'all' ? cards + ' · ' + problems : filter === 'cards' ? cards : problems
  }
  const days = data.days.slice(0, range)
  const fsrs = data.policy.algorithm === 'fsrs'
  const comparing = balanced && fsrs
  // 远端评分和午夜刷新会替换快照。按规划日期而非旧下标重定位，避免跨日后错选明天。
  const selected = Math.max(0, days.findIndex(d => d.date === view.date))
  const day = days[selected]
  /** select 接收当前范围内的下标，按稳定日期更新页面选择，无返回值，不写偏好或排期。 */
  function select(index: number) {
    change({ ...view, date: days[index].date })
  }
  const total = days.reduce((sum, d) => sum + count(d.due), 0)
  const loads = days.map(d => count(comparing ? d.suggested : d.due))
  const peak = Math.max(...loads)
  const firstPeak = days[loads.indexOf(peak)]
  // 以日历字面日期显式构造 UTC 星期序号，仅用于排版。计算提前日期和日界始终由服务端负责。
  const start = (new Date(days[0].date + 'T00:00:00Z').getUTCDay() + 6) % 7
  const changes = data.moves.filter(m => count(m.units) && (m.to === day.date || m.from === day.date))
  const firstChange = days.findIndex(d => count(d.due) !== count(d.suggested))
  const unknown = count(days[0].due) - count(data.high) - count(data.watch) - count(data.steady)
  return <div className="space-y-3 pt-3 text-sm">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div className="flex gap-1" aria-label="日历范围">
        {[7, 30, 90].map(n => <button key={n} type="button" aria-pressed={range === n}
          className={'ui-btn ui-btn-sm ' + (range === n ? 'ui-btn-primary' : '')}
          onClick={() => change({ ...view, range: n, date: selected >= n ? '' : view.date })}>{n} 天</button>)}
      </div>
      {fsrs && <label className="flex items-center gap-2"><input type="checkbox" checked={comparing}
        onChange={e => change({ ...view, balanced: e.target.checked })} />查看错峰建议</label>}
    </div>
    <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
      <strong>{range} 天内到期 {total} 项</strong>
      {peak > 0 && <span>{comparing ? '建议' : '到期'}峰值 {peak} 项 · {shortDate(firstPeak.date)}</span>}
      {count(data.overdue) > 0 && <span className="text-tone-warn">含逾期 {count(data.overdue)} 项</span>}
    </div>
    {comparing && <p className="text-xs text-muted">按全部题卡一起分散高峰。只在明天起提前长间隔任务，最多 3 天。建议量可能包含范围外即将到期的单元。
      {firstChange >= 0 ? <button type="button" className="ml-1 underline" onClick={() => select(firstChange)}>查看首处变化</button> : '本段无需错峰。'}</p>}
    <div className="grid grid-cols-7 gap-1 text-center" aria-label="分日复习量">
      {weekdays.map(d => <span className="text-xs text-muted" key={d}>{d}</span>)}
      {days.map((d, i) => {
        const value = loads[i]
        const diff = value - count(d.due)
        return <button type="button" key={d.date} aria-pressed={day.date === d.date}
          aria-label={d.date + ' 到期 ' + count(d.due) + ' 项，建议 ' + count(d.suggested) + ' 项'}
          style={i === 0 ? { gridColumnStart: start + 1 } : undefined} onClick={() => select(i)}
          className={'min-w-0 rounded-lg border px-0.5 py-1 tabular-nums ' +
            (day.date === d.date ? 'border-primary bg-primary-soft text-primary' : 'border-hairline hover:bg-surface-subtle')}>
          <span className="block text-[11px]">{i === 0 ? '今天' : d.date.endsWith('-01') || i === 1 ? shortDate(d.date) : Number(d.date.slice(8))}</span>
          <span className={'block break-all text-sm font-medium ' + (!value ? 'text-muted' : '')}>{value || '–'}</span>
          <span className="mx-1 block h-1 overflow-hidden rounded bg-surface-subtle">
            <span className="block h-full rounded bg-primary" style={{ width: (peak ? value * 100 / peak : 0) + '%' }} />
          </span>
          {comparing && <span className="block text-[11px]">{diff ? (diff > 0 ? '+' : '') + diff : '·'}</span>}
        </button>
      })}
    </div>
    <section aria-live="polite" className="space-y-1 rounded-lg bg-surface-subtle p-3">
      <strong>{day.date} · {selected === 0 ? '截至今天' : '当天到期'}</strong>
      <p>{breakdown(day.due)}</p>
      {comparing && <p>建议预留 · {breakdown(day.suggested)}</p>}
      {comparing && changes.map(m => <p key={m.from + m.to} className="text-xs text-muted">
        {shortDate(m.from)} 提前到 {shortDate(m.to)} · {breakdown(m.units)}
      </p>)}
      {selected === 0 && fsrs && count(day.due) > 0 && <p className="text-xs">
        高风险 {count(data.high)} · 略低于目标 {count(data.watch)} · 达标 {count(data.steady)} · 待评估 {unknown}
      </p>}
    </section>
    {count(data.pending) > 0 && <Notice tone="warn">有 {count(data.pending)} 条未来评分待核实，暂不计入排期。请核对设备时间。</Notice>}
    <p className="text-xs leading-relaxed text-muted">{modes[data.policy.algorithm]} · {data.zone} · 只统计已评分且启用的单元，每个挖空单独计算一次。逾期项计入今天，未扣除每日上限与返学限额。不会改变到期日或提前派题。</p>
    {data.waiting && <p className="text-xs text-muted">等待首次同步，暂按 SM-2 展示。</p>}
    {fsrs && <p className="text-xs leading-relaxed text-muted">至少有 3 个不同日期的评分才估计遗忘风险。低于目标保持率 {Math.round((data.policy.retention ?? 0.9) * 100)}% 达 5 个百分点时提示高风险。估计值只反映记忆保持情况。</p>}
  </div>
}

/** ReviewCalendar 接收队列刷新序号（数字）、题卡筛选（字符串）、本机待交与默认展开标志（布尔值），返回按需展开的日历。刷新、收起和注销时取消旧请求，读取失败不干扰评分。 */
export function ReviewCalendar({ rev, filter, pending, expanded = false }: { expanded?: boolean; rev: number; filter: ReviewFilter; pending: boolean }) {
  const [open, expand] = useState(expanded)
  // 选择留在加载器，刷新期间不因临时卸载日历内容而丢失。退出复习页即释放，避免把临时对照存成长期偏好。
  const [view, change] = useState<CalendarView>({ range: 7, date: '', balanced: false })
  const [snapshot, setSnapshot] = useState<Outlook>()
  const [error, warn] = useState('')
  const [reload, retry] = useState(0)
  useEffect(() => {
    setSnapshot(undefined)
    warn('')
    if (!open) return
    const controller = new AbortController()
    // 只有最新请求可以发布结果。跨端撤销或更换策略时，过期响应即使最后到达也不会覆盖当前日历。
    void api<Outlook>('/api/practice/review/outlook', { cache: 'no-store', timeoutMs: 15000, signal: controller.signal })
      .then(value => { if (!controller.signal.aborted) setSnapshot(value) })
      .catch(e => { if (!controller.signal.aborted) warn(errText(e, '日历加载失败')) })
    return () => controller.abort()
  }, [open, rev, reload])
  return <details open={open} className="min-w-0 rounded-xl border border-hairline bg-surface px-3 py-2.5"
    onToggle={e => expand(e.currentTarget.open)}>
    <summary className="cursor-pointer text-sm font-medium"><CalendarDays className="mr-1 inline-block align-text-bottom" size={16} />复习日历</summary>
    {open && <>
      {pending && <p className="mt-2 text-xs text-muted">本机待交评分尚未计入，收到回执后更新。</p>}
      {error ? <Notice tone="error">{error} <button type="button" className="underline" onClick={() => retry(n => n + 1)}>重新加载</button></Notice> :
        snapshot ? <CalendarBody data={snapshot} filter={filter} view={view} change={change} /> : <p className="py-3 text-sm text-muted" role="status">正在计算复习量…</p>}
    </>}
  </details>
}
