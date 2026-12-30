/** 接续面板只核对自己工作区的已确认会话。输入、筛选和核对结果只留在本页，不写入网址、设备存储、同步或备份。 */
import { useEffect, useState } from 'react'
import { api } from './runtime'
import { clockText, focusNames, type Session, type StudyData } from './study'
import type { PointEntry } from './studyProgress'

/** receipt 接收服务端版本 version（可空字符串），返回便于逐组比对的短号。缺失或格式异常时不显示，不用短号授权。 */
function receipt(version?: string) {
  return version && /^[a-f0-9]{64}$/.test(version) ? version.slice(0, 12).toUpperCase().match(/.{4}/g)?.join('-') : undefined
}

/** SessionReceipt 接收会话 session 和本机队列状态，返回该版本的准备情况。无法判断远端进度时明确提示，绝不宣称已送达。 */
export function SessionReceipt({ session, pending }: { session: Session; pending: boolean }) {
  const number = receipt(session.resume_version)
  if (pending) return <p className="text-sm text-muted">本机仍有停点待确认，请先补交或核对。</p>
  if (!number) return <p className="text-sm text-muted">当前无法核对停点版本，请联网刷新。</p>
  return <p className="text-sm">本端已确认 · 停点版本 <strong className="select-all font-mono">{number}</strong></p>
}

/** StudyHandoff 接收未完会话 sessions、待交 entries、队列异常数 broken、暂停操作标志、工作区 scope（string）、刷新、锁定与继续回调。
 * 返回换设备接续面板。只在已加载的当前工作区内筛选，版本相同也要核对任务，不自动启动计时或读取原件。
 */
export function StudyHandoff({ sessions, entries, broken, disabled, scope, refresh, revoke, resume }: {
  sessions: Session[]; entries: PointEntry[]; broken: number; disabled: boolean
  scope: string; refresh: () => void; revoke: () => void; resume: (session: Session, offset: number) => void
}) {
  const [value, edit] = useState('')
  const [request, check] = useState<Session>()
  const [message, tell] = useState('')
  const query = value.replace(/[\s-]/g, '').toUpperCase()
  const matches = query ? sessions.filter(s => receipt(s.resume_version)?.replaceAll('-', '') === query) : sessions
  const invalid = !!query && !/^[A-F0-9]{12}$/.test(query)
  const waiting = new Set(entries.map(e => e.ticket.change.point.session))
  const unavailable = disabled || !!broken || !!request && (waiting.has(request.id) ||
    !matches.some(s => s.id === request.id && !s.done && s.resume_version === request.resume_version))
  useEffect(() => {
    if (!request) return
    if (unavailable) { check(undefined); tell('本机进度有变化，请重新核对。'); return }
    // 页面可能仍显示上次同步前的版本。点击后向当前工作区重读，完整版本、会话与完成状态必须一致。
    // 切换页面、撤权或出现新的本机待交项时取消，不允许旧请求稍后自行启动计时。
    const controller = new AbortController()
    const { signal } = controller
    api<StudyData>('/api/practice/study-day?protect=1&device_zone=' + encodeURIComponent(Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'), {
      signal, headers: { 'X-Practice-Scope': scope }, cache: 'no-store', timeoutMs: 12000,
    }).then(result => {
      if (signal.aborted) return
      const agenda = result.agenda
      const fresh = agenda.sessions.find(s => s.id === request.id)
      if (!fresh || fresh.done || agenda.merged || agenda.done[fresh.task.id] || fresh.resume_version !== request.resume_version) {
        tell('进度或计划已变化，请核对最新停点。')
        refresh()
        return
      }
      resume(fresh, result.now * 1000 - Date.now())
    }).catch(error => {
      if (signal.aborted) return
      if (error?.status === 401 || error?.status === 403) revoke()
      else tell('无法核对停点，请联网后重试。')
    }).finally(() => { if (!signal.aborted) check(undefined) })
    return () => controller.abort()
  }, [request, scope, unavailable])
  return <details onToggle={e => { if (!e.currentTarget.open) check(undefined) }} className="rounded-lg border border-hairline p-3">
    <summary className="cursor-pointer font-medium">换设备继续学习</summary>
    <div className="mt-3 space-y-3">
      <p className="text-xs leading-5 text-muted">在原设备保存并退出专注，等待停点确认。两端同步学习数据后，核对任务和停点版本。版本号仅供比对，不能传送数据或授权。资料原件需在本机准备。</p>
      <div className="flex flex-wrap items-center gap-2">
        <input aria-label="原设备停点版本" className="ui-input min-h-11 min-w-0 flex-1" placeholder="输入原设备上的版本号（可选）"
          autoComplete="off" spellCheck={false} maxLength={20} value={value} disabled={!!request} onChange={e => { tell(''); edit(e.target.value) }} />
        {value && <button type="button" className="ui-btn min-h-11" disabled={!!request} onClick={() => { tell(''); edit('') }}>清空版本号</button>}
        <button type="button" className="ui-btn min-h-11" disabled={disabled || !!request} onClick={() => { tell(''); refresh() }}>刷新停点</button>
      </div>
      {request ? <p role="status">正在核对最新停点…</p> : message && <p role="status">{message}</p>}
      {invalid ? <p role="status">请输入 12 位版本号，分隔线可以省略。</p> :
        !matches.length ? <p role="status">{query ? '未找到相同版本。可能尚未同步、已有新进度或任务已完成。请核对两端学习记录后刷新。' : '本端还没有可继续的专注。'}</p> :
        query && matches.length > 1 ? <p role="status">有多个相同短号，请清空版本号后按任务和笔记核对。</p> :
        <div className="max-h-96 space-y-3 overflow-y-auto">
          {matches.map(s => {
            const pending = broken > 0 || waiting.has(s.id)
            return <section key={s.id} className="space-y-2 break-words border-t border-hairline pt-3">
              <strong>{s.task.title}</strong>
              <p className="text-xs text-muted">{s.day.date} · {s.day.zone} · {focusNames[s.mode]} · 学习 {clockText(s.seconds)} · 手写 {s.ink?.length ?? 0} 笔</p>
              {s.bookmark && <p>资料停点 · {s.bookmark.line ? '第 ' + s.bookmark.line + ' 行' : clockText(Math.floor((s.bookmark.at_ms ?? 0) / 1000))}</p>}
              {s.note && <p className="max-h-28 overflow-y-auto whitespace-pre-wrap">{s.note}</p>}
              <SessionReceipt session={s} pending={pending} />
              <button type="button" className="ui-btn min-h-11" disabled={disabled || !!request || pending || s.done || !receipt(s.resume_version)}
                onClick={() => { tell(''); check(s) }}>从此停点继续</button>
            </section>
          })}
        </div>}
    </div>
  </details>
}
