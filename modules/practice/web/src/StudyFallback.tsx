/** 今日计划的离线展示和补交入口。只开放已取得服务端开始时间的会话，限时训练沿用原截止点。 */
import { useState } from 'react'
import { Card, Notice } from './runtime'
import { clockText, type Session } from './study'
import { previewClock } from './focusClock'
import type { Point, PointEntry, useStudyProgress } from './studyProgress'

type Progress = ReturnType<typeof useStudyProgress>

/** pendingSession 接收服务端会话和本机有序停点，返回带最近笔记和待确认完成状态的副本。未确认时长与已知区间去重，仅供本机显示。 */
export function pendingSession(session: Session, entries: PointEntry[]): Session {
  const result = { ...session }
  const previous = []
  const notes = []
  const points: Point['point'][] = []
  for (const entry of entries) {
    const point = entry.ticket.change.point
    if (point.session !== session.id || entry.ticket.rejected) continue
    points.push(point)
    // 只投影本会话中尚未被拒绝的停点。按加密队列顺序重放，允许主动回读更早的内容。
    // 本机预览含尚未确认的写入，不沿用上一版回执。连续离线标记时也保留被后一次覆盖的位置。
    result.resume_version = undefined
    if (point.bookmark) {
      const old = result.bookmark
      if (old) previous.push(old)
      result.bookmark = point.bookmark
    }
    if (point.note !== undefined && result.note !== point.note) {
      if (result.note) notes.push(result.note)
      result.note = point.note
    }
    // 回执丢失时服务端可能已经含有这笔批注。按原操作号去重，并按本机写入顺序应用撤销。
    const id = entry.ticket.change.id
    if (point.ink && !result.ink?.some(v => v.id === id)) result.ink = [...result.ink ?? [], { id, xy: point.ink }]
    if (point.erase) result.ink = result.ink?.filter(v => v.id !== point.erase)
    if (point.done) result.done = true
  }
  if (notes.length) result.notes = [...session.notes ?? [], ...notes]
  if (previous.length) result.previous_bookmarks = previous.reverse().concat(session.previous_bookmarks ?? [])
  return { ...result, ...previewClock(session, points) }
}

/** RefusedPoint 接收被拒记录和队列操作接口，返回核对表单。手动去掉异常区间须明确勾选，不允许编辑原始时间戳。 */
function RefusedPoint({ entry, progress }: { entry: PointEntry; progress: Progress }) {
  const { ticket } = entry
  const { point } = ticket.change
  const [note, setNote] = useState(point.note ?? '')
  const [omitTime, setOmitTime] = useState(false)
  const edited = note !== (point.note ?? '') || omitTime
  return <details className="mt-2">
    <summary className="cursor-pointer">{ticket.title} · 补交失败 · {ticket.rejected}</summary>
    <p>{point.done ? '完成任务' : '保存进度'} · {point.spans.length} 段计时</p>
    <textarea className="ui-textarea w-full" aria-label="待核对笔记" maxLength={4000} value={note} onChange={e => setNote(e.target.value)} />
    {(point.spans.length > 0 || !!point.visible) && <label className="block">
      <input type="checkbox" checked={omitTime} onChange={e => setOmitTime(e.target.checked)} /> 此次不补交计时区间
    </label>}
    <button className="mr-3 underline" disabled={progress.saving}
      onClick={() => void progress.resolve(entry, edited ? { note, omitTime } : 'retry')}>{edited ? '确认修改并补交' : '按原内容重试'}</button>
    <button className="underline" disabled={progress.saving} onClick={() => void progress.resolve(entry, 'discard')}>丢弃这条停点</button>
  </details>
}

/** StudyReceipts 接收当前待交状态，返回重试和核对入口。被拒的记录可复制原笔记，只有显式确认才能丢弃。 */
export function StudyReceipts({ progress }: { progress: Progress }) {
  const { entries, broken, notice, saving } = progress
  return <>
    {progress.cacheError && <Notice tone="error">{progress.cacheError}</Notice>}
    {notice && <Notice tone="info">{notice}</Notice>}
    {broken > 0 && <Notice tone="error">{broken} 条本机停点无法解密，已保留原件。</Notice>}
    {entries.length > 0 && <Notice tone="info">
      <p role="status">{entries.length} 条停点已在本机加密保存，{saving ? '正在补交' : '等待服务器确认'}。确认后才更新学习时长和完成状态。</p>
      {!progress.offline && <button className="underline" disabled={saving} onClick={() => void progress.drain()}>重新补交</button>}
      {entries.filter(e => e.ticket.rejected).map(entry => <RefusedPoint key={entry.name} entry={entry} progress={progress} />)}
    </Notice>}
  </>
}

/** StudyFallback 接收加密副本的读取结果、续学和可选刷新回调（独立页统一处理重连），返回最近一次已确认计划。过期副本标明原规划日，禁止以本机时钟创建会话。 */
export function StudyFallback({ progress, resume, reload }: {
  progress: Progress; resume: (session: Session, offset: number) => void; reload?: () => void
}) {
  const { copy, entries } = progress
  const a = copy?.agenda
  return <Card title={reload ? "离线学习" : "本机计划"} description={copy && a ? a.day.date + ' · ' + a.day.zone + ' · 上次更新 ' + new Date(copy.now * 1000).toLocaleString() : reload ? '当前无法连接学习服务' : '本机暂无已下载的计划'}>
    <div className="space-y-3 text-sm">
      <StudyReceipts progress={progress} />
      <p className="text-muted">{!a || !a.items.length && !a.sessions.length ? '本机暂时没有已解锁的计划。' : '当前显示上次采纳的计划，可继续已开始的会话。'}联网后可开始新任务或调整计划。</p>
      {!!a?.sessions.length && <p className="text-xs text-muted">离线时无法核对其他设备的版本。请联网补交停点，再到今日计划查看「换设备继续学习」。</p>}
      {copy?.range?.goals && <p className="text-muted">{copy.range.goals.length ? '已按本机下载范围筛选。' : '本机已暂停当天缓存，联网后可重新选择下载范围。'}</p>}
      {a?.merged && <Notice tone="info">计划有多个版本，请联网核对后再继续。</Notice>}
      {copy && a && !a.merged && a.sessions.map(original => {
        const session = pendingSession(original, entries)
        const rejected = entries.some(e => e.ticket.rejected && e.ticket.change.point.session === session.id)
        return <div key={session.id} className="space-y-2 rounded-xl bg-surface-subtle p-3">
          <strong>{session.task.title}</strong>
          <p className="text-muted">{session.day.date} · 已确认 {clockText(original.seconds)}</p>
          {entries.some(e => !e.ticket.rejected && e.ticket.change.point.session === session.id) &&
            <p className="text-xs text-muted">{original.clock || !(original.seconds || original.break || original.visible_seconds) ?
              `含待交停点 · 学习 ${clockText(session.seconds)} · 休息 ${clockText(session.break)} · 前台停留 ${clockText(session.visible_seconds ?? 0)}` :
              '旧副本缺少计时区间，待联网核对时长。'}</p>}
          {session.note && <p className="whitespace-pre-wrap break-words">{session.note}</p>}
          {rejected ? '请先核对被拒停点' : session.done ? '完成待确认' :
            <button className="ui-btn ui-btn-primary" onClick={() => resume(session, copy.offset)}>离线继续学习</button>}
        </div>
      })}
      {a?.items.filter(t => !a.sessions.some(s => s.task.id === t.id)).map(t =>
        <p key={t.id}>{t.title} · {a.done[t.id] ? '已完成' : t.minutes + ' 分钟'}</p>)}
      {reload && <button className="ui-btn" onClick={reload}>重新连接</button>}
    </div>
  </Card>
}
