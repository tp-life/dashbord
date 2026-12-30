/** 评分的本机待提交队列。只保留加密操作，不保存卡面、答案、密钥或登录凭据。服务端回执确认后由学习模块同步。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { authLostEvent } from '@workbench/shell'
import { practiceApi, type CardUnit, type RelearnUnit, type RelearnStep, type RatingBaseline, type ReviewAccess } from './api'
import { alignOffline } from './offlineAccess'
import { localKey, seal, unseal } from './localCopy'
import { acknowledgeCard, type DownloadUnit } from './reviewDownload'
import type { StudyIdentity } from './studyWorkspace'
import { newID } from './shared'

type Grade = 'again' | 'hard' | 'good' | 'easy'
export type RatingOperation = { step?: RelearnStep; rejected?: string; id: string; card: string; cloze: number; grade: Grade; base: RatingBaseline; order: number; undo: boolean }
type Entry = { op: RatingOperation; name: string; sealed: string }
type Session = { scope: string; key: CryptoKey; prefix: string; offset: number }
type Issue = { entry: Entry; reason: string }
type Pending = { entries: Entry[]; broken: number }
const empty: Pending = { entries: [], broken: 0 }

/** read 接收当前身份会话，异步返回按本机顺序排列的操作及损坏数量。单条损坏不删除原文，不妨碍独立操作。 */
async function read(session: Session): Promise<Pending> {
  const entries: Entry[] = []
  let broken = 0
  for (const name of Object.keys(localStorage).filter(n => n.startsWith(session.prefix))) {
    const sealed = localStorage.getItem(name)
    if (!sealed) continue
    try {
      const op = await unseal<RatingOperation>(session.key, name, sealed)
      if (op.base.scope !== session.scope || name !== session.prefix + op.id + (op.undo ? '.undo' : '') ||
          !op.card || !op.base.version || !Number.isSafeInteger(op.order)) throw new Error('评分副本格式异常')
      entries.push({ op, name, sealed })
    } catch { broken++ }
  }
  // 离线时先确认正式评分，再交重练及其撤销，最后撤销正式评分。分层排序避免跨标签时钟回拨造成依赖错序。
  /** rank 接收操作 op，返回依赖层级，纯计算无错误。 */
  const rank = (op: RatingOperation) => op.undo ? 3 : !op.step ? 0 : op.step.action === 'undo' ? 2 : 1
  entries.sort((a, b) => rank(a.op) - rank(b.op) || a.op.order - b.op.order || a.op.id.localeCompare(b.op.id))
  return { entries, broken }
}

/** remove 接收读取到的密文快照，仅清理完全相同的副本。存储权限变化抛错，重复回执不影响其他操作。 */
function remove(entry: Entry) {
  if (localStorage.getItem(entry.name) === entry.sealed) localStorage.removeItem(entry.name)
}

/** sendStep 接收已有操作 op，异步核对服务端回执。缺少步骤、身份错误或结果未知时抛错，调用方保留原号。 */
async function sendStep(op: RatingOperation) {
  if (!op.step) throw new Error('缺少重练步骤')
  const reply = await practiceApi.relearn({ ...op.step, id: op.id, card_id: op.card, cloze: op.cloze, version: op.base.version }, op.base.scope)
  if (reply.id !== op.id) throw new Error('重练回执不匹配')
}

/** depends 接收待提交操作 op 和拒绝的原号 id，返回是否应随原件一起清理，不触碰其他卡片，无错误。 */
function depends(op: RatingOperation, id: string) {
  return op.id === id || op.step?.review_id === id || op.step?.target === id
}

/** useReviewOutbox 接收重读回调 reload、清空当前页回调 reset、可选联网授权检查，返回登录、评分、撤销与恢复状态。
 * 每个标签可以独立补交，服务端按稳定评分号去重。未知结果继续保留，明确拒绝的操作交给用户处理。
 */
export function useReviewOutbox(reload: () => void, reset: () => void, authorized?: () => boolean) {
  const session = useRef<Session | null>(null)
  const generation = useRef(0)
  const running = useRef(false)
  const again = useRef(false)
  const timer = useRef(0)
  const attempts = useRef(0)
  const lastOrder = useRef(0)
  const fallback = useRef<RatingOperation | null>(null)
  const [pending, setPending] = useState(empty)
  const [issue, setIssue] = useState<Issue>()
  const [message, setMessage] = useState('')
  const callbacks = useRef({ reload, reset })
  callbacks.current = { reload, reset }

  /** clear 无参数，丢弃当前页面的解密状态，不删除未提交密文。身份变化时令所有旧异步结果过期，无返回值。 */
  const clear = useCallback(() => {
    generation.current++
    session.current = null
    fallback.current = null
    window.clearTimeout(timer.current)
    setPending(empty)
    setIssue(undefined)
    setMessage('')
    callbacks.current.reset()
  }, [])

  /** flush 无参数，按依赖顺序发送当前身份的待提交项。超时、掉线和限流最多自动退避三次，永久错误保留并展示。 */
  const flush = useCallback(async function drain() {
    const current = session.current
    if (!current) return
    if (running.current) { again.current = true; return }
    running.current = true
    let warning = ''
    let changed = false
    let retry = false
    try {
      const copy = await read(current)
      if (session.current !== current) return
      setPending(copy)
      setIssue(undefined)
      const rejected = new Set<string>()
      let first: Issue | undefined
      for (const entry of copy.entries) {
        const { op } = entry
        if (session.current !== current) break
        if (op.rejected) {
          first ??= { entry, reason: op.rejected }
          rejected.add(op.id)
          continue
        }
        if (!navigator.onLine || authorized && !authorized()) continue
        if ([...rejected].some(id => depends(op, id)) || localStorage.getItem(entry.name) !== entry.sealed) continue
        try {
          // 身份和卡面版本在服务端落库前再次核对。收到撤销标记也属于最终回执，迟到重试不再投递。
          if (op.step) {
            await sendStep(op)
          } else if (op.undo) {
            const reply = await practiceApi.undoCardReview(op.id, current.scope)
            if (!reply.ok) throw new Error('尚未确认撤销')
          } else {
            const reply = await practiceApi.reviewCard(op.card, op.cloze, op.grade, op.id, op.base)
            if (reply.review?.id !== op.id) throw new Error('操作回执不匹配')
            // 回执是正式事实，缓存无法解密或空间不足不能导致旧评分反复提交。
            try { await acknowledgeCard(current, op.card, op.cloze, op.base.version) }
            catch { warning = '评分已确认，离线卡片未能更新，请清理旧下载。' }
          }
          remove(entry)
          changed = true
        } catch (error) {
          if (session.current !== current) return
          const status = (error as { status?: number }).status
          if (status === 401 || status === 403) { clear(); setMessage('当前身份无法补交，请回到原工作区。'); return }
          if (!status || status >= 500 || status === 429 || status === 408) { retry = true; break }
          rejected.add(op.id)
          // 永久拒绝写回加密副本。另一标签已经收到回执时不复活副本，后续重启不会静默重投已失效的版本。
          const reason = error instanceof Error ? error.message : '请核对这次评分'
          const blocked = { ...op, rejected: reason }
          const sealed = await seal(current.key, entry.name, blocked)
          if (session.current === current && localStorage.getItem(entry.name) === entry.sealed) {
            localStorage.setItem(entry.name, sealed)
            // 服务端已拒绝该卡的旧版本。立即重新获取队列，避免继续对失效的卡面进行重练。
            changed = true
            first ??= { entry: { name: entry.name, sealed, op: blocked }, reason }
          }
        }
      }
      const latest = await read(current)
      if (session.current !== current) return
      if (latest.entries.length) lastOrder.current = Math.max(lastOrder.current, ...latest.entries.map(e => e.op.order))
      setIssue(first)
      setPending(latest)
      if (changed) setMessage(warning)
      if (retry && attempts.current < 3) {
        window.clearTimeout(timer.current)
        timer.current = window.setTimeout(drain, [2000, 5000, 15000][attempts.current++])
      } else if (!retry) attempts.current = 0
    } catch { setMessage('本机存储不可用，请检查浏览器权限。') }
    finally {
      running.current = false
      if (changed && session.current === current) callbacks.current.reload()
      if (again.current) { again.current = false; void drain() }
    }
  }, [clear, authorized])

  /** resume 接收离线解锁的当前身份和下载时的校时差，异步恢复原操作顺序。重连身份核实前只读本机队列。 */
  const resume = useCallback(async (owner: StudyIdentity, offset: number) => {
    // 同页停点与目标的回执也会触发读取，复用正在发送的同一身份，避免切断已在途的评分。
    if (session.current?.scope === owner.scope) session.current.offset = offset
    else session.current = { ...owner, prefix: 'practice.rating.v1.' + owner.scope + '.', offset }
    await flush()
  }, [flush])

  /** connect 接收鉴权响应 access、服务端秒数 now，异步恢复本机队列。仅首次或身份变化时解密，旧响应不得覆盖新身份。 */
  const connect = useCallback(async (access: ReviewAccess | null | undefined, now: number) => {
    const current = session.current
    if (access) alignOffline(access.scope)
    if (current && current.scope !== access?.scope) {
      clear()
      callbacks.current.reload()
      return
    }
    if (!access || !crypto.subtle) {
      setMessage('当前环境仅支持在线评分，离开前请确认已保存。')
      return
    }
    const offset = now * 1000 - Date.now()
    if (current?.scope === access.scope) { current.offset = offset; return }
    const gen = ++generation.current
    try {
      const key = await localKey(access.key)
      if (gen !== generation.current) return
      session.current = { key, scope: access.scope, prefix: 'practice.rating.v1.' + access.scope + '.', offset }
      await flush()
    } catch { setMessage('无法打开本机评分副本，仅支持在线评分。') }
  }, [clear, flush])

  useEffect(() => {
    /** wake 接收网络或存储事件，只有本身份的评分变化才触发补交，避免其他标签频繁写草稿导致空转。 */
    function wake(e: Event) {
      if (e instanceof StorageEvent && (!session.current || !e.key?.startsWith(session.current.prefix))) return
      attempts.current = 0
      void flush()
      if (e.type === 'online' || (e instanceof StorageEvent && !e.newValue)) callbacks.current.reload()
    }
    window.addEventListener('online', wake)
    window.addEventListener('storage', wake)
    window.addEventListener(authLostEvent(), clear)
    window.addEventListener('dashbord:logout', clear)
    return () => {
      window.removeEventListener('online', wake)
      window.removeEventListener('storage', wake)
      window.removeEventListener(authLostEvent(), clear)
      window.removeEventListener('dashbord:logout', clear)
      window.clearTimeout(timer.current)
      generation.current++
      session.current = null
    }
  }, [clear, flush])

  /** save 接收评分或撤销操作 op，异步写入当前身份的加密副本后开始补交。落盘失败向调用页抛错，不能翻到下一张。 */
  async function save(current: Session, op: RatingOperation) {
    const name = current.prefix + op.id + (op.undo ? '.undo' : '')
    const sealed = await seal(current.key, name, op)
    if (current !== session.current) throw new Error('复习身份已变化')
    localStorage.setItem(name, sealed)
    setPending(prev => ({ ...prev, entries: [...prev.entries.filter(e => e.name !== name), { name, op, sealed }] }))
    attempts.current = 0
    void flush()
  }

  /** rate 接收卡片单元和等级，异步返回可撤销的操作。无本机保护能力时等待在线回执，丢失回执只允许原操作重试。 */
  async function rate(unit: CardUnit | DownloadUnit, grade: Grade): Promise<RatingOperation> {
    const current = session.current
    const now = Date.now()
    const order = lastOrder.current = Math.max(now, lastOrder.current + 1)
    const op: RatingOperation = { id: newID(), card: unit.card.id, cloze: unit.cloze, grade, order, undo: false,
      base: { version: unit.version || '', at: Math.floor((now + (current?.offset || 0)) / 1000), scope: current?.scope || '' } }
    if (current && op.base.version) {
      await save(current, op)
      return op
    }
    if (authorized) throw new Error('离线授权已失效，无法保存评分')
    const prev = fallback.current
    if (prev && (prev.step || prev.card !== op.card || prev.cloze !== op.cloze || prev.grade !== grade)) throw new Error('请先重试未确认的原评分')
    const retry = fallback.current = prev || op
    const reply = await practiceApi.reviewCard(op.card, op.cloze, grade, retry.id)
    if (reply.review.id !== retry.id) throw new Error('操作回执不匹配')
    fallback.current = null
    return retry
  }

  /** step 接收重练单元 unit、动作 action、可选目标号 target。返回已加密落盘或在线确认的操作，失败保留当前卡片。
   * order 采用服务端偏移并至少递增一毫秒，只有页面展示顺序依赖时钟，跨端完成与撤销按标识合并。
   */
  async function step(unit: RelearnUnit, action: RelearnStep['action'], target?: string): Promise<RatingOperation> {
    if (!unit.version) throw new Error('请重新加载卡面')
    const current = session.current
    const order = lastOrder.current = Math.max(Date.now(), lastOrder.current + 1)
    const stamp = order + (current?.offset || 0)
    const op: RatingOperation = {
      id: newID(), card: unit.card.id, cloze: unit.cloze, grade: 'again', order, undo: false,
      base: { version: unit.version, at: Math.floor(stamp / 1000), scope: current?.scope || '' },
      step: { review_id: unit.review_id, action, target, order: Math.max(stamp, unit.order + 1) },
    }
    if (current) {
      await save(current, op)
      return op
    }
    const prev = fallback.current
    if (prev && (prev.step?.review_id !== unit.review_id || prev.step.action !== action || prev.step.target !== target)) {
      throw new Error('请先重试未确认的重练步骤')
    }
    const retry = fallback.current = prev || op
    await sendStep(retry)
    fallback.current = null
    return retry
  }

  /** undo 接收待撤销的原评分 op，异步登记依赖原操作的撤销。身份切换或存储失败抛错，保留页面撤销入口。 */
  async function undo(op: RatingOperation) {
    if (!op.base.scope) { await practiceApi.undoCardReview(op.id); return }
    const current = session.current
    if (!current || current.scope !== op.base.scope) throw new Error('请返回原工作区撤销')
    lastOrder.current = Math.max(Date.now(), lastOrder.current + 1)
    await save(current, { ...op, order: lastOrder.current, undo: true })
  }

  /** replace 接收已核对的当前单元和新等级。新操作先加密落盘，成功后再清理被拒绝的副本，失败时仍可恢复原件。 */
  async function replace(unit: CardUnit, grade: Grade) {
    const old = issue?.entry.op
    if (!old || old.step || old.undo || old.card !== unit.card.id || old.cloze !== unit.cloze || old.base.scope !== session.current?.scope) {
      throw new Error('待处理的卡片已经变化，请重新核对')
    }
    const next = await rate(unit, grade)
    for (const entry of pending.entries) if (depends(entry.op, old.id)) remove(entry)
    setIssue(undefined)
    void flush()
    return next
  }

  /** discard 无参数，确认后仅删除服务器明确拒绝的本机副本及其依赖，不删除任何已确认记录。失败保留提示。 */
  function discard() {
    if (!issue || !window.confirm('丢弃这次未能补交的本机操作？已保存的成绩不会改变。')) return
    try {
      for (const entry of pending.entries) if (depends(entry.op, issue.entry.op.id)) remove(entry)
      setIssue(undefined)
      void flush()
      callbacks.current.reload()
    } catch { setMessage('清理失败，请检查浏览器存储权限。') }
  }

  return { connect, resume, rate, step, replace, undo, pending, issue, message, discard, flush, clear }
}
