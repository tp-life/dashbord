// 学习只展示经日程授权的空档。用户主动选择并确认后才创建时间块，当前选择和预览不进入同步或本地缓存。
import { useState } from 'react'
import { api, Notice } from './runtime'
import { errText } from './shared'
import type { Day, Task } from './study'

/** Slot 对应真实时刻。夏令时重叠小时附带 UTC 偏移，避免看似相同的两个本地时间无法辨认。 */
type Slot = { start: string; end: string }
/** Result 只包含指定任务的安排和可用时段，不读取日程内容。 */
type Result = { state: 'available' | 'created' | 'existing' | 'released' | 'conflict'; slots: Slot[] }

/** slotText 接收绝对时间区间和规划时区，返回本地化时间。浏览器缺少时区数据时退回原始带偏移字符串。 */
function slotText(slot: Slot, zone: string) {
  try {
    const format = new Intl.DateTimeFormat('zh-CN', { timeZone: zone, month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', timeZoneName: 'shortOffset' })
    return format.formatRange(new Date(slot.start), new Date(slot.end))
  } catch { return slot.start + ' – ' + slot.end }
}

/** StudyCalendar 接收当前任务、日期、版本及关闭回调，返回只读预览或确认面板。网络失败时只允许重新查询，避免盲目重发。 */
export function StudyCalendar({ task, day, version, close }: { task: Task; day: Day; version: string; close: () => void }) {
  const [result, setResult] = useState<Result>()
  const [share, setShare] = useState(false)
  const [selected, setSelected] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  /** request 接收是否确认写入的布尔值，异步更新空档和原有安排。服务端发现冲突后清除选择，禁止自动改约。 */
  async function request(confirm: boolean) {
    if (busy || (confirm && !selected)) return
    setBusy(true)
    setError('')
    try {
      const data = await api<Result>('/api/practice/study-day/calendar', {
        method: 'POST',
        body: JSON.stringify({ task: task.id, version, day, confirm, start: confirm ? selected : undefined, share_title: confirm && share }),
      })
      setResult(data)
    } catch (e) {
      setResult(undefined)
      setError(errText(e, '暂时无法确认日程，请重新查询'))
    } finally { setBusy(false); setSelected('') }
  }

  const booked = result?.state === 'existing' || result?.state === 'created'
  const released = result?.state === 'released'
  return <div className="w-full space-y-3 rounded-lg border border-hairline p-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <strong>日程空档 · {task.minutes} 分钟 · {day.zone}</strong>
      <button className="ui-btn ui-btn-sm" disabled={busy} onClick={close}>收起</button>
    </div>
    {error && <Notice tone="error">{error}</Notice>}
    {booked && result ? <p role="status">{result.state === 'created' ? '已加入日程' : '已安排此任务'} · {slotText(result.slots[0], day.zone)}。如需更改，请在日程中调整。</p>
      : released ? <p>原时间块已释放，请在日程中核对。</p>
        : <>
          {result?.state === 'conflict' && <Notice tone="warn">刚才选择的时段已不可用，请从最新空档中重新选择。</Notice>}
          {result && !result.slots.length && <p>今日没有可容纳整项任务的空档，可以直接在学习计划中开始。</p>}
          {result && result.slots.length > 0 && <>
            <select className="ui-select w-full" aria-label="选择日程时间" disabled={busy} value={selected} onChange={e => setSelected(e.target.value)}>
              <option value="">选择一个空档</option>
              {result.slots.map(slot => <option key={slot.start} value={slot.start}>{slotText(slot, day.zone)}</option>)}
            </select>
            <label className="flex items-center gap-2"><input type="checkbox" disabled={busy} checked={share} onChange={e => setShare(e.target.checked)}/>使用任务标题</label>
            <p className="break-words text-muted">日历将显示「{share ? task.title : '学习专注'}」。完成时间块不会提交学习成绩，修改学习计划也不会自动删除日历中的安排。</p>
          </>}
          <div className="flex flex-wrap items-center gap-2">
            <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => void request(false)}>{busy ? '正在核对…' : result || error ? '重新查看空档' : '查询今日空档'}</button>
            {result && result.slots.length > 0 && <button className="ui-btn ui-btn-sm ui-btn-primary" disabled={!selected || busy} onClick={() => void request(true)}>确认加入日程</button>}
          </div>
        </>}
  </div>
}
