// 整轨检查点属于本机临时运行数据。仅在用户选择后分片加密保存，不参加学习同步、快照或整机备份。
// 原件、输入字幕、路由许可和密钥均不落盘。最后一次写入一小时后失效，下一次访问时回收过期密文。
import { seal, unseal } from './localCopy'
import { reviewedTrack, type SpeechLine } from './speechAudio'
import type { Cue, Interval } from './mediaTimeline'

type Summary = { material: string; language: string; purpose: string }
type Header = Summary & { done: number; total: number; model: string; ticket?: string }
type RecordHead = { rev: string; expires: number; data: string }
export type Checkpoint = { id: string; rev?: string; expires?: number }
const lifetime = 3600000

/** canCheckpoint 无参数，返回浏览器能否访问本机存储。隐私模式可能在读取属性时直接抛错，此时仍支持当前标签处理。 */
export function canCheckpoint() {
  try {
    return !!window.indexedDB && !!crypto.subtle
  } catch {
    return false
  }
}

/** checkpointID 接收任务身份串 name，返回不可读的本机存储键。摘要不可用时拒绝启用续作，不退回明文。 */
export async function checkpointID(name: string): Promise<Checkpoint> {
  const bytes = await crypto.subtle.digest('SHA-256', new TextEncoder().encode('practice-track-v1/' + name))
  return { id: Array.from(new Uint8Array(bytes), (n) => n.toString(16).padStart(2, '0')).join('') }
}

/** chunks 接收固定长度的任务键 id，返回该任务全部分片的键范围，便于原子清理。无外部错误。 */
function chunks(id: string) {
  return IDBKeyRange.bound([id, 0], [id, 2000])
}

/** access 接收数据库操作 fn，在独立短事务内同时访问目录及分片，返回完成信号。打开失败、取消或空间不足向调用方报告。
 * 密文在事务外准备，避免异步加密导致浏览器提前提交。跨页清理与追加共用一个写锁，目录不能领先于已保存分片。
 */
async function access(fn: (heads: IDBObjectStore, pieces: IDBObjectStore) => void) {
  const db = await new Promise<IDBDatabase>((resolve, reject) => {
    const req = indexedDB.open('practice-media-checkpoints', 1)
    req.onupgradeneeded = () => {
      req.result.createObjectStore('heads').createIndex('expires', 'expires')
      req.result.createObjectStore('pieces')
    }
    req.onsuccess = () => resolve(req.result)
    req.onerror = () => reject(req.error)
  })
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(['heads', 'pieces'], 'readwrite')
      tx.oncomplete = () => resolve()
      tx.onabort = () => reject(tx.error ?? new Error('其他页面已更新续作进度，请刷新后核对。'))
      const heads = tx.objectStore('heads'),
        pieces = tx.objectStore('pieces')
      // 只遍历到期索引。回收与本次读写串行，避免删除另一个标签刚刚续期的任务。
      const expired = heads.index('expires').openKeyCursor(IDBKeyRange.upperBound(Date.now()))
      expired.onsuccess = () => {
        const cursor = expired.result
        if (!cursor) {
          fn(heads, pieces)
          return
        }
        heads.delete(cursor.primaryKey)
        pieces.delete(chunks(String(cursor.primaryKey)))
        cursor.continue()
      }
    })
  } finally {
    db.close()
  }
}

/** change 接收槽位 slot、可选新目录 next 与新分片密文 part，返回事务完成信号。版本不符拒绝覆盖或移除其他标签的进度。 */
async function change(slot: Checkpoint, next?: RecordHead, part?: { index: number; data: string }) {
  const { id, rev } = slot
  await access((heads, pieces) => {
    const current = heads.get(id)
    current.onsuccess = () => {
      if (!next && !current.result) return
      if (current.result?.rev !== rev) {
        heads.transaction.abort()
        return
      }
      if (!next) {
        heads.delete(id)
        pieces.delete(chunks(id))
        return
      }
      if (part) pieces.add(part.data, [id, part.index])
      heads.put(next, id)
    }
  })
  slot.rev = next?.rev
  slot.expires = next?.expires
}

/** verifyCheckpoint 接收上次核验的槽位 slot，返回版本复核任务。获得工作区互斥锁后再检查一次，防止其他标签已完成或取消的任务被旧页面重发。 */
export async function verifyCheckpoint(slot: Checkpoint) {
  await access((heads) => {
    const current = heads.get(slot.id)
    current.onsuccess = () => {
      if (current.result?.rev !== slot.rev) heads.transaction.abort()
    }
  })
}

/** discardCheckpoint 接收已核对的槽位 slot，返回删除完成信号。即使原文件不在，也能按已读版本丢弃受损密文。 */
export async function discardCheckpoint(slot: Checkpoint) {
  if (slot.rev) await change(slot)
}

/** saveCheckpoint 接收槽位、设备密钥、最小进度和可选的本片结果，返回写入完成信号。提交前先持久化操作号，失败不得发送模型请求。 */
export async function saveCheckpoint(slot: Checkpoint, key: CryptoKey, head: Header, lines?: SpeechLine[]) {
  const rev = crypto.randomUUID()
  const expires = Date.now() + lifetime
  const data = await seal(key, JSON.stringify([slot.id, rev, expires]), head)
  const index = head.done - 1
  const part = lines && { index, data: await seal(key, slot.id + '/' + index, lines) }
  await change(slot, { rev, expires, data }, part)
}

/** listCheckpoints 接收已验证工作区密钥 key，异步返回可解锁的最小目录。只读加密头，不展开任何字幕。
 * 其他工作区或已损坏的密文均不展示，不通过失败次数透露其他身份。数据库不可用时交由页面处理。
 */
export async function listCheckpoints(key: CryptoKey) {
  const records: { id: string; head: RecordHead }[] = []
  await access((heads) => {
    const req = heads.openCursor()
    req.onsuccess = () => {
      const row = req.result
      if (!row) return
      records.push({ id: String(row.key), head: row.value })
      row.continue()
    }
  })
  const items: (Summary & { slot: Checkpoint; expires: number; done: number; total: number; pending: boolean })[] = []
  for (const {
    id,
    head: { rev, expires, data },
  } of records) {
    try {
      const h = await unseal<Header>(key, JSON.stringify([id, rev, expires]), data)
      if (expires > Date.now())
        items.push({
          slot: { id, rev },
          expires,
          material: h.material,
          language: h.language,
          purpose: h.purpose,
          done: h.done,
          total: h.total,
          pending: !!h.ticket,
        })
    } catch {
      /* 当前身份无权读取或密文已损坏，留给原资料页单独核对。 */
    }
  }
  return items
}

/** readCheckpoint 接收当前槽位、设备密钥、按同一版本切出的分片以及翻译标志，返回已验证的进度和草稿，缺失时返回空。
 * 拒绝过期、截断、错位或跨身份结果，不能把核对失败解释为从头再发。读取不会恢复模型许可，也不会读取媒体原件。
 */
export async function readCheckpoint(
  slot: Checkpoint,
  key: CryptoKey,
  parts: (Interval & { cues: Cue[] })[],
  translation: boolean,
) {
  const data: { head?: RecordHead; lines?: string[] } = {}
  await access((heads, pieces) => {
    const record = heads.get(slot.id),
      rows = pieces.getAll(chunks(slot.id))
    record.onsuccess = () => {
      data.head = record.result
    }
    rows.onsuccess = () => {
      data.lines = rows.result
    }
  })
  if (!data.head) return
  const { rev, expires } = data.head
  slot.rev = rev
  slot.expires = expires
  const head = await unseal<Header>(key, JSON.stringify([slot.id, rev, expires]), data.head.data)
  if (
    expires <= Date.now() ||
    !head.model ||
    head.total !== parts.length ||
    !data.lines ||
    head.done !== data.lines.length ||
    head.done > parts.length ||
    (head.ticket && head.done === head.total)
  )
    throw new Error('进度不一致')
  const lines: SpeechLine[] = []
  for (const [index, cipher] of data.lines.entries()) {
    const part = parts[index]
    const rows = await unseal<SpeechLine[]>(key, slot.id + '/' + index, cipher)
    if (
      !reviewedTrack(rows, part) ||
      (translation &&
        (rows.length !== part.cues.length ||
          rows.some((r, i) => r.start_ms !== part.cues[i].start_ms || r.end_ms !== part.cues[i].end_ms)))
    )
      throw new Error('分片时间不一致')
    lines.push(...rows)
  }
  return { ...head, lines, expires }
}
