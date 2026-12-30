/** 资料阅读的设备队列。只有当前工作区确认过的行号才进入资料历史。页面关闭、临时故障和版本冲突不会移除待交操作。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from './runtime'
import { commitReading, readLocal, readingPrefix, sameEdition, type LocalReading, type Reading } from './readingCopy'
import type { Item } from './materials'
import type { StudyIdentity } from './studyWorkspace'
import { errText } from './shared'

type Access = { items?: Item[]; owner?: StudyIdentity; lock: () => void; authorized?: () => boolean; changed?: () => void }
type Library = Awaited<ReturnType<typeof readLocal>>
const empty: Library = { files: [], broken: 0 }

/** useReading 接收已解锁身份、撤销回调、可选目录、联网许可及刷新通知，返回本机阅读列表和保存操作。
 * 每次申请回执只传当前第一条停点。写入后重新读取同一身份，其他资料不因这一份资料需要核对而停止补交。
 */
export function useReading({ owner, lock, authorized, changed, items }: Access) {
  const [library, setLibrary] = useState<Library>(empty)
  const [message, report] = useState('')
  const [sending, setSending] = useState(false)
  const active = useRef<StudyIdentity | undefined>(undefined)
  const callbacks = useRef({ lock, authorized, changed })
  callbacks.current = { lock, authorized, changed }
  const busy = useRef(false)
  const again = useRef(false)
  const timer = useRef(0)
  const retries = useRef(0)

  /** drain 无参数，串行重放可交停点并刷新目录。超时、限流和服务异常至多退避三次，回执丢失继续复用同一操作号。 */
  const drain = useCallback(async function flush() {
    const identity = active.current
    if (!identity) return
    if (busy.current) { again.current = true; return }
    busy.current = true
    window.clearTimeout(timer.current)
    /** current 无参数，返回此轮读取的密钥是否仍在使用。过期时禁止写入或显示旧数据。 */
    const current = () => active.current === identity
    try {
      const snapshot = await readLocal(identity)
      if (!current()) return
      setLibrary(snapshot)
      report('')
      let updated = false
      let transient = false
      for (const file of snapshot.files) {
        const { book, name, cipher } = file
        const mark = book.pending[0]
        if (!mark || book.rejected) continue
        if (!current() || !navigator.onLine || callbacks.current.authorized?.() === false) break
        if (localStorage.getItem(name) !== cipher) { again.current = true; continue }
        setSending(true)
        let next: Reading
        try {
          // 不展开副本或其元数据。目录、标题、选段、路径和其他行号均不属于本次传输。
          const ack = await api<{ id: string }>('/api/practice/materials/reading', {
            method: 'POST', timeoutMs: 12000, headers: { 'X-Practice-Scope': identity.scope },
            body: JSON.stringify({ id: mark.id, material: book.material, parents: book.parents, line: mark.line }),
          })
          if (!current()) return
          if (ack.id !== mark.id) throw new Error('阅读位置回执不匹配')
          next = { ...book, parents: [mark.id], confirmed: mark.line, prior: undefined, pending: book.pending.slice(1) }
          updated = true
        } catch (error) {
          if (!current()) return
          const status = (error as {status?: number}).status
          if (status === 401 || status === 403) { callbacks.current.lock(); return }
          if (!status || status === 408 || status === 429 || status >= 500) { transient = true; break }
          // 并发更新可能没有对应的推送连接。拒绝后主动刷新目录，供用户对照最新位置，不能在旧快照上重新确认。
          updated = true
          next = { ...book, rejected: errText(error, '阅读位置未被接受，请核对资料版本。') }
        }
        // 后继停点可能在请求途中追加，另一标签也可能已确认同一编号。遇到竞态重读后同号复核，禁止用旧列表覆盖新输入。
        try { await commitReading(identity, file, next, current) }
        catch (error) {
          if (!current()) return
          if (localStorage.getItem(name) === cipher) throw error
        }
        again.current = true
      }
      if (current() && updated) callbacks.current.changed?.()
      if (current() && transient && !again.current) {
        if (retries.current < 3) timer.current = window.setTimeout(flush, 1500 * 2 ** retries.current++)
        else report('网络仍不可用，阅读位置已留在本机，请稍后重试。')
      } else if (!transient) retries.current = 0
    } catch (error) {
      if (current()) report(errText(error, '读取失败，请核对浏览器权限。'))
    } finally {
      busy.current = false
      setSending(false)
      if (again.current) { again.current = false; void flush() }
    }
  }, [])

  /** refresh 无参数，用户重试或恢复连接时重置退避并唤醒队列，无返回值。 */
  const refresh = useCallback(() => { retries.current = 0; void drain() }, [drain])
  useEffect(() => {
    active.current = owner
    setLibrary(empty); report('')
    if (!owner) return
    refresh()
    /** storage 接收其他标签的存储事件，清理或相同工作区变化时重读，忽略无关应用。 */
    function storage(e: StorageEvent) {
      if (!e.key || owner && e.key.startsWith(readingPrefix(owner))) refresh()
    }
    window.addEventListener('storage', storage)
    window.addEventListener('online', refresh)
    return () => {
      active.current = undefined
      window.clearTimeout(timer.current)
      window.removeEventListener('storage', storage)
      window.removeEventListener('online', refresh)
    }
  }, [owner, refresh])

  useEffect(() => {
    if (!owner || !items || !library.files.length) return
    let stale = false
    // 核对过换版、删除或冲突后，独立页下次断网也不能再展示旧选段。只标记已包含原父版本的目录，
    // 避免较慢的旧标签把刚下载的新版误判为失效。清理和重选始终由本人决定，不能删除尚未上传的停点。
    const byID = new Map(items.map(i => [i.material,i]))
    for (const file of library.files) {
      const book = file.book
      const item = byID.get(book.material)
      if (!book.range || book.suspended || !item) continue
      const known = new Set(item.history.map(revision => revision.id))
      if (!book.parents.every(id => known.has(id)) || book.linkHeads?.some(id => !known.has(id))) continue
      // 多个目标共享同一份选段。在线新增或解除关联后，断网索引须跟随目录，未交停点的父版本保持不变。
      const same = sameEdition(book, item)
      const goals = same ? [...new Set(item.value.links.map(link => link.goal))] : book.goals
      if (same && goals.length === book.goals.length && goals.every((id,index) => id === book.goals[index])) continue
      const next = same ? { ...book, goals, linkHeads: item.heads } : { ...book, suspended: true }
      void commitReading(owner, file, next, () => !stale && active.current === owner)
        .then(() => { if (!stale) void drain() })
        .catch(() => { if (!stale) report('旧选段状态已变化，请重新核对。') })
    }
    return () => { stale = true }
  }, [owner, items, library.files, drain])

  /** save 接收原密文、下一版与可选容量上限，异步等待加密落盘，写入失败交给原表单提示。 */
  async function save(old: LocalReading | undefined, book: Reading, limit?: number) {
    if (!owner || active.current !== owner) throw new Error('请核对本机解锁身份。')
    await commitReading(owner, old, book, () => active.current === owner, limit)
    refresh()
  }
  // 无目录的离线页不能发布题目。只暴露工作区标识与撤权操作，不向出题表单传递解密密钥。
  const publication = owner && active.current === owner && items && authorized?.() !== false ? { scope: owner.scope, lock } : undefined
  return { ...(active.current === owner ? library : empty), message, sending, drain, refresh, save, publication }
}

export type ReadingLibrary = ReturnType<typeof useReading>
