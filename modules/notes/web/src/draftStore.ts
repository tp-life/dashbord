import type { NotePatch } from './api'

/**
 * 本机持久草稿存储：
 * - 普通（未加锁）笔记每次编辑立即持久化到 localStorage，断网切页或重启后自动恢复。
 * - 受保护（加锁）笔记绝不明文降级写入 localStorage，仅在内存中受锁会话保护，失锁时立即清理。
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
  reason?: 'locked_memory_only' | 'storage_unavailable'
}

export function saveNoteDraft(
  draft: PersistedNoteDraft,
  opts: { locked?: boolean },
): DraftPersistResult {
  if (opts.locked) {
    // 受保护笔记禁止明文降级落盘，确保清除可能残留的旧明文草稿。
    clearNoteDraft(draft.noteId)
    return { persisted: false, reason: 'locked_memory_only' }
  }
  try {
    localStorage.setItem(NOTE_DRAFT_PREFIX + draft.noteId, JSON.stringify(draft))
    return { persisted: true }
  } catch {
    return { persisted: false, reason: 'storage_unavailable' }
  }
}

export function loadNoteDraft(noteId: string): PersistedNoteDraft | null {
  try {
    const raw = localStorage.getItem(NOTE_DRAFT_PREFIX + noteId)
    if (!raw) return null
    const parsed = JSON.parse(raw) as PersistedNoteDraft
    if (!parsed || parsed.noteId !== noteId || !parsed.patch || typeof parsed.seq !== 'number') {
      return null
    }
    return parsed
  } catch {
    return null
  }
}

export function clearNoteDraft(noteId: string): void {
  try {
    localStorage.removeItem(NOTE_DRAFT_PREFIX + noteId)
  } catch {
    // ignore storage errors
  }
}

export function countPendingNoteDrafts(): number {
  try {
    let n = 0
    for (let i = 0; i < localStorage.length; i++) {
      const k = localStorage.key(i)
      if (k && k.startsWith(NOTE_DRAFT_PREFIX)) n++
    }
    return n
  } catch {
    return 0
  }
}

export function saveQuickNoteDraft(text: string): boolean {
  try {
    if (!text) {
      localStorage.removeItem(QUICK_DRAFT_KEY)
    } else {
      localStorage.setItem(QUICK_DRAFT_KEY, text)
    }
    return true
  } catch {
    return false
  }
}

export function loadQuickNoteDraft(): string {
  try {
    return localStorage.getItem(QUICK_DRAFT_KEY) || ''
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
