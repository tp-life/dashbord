import { copyAnchorID } from './anchorNode'
import { IS_MAC, MOD_LABEL } from './runtime'
import { Extension, InputRule, type Editor } from '@tiptap/core'
import { TextSelection } from '@tiptap/pm/state'

/*
 * Fast-writing keyboard shortcuts, block manipulation commands, Chinese-friendly Markdown input
 * rules, Markdown source-mode helpers, and the shortcut cheatsheet catalogue.
 */

export { MOD_LABEL }
export const ALT_LABEL = IS_MAC ? '⌥' : 'Alt'

const URL_RE = /^https?:\/\/[^\s<>"']+$/i

export function isSingleUrl(text: string): boolean {
  return URL_RE.test(text.trim())
}

/**
 * Resolves the movable item around the selection:
 * - if inside a list item (`listItem` or `taskItem`) with siblings in the same list, moves that item;
 * - otherwise moves the top-level block in the document.
 */
function findMovableTarget(editor: Editor): { depth: number; index: number; parent: any; pos: number; node: any } | null {
  const { $from } = editor.state.selection
  for (let d = $from.depth; d >= 1; d--) {
    const node = $from.node(d)
    if (node.type.name === 'listItem' || node.type.name === 'taskItem') {
      return {
        depth: d,
        index: $from.index(d - 1),
        parent: $from.node(d - 1),
        pos: $from.before(d),
        node,
      }
    }
  }
  if ($from.depth >= 1) {
    return {
      depth: 1,
      index: $from.index(0),
      parent: editor.state.doc,
      pos: $from.before(1),
      node: $from.node(1),
    }
  }
  return null
}

/** Moves the current block (or list item) up (-1) or down (+1), preserving the caret offset. */
export function moveCurrentBlock(editor: Editor, dir: -1 | 1): boolean {
  const target = findMovableTarget(editor)
  if (!target) return false
  const { index, parent, pos, node } = target
  const swapIdx = index + dir
  if (swapIdx < 0 || swapIdx >= parent.childCount) return false

  const { state, view } = editor
  const relOffset = state.selection.from - pos
  const sibling = parent.child(swapIdx)
  const tr = state.tr

  if (dir === -1) {
    const siblingPos = pos - sibling.nodeSize
    tr.delete(pos, pos + node.nodeSize)
    tr.insert(siblingPos, node)
    const nextPos = Math.min(siblingPos + relOffset, tr.doc.content.size)
    tr.setSelection(TextSelection.near(tr.doc.resolve(nextPos)))
  } else {
    const siblingEnd = pos + node.nodeSize + sibling.nodeSize
    tr.insert(siblingEnd, node)
    tr.delete(pos, pos + node.nodeSize)
    const movedStart = pos + sibling.nodeSize
    const nextPos = Math.min(movedStart + relOffset, tr.doc.content.size)
    tr.setSelection(TextSelection.near(tr.doc.resolve(nextPos)))
  }

  view.dispatch(tr.scrollIntoView())
  return true
}

/** Moves a top-level block from `fromIndex` to `toIndex` (used by drag-and-drop block handle). */
export function moveTopLevelBlock(editor: Editor, fromIndex: number, toIndex: number): boolean {
  const { doc } = editor.state
  if (fromIndex < 0 || fromIndex >= doc.childCount || toIndex < 0 || toIndex > doc.childCount) return false
  if (fromIndex === toIndex || fromIndex + 1 === toIndex) return false

  const offsets: number[] = []
  let cursor = 0
  for (let i = 0; i < doc.childCount; i++) {
    offsets.push(cursor)
    cursor += doc.child(i).nodeSize
  }
  offsets.push(cursor)

  const node = doc.child(fromIndex)
  const fromPos = offsets[fromIndex]
  const insertBeforePos = offsets[toIndex]
  const tr = editor.state.tr

  if (toIndex < fromIndex) {
    tr.delete(fromPos, fromPos + node.nodeSize)
    tr.insert(insertBeforePos, node)
    const focusPos = Math.min(insertBeforePos + 1, tr.doc.content.size)
    tr.setSelection(TextSelection.near(tr.doc.resolve(focusPos)))
  } else {
    tr.insert(insertBeforePos, node)
    tr.delete(fromPos, fromPos + node.nodeSize)
    const focusPos = Math.min(insertBeforePos - node.nodeSize + 1, tr.doc.content.size)
    tr.setSelection(TextSelection.near(tr.doc.resolve(focusPos)))
  }

  editor.view.dispatch(tr.scrollIntoView())
  return true
}

/** Duplicates the current block (or list item) directly below itself. */
export function duplicateCurrentBlock(editor: Editor): boolean {
  const target = findMovableTarget(editor)
  if (!target) return false
  const { pos, node } = target
  const insertAt = pos + node.nodeSize
  // 移动复用原节点；复制独立分配身份，避免实时引用因重复标记无法解析。
  const attrs=node.type.name==='noteAnchor'?{...node.attrs,anchor:copyAnchorID()}:node.attrs
  const copy = node.type.create(attrs, node.content, node.marks)
  const tr = editor.state.tr.insert(insertAt, copy)
  tr.setSelection(TextSelection.near(tr.doc.resolve(Math.min(insertAt + 1, tr.doc.content.size))))
  editor.view.dispatch(tr.scrollIntoView())
  return true
}

/** Deletes the current block (or list item), keeping at least one empty paragraph in the document. */
export function deleteCurrentBlock(editor: Editor): boolean {
  const target = findMovableTarget(editor)
  if (!target) return false
  const { pos, node, depth, parent } = target
  const tr = editor.state.tr
  if (depth === 1 && parent.childCount === 1) {
    const p = editor.state.schema.nodes.paragraph?.create()
    if (!p) return false
    tr.replaceWith(pos, pos + node.nodeSize, p)
    tr.setSelection(TextSelection.near(tr.doc.resolve(1)))
  } else {
    tr.delete(pos, pos + node.nodeSize)
    tr.setSelection(TextSelection.near(tr.doc.resolve(Math.min(pos, tr.doc.content.size))))
  }
  editor.view.dispatch(tr.scrollIntoView())
  return true
}

export interface NoteShortcutsOptions {
  openEvent: () => void
  openDate: () => void
  openLink: (onlyIfSelectionOrLink: boolean) => boolean
  toggleCheatsheet: () => void
}

export const NoteShortcuts = Extension.create<NoteShortcutsOptions>({
  name: 'noteShortcuts',
  priority: 950,

  addOptions() {
    return {
      openEvent: () => {},
      openDate: () => {},
      openLink: () => false,
      toggleCheatsheet: () => {},
    }
  },

  addKeyboardShortcuts() {
    return {
      'Alt-ArrowUp': () => moveCurrentBlock(this.editor, -1),
      'Alt-ArrowDown': () => moveCurrentBlock(this.editor, 1),
      'Mod-Shift-d': () => duplicateCurrentBlock(this.editor),
      'Mod-Shift-Backspace': () => deleteCurrentBlock(this.editor),
      'Mod-\\': () => this.editor.chain().focus().unsetAllMarks().run(),
      'Mod-Alt-0': () => this.editor.chain().focus().setParagraph().run(),
      'Mod-Alt-1': () => this.editor.chain().focus().toggleHeading({ level: 1 }).run(),
      'Mod-Alt-2': () => this.editor.chain().focus().toggleHeading({ level: 2 }).run(),
      'Mod-Alt-3': () => this.editor.chain().focus().toggleHeading({ level: 3 }).run(),
      'Mod-Shift-e': () => {
        this.options.openEvent()
        return true
      },
      'Alt-Shift-d': () => {
        this.options.openDate()
        return true
      },
      'Mod-k': () => this.options.openLink(true),
      'Mod-Shift-k': () => this.options.openLink(false),
      // 速查键由工作区按平台映射分发，避免重新绑定后旧键仍触发编辑器弹层。
    }
  },

  addInputRules() {
    const editor = this.editor
    return [
      // Chinese quote trigger: line-start "》 " -> blockquote
      new InputRule({
        find: /^》\s$/,
        handler: ({ range }) => {
          editor.chain().deleteRange(range).toggleBlockquote().run()
        },
      }),
      // Chinese/ASCII friendly task list: line-start "【】 " / "［］ " / "[] " -> unchecked task item
      new InputRule({
        find: /^(?:【\s*】|［\s*］|\[\s*\])\s$/,
        handler: ({ range }) => {
          editor.chain().deleteRange(range).toggleTaskList().run()
        },
      }),
      // Checked task list: line-start "【x】 " / "[x] " -> checked task item
      new InputRule({
        find: /^(?:【[xX✓✔]】|\[[xX]\])\s$/,
        handler: ({ range }) => {
          editor.chain().deleteRange(range).toggleTaskList().updateAttributes('taskItem', { checked: true }).run()
        },
      }),
      // Chinese em-dash divider: line-start "—— " or "———" -> horizontal rule
      new InputRule({
        find: /^(?:——\s|———)$/,
        handler: ({ range }) => {
          editor.chain().deleteRange(range).setHorizontalRule().run()
        },
      }),
    ]
  },
})

// ---------------------------------------------------------------- Markdown source mode helpers

function wrapSourceSelection(
  el: HTMLTextAreaElement,
  before: string,
  after: string,
  placeholder: string,
  apply: (next: string) => void,
) {
  const start = el.selectionStart
  const end = el.selectionEnd
  const val = el.value
  const selected = val.slice(start, end)

  // Toggle off if already wrapped directly around selection.
  if (selected && val.slice(start - before.length, start) === before && val.slice(end, end + after.length) === after) {
    const next = val.slice(0, start - before.length) + selected + val.slice(end + after.length)
    apply(next)
    requestAnimationFrame(() => el.setSelectionRange(start - before.length, end - before.length))
    return
  }

  const inner = selected || placeholder
  const next = val.slice(0, start) + before + inner + after + val.slice(end)
  apply(next)
  const selStart = start + before.length
  const selEnd = selStart + inner.length
  requestAnimationFrame(() => el.setSelectionRange(selStart, selEnd))
}

/** Handles basic formatting shortcuts (Tab, Cmd+B/I/E/K, Cmd+Shift+S) in Markdown source mode. */
export function handleSourceKeyDown(e: React.KeyboardEvent<HTMLTextAreaElement>, apply: (next: string) => void) {
  const el = e.currentTarget
  if (e.key === 'Tab') {
    e.preventDefault()
    const s = el.selectionStart
    const v = el.value.slice(0, s) + '  ' + el.value.slice(el.selectionEnd)
    apply(v)
    requestAnimationFrame(() => el.setSelectionRange(s + 2, s + 2))
    return
  }

  const mod = IS_MAC ? e.metaKey : e.ctrlKey
  if (!mod || e.altKey) return
  const key = e.key.toLowerCase()

  if (!e.shiftKey && key === 'b') {
    e.preventDefault()
    wrapSourceSelection(el, '**', '**', '加粗文字', apply)
  } else if (!e.shiftKey && key === 'i') {
    e.preventDefault()
    wrapSourceSelection(el, '*', '*', '斜体文字', apply)
  } else if (!e.shiftKey && key === 'e') {
    e.preventDefault()
    wrapSourceSelection(el, '`', '`', 'code', apply)
  } else if (e.shiftKey && key === 's') {
    e.preventDefault()
    wrapSourceSelection(el, '~~', '~~', '删除线文字', apply)
  } else if (!e.shiftKey && key === 'k') {
    const start = el.selectionStart
    const end = el.selectionEnd
    if (start === end) return // let global Cmd+K work when nothing is selected
    e.preventDefault()
    e.stopPropagation()
    const selected = el.value.slice(start, end)
    const next = el.value.slice(0, start) + `[${selected}](https://)` + el.value.slice(end)
    apply(next)
    const urlStart = start + selected.length + 3
    requestAnimationFrame(() => el.setSelectionRange(urlStart, urlStart + 8))
  }
}

/** Pastes a URL over selected text in Markdown source mode as `[selected](url)`. Returns true if handled. */
export function handleSourceUrlPaste(e: React.ClipboardEvent<HTMLTextAreaElement>, apply: (next: string) => void): boolean {
  const el = e.currentTarget
  if (el.selectionStart === el.selectionEnd) return false
  const text = e.clipboardData.getData('text/plain').trim()
  if (!isSingleUrl(text)) return false
  e.preventDefault()
  const start = el.selectionStart
  const end = el.selectionEnd
  const selected = el.value.slice(start, end)
  const inserted = `[${selected}](${text})`
  apply(el.value.slice(0, start) + inserted + el.value.slice(end))
  const nextEnd = start + inserted.length
  requestAnimationFrame(() => el.setSelectionRange(nextEnd, nextEnd))
  return true
}

// ---------------------------------------------------------------- Cheatsheet metadata

export interface ShortcutEntry {
  label: string
  keys: string[]
}

export interface ShortcutGroup {
  title: string
  items: ShortcutEntry[]
}

export const SHORTCUT_GROUPS: ShortcutGroup[] = [
  {
    title: '格式与颜色',
    items: [
      { label: '加粗 / 斜体 / 下划线', keys: [`${MOD_LABEL}+B`, `${MOD_LABEL}+I`, `${MOD_LABEL}+U`] },
      { label: '删除线 / 行内代码', keys: [`${MOD_LABEL}+⇧+S`, `${MOD_LABEL}+E`] },
      { label: '复用上次背景高亮', keys: [`${MOD_LABEL}+⇧+H`] },
      { label: '复用上次文字颜色', keys: [`${ALT_LABEL}+⇧+C`] },
      { label: '插入 / 编辑链接（有选区时）', keys: [`${MOD_LABEL}+K`] },
      { label: '粘贴网址自动变超链接', keys: ['选中文字后', `${MOD_LABEL}+V`] },
      { label: '清除行内格式', keys: [`${MOD_LABEL}+\\`] },
    ],
  },
  {
    title: '日程、日期与斜杠指令',
    items: [
      { label: '插入 / 选中文字转日程', keys: [`${MOD_LABEL}+⇧+E`] },
      { label: '快速插入日期', keys: [`${ALT_LABEL}+⇧+D`] },
      { label: '日期 / 搜日程 / 输入时间直接建日程', keys: ['@明天 15:00 开会'] },
      { label: '块菜单与模板（中文后免空格）', keys: ['/', '／'] },
      { label: '当前时间戳 / 会议纪要 / 日报', keys: ['/now', '/会议', '/日报'] },
    ],
  },
  {
    title: '块级排版与中文语法',
    items: [
      { label: '正文 / 标题 1~3', keys: [`${MOD_LABEL}+${ALT_LABEL}+0~3`] },
      { label: '上下移动当前段落或列表项', keys: [`${ALT_LABEL}+↑`, `${ALT_LABEL}+↓`] },
      { label: '复制当前块到下方', keys: [`${MOD_LABEL}+⇧+D`] },
      { label: '删除当前块', keys: [`${MOD_LABEL}+⇧+⌫`] },
      { label: '中文输入友好语法（行首）', keys: ['》 引用', '【】 待办', '—— 分割线'] },
      { label: '打开 / 关闭快捷键速查', keys: [`${MOD_LABEL}+/`] },
    ],
  },
]
