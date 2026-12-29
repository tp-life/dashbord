/**
 * 本设备未交操作与下载缓存相互独立。队列只接受笔记域内的普通页面、捕获和整理，
 * 不接受任意 URL、发布或模型调用。确认提交后由原服务端业务链路产生同步和备份数据。
 */
import type { CaptureItem, Note } from './api'
import { currentWorkspace, lockOfflineScope, offlineScope, verifyOfflineScope } from './offlineIdentity'
import { offlineAll, offlineGet, offlinePut, offlineTransaction } from './offlineDatabase'
import { openOperation, sealOperation, type StoredOp } from './offlinePayload'
import { cachePage, discardCachedNotes } from './offlineStore'

export const queueChanged = 'dashbord:notes:queue-changed'
export interface StagedFile {
  id: string
  file: File
  url?: string
}
export interface OfflineOp {
  opId: string
  kind: 'create_note' | 'edit_note' | 'capture_flash' | 'organize_capture'
  payload: Record<string, unknown>
  files: StagedFile[]
  createdAt: number
  sequence: number
  dependencies: string[]
  retries: number
  retryAt: number
  status: 'queued' | 'failed' | 'conflict' | 'paused'
  lastError?: string
}

interface Receipt {
  opId: string
  savedAt: number
  noteId?: string
  updatedAt?: string
}

/** 无参数，返回符合服务端格式的随机操作编号。仅使用浏览器安全随机源，不可用时抛错。 */
export function offlineID(): string {
  if (crypto.randomUUID) return crypto.randomUUID()
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 15) | 64
  bytes[8] = (bytes[8] & 63) | 128
  const hex = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')
  return [hex.slice(0,8), hex.slice(8,12), hex.slice(12,16), hex.slice(16,20), hex.slice(20)].join('-')
}

/** 按 scope 工作区读取未提交操作，返回严格按本地序号排序的数组。身份锁定时返回空，读取失败向上传递。 */
export async function listOfflineOps(scope = offlineScope()): Promise<OfflineOp[]> {
  if (!scope) return []
  const rows = await offlineAll<StoredOp>(scope,'outbox')
  const ops: OfflineOp[] = []
  for (const row of rows.sort((a,b) => a.sequence - b.sequence)) ops.push(await openOperation(scope,row))
  currentWorkspace(scope)
  return ops
}

/** 返回当前工作区最后一次落库回执的时间戳。无参数，无回执时返回零，存储异常抛错。 */
export async function lastReceipt(): Promise<number> {
  return (await offlineGet<Receipt>(offlineScope(), 'receipts', 'latest'))?.savedAt || 0
}

/**
 * 把 kind 业务动作、payload 请求字段、opId 原始操作编号及 files 本机文件一次性保存。
 * 返回本机回执，配额不足或未绑定身份时抛错。事务内读取序号和先决项，避免并发标签页覆盖队列；
 * 已确认编号不会重新入队，未确认编号的重复提交返回原操作，以免改变正在传输的正文。
 */
export async function enqueueOfflineOp(
  kind: OfflineOp['kind'], payload: Record<string, unknown>, opId = offlineID(), files: StagedFile[] = [],
): Promise<OfflineOp> {
  const scope = offlineScope()
  currentWorkspace(scope)
  if (payload.locked || payload.unlocked) throw new Error('受保护页面只支持已解锁的加密草稿')
  if (kind === 'edit_note' && (!payload.note_id || !payload.base_updated_at)) throw new Error('缺少编辑基线，请重新加载离线副本')
  const op: OfflineOp = { kind, payload, opId, files, dependencies:[], createdAt: Date.now(), sequence: 0, retries: 0, retryAt: 0, status: 'queued' }
  let existing: StoredOp | undefined
  const stored = await sealOperation(scope,op)
  await offlineTransaction(scope, ['keys','outbox','receipts'], 'readwrite', tx => {
    const box = tx.objectStore('outbox')
    const keys = tx.objectStore('keys')
    const previous = box.get(opId)
    const receipt = tx.objectStore('receipts').get(opId)
    const counter = keys.get('sequence')
    const pending = box.getAll()
    pending.onsuccess = () => {
      if (previous.result) {
        existing = previous.result
        return
      }
      if (receipt.result) return
      op.sequence = (counter.result || 0) + 1
      // 同一页按编辑链递交；整理操作需要等待对应捕获和目标页编辑，其他页面可以继续。
      const deps = (pending.result as StoredOp[]).filter(prev =>
        (kind === 'edit_note' && prev.kind === kind && prev.noteId === payload.note_id) ||
        (kind === 'organize_capture' && (prev.opId === payload.capture_id ||
          (payload.capture_id && prev.captureId === payload.capture_id) ||
          (payload.target_note_id && prev.noteId === payload.target_note_id))))
      op.dependencies = deps.sort((a,b) => a.sequence - b.sequence).map(item => item.opId)
      keys.put(op.sequence, 'sequence')
      box.add({ ...stored, sequence:op.sequence, dependencies:op.dependencies }, opId)
    }
  })
  window.dispatchEvent(new Event(queueChanged))
  return existing ? openOperation(scope,existing) : op
}

/** 仅更新 scope 内已有 op 的重试回执和附件进度。返回完成信号，原记录缺失时停止，避免复活已确认操作。 */
async function recordProgress(scope: string, op: OfflineOp): Promise<void> {
  const old = await offlineGet<StoredOp>(scope,'outbox',op.opId)
  if (!old) throw new Error('补交操作已在其他窗口处理')
  await offlinePut(scope,'outbox',op.opId,await sealOperation(scope,op,old))
}

/** 定义补交失败的 HTTP 状态与服务端规定的最早重试时刻，供重放器分类处理。 */
class ReplayError extends Error {
  /** message 为展示消息，status 为响应码，retryAt 为时间戳。返回异常对象，构造过程不抛错。 */
  constructor(message: string, readonly status: number, readonly retryAt = 0) { super(message) }
}

/**
 * 对 scope 工作区发送笔记域相对 path 请求。body 可为文件表单或 JSON 对象；key 为可选幂等编号，
 * noteId 为上传的所属页，method 默认按有无请求体选择。返回解析结果，拒绝、限流和超时抛出异常。
 */
async function request<T>(
  scope: string, path: string, body?: Record<string, unknown> | FormData, key?: string, noteId?: string, method = body ? 'POST' : 'GET',
): Promise<T> {
  const headers: Record<string, string> = { 'X-Notes-Offline': '1', 'X-Notes-Workspace': currentWorkspace(scope) }
  if (key) headers['Idempotency-Key'] = 'notes-' + key
  if (noteId) headers['X-Note-ID'] = noteId
  if (body && !(body instanceof FormData)) headers['Content-Type'] = 'application/json'
  const res = await fetch('/api/notes/' + path, {
    method, headers, cache: 'no-store', redirect: 'error', signal: AbortSignal.timeout(body instanceof FormData ? 180000 : 30000),
    body: body instanceof FormData ? body : body ? JSON.stringify(body) : undefined,
  })
  const result = await res.json().catch(() => null)
  currentWorkspace(scope)
  if (!res.ok || !result) {
    const retry = res.headers.get('Retry-After') || ''
    const retryAt = /^\d+$/.test(retry) ? Date.now() + Number(retry) * 1000 : Date.parse(retry) || 0
    throw new ReplayError(result?.error || '补交失败，HTTP ' + res.status, res.status, retryAt)
  }
  return result
}

/**
 * 依次上传 op 中仍被正文引用的附件，返回完成替换的 Markdown。scope 绑定当前工作区，
 * id 是已存在的页面编号。每个原件确认后立刻记录本地进度，任一出错保留原始占位和文件。
 */
async function replaceFiles(scope: string, op: OfflineOp, id: string): Promise<string> {
  let content = String(op.payload.content || '')
  for (const file of op.files) {
    const ref = 'notes-local:' + file.id
    if (!content.includes(ref)) continue
    if (!file.url) {
      const data = new FormData()
      data.append('file',file.file,file.file.name)
      data.append('kind','file')
      const result = await request<{ url: string }>(scope, 'files', data, file.id, id)
      if (!result.url?.startsWith('/api/notes/assets/')) throw new ReplayError('补交只允许笔记本地原件', 400)
      file.url = result.url
      await recordProgress(scope,op)
    }
    content = content.replaceAll(ref, file.url)
  }
  if (content.includes('notes-local:')) throw new ReplayError('正文含未关联的本地附件，请核对原件', 409)
  return content
}

/**
 * 将 scope 内一项 op 转为受限的真实业务请求，prev 为同页前序服务端回执。
 * 返回新回执，版本不一致显式交给用户确认。禁止将旧正文直接覆盖到加锁、删除或其他端已改动的页。
 */
async function replay(scope: string, op: OfflineOp, prev?: Receipt): Promise<Receipt> {
  const p = op.payload
  const receipt: Receipt = { opId: op.opId, savedAt: Date.now() }
  if (op.kind === 'organize_capture') {
    const id = String(p.capture_id)
    const result = await request<{capture: CaptureItem}>(scope, 'captures/' + encodeURIComponent(id) + '/organize', p, op.opId)
    if (result.capture?.status !== 'pending') {
      await offlineTransaction(scope, ['captures'], 'readwrite', tx => { tx.objectStore('captures').delete(id) })
    }
    return receipt
  }
  if (op.kind === 'capture_flash') {
    const item = await request<CaptureItem>(scope,'captures',{ ...p, capture_id: p.capture_id || op.opId },op.opId)
    if (!item.locked) await offlinePut(scope, 'captures', item.id, item)
    return { ...receipt, noteId: item.note_id }
  }
  let id = String(p.note_id || '')
  const base = prev?.updatedAt || p.base_updated_at
  if (op.kind === 'edit_note') {
    const head = await request<Note>(scope, encodeURIComponent(id))
    if (head.locked || head.deleted_at) {
      await discardCachedNotes([id],scope)
      throw new ReplayError('服务器页面已加锁或删除，请在原工作区核对', 423)
    }
  }
  const content = await replaceFiles(scope, op, id)
  const fields = { title: String(p.title || ''), content, tags: p.tags || [] }
  let saved: Note
  if (op.kind === 'create_note') {
    const result = await request<{ id: string }>(scope,'offline/create',{ ...fields, op_id: op.opId },op.opId)
    id = result.id
    saved = await request<Note>(scope,encodeURIComponent(id))
  } else {
    // 禁止将带正文的响应写入宿主通用幂等表。补交丢失回执时若内容已经相同，视为已保存。
    try {
      saved = await request<Note>(scope,encodeURIComponent(id),{ ...fields, base_updated_at: base },undefined,undefined,'PUT')
    } catch (err) {
      if (!(err instanceof ReplayError) || err.status !== 409) throw err
      const head = await request<Note>(scope,encodeURIComponent(id))
      if (head.locked || head.deleted_at || head.content !== content || head.title !== fields.title ||
          JSON.stringify(head.tags || []) !== JSON.stringify(fields.tags)) throw err
      saved = head
    }
  }
  await cachePage(scope,saved)
  return { ...receipt, noteId: id, updatedAt: saved.updated_at }
}

let retryTimer: ReturnType<typeof setTimeout> | undefined

/** 仅在 scope 未改变时调度下一次重试；at 为绝对时间戳。无返回值，失败仍留在队列交给用户处理。 */
function scheduleRetry(scope: string, at: number): void {
  clearTimeout(retryTimer)
  retryTimer = setTimeout(() => {
    if (scope === offlineScope() && navigator.onLine) void flushOfflineOps(false).catch(() => {})
  }, Math.max(100,Math.min(at - Date.now(), 2147483647)))
}

/**
 * 按本地序号处理 scope 中的队列。manual 表示用户主动重试，不能跳过服务端限流或自动覆盖冲突。
 * 返回本次成功数和剩余数，身份变更、配额故障保留未确认记录并中止。
 */
async function drain(scope: string, manual: boolean): Promise<{ succeeded: number; remaining: number }> {
  const ops = await listOfflineOps(scope)
  if (!ops.length) return { succeeded: 0, remaining: 0 }
  if (await verifyOfflineScope() !== scope) throw new Error('工作区已切换，原工作区操作仍留在本机')
  let succeeded = 0
  for (const op of ops) {
    if (op.status === 'conflict' || (!manual && op.status !== 'queued') || op.retryAt > Date.now()) continue
    const confirmed = await Promise.all(op.dependencies.map(id => offlineGet<Receipt>(scope,'receipts',id)))
    if (confirmed.some(item => !item)) continue
    const prev = confirmed.at(-1)
    try {
      const receipt = await replay(scope,op,prev)
      receipt.savedAt = Date.now()
      // 删除请求与登记回执必须在同一事务，崩溃后要么继续重放，要么可以安全提交后继操作。
      await offlineTransaction(scope, ['outbox','receipts'], 'readwrite', tx => {
        tx.objectStore('receipts').put(receipt, op.opId)
        tx.objectStore('receipts').put(receipt, 'latest')
        tx.objectStore('outbox').delete(op.opId)
      })
      succeeded++
    } catch (error) {
      currentWorkspace(scope)
      const status = error instanceof ReplayError ? error.status : 0
      op.retries++
      op.lastError = error instanceof Error ? error.message : '离线操作补交失败'
      op.status = status === 409 ? 'conflict' : [401,403,423].includes(status) ? 'paused' :
        op.retries >= 5 || (status >= 400 && status < 500 && ![408,429].includes(status)) ? 'failed' : 'queued'
      op.retryAt = Math.max(error instanceof ReplayError ? error.retryAt : 0,
        op.status === 'queued' ? Date.now() + 1000 * 2 ** op.retries : 0)
      await recordProgress(scope,op)
      if (status === 401 || status === 403) {
        lockOfflineScope()
        throw error
      }
      if (status === 429) {
        await offlinePut(scope,'keys','retryAfter',op.retryAt)
        break
      }
    }
  }
  const remaining = await listOfflineOps(scope)
  const next = remaining.filter(op => op.status === 'queued' && op.retryAt > Date.now()).map(op => op.retryAt)
  if (next.length) scheduleRetry(scope, Math.min(...next))
  window.dispatchEvent(new Event(queueChanged))
  return { succeeded, remaining: remaining.length }
}

/**
 * 补交当前身份的队列，manual 默认为主动操作。返回成功及剩余数，缺少跨标签页互斥支持时明确报错。
 * 独占锁只覆盖补交，不阻塞同时编辑和入队，进程退出后浏览器自动释放锁。
 */
export async function flushOfflineOps(manual = true): Promise<{ succeeded: number; remaining: number }> {
  const scope = offlineScope()
  currentWorkspace(scope)
  if (!navigator.locks) throw new Error('请使用 HTTPS 或 localhost 中支持多窗口互斥的浏览器补交')
  return navigator.locks.request('notes:replay:' + scope, async () => {
    const retryAt = await offlineGet<number>(scope,'keys','retryAfter')
    if (retryAt && retryAt > Date.now()) {
      scheduleRetry(scope,retryAt)
      return { succeeded: 0, remaining: (await listOfflineOps(scope)).length }
    }
    return drain(scope, manual)
  })
}

/**
 * 用户确认冲突后把 op 及后续同页编辑保存为普通副本。返回完成信号，身份变化、写入失败时保留原队列。
 * 副本使用新操作编号，绝不对原页面发起覆盖写入。
 */
export async function preserveConflict(op: OfflineOp): Promise<void> {
  if (op.kind !== 'edit_note' || op.status !== 'conflict') throw new Error('请先核对冲突条目')
  const scope = offlineScope()
  const fresh = offlineID()
  const pending = (await listOfflineOps(scope)).filter(item => item.payload.note_id === op.payload.note_id && item.kind === 'edit_note')
  const latest = pending.at(-1)
  if (!latest || !pending.some(item => item.opId === op.opId)) return
  const replacement = await sealOperation(scope, { ...latest, opId:fresh, kind:'create_note', dependencies:[], retries:0, retryAt:0,
    status:'queued', lastError:undefined, payload: { ...latest.payload, note_id:undefined, title:String(latest.payload.title || '') + '（离线副本）' } })
  await offlineTransaction(scope, ['outbox'], 'readwrite', tx => {
    const box = tx.objectStore('outbox')
    const rows = box.getAll()
    rows.onsuccess = () => {
      // 生成密文期间另一个窗口可能追加修改，不能顺带删除用户尚未确认的条目。
      const current = (rows.result as StoredOp[]).filter(item => item.noteId === op.payload.note_id && item.kind === 'edit_note')
      if (current.length !== pending.length || !current.every(row => pending.some(item => item.opId === row.opId))) {
        tx.abort()
        return
      }
      for (const item of current) box.delete(item.opId)
      box.add(replacement,fresh)
    }
  })
  window.dispatchEvent(new Event(queueChanged))
}
