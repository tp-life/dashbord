/** 专项训练待交箱。密文属于本机传输状态，不进入同步或备份。只有服务端回执对应的训练事件和证据进入学习同步。 */
import { authLostEvent } from '@workbench/shell'
import { useCallback, useEffect, useRef, useState } from 'react'
import type { ReviewAccess } from './api'
import { localKey, seal, unseal } from './localCopy'
import { advanceQuestion, drillName, loadQuestion, paperCopy, projectPaper, saveQuestion, type DrillRange, type DrillPaper } from './drillDownload'
import type { StudyIdentity } from './studyWorkspace'
import { alignOffline } from './offlineAccess'
import { api } from './runtime'
import { errText, newID } from './shared'

/** 原题版本与会话标识仅用于补交失败时核对。计分、限时和辅助记录全部由服务端按父版本确认。 */
export type DrillTicket = {
  session: string; question: string; title: string; order: number; rejected?: string
  command: { marks?: number[]; guide?: string; action: 'draft' | 'submit' | 'pause' | 'hint' | 'reveal'; id: string; base: string; answer: string; raw: string; unsure: boolean }
}
type Identity = { key: CryptoKey; scope: string; prefix: string }
type Entry = { name: string; value: string; ticket: DrillTicket }
type Snapshot = { entries: Entry[]; broken: number }
const empty: Snapshot = { entries: [], broken: 0 }

/** read 接收已验证身份，异步返回当前工作区的操作和损坏条数。单条解密失败保留密文，存储权限错误由调用者提示。 */
async function read(identity: Identity): Promise<Snapshot> {
  const entries: Entry[] = []
  let broken = 0
  for (const name of Object.keys(localStorage)) {
    if (!name.startsWith(identity.prefix)) continue
    const value = localStorage.getItem(name)
    if (!value) continue
    try {
      const ticket = await unseal<DrillTicket>(identity.key, name, value)
      const cmd = ticket.command
      if (name !== identity.prefix + cmd.id || !cmd.base || !ticket.session || !ticket.question || !Number.isSafeInteger(ticket.order) ||
        !['draft', 'pause', 'submit', 'hint', 'reveal'].includes(cmd.action)) throw new Error('训练副本不完整')
      entries.push({ name, value, ticket })
    } catch { broken++ }
  }
  // 同一分支的后继操作以父操作的本机顺序为下界。不同题同一毫秒提交时按编号确定顺序，互不覆盖。
  entries.sort((a, b) => a.ticket.order - b.ticket.order || a.name.localeCompare(b.name))
  return { entries, broken }
}

/** useDrillOutbox 接收回执、失去身份和刷新回调及独立页的可选授权检查，返回补交状态与操作。断网或永久拒绝均保留原稿，不能静默套用新版本。 */
export function useDrillOutbox(receipt: (ticket: DrillTicket) => void, reset: () => void, refresh: () => void, authorized?: () => boolean) {
  const callbacks = useRef({ receipt, reset, refresh })
  callbacks.current = { receipt, reset, refresh }
  const identity = useRef<Identity | undefined>(undefined)
  const generation = useRef(0)
  const running = useRef(false)
  const requested = useRef(false)
  const timer = useRef(0)
  const retries = useRef(0)
  const [snapshot, setSnapshot] = useState(empty)
  const [message, setMessage] = useState('')
  const [sending, setSending] = useState(false)

  /** clear 无参数，撤销当前解密会话并通知页面清空内存，无返回值。晚到的请求不能将原用户数据重新显示。 */
  const clear = useCallback(() => {
    identity.current = undefined
    generation.current++
    window.clearTimeout(timer.current)
    setSnapshot(empty)
    setMessage('')
    callbacks.current.reset()
  }, [])

  /** drain 无参数，串行读取并尝试发送已落盘操作。响应丢失时只重发原编号，限流、超时和网络错误最多自动重试三轮。 */
  const drain = useCallback(async function flush() {
    const owner = identity.current
    if (!owner) return
    if (running.current) { requested.current = true; return }
    running.current = true
    window.clearTimeout(timer.current)
    let changed = false
    try {
      const copy = await read(owner)
      if (owner !== identity.current) return
      setSnapshot(copy)
      setMessage('')
      const rejected = new Set<string>()
      const blocked = new Set<string>()
      for (const entry of copy.entries) {
        if (owner !== identity.current || !navigator.onLine || authorized && !authorized()) break
        const { ticket, name, value } = entry
        const cmd = ticket.command
        // 本机下载推进失败只暂停对应会话，其他试卷仍能取得回执。
        if (blocked.has(ticket.session)) continue
        if (ticket.rejected) { rejected.add(cmd.id); continue }
        // 另一页面可能已经取到回执或标为冲突。重新读取变更，比直接跳过父项继续交卷更安全。
        if (localStorage.getItem(name) !== value) { requested.current = true; break }
        let reason = rejected.has(cmd.base) ? '依赖的进度保存失败，请改用最新作答核对。' : ''
        if (!reason) {
          setSending(true)
          try {
            const ack = await api<{ id: string }>('/api/practice/training', { method: 'POST', timeoutMs: 12000,
              headers: { 'X-Practice-Scope': owner.scope }, body: JSON.stringify(cmd) })
            if (owner !== identity.current) return
            if (ack.id !== cmd.id) throw new Error('训练回执尚未确认')
            // 先推进已下载题目的父版本，避免当前页在草稿回执后仍以更早的版本交卷。
            try { await advanceQuestion(owner, ticket) }
            catch {
              // 答案已确认，保留同号操作作为推进依据。下一次补交会匹配已有回执，不能从旧题继续提交。
              setMessage('作答已确认，下载进度未能更新。请清理旧下载，再重试补交。')
              blocked.add(ticket.session)
              continue
            }
            if (owner !== identity.current) return
            if (localStorage.getItem(name) === value) localStorage.removeItem(name)
            callbacks.current.receipt(ticket)
            changed = true
            continue
          } catch (error) {
            if (owner !== identity.current) return
            const status = (error as { status?: number }).status
            if (status === 401 || status === 403) { clear(); return }
            if (!status || status === 408 || status === 429 || status >= 500) {
              if (retries.current < 3) timer.current = window.setTimeout(flush, 1200 * 2 ** retries.current++)
              else setMessage('网络仍不可用，恢复后请手动补交。')
              break
            }
            reason = errText(error, '服务端未接受这次作答，请核对原稿')
          }
        }
        // 永久错误的原因随同原稿加密保留。未匹配的旧回执不能清除或重新创建另一标签已处置的副本。
        rejected.add(cmd.id)
        const replacement = await seal(owner.key, name, { ...ticket, rejected: reason })
        if (owner !== identity.current) return
        if (localStorage.getItem(name) === value) localStorage.setItem(name, replacement)
        changed = true
      }
      if (changed && identity.current === owner) {
        const next = await read(owner)
        if (identity.current === owner) {
          setSnapshot(next)
          callbacks.current.refresh()
        }
      }
    } catch {
      if (owner === identity.current) setMessage('无法核对本机训练副本，请检查浏览器存储权限后重试。')
    } finally {
      running.current = false
      setSending(false)
      if (requested.current) { requested.current = false; void flush() }
    }
  }, [clear, authorized])

  /** resume 接收口令解锁的身份，异步读取待交操作。独立页必须另行核实联网授权才能发出请求。 */
  const resume = useCallback(async (owner: StudyIdentity) => {
    identity.current = { ...owner, prefix: 'practice.drill.v1.' + owner.scope + '.' }
    await drain()
  }, [drain])

  /** download 接收原分支范围、题数、容量上限、旧密文及页面有效性检查，异步申请授权题面。身份、版本或存储错误保留旧副本。 */
  async function download(range: DrillRange, count: number, limit: number, before: string | null, active: () => boolean) {
    const owner = identity.current
    if (!owner) throw new Error('请先重新进入原工作区')
    const query = new URLSearchParams({ head: range.head, count: String(count) })
    const paper = await api<DrillPaper>('/api/practice/training/offline?' + query, {
      headers: { 'X-Practice-Scope': owner.scope }, timeoutMs: 15000,
    }).catch(error => {
      // 已切换的身份不受旧请求影响。拒绝原工作区时立即撤回内存中的训练内容。
      if (owner === identity.current && (error?.status === 401 || error?.status === 403)) clear()
      throw error
    })
    const copy = paperCopy(paper, range, count)
    await saveQuestion(owner, copy, before, () => identity.current === owner && active(), limit)
  }

  /** currentPaper 无参数，异步合并同一身份的下载和待交记录。读取期间有提交回执时重新核对，避免短暂回退到上一题而覆盖输入。 */
  const currentPaper = useCallback(async () => {
    const owner = identity.current
    if (!owner) return
    // 两个独立存储键之间可能恰好发生跨标签补交。连续三次无法取得一致快照时停止派题，等待下一次刷新。
    for (let attempt = 0; attempt < 3; attempt++) {
      const before = localStorage.getItem(drillName(owner.scope))
      if (!before) return
      const [copy, saved] = await Promise.all([loadQuestion(owner), read(owner)])
      if (identity.current !== owner) return
      if (before !== localStorage.getItem(drillName(owner.scope))) continue
      if (!copy || saved.broken) throw new Error('请先核对无法读取的作答副本。')
      return projectPaper(copy, saved.entries.map(row => row.ticket))
    }
    throw new Error('下载正在更新，请稍后重试。')
  }, [])

  /** connect 接收服务端随训练快照返回的授权，异步返回快照是否仍能使用。身份改变时清空旧内容，缺少保护能力仅允许在线保存。 */
  const connect = useCallback(async (access?: ReviewAccess) => {
    if (access) alignOffline(access.scope)
    if (identity.current) {
      if (identity.current.scope === access?.scope) return true
      clear()
      return false
    }
    if (!access || !crypto.subtle) {
      setMessage('本机未启用离线保护，仅支持在线提交。请等保存成功再离开。')
      return true
    }
    const version = ++generation.current
    try {
      const key = await localKey(access.key)
      if (version !== generation.current) return false
      identity.current = { key, scope: access.scope, prefix: 'practice.drill.v1.' + access.scope + '.' }
      retries.current = 0
      void drain()
      return true
    } catch {
      if (version !== generation.current) return false
      setMessage('无法开启本机加密保护，仅支持在线提交。')
      return true
    }
  }, [clear, drain])

  useEffect(() => {
    /** wake 接收联网或存储事件，恢复原身份的待确认操作。其他用途和其他身份的变化不触发读取。 */
    function wake(event: Event) {
      if (event instanceof StorageEvent && (!identity.current || !event.key?.startsWith(identity.current.prefix))) return
      retries.current = 0
      void drain()
      if (event.type === 'online' || event instanceof StorageEvent && !event.newValue) callbacks.current.refresh()
    }
    const lost = authLostEvent()
    window.addEventListener('online', wake)
    window.addEventListener('storage', wake)
    window.addEventListener(lost, clear)
    window.addEventListener('dashbord:logout', clear)
    return () => {
      window.removeEventListener('online', wake)
      window.removeEventListener('storage', wake)
      window.removeEventListener(lost, clear)
      window.removeEventListener('dashbord:logout', clear)
      window.clearTimeout(timer.current)
      generation.current++
      identity.current = undefined
    }
  }, [clear, drain])

  type Input = Omit<DrillTicket, 'order' | 'command'> & { command: Omit<DrillTicket['command'], 'id'> }

  /** enqueue 接收作答意图及是否来自本机试卷的标志，异步返回是否由待交箱接管。相同工作区的多个标签串行落盘，原身份失效或写入失败时保留输入。 */
  async function enqueue(input: Input, offline = false) {
    const owner = identity.current
    if (!owner) return false
    return navigator.locks ? navigator.locks.request(owner.prefix, () => append(input, owner, offline)) : append(input, owner, offline)
  }

  /** append 接收操作、取得锁之前的身份和离线标志，返回异步保存结果。无保护能力返回假，落盘失败抛错，禁止降级为明文。 */
  async function append(input: Input, expected: Identity, offline: boolean) {
    const owner = identity.current
    if (owner !== expected) throw new Error('训练身份已变化，请重新打开原工作区')
    const current = await read(owner).catch(() => { throw new Error('浏览器禁止读取本机副本，请检查存储权限并保留当前输入。') })
    if (identity.current !== owner) throw new Error('训练身份已变化，请重新打开原工作区')
    const { command } = input
    if (offline) {
      // 离线页显示的已经是叠加草稿后的版本。其他标签在输入期间提交或替换下载时，绝不能把旧输入接到新题。
      const paper = await loadQuestion(owner)
      const active = paper && projectPaper(paper, current.entries.map(row => row.ticket)).current
      if (current.broken || active?.session !== input.session || active.head !== command.base || active.question.id !== input.question) {
        throw new Error('本机答题进度已变化，请先保留输入并重新核对。')
      }
    }
    let base = command.base
    let order = Date.now()
    // 下一题直接依赖上一题的提交号。时钟回拨或连续点击也必须让父项先发出，避免后继被误拒绝。
    const prior = current.entries.find(e => e.ticket.command.id === base)?.ticket
    if (prior) {
      const valid = prior.question === input.question ? prior.command.action === 'draft' : prior.command.action === 'submit'
      if (!valid || prior.session !== input.session || prior.rejected) throw new Error('前一项尚需核对，请保留回答并联网重试。')
      order = Math.max(order, prior.order + 1)
    }
    // 连续保存草稿后仍可交卷。若另一标签已经提交、暂停或请求揭晓，不能把新回答接到未知状态之后。
    // 仅接续从当前父版本开始的操作链。已确认的前缀可能正在由另一标签清理，其他分支也可能有独立进度。
    for (const { ticket } of current.entries) {
      if (ticket.rejected || ticket.session !== input.session || ticket.question !== input.question) continue
      if (ticket.command.base !== base) continue
      if (ticket.command.action !== 'draft' || command.action === 'hint' || command.action === 'reveal') {
        throw new Error('请先等待这道题的上一次操作确认。')
      }
      base = ticket.command.id
      order = Math.max(order, ticket.order + 1)
    }
    const id = newID()
    const ticket: DrillTicket = { ...input, command: { ...command, base, id }, order }
    const name = owner.prefix + id
    const value = await seal(owner.key, name, ticket)
    if (identity.current !== owner) throw new Error('训练身份已变化，请重新打开原工作区')
    try { localStorage.setItem(name, value) }
    catch { throw new Error('本机副本未能保存，请保留当前输入并检查浏览器剩余空间和存储权限。') }
    setSnapshot({ ...current, entries: [...current.entries, { name, value, ticket }] })
    retries.current = 0
    void drain()
    return true
  }

  /** discard 接收已被拒绝的记录号，确认后仅删除这一份本机副本，无返回值。网络结果未知时不得删除。 */
  function discard(id: string) {
    const entry = snapshot.entries.find(row => row.ticket.command.id === id && row.ticket.rejected)
    if (!entry || !window.confirm('删除这份被拒绝的本机副本？请先保留需要的内容。')) return
    try {
      if (localStorage.getItem(entry.name) === entry.value) localStorage.removeItem(entry.name)
      void drain()
    } catch { setMessage('无法移除本机副本，请检查浏览器存储权限。') }
  }

  return { scope: identity.current?.scope, connect, resume, download, currentPaper, clear, enqueue, discard, sending, message, drain, broken: snapshot.broken,
    tickets: snapshot.entries.map(entry => entry.ticket), protected: !!identity.current }
}
