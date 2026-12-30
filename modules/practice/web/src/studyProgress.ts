/** 今日学习的离线适配器。已采纳日计划可重建，待交停点是不可丢失的本机传输状态。
 * 两者分开加密，不进入同步和备份。服务端按原会话和操作号确认后，沿用学习模块的 resume 事件同步。
 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { dayKey, occupied, storeDay, type DayCopy, type DayRange } from './studyDayCopy'
import type { ReviewAccess } from './api'
import { alignOffline } from './offlineAccess'
import { localKey, seal, unseal } from './localCopy'
import { errText, newID } from './shared'
import { saveStudy, type Change, type Session, type StudyData } from './study'
import { lockEvent, type StudyIdentity, type StudyWorkspace } from './studyWorkspace'

export type Point = Extract<Change, { point: unknown }>
type Ticket = { change: Point; title: string; order: number; rejected?: string }
export type PointEntry = { name: string; value: string; ticket: Ticket }
type Queue = { entries: PointEntry[]; broken: number }
const empty: Queue = { entries: [], broken: 0 }

/** prefix 接收当前身份，返回待交操作的存储前缀。与可删除的计划副本区分，不包含任务名、日期或笔记。 */
function prefix(owner: StudyIdentity) {
  return 'practice.point.v1.' + owner.scope + '.'
}

/** read 接收工作区身份，异步返回有序停点清单。损坏密文原位保留，存储权限异常交给调用方提示。 */
async function read(owner: StudyIdentity): Promise<Queue> {
  const entries: PointEntry[] = []
  let broken = 0
  const start = prefix(owner)
  for (const name of Object.keys(localStorage)) {
    if (!name.startsWith(start)) continue
    const value = localStorage.getItem(name)
    if (value === null) continue
    try {
      const ticket = await unseal<Ticket>(owner.key, name, value)
      if (start + ticket.change.id !== name || !ticket.change.point.session || !Number.isSafeInteger(ticket.order)) {
        throw new Error('本机停点不完整')
      }
      entries.push({ name, value, ticket })
    } catch { broken++ }
  }
  entries.sort((a,b) => a.ticket.order - b.ticket.order || a.name.localeCompare(b.name))
  return { entries, broken }
}

/** useStudyProgress 接收学习会话密钥引用、重读和撤销回调以及可选的联网许可检查，返回当日副本、待交清单与停点写入接口。受保护内容不降级明文。 */
export function useStudyProgress(workspace: StudyWorkspace, refresh: () => void, lost: () => void, authorized?: () => boolean) {
  const callbacks = useRef({ refresh, lost })
  callbacks.current = { refresh, lost }
  const identity = useRef<StudyIdentity | undefined>(undefined)
  const scope = useRef<string | undefined>(undefined)
  const revoked = useRef(false)
  const epoch = useRef(0)
  const reading = useRef(0)
  const caching = useRef(0)
  const restoring = useRef(0)
  const order = useRef(0)
  const timer = useRef(0)
  const retries = useRef(0)
  const mounted = useRef(true)
  const [copy, setCopy] = useState<DayCopy>()
  const [size, setSize] = useState(0)
  const [cacheError, report] = useState('')
  const reconnect = useRef(false)
  const [queue, setQueue] = useState(empty)
  const [notice, warn] = useState('')
  const [saving, setSaving] = useState(false)
  const [protectedCopy, enable] = useState(false)
  const [offline, disconnect] = useState(!navigator.onLine)

  /** clear 无参数，立即释放密钥、明文和定时器，迟到的读取或重发不能恢复上一身份。保留磁盘密文。 */
  const clear = useCallback(() => {
    revoked.current = true
    epoch.current++; reading.current++; caching.current++
    window.clearTimeout(timer.current)
    workspace.current = identity.current = undefined
    scope.current = undefined
    enable(false); report(''); setSize(0); setCopy(undefined); setQueue(empty); warn('')
    callbacks.current.lost()
  }, [workspace])

  /** scan 接收当前身份，异步更新待交清单。只显示最近一次读取结果，读取被拒时不误报已补交。 */
  const scan = useCallback(async (owner: StudyIdentity) => {
    const seq = ++reading.current
    try {
      const state = await read(owner)
      if (identity.current !== owner || seq !== reading.current) return
      order.current = Math.max(order.current, state.entries.at(-1)?.ticket.order ?? 0)
      setQueue(state)
    } catch { if (identity.current === owner) warn('无法读取本机停点，请检查存储权限。') }
  }, [])

  /** drain 无参数，串行确认已落盘的操作，返回异步完成信号。按会话阻断被拒操作的后继笔记，不阻塞其他会话。 */
  const drain = useCallback(async function flush() {
    const owner = identity.current
    if (!owner) return
    window.clearTimeout(timer.current)
    if (!navigator.onLine || authorized && !authorized()) { await scan(owner); return }
    let changed = false
    /** send 无参数，在取得浏览器跨页锁后重读队列。重试沿用原始编号与时间段，不改变限时截止点。 */
    async function send() {
      if (!owner || identity.current !== owner) return
      const blocked = new Set<string>()
      for (const { name, value, ticket } of (await read(owner)).entries) {
        if (identity.current !== owner || !navigator.onLine || authorized && !authorized()) break
        const change = ticket.change
        const sid = change.point.session
        if (ticket.rejected) { blocked.add(sid); continue }
        if (blocked.has(sid) || localStorage.getItem(name) !== value) continue
        setSaving(true)
        try {
          const saved = await saveStudy(change, owner.scope)
          if (identity.current !== owner) return
          if (saved.id !== change.id || !('point' in saved) || saved.point.session !== sid) throw new Error('停点回执不匹配')
          if (localStorage.getItem(name) === value) localStorage.removeItem(name)
          changed = true
          retries.current = 0
        } catch (error) {
          if (identity.current !== owner) return
          const status = (error as { status?: number }).status
          if (status === 401 || status === 403) { clear(); return }
          // 未收到回执不代表未写入。限流、网络或服务器暂时失败按递增间隔再试三次，然后等待用户手动重试。
          if (!status || status === 408 || status === 429 || status >= 500) {
            if (mounted.current && retries.current < 3) timer.current = window.setTimeout(flush, 1200 * 2 ** retries.current++)
            break
          }
          blocked.add(sid)
          const rejected = errText(error, '请核对原会话与停点')
          const next = await seal(owner.key, name, { ...ticket, rejected })
          if (identity.current === owner && localStorage.getItem(name) === value) localStorage.setItem(name, next)
          changed = true
        }
      }
    }
    try {
      // 支持跨标签锁的环境在发送前串行复读，旧浏览器由服务端稳定操作号和区间并集兜底。
      if (navigator.locks) await navigator.locks.request(prefix(owner), send)
      else await send()
    } catch {
      if (identity.current === owner) warn('无法核对停点回执，已保留本机副本。')
    } finally {
      if (identity.current === owner) {
        await scan(owner)
        setSaving(false)
        if (changed && mounted.current && identity.current === owner) callbacks.current.refresh()
      }
    }
  }, [scan, clear, authorized])

  /** cache 接收投影、校时差、可选新会话和手选范围。异步返回是否落盘，失败保留之前的计划和所有待交停点。 */
  const cache = useCallback(async (data: StudyData, offset: number, started?: Session, range?: DayRange) => {
    const owner = identity.current
    if (!owner) return false
    restoring.current++
    const seq = ++caching.current
    /** current 无参数，返回发起刷新时的页面与身份是否仍有效，避免迟来的预览或注销前的异步写入。 */
    const current = () => seq === caching.current && identity.current === owner && mounted.current
    try {
      const result = await storeDay(owner, data, offset, started, range, current)
      if (!result || !current()) return false
      setCopy(result.copy); setSize(result.size); report('')
      return true
    } catch (error) {
      if (current()) report(error instanceof Error && !(error instanceof DOMException) ? error.message : '今日计划缓存失败，请检查本机空间或重新选择下载范围。')
      return false
    }
  }, [])

  /** connect 接收本次读取的授权，返回可否使用当前响应。仅首次核实身份时补交，避免实时刷新反复触发重发。 */
  const connect = useCallback(async (access?: ReviewAccess) => {
    if (access) alignOffline(access.scope)
    if (scope.current && scope.current !== access?.scope) { clear(); return false }
    restoring.current++
    disconnect(!navigator.onLine)
    if (identity.current) {
      if (reconnect.current && navigator.onLine) void drain()
      reconnect.current = false
      return true
    }
    scope.current = access?.scope
    if (workspace.current?.scope !== access?.scope) workspace.current = undefined
    if (!access || !crypto.subtle) { warn('当前仅支持在线保存，请等待停点确认后再离开。'); return true }
    const token = ++epoch.current
    try {
      const key = workspace.current?.key ?? await localKey(access.key)
      if (token !== epoch.current || !mounted.current) return false
      workspace.current = identity.current = { scope: access.scope, key }
      enable(true); warn('')
      void drain()
    } catch { if (token === epoch.current) warn('无法启用离线保护，请在线保存。') }
    return token === epoch.current
  }, [workspace, clear, drain])

  /** restore 接收是否仅更新缓存的可选标志，异步返回是否具备原身份。跨页清理也更新已打开的页面，不能断网后继续展示被清理的旧计划。 */
  const restore = useCallback(async (storageOnly = false) => {
    const owner = workspace.current
    if (!owner || !mounted.current || revoked.current) return false
    const seq = ++restoring.current
    if (!storageOnly) {
      identity.current = owner
      scope.current = owner.scope
      reconnect.current = true
      disconnect(true); enable(true)
      void scan(owner)
    } else if (identity.current !== owner) return false
    try {
      const name = dayKey(owner)
      const value = localStorage.getItem(name)
      if (!value) { setCopy(undefined); setSize(0); return true }
      const recent = await unseal<DayCopy>(owner.key, name, value)
      if (identity.current !== owner || !mounted.current || seq !== restoring.current) return false
      if (!Array.isArray(recent.agenda.items) || !Array.isArray(recent.agenda.sessions)) throw new Error('缺少计划内容')
      setCopy(recent); setSize(occupied(name, value))
    } catch { if (identity.current === owner) warn('无法读取上一次的本机计划，请联网恢复。') }
    return true
  }, [workspace, scan])

  useEffect(() => {
    mounted.current = true
    /** online 无参数，重连时唤醒列表并重试已有停点。服务端在读取提交内容前核对原身份。 */
    function online() { reconnect.current = false; retries.current = 0; disconnect(false); callbacks.current.refresh(); void drain() }
    /** offlineNow 无参数，断网时保留当前内存中的已确认计划，不创建新的服务端会话。 */
    function offlineNow() { disconnect(true) }
    /** storage 接收本机存储事件，其他标签完成补交后刷新当前待交状态。读取失败由 scan 提示。 */
    function storage(event: StorageEvent) {
      const owner = identity.current
      if (owner && (!event.key || event.key.startsWith(prefix(owner)))) void scan(owner)
      if (owner && (!event.key || event.key === dayKey(owner))) void restore(true)
    }
    window.addEventListener(lockEvent, clear)
    window.addEventListener('online', online)
    window.addEventListener('offline', offlineNow)
    window.addEventListener('storage', storage)
    return () => {
      mounted.current = false
      epoch.current++
      window.clearTimeout(timer.current)
      window.removeEventListener(lockEvent, clear)
      window.removeEventListener('online', online)
      window.removeEventListener('offline', offlineNow)
      window.removeEventListener('storage', storage)
    }
  }, [clear, drain, scan, restore])

  /** save 接收停点及会话标题，返回是否仍待补交。先加密落盘再请求，失败时保留表单和原操作，禁止明文降级。 */
  async function save(change: Point, title: string) {
    if (revoked.current) throw new Error('工作区已退出')
    const owner = identity.current
    if (!owner) {
      if (!navigator.onLine) throw new Error('当前环境不支持加密暂存，请保持此页并联网保存')
      try {
        const saved = await saveStudy(change, scope.current)
        if (saved.id !== change.id || !('point' in saved) || saved.point.session !== change.point.session) throw new Error('停点回执不匹配，请重试')
        return false
      } catch (error) {
        const status = (error as { status?: number }).status
        if (status === 401 || status === 403) clear()
        throw error
      }
    }
    const name = prefix(owner) + change.id
    const ticket: Ticket = { change, title, order: order.current = Math.max(Date.now(), order.current + 1) }
    const value = await seal(owner.key, name, ticket)
    if (identity.current !== owner) throw new Error('工作区已变化，请回到原账号')
    try {
      if (localStorage.getItem(name) === null) localStorage.setItem(name, value)
    } catch {
      // 已有的早期停点可能仍在等待补交。不能绕过队列直接提交新笔记，避免稍后又被旧内容覆盖。
      throw new Error('本机保存失败，请检查浏览器存储权限或剩余空间')
    }
    await drain()
    return localStorage.getItem(name) !== null
  }

  /** resolve 接收已拒停点及用户选择，异步处理丢弃、原样重试或按新内容另行提交。存储失败时保留原密文。 */
  async function resolve(entry: PointEntry, action: 'discard' | 'retry' | { note: string; omitTime: boolean }) {
    const owner = identity.current
    if (!owner || !entry.ticket.rejected) return
    if (action === 'discard' && !window.confirm('仅丢弃这一条被拒的停点及其中的笔记和时间段？')) return
    try {
      const { change } = entry.ticket
      // 用户主动修改后分配新操作号，保留原始会话与排序。先完整写入新密文，写失败不能丢失旧笔记。
      const edited = typeof action === 'object' ? { ...change, id: newID(), point: {
        ...change.point, note: action.note || change.point.note !== undefined ? action.note : undefined,
        spans: action.omitTime ? [] : change.point.spans, visible: action.omitTime ? undefined : change.point.visible,
      } } : change
      const name = prefix(owner) + edited.id
      const next = action === 'discard' ? '' : await seal(owner.key, name, { ...entry.ticket, change: edited, rejected: undefined })
      if (identity.current !== owner || localStorage.getItem(entry.name) !== entry.value) return
      if (next) localStorage.setItem(name, next)
      if (!next || name !== entry.name) localStorage.removeItem(entry.name)
      await drain()
    } catch { warn('未能处理这份停点，请核对本机副本。') }
  }

  return { ...queue, offline, protectedCopy, size, cacheError, notice, saving, copy, connect, restore, cache, clear, save, resolve, drain, scope: scope.current }
}
