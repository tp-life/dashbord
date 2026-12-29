/**
 * 本机阅读端身份、前进/后退导航栈与本机精确光标存储（均保留在本机，不同步）。
 * - client_id 区分每个浏览器配置与桌面实例，同一账号多浏览器访问同一服务端互不覆盖阅读进度。
 * - 富文本滚动位置与 Markdown 源码光标偏移分开保存。
 */

const CLIENT_ID_KEY = 'dashbord_notes_v2_client_id'
const CURSOR_PREFIX = 'dashbord_notes_v2_cursor:'

export function getReadingClientId(): string {
  try {
    let id = localStorage.getItem(CLIENT_ID_KEY)
    if (!id) {
      id =
        typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
          ? crypto.randomUUID()
          : 'client-' + Math.random().toString(36).slice(2) + '-' + Date.now().toString(36)
      localStorage.setItem(CLIENT_ID_KEY, id)
    }
    return id
  } catch {
    return 'ephemeral-client'
  }
}

export function getReadingClientLabel(): string {
  if (typeof navigator === 'undefined') return '浏览器'
  const ua = navigator.userAgent || ''
  if (/iPhone|Android.*Mobile/i.test(ua)) return '手机端'
  if (/iPad|Tablet/i.test(ua)) return '平板端'
  if (/Mac/i.test(ua)) return 'macOS 浏览器'
  if (/Win/i.test(ua)) return 'Windows 浏览器'
  return '桌面浏览器'
}

export interface LocalNotePosition {
  richScrollRatio?: number
  sourceSelectionStart?: number
  sourceSelectionEnd?: number
  sourceScrollTop?: number
  updatedAt: number
}

export function saveLocalNotePosition(noteId: string, pos: Partial<LocalNotePosition>): void {
  try {
    const prev = loadLocalNotePosition(noteId)
    localStorage.setItem(
      CURSOR_PREFIX + noteId,
      JSON.stringify({
        ...prev,
        ...pos,
        updatedAt: Date.now(),
      }),
    )
  } catch {
    // ignore storage quota errors
  }
}

export function loadLocalNotePosition(noteId: string): LocalNotePosition | null {
  try {
    const raw = localStorage.getItem(CURSOR_PREFIX + noteId)
    if (!raw) return null
    return JSON.parse(raw) as LocalNotePosition
  } catch {
    return null
  }
}

/** 简单的本机前进/后退导航栈。 */
class NoteNavStack {
  private stack: string[] = []
  private cursor = -1
  private navigating = false

  push(noteId: string): void {
    if (!noteId || this.navigating) return
    if (this.stack[this.cursor] === noteId) return
    this.stack = this.stack.slice(0, this.cursor + 1)
    this.stack.push(noteId)
    if (this.stack.length > 60) {
      this.stack = this.stack.slice(this.stack.length - 60)
    }
    this.cursor = this.stack.length - 1
  }

  canBack(): boolean {
    return this.cursor > 0
  }

  canForward(): boolean {
    return this.cursor >= 0 && this.cursor < this.stack.length - 1
  }

  back(): string | null {
    if (!this.canBack()) return null
    this.cursor -= 1
    this.navigating = true
    const target = this.stack[this.cursor]
    setTimeout(() => {
      this.navigating = false
    }, 0)
    return target
  }

  forward(): string | null {
    if (!this.canForward()) return null
    this.cursor += 1
    this.navigating = true
    const target = this.stack[this.cursor]
    setTimeout(() => {
      this.navigating = false
    }, 0)
    return target
  }
}

export const noteNavStack = new NoteNavStack()
