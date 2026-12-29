import type { NotePatch } from './api'
import { offlineScope } from './offlineIdentity'
import { readDraftData, removeDraftData, writeDraftData } from './draftCapacity'
import { clearProtectedDraft, sealDraft, protectedKey } from './protectedDraft'

/**
 * 本机持久草稿存储：
 * - 普通（未加锁）笔记小稿立即写入 localStorage，大稿使用 IndexedDB，断网切页或重启后自动恢复。
 * - 受保护（加锁）笔记绝不明文降级写入 localStorage，使用独立子密钥认证加密，仅在解锁后恢复。
 * - 快速笔记草稿同样持久化，并在提交确认时按快照校验，绝不清空用户后续新输入。
 */

const NOTE_DRAFT_PREFIX = 'dashbord_notes_v2_draft:'
const QUICK_DRAFT_KEY = 'dashbord_notes_v2_quick_draft'

export interface PersistedNoteDraft {
  noteId: string
  seq: number
  patch: NotePatch
  baseUpdatedAt?: string
  baseContent?: string
  updatedAt: number
}

export interface DraftPersistResult {
  persisted: boolean
  completion?: Promise<boolean>
  reason?: 'locked_memory_only' | 'storage_unavailable'
}

/** 以 key（string，原始键名）拼接已认证工作区，返回专属 string。未确认身份时返回空串。 */
function scoped(key: string): string {
  const scope = offlineScope()
  return scope ? key + ':' + scope + ':' : ''
}

/** 按 noteId（string，笔记标识）清理明文草稿，无返回值。浏览器禁止存储时保留会话内数据。 */
export function clearPlainDraft(noteId: string): void {
  try {
    const prefix = scoped(NOTE_DRAFT_PREFIX)
    if (prefix) removeDraftData(prefix + noteId)
    localStorage.removeItem(NOTE_DRAFT_PREFIX + noteId)
  } catch { /* 受限环境无法落盘。 */ }
}

/** 按 opts（锁状态和可选会话密钥）保存 draft（PersistedNoteDraft），返回持久化状态和加密任务，存储失败退回内存。 */
export function saveNoteDraft(
  draft: PersistedNoteDraft,
  opts: { locked?: boolean; key?: CryptoKey },
): DraftPersistResult {
  if (opts.locked) {
    // 受保护笔记禁止明文降级落盘，确保清除可能残留的旧明文草稿。
    clearPlainDraft(draft.noteId)
    if (opts.key) return { persisted: false, completion: sealDraft(draft, opts.key) }
    return { persisted: false, reason: 'locked_memory_only' }
  }
  try {
    const prefix = scoped(NOTE_DRAFT_PREFIX)
    if (!prefix) return { persisted: false, reason: 'storage_unavailable' }
    const result = writeDraftData(prefix + draft.noteId, JSON.stringify(draft))
    return typeof result === 'boolean' ? {persisted: result} : {persisted: false, completion: result}
  } catch {
    return { persisted: false, reason: 'storage_unavailable' }
  }
}

/** 读取 noteId（string，已确认普通页面）的草稿，返回有效补丁或 null，大稿读取失败交给界面提示。 */
export async function loadNoteDraft(noteId: string): Promise<PersistedNoteDraft | null> {
  const prefix = scoped(NOTE_DRAFT_PREFIX)
  if (!prefix) return null
  const current = await readDraftData(prefix + noteId)
  if (prefix !== scoped(NOTE_DRAFT_PREFIX)) return null
  try {
    const raw = current ?? localStorage.getItem(NOTE_DRAFT_PREFIX + noteId)
    if (!raw) return null
    const parsed = JSON.parse(raw) as PersistedNoteDraft
    if (!parsed || parsed.noteId !== noteId || !parsed.patch || typeof parsed.seq !== 'number') {
      return null
    }
    // 仅迁移原版本没有工作区前缀且与已打开页面标识一致的草稿。
    if (localStorage.getItem(NOTE_DRAFT_PREFIX + noteId) === raw && saveNoteDraft(parsed, {}).persisted) localStorage.removeItem(NOTE_DRAFT_PREFIX + noteId)
    return parsed
  } catch {
    return null
  }
}

/** 在保存确认后删除 noteId（string，原笔记标识）的明文与密文。无返回值，浏览器存储异常忽略。 */
export function clearNoteDraft(noteId: string): void {
  clearPlainDraft(noteId)
  try { clearProtectedDraft(noteId) } catch { /* 访问被拒时避免影响正常保存。 */ }
}

/** 无参数，返回当前工作区待确认草稿数（number），无法读取时为零。 */
export function countPendingNoteDrafts(): number {
  try {
    const prefix = scoped(NOTE_DRAFT_PREFIX)
    if (!prefix) return 0
    let n = 0
    for (let i = 0; i < localStorage.length; i++) {
      const k = localStorage.key(i)
      if (k && (k.startsWith(prefix) || k.startsWith(protectedKey('')))) n++
    }
    return n
  } catch {
    return 0
  }
}

/** 保存 text（string，快速笔记内容），返回是否写入成功。异常及身份未就绪时返回 false。 */
export function saveQuickNoteDraft(text: string): boolean {
  try {
    const key = scoped(QUICK_DRAFT_KEY)
    if (!key) return false
    if (!text) {
      localStorage.removeItem(key)
    } else {
      localStorage.setItem(key, text)
    }
    return true
  } catch {
    return false
  }
}

/** 无参数，返回当前工作区的快速笔记草稿（string）。读取失败返回空串。 */
export function loadQuickNoteDraft(): string {
  try {
    const key = scoped(QUICK_DRAFT_KEY)
    if (!key) return ''
    const text = localStorage.getItem(key) ?? localStorage.getItem(QUICK_DRAFT_KEY) ?? ''
    if (text && localStorage.getItem(QUICK_DRAFT_KEY) === text && saveQuickNoteDraft(text)) localStorage.removeItem(QUICK_DRAFT_KEY)
    return text
  } catch {
    return ''
  }
}

/**
 * 计算快速笔记提交快照 A 成功确认后应保留的输入框文本：
 * - 若当前文本等于已提交快照 A，则清空；
 * - 若用户在 A 之后继续追加了文本 B（以 A 开头），则只移除已提交的 A，保留 B；
 * - 若用户已把输入框完全改写为无关的新内容 B，则完整保留 B，绝不清空。
 */
export function reconcileQuickNoteAfterSubmit(currentText: string, submittedText: string): string {
  if (currentText === submittedText) return ''
  if (submittedText && currentText.startsWith(submittedText)) {
    return currentText.slice(submittedText.length).replace(/^\n+/, '')
  }
  return currentText
}

/** 判断错误是否属于网络断开或服务端临时不可达，用于将状态展示为“已暂存本机，等待联网”。 */
export function isLikelyNetworkError(err: unknown): boolean {
  if (typeof navigator !== 'undefined' && navigator.onLine === false) return true
  const e = err as { status?: number; name?: string; message?: string } | null
  if (!e) return false
  if (typeof e.status === 'number') {
    return e.status === 0 || e.status === 502 || e.status === 503 || e.status === 504
  }
  const msg = String(e.message || '').toLowerCase()
  return e.name === 'TypeError' || msg.includes('failed to fetch') || msg.includes('network') || msg.includes('offline')
}
