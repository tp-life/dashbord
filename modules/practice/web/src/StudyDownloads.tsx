/** 当日离线计划的范围与空间管理。仅改本机下载，不变更服务端日计划、目标授权和未提交队列。 */
import { useState } from 'react'
import type { StudyData } from './study'
import type { useStudyProgress } from './studyProgress'

/** StudyDownloads 接收在线日投影、服务端校时差和本机缓存接口，返回按目标筛选的下载控件。超出上限保留上次副本。 */
export function StudyDownloads({ data, offset, progress }: {
  data: StudyData; offset: number; progress: ReturnType<typeof useStudyProgress>
}) {
  const { copy, size, entries, broken } = progress
  const current = copy?.range
  // 只把尚未确认的改动留在表单内。未修改时直接读取缓存范围，让跨标签更新和清理能反映到本页。
  const [draft, choose] = useState<{ goals?: string[] }>()
  const [capacity, setLimit] = useState<number>()
  const choice = draft ? draft.goals : current?.goals
  const limit = capacity ?? current?.limit ?? 1024
  const [busy, setBusy] = useState(false)
  const [status, announce] = useState('')
  const a = data.agenda
  const tasks = [...(a.plan?.items ?? []), ...a.sessions.filter(s => !s.done && !a.done[s.task.id]).map(s => s.task)]
  const groups = new Map<string, string>()
  for (const task of tasks) {
    const id = task.goal ?? ''
    groups.set(id, id ? data.goals.find(g => g.id === id)?.title || task.title : '自由学习与未归属任务')
  }
  if (!groups.size && !size && !progress.cacheError) return null
  const selected = choice?.filter(id => groups.has(id))
  const count = entries.length + broken
  /** apply 接收是否清理，等用户确认范围后异步写入。更新和清理均保留所有停点，不从备份或服务器删除。 */
  async function apply(clear: boolean) {
    if (busy) return
    if (clear && !window.confirm('清理本机今日计划并暂停当天自动缓存？' + count + ' 条未确认停点会保留。清理后须联网恢复续学入口。')) return
    setBusy(true); announce('')
    try {
      const range = clear ? { goals: [], limit: 1024 } : { goals: selected, limit }
      if (await progress.cache(data, offset, undefined, range)) {
        choose(undefined); setLimit(undefined)
        announce(clear ? '已清理，当天暂停自动缓存。' : '已更新本机计划。')
      }
    } finally { setBusy(false) }
  }
  return <details className="space-y-2 text-sm">
    <summary className="cursor-pointer text-muted">离线计划 · {current?.goals?.length === 0 ? '已暂停' : '约 ' + size + ' KiB'} · 待确认 {count} 条</summary>
    <p className="text-muted">只下载所选任务和未完成会话的最新笔记。范围与容量仅限本机本规划日。待交停点单独加密保留，清理不影响已提交记录。</p>
    <fieldset className="space-y-1" disabled={busy}>
      <legend className="sr-only">本机计划下载范围</legend>
      <label className="block"><input type="checkbox" checked={!choice} onChange={e => choose({ goals: e.target.checked ? undefined : [] })} /> 所有目标与自由学习</label>
      {[...groups].map(([id, title]) => <label key={id} className="block pl-4">
        <input type="checkbox" checked={!choice || choice.includes(id)} onChange={e => {
          const ids = new Set(choice ?? groups.keys())
          if (e.target.checked) ids.add(id)
          else ids.delete(id)
          choose({ goals: [...ids] })
        }} /> {title}
      </label>)}
      <label className="block">本机上限
        <select className="ui-input mx-2 w-auto" value={limit} onChange={e => setLimit(Number(e.target.value))}>
          {[16, 64, 256, 1024, 2048].map(n => <option key={n} value={n}>{n} KiB</option>)}
        </select>
      </label>
    </fieldset>
    <div className="flex flex-wrap gap-2">
      <button className="ui-btn" disabled={busy || !groups.size || selected?.length === 0} onClick={() => void apply(false)}>更新离线计划</button>
      <button className="ui-btn" disabled={busy || current?.goals?.length === 0} onClick={() => void apply(true)}>清理本机计划</button>
    </div>
    {status && <p role="status">{status}</p>}
  </details>
}
