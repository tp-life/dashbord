/** 看板只保存当前弹窗内的选择，日程确认后才产生执行时间块。关闭或任务版本变化时丢弃旧预览。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import type { Task } from './api'
import { api, Dialog, Notice, useLiveEvent } from './runtime'
import { useResourceSuspension } from './useResourceVisibility'

type Slot = { start: string; end: string }
type Day = {
  ref: string; date: string; zone: string; operation: string; saved: boolean
  existing: Slot[]; suggested: Slot[]; free: Slot[]
  remaining: number; capacity: number; buffer: number; min_block: number; max_block: number
}
type Picked = { start: number; minutes: number }
const minute = 60_000

/** 按 start（毫秒时间戳）展示设备当地月日、时间和偏移，返回字符串，无异常。重复的夏令时时刻可用偏移区分。 */
function label(start: number) {
  return new Date(start).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', timeZoneName: 'short' })
}

/** 将 slot（绝对时间段）映射为可编辑的起点与分钟数，返回本地选择，无副作用或网络错误。 */
function pick(slot: Slot): Picked {
  const start = Date.parse(slot.start)
  return { start, minutes: (Date.parse(slot.end) - start) / minute }
}

/** 输入 day（日程预览）和 rows（按起点排序的选择），返回首个冲突提示，合法时为空。服务端还会复查最新占用。 */
function issue(day: Day, rows: Picked[]) {
  let left = day.capacity
  let earliest = -Infinity
  for (const row of rows) {
    const end = row.start + row.minutes * minute
    if (!Number.isInteger(row.minutes) || row.minutes < day.min_block || row.minutes > day.max_block) return '请核对每块允许的分钟数'
    if (row.start < earliest) return '时间块重叠或未留足间隔'
    if (!day.free.some(slot => Date.parse(slot.start) <= row.start && end <= Date.parse(slot.end))) return '选择超出了可用时间段'
    left -= row.minutes
    if (left < 0) return '所选分钟超过剩余容量或任务估时'
    earliest = end + day.buffer * minute
  }
  return ''
}

/** 按 task（看板任务）显示排程入口，返回按钮及按需加载的弹窗。受阻任务等待依赖解除，重开后可重新预览。 */
export function TodayPlan({ task }: { task: Task }) {
  const [version, setVersion] = useState('')
  if (!task.schedulable) return null
  return <>
    <button type="button" className="relative mt-1 min-h-9 rounded px-2 text-xs text-primary hover:bg-surface sm:min-h-6"
      onClick={() => setVersion(task.updated_at)} aria-label={'加入今日 · ' + task.title}>加入今日{task.work?.timing?.minutes ? ' · ' + task.work.timing.minutes + ' 分钟' : ''}</button>
    {version === task.updated_at && <TodayDialog key={task.id + task.updated_at} task={task} close={() => setVersion('')} />}
  </>
}

/** 接收 task（当前版本的任务）与 close（关闭回调），返回今日预览。能力缺失或超时显示重读入口，不自动重试确认。 */
function TodayDialog({ task, close }: { task: Task; close: () => void }) {
  const [day, setDay] = useState<Day>()
  const [rows, setRows] = useState<Picked[]>([])
  const [auto, setAuto] = useState(false)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const current = useRef<AbortController | null>(null)
  const writing = useRef(false)
  // 同日重新读取可能得到相同的操作号。只有当前窗口最后一次读到的预览对象才允许确认。
  const preview = useRef<Day | null>(null)
  const uncertain = useRef(false)
  const sorted = [...rows].sort((a, b) => a.start - b.start)
  const total = rows.reduce((sum, row) => sum + row.minutes, 0)
  const warning = day && !day.saved ? issue(day, sorted) : ''

  /** 接收 reason（失效提示），无返回值。切换功能、隐藏页面或错过事件后，旧空档不能继续展示或确认。
   * 中断浏览器等待无法回滚已发出的写入，下一次由用户主动读取日程核对，绝不自动重送。 */
  function invalidate(reason: string) {
    preview.current = null
    uncertain.current ||= writing.current
    current.current?.abort()
    current.current = null
    setDay(undefined)
    setRows([])
    setLoading(false)
    setError(uncertain.current ? '安排结果尚未确认，请重新预览并核对已有时间块。' : reason)
    writing.current = false
  }
  useResourceSuspension(() => invalidate('页面或网络状态已变化，请重新预览。'))
  useLiveEvent(event => {
    if (event.type === 'reset' || event.type === 'features.changed') {
      invalidate('日程可用性已变化，请重新预览。')
    } else if (event.type === 'schedule.changed' && !writing.current && (preview.current || current.current)) {
      // 自己的确认也会发布变更，不能用该通知打断成功回执。其他窗口改动后重新核对空档和预算。
      invalidate('日程已变化，请重新预览可用时间。')
    }
  })

  /** 接收可选的确认参数（操作号与绝对时间段），返回完成通知。旧读取被取消，写入中拒绝重复点击，错误保留在弹窗。 */
  const request = useCallback(async (commit?: { operation: string; selected: Slot[] }) => {
    if (writing.current || document.hidden) return
    preview.current = null
    current.current?.abort()
    const ctl = new AbortController()
    current.current = ctl
    writing.current = !!commit
    setLoading(true)
    setError('')
    if (!commit) { setDay(undefined); setRows([]) }
    try {
      const reply = await api<Day>('/api/projects-hub/tasks/' + encodeURIComponent(task.id) + '/today', {
        method: 'POST', signal: ctl.signal, timeoutMs: 8000,
        body: JSON.stringify({ project_id: task.project_id, expected_updated_at: task.updated_at, auto, ...commit }),
      })
      if (ctl.signal.aborted) return
      if (reply.ref !== task.id || reply.saved !== !!commit || !reply.operation || !Array.isArray(reply.existing) ||
        (!commit && !Array.isArray(reply.free))) throw new Error('安排回执不匹配，请重新预览')
      // 成功确认后只展示实际占用，建议基于保存前的空档，不能再次扣减剩余时长。
      const choices = commit ? [] : (reply.suggested ?? []).map(pick)
      uncertain.current = false
      if (!commit) preview.current = reply
      setDay(reply)
      setRows(choices)
    } catch (reason) {
      if (!ctl.signal.aborted) {
        // 失权、冲突和超时均不能继续显示旧空档。确认失败也可能已经落库，先核对已有安排。
        setDay(undefined)
        setRows([])
        uncertain.current ||= !!commit
        const message = reason instanceof Error ? reason.message : '读取日程失败，请重新预览'
        setError(uncertain.current ? message + '。安排结果尚未确认，请重新预览并核对已有时间块。' : message)
      }
    } finally {
      if (current.current === ctl) { current.current = null; writing.current = false; setLoading(false) }
    }
  }, [task.id, task.project_id, task.updated_at, auto])

  // 只读预览跟随用户主动选择的模式。卸载时终止等待，重新打开从日程核实提交结果。
  useEffect(() => {
    void request()
    return () => { preview.current = null; current.current?.abort(); current.current = null }
  }, [request])

  /** 接收 index（行号）与 change（起点或分钟数），替换当前行，无返回值。非法值交给预览校验，不能写入。 */
  function adjust(index: number, change: Partial<Picked>) {
    setRows(rows.map((row, i) => i === index ? { ...row, ...change } : row))
  }

  /** 输入 slot（空档），返回扣除已选时长和两侧缓冲后的首个建议或空值。多次添加同一空档不会重叠。 */
  function next(slot: Slot): Picked | undefined {
    if (!day) return
    let start = Date.parse(slot.start)
    const limit = Date.parse(slot.end)
    const buffer = day.buffer * minute
    for (const row of sorted) {
      if (row.start - buffer >= start + day.min_block * minute) {
        const minutes = Math.min(day.capacity - total, day.max_block, (Math.min(limit, row.start - buffer) - start) / minute)
        return minutes >= day.min_block ? { start, minutes } : undefined
      }
      start = Math.max(start, row.start + row.minutes * minute + buffer)
    }
    const minutes = Math.min(day.capacity - total, day.max_block, (limit - start) / minute)
    return minutes >= day.min_block ? { start, minutes } : undefined
  }

  /** 无参数，提交按时间排序的整批绝对时间段，无返回值。冲突或不确定回执要求先重新预览。 */
  function confirm() {
    if (!day || preview.current !== day || day.saved || loading || warning || error || !rows.length) return
    const selected = sorted.map(row => ({ start: new Date(row.start).toISOString(), end: new Date(row.start + row.minutes * minute).toISOString() }))
    void request({ operation: day.operation, selected })
  }

  return <Dialog title={'加入今日 · #' + task.number} description={task.title} onClose={() => { if (!writing.current) close() }}
    footer={<>
      <button type="button" className="ui-btn" disabled={loading} onClick={() => void request()}>重新预览</button>
      <button type="button" className="ui-btn" disabled={writing.current} onClick={close}>关闭</button>
      {!day?.saved && <button type="button" className="ui-btn ui-btn-primary" disabled={loading || !!error || !!warning || !rows.length} onClick={confirm}>确认安排 {total} 分钟</button>}
    </>}>
    <div className="max-h-[60vh] space-y-3 overflow-auto text-sm" aria-busy={loading}>
      {!day?.saved && <label className="flex items-center gap-2"><input type="checkbox" checked={auto} disabled={loading}
        onChange={event => { setDay(undefined); setRows([]); setAuto(event.target.checked) }} />自动建议时间块（切换后重新预览）</label>}
      {loading && <p role="status">{writing.current ? '正在核对并保存安排…' : '正在读取今日空档…'}</p>}
      {error && <Notice tone="error">{error}</Notice>}
      {day && <>
        <p className="text-xs text-muted">规划日 {day.date} · {day.zone}，下方时间按设备时区显示。{!task.work?.timing?.minutes && '本次采用日程默认估时。'}</p>
        {day.saved && <p role="status" className="text-tone-ok">已加入今日，时间块关联原任务。</p>}
        {!!day.existing.length && <div>已安排{day.existing.map(slot => <p key={slot.start} className="text-xs text-muted">{label(Date.parse(slot.start))} – {label(Date.parse(slot.end))}</p>)}</div>}
        <p>尚未安排 {Math.max(0, day.remaining - total)} 分钟{!day.saved && ' · 本次最多可排 ' + day.capacity + ' 分钟'}</p>
        {!day.saved && day.remaining > 0 && <>
          <p className="text-xs text-muted">每块 {day.min_block}–{day.max_block} 分钟，间隔至少 {day.buffer} 分钟。可调整起点和时长。</p>
          <fieldset disabled={loading || !!error} className="min-w-0 space-y-2">
          {rows.map((row, i) => {
            const window = day.free.find(slot => Date.parse(slot.start) <= row.start && row.start < Date.parse(slot.end))
            return <div key={i} className="flex flex-wrap items-center gap-2 rounded border border-hairline p-2">
              <span className="w-full text-xs">{label(row.start)} – {label(row.start + row.minutes * minute)}</span>
              {window && <label>空档开始后 <input className="w-16 rounded border border-hairline bg-canvas p-1" type="number" min="0"
                max={pick(window).minutes - 1} value={(row.start - Date.parse(window.start)) / minute}
                onChange={e => adjust(i, { start: Date.parse(window.start) + Math.min(pick(window).minutes - 1, Math.max(0, Math.trunc(Number(e.target.value)))) * minute })} /> 分</label>}
              <label>时长 <input className="w-16 rounded border border-hairline bg-canvas p-1" type="number" min={day.min_block} max={day.max_block}
                value={row.minutes || ''} onChange={e => adjust(i, { minutes: Math.min(1440, Math.max(0, Number(e.target.value))) })} /> 分</label>
              <button type="button" className="ui-btn" onClick={() => setRows(rows.filter((_, index) => index !== i))}>移除</button>
            </div>
          })}
          {warning && <Notice tone="error">{warning}</Notice>}
          {day.capacity < day.min_block || !day.free.some(slot => pick(slot).minutes >= day.min_block)
            ? <p>今日暂无满足约束和预算的空档，未安排部分会保留在任务中。</p>
            : <div className="space-y-1">可用空档{day.free.map(slot => {
              const choice = next(slot)
              return <button type="button" className="ui-btn block w-full text-left" key={slot.start} disabled={!choice}
                onClick={() => choice && setRows([...rows, choice])}>＋ {label(Date.parse(slot.start))} – {label(Date.parse(slot.end))}</button>
            })}</div>}
          </fieldset>
        </>}
      </>}
    </div>
  </Dialog>
}
