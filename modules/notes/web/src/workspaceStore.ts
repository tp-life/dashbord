/**
 * 本机笔记工作区状态（标签页、临时/固定页、双栏对照、最近关闭页恢复），仅留本机不同步。
 * - 单击打开复用临时页，双击、固定或开始编辑转为固定页；
 * - 同篇在左右两栏同时打开时，右栏自动降级为只读镜像，保证同一工作区每篇至多一个可写实例。
 */

const WORKSPACE_KEY = 'dashbord_notes_v2_workspace'

export interface WorkspaceTab {
  noteId: string
  pinned: boolean
  preview: boolean
}

export interface WorkspaceState {
  tabs: WorkspaceTab[]
  closedTabs: string[]
  splitOpen: boolean
  secondaryId: string
  mobilePane: 'primary' | 'secondary'
}

const DEFAULT_WORKSPACE: WorkspaceState = {
  tabs: [],
  closedTabs: [],
  splitOpen: false,
  secondaryId: '',
  mobilePane: 'primary',
}

export function loadWorkspaceState(): WorkspaceState {
  try {
    const raw = localStorage.getItem(WORKSPACE_KEY)
    if (!raw) return DEFAULT_WORKSPACE
    const parsed = JSON.parse(raw) as Partial<WorkspaceState>
    return {
      tabs: Array.isArray(parsed.tabs) ? parsed.tabs.filter((t) => t && typeof t.noteId === 'string' && t.noteId) : [],
      closedTabs: Array.isArray(parsed.closedTabs) ? parsed.closedTabs.filter((id) => typeof id === 'string' && id).slice(0, 20) : [],
      splitOpen: Boolean(parsed.splitOpen),
      secondaryId: typeof parsed.secondaryId === 'string' ? parsed.secondaryId : '',
      mobilePane: parsed.mobilePane === 'secondary' ? 'secondary' : 'primary',
    }
  } catch {
    return DEFAULT_WORKSPACE
  }
}

export function saveWorkspaceState(state: WorkspaceState): void {
  try {
    localStorage.setItem(WORKSPACE_KEY, JSON.stringify(state))
  } catch {
    // ignore storage quota errors
  }
}

export function openTabInWorkspace(state: WorkspaceState, noteId: string, opts?: { permanent?: boolean }): WorkspaceState {
  if (!noteId) return state
  const existing = state.tabs.find((t) => t.noteId === noteId)
  if (existing) {
    if (opts?.permanent && existing.preview) {
      return {
        ...state,
        tabs: state.tabs.map((t) => (t.noteId === noteId ? { ...t, preview: false } : t)),
      }
    }
    return state
  }
  const preview = !opts?.permanent
  let nextTabs = [...state.tabs]
  if (preview) {
    const previewIdx = nextTabs.findIndex((t) => t.preview && !t.pinned)
    if (previewIdx >= 0) {
      nextTabs[previewIdx] = { noteId, pinned: false, preview: true }
    } else {
      nextTabs.push({ noteId, pinned: false, preview: true })
    }
  } else {
    nextTabs.push({ noteId, pinned: false, preview: false })
  }
  if (nextTabs.length > 16) {
    const dropIdx = nextTabs.findIndex((t) => !t.pinned && t.noteId !== noteId)
    if (dropIdx >= 0) nextTabs.splice(dropIdx, 1)
  }
  return { ...state, tabs: nextTabs }
}

export function pinTabInWorkspace(state: WorkspaceState, noteId: string): WorkspaceState {
  return {
    ...state,
    tabs: state.tabs.map((t) => (t.noteId === noteId ? { ...t, pinned: !t.pinned, preview: false } : t)),
  }
}

export function closeTabInWorkspace(state: WorkspaceState, noteId: string): { next: WorkspaceState; fallbackId: string } {
  const idx = state.tabs.findIndex((t) => t.noteId === noteId)
  if (idx < 0) return { next: state, fallbackId: '' }
  const nextTabs = state.tabs.filter((t) => t.noteId !== noteId)
  const closedTabs = [noteId, ...state.closedTabs.filter((id) => id !== noteId)].slice(0, 20)
  const fallback = nextTabs[Math.min(idx, nextTabs.length - 1)]?.noteId || ''
  return {
    next: { ...state, tabs: nextTabs, closedTabs },
    fallbackId: fallback,
  }
}

export function reopenClosedTabInWorkspace(state: WorkspaceState): { next: WorkspaceState; noteId: string } {
  if (!state.closedTabs.length) return { next: state, noteId: '' }
  const [noteId, ...rest] = state.closedTabs
  const next = openTabInWorkspace({ ...state, closedTabs: rest }, noteId, { permanent: true })
  return { next, noteId }
}

/** 计算 Markdown 正文的字数（中文按字、英文按词）与预计阅读分钟数（按 350 字/分钟估算）。 */
export function computeWordStats(markdown: string): { words: number; minutes: number } {
  const clean = markdown
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/[#>*_`[\]()!-]/g, ' ')
    .trim()
  if (!clean) return { words: 0, minutes: 0 }
  const cjk = (clean.match(/[\u4e00-\u9fff\u3400-\u4dbf]/g) || []).length
  const latin = (clean.replace(/[\u4e00-\u9fff\u3400-\u4dbf]/g, ' ').match(/[A-Za-z0-9]+/g) || []).length
  const words = cjk + latin
  const minutes = words === 0 ? 0 : Math.max(1, Math.ceil(words / 350))
  return { words, minutes }
}
