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
  splitPercent: number
  secondaryId: string
  mobilePane: 'primary' | 'secondary'
}

const DEFAULT_WORKSPACE: WorkspaceState = {
  tabs: [],
  closedTabs: [],
  splitOpen: false,
  splitPercent: 50,
  secondaryId: '',
  mobilePane: 'primary',
}

/** 无参数，返回本机布局。解析失败使用默认布局，限制分隔线范围以确保两栏都可操作。 */
export function loadWorkspaceState(): WorkspaceState {
  try {
    const raw = localStorage.getItem(WORKSPACE_KEY)
    if (!raw) return DEFAULT_WORKSPACE
    const parsed = JSON.parse(raw) as Partial<WorkspaceState>
    return {
      tabs: Array.isArray(parsed.tabs) ? parsed.tabs.filter((t) => t && typeof t.noteId === 'string' && t.noteId) : [],
      closedTabs: Array.isArray(parsed.closedTabs) ? parsed.closedTabs.filter((id) => typeof id === 'string' && id).slice(0, 20) : [],
      splitOpen: Boolean(parsed.splitOpen),
      splitPercent: Math.min(72, Math.max(28, Number(parsed.splitPercent) || 50)),
      secondaryId: typeof parsed.secondaryId === 'string' ? parsed.secondaryId : '',
      mobilePane: parsed.mobilePane === 'secondary' ? 'secondary' : 'primary',
    }
  } catch {
    return DEFAULT_WORKSPACE
  }
}

/** 持久化 state（WorkspaceState，本机布局），无返回值。存储空间不足时当前窗口仍保留内存状态。 */
export function saveWorkspaceState(state: WorkspaceState): void {
  try {
    localStorage.setItem(WORKSPACE_KEY, JSON.stringify(state))
  } catch {
    // 布局仅在本机保存，写入失败不干扰正文。
  }
}

/** 在 state（工作区）打开 noteId（字符串），opts 指定是否保留标签。返回新布局，空 ID 时保持原状。 */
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

/** 切换 state（工作区）中 noteId（字符串）的固定状态，返回新布局。目标缺失时保留所有原标签。 */
export function pinTabInWorkspace(state: WorkspaceState, noteId: string): WorkspaceState {
  return {
    ...state,
    tabs: state.tabs.map((t) => (t.noteId === noteId ? { ...t, pinned: !t.pinned, preview: false } : t)),
  }
}

/** 关闭 state（工作区）的 noteId（字符串），返回新布局与相邻页标识。无目标时回退标识为空。 */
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

/** 按最近关闭顺序从 state（工作区）恢复标签，返回布局与页面标识。记录为空时保持原状。 */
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

/** 在 state（WorkspaceState）中把 from（标签 ID）拖到 to（目标标签 ID）处。返回新状态，失效拖动不改动原序列。 */
export function reorderWorkspace(state: WorkspaceState, from: string, to: string):WorkspaceState {
  const old = state.tabs.findIndex(item => item.noteId === from)
  const target = state.tabs.findIndex(item => item.noteId === to)
  if (old === -1 || target === -1 || old === target) return state
  const tabs = [...state.tabs]
  tabs.splice(target,0,...tabs.splice(old,1))
  return {...state,tabs}
}

/** 根据 id（目标标签）和 right（仅关闭右侧）批量关闭 state 中未固定的页面，返回含可重开记录的新状态。目标不存在时忽略。 */
export function closeAdjacentTabs(state: WorkspaceState, id:string, right:boolean):WorkspaceState {
  const index = state.tabs.findIndex(item => item.noteId === id)
  if(index<0) return state
  return state.tabs.reduce((next,item,i) => (item.pinned || i===index || (right && i<index)) ? next : closeTabInWorkspace(next,item.noteId).next,state)
}
