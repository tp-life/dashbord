/** 学习目标的本机编辑副本和待交操作。草稿只属于当前浏览器，不进同步或备份。取得确认回执后由目标仓储负责正式修订的同步。 */
import { lockEvent, type StudyIdentity, type StudyWorkspace } from './studyWorkspace'
import { useCallback, useEffect, useRef, useState } from 'react'
import { alignOffline } from './offlineAccess'
import { localKey, seal, unseal } from './localCopy'
import type { ReviewAccess } from './api'
import type { Edit, Goal } from './GoalsView'
import { api } from './runtime'
import { errText, newID } from './shared'

export type Identity = StudyIdentity & { prefix: string }
type Copy = { edit: Edit; base?: Goal; at: number; state: 'draft' | 'pending' | 'rejected'; reason?: string }
export type GoalCopy = { name: string; value: string; copy: Copy }
type Snapshot = { entries: GoalCopy[]; broken: number }
const empty: Snapshot = { entries: [], broken: 0 }
const path = '/api/practice/goals'

/** read 接收已验证的工作区身份，异步返回该身份的草稿和待交记录。单项损坏保留密文，无法访问存储时交给上层提示。 */
async function read(owner: Identity): Promise<Snapshot> {
  const entries: GoalCopy[] = []
  let broken = 0
  for (const name of Object.keys(localStorage)) {
    if (!name.startsWith(owner.prefix)) continue
    const value = localStorage.getItem(name)
    if (!value) continue
    try {
      const copy = await unseal<Copy>(owner.key, name, value)
      if (!copy.edit.operation || !copy.edit.id || !Array.isArray(copy.edit.goal.nodes) ||
          !Number.isSafeInteger(copy.at) || !['draft','pending','rejected'].includes(copy.state)) throw new Error('副本格式不正确')
      entries.push({ name, value, copy })
    } catch { broken++ }
  }
  entries.sort((a, b) => a.copy.at - b.copy.at || a.name.localeCompare(b.name))
  return { entries, broken }
}

/** removeExact 接收已读取的副本，只在密文仍相同时删除。其他标签页的新版本不受旧请求的回执影响，存储错误向上抛出。 */
function removeExact(entry?: GoalCopy) {
  if (entry && localStorage.getItem(entry.name) === entry.value) localStorage.removeItem(entry.name)
}

/** send 接收明确确认的表单和可选工作区标识，异步校验服务端回执。无保护端口的宿主仅允许即时在线提交。 */
async function send(edit: Edit, scope?: string) {
  const result = await api<{ ok: boolean; operation?: string }>(path, {
    method: 'POST', timeoutMs: 12000, body: JSON.stringify(edit), headers: scope ? { 'X-Practice-Scope': scope } : undefined,
  })
  if (!result.ok || scope && result.operation !== edit.operation) throw new Error('目标操作回执未确认')
}

/** useGoalDraft 接收会话密钥引用、目标刷新、身份失效回调和可选的离线联网许可检查，返回编辑副本、恢复、确认及重试操作。身份密钥只在内存中使用，不允许明文降级。 */
export function useGoalDraft(session: StudyWorkspace, refresh: () => void, lost: () => void, authorized?: () => boolean) {
  const callbacks = useRef({ refresh, lost })
  callbacks.current = { refresh, lost }
  const owner = useRef<Identity | undefined>(undefined)
  // 浏览器可能只禁用了 Web Crypto，仍应使用服务端授予的身份约束在线操作。
  const scope = useRef<string | undefined>(undefined)
  const generation = useRef(0)
  const reader = useRef(0)
  const serial = useRef(0)
  const active = useRef<GoalCopy | undefined>(undefined)
  const slot = useRef('')
  const retry = useRef(0)
  const timer = useRef(0)
  const running = useRef(false)
  const [snapshot, show] = useState(empty)
  const [notice, warn] = useState('')
  const [status, setStatus] = useState('')
  const [available, enable] = useState(false)
  const [sending, setSending] = useState(false)

  /** clear 无参数，清除当前身份的明文及重试计时器，保留尚未送达的密文。迟到的异步读取和写入不得复活旧身份。 */
  const clear = useCallback(() => {
    generation.current++; serial.current++; reader.current++
    window.clearTimeout(timer.current)
    owner.current = undefined
    scope.current = undefined
    session.current = undefined
    active.current = undefined
    slot.current = ''
    show(empty); enable(false); setStatus(''); warn('')
    callbacks.current.lost()
  }, [session])

  /** scan 接收身份，异步刷新列表并返回快照。同一页面多个读取以最后一次为准，存储不可用时停止自动处理。 */
  const scan = useCallback(async (identity: Identity) => {
    const seq = ++reader.current
    try {
      const snapshot = await read(identity)
      if (seq === reader.current && owner.current === identity) show(snapshot)
      return snapshot
    } catch {
      if (owner.current === identity) warn('无法读取本机目标副本，请检查存储权限。')
      return empty
    }
  }, [])

  /** deliver 接收身份和待交密文，返回已接收、需核对或等待重试的结果。只有服务端明确拒绝时才把原操作退回编辑状态。 */
  const deliver = useCallback(async (identity: Identity, entry: GoalCopy) => {
    const { name, value, copy } = entry
    if (identity !== owner.current || !navigator.onLine || authorized && !authorized()) return 'pending'
    try { if (localStorage.getItem(name) !== value) return 'pending' }
    catch { return 'pending' }
    try {
      await send(copy.edit, identity.scope)
    } catch (error) {
      if (identity !== owner.current) return 'pending'
      const code = (error as { status?: number }).status
      if (code === 401 || code === 403) { clear(); return 'pending' }
      if (!code || code === 408 || code === 429 || code >= 500) return 'pending'
      const reason = errText(error, '提交被拒，请核对目标')
      const rejected: Copy = { ...copy, state: 'rejected', reason }
      const changed = await seal(identity.key, name, rejected)
      if (owner.current === identity && localStorage.getItem(name) === value) {
        localStorage.setItem(name, changed)
        if (active.current?.value === value) active.current = { name, value: changed, copy: rejected }
      }
      return reason
    }
    if (identity === owner.current) {
      // 回执已核对，清理失败仍是保存成功。下次扫描复用操作号核对，避免用户因误报而再建目标。
      try { removeExact(entry) }
      catch { warn('已确认保存，本机待交记录将在下次打开时重新核对。') }
    }
    return 'saved'
  }, [clear, authorized])

  /** drain 无参数，按本机确认时间依次重发待交操作。网络不确定时停止本轮，至多退避三次，旧操作不会被改成基于最新版本的写入。 */
  const drain = useCallback(async function flush() {
    const identity = owner.current
    if (!identity || running.current) return
    running.current = true
    window.clearTimeout(timer.current)
    let changed = false
    try {
      const data = await scan(identity)
      for (const entry of data.entries) {
        if (identity !== owner.current || !navigator.onLine || authorized && !authorized()) break
        if (entry.copy.state !== 'pending') continue
        setSending(true)
        const result = await deliver(identity, entry)
        if (identity !== owner.current) return
        if (result === 'pending') {
          if (retry.current < 3) timer.current = window.setTimeout(flush, 1200 * 2 ** retry.current++)
          break
        }
        changed = true
      }
      if (changed && identity === owner.current) {
        await scan(identity)
        callbacks.current.refresh()
      }
    } catch {
      if (identity === owner.current) warn('无法核对待交目标，已保留本机副本。')
    } finally { running.current = false; setSending(false) }
  }, [deliver, scan, authorized])

  /** connect 接收目标请求的保护材料，异步返回是否可展示此次响应。密钥不可用时仅支持在线编辑，身份改变时清空原页面。 */
  const connect = useCallback(async (access?: ReviewAccess) => {
    if (access) alignOffline(access.scope)
    if (scope.current && scope.current !== access?.scope) {
      clear()
      return false
    }
    if (owner.current) return true
    if (session.current?.scope !== access?.scope) session.current = undefined
    scope.current = access?.scope
    if (!access || !crypto.subtle) {
      warn('当前环境仅支持在线保存，离开前请确认已提交。')
      return true
    }
    const token = ++generation.current
    try {
      const key = await localKey(access.key)
      if (generation.current !== token) return false
      owner.current = { scope: access.scope, key, prefix: 'practice.goal.v1.' + access.scope + '.' }
      session.current = owner.current
      enable(true); warn(''); retry.current = 0
      void drain()
      return true
    } catch {
      if (generation.current !== token) return false
      warn('本机加密不可用，请在线提交后再离开。')
      return true
    }
  }, [clear, drain, session])

  /** resume 无参数，浏览器明确离线或独立页已用口令解锁时恢复原身份并返回真。不会向网络重发或解锁其他账号的副本。 */
  const resume = useCallback(() => {
    if ((!authorized && navigator.onLine) || !session.current) return false
    const identity = { ...session.current, prefix: 'practice.goal.v1.' + session.current.scope + '.' }
    owner.current = identity
    scope.current = identity.scope
    enable(true)
    void scan(identity)
    return true
  }, [scan, session, authorized])

  useEffect(() => {
    /** online 无参数，重连时重新核对身份和目标版本。已绑定的副本仍须携带原身份才能补交。 */
    function online() {
      callbacks.current.refresh()
      retry.current = 0
      void drain()
    }
    /** storage 接收其他标签页的存储事件，只刷新同身份列表，不在别人打字时抢先提交。 */
    function storage(e: StorageEvent) {
      if (owner.current && (!e.key || e.key.startsWith(owner.current.prefix))) void scan(owner.current)
    }
    window.addEventListener('online', online)
    window.addEventListener('storage', storage)
    window.addEventListener(lockEvent, clear)
    return () => {
      window.removeEventListener('online', online)
      window.removeEventListener('storage', storage)
      window.removeEventListener(lockEvent, clear)
      window.clearTimeout(timer.current)
      generation.current++
      // 普通切页仍允许最后一次加密落盘。注销由 clear 立即撤销写入资格，二者不能共用同一种清理。
      owner.current = undefined
    }
  }, [clear, drain, scan])

  /** begin 接收可选的待恢复副本，开始独立编辑会话。每个页面使用独立随机键，防止两个标签在同一草稿上互相覆盖。 */
  function begin(entry?: GoalCopy) {
    serial.current++
    active.current = entry
    slot.current = newID()
    setStatus(entry ? '已打开本机加密副本' : '')
  }

  /** persist 接收表单、打开时的基线和保存意图，异步返回成功落盘的密文。序号保证后输入的内容不会被先前的慢加密覆盖。 */
  async function persist(edit: Edit, base: Goal | undefined, state: 'draft' | 'pending') {
    const identity = owner.current
    if (!identity) return
    const seq = ++serial.current
    const old = active.current
    const name = identity.prefix + (slot.current ||= newID())
    const copy: Copy = { edit, base, state, at: Date.now() }
    setStatus('正在加密保存…')
    try {
      const value = await seal(identity.key, name, copy)
      if (seq !== serial.current) return
      localStorage.setItem(name, value)
      // 新键已经写入才清理恢复前的旧副本。若另一标签改过它，比较失败会保留两份。
      if (old?.name !== name) removeExact(old)
      const entry = { name, value, copy }
      active.current = entry
      setStatus(state === 'draft' ? '本机草稿已加密保存' : '已在本机保存待交操作')
      return entry
    } catch {
      if (seq === serial.current) setStatus('未能保护最新输入，请勿离开。请检查本机存储权限和剩余空间。')
    }
  }

  /** close 接收是否明确丢弃副本，关闭当前编辑会话。删除失败仍保留密文并提示，不影响已确认的目标。 */
  function close(discard: boolean) {
    serial.current++
    try { if (discard) removeExact(active.current) }
    catch { warn('本机草稿未能清除，请在列表中重新核对。') }
    active.current = undefined
    slot.current = ''
    setStatus('')
    if (owner.current) void scan(owner.current)
  }

  /** confirm 接收用户已核对的表单与原始基线，返回保存或等待补交状态。明确的业务拒绝抛错并保持编辑，未确认的草稿不会走这里。 */
  async function confirm(edit: Edit, base?: Goal) {
    const identity = owner.current
    if (!identity && authorized) throw new Error('离线授权已失效，请重新核对')
    if (!identity) { await send(edit, scope.current); return 'saved' }
    const task = persist(edit, base, 'pending')
    const attempt = serial.current
    const entry = await task
    if (owner.current !== identity || serial.current !== attempt) throw new Error('编辑或身份已变化，请重新核对。')
    if (!entry) {
      // 浏览器禁用存储或空间不足时允许显式在线保存。失败时保留旧副本和编辑器，不能自动重发未持久化的输入。
      if (authorized || !navigator.onLine || !window.confirm('本机无法加密暂存。仅在线提交当前目标？断网时无法自动补交。')) {
        throw new Error('尚未提交，请保留表单并检查本机存储空间。')
      }
      await send(edit, identity.scope)
      if (identity === owner.current) {
        try { removeExact(active.current) }
        catch { warn('目标已提交，但旧草稿未能清理，请在本机核对。') }
      }
      return 'saved'
    }
    const result = await deliver(identity, entry)
    if (owner.current !== identity) throw new Error('工作区身份已变化，请回原工作区查看待交记录。')
    if (result === 'pending') {
      window.clearTimeout(timer.current)
      retry.current = 0
      if (navigator.onLine) timer.current = window.setTimeout(drain, 1200)
    } else if (result !== 'saved') {
      setStatus('未通过校验，已保留本机副本')
      callbacks.current.refresh()
      throw new Error(result)
    }
    return result
  }

  /** discard 接收明确选中的草稿或被拒操作，删除原密文并刷新。等待回执的操作不能据此推断尚未被接收。 */
  function discard(entry: GoalCopy) {
    if (!owner.current || entry.copy.state === 'pending' || !window.confirm('仅丢弃这份本机目标草稿？已保存的路线不会改变。')) return
    try { removeExact(entry); void scan(owner.current) }
    catch { warn('本机副本未删除，请检查存储权限。') }
  }

  return { ...snapshot, status, notice, available, sending, connect, resume, identity: owner.current, begin, close, confirm, discard, persist, drain, clear,
    headers: scope.current ? { 'X-Practice-Scope': scope.current } : undefined }
}
