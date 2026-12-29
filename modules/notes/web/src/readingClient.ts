/**
 * 本机阅读端身份、前进/后退导航栈与本机精确光标存储（均保留在本机，不同步）。
 * - client_id 区分每个浏览器配置与桌面实例，同一账号多浏览器访问同一服务端互不覆盖阅读进度。
 * - 富文本滚动位置与 Markdown 源码光标偏移分开保存。
 */

const CLIENT_ID_KEY = 'dashbord_notes_v2_client_id'
const CURSOR_PREFIX = 'dashbord_notes_v2_cursor:'

/** 无参数，返回浏览器配置独有的字符串标识。存储不可用时仍用内存标识，避免多个隐私窗口共用进度。 */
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
    return ephemeralClient
  }
}

// 站点存储不可用时，身份只在当前文档有效，刷新后不假定属于同一阅读端。
const ephemeralClient = 'temporary-' + Math.random().toString(36).slice(2)

/** 无参数，返回阅读端设备分类字符串。没有浏览器环境或无法辨别时使用通用标签。 */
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
  clearEpoch?: number
  richSelectionStart?: number
  richSelectionEnd?: number
  richScrollRatio?: number
  paragraphIndex?: number
  blockFraction?: number
  anchorId?: string
  section?: number
  sectionOffset?: number
  sourceSelectionStart?: number
  sourceSelectionEnd?: number
  sourceScrollTop?: number
  updatedAt: number
}

/** 合并写入 noteId（已含工作区的字符串）和 pos（本机位置补丁），无返回值。存储受限时忽略。 */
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
    // 精确光标不影响正式笔记保存，空间不足时回退到同步进度。
  }
}

/** 由 noteId（已含工作区的字符串）返回最近本机位置，读取失败或未访问时返回 null。 */
export function loadLocalNotePosition(noteId: string): LocalNotePosition | null {
  try {
    const raw = localStorage.getItem(CURSOR_PREFIX + noteId)
    if (!raw) return null
    return JSON.parse(raw) as LocalNotePosition
  } catch {
    return null
  }
}

/** 删除 scope（string，当前工作区前缀）下的 noteId（可选字符串）或全部本机光标。无返回值，存储受限时忽略。 */
export function removeLocalPositions(scope: string, noteId?: string): void {
  if (!scope) return
  try {
    const prefix = CURSOR_PREFIX + scope + ':'
    if (noteId) localStorage.removeItem(prefix + noteId)
    else {
      for (let i = localStorage.length - 1; i >= 0; i--) {
        const key = localStorage.key(i)
        if (key?.startsWith(prefix)) localStorage.removeItem(key)
      }
    }
  } catch { /* 受限浏览器没有可恢复光标。 */ }
}

/** 简单的本机前进/后退导航栈。 */
class NoteNavStack {
  private stack: string[] = []
  private cursor = -1
  private navigating = false

  /** 记录 noteId（字符串标识），无返回值。前进后退导致的重新渲染和相邻重复打开不会截断历史。 */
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

  /** 无参数，返回是否存在上一页，无异常。 */
  canBack(): boolean {
    return this.cursor > 0
  }

  /** 无参数，返回是否存在下一页，无异常。 */
  canForward(): boolean {
    return this.cursor >= 0 && this.cursor < this.stack.length - 1
  }

  /** 无参数，回退并返回页面标识，已到起点时返回 null。 */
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

  /** 无参数，前进并返回页面标识，已到终点时返回 null。 */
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
// 导航历史不出浏览器，不同窗格必须各自维护游标和前进分支。
export const compareNavStack = new NoteNavStack()
